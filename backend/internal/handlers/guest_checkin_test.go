package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"
	"weddingdb/internal/utils"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TestCheckIn_ReadBackFailureStillAnswersCommittedRow proves a check-in that
// committed answers 200 with the committed row: the response no longer depends
// on a read back after the write, which used to turn a landed check-in into a
// 500 and a retry into a bogus "already checked in" conflict.
func TestCheckIn_ReadBackFailureStillAnswersCommittedRow(t *testing.T) {
	db := newSQLite(t, `CREATE TABLE guest_records (
		id TEXT PRIMARY KEY, wedding_id TEXT NOT NULL, name TEXT NOT NULL,
		name_pinyin TEXT, email TEXT, pax INTEGER NOT NULL DEFAULT 1,
		table_id TEXT, seat_num INTEGER, rsvp TEXT DEFAULT 'no_response',
		checked_in_at DATETIME, notes TEXT, dietary TEXT, is_vip INTEGER,
		angbao_amt INTEGER, gift_item TEXT, field_times TEXT,
		created_at DATETIME, updated_at DATETIME)`)

	wid := uuid.New()
	guest := &models.GuestRecord{
		ID: uuid.New(), WeddingID: wid, Name: "Arriving", Pax: 2, RSVP: "pending", Notes: "keep",
	}
	testutil.NoErr(t, db.Create(guest).Error)

	// Fail any guest read after the one the check-in itself makes. The write
	// has committed by then, so the handler must not read the row back.
	var failReadBack atomic.Bool
	var reads atomic.Int32
	testutil.NoErr(t, db.Callback().Query().Before("gorm:query").Register("fail_read_back", func(tx *gorm.DB) {
		if !failReadBack.Load() {
			return
		}
		if _, ok := tx.Statement.Dest.(*models.GuestRecord); ok && reads.Add(1) > 1 {
			tx.AddError(errors.New("read back failed")) //nolint:errcheck // AddError echoes the error just added
		}
	}))

	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/weddings/{wid}/guests/{id}/checkin", NewGuestHandler(svc).CheckIn)

	req := httptest.NewRequest(http.MethodPost,
		"/api/weddings/"+utils.EncodeUUID(wid)+"/guests/"+utils.EncodeUUID(guest.ID)+"/checkin",
		strings.NewReader(`{"notes":"came late"}`))
	req.Header.Set("Content-Type", "application/json")
	failReadBack.Store(true)
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)
	failReadBack.Store(false)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a committed check-in, body %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	testutil.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &got))
	if got["checkedInAt"] == nil {
		t.Fatalf("response must carry the committed check-in, got %v", got)
	}
	if got["notes"] != "keep\ncame late" || got["rsvp"] != "confirmed" || got["pax"] != float64(2) {
		t.Fatalf("response = %v, want the merged row", got)
	}

	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", guest.ID).Error)
	if stored.CheckedInAt == nil || stored.RSVP != "confirmed" {
		t.Fatalf("stored row = checkedInAt %v rsvp %q, want the check-in committed", stored.CheckedInAt, stored.RSVP)
	}
}

func newCheckInServer(t *testing.T, db *gorm.DB) *fuego.Server {
	t.Helper()
	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/weddings/{wid}/guests/{id}/checkin", NewGuestHandler(svc).CheckIn)
	return s
}

func serveCheckIn(t *testing.T, s *fuego.Server, wid, guestID uuid.UUID, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	path := "/api/weddings/" + utils.EncodeUUID(wid) + "/guests/" + utils.EncodeUUID(guestID) + "/checkin"
	if body == "" {
		req = httptest.NewRequest(http.MethodPost, path, nil)
	} else {
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)
	return rec
}

// TestCheckIn_NoBodyStillChecksIn pins the optional body: an older client that
// sends none gets the guest checked in without notes.
func TestCheckIn_NoBodyStillChecksIn(t *testing.T) {
	db := newSQLite(t, guestRecordsDDL)
	wid := uuid.New()
	guest := &models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Arriving", Pax: 2, RSVP: "pending"}
	testutil.NoErr(t, db.Create(guest).Error)

	if rec := serveCheckIn(t, newCheckInServer(t, db), wid, guest.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for an empty body, body %s", rec.Code, rec.Body.String())
	}
	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", guest.ID).Error)
	if stored.CheckedInAt == nil {
		t.Fatal("empty-body check-in did not write checked_in_at")
	}
}

// TestCheckIn_InvalidBodyIs400 pins that an undecodable body is refused instead
// of silently dropping the note and checking the guest in anyway.
func TestCheckIn_InvalidBodyIs400(t *testing.T) {
	db := newSQLite(t, guestRecordsDDL)
	wid := uuid.New()
	guest := &models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Arriving", Pax: 2, RSVP: "pending"}
	testutil.NoErr(t, db.Create(guest).Error)

	if rec := serveCheckIn(t, newCheckInServer(t, db), wid, guest.ID, `{"notes":123}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a non-string note, body %s", rec.Code, rec.Body.String())
	}
	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", guest.ID).Error)
	if stored.CheckedInAt != nil {
		t.Fatalf("rejected check-in wrote checked_in_at = %v", stored.CheckedInAt)
	}
}

// TestCheckIn_UnknownFieldIs400 pins that a misspelled note key is refused
// instead of checking the guest in with the only payload the route has dropped.
func TestCheckIn_UnknownFieldIs400(t *testing.T) {
	db := newSQLite(t, guestRecordsDDL)
	wid := uuid.New()
	guest := &models.GuestRecord{
		ID: uuid.New(), WeddingID: wid, Name: "Arriving", Pax: 2, RSVP: "pending", Notes: "keep",
	}
	testutil.NoErr(t, db.Create(guest).Error)

	if rec := serveCheckIn(t, newCheckInServer(t, db), wid, guest.ID, `{"note":"came late"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unknown note key, body %s", rec.Code, rec.Body.String())
	}
	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", guest.ID).Error)
	if stored.CheckedInAt != nil {
		t.Fatalf("rejected check-in wrote checked_in_at = %v", stored.CheckedInAt)
	}
	if stored.Notes != "keep" {
		t.Fatalf("rejected check-in changed notes to %q", stored.Notes)
	}
}

// A note the text validator refuses (a NUL byte) is a client error: a 500 made
// the client retry a check-in that can never succeed.
func TestCheckIn_UndecodableNoteIs400(t *testing.T) {
	db := newSQLite(t, guestRecordsDDL)
	wid := uuid.New()
	guest := &models.GuestRecord{
		ID: uuid.New(), WeddingID: wid, Name: "Arriving", Pax: 2, RSVP: "pending",
	}
	testutil.NoErr(t, db.Create(guest).Error)

	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/weddings/{wid}/guests/{id}/checkin", NewGuestHandler(svc).CheckIn)

	req := httptest.NewRequest(http.MethodPost,
		"/api/weddings/"+utils.EncodeUUID(wid)+"/guests/"+utils.EncodeUUID(guest.ID)+"/checkin",
		strings.NewReader("{\"notes\":\"a\\u0000b\"}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a NUL note, body %s", rec.Code, rec.Body.String())
	}
	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", guest.ID).Error)
	if stored.CheckedInAt != nil {
		t.Fatalf("rejected check-in wrote checked_in_at = %v", stored.CheckedInAt)
	}
}
