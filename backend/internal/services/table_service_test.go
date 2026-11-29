package services

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/testutil"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestTableDelete_PublishesUnassignedGuests covers fix 7: deleting a table
// must broadcast an "update" event per unassigned guest so other clients do
// not show ghosted seated guests.
// newTableTestDB opens an in-memory sqlite database with the two tables the
// table service touches.
func newTableTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("sqlite open: %v", err)
	}
	db.Exec(`CREATE TABLE guest_records (
		id TEXT PRIMARY KEY,
		wedding_id TEXT NOT NULL,
		name TEXT NOT NULL,
		name_pinyin TEXT,
		phone TEXT,
		email TEXT,
		pax INTEGER NOT NULL DEFAULT 1,
		table_id TEXT,
		seat_num INTEGER,
		rsvp TEXT DEFAULT 'no_response',
		checked_in_at DATETIME,
		notes TEXT,
		dietary TEXT,
		is_vip INTEGER,
		angbao_amt INTEGER,
		gift_item TEXT,
		field_times TEXT,
		created_at DATETIME,
		updated_at DATETIME
	)`)
	db.Exec(`CREATE TABLE banquet_tables (
		id TEXT PRIMARY KEY,
		wedding_id TEXT NOT NULL,
		name TEXT NOT NULL,
		capacity INTEGER,
		x REAL NOT NULL DEFAULT 0,
		y REAL NOT NULL DEFAULT 0,
		degree REAL NOT NULL DEFAULT 0,
		is_vip INTEGER,
		created_at DATETIME,
		updated_at DATETIME
	)`)
	return db
}

// TestTableDelete_PublishesUnassignedGuests covers fix 7: deleting a table
// must broadcast an "update" event per unassigned guest so other clients do
// not show ghosted seated guests.
func TestTableDelete_PublishesUnassignedGuests(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	hub := NewSSEHub(rdb)
	t.Cleanup(func() { hub.Shutdown(context.Background()) })

	db := newTableTestDB(t)

	wid := uuid.New()
	tableID := uuid.New()
	seat := 2
	guest := &models.GuestRecord{
		ID: uuid.New(), WeddingID: wid, Name: "Seated", Pax: 1,
		TableID: &tableID, SeatNum: &seat,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := db.Create(guest).Error; err != nil {
		t.Fatalf("seed guest: %v", err)
	}
	if err := db.Create(&models.BanquetTable{ID: tableID, WeddingID: wid, Name: "T1", Capacity: 8}).Error; err != nil {
		t.Fatalf("seed table: %v", err)
	}

	client, err := hub.Subscribe(context.Background(), wid, uuid.New())
	testutil.NoErr(t, err)

	svc := NewTableService(repository.NewTableRepo(db), hub, db)
	if err := svc.Delete(context.Background(), tableID, wid); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// Guest must be unassigned in the database.
	var got models.GuestRecord
	if err := db.First(&got, "id = ?", guest.ID).Error; err != nil {
		t.Fatalf("reload guest: %v", err)
	}
	if got.TableID != nil || got.SeatNum != nil {
		t.Fatalf("guest should be unassigned, got table=%v seat=%v", got.TableID, got.SeatNum)
	}

	// An SSE "update" event with cleared table/seat must reach subscribers.
	select {
	case raw := <-client.Chan:
		var ev GuestEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("parse event: %v", err)
		}
		if ev.Type != "update" {
			t.Fatalf("event type = %q, want \"update\"", ev.Type)
		}
		if ev.Guest == nil {
			t.Fatal("event payload missing guest")
		}
		if ev.Guest.TableID != nil || ev.Guest.SeatNum != nil {
			t.Fatalf("event guest should have nil table/seat, got table=%v seat=%v", ev.Guest.TableID, ev.Guest.SeatNum)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for unassign SSE event")
	}

	// Then the tables control event, so other devices refetch the table list.
	select {
	case raw := <-client.Chan:
		var ev GuestEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("parse event: %v", err)
		}
		if ev.Type != sseTablesType {
			t.Fatalf("event type = %q, want %q", ev.Type, sseTablesType)
		}
		if ev.Guest != nil {
			t.Fatalf("tables event must carry no guest payload, got %+v", ev.Guest)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tables SSE event")
	}
}

// A stored tableId group time ahead of this replica's clock must not stop the
// unseat: the table is being deleted, so skipping the merge left the guest with
// a table_id pointing at a table that no longer exists.
func TestTableDelete_UnseatsGuestWithFutureGroupTime(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	hub := NewSSEHub(rdb)
	t.Cleanup(func() { hub.Shutdown(context.Background()) })

	db := newTableTestDB(t)

	wid := uuid.New()
	tableID := uuid.New()
	seat := 2
	future := time.Now().Add(time.Hour)
	guest := &models.GuestRecord{
		ID: uuid.New(), WeddingID: wid, Name: "Skewed", Pax: 1,
		TableID: &tableID, SeatNum: &seat,
		FieldTimes: models.FieldTimes{groupTableID: future},
		CreatedAt:  time.Now().Add(-time.Hour), UpdatedAt: future,
	}
	if err := db.Create(guest).Error; err != nil {
		t.Fatalf("seed guest: %v", err)
	}
	if err := db.Create(&models.BanquetTable{ID: tableID, WeddingID: wid, Name: "T1", Capacity: 8}).Error; err != nil {
		t.Fatalf("seed table: %v", err)
	}

	svc := NewTableService(repository.NewTableRepo(db), hub, db)
	if err := svc.Delete(context.Background(), tableID, wid); err != nil {
		t.Fatalf("delete: %v", err)
	}

	var got models.GuestRecord
	if err := db.First(&got, "id = ?", guest.ID).Error; err != nil {
		t.Fatalf("reload guest: %v", err)
	}
	if got.TableID != nil || got.SeatNum != nil {
		t.Fatalf("guest still seated after table delete: table=%v seat=%v", got.TableID, got.SeatNum)
	}
	// Strictly after: a tie reads as a replay on both sides.
	if stored := got.FieldTimes[groupTableID]; !stored.After(future) {
		t.Fatalf("group time = %v, want it strictly after %v", stored, future)
	}
	if !got.UpdatedAt.After(guest.UpdatedAt) {
		t.Fatalf("updated_at = %v, want it strictly after %v", got.UpdatedAt, guest.UpdatedAt)
	}
}
