package repository

import (
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestGuestRepoDelete_TombstoneKeepsItsWedding holds the invariant that a
// tombstone never changes wedding: guest ids are global, so a delete in one
// wedding must not rewrite another wedding's tombstone, which would drop that
// wedding's delete and let its queued offline create bring the guest back.
func TestGuestRepoDelete_TombstoneKeepsItsWedding(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("sqlite open: %v", err)
	}
	testutil.NoErr(t, db.Exec(`CREATE TABLE guest_records (id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL)`).Error)
	testutil.NoErr(t, db.Exec(`CREATE TABLE guest_tombstones (
		guest_id TEXT PRIMARY KEY,
		wedding_id TEXT NOT NULL,
		deleted_at DATETIME NOT NULL
	)`).Error)

	repo := NewGuestRepo(db)
	ctx := t.Context()
	id, weddingA, weddingB := uuid.New(), uuid.New(), uuid.New()
	firstDelete := time.Now().Add(-time.Hour).UTC()
	testutil.NoErr(t, db.Create(&models.GuestTombstone{GuestID: id, WeddingID: weddingA, DeletedAt: firstDelete}).Error)

	// A delete in another wedding leaves A's tombstone alone.
	testutil.NoErr(t, repo.Delete(ctx, id, weddingB, time.Now().UTC()))

	var stored []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", id).Find(&stored).Error)
	if len(stored) != 1 {
		t.Fatalf("tombstones for the id = %d, want 1", len(stored))
	}
	if stored[0].WeddingID != weddingA {
		t.Fatalf("tombstone wedding = %s, want %s: a delete moved another wedding's tombstone", stored[0].WeddingID, weddingA)
	}
	if !stored[0].DeletedAt.Equal(firstDelete) {
		t.Fatalf("tombstone deleted_at = %s, want %s", stored[0].DeletedAt, firstDelete)
	}

	// The owning wedding's own re-delete must still move deleted_at forward.
	secondDelete := time.Now().UTC()
	testutil.NoErr(t, repo.Delete(ctx, id, weddingA, secondDelete))

	testutil.NoErr(t, db.Where("guest_id = ?", id).Find(&stored).Error)
	if len(stored) != 1 {
		t.Fatalf("tombstones for the id = %d, want 1", len(stored))
	}
	if stored[0].WeddingID != weddingA {
		t.Fatalf("tombstone wedding = %s, want %s", stored[0].WeddingID, weddingA)
	}
	if !stored[0].DeletedAt.Equal(secondDelete) {
		t.Fatalf("tombstone deleted_at = %s, want the re-delete's %s", stored[0].DeletedAt, secondDelete)
	}
}
