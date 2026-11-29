package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"weddingdb/internal/middleware"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// newResetPasswordHarness builds the admin handler and its Redis-backed auth
// service over sqlite, and returns the server and the two user ids.
func newResetPasswordHarness(t *testing.T) (*AdminHandler, *fuego.Server, *gorm.DB, uuid.UUID, uuid.UUID, *miniredis.Miniredis) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	sqlDB, err := db.DB()
	testutil.NoErr(t, err)
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	testutil.NoErr(t, db.Exec(`CREATE TABLE admin_users (id TEXT PRIMARY KEY, email TEXT NOT NULL, password TEXT NOT NULL,
		name TEXT, role TEXT NOT NULL, force_password_change INTEGER DEFAULT 0, token_version INTEGER NOT NULL DEFAULT 0, revoked INTEGER DEFAULT 0,
		created_at DATETIME, updated_at DATETIME)`).Error)
	testutil.NoErr(t, db.Exec(`CREATE TABLE refresh_tokens (id TEXT PRIMARY KEY, admin_id TEXT NOT NULL, wedding_id TEXT,
		token TEXT NOT NULL UNIQUE, expires_at DATETIME, created_at DATETIME, rotated_at DATETIME, replaced_by TEXT, token_version INTEGER DEFAULT 0)`).Error)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { testutil.NoErr(t, rdb.Close()) })
	adminRepo := repository.NewAdminRepo(db)
	authSvc := services.NewAuthService(adminRepo, repository.NewWeddingRepo(db), repository.NewTokenRepo(db), "secret", rdb)
	h := NewAdminHandler(adminRepo, authSvc)

	callerID, targetID := uuid.New(), uuid.New()
	testutil.NoErr(t, db.Create(&models.AdminUser{ID: callerID, Email: callerID.String() + "@x.test", Password: "x", Role: "admin"}).Error)
	testutil.NoErr(t, db.Create(&models.AdminUser{ID: targetID, Email: targetID.String() + "@x.test", Password: "x", Role: "user"}).Error)
	return h, fuego.NewServer(fuego.WithoutStartupMessages()), db, callerID, targetID, mr
}

func serveResetPassword(t *testing.T, s *fuego.Server, h *AdminHandler, callerID, targetID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/admin/users/"+targetID.String()+"/reset-password",
		strings.NewReader(`{"password":"NewPassw0rd!"}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", targetID.String())
	ctx := context.WithValue(req.Context(), middleware.AdminIDKey, callerID)
	ctx = context.WithValue(ctx, middleware.RoleKey, "admin")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	fuego.HTTPHandler[any, ResetPasswordRequest, any](s, h.ResetPassword,
		fuego.BaseRoute{Path: "/admin/users/{id}/reset-password", Method: http.MethodPost})(rec, req)
	return rec
}

// TestAdminResetPassword_ForcesChange pins that an admin-chosen password is
// only usable until the target picks their own.
func TestAdminResetPassword_ForcesChange(t *testing.T) {
	h, s, db, callerID, targetID, _ := newResetPasswordHarness(t)
	if rec := serveResetPassword(t, s, h, callerID, targetID); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var forced bool
	testutil.NoErr(t, db.Raw(`SELECT force_password_change FROM admin_users WHERE id = ?`, targetID).Scan(&forced).Error)
	if !forced {
		t.Fatal("force_password_change = false after admin reset, want true")
	}
}

// TestAdminResetPassword_RevokeFailureReturns503 pins that a reset that cannot
// end the old sessions is reported as a failure, not as success. The flag must
// stay unset: it lets change-password skip the current-password proof, so a
// pre-reset session that survived the failed revoke could otherwise use it.
func TestAdminResetPassword_RevokeFailureReturns503(t *testing.T) {
	h, s, db, callerID, targetID, mr := newResetPasswordHarness(t)
	mr.Close()
	if rec := serveResetPassword(t, s, h, callerID, targetID); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	var forced bool
	testutil.NoErr(t, db.Raw(`SELECT force_password_change FROM admin_users WHERE id = ?`, targetID).Scan(&forced).Error)
	if forced {
		t.Fatal("force_password_change = true after failed revoke, want false")
	}
}

// A failed revoke on unassign must stay retryable: the grants change only after
// sessions are revoked, so the retry still sees the removal and revokes.
func TestAssignWeddings_RevokeFailureIsRetryable(t *testing.T) {
	h, s, db, callerID, targetID, mr := newResetPasswordHarness(t)
	testutil.NoErr(t, db.Exec(userWeddingsDDL).Error)
	testutil.NoErr(t, db.Exec(weddingEventsDDL).Error)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "W"}).Error)
	testutil.NoErr(t, db.Create(&models.UserWedding{ID: uuid.New(), UserID: targetID, WeddingID: wid}).Error)
	assign := func() int {
		req := httptest.NewRequest(http.MethodPut, "/admin/users/"+targetID.String()+"/weddings", strings.NewReader(`{"weddings":[]}`))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", targetID.String())
		ctx := context.WithValue(req.Context(), middleware.AdminIDKey, callerID)
		req = req.WithContext(context.WithValue(ctx, middleware.RoleKey, "admin"))
		rec := httptest.NewRecorder()
		fuego.HTTPHandler[any, AssignWeddingsRequest, any](s, h.AssignWeddings,
			fuego.BaseRoute{Path: "/admin/users/{id}/weddings", Method: http.MethodPut})(rec, req)
		return rec.Code
	}
	grants := func() int64 {
		var n int64
		testutil.NoErr(t, db.Model(&models.UserWedding{}).Where("user_id = ?", targetID).Count(&n).Error)
		return n
	}

	mr.Close()
	if got := assign(); got != http.StatusServiceUnavailable {
		t.Fatalf("revoke down: status = %d, want 503", got)
	}
	if n := grants(); n != 1 {
		t.Fatalf("grants after failed revoke = %d, want 1 (kept for retry)", n)
	}
	testutil.NoErr(t, mr.Restart())
	if got := assign(); got != http.StatusOK {
		t.Fatalf("retry: status = %d, want 200", got)
	}
	if n := grants(); n != 0 {
		t.Fatalf("grants after retry = %d, want 0", n)
	}
	if _, err := mr.Get("user:" + targetID.String() + ":tv"); err != nil {
		t.Fatalf("retry did not bump token version: %v", err)
	}
}

// Saving an unchanged grant set removes nothing, so it must not revoke: an
// admin who opens Assign weddings and clicks Save would log the staffer out.
func TestAssignWeddings_UnchangedGrantsKeepSessions(t *testing.T) {
	h, s, db, callerID, targetID, mr := newResetPasswordHarness(t)
	testutil.NoErr(t, db.Exec(userWeddingsDDL).Error)
	testutil.NoErr(t, db.Exec(weddingEventsDDL).Error)
	wid := uuid.New()
	testutil.NoErr(t, db.Create(&models.WeddingEvent{ID: wid, Name: "W"}).Error)
	testutil.NoErr(t, db.Create(&models.UserWedding{ID: uuid.New(), UserID: targetID, WeddingID: wid}).Error)
	testutil.NoErr(t, db.Create(&models.RefreshToken{ID: uuid.New(), AdminID: targetID, Token: "live"}).Error)
	req := httptest.NewRequest(http.MethodPut, "/admin/users/"+targetID.String()+"/weddings",
		strings.NewReader(`{"weddings":["`+wid.String()+`"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", targetID.String())
	ctx := context.WithValue(req.Context(), middleware.AdminIDKey, callerID)
	req = req.WithContext(context.WithValue(ctx, middleware.RoleKey, "admin"))
	rec := httptest.NewRecorder()
	fuego.HTTPHandler[any, AssignWeddingsRequest, any](s, h.AssignWeddings,
		fuego.BaseRoute{Path: "/admin/users/{id}/weddings", Method: http.MethodPut})(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if tv, err := mr.Get("user:" + targetID.String() + ":tv"); err == nil {
		t.Fatalf("unchanged grants bumped token version to %s", tv)
	}
	var n int64
	testutil.NoErr(t, db.Model(&models.RefreshToken{}).Where("admin_id = ?", targetID).Count(&n).Error)
	if n != 1 {
		t.Fatalf("refresh tokens = %d, want 1 (session kept)", n)
	}
}

// Role denial is 403, not 401: a 401 makes the client refresh and retry.
func TestAdminRoute_NonAdminIs403(t *testing.T) {
	h, s, _, callerID, _, _ := newResetPasswordHarness(t)
	req := httptest.NewRequest(http.MethodGet, "/admin/users", nil)
	ctx := context.WithValue(req.Context(), middleware.AdminIDKey, callerID)
	req = req.WithContext(context.WithValue(ctx, middleware.RoleKey, "user"))
	rec := httptest.NewRecorder()
	fuego.HTTPHandler[any, any, any](s, h.List, fuego.BaseRoute{Path: "/admin/users", Method: http.MethodGet})(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

// A password change that cannot end old sessions is 503. The retry must prove
// the new password, since the hash is already stored.
func TestChangePassword_RevokeFailureReturns503(t *testing.T) {
	h, s, db, _, targetID, mr := newResetPasswordHarness(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("OldPassw0rd!"), bcrypt.MinCost)
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Where("id = ?", targetID).Update("password", string(hash)).Error)
	ah := NewAuthHandler(h.authService, h.adminRepo)
	change := func(current string) int {
		req := httptest.NewRequest(http.MethodPost, "/cp",
			strings.NewReader(`{"currentPassword":"`+current+`","password":"NewPassw0rd!x"}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), middleware.AdminIDKey, targetID))
		rec := httptest.NewRecorder()
		fuego.HTTPHandler[any, ChangePasswordRequest, any](s, ah.ChangePassword,
			fuego.BaseRoute{Path: "/cp", Method: http.MethodPost})(rec, req)
		return rec.Code
	}

	mr.Close()
	if got := change("OldPassw0rd!"); got != http.StatusServiceUnavailable {
		t.Fatalf("revoke down: status = %d, want 503", got)
	}
	testutil.NoErr(t, mr.Restart())
	if got := change("OldPassw0rd!"); got != http.StatusUnauthorized {
		t.Fatalf("retry with old password: status = %d, want 401", got)
	}
	if got := change("NewPassw0rd!x"); got != http.StatusOK {
		t.Fatalf("retry with new password: status = %d, want 200", got)
	}
}
