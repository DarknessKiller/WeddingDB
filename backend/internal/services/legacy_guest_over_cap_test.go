package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"weddingdb/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// seedLegacyOverCapGuest stores a row the old schema allowed: notes past the
// cap that was added later. Writing through gorm skips create validation, which
// is how such a row ended up in the table.
func seedLegacyOverCapGuest(t *testing.T) (*GuestService, *gorm.DB, uuid.UUID, uuid.UUID, string) {
	t.Helper()
	svc, db, wid := newGuestSyncService(t)
	overCap := strings.Repeat("n", MaxNotesLen+1)
	gid := uuid.New()
	g := &models.GuestRecord{
		ID:        gid,
		WeddingID: wid,
		Name:      "Legacy Guest",
		Pax:       1,
		RSVP:      "no_response",
		Notes:     overCap,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := db.Create(g).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	return svc, db, wid, gid, overCap
}

func reloadGuest(t *testing.T, db *gorm.DB, gid uuid.UUID) models.GuestRecord {
	t.Helper()
	var got models.GuestRecord
	if err := db.First(&got, "id = ?", gid).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	return got
}

// TestLegacyOverCapGuestStaysWritable covers a row stored before the notes cap
// existed: a write that does not touch notes must not fail on the stored value.
func TestLegacyOverCapGuestStaysWritable(t *testing.T) {
	ctx := context.Background()

	t.Run("patch", func(t *testing.T) {
		svc, db, wid, gid, overCap := seedLegacyOverCapGuest(t)
		var patch GuestPatch
		if err := json.Unmarshal([]byte(`{"rsvp":"confirmed"}`), &patch); err != nil {
			t.Fatalf("patch: %v", err)
		}
		if _, err := svc.UpdatePatch(ctx, gid, wid, &patch); err != nil {
			t.Fatalf("update patch: %v", err)
		}
		got := reloadGuest(t, db, gid)
		if got.RSVP != "confirmed" {
			t.Errorf("RSVP = %q, want confirmed", got.RSVP)
		}
		if got.Notes != overCap {
			t.Errorf("notes changed: len %d, want %d", len(got.Notes), len(overCap))
		}
	})

	t.Run("checkin", func(t *testing.T) {
		svc, db, wid, gid, overCap := seedLegacyOverCapGuest(t)
		if _, err := svc.CheckIn(ctx, gid, wid, "arrived"); err != nil {
			t.Fatalf("checkin: %v", err)
		}
		got := reloadGuest(t, db, gid)
		if got.CheckedInAt == nil {
			t.Error("CheckedInAt is nil")
		}
		if got.Notes != overCap {
			t.Errorf("notes changed: len %d, want %d", len(got.Notes), len(overCap))
		}
	})

	t.Run("sync checkin", func(t *testing.T) {
		svc, db, wid, gid, overCap := seedLegacyOverCapGuest(t)
		var payload SyncPayload
		if err := json.Unmarshal([]byte(`{"notes":"arrived","angbaoAmt":100}`), &payload); err != nil {
			t.Fatalf("payload: %v", err)
		}
		res, err := svc.Sync(ctx, wid, []SyncMutation{{
			MutationID:      "legacy-checkin-1",
			Op:              SyncOpCheckIn,
			GuestID:         gid.String(),
			ClientUpdatedAt: time.Now(),
			Payload:         &payload,
		}})
		if err != nil {
			t.Fatalf("sync: %v", err)
		}
		if len(res) != 1 || res[0].Status != "applied" {
			t.Fatalf("sync result = %+v", res)
		}
		got := reloadGuest(t, db, gid)
		if got.CheckedInAt == nil {
			t.Error("CheckedInAt is nil")
		}
		if got.AngbaoAmt == nil || *got.AngbaoAmt != 100 {
			t.Errorf("AngbaoAmt = %v, want 100", got.AngbaoAmt)
		}
		if got.Notes != overCap {
			t.Errorf("notes changed: len %d, want %d", len(got.Notes), len(overCap))
		}
	})

	t.Run("create still rejects", func(t *testing.T) {
		svc, _, wid, _, overCap := seedLegacyOverCapGuest(t)
		_, err := svc.Create(ctx, &models.GuestRecord{
			WeddingID: wid,
			Name:      "New Guest",
			Pax:       1,
			RSVP:      "no_response",
			Notes:     overCap,
		})
		var lenErr FieldLenError
		if !errors.As(err, &lenErr) || lenErr.Field != "Notes" {
			t.Fatalf("create with over-cap notes: got %v, want Notes FieldLenError", err)
		}
	})

	t.Run("sync update", func(t *testing.T) {
		svc, db, wid, gid, overCap := seedLegacyOverCapGuest(t)
		var payload SyncPayload
		if err := json.Unmarshal([]byte(`{"rsvp":"declined"}`), &payload); err != nil {
			t.Fatalf("payload: %v", err)
		}
		res, err := svc.Sync(ctx, wid, []SyncMutation{{
			MutationID:      "legacy-1",
			Op:              SyncOpUpdate,
			GuestID:         gid.String(),
			ClientUpdatedAt: time.Now(),
			Payload:         &payload,
		}})
		if err != nil {
			t.Fatalf("sync: %v", err)
		}
		if len(res) != 1 || res[0].Status != "applied" {
			t.Fatalf("sync result = %+v", res)
		}
		got := reloadGuest(t, db, gid)
		if got.RSVP != "declined" {
			t.Errorf("RSVP = %q, want declined", got.RSVP)
		}
		if got.Notes != overCap {
			t.Errorf("notes changed: len %d, want %d", len(got.Notes), len(overCap))
		}
	})
}
