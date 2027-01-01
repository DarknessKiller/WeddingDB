package bootstrap

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// openMigrateTestDB returns a connection to TEST_DATABASE_URL with the app
// tables dropped. It refuses anything whose name does not end in _test.
func openMigrateTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := testutil.PgDSN(t)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	testutil.NoErr(t, err)
	var dbName string
	testutil.NoErr(t, db.Raw("SELECT current_database()").Scan(&dbName).Error)
	if !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing to drop tables in %q; point TEST_DATABASE_URL at a *_test database", dbName)
	}
	drop := func() {
		db.Exec("DROP TABLE IF EXISTS guest_records, guest_tombstones, applied_mutations, wedding_events, hall_elements, banquet_tables, admin_users, refresh_tokens, user_weddings CASCADE")
	}
	drop()
	t.Cleanup(drop)
	return db
}

func TestMigrate_PostgresPinyinBackfill(t *testing.T) {
	db := openMigrateTestDB(t)
	ctx := context.Background()
	testutil.NoErr(t, Migrate(ctx, db))

	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Backfill"}).Error)
	guests := []models.GuestRecord{
		{ID: uuid.New(), WeddingID: wid, Name: "张三", Pax: 1},
		{ID: uuid.New(), WeddingID: wid, Name: "李四", Pax: 1},
	}
	testutil.NoErr(t, db.Create(&guests).Error)

	testutil.NoErr(t, Migrate(ctx, db))
	for _, g := range guests {
		var got string
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ?", g.ID).Pluck("name_pinyin", &got).Error)
		if got != models.GenerateNamePinyin(g.Name) {
			t.Errorf("guest %s pinyin = %q, want %q", g.Name, got, models.GenerateNamePinyin(g.Name))
		}
		// The backfill is a derived search key, not an edit: updated_at (the
		// per-column LWW fallback for legacy rows) must not move.
		var updatedAt time.Time
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ?", g.ID).Pluck("updated_at", &updatedAt).Error)
		// timestamptz keeps microseconds, the Go create round-trip nanoseconds.
		if !updatedAt.Equal(g.UpdatedAt.Truncate(time.Microsecond)) {
			t.Errorf("guest %s updated_at changed by backfill: %v -> %v", g.Name, g.UpdatedAt, updatedAt)
		}
	}
}

// Two concurrent migrate jobs both succeed (the advisory lock serializes them).
func TestMigrate_PostgresConcurrentRuns(t *testing.T) {
	db := openMigrateTestDB(t)
	ctx := context.Background()
	testutil.NoErr(t, Migrate(ctx, db))

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = Migrate(ctx, db) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent migrate %d failed: %v", i, err)
		}
	}
	// A leaked advisory lock would block this run forever.
	testutil.NoErr(t, Migrate(ctx, db))
}

// The composite cursor index replaces the single-column one AutoMigrate used to
// create: a fresh database has only the composite, and an upgraded one loses the
// redundant index.
func TestMigrate_PostgresGuestWeddingIndexes(t *testing.T) {
	db := openMigrateTestDB(t)
	ctx := context.Background()
	testutil.NoErr(t, Migrate(ctx, db))

	for _, tc := range []struct {
		index string
		want  bool
	}{
		{"idx_guest_records_wedding_cursor", true},
		{"idx_guest_records_wedding_id", false},
	} {
		var got bool
		testutil.NoErr(t, db.Raw("SELECT to_regclass(?) IS NOT NULL", tc.index).Scan(&got).Error)
		if got != tc.want {
			t.Errorf("index %s exists = %v, want %v", tc.index, got, tc.want)
		}
	}
}

// A database created before the per-wedding tombstone key has the old
// single-column primary key, which AutoMigrate cannot change. Migrate re-keys it
// in place and keeps the rows.
func TestMigrate_PostgresGuestTombstoneKey(t *testing.T) {
	db := openMigrateTestDB(t)
	ctx := context.Background()
	testutil.NoErr(t, db.Exec(`CREATE TABLE guest_tombstones (
		guest_id uuid PRIMARY KEY,
		wedding_id uuid NOT NULL,
		deleted_at timestamptz NOT NULL
	)`).Error)
	wid, gid := uuid.New(), uuid.New()
	testutil.NoErr(t, db.Exec("INSERT INTO guest_tombstones (guest_id, wedding_id, deleted_at) VALUES (?, ?, now())", gid, wid).Error)

	testutil.NoErr(t, Migrate(ctx, db))

	// A second run must find the new key and leave it alone.
	testutil.NoErr(t, Migrate(ctx, db))

	var def string
	testutil.NoErr(t, db.Raw(`SELECT pg_get_constraintdef(c.oid) FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		WHERE t.relname = 'guest_tombstones' AND c.contype = 'p'`).Scan(&def).Error)
	if def != "PRIMARY KEY (guest_id, wedding_id)" {
		t.Fatalf("primary key = %q, want PRIMARY KEY (guest_id, wedding_id)", def)
	}
	var kept int64
	testutil.NoErr(t, db.Model(&models.GuestTombstone{}).
		Where("wedding_id = ? AND guest_id = ?", wid, gid).Count(&kept).Error)
	if kept != 1 {
		t.Fatalf("tombstone rows = %d, want 1: the migration lost the row", kept)
	}
}
