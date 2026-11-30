package services

import (
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
)

// A re-sent import chunk must not fail because another wedding still holds a
// tombstone for an id this wedding already has live: the guest is already here,
// so it is skipped, not taken.
func TestBulkCreate_SkipsOwnGuestHoldingForeignTombstone(t *testing.T) {
	svc, db, weddingB := newGuestSyncService(t)
	ctx := t.Context()
	guestID, weddingA := uuid.New(), uuid.New()
	testutil.NoErr(t, db.Create(&models.GuestRecord{
		ID: guestID, WeddingID: weddingB, Name: "X", Pax: 1, RSVP: "pending",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)
	testutil.NoErr(t, db.Create(&models.GuestTombstone{
		GuestID: guestID, WeddingID: weddingA, DeletedAt: time.Now().UTC(),
	}).Error)

	newID := uuid.New()
	created, err := svc.BulkCreate(ctx, []models.GuestRecord{
		{ID: guestID, WeddingID: weddingB, Name: "X", Pax: 1},
		{ID: newID, WeddingID: weddingB, Name: "Y", Pax: 2},
	})
	testutil.NoErr(t, err)
	if created != 1 {
		t.Fatalf("created = %d, want 1: only the new row is inserted", created)
	}
	var liveB int64
	testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ? AND wedding_id = ?", guestID, weddingB).Count(&liveB).Error)
	if liveB != 1 {
		t.Fatalf("live rows for the id in B = %d, want 1", liveB)
	}
	if _, err := svc.Get(ctx, newID, weddingB); err != nil {
		t.Fatalf("new row missing after import: %v", err)
	}
	var tombstones []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", guestID).Find(&tombstones).Error)
	if len(tombstones) != 1 || tombstones[0].WeddingID != weddingA {
		t.Fatalf("tombstones = %v, want the untouched one owned by %s", tombstones, weddingA)
	}
}

// A sync delete of an id another wedding owns still records this wedding's
// tombstone. Without it, deleting the owning wedding later leaves this wedding's
// queued create free to resurrect the guest.
func TestSyncDelete_MissingRowTombstonesLocally(t *testing.T) {
	svc, db, weddingA := newGuestSyncService(t)
	ctx := t.Context()
	guestID, weddingB := uuid.New(), uuid.New()
	testutil.NoErr(t, db.Create(&models.GuestRecord{
		ID: guestID, WeddingID: weddingB, Name: "X", Pax: 1, RSVP: "pending",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)

	res, err := svc.Sync(ctx, weddingA, []SyncMutation{{
		Op:              SyncOpDelete,
		GuestID:         guestID.String(),
		ClientUpdatedAt: time.Now(),
	}})
	testutil.NoErr(t, err)
	if len(res) != 1 || res[0].Status != "applied" {
		t.Fatalf("results = %v, want one applied result", res)
	}

	var tombstones []models.GuestTombstone
	testutil.NoErr(t, db.Where("guest_id = ?", guestID).Find(&tombstones).Error)
	if len(tombstones) != 1 {
		t.Fatalf("tombstones for the id = %d, want 1", len(tombstones))
	}
	if tombstones[0].WeddingID != weddingA {
		t.Fatalf("tombstone wedding = %s, want %s", tombstones[0].WeddingID, weddingA)
	}
	var liveB int64
	testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ? AND wedding_id = ?", guestID, weddingB).Count(&liveB).Error)
	if liveB != 1 {
		t.Fatalf("live rows for the id in B = %d, want 1: the delete touched another wedding's guest", liveB)
	}
}
