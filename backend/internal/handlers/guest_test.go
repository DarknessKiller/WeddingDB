package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"
	"weddingdb/internal/utils"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// An online edit that carries X-Mutation-Id records it in the write's own
// transaction, so the offline queue's replay of that same edit is answered as
// already applied instead of landing again at a pre-attempt client time.
func TestGuestUpdate_RecordsMutationID(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	for _, stmt := range []string{
		`CREATE TABLE guest_records (
			id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
			name_pinyin TEXT, email TEXT, pax INTEGER NOT NULL DEFAULT 1,
			table_id TEXT, seat_num INTEGER, rsvp TEXT DEFAULT 'no_response',
			checked_in_at DATETIME, notes TEXT, dietary TEXT, is_vip INTEGER,
			angbao_amt INTEGER, gift_item TEXT, field_times TEXT,
			created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE banquet_tables (
			id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
			capacity INTEGER, x REAL NOT NULL DEFAULT 0, y REAL NOT NULL DEFAULT 0,
			degree REAL NOT NULL DEFAULT 0, is_vip INTEGER,
			created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE applied_mutations (
			wedding_id TEXT NOT NULL, mutation_id TEXT NOT NULL,
			applied_at DATETIME NOT NULL, PRIMARY KEY (wedding_id, mutation_id))`,
	} {
		testutil.NoErr(t, db.Exec(stmt).Error)
	}

	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Put(s, "/api/weddings/{wid}/guests/{id}", NewGuestHandler(svc).Update)

	wid := uuid.New()
	guest := &models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Alice", Pax: 1, RSVP: "pending"}
	testutil.NoErr(t, db.Create(guest).Error)

	req := httptest.NewRequest(http.MethodPut,
		"/api/weddings/"+utils.EncodeUUID(wid)+"/guests/"+utils.EncodeUUID(guest.ID),
		strings.NewReader(`{"name":"Bob"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mutation-Id", "m1")
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body %s", rec.Code, rec.Body.String())
	}
	var applied int64
	testutil.NoErr(t, db.Model(&models.AppliedMutation{}).
		Where("wedding_id = ? AND mutation_id = ?", wid, "m1").Count(&applied).Error)
	if applied != 1 {
		t.Fatalf("applied_mutations rows = %d, want 1", applied)
	}
}

// A client without the header keeps working: it writes, and records no id.
func TestGuestUpdate_MutationIDIsOptional(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	for _, stmt := range []string{
		`CREATE TABLE guest_records (
			id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
			name_pinyin TEXT, email TEXT, pax INTEGER NOT NULL DEFAULT 1,
			table_id TEXT, seat_num INTEGER, rsvp TEXT DEFAULT 'no_response',
			checked_in_at DATETIME, notes TEXT, dietary TEXT, is_vip INTEGER,
			angbao_amt INTEGER, gift_item TEXT, field_times TEXT,
			created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE banquet_tables (
			id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
			capacity INTEGER, x REAL NOT NULL DEFAULT 0, y REAL NOT NULL DEFAULT 0,
			degree REAL NOT NULL DEFAULT 0, is_vip INTEGER,
			created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE applied_mutations (
			wedding_id TEXT NOT NULL, mutation_id TEXT NOT NULL,
			applied_at DATETIME NOT NULL, PRIMARY KEY (wedding_id, mutation_id))`,
	} {
		testutil.NoErr(t, db.Exec(stmt).Error)
	}

	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Put(s, "/api/weddings/{wid}/guests/{id}", NewGuestHandler(svc).Update)

	wid := uuid.New()
	guest := &models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Alice", Pax: 1, RSVP: "pending"}
	testutil.NoErr(t, db.Create(guest).Error)

	req := httptest.NewRequest(http.MethodPut,
		"/api/weddings/"+utils.EncodeUUID(wid)+"/guests/"+utils.EncodeUUID(guest.ID),
		strings.NewReader(`{"name":"Bob"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body %s", rec.Code, rec.Body.String())
	}
	var applied int64
	testutil.NoErr(t, db.Model(&models.AppliedMutation{}).Count(&applied).Error)
	if applied != 0 {
		t.Fatalf("applied_mutations rows = %d, want 0 without the header", applied)
	}
}

// A seat write records the id its queued replay will use, so a seat move that
// landed with a lost response is not re-applied by the later sync batch.
func TestGuestSeat_RecordsMutationID(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	for _, stmt := range []string{
		`CREATE TABLE guest_records (
			id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
			name_pinyin TEXT, email TEXT, pax INTEGER NOT NULL DEFAULT 1,
			table_id TEXT, seat_num INTEGER, rsvp TEXT DEFAULT 'no_response',
			checked_in_at DATETIME, notes TEXT, dietary TEXT, is_vip INTEGER,
			angbao_amt INTEGER, gift_item TEXT, field_times TEXT,
			created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE banquet_tables (
			id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
			capacity INTEGER, x REAL NOT NULL DEFAULT 0, y REAL NOT NULL DEFAULT 0,
			degree REAL NOT NULL DEFAULT 0, is_vip INTEGER,
			created_at DATETIME, updated_at DATETIME)`,
		`CREATE TABLE applied_mutations (
			wedding_id TEXT NOT NULL, mutation_id TEXT NOT NULL,
			applied_at DATETIME NOT NULL, PRIMARY KEY (wedding_id, mutation_id))`,
	} {
		testutil.NoErr(t, db.Exec(stmt).Error)
	}

	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	h := NewGuestHandler(svc)
	fuego.Post(s, "/api/weddings/{wid}/guests/{id}/seat", h.AssignSeat)
	fuego.Delete(s, "/api/weddings/{wid}/guests/{id}/seat", h.UnassignSeat)

	wid := uuid.New()
	tid := uuid.New()
	testutil.NoErr(t, db.Create(&models.BanquetTable{ID: tid, WeddingID: wid, Name: "T1", Capacity: 8}).Error)
	guest := &models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Alice", Pax: 1, RSVP: "pending"}
	testutil.NoErr(t, db.Create(guest).Error)
	path := "/api/weddings/" + utils.EncodeUUID(wid) + "/guests/" + utils.EncodeUUID(guest.ID) + "/seat"

	assign := httptest.NewRequest(http.MethodPost, path,
		strings.NewReader(`{"tableId":"`+utils.EncodeUUID(tid)+`","seatNum":1}`))
	assign.Header.Set("Content-Type", "application/json")
	assign.Header.Set("X-Mutation-Id", "s1")
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, assign)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("assign status = %d, want 204, body %s", rec.Code, rec.Body.String())
	}

	unassign := httptest.NewRequest(http.MethodDelete, path, nil)
	unassign.Header.Set("X-Mutation-Id", "s2")
	rec = httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, unassign)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unassign status = %d, want 204, body %s", rec.Code, rec.Body.String())
	}

	for _, id := range []string{"s1", "s2"} {
		var applied int64
		testutil.NoErr(t, db.Model(&models.AppliedMutation{}).
			Where("wedding_id = ? AND mutation_id = ?", wid, id).Count(&applied).Error)
		if applied != 1 {
			t.Fatalf("applied_mutations rows for %s = %d, want 1", id, applied)
		}
	}
}
