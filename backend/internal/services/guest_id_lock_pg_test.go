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

// seedGuestRace creates weddings A and B and returns the guest id and both
// wedding ids. The guest itself is seeded by the case, since some cases race a
// live row and others race an insert.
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
// holds it open, as a slow commit would.
func beginGuestDeleteA(t *testing.T, db *gorm.DB, guestID, weddingA uuid.UUID) *gorm.DB {
	t.Helper()
	tx := db.Begin()
	testutil.NoErr(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	testutil.NoErr(t, repository.LockWedding(tx, weddingA))
	testutil.NoErr(t, repository.LockGuestIDs(tx, guestID))
	testutil.NoErr(t, repository.NewGuestRepo(tx).Delete(t.Context(), guestID, weddingA, time.Now()))
	return tx
}

// beginGuestCreateA inserts guestID in weddingA inside its own transaction and
// holds it open, as a slow commit would.
func beginGuestCreateA(t *testing.T, db *gorm.DB, guestID, weddingA uuid.UUID) *gorm.DB {
	t.Helper()
	tx := db.Begin()
	testutil.NoErr(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	testutil.NoErr(t, repository.LockWedding(tx, weddingA))
	testutil.NoErr(t, repository.LockGuestIDs(tx, guestID))
	testutil.NoErr(t, repository.NewGuestRepo(tx).Create(t.Context(), &models.GuestRecord{
		ID: guestID, WeddingID: weddingA, Name: "X", Pax: 1, RSVP: "pending",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}))
	return tx
}

// waitForAdvisoryWaiter polls pg_locks on a pooled connection until another
// transaction is queued on a guest-id bucket lock. Waiting for that, instead of
// for a fixed sleep, is what makes the tests fail when a write path stops taking
// LockGuestIDs: a path without it never queues, and this reports it.
func waitForAdvisoryWaiter(t *testing.T, db *gorm.DB) {
	t.Helper()
	// pg_locks is cluster-wide, so the poll is scoped to this database and to
	// these locks: objsubid = 2 is the two-int4 form, whose classid is the
	// namespace and whose objid is the bucket.
	const waitingSQL = `SELECT count(*) FROM pg_locks
		WHERE locktype = 'advisory' AND NOT granted
		  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		  AND classid = ?::oid AND objsubid = 2`
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int64
		testutil.NoErr(t, db.Raw(waitingSQL, repository.GuestIDLockNamespace).Scan(&waiting).Error)
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no transaction queued on a guest-id bucket lock within 5s: the write path does not take LockGuestIDs")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestGuestCreate_CrossWeddingDeleteRace proves an online create waits for the
// guest-id lock before reading the id, so it sees the tombstone a delete in
// another wedding is committing and answers ErrGuestIDTaken instead of taking
// an id that wedding just deleted.
func TestGuestCreate_CrossWeddingDeleteRace(t *testing.T) {
	db, svc := openGuestRaceDB(t)
	guestID, weddingA, weddingB := seedGuestRace(t, db)
	seedLiveGuestA(t, db, guestID, weddingA)
	txA := beginGuestDeleteA(t, db, guestID, weddingA)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Create(t.Context(), &models.GuestRecord{
			ID: guestID, WeddingID: weddingB, Name: "X", Pax: 1, RSVP: "pending",
		})
		done <- err
	}()

	waitForAdvisoryWaiter(t, db)
	testutil.NoErr(t, txA.Commit().Error)

	select {
	case err := <-done:
		if !errors.Is(err, ErrGuestIDTaken) {
			t.Fatalf("create err = %v, want ErrGuestIDTaken", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the create in B")
	}

	assertGuestIDStillWeddingAs(t, db, guestID, weddingA, weddingB)
}

// TestSyncCreate_CrossWeddingDeleteRace proves the offline create path takes
// the same guest-id lock, so a queued create of an id another wedding is
// deleting fails as non-retryable instead of taking the id.
func TestSyncCreate_CrossWeddingDeleteRace(t *testing.T) {
	db, svc := openGuestRaceDB(t)
	guestID, weddingA, weddingB := seedGuestRace(t, db)
	seedLiveGuestA(t, db, guestID, weddingA)
	txA := beginGuestDeleteA(t, db, guestID, weddingA)

	type syncOut struct {
		res []SyncResult
		err error
	}
	done := make(chan syncOut, 1)
	go func() {
		res, err := svc.Sync(t.Context(), weddingB, []SyncMutation{{
			Op:              SyncOpCreate,
			GuestID:         guestID.String(),
			ClientUpdatedAt: time.Now(),
			Payload:         &SyncPayload{Name: "X", Pax: 1},
		}})
		done <- syncOut{res: res, err: err}
	}()

	waitForAdvisoryWaiter(t, db)
	testutil.NoErr(t, txA.Commit().Error)

	select {
	case out := <-done:
		testutil.NoErr(t, out.err)
		if len(out.res) != 1 {
			t.Fatalf("results = %d, want 1", len(out.res))
		}
		if out.res[0].Status != "failed" {
			t.Fatalf("status = %q (%s), want failed", out.res[0].Status, out.res[0].Reason)
		}
		if out.res[0].Reason != ErrGuestIDTaken.Error() {
			t.Fatalf("reason = %q, want %q", out.res[0].Reason, ErrGuestIDTaken.Error())
		}
		if out.res[0].Retryable == nil || *out.res[0].Retryable {
			t.Fatalf("retryable = %v, want false: replaying cannot free the id", out.res[0].Retryable)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the sync create in B")
	}

	assertGuestIDStillWeddingAs(t, db, guestID, weddingA, weddingB)
}

// TestSyncDelete_CrossWeddingCreateRace proves the offline delete path takes the
// guest-id lock too: B's sync delete of an id A is inserting waits for A's
// uncommitted create, then finds A's live row and writes no tombstone. Without
// the lock B misses the insert, tombstones the id for itself, and both survive:
// a live guest in A and a tombstone in B.
func TestSyncDelete_CrossWeddingCreateRace(t *testing.T) {
	db, svc := openGuestRaceDB(t)
	guestID, weddingA, weddingB := seedGuestRace(t, db)
	txA := beginGuestCreateA(t, db, guestID, weddingA)

	type syncOut struct {
		res []SyncResult
		err error
	}
	done := make(chan syncOut, 1)
	go func() {
		res, err := svc.Sync(t.Context(), weddingB, []SyncMutation{{
			Op:              SyncOpDelete,
			GuestID:         guestID.String(),
			ClientUpdatedAt: time.Now(),
		}})
		done <- syncOut{res: res, err: err}
	}()

	waitForAdvisoryWaiter(t, db)
	testutil.NoErr(t, txA.Commit().Error)

	select {
	case out := <-done:
		testutil.NoErr(t, out.err)
		if len(out.res) != 1 || out.res[0].Status != "applied" {
			t.Fatalf("results = %v, want one applied result", out.res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the sync delete in B")
	}

	// B must not have tombstoned the id for itself: that tombstone would outlive
	// A's live row and let a later delete of B's wedding drop A's guest.
	var tombstones []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", guestID).Find(&tombstones).Error)
	if len(tombstones) != 0 {
		t.Fatalf("tombstones for the id = %d, want 0: B tombstoned an id A just inserted", len(tombstones))
	}
	var liveA int64
	testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ? AND wedding_id = ?", guestID, weddingA).Count(&liveA).Error)
	if liveA != 1 {
		t.Fatalf("guest rows for the id in A = %d, want 1", liveA)
	}
}

// assertGuestIDStillWeddingAs checks guestID has no live row and one tombstone
// owned by weddingA, not weddingB.
func assertGuestIDStillWeddingAs(t *testing.T, db *gorm.DB, guestID, weddingA, weddingB uuid.UUID) {
	t.Helper()
	var live int64
	testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ?", guestID).Count(&live).Error)
	if live != 0 {
		t.Fatalf("guest rows for the id = %d, want 0: B took an id A deleted", live)
	}
	var tombstones []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", guestID).Find(&tombstones).Error)
	if len(tombstones) != 1 {
		t.Fatalf("tombstones for the id = %d, want 1", len(tombstones))
	}
	if tombstones[0].WeddingID != weddingA {
		t.Fatalf("tombstone wedding = %s, want %s (not B %s)", tombstones[0].WeddingID, weddingA, weddingB)
	}
}
