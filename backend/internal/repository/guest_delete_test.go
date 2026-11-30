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

// TestGuestRepoDelete_KeepsPerWeddingTombstone holds the invariant that each
// wedding keeps its own tombstone for a guest id: a delete in one wedding must
// not touch another wedding's tombstone, or that wedding's queued offline
// create could bring the deleted guest back.
func TestGuestRepoDelete_KeepsPerWeddingTombstone(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("sqlite open: %v", err)
	}
	testutil.NoErr(t, db.Exec(`CREATE TABLE guest_records (id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL)`).Error)
	testutil.NoErr(t, db.Exec(`CREATE TABLE guest_tombstones (
		guest_id TEXT NOT NULL,
		wedding_id TEXT NOT NULL,
		deleted_at DATETIME NOT NULL,
		PRIMARY KEY (guest_id, wedding_id)
	)`).Error)

	repo := NewGuestRepo(db)
	ctx := t.Context()
	id, weddingA, weddingB := uuid.New(), uuid.New(), uuid.New()
	firstDelete := time.Now().Add(-time.Hour).UTC()
	testutil.NoErr(t, db.Create(&models.GuestTombstone{GuestID: id, WeddingID: weddingA, DeletedAt: firstDelete}).Error)

	// A delete in another wedding adds its own row and leaves A's alone.
	testutil.NoErr(t, repo.Delete(ctx, id, weddingB, time.Now().UTC()))

	var stored []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", id).Order("wedding_id").Find(&stored).Error)
	if len(stored) != 2 {
		t.Fatalf("tombstones for the id = %d, want 2 (one per wedding)", len(stored))
	}
	aTombstone, ok := findTombstone(stored, weddingA)
	if !ok {
		t.Fatalf("no tombstone for wedding %s after a delete in wedding %s", weddingA, weddingB)
	}
	if !aTombstone.DeletedAt.Equal(firstDelete) {
		t.Fatalf("tombstone deleted_at = %s, want %s: another wedding's delete moved it", aTombstone.DeletedAt, firstDelete)
	}

	// The owning wedding's own re-delete must still move its deleted_at forward.
	secondDelete := time.Now().UTC()
	testutil.NoErr(t, repo.Delete(ctx, id, weddingA, secondDelete))

	testutil.NoErr(t, db.Where("guest_id = ?", id).Order("wedding_id").Find(&stored).Error)
	if len(stored) != 2 {
		t.Fatalf("tombstones for the id = %d, want 2", len(stored))
	}
	aTombstone, ok = findTombstone(stored, weddingA)
	if !ok {
		t.Fatalf("no tombstone for wedding %s after its re-delete", weddingA)
	}
	if !aTombstone.DeletedAt.Equal(secondDelete) {
		t.Fatalf("tombstone deleted_at = %s, want the re-delete's %s", aTombstone.DeletedAt, secondDelete)
	}
}

func findTombstone(tombstones []models.GuestTombstone, weddingID uuid.UUID) (models.GuestTombstone, bool) {
	for _, t := range tombstones {
		if t.WeddingID == weddingID {
			return t, true
		}
	}
	return models.GuestTombstone{}, false
}
