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
)

// TestUpdateKioskSettings_RejectsUnsafeURLWithoutClearing proves a pasted URL
// that sanitizeURL refuses answers 400 and leaves the stored image in place,
// instead of silently writing "" over it.
func TestUpdateKioskSettings_RejectsUnsafeURLWithoutClearing(t *testing.T) {
	db := newSQLite(t, weddingEventsDDL)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{
		ID: wid, Name: "Kiosk", KioskBackgroundPosX: "center", KioskBackgroundPosY: "center",
		KioskLogoUrl: "https://example.com/logo.png", KioskBackgroundUrl: "https://example.com/bg.png",
	}).Error)

	h := NewWeddingHandler(services.NewWeddingService(repository.NewWeddingRepo(db)), repository.NewAdminRepo(db))
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Put(s, "/api/weddings/{id}/kiosk", h.UpdateKioskSettings)
	path := "/api/weddings/" + utils.EncodeUUID(wid) + "/kiosk"

	for _, body := range []string{
		`{"kioskLogoUrl":"https://upload.wikimedia.org/Logo_(2020).png"}`,
		`{"kioskBackgroundUrl":"javascript:alert(1)"}`,
		// A backslash parses as "/", so this resolves off-site.
		`{"kioskBackgroundUrl":"/\\evil.example/x.png"}`,
	} {
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, withAdmin(req))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body %s", body, rec.Code, rec.Body.String())
		}
	}

	var got models.WeddingEvent
	testutil.NoErr(t, db.First(&got, "id = ?", wid).Error)
	if got.KioskLogoUrl != "https://example.com/logo.png" || got.KioskBackgroundUrl != "https://example.com/bg.png" {
		t.Fatalf("stored urls = %q, %q; rejected save must not clear them", got.KioskLogoUrl, got.KioskBackgroundUrl)
	}
}
