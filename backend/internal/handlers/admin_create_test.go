package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"weddingdb/internal/middleware"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/testutil"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
)

func adminCreateRequest(t *testing.T, s *fuego.Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/admin/users", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), middleware.RoleKey, "admin")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)
	return rec
}

// A grant failure must roll back the user row: the old two-write path left a
// user without the requested wedding access.
func TestAdminCreate_GrantFailureLeavesNoUser(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, weddingEventsDDL) // user_weddings deliberately absent
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "W"}).Error)
	repo := repository.NewAdminRepo(db)
	h := NewAdminHandler(repo, nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/admin/users", h.Create)

	body := `{"email":"a@example.com","password":"NewPassw0rd!","name":"A","weddings":["` + wid.String() + `"]}`
	rec := adminCreateRequest(t, s, body)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body %s", rec.Code, rec.Body.String())
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Count(&count).Error)
	if count != 0 {
		t.Fatalf("grant failure left %d user rows, want 0", count)
	}
}

// A duplicate wedding id in the payload is deduped before insert, so the grant
// index never turns it into an "email already registered" conflict.
func TestAdminCreate_DuplicateWeddingIDIsNotEmailConflict(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL, weddingEventsDDL)
	testutil.NoErr(t, db.Exec("CREATE UNIQUE INDEX idx_user_wedding ON user_weddings (user_id, wedding_id)").Error)
	h := NewAdminHandler(repository.NewAdminRepo(db), nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/admin/users", h.Create)

	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "W"}).Error)
	body := `{"email":"dup-wedding@example.com","password":"NewPassw0rd!","name":"Dup","weddings":["` +
		wid.String() + `","` + wid.String() + `"]}`
	rec := adminCreateRequest(t, s, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body %s", rec.Code, rec.Body.String())
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.UserWedding{}).Where("wedding_id = ?", wid).Count(&count).Error)
	if count != 1 {
		t.Fatalf("grants = %d, want 1", count)
	}
}

// A grant naming a wedding that does not exist is rejected before any write:
// the user row would otherwise dangle with no wedding at login.
func TestAdminCreate_UnknownWeddingIs400(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL, weddingEventsDDL)
	h := NewAdminHandler(repository.NewAdminRepo(db), nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/admin/users", h.Create)

	known := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: known, Name: "W"}).Error)
	body := `{"email":"bad-grant@example.com","password":"NewPassw0rd!","name":"B","weddings":["` +
		known.String() + `","` + uuid.NewString() + `"]}`
	if rec := adminCreateRequest(t, s, body); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Count(&count).Error)
	if count != 0 {
		t.Fatalf("rejected grant wrote %d user rows, want 0", count)
	}
}

// A blank or whitespace name is rejected like Register does, not stored as "".
func TestAdminCreate_BlankNameIs400(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL, weddingEventsDDL)
	h := NewAdminHandler(repository.NewAdminRepo(db), nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/admin/users", h.Create)

	for _, name := range []string{"", "   "} {
		body := `{"email":"blank@example.com","password":"NewPassw0rd!","name":"` + name + `"}`
		if rec := adminCreateRequest(t, s, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("name %q: status = %d, want 400, body %s", name, rec.Code, rec.Body.String())
		}
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Count(&count).Error)
	if count != 0 {
		t.Fatalf("blank name wrote %d user rows, want 0", count)
	}
}

func serveAssignWeddings(t *testing.T, s *fuego.Server, h *AdminHandler, callerID, targetID uuid.UUID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/admin/users/"+targetID.String()+"/weddings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", targetID.String())
	ctx := context.WithValue(req.Context(), middleware.AdminIDKey, callerID)
	ctx = context.WithValue(ctx, middleware.RoleKey, "admin")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	fuego.HTTPHandler[any, AssignWeddingsRequest, any](s, h.AssignWeddings,
		fuego.BaseRoute{Path: "/admin/users/{id}/weddings", Method: http.MethodPut})(rec, req)
	return rec
}

// A payload naming an unknown wedding deletes no real grant: the check runs
// before the write, so the old grants survive the 400.
func TestAssignWeddings_UnknownWeddingIs400(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL, weddingEventsDDL)
	h := NewAdminHandler(repository.NewAdminRepo(db), nil) // no revoke on this path
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	targetID := uuid.New()
	testutil.NoErr(t, db.Create(&models.AdminUser{ID: targetID, Email: "t@x.test", Password: "x", Role: "user"}).Error)
	known := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: known, Name: "W"}).Error)
	testutil.NoErr(t, db.Create(&models.UserWedding{ID: uuid.New(), UserID: targetID, WeddingID: known}).Error)

	rec := serveAssignWeddings(t, s, h, uuid.New(), targetID, `{"weddings":["`+uuid.NewString()+`"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body %s", rec.Code, rec.Body.String())
	}
	var grants []uuid.UUID
	testutil.NoErr(t, db.Model(&models.UserWedding{}).Where("user_id = ?", targetID).Pluck("wedding_id", &grants).Error)
	if len(grants) != 1 || grants[0] != known {
		t.Fatalf("grants = %v, want the existing grant kept", grants)
	}
}

func TestAssignWeddings_ExistingWeddingIs200(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL, weddingEventsDDL)
	h := NewAdminHandler(repository.NewAdminRepo(db), nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	targetID := uuid.New()
	testutil.NoErr(t, db.Create(&models.AdminUser{ID: targetID, Email: "t2@x.test", Password: "x", Role: "user"}).Error)
	known := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: known, Name: "W"}).Error)

	rec := serveAssignWeddings(t, s, h, uuid.New(), targetID, `{"weddings":["`+known.String()+`"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body %s", rec.Code, rec.Body.String())
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.UserWedding{}).Where("user_id = ? AND wedding_id = ?", targetID, known).Count(&count).Error)
	if count != 1 {
		t.Fatalf("grants = %d, want 1", count)
	}
}

// A concurrent duplicate email hits the unique index after both lookups pass;
// that must be 409, not 500.
func TestAdminCreate_ConcurrentDuplicateEmailIs409(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL)
	testutil.NoErr(t, db.Exec("CREATE UNIQUE INDEX idx_admin_users_email ON admin_users (email)").Error)
	repo := repository.NewAdminRepo(db)
	h := NewAdminHandler(repo, nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/admin/users", h.Create)

	body := `{"email":"dup@example.com","password":"NewPassw0rd!","name":"Dup"}`
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = adminCreateRequest(t, s, body).Code })
	}
	wg.Wait()

	want := map[int]int{http.StatusCreated: 1, http.StatusConflict: 1}
	got := map[int]int{}
	for _, code := range codes {
		got[code]++
	}
	for code, n := range want {
		if got[code] != n {
			t.Fatalf("statuses = %v, want one 201 and one 409", codes)
		}
	}
}

// GET /api/users follows the cursor pagination standard: limit+1 is trimmed
// into users/nextCursor and a malformed cursor is 400.
func TestAdminList_Paginates(t *testing.T) {
	db := newSQLite(t, adminUsersDDL)
	ids := []uuid.UUID{
		uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		uuid.MustParse("00000000-0000-0000-0000-000000000002"),
		uuid.MustParse("00000000-0000-0000-0000-000000000003"),
	}
	for _, id := range ids {
		testutil.NoErr(t, db.Create(&models.AdminUser{ID: id, Email: id.String() + "@x.test", Role: "user"}).Error)
	}
	h := NewAdminHandler(repository.NewAdminRepo(db), nil)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Get(s, "/api/users", h.List)

	get := func(url string) (int, []string, string) {
		req := withAdmin(httptest.NewRequest(http.MethodGet, url, nil))
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		var page struct {
			Users []struct {
				ID string `json:"id"`
			} `json:"users"`
			NextCursor string `json:"nextCursor"`
		}
		testutil.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &page))
		gotIDs := make([]string, len(page.Users))
		for i, u := range page.Users {
			gotIDs[i] = u.ID
		}
		return rec.Code, gotIDs, page.NextCursor
	}

	for _, tc := range []struct {
		name       string
		url        string
		want       int
		wantIDs    []string
		wantCursor string
	}{
		{"first page", "/api/users?limit=2", http.StatusOK, []string{ids[0].String(), ids[1].String()}, ids[1].String()},
		{"second page", "/api/users?limit=2&cursor=" + ids[1].String(), http.StatusOK, []string{ids[2].String()}, ""},
		{"invalid cursor", "/api/users?cursor=bogus", http.StatusBadRequest, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, gotIDs, next := get(tc.url)
			if code != tc.want {
				t.Fatalf("status = %d, want %d", code, tc.want)
			}
			if tc.want != http.StatusOK {
				return
			}
			if len(gotIDs) != len(tc.wantIDs) || next != tc.wantCursor {
				t.Fatalf("ids = %v nextCursor = %q, want %v / %q", gotIDs, next, tc.wantIDs, tc.wantCursor)
			}
			for i := range tc.wantIDs {
				if gotIDs[i] != tc.wantIDs[i] {
					t.Fatalf("ids = %v, want %v", gotIDs, tc.wantIDs)
				}
			}
		})
	}
}
