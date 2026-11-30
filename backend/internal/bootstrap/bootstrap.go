package bootstrap

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"weddingdb/internal/config"
	"weddingdb/internal/handlers"
	"weddingdb/internal/middleware"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/tracing"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// DatabaseURL resolves the Postgres DSN from env, falling back to the DB_* vars.
func DatabaseURL(env config.Env) string {
	if env.DatabaseURL != "" {
		return env.DatabaseURL
	}
	if dbURL := os.Getenv("DATABASE_URL"); dbURL != "" {
		return dbURL
	}
	host := cmp.Or(os.Getenv("DB_HOST"), "localhost")
	port := cmp.Or(os.Getenv("DB_PORT"), "5432")
	user := cmp.Or(os.Getenv("DB_USER"), "postgres")
	pass := cmp.Or(os.Getenv("DB_PASSWORD"), "")
	name := cmp.Or(os.Getenv("DB_NAME"), "weddingdb")
	sslmode := cmp.Or(os.Getenv("DB_SSLMODE"), "disable")
	u := url.URL{Scheme: "postgresql", User: url.UserPassword(user, pass), Host: net.JoinHostPort(host, port),
		Path: "/" + name, RawQuery: url.Values{"sslmode": {sslmode}}.Encode()}
	return u.String()
}

type App struct {
	Server          *fuego.Server
	SSEHub          *services.SSEHub
	ShutdownTracing func(context.Context) error
}

func Init(env config.Env, version string) *App {
	traceShutdown, tracingEnabled := tracing.Setup(version)

	db, err := gorm.Open(postgres.Open(DatabaseURL(env)), &gorm.Config{})
	if err != nil {
		log.Fatal("Failed to connect to database:", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		// Bound the pool so a wedding-night burst cannot exhaust Postgres.
		sqlDB.SetMaxOpenConns(20)
		sqlDB.SetMaxIdleConns(20)
		sqlDB.SetConnMaxLifetime(30 * time.Minute)
	}
	if tracingEnabled {
		if err := db.Use(tracing.NewGormPlugin()); err != nil {
			log.Println("Warning: failed to register tracing GORM plugin:", err)
		}
	}

	redisURL := env.RedisURL
	if redisURL == "" {
		redisURL = "redis://localhost:6379"
	}
	redisOpts, err := redis.ParseURL(redisURL)
	if err != nil {
		log.Fatal("Invalid REDIS_URL:", err)
	}
	rdb := redis.NewClient(redisOpts)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		log.Fatal("Failed to connect to Redis:", err)
	}

	adminRepo := repository.NewAdminRepo(db)
	weddingRepo := repository.NewWeddingRepo(db)
	tableRepo := repository.NewTableRepo(db)
	guestRepo := repository.NewGuestRepo(db)
	tokenRepo := repository.NewTokenRepo(db)
	mutationRepo := repository.NewAppliedMutationRepo(db)
	startCleanup(tokenRepo, mutationRepo)
	layoutRepo := repository.NewLayoutRepo(db)

	sseHub := services.NewSSEHub(rdb)

	authService := services.NewAuthService(adminRepo, weddingRepo, tokenRepo, env.JWTSecret, rdb)
	tableService := services.NewTableService(tableRepo, sseHub, db)
	guestService := services.NewGuestService(guestRepo, sseHub, db)
	weddingService := services.NewWeddingService(weddingRepo)
	layoutService := services.NewLayoutService(layoutRepo, sseHub)
	reportService := services.NewReportService(guestRepo, tableRepo, weddingRepo)

	server := config.NewFuegoServer(env, version)

	// ProxyAware must run outside tracing: it rewrites RemoteAddr in place, and
	// both fuego's logger and the tracing span read RemoteAddr afterwards.
	// Fuego executes middlewares outer-first, so proxy is registered first.
	fuego.Use(server, middleware.ProxyAwareMiddleware)
	fuego.Use(server, tracing.ServerTimingMiddleware)
	if tracingEnabled {
		fuego.Use(server, tracing.Middleware)
	}

	// Serve uploaded files (block directory listing)
	server.Mux.HandleFunc("GET /uploads/{file}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		// Reject dotfiles too: the upload index (.hash-index) lives beside the
		// images and is not a public asset.
		if file == "" || strings.Contains(file, "/") || strings.Contains(file, "..") || strings.HasPrefix(file, ".") {
			http.NotFound(w, r)
			return
		}
		filePath := filepath.Join("./uploads", file)
		// keys are forgiving per-API: admins may replace uploaded files (e.g. kiosk logo/background)
		w.Header().Set("Cache-Control", "public, max-age=604800, stale-while-revalidate=86400")
		// Uploads can contain user-supplied SVG: sandbox it so a navigated-to
		// upload cannot run script in the app's origin (token theft via
		// localStorage). <img> embedding still renders — images never run scripts.
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, filePath)
	})

	handlers.RegisterRoutes(server, authService, guestService, tableService, weddingService, layoutService, reportService, adminRepo)

	// SSE endpoint for real-time guest event streaming (raw handler, bypasses Fuego).
	sseHandler := handlers.NewSSEHandler(sseHub, authService)
	server.Mux.HandleFunc("GET /api/weddings/{wid}/events", sseHandler.StreamHandler())

	// Liveness for the compose healthcheck: a hung process, a dead DB pool or a
	// dead Redis (needed for auth and SSE) fails it.
	server.Mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		sqlDB, err := db.DB()
		if err == nil {
			err = sqlDB.PingContext(ctx)
		}
		if err == nil {
			err = rdb.Ping(ctx).Err()
		}
		if err != nil {
			http.Error(w, "unhealthy", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Serve static frontend (SPA fallback to index.html)
	staticDir := cmp.Or(os.Getenv("STATIC_DIR"), "./static")
	server.Mux.HandleFunc("GET /{path...}", spaHandler(staticDir))

	// Seed default admin if none exists
	var count int64
	if err := db.Model(&models.AdminUser{}).Count(&count).Error; err != nil {
		log.Fatalf("count admin users: %v", err)
	}
	if count == 0 {
		password := os.Getenv("ADMIN_BOOTSTRAP_PASSWORD")
		if password == "" {
			log.Fatal("ADMIN_BOOTSTRAP_PASSWORD is required when creating the first admin")
		}
		if password == "replace-with-a-strong-one-time-password" {
			log.Fatal("ADMIN_BOOTSTRAP_PASSWORD must not be the value shipped in .env.example; generate one with: openssl rand -hex 32")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			log.Fatal("Failed to hash seed admin password:", err)
		}
		admin := &models.AdminUser{
			ID:                  uuid.New(),
			Email:               "admin@weddingdb.local",
			Password:            string(hash),
			Name:                "Admin",
			Role:                "admin",
			ForcePasswordChange: true,
		}
		if err := adminRepo.Create(context.Background(), admin); err != nil {
			log.Println("Warning: failed to seed admin:", err)
		} else {
			log.Println("Seeded default admin: admin@weddingdb.local")
		}
	}

	return &App{
		Server:          server,
		SSEHub:          sseHub,
		ShutdownTracing: traceShutdown,
	}
}

const (
	// migrateAdvisoryLockID is arbitrary but stable across deployments.
	migrateAdvisoryLockID = 8421337
	// pinyinBackfillPageSize bounds rows held in memory and updated per batch.
	pinyinBackfillPageSize = 500
	// tokenCleanupInterval repeats the migrate job's expired-token delete, so a
	// deployment that never runs the job again does not grow the table forever.
	tokenCleanupInterval = 24 * time.Hour
	// tokenRetention keeps a week of expired tokens for debugging.
	tokenRetention = 7 * 24 * time.Hour
	// appliedMutationRetention must outlast the longest offline window a queued
	// edit can replay in. The queue has no age limit, so an edit replayed after
	// its row is pruned applies again under the normal time rules.
	appliedMutationRetention = 90 * 24 * time.Hour
)

// startCleanup deletes expired refresh tokens and stale applied mutation ids
// once a day. The first run is the first tick: the migrate job did the initial
// cleanup.
func startCleanup(tokenRepo *repository.TokenRepo, mutationRepo *repository.AppliedMutationRepo) {
	go func() {
		ticker := time.NewTicker(tokenCleanupInterval)
		defer ticker.Stop()
		for range ticker.C {
			if _, err := tokenRepo.DeleteExpired(context.Background(), time.Now().Add(-tokenRetention)); err != nil {
				log.Printf("Warning: delete expired refresh tokens failed: %v", err)
			}
			if _, err := mutationRepo.DeleteAppliedBefore(context.Background(), time.Now().Add(-appliedMutationRetention)); err != nil {
				log.Printf("Warning: prune applied mutations failed: %v", err)
			}
		}
	}()
}

// Migrate applies schema changes and one-off data backfills. Run it as a
// separate job before the server starts, not on every boot.
func Migrate(ctx context.Context, db *gorm.DB) error {
	if db.Name() == "postgres" {
		// Serialize concurrent migrate jobs (rolling deploys, overlapping
		// one-shot service instances) on one advisory lock. The lock lives on a
		// dedicated connection so acquire and release use the same session.
		sqlDB, err := db.DB()
		if err != nil {
			return fmt.Errorf("migrate: get database handle: %w", err)
		}
		conn, err := sqlDB.Conn(ctx)
		if err != nil {
			return fmt.Errorf("migrate: reserve lock connection: %w", err)
		}
		defer func() {
			if err := conn.Close(); err != nil {
				log.Printf("warning: close migrate lock connection: %v", err)
			}
		}()
		for {
			var acquired bool
			if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", migrateAdvisoryLockID).Scan(&acquired); err != nil {
				// The server may have granted the lock before the response was
				// lost; release it best-effort so a pooled session cannot hold it.
				if _, uerr := conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", migrateAdvisoryLockID); uerr != nil {
					log.Printf("warning: release migrate advisory lock after acquire error: %v", uerr)
				}
				return fmt.Errorf("migrate: acquire advisory lock: %w", err)
			}
			if acquired {
				// Register the release before anything else can return, so a
				// cancelled request cannot leave the lock on the pooled session.
				defer func() {
					if _, err := conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", migrateAdvisoryLockID); err != nil {
						log.Printf("warning: release migrate advisory lock: %v", err)
					}
				}()
				break
			}
			log.Printf("migrate: waiting for another migrate job to release advisory lock %d", migrateAdvisoryLockID)
			select {
			case <-ctx.Done():
				return fmt.Errorf("migrate: waiting for advisory lock: %w", ctx.Err())
			case <-time.After(time.Second):
			}
		}
	}
	db = db.WithContext(ctx)
	if err := db.AutoMigrate(
		&models.WeddingEvent{},
		&models.AdminUser{},
		&models.BanquetTable{},
		&models.GuestRecord{},
		&models.GuestTombstone{},
		&models.AppliedMutation{},
		&models.RefreshToken{},
		&models.UserWedding{},
		&models.HallElement{},
	); err != nil {
		return fmt.Errorf("automigrate: %w", err)
	}

	// guest_tombstones is keyed (guest_id, wedding_id) so each wedding keeps its
	// own tombstone. AutoMigrate cannot change an existing primary key, so a
	// database created before that still has the single-column one.
	// The app must be restarted right after this: an instance still running the
	// old code deletes with ON CONFLICT (guest_id) and gets 42P10 until it is
	// replaced. Nothing is lost, the delete transaction rolls back.
	// docker-compose.yml starts `app` only after `migrate` completed
	// (depends_on: service_completed_successfully), so `docker compose up` covers
	// it; a running old container needs `docker compose up -d --force-recreate app`.
	// Rollback: ALTER TABLE guest_tombstones DROP CONSTRAINT guest_tombstones_pkey,
	// ADD PRIMARY KEY (guest_id). That only works while no guest_id appears under
	// two weddings.
	if err := keyGuestTombstonesByWedding(db); err != nil {
		return err
	}

	// Phone numbers are no longer collected. Drop the legacy column so old
	// databases match the model; fresh databases skip this.
	if db.Migrator().HasColumn(&models.GuestRecord{}, "phone") {
		if err := db.Migrator().DropColumn(&models.GuestRecord{}, "phone"); err != nil {
			return fmt.Errorf("drop legacy guest_records.phone: %w", err)
		}
	}

	// Backfill name_pinyin only for rows missing it.
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_guest_records_missing_pinyin ON guest_records (id) WHERE name_pinyin IS NULL OR name_pinyin = ''").Error; err != nil {
		return fmt.Errorf("create missing-pinyin index: %w", err)
	}
	var lastID uuid.UUID
	for {
		var missing []models.GuestRecord
		q := db.Select("id", "name", "name_pinyin").
			Where("(name_pinyin IS NULL OR name_pinyin = '') AND name <> ''").
			Order("id").Limit(pinyinBackfillPageSize)
		if lastID != uuid.Nil {
			q = q.Where("id > ?", lastID)
		}
		if err := q.Find(&missing).Error; err != nil {
			return fmt.Errorf("load guests missing pinyin: %w", err)
		}
		for _, g := range missing {
			py := models.GenerateNamePinyin(g.Name)
			if py != g.NamePinyin {
				if err := db.Model(&models.GuestRecord{}).Where("id = ?", g.ID).Update("name_pinyin", py).Error; err != nil {
					return fmt.Errorf("backfill pinyin for guest %s: %w", g.ID, err)
				}
			}
		}
		if len(missing) < pinyinBackfillPageSize {
			break
		}
		lastID = missing[len(missing)-1].ID
	}

	// Emails are unique case-insensitively. Rows that differ only by case must be
	// merged by hand first; fail loudly instead of letting the index build fail.
	var dupEmails []string
	if err := db.Raw("SELECT lower(email) FROM admin_users GROUP BY lower(email) HAVING count(*) > 1").Scan(&dupEmails).Error; err != nil {
		return fmt.Errorf("check case-insensitive duplicate emails: %w", err)
	}
	if len(dupEmails) > 0 {
		return fmt.Errorf("admin_users has emails that differ only by case, merge or rename them before migrating: %v", dupEmails)
	}

	// ponytail: GIN indexes for trigram search (ILIKE '%..%')
	indexes := []string{
		"CREATE EXTENSION IF NOT EXISTS pg_trgm",
		"CREATE INDEX IF NOT EXISTS idx_guest_records_name_trgm ON guest_records USING gin (name gin_trgm_ops)",
		"CREATE INDEX IF NOT EXISTS idx_guest_records_name_pinyin_trgm ON guest_records USING gin (name_pinyin gin_trgm_ops)",
		"CREATE INDEX IF NOT EXISTS idx_guest_records_wedding_cursor ON guest_records (wedding_id, id)",
		// The composite cursor index covers the single-column lookup; drop the
		// redundant one AutoMigrate used to create.
		"DROP INDEX IF EXISTS idx_guest_records_wedding_id",
		"CREATE INDEX IF NOT EXISTS idx_guest_records_wedding_name ON guest_records (wedding_id, name)",
		// ponytail: FK lookup indexes
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_users_email ON admin_users (email)",
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_users_email_lower ON admin_users (lower(email))",
		"CREATE INDEX IF NOT EXISTS idx_banquet_tables_wedding_name ON banquet_tables (wedding_id, name)",
		"CREATE INDEX IF NOT EXISTS idx_refresh_tokens_wedding_id ON refresh_tokens (wedding_id)",
		"CREATE INDEX IF NOT EXISTS idx_refresh_tokens_expires_at ON refresh_tokens (expires_at)",
	}
	for _, stmt := range indexes {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("migrate index: %w", err)
		}
	}

	// Expired refresh tokens are unusable; drop them so the table does not grow
	// forever. Keep a week for debugging.
	if err := db.Where("expires_at < ?", time.Now().AddDate(0, 0, -7)).Delete(&models.RefreshToken{}).Error; err != nil {
		return fmt.Errorf("delete expired refresh tokens: %w", err)
	}

	// Only a replay needs an applied mutation id, and a device offline longer
	// than the retention just applies its edit again. See appliedMutationRetention.
	if err := db.Where("applied_at < ?", time.Now().Add(-appliedMutationRetention)).Delete(&models.AppliedMutation{}).Error; err != nil {
		return fmt.Errorf("prune applied mutations: %w", err)
	}

	if db.Migrator().HasColumn(&models.HallElement{}, "label") {
		if err := db.Migrator().DropColumn(&models.HallElement{}, "label"); err != nil {
			return fmt.Errorf("drop legacy hall_elements.label: %w", err)
		}
	}
	return nil
}

// keyGuestTombstonesByWedding replaces a single-column guest_tombstones primary
// key with (guest_id, wedding_id). Existing rows are already unique on guest_id,
// so the new key holds without touching data. Postgres-only: sqlite tests build
// the table from the model.
func keyGuestTombstonesByWedding(db *gorm.DB) error {
	if db.Name() != "postgres" {
		return nil
	}
	if !db.Migrator().HasTable(&models.GuestTombstone{}) {
		return nil
	}
	// quote_ident gives Postgres's own identifier quoting for the constraint.
	var quoted, def string
	if err := db.Raw(`SELECT quote_ident(c.conname), pg_get_constraintdef(c.oid)
		FROM pg_constraint c
		WHERE c.conrelid = 'guest_tombstones'::regclass AND c.contype = 'p'`).Row().Scan(&quoted, &def); err != nil {
		return fmt.Errorf("read guest_tombstones primary key: %w", err)
	}
	if def == "PRIMARY KEY (guest_id, wedding_id)" {
		return nil
	}
	stmt := fmt.Sprintf("ALTER TABLE guest_tombstones DROP CONSTRAINT %s, ADD PRIMARY KEY (guest_id, wedding_id)", quoted)
	if err := db.Exec(stmt).Error; err != nil {
		return fmt.Errorf("re-key guest_tombstones: %w", err)
	}
	return nil
}

// spaHandler serves the built frontend and falls back to index.html for client
// routes. The wildcard value is unescaped, so reject traversal before any
// filesystem access.
func spaHandler(staticDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Raw mux route: Fuego middleware does not run here, so set the
		// baseline headers by hand (uploads have their own, stronger set).
		middleware.SetSecurityHeaders(w)
		path := r.PathValue("path")
		if path == "" {
			path = "index.html"
		}
		if strings.Contains(path, "..") || strings.HasPrefix(path, "/") {
			http.NotFound(w, r)
			return
		}
		// An unknown API path is not a client route: answering it with the SPA
		// shell would look like a 200 success to a mistyped call.
		// Case-insensitive: "/API/..." is still a caller mistake, not a client route.
		lowerPath := strings.ToLower(path)
		if lowerPath == "api" || strings.HasPrefix(lowerPath, "api/") {
			http.NotFound(w, r)
			return
		}
		filePath := filepath.Join(staticDir, path)
		if info, err := os.Stat(filePath); err == nil && !info.IsDir() {
			stripped := strings.TrimPrefix(path, "/")
			if strings.HasPrefix(stripped, "_app/") || strings.HasPrefix(stripped, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if stripped == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			if path == "favicon.svg" {
				w.Header().Set("Cache-Control", "public, max-age=86400, s-maxage=604800, stale-while-revalidate=86400")
			}
			http.ServeFile(w, r, filePath)
			return
		}
		// SPA fallback: serve index.html for client-side routing
		w.Header().Set("Cache-Control", "no-cache") // deep links land here with a non-file path: mark no-cache so browser heuristics never serve stale chunk URLs after a redeploy
		http.ServeFile(w, r, filepath.Join(staticDir, "index.html"))
	}
}
