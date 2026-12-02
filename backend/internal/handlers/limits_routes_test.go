package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"weddingdb/internal/middleware"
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

// These tests exercise the real Fuego routes for caps enforced only in the
// handler, where no service-level rejection exists to fall back on.

func TestTableCreate_NameAndCapacityBounds(t *testing.T) {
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
		weddingEventsDDL,
	} {
		testutil.NoErr(t, db.Exec(stmt).Error)
	}
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)

	svc := services.NewTableService(repository.NewTableRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/weddings/{wid}/tables", NewTableHandler(svc).Create)
	fuego.Put(s, "/api/weddings/{wid}/tables/{id}", NewTableHandler(svc).Update)
	var postCap func(string, int) *httptest.ResponseRecorder

	post := func(name string) *httptest.ResponseRecorder {
		return postCap(name, 8)
	}
	postCap = func(name string, capacity int) *httptest.ResponseRecorder {
		body := `{"name":"` + name + `","capacity":` + strconv.Itoa(capacity) + `}`
		req := httptest.NewRequest(http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/tables", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := post(strings.Repeat("a", services.MaxTableNameLen+1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("101-char table name status = %d, body %s", rec.Code, rec.Body.String())
	}
	if rec := post(strings.Repeat("a", services.MaxTableNameLen)); rec.Code != http.StatusCreated {
		t.Fatalf("100-char table name status = %d, body %s", rec.Code, rec.Body.String())
	}
	if rec := postCap("Big", services.MaxTableCapacity+1); rec.Code != http.StatusBadRequest {
		t.Fatalf("capacity %d status = %d, body %s", services.MaxTableCapacity+1, rec.Code, rec.Body.String())
	}
	if rec := postCap("Max", services.MaxTableCapacity); rec.Code != http.StatusCreated {
		t.Fatalf("capacity %d status = %d, body %s", services.MaxTableCapacity, rec.Code, rec.Body.String())
	}
	// Layout save requires X/Y in 0-100; a table stored outside it blocks every save.
	req := httptest.NewRequest(http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/tables",
		strings.NewReader(`{"name":"Far","capacity":8,"x":150,"y":10}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("x=150 status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Degree has the same bound layout save enforces: the SPA re-sends every
	// table's degree on each save, so one stored table past it blocks them all.
	send := func(method, url, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec
	}
	tablesURL := "/api/weddings/" + utils.EncodeUUID(wid) + "/tables"
	if rec := send(http.MethodPost, tablesURL, `{"name":"Spin","capacity":8,"degree":100001}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("degree 100001 create status = %d, body %s", rec.Code, rec.Body.String())
	}
	var spun int64
	testutil.NoErr(t, db.Model(&models.BanquetTable{}).Where("wedding_id = ? AND name = ?", wid, "Spin").Count(&spun).Error)
	if spun != 0 {
		t.Fatalf("rejected create stored %d rows, want 0", spun)
	}

	created := send(http.MethodPost, tablesURL, `{"name":"Spin","capacity":8}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("plain create status = %d, body %s", created.Code, created.Body.String())
	}
	// The sqlite DDL carries no id default, so seed the row to update directly.
	tableID := uuid.New()
	testutil.NoErr(t, db.Create(&models.BanquetTable{ID: tableID, WeddingID: wid, Name: "Spin", Capacity: 8}).Error)
	putURL := tablesURL + "/" + utils.EncodeUUID(tableID)
	if rec := send(http.MethodPut, putURL, `{"name":"Spin","capacity":8,"degree":-100001}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("degree -100001 update status = %d, body %s", rec.Code, rec.Body.String())
	}
	var stored models.BanquetTable
	testutil.NoErr(t, db.First(&stored, "id = ?", tableID).Error)
	if stored.Degree != 0 {
		t.Fatalf("rejected update stored degree %v, want 0", stored.Degree)
	}
}

func TestKioskSettings_VenueNameBounds(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE wedding_events (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, date DATETIME,
		venue_name TEXT, venue_address TEXT, kiosk_description TEXT,
		kiosk_logo_url TEXT, kiosk_background_url TEXT,
		kiosk_background_blur INTEGER DEFAULT 0, kiosk_background_size TEXT,
		kiosk_background_pos_x TEXT, kiosk_background_pos_y TEXT,
		kiosk_logo_size TEXT, kiosk_logo_pos_x TEXT, kiosk_logo_pos_y TEXT,
		show_seat_numbers INTEGER DEFAULT 1, kiosk_idle_reset_seconds INTEGER DEFAULT 0,
		hall_width INTEGER DEFAULT 860, hall_height INTEGER DEFAULT 1000,
		created_at DATETIME, updated_at DATETIME)`).Error)

	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)

	ws := services.NewWeddingService(repository.NewWeddingRepo(db))
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Put(s, "/api/weddings/{id}/kiosk", NewWeddingHandler(ws, repository.NewAdminRepo(db)).UpdateKioskSettings)

	put := func(venueName string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut,
			"/api/weddings/"+utils.EncodeUUID(wid)+"/kiosk",
			strings.NewReader(`{"venueName":"`+venueName+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), middleware.RoleKey, "admin"))
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := put(strings.Repeat("a", services.MaxVenueNameLen+1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("501-char venue name status = %d, body %s", rec.Code, rec.Body.String())
	}
	if rec := put(strings.Repeat("a", services.MaxVenueNameLen)); rec.Code != http.StatusOK {
		t.Fatalf("500-char venue name status = %d, body %s", rec.Code, rec.Body.String())
	}
}

// The stored total caps a create-only save even with no known ids: every stored
// element is deleted, so 201 creates on an empty hall would leave 201.
func TestLayoutSave_ElementCountCap(t *testing.T) {
	const hallElementsDDL = `CREATE TABLE hall_elements (
		id TEXT PRIMARY KEY, wedding_id TEXT, type TEXT, x REAL, y REAL, degree REAL,
		width REAL, height REAL, name TEXT, color TEXT, text_color TEXT, stroke_color TEXT,
		opacity REAL, z_index INTEGER, created_at DATETIME, updated_at DATETIME)`
	tests := []struct {
		name  string
		count int
		code  int
	}{
		{name: "at the cap", count: services.MaxLayoutElements, code: http.StatusNoContent},
		{name: "past the cap", count: services.MaxLayoutElements + 1, code: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newSQLite(t, weddingEventsDDL, hallElementsDDL)
			wid := uuid.New()
			testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)
			s := fuego.NewServer(fuego.WithoutStartupMessages())
			fuego.Patch(s, "/api/weddings/{wid}/layout",
				NewLayoutHandler(services.NewLayoutService(repository.NewLayoutRepo(db), nil), nil, nil).Save)

			items := make([]string, 0, tt.count)
			for range tt.count {
				items = append(items, `{"type":"box","x":10,"y":10,"width":10,"height":10}`)
			}
			body := `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` + strings.Join(items, ",") + `]}`
			rec := doJSON(t, s, http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(wid)+"/layout", body, false)
			if rec.Code != tt.code {
				t.Fatalf("%d creates status = %d, body %s", tt.count, rec.Code, rec.Body.String())
			}
			if tt.code == http.StatusBadRequest && !strings.Contains(rec.Body.String(), "Too many elements (max 200)") {
				t.Fatalf("body %s, want the stored-total title", rec.Body.String())
			}
		})
	}
}

// Bounds the per-save write amplification under the wedding lock: every table
// costs a SELECT and an UPDATE in the same transaction.
func TestLayoutSave_TableCountCap(t *testing.T) {
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout", NewLayoutHandler(nil, nil, nil).Save)

	items := make([]string, 0, services.MaxLayoutTables+1)
	for range services.MaxLayoutTables + 1 {
		items = append(items, `{"id":"`+utils.EncodeUUID(uuid.New())+
			`","x":1,"y":1,"degree":0,"capacity":2,"isVip":false}`)
	}
	body := `{"hallWidth":1000,"hallHeight":1000,"tables":[` + strings.Join(items, ",") + `],"elements":[]}`
	req := httptest.NewRequest(http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(uuid.New())+"/layout", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Too many tables") {
		t.Fatalf("%d tables status = %d, body %s", services.MaxLayoutTables+1, rec.Code, rec.Body.String())
	}
}

func TestLayoutSave_ElementNameBounds(t *testing.T) {
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout", NewLayoutHandler(nil, nil, nil).Save)

	put := func(name string) *httptest.ResponseRecorder {
		body := `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
			`{"type":"stage","x":10,"y":10,"width":10,"height":10,"name":"` + name + `"}]}`
		req := httptest.NewRequest(http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(uuid.New())+"/layout", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := put(strings.Repeat("a", services.MaxNameLen+1)); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "Element name") {
		t.Fatalf("256-char element name status = %d, body %s", rec.Code, rec.Body.String())
	}
}

// A carried opacity is bounded at the API, an omitted one stores 1 and an
// explicit 0 stores 0, and an element whose text holds a NUL is a 400 that
// writes nothing.
func TestLayoutSave_OpacityAndUndecodableText(t *testing.T) {
	db := newSQLite(t, weddingEventsDDL, `CREATE TABLE hall_elements (
		id TEXT PRIMARY KEY, wedding_id TEXT, type TEXT, x REAL, y REAL, degree REAL,
		width REAL, height REAL, name TEXT, color TEXT, text_color TEXT, stroke_color TEXT,
		opacity REAL, z_index INTEGER, created_at DATETIME, updated_at DATETIME)`)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout",
		NewLayoutHandler(services.NewLayoutService(repository.NewLayoutRepo(db), nil), nil, nil).Save)

	put := func(elements string) *httptest.ResponseRecorder {
		body := `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` + elements + `]}`
		return doJSON(t, s, http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(wid)+"/layout", body, false)
	}
	box := func(name, extra string) string {
		return `{"type":"box","x":10,"y":10,"width":10,"height":10,"name":"` + name + `"` + extra + `}`
	}
	opacityOf := func(name string) float64 {
		t.Helper()
		var el models.HallElement
		testutil.NoErr(t, db.First(&el, "wedding_id = ? AND name = ?", wid, name).Error)
		return el.Opacity
	}

	if rec := put(box("plain", "") + "," + box("clear", `,"opacity":0`)); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := opacityOf("plain"); got != 1 {
		t.Fatalf("omitted opacity stored %v, want 1", got)
	}
	if got := opacityOf("clear"); got != 0 {
		t.Fatalf("opacity 0 stored %v, want 0", got)
	}

	for _, extra := range []string{`,"opacity":-0.5`, `,"opacity":1.5`} {
		if rec := put(box("out-of-range", extra)); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400, body %s", extra, rec.Code, rec.Body.String())
		}
	}
	for _, el := range []string{
		`{"type":"box","x":10,"y":10,"width":10,"height":10,"name":"a` + nul + `b"}`,
		`{"type":"box","x":10,"y":10,"width":10,"height":10,"color":"a` + nul + `b"}`,
	} {
		if rec := put(el); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400, body %s", el, rec.Code, rec.Body.String())
		}
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.HallElement{}).Where("wedding_id = ?", wid).Count(&count).Error)
	if count != 2 {
		t.Fatalf("rejected saves left %d elements, want the 2 stored", count)
	}
}

// nul is a JSON-escaped NUL byte: valid JSON, invalid text. Every route family
// that stores text must answer 400 and write nothing, never 500.
const nul = `\u0000`

func doJSON(t *testing.T, s *fuego.Server, method, url, body string, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if admin {
		req = withAdmin(req)
	}
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)
	return rec
}

func TestGuestCreate_UndecodableTextIs400(t *testing.T) {
	for name, body := range map[string]string{
		"name":    `{"name":"a` + nul + `b"}`,
		"notes":   `{"name":"A","notes":"a` + nul + `b"}`,
		"dietary": `{"name":"A","dietary":["a` + nul + `b"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			db := newSQLite(t, guestRecordsDDL, banquetTablesDDL, guestTombstonesDDL)
			svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
			s := fuego.NewServer(fuego.WithoutStartupMessages())
			fuego.Post(s, "/api/weddings/{wid}/guests", NewGuestHandler(svc).Create)
			wid := uuid.New()

			rec := doJSON(t, s, http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/guests", body, false)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
			}
			var count int64
			testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("wedding_id = ?", wid).Count(&count).Error)
			if count != 0 {
				t.Fatalf("rejected create left %d rows, want 0", count)
			}
		})
	}
}

func TestGuestUpdate_UndecodableNoteIs400(t *testing.T) {
	db := newSQLite(t, guestRecordsDDL, banquetTablesDDL, guestTombstonesDDL)
	svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Put(s, "/api/weddings/{wid}/guests/{id}", NewGuestHandler(svc).Update)
	wid, gid := uuid.New(), uuid.New()
	testutil.NoErr(t, db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Ann", Pax: 1, Notes: "keep"}).Error)

	rec := doJSON(t, s, http.MethodPut,
		"/api/weddings/"+utils.EncodeUUID(wid)+"/guests/"+utils.EncodeUUID(gid),
		`{"notes":"a`+nul+`b"}`, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
	}
	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", gid).Error)
	if stored.Notes != "keep" {
		t.Fatalf("notes = %q, want the rejected value not stored", stored.Notes)
	}
}

func TestTableCreate_UndecodableNameIs400(t *testing.T) {
	db := newSQLite(t, weddingEventsDDL, banquetTablesDDL)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)
	svc := services.NewTableService(repository.NewTableRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/weddings/{wid}/tables", NewTableHandler(svc).Create)

	rec := doJSON(t, s, http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/tables",
		`{"name":"a`+nul+`b","capacity":8}`, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.BanquetTable{}).Where("wedding_id = ?", wid).Count(&count).Error)
	if count != 0 {
		t.Fatalf("rejected create left %d tables, want 0", count)
	}
}

func TestKioskSettings_UndecodableTextIs400(t *testing.T) {
	for name, body := range map[string]string{
		"name":      `{"name":"a` + nul + `b"}`,
		"venueName": `{"venueName":"a` + nul + `b"}`,
	} {
		t.Run(name, func(t *testing.T) {
			db := newSQLite(t, weddingEventsDDL)
			wid := uuid.New()
			testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)
			s := fuego.NewServer(fuego.WithoutStartupMessages())
			fuego.Put(s, "/api/weddings/{id}/kiosk",
				NewWeddingHandler(services.NewWeddingService(repository.NewWeddingRepo(db)), repository.NewAdminRepo(db)).UpdateKioskSettings)

			rec := doJSON(t, s, http.MethodPut, "/api/weddings/"+utils.EncodeUUID(wid)+"/kiosk", body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
			}
			var stored models.WeddingEvent
			testutil.NoErr(t, db.First(&stored, "id = ?", wid).Error)
			if stored.Name != "Wedding" || stored.VenueName != "" {
				t.Fatalf("rejected save wrote name %q venue %q", stored.Name, stored.VenueName)
			}
		})
	}
}

func TestAdminCreate_UndecodableTextIs400(t *testing.T) {
	for name, body := range map[string]string{
		"name":  `{"name":"a` + nul + `b","email":"new@example.com","password":"pw-123456"}`,
		"email": `{"name":"New","email":"a` + nul + `b@example.com","password":"pw-123456"}`,
	} {
		t.Run(name, func(t *testing.T) {
			db := newSQLite(t, adminUsersDDL, userWeddingsDDL)
			s := fuego.NewServer(fuego.WithoutStartupMessages())
			fuego.Post(s, "/api/admins", NewAdminHandler(repository.NewAdminRepo(db), nil).Create)

			rec := doJSON(t, s, http.MethodPost, "/api/admins", body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
			}
			var count int64
			testutil.NoErr(t, db.Model(&models.AdminUser{}).Count(&count).Error)
			if count != 0 {
				t.Fatalf("rejected create left %d admin rows, want 0", count)
			}
		})
	}
}

// Import applies the same rules as a single create: a blank name and an unknown
// rsvp are 400, not a skipped row or a silent coercion to no_response.
func TestBulkImport_RejectsBlankNameAndUnknownRSVP(t *testing.T) {
	newImportServer := func(t *testing.T) (*fuego.Server, *gorm.DB, uuid.UUID) {
		t.Helper()
		db := newSQLite(t, guestRecordsDDL, banquetTablesDDL, guestTombstonesDDL)
		svc := services.NewGuestService(repository.NewGuestRepo(db), nil, db)
		s := fuego.NewServer(fuego.WithoutStartupMessages())
		fuego.Post(s, "/api/weddings/{wid}/guests/import", NewGuestHandler(svc).BulkImport)
		return s, db, uuid.New()
	}

	t.Run("blank name", func(t *testing.T) {
		s, db, wid := newImportServer(t)
		rec := doJSON(t, s, http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/guests/import",
			`{"guests":[{"name":"  ","pax":1}]}`, false)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid guests[0].name") {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
		}
		var count int64
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("wedding_id = ?", wid).Count(&count).Error)
		if count != 0 {
			t.Fatalf("rejected import left %d rows, want 0", count)
		}
	})

	t.Run("unknown rsvp", func(t *testing.T) {
		s, db, wid := newImportServer(t)
		rec := doJSON(t, s, http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/guests/import",
			`{"guests":[{"name":"Ali","pax":1,"rsvp":"yes"}]}`, false)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid guests[0].rsvp") {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
		}
		var count int64
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("wedding_id = ?", wid).Count(&count).Error)
		if count != 0 {
			t.Fatalf("rejected import left %d rows, want 0", count)
		}
	})

	t.Run("stored rsvp and empty rsvp still import", func(t *testing.T) {
		s, db, wid := newImportServer(t)
		rec := doJSON(t, s, http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/guests/import",
			`{"guests":[{"name":"Ali","pax":1,"rsvp":"pending"},{"name":"Bo","pax":1}]}`, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
		}
		var count int64
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("wedding_id = ?", wid).Count(&count).Error)
		if count != 2 {
			t.Fatalf("imported %d rows, want 2", count)
		}
	})
}

// Creating a table past MaxLayoutTables would leave a wedding whose every
// layout save 400s, so create enforces the same cap the save does.
func TestTableCreate_TableCountCap(t *testing.T) {
	db := newSQLite(t, weddingEventsDDL, banquetTablesDDL)
	full, other := uuid.New(), uuid.New()
	for _, wid := range []uuid.UUID{full, other} {
		testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)
	}
	rows := make([]models.BanquetTable, 0, services.MaxLayoutTables)
	for i := range services.MaxLayoutTables {
		rows = append(rows, models.BanquetTable{
			ID: uuid.New(), WeddingID: full, Name: "T" + strconv.Itoa(i), Capacity: 8,
		})
	}
	testutil.NoErr(t, db.CreateInBatches(rows, 100).Error)

	svc := services.NewTableService(repository.NewTableRepo(db), nil, db)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/weddings/{wid}/tables", NewTableHandler(svc).Create)
	post := func(wid uuid.UUID) *httptest.ResponseRecorder {
		return doJSON(t, s, http.MethodPost, "/api/weddings/"+utils.EncodeUUID(wid)+"/tables",
			`{"name":"Extra","capacity":8}`, false)
	}

	if rec := post(full); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "table limit reached") {
		t.Fatalf("create at cap status = %d, body %s", rec.Code, rec.Body.String())
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.BanquetTable{}).Where("wedding_id = ?", full).Count(&count).Error)
	if count != services.MaxLayoutTables {
		t.Fatalf("rejected create left %d tables, want %d", count, services.MaxLayoutTables)
	}
	if rec := post(other); rec.Code != http.StatusCreated {
		t.Fatalf("create for another wedding status = %d, body %s", rec.Code, rec.Body.String())
	}
}

// Layout numerics the browser cannot hold or draw are a 400 before any service
// call: the nil handler proves no write was attempted.
func TestLayoutSave_NumericBounds(t *testing.T) {
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout", NewLayoutHandler(nil, nil, nil).Save)
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(uuid.New())+"/layout",
			strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec
	}
	bounds := []struct {
		name string
		body string
	}{
		// 2^53+1 cannot round-trip through a JS number.
		{"hall width past 2^53", `{"hallWidth":9007199254740993,"hallHeight":1000,"tables":[],"elements":[]}`},
		{"element width 1e300", `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
			`{"type":"box","x":10,"y":10,"width":1e300,"height":10}]}`},
		{"element zIndex", `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
			`{"type":"box","x":10,"y":10,"width":10,"height":10,"zIndex":100001}]}`},
		{"element degree", `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
			`{"type":"box","x":10,"y":10,"width":10,"height":10,"degree":100001}]}`},
		{"element degree negative", `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
			`{"type":"box","x":10,"y":10,"width":10,"height":10,"degree":-100001}]}`},
		{"element height", `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
			`{"type":"box","x":10,"y":10,"width":10,"height":100001}]}`},
		{"hall height", `{"hallWidth":1000,"hallHeight":100001,"tables":[],"elements":[]}`},
		{"table degree", `{"hallWidth":1000,"hallHeight":1000,"tables":[{"id":"` +
			utils.EncodeUUID(uuid.New()) + `","x":1,"y":1,"degree":-100001,"capacity":2}],"elements":[]}`},
	}
	for _, tc := range bounds {
		t.Run(tc.name, func(t *testing.T) {
			if rec := put(tc.body); rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// A repeated id in one save would cost a second SELECT and UPDATE under the
// wedding lock and is never a legitimate layout.
func TestLayoutSave_DuplicateIDs(t *testing.T) {
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout", NewLayoutHandler(nil, nil, nil).Save)
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(uuid.New())+"/layout",
			strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec
	}
	tableID := utils.EncodeUUID(uuid.New())
	elementID := utils.EncodeUUID(uuid.New())

	rec := put(`{"hallWidth":1000,"hallHeight":1000,"elements":[],"tables":[` +
		`{"id":"` + tableID + `","x":1,"y":1,"capacity":2},` +
		`{"id":"` + tableID + `","x":2,"y":2,"capacity":2}]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Duplicate table id") {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}

	rec = put(`{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
		`{"id":"` + elementID + `","type":"box","x":10,"y":10,"width":10,"height":10},` +
		`{"id":"` + elementID + `","type":"box","x":20,"y":20,"width":10,"height":10}]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Duplicate element id") {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
}

// The stored total, not only the body, is capped: an editor save that would push
// the hall past services.MaxLayoutElements answers 400 with the body check's own
// message, and writes nothing.
func TestLayoutSave_StoredTotalCap(t *testing.T) {
	db := newSQLite(t, weddingEventsDDL, `CREATE TABLE hall_elements (
		id TEXT PRIMARY KEY, wedding_id TEXT, type TEXT, x REAL, y REAL, degree REAL,
		width REAL, height REAL, name TEXT, color TEXT, text_color TEXT, stroke_color TEXT,
		opacity REAL, z_index INTEGER, created_at DATETIME, updated_at DATETIME)`)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)

	seed := make([]models.HallElement, 0, services.MaxLayoutElements)
	for range services.MaxLayoutElements {
		seed = append(seed, models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "box", Width: 10, Height: 10})
	}
	testutil.NoErr(t, db.Create(&seed).Error)
	var first models.HallElement
	testutil.NoErr(t, db.Where("wedding_id = ?", wid).First(&first).Error)

	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout",
		NewLayoutHandler(services.NewLayoutService(repository.NewLayoutRepo(db), nil), nil, nil).Save)

	id := utils.EncodeUUID(first.ID)
	// Body holds two elements (under the per-request cap); the store would hold 201.
	body := `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` +
		`{"id":"` + id + `","type":"box","x":10,"y":10,"width":10,"height":10},` +
		`{"type":"box","x":10,"y":10,"width":10,"height":10}],` +
		`"knownElementIds":["` + id + `"]}`
	rec := doJSON(t, s, http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(wid)+"/layout", body, false)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Too many elements (max 200)") {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}

	var stored int64
	testutil.NoErr(t, db.Model(&models.HallElement{}).Where("wedding_id = ?", wid).Count(&stored).Error)
	if stored != services.MaxLayoutElements {
		t.Fatalf("stored elements = %d, want the rejected save to leave %d", stored, services.MaxLayoutElements)
	}
}

// A hall that already holds more than the cap stays editable: the save only
// refuses growth, so a move of one table in a 210-element hall succeeds.
func TestLayoutSave_OverCapHallStillSaves(t *testing.T) {
	db := newSQLite(t, weddingEventsDDL, `CREATE TABLE hall_elements (
		id TEXT PRIMARY KEY, wedding_id TEXT, type TEXT, x REAL, y REAL, degree REAL,
		width REAL, height REAL, name TEXT, color TEXT, text_color TEXT, stroke_color TEXT,
		opacity REAL, z_index INTEGER, created_at DATETIME, updated_at DATETIME)`)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "Wedding"}).Error)

	const overCap = services.MaxLayoutElements + 10
	seed := make([]models.HallElement, 0, overCap)
	for range overCap {
		seed = append(seed, models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "box", X: 10, Y: 10, Width: 10, Height: 10})
	}
	testutil.NoErr(t, db.Create(&seed).Error)
	moved := seed[0]

	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Patch(s, "/api/weddings/{wid}/layout",
		NewLayoutHandler(services.NewLayoutService(repository.NewLayoutRepo(db), nil), nil, nil).Save)

	elements := make([]string, 0, overCap)
	known := make([]string, 0, overCap)
	for i, e := range seed {
		x := 10.0
		if i == 0 {
			x = 42
		}
		uri := utils.EncodeUUID(e.ID)
		elements = append(elements, `{"id":"`+uri+`","type":"box","x":`+strconv.FormatFloat(x, 'f', -1, 64)+
			`,"y":10,"width":10,"height":10}`)
		known = append(known, `"`+uri+`"`)
	}
	body := `{"hallWidth":1000,"hallHeight":1000,"tables":[],"elements":[` + strings.Join(elements, ",") +
		`],"knownElementIds":[` + strings.Join(known, ",") + `]}`
	rec := doJSON(t, s, http.MethodPatch, "/api/weddings/"+utils.EncodeUUID(wid)+"/layout", body, false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}

	var got models.HallElement
	testutil.NoErr(t, db.Where("id = ?", moved.ID).First(&got).Error)
	if got.X != 42 {
		t.Fatalf("moved element x = %v, want 42", got.X)
	}
	var stored int64
	testutil.NoErr(t, db.Model(&models.HallElement{}).Where("wedding_id = ?", wid).Count(&stored).Error)
	if stored != overCap {
		t.Fatalf("stored elements = %d, want %d", stored, overCap)
	}
}
