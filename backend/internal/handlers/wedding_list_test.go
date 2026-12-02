package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"weddingdb/internal/middleware"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
)

// Multi-grant users must see every wedding they hold, not just the one embedded
// in their JWT, or they cannot switch weddings in the app.
func TestWeddingList_ReturnsEveryGrant(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL, weddingEventsDDL)
	userID := uuid.New()
	first, second := uuid.New(), uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: first, Name: "First"}).Error)
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: second, Name: "Second"}).Error)
	other := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: other, Name: "Other"}).Error)
	for _, wid := range []uuid.UUID{first, second} {
		testutil.NoErr(t, db.Create(&models.UserWedding{ID: uuid.New(), UserID: userID, WeddingID: wid}).Error)
	}

	h := NewWeddingHandler(services.NewWeddingService(repository.NewWeddingRepo(db)), repository.NewAdminRepo(db))
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Get(s, "/api/weddings", h.List)

	req := httptest.NewRequest(http.MethodGet, "/api/weddings", nil)
	ctx := context.WithValue(req.Context(), middleware.RoleKey, "user")
	ctx = context.WithValue(ctx, middleware.AdminIDKey, userID)
	ctx = context.WithValue(ctx, middleware.WeddingIDKey, &first)
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	s.Mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body %s", rec.Code, rec.Body.String())
	}
	var got []struct {
		Name string `json:"name"`
	}
	testutil.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &got))
	if len(got) != 2 {
		t.Fatalf("weddings = %d, want 2, body %s", len(got), rec.Body.String())
	}
	names := map[string]bool{}
	for _, w := range got {
		names[w.Name] = true
	}
	if !names["First"] || !names["Second"] {
		t.Fatalf("weddings = %v, want First and Second", names)
	}
}
