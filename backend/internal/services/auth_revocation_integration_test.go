package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/testutil"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// newIntegrationAuthService creates an AuthService backed by in-memory SQLite + miniredis
// for testing flows that touch both Postgres (refresh tokens, admin lookup) and Redis (blacklist/tv).
func newIntegrationAuthService(t *testing.T, secret string) (*AuthService, *miniredis.Miniredis, *gorm.DB) {
	t.Helper()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite: %v", err)
	}

	// Create tables manually since gen_random_uuid() is Postgres-specific
	db.Exec(`CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY,
		admin_id TEXT NOT NULL,
		wedding_id TEXT,
		token TEXT NOT NULL UNIQUE,
		expires_at DATETIME,
		created_at DATETIME,
		rotated_at DATETIME,
		replaced_by TEXT,
		token_version INTEGER DEFAULT 0
	)`)
	db.Exec(`CREATE INDEX idx_refresh_tokens_admin_id ON refresh_tokens(admin_id)`)

	// ":memory:" gives every new connection its own empty database, so keep one.
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	db.Exec(`CREATE TABLE admin_users (
		id TEXT PRIMARY KEY,
		email TEXT NOT NULL,
		password TEXT NOT NULL,
		name TEXT,
		role TEXT NOT NULL,
		force_password_change INTEGER DEFAULT 0, token_version INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME,
		updated_at DATETIME
	)`)
	db.Exec(`CREATE UNIQUE INDEX idx_admin_users_email ON admin_users(email)`)

	db.Exec(`CREATE TABLE wedding_events (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		date DATETIME,
		venue_name TEXT,
		venue_address TEXT,
		kiosk_description TEXT,
		kiosk_logo_url TEXT,
		kiosk_background_url TEXT,
		kiosk_background_blur INTEGER DEFAULT 0,
		kiosk_background_size TEXT,
		kiosk_background_pos_x TEXT,
		kiosk_background_pos_y TEXT,
		kiosk_logo_size TEXT,
		kiosk_logo_pos_x TEXT,
		kiosk_logo_pos_y TEXT,
		show_seat_numbers INTEGER DEFAULT 1,
		kiosk_idle_reset_seconds INTEGER DEFAULT 0,
		hall_width INTEGER DEFAULT 860,
		hall_height INTEGER DEFAULT 1000,
		created_at DATETIME,
		updated_at DATETIME
	)`)

	db.Exec(`CREATE TABLE user_weddings (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL,
		wedding_id TEXT NOT NULL,
		created_at DATETIME,
		UNIQUE(user_id, wedding_id)
	)`)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	tokenRepo := repository.NewTokenRepo(db)
	adminRepo := repository.NewAdminRepo(db)
	weddingRepo := repository.NewWeddingRepo(db)
	svc := &AuthService{secret: []byte(secret), redisClient: rdb, tokenRepo: tokenRepo, adminRepo: adminRepo, weddingRepo: weddingRepo}
	return svc, mr, db
}

// seedAdmin inserts an admin user into the test database.
func seedAdmin(t *testing.T, db *gorm.DB, adminID uuid.UUID, role string) {
	t.Helper()
	admin := &models.AdminUser{
		ID:       adminID,
		Email:    adminID.String() + "@test.com",
		Password: "hashed-password",
		Name:     "Test User",
		Role:     role,
	}
	if err := db.Create(admin).Error; err != nil {
		t.Fatalf("failed to seed admin: %v", err)
	}
}

// seedRefreshToken inserts a refresh token.
func seedRefreshToken(t *testing.T, db *gorm.DB, adminID uuid.UUID, weddingID *uuid.UUID, tokenStr string) {
	t.Helper()
	rt := &models.RefreshToken{
		ID:        uuid.New(),
		AdminID:   adminID,
		WeddingID: weddingID,
		Token:     tokenStr,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
	}
	if err := db.Create(rt).Error; err != nil {
		t.Fatalf("failed to seed refresh token: %v", err)
	}
}

// seedWedding inserts a wedding event.
func seedWedding(t *testing.T, db *gorm.DB, weddingID uuid.UUID) {
	t.Helper()
	w := &models.WeddingEvent{ID: weddingID, Name: "Test Wedding"}
	if err := db.Create(w).Error; err != nil {
		t.Fatalf("failed to seed wedding: %v", err)
	}
}

// seedUserWedding grants a user access to a wedding.
func seedUserWedding(t *testing.T, db *gorm.DB, userID, weddingID uuid.UUID) {
	t.Helper()
	uw := &models.UserWedding{ID: uuid.New(), UserID: userID, WeddingID: weddingID}
	if err := db.Create(uw).Error; err != nil {
		t.Fatalf("failed to seed user wedding: %v", err)
	}
}

// --- Logout blacklisting ---

func TestLogout_BlacklistsAccessToken(t *testing.T) {
	svc, mr, _ := newIntegrationAuthService(t, "test-secret")
	jti := uuid.New().String()
	adminID := uuid.New()

	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID: adminID,
		Role:    "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})

	if err := svc.Logout(context.Background(), "dummy-refresh", tok); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}

	key := "blacklist:jti:" + jti
	val, err := mr.Get(key)
	if err != nil {
		t.Fatalf("expected blacklist key %q to exist, got error: %v", key, err)
	}
	if val != "1" {
		t.Errorf("expected blacklist value '1', got %q", val)
	}

	ttl := mr.TTL(key)
	if ttl <= 0 {
		t.Errorf("expected positive TTL on blacklist key, got %v", ttl)
	}
}

func TestLogout_BlacklistedTokenRejected(t *testing.T) {
	svc, _, _ := newIntegrationAuthService(t, "test-secret")
	jti := uuid.New().String()
	adminID := uuid.New()

	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID: adminID,
		Role:    "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})

	if err := svc.Logout(context.Background(), "dummy-refresh", tok); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}

	_, err := svc.ValidateToken(context.Background(), tok)
	if err == nil {
		t.Fatal("expected ValidateToken to reject blacklisted token after Logout, got nil")
	}
}

// --- Refresh rotation blacklisting ---

func TestRefresh_BlacklistsOldAccessToken(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	wid := uuid.New()
	oldJTI := uuid.New().String()
	refreshStr := "test-refresh-token-abc"

	seedAdmin(t, db, adminID, "admin")
	seedRefreshToken(t, db, adminID, &wid, refreshStr)

	oldTok := signTestToken(t, "test-secret", AccessClaims{
		AdminID:   adminID,
		WeddingID: &wid,
		Role:      "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        oldJTI,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	})

	result, err := svc.Refresh(context.Background(), refreshStr, oldTok)
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if result == nil || result.AccessToken == "" {
		t.Fatal("expected new access token from Refresh")
	}

	// Verify old JTI is blacklisted
	key := "blacklist:jti:" + oldJTI
	val, err := mr.Get(key)
	if err != nil {
		t.Fatalf("expected old access token JTI to be blacklisted, got error: %v", err)
	}
	if val != "1" {
		t.Errorf("expected blacklist value '1', got %q", val)
	}

	// Verify old access token is rejected by ValidateToken
	_, err = svc.ValidateToken(context.Background(), oldTok)
	if err == nil {
		t.Fatal("expected old access token to be rejected after Refresh")
	}
}

func TestRefresh_WithoutOldAccessToken_NoBlacklist(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	wid := uuid.New()
	refreshStr := "test-refresh-token-def"

	seedAdmin(t, db, adminID, "admin")
	seedRefreshToken(t, db, adminID, &wid, refreshStr)

	result, err := svc.Refresh(context.Background(), refreshStr, "")
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if result == nil || result.AccessToken == "" {
		t.Fatal("expected new access token")
	}

	// No blacklist keys should have been written
	keys := mr.Keys()
	for _, k := range keys {
		if len(k) > 10 && k[:10] == "blacklist:j" {
			t.Errorf("unexpected blacklist key written when no old access token provided: %q", k)
		}
	}
}

// --- Refresh rotation atomicity (consume-then-issue) ---

func TestRefresh_ReplayWithinGraceIsIdempotent(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	wid := uuid.New()
	refreshStr := "test-refresh-token-replay"

	seedAdmin(t, db, adminID, "admin")
	seedRefreshToken(t, db, adminID, &wid, refreshStr)

	result, err := svc.Refresh(context.Background(), refreshStr, "")
	if err != nil {
		t.Fatalf("first Refresh failed: %v", err)
	}
	if result == nil || result.RefreshToken == "" {
		t.Fatal("expected new refresh token from first Refresh")
	}

	// Retrying the consumed token inside the grace window (lost response, or a
	// second tab) must return the same successor, not end the session.
	replay, err := svc.Refresh(context.Background(), refreshStr, "")
	if err != nil {
		t.Fatalf("retry inside the grace window should be idempotent, got: %v", err)
	}
	if replay.RefreshToken != result.RefreshToken {
		t.Errorf("retry returned refresh token %q, want the same successor %q", replay.RefreshToken, result.RefreshToken)
	}

	// The successor still rotates normally.
	if _, err := svc.Refresh(context.Background(), result.RefreshToken, ""); err != nil {
		t.Fatalf("expected rotated refresh token to be usable, got error: %v", err)
	}

	// Consumed rows stay for grace bookkeeping; exactly one is still live.
	var live int64
	db.Model(&models.RefreshToken{}).Where("admin_id = ? AND rotated_at IS NULL", adminID).Count(&live)
	if live != 1 {
		t.Errorf("expected 1 live refresh token after rotation, got %d", live)
	}
}

// --- SelectWedding persists wedding scope onto refresh token ---

func TestSelectWedding_PersistsWeddingScopeForUser(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	wid := uuid.New()
	refreshStr := "user-refresh-token"

	seedAdmin(t, db, adminID, "user")
	seedWedding(t, db, wid)
	seedUserWedding(t, db, adminID, wid)
	seedRefreshToken(t, db, adminID, nil, refreshStr) // login mints nil wedding scope
	seedRefreshToken(t, db, adminID, nil, "other-device-token")

	if _, err := svc.SelectWedding(context.Background(), adminID, refreshStr, wid); err != nil {
		t.Fatalf("SelectWedding failed: %v", err)
	}

	// The refresh token row must now carry the selected wedding.
	var rt models.RefreshToken
	if err := db.Where("token = ?", refreshStr).First(&rt).Error; err != nil {
		t.Fatalf("failed to load refresh token: %v", err)
	}
	if rt.WeddingID == nil || *rt.WeddingID != wid {
		t.Fatalf("expected refresh token wedding_id=%s, got %v", wid, rt.WeddingID)
	}
	// Another session of the same user keeps its own scope.
	var other models.RefreshToken
	if err := db.Where("token = ?", "other-device-token").First(&other).Error; err != nil {
		t.Fatalf("failed to load other refresh token: %v", err)
	}
	if other.WeddingID != nil {
		t.Fatalf("other session was rescoped to %v", *other.WeddingID)
	}

	// Refresh must re-mint a scoped access token (not drop to nil → 403).
	result, err := svc.Refresh(context.Background(), refreshStr, "")
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	claims, err := svc.ValidateToken(context.Background(), result.AccessToken)
	if err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}
	if claims.WeddingID == nil || *claims.WeddingID != wid {
		t.Errorf("expected scoped access token with wedding_id=%s, got %v", wid, claims.WeddingID)
	}
}

func TestSelectWedding_AdminKeepsUnscopedRefreshToken(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	wid := uuid.New()
	refreshStr := "admin-refresh-token"

	seedAdmin(t, db, adminID, "admin")
	seedWedding(t, db, wid)
	seedRefreshToken(t, db, adminID, nil, refreshStr)

	if _, err := svc.SelectWedding(context.Background(), adminID, refreshStr, wid); err != nil {
		t.Fatalf("SelectWedding failed: %v", err)
	}

	var rt models.RefreshToken
	if err := db.Where("token = ?", refreshStr).First(&rt).Error; err != nil {
		t.Fatalf("failed to load refresh token: %v", err)
	}
	if rt.WeddingID != nil {
		t.Errorf("expected admin refresh token to keep nil wedding scope, got %v", *rt.WeddingID)
	}
}

// --- RevokeUserTokens (delete before INCR TOCTOU) ---

func TestRevokeUserTokens_DeletesRefreshTokensAndBumpsTV(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")
	wid := uuid.New()

	seedRefreshToken(t, db, adminID, &wid, "token-1")
	seedRefreshToken(t, db, adminID, &wid, "token-2")

	var count int64
	db.Model(&models.RefreshToken{}).Where("admin_id = ?", adminID).Count(&count)
	if count != 2 {
		t.Fatalf("expected 2 refresh tokens, got %d", count)
	}

	if err := svc.RevokeUserTokens(context.Background(), adminID); err != nil {
		t.Fatalf("RevokeUserTokens failed: %v", err)
	}

	db.Model(&models.RefreshToken{}).Where("admin_id = ?", adminID).Count(&count)
	if count != 0 {
		t.Errorf("expected 0 refresh tokens after revoke, got %d", count)
	}

	tv, err := svc.GetTokenVersion(context.Background(), adminID)
	if err != nil {
		t.Fatalf("GetTokenVersion failed: %v", err)
	}
	if tv != 1 {
		t.Errorf("expected token_version=1 after revoke, got %d", tv)
	}
}

func TestRevokeUserTokens_InvalidatesExistingTokens(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")
	wid := uuid.New()

	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID:      adminID,
		WeddingID:    &wid,
		Role:         "admin",
		TokenVersion: 0,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.New().String(),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})

	_, err := svc.ValidateToken(context.Background(), tok)
	if err != nil {
		t.Fatalf("token should be valid before revoke: %v", err)
	}

	seedRefreshToken(t, db, adminID, &wid, "seed-token")
	if err := svc.RevokeUserTokens(context.Background(), adminID); err != nil {
		t.Fatalf("RevokeUserTokens failed: %v", err)
	}

	_, err = svc.ValidateToken(context.Background(), tok)
	if err == nil {
		t.Fatal("expected old token to be rejected after RevokeUserTokens bumped tv")
	}
}

// Redis restarting empty must not revive tokens revoked before the restart.
func TestRevokeUserTokens_SurvivesRedisDataLoss(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")
	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID: adminID,
		Role:    "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.New().String(),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})
	if err := svc.RevokeUserTokens(ctx, adminID); err != nil {
		t.Fatalf("RevokeUserTokens failed: %v", err)
	}
	mr.FlushAll()
	if _, err := svc.ValidateToken(ctx, tok); err == nil {
		t.Fatal("revoked token accepted after Redis lost its data")
	}
	// A second revoke after the loss must go above the stored version.
	if err := svc.RevokeUserTokens(ctx, adminID); err != nil {
		t.Fatalf("second revoke failed: %v", err)
	}
	if tv, err := svc.GetTokenVersion(ctx, adminID); err != nil || tv != 2 {
		t.Fatalf("tv = %d, %v; want 2", tv, err)
	}
}

// Redis restored from an old snapshot holds a version below Postgres. A revoke
// must still go above the durable version, or tokens minted there stay valid.
func TestRevokeUserTokens_StaleRedisSnapshotGoesAboveDurableVersion(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")
	for range 3 {
		testutil.NoErr(t, svc.RevokeUserTokens(ctx, adminID))
	}
	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID:      adminID,
		Role:         "admin",
		TokenVersion: 3,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.New().String(),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})
	testutil.NoErr(t, mr.Set("user:"+adminID.String()+":tv", "1"))
	testutil.NoErr(t, svc.RevokeUserTokens(ctx, adminID))
	if _, err := svc.ValidateToken(ctx, tok); err == nil {
		t.Fatal("token minted at durable version accepted after revoke")
	}
	if tv, err := svc.GetTokenVersion(ctx, adminID); err != nil || tv != 4 {
		t.Fatalf("tv = %d, %v; want 4", tv, err)
	}
}

// A deleted account's token must not validate once Redis loses the cached
// version: the missing row reads as rejected, not as version 0.
func TestValidateToken_DeletedUserRejectedAfterRedisDataLoss(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "user")
	testutil.NoErr(t, svc.RevokeUserTokens(ctx, adminID))
	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID:      adminID,
		Role:         "user",
		TokenVersion: 1,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.New().String(),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})
	testutil.NoErr(t, db.Delete(&models.AdminUser{}, "id = ?", adminID).Error)
	mr.FlushAll()
	if _, err := svc.ValidateToken(ctx, tok); !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("ValidateToken err = %v, want ErrTokenRejected", err)
	}
	// Revoking a deleted account has nothing left to do and must not fail.
	testutil.NoErr(t, svc.RevokeUserTokens(ctx, adminID))
}

// A Redis snapshot taken before a revoke still holds the old version: the
// durable admin_users.token_version must reject the token anyway.
func TestValidateToken_StaleRedisSnapshotCannotReviveToken(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "user")
	// Redis kept the pre-revoke version 1; Postgres already revoked at 2.
	testutil.NoErr(t, mr.Set("user:"+adminID.String()+":tv", "1"))
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Where("id = ?", adminID).Update("token_version", 2).Error)
	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID:      adminID,
		Role:         "user",
		TokenVersion: 1,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.New().String(),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})
	if _, err := svc.ValidateToken(t.Context(), tok); !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("ValidateToken err = %v, want ErrTokenRejected", err)
	}
}

func TestRevokeUserTokens_DeleteBeforeIncrOrdering(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")

	seedRefreshToken(t, db, adminID, nil, "orphan-token")

	tv, err := svc.GetTokenVersion(context.Background(), adminID)
	testutil.NoErr(t, err)
	if tv != 0 {
		t.Fatalf("expected initial tv=0, got %d", tv)
	}

	if err := svc.RevokeUserTokens(context.Background(), adminID); err != nil {
		t.Fatalf("RevokeUserTokens failed: %v", err)
	}

	var count int64
	db.Model(&models.RefreshToken{}).Where("admin_id = ?", adminID).Count(&count)
	if count != 0 {
		t.Errorf("refresh tokens should be deleted (checked first in RevokeUserTokens)")
	}

	tv, err = svc.GetTokenVersion(context.Background(), adminID)
	testutil.NoErr(t, err)
	if tv != 1 {
		t.Errorf("token version should be 1 after revoke, got %d", tv)
	}
}

func TestDiscardIfRevoked_RemovesSuccessorMintedUnderOldVersion(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")

	if err := svc.RevokeUserTokens(ctx, adminID); err != nil {
		t.Fatalf("RevokeUserTokens failed: %v", err)
	}
	// The Rotate that raced the revoke commits its successor after the deletes.
	seedRefreshToken(t, db, adminID, nil, "successor")

	if err := svc.discardIfRevoked(ctx, adminID, "successor", 0); err == nil {
		t.Fatal("expected successor minted under the old version to be rejected")
	}
	var count int64
	db.Model(&models.RefreshToken{}).Where("token = ?", "successor").Count(&count)
	if count != 0 {
		t.Fatalf("revoked successor should be deleted, got %d rows", count)
	}
}

func TestDiscardIfRevoked_KeepsCurrentSession(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")

	if err := svc.discardIfRevoked(ctx, adminID, "unused", 0); err != nil {
		t.Fatalf("current-version session should survive, got %v", err)
	}
}

// A revoke (password reset) that lands while Login is checking the password
// must leave the tokens Login then mints already stale.
func TestLogin_RevokeDuringPasswordCheckLeavesTokensStale(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "user")

	orig := compareHash
	t.Cleanup(func() { compareHash = orig })
	compareHash = func([]byte, []byte) error {
		if err := svc.RevokeUserTokens(context.Background(), adminID); err != nil {
			t.Fatalf("revoke: %v", err)
		}
		return nil
	}

	res, err := svc.Login(t.Context(), adminID.String()+"@test.com", "pw")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := svc.ValidateToken(t.Context(), res.AccessToken); err == nil {
		t.Error("access token minted across a revoke was accepted")
	}
	if _, err := svc.Refresh(t.Context(), res.RefreshToken, ""); err == nil {
		t.Error("refresh token minted across a revoke was accepted")
	}
}

// Redis losing user:{id}:tv must not log out sessions minted at a higher
// version; a row older than the live version is still rejected.
func TestRefresh_TokenVersionAheadOfRedisAccepted(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	adminID := uuid.New()
	seedAdmin(t, db, adminID, "admin")
	seedRefreshToken(t, db, adminID, nil, "tv-ahead")
	seedRefreshToken(t, db, adminID, nil, "tv-behind")
	testutil.NoErr(t, db.Model(&models.RefreshToken{}).Where("admin_id = ?", adminID).Update("token_version", 3).Error)

	if _, err := svc.Refresh(t.Context(), "tv-ahead", ""); err != nil {
		t.Fatalf("row ahead of a reset Redis version was rejected: %v", err)
	}

	testutil.NoErr(t, mr.Set("user:"+adminID.String()+":tv", "4"))
	if _, err := svc.Refresh(t.Context(), "tv-behind", ""); err == nil {
		t.Fatal("row behind the live version was accepted")
	}
}

// A Redis snapshot older than the durable copy must not mint tokens Postgres
// already rejects: the mint path raises the cache before signing, so the token
// a login hands out validates.
func TestLogin_StaleRedisSnapshotMintsAtDurableVersion(t *testing.T) {
	svc, mr, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	adminID := uuid.New()
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Create(&models.AdminUser{
		ID: adminID, Email: "mint@test.com", Password: string(hash), Role: "user",
	}).Error)
	// Redis kept the pre-revoke version 2; Postgres already revoked at 3.
	testutil.NoErr(t, mr.Set("user:"+adminID.String()+":tv", "2"))
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Where("id = ?", adminID).Update("token_version", 3).Error)

	res, err := svc.Login(ctx, "mint@test.com", "pw")
	testutil.NoErr(t, err)
	if _, err := svc.ValidateToken(ctx, res.AccessToken); err != nil {
		t.Fatalf("token minted from a stale snapshot does not validate: %v", err)
	}
	if cached, err := mr.Get("user:" + adminID.String() + ":tv"); err != nil || cached != "3" {
		t.Fatalf("cached tv = %q, %v; want \"3\"", cached, err)
	}
}

// A NUL byte in a refresh token reaches Postgres as SQLSTATE 22021, which would
// read as an outage: the token is invalid, so every path must reject it before
// touching the database (the closed database proves nothing was queried).
func TestRefreshTokenText_InvalidIsRejected(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "test-secret")
	ctx := context.Background()
	sqlDB, err := db.DB()
	testutil.NoErr(t, err)
	testutil.NoErr(t, sqlDB.Close())
	bad := "tok\x00en"

	if _, err := svc.Refresh(ctx, bad, ""); !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("Refresh err = %v, want ErrTokenRejected", err)
	}
	if _, err := svc.SelectWedding(ctx, uuid.New(), bad, uuid.New()); !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("SelectWedding err = %v, want ErrTokenRejected", err)
	}
	// Logout of an unknown token stays a success, and it must still blacklist
	// the access token that came with it.
	jti := uuid.New().String()
	tok := signTestToken(t, "test-secret", AccessClaims{
		AdminID: uuid.New(),
		Role:    "user",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})
	testutil.NoErr(t, svc.Logout(ctx, bad, tok))
	if blacklisted, err := svc.IsTokenBlacklisted(ctx, jti); err != nil || !blacklisted {
		t.Fatalf("access token not blacklisted: %v, %v", blacklisted, err)
	}
}
