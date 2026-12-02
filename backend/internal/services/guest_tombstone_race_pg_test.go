package services

import (
	"errors"
	"strings"
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// openGuestRaceDB opens the Postgres test database with the guest tables empty
// and migrated. Requires TEST_DATABASE_URL pointing at a *_test database.
func openGuestRaceDB(t *testing.T) (*gorm.DB, *GuestService) {
	t.Helper()
	db, err := gorm.Open(postgres.Open(testutil.PgDSN(t)), &gorm.Config{})
	if err != nil {
		t.Fatalf("postgres open: %v", err)
	}
	// The test drops tables; never let it point at a real database.
	var dbName string
	if err := db.Raw("SELECT current_database()").Scan(&dbName).Error; err != nil {
		t.Fatalf("read database name: %v", err)
	}
	if !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing to drop tables in %q; point TEST_DATABASE_URL at a *_test database", dbName)
	}
	drop := func() {
		db.Exec("DROP TABLE IF EXISTS guest_records, guest_tombstones, applied_mutations, wedding_events CASCADE")
	}
	drop()
	t.Cleanup(drop)
	if err := db.AutoMigrate(&models.WeddingEvent{}, &models.GuestRecord{}, &models.GuestTombstone{}, &models.AppliedMutation{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db, NewGuestService(repository.NewGuestRepo(db), nil, db)
}

// seedGuestRace creates weddings A and B and returns a guest id neither owns.
func seedGuestRace(t *testing.T, db *gorm.DB) (guestID, weddingA, weddingB uuid.UUID) {
	t.Helper()
	guestID, weddingA, weddingB = uuid.New(), uuid.New(), uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: weddingA, Name: "A"}).Error)
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: weddingB, Name: "B"}).Error)
	return guestID, weddingA, weddingB
}

// seedLiveGuestA commits live guest X in weddingA.
func seedLiveGuestA(t *testing.T, db *gorm.DB, guestID, weddingA uuid.UUID) {
	t.Helper()
	testutil.NoErr(t, db.Create(&models.GuestRecord{
		ID: guestID, WeddingID: weddingA, Name: "X", Pax: 1, RSVP: "pending",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)
}

// beginGuestDeleteA deletes guestID in weddingA inside its own transaction and
// holds it open, as a slow commit would. It returns the transaction and the
// tombstone time it wrote.
func beginGuestDeleteA(t *testing.T, db *gorm.DB, guestID, weddingA uuid.UUID, at time.Time) *gorm.DB {
	t.Helper()
	tx := db.Begin()
	testutil.NoErr(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	testutil.NoErr(t, repository.LockWedding(tx, weddingA))
	testutil.NoErr(t, repository.NewGuestRepo(tx).Delete(t.Context(), guestID, weddingA, at))
	return tx
}

// waitForLockWaiter polls the cluster until another backend is blocked on a
// lock. It proves the race is real: B's insert is queued behind A's open delete
// before A commits, instead of A winning the race by luck.
func waitForLockWaiter(t *testing.T, db *gorm.DB) {
	t.Helper()
	const waitingSQL = `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
		  AND pid <> pg_backend_pid()`
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int64
		testutil.NoErr(t, db.Raw(waitingSQL).Scan(&waiting).Error)
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no backend waits on a lock within 5s: B's create was never queued behind A's delete")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestGuestTombstone_BothWeddingsKeepTheirTombstone is the reason a tombstone is
// keyed (guest_id, wedding_id): while A's delete of X is uncommitted, B creates
// its own X, and the two tombstones must coexist. A's replayed create of X must
// stay deleted, and B's delete of X must leave A's tombstone alone. Under the old
// single-column key B's delete upserts A's row, so X ends with one tombstone
// instead of two and the assertion below fails.
func TestGuestTombstone_BothWeddingsKeepTheirTombstone(t *testing.T) {
	db, svc := openGuestRaceDB(t)
	guestID, weddingA, weddingB := seedGuestRace(t, db)
	seedLiveGuestA(t, db, guestID, weddingA)
	aDeletedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	txA := beginGuestDeleteA(t, db, guestID, weddingA, aDeletedAt)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Create(t.Context(), &models.GuestRecord{
			ID: guestID, WeddingID: weddingB, Name: "X", Pax: 1, RSVP: "pending",
		})
		done <- err
	}()

	waitForLockWaiter(t, db)
	testutil.NoErr(t, txA.Commit().Error)
	select {
	case err := <-done:
		testutil.NoErr(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the create in B")
	}

	// A's own tombstone must still block a replay of A's create of X.
	_, err := svc.Create(t.Context(), &models.GuestRecord{
		ID: guestID, WeddingID: weddingA, Name: "X", Pax: 1, RSVP: "pending",
	})
	if !errors.Is(err, ErrGuestNotFound) {
		t.Fatalf("replayed create in A err = %v, want ErrGuestNotFound: the deleted guest came back", err)
	}
	var liveA int64
	testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ? AND wedding_id = ?", guestID, weddingA).Count(&liveA).Error)
	if liveA != 0 {
		t.Fatalf("guest rows for the id in A = %d, want 0", liveA)
	}

	// B deletes its own X: both tombstones must survive, A's untouched.
	testutil.NoErr(t, svc.Delete(t.Context(), guestID, weddingB))

	var tombstones []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", guestID).Find(&tombstones).Error)
	if len(tombstones) != 2 {
		t.Fatalf("tombstones for the id = %d, want 2 (one per wedding)", len(tombstones))
	}
	for _, tombstone := range tombstones {
		switch tombstone.WeddingID {
		case weddingA:
			if !tombstone.DeletedAt.Equal(aDeletedAt) {
				t.Fatalf("A's tombstone deleted_at = %s, want %s: B's delete moved it", tombstone.DeletedAt, aDeletedAt)
			}
		case weddingB:
		default:
			t.Fatalf("unexpected tombstone wedding %s", tombstone.WeddingID)
		}
	}
}
