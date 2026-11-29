package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"weddingdb/internal/middleware"
	"weddingdb/internal/testutil"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
)

func serveUpdateRole(t *testing.T, s *fuego.Server, h *AdminHandler, callerID, targetID uuid.UUID, role string) *httptest.ResponseRecorder {
	t.Helper()
	return serveUpdateRoleBody(t, s, h, callerID, targetID, `{"role":"`+role+`"}`)
}

func serveUpdateRoleBody(t *testing.T, s *fuego.Server, h *AdminHandler, callerID, targetID uuid.UUID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/admin/users/"+targetID.String()+"/role",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", targetID.String())
	ctx := context.WithValue(req.Context(), middleware.AdminIDKey, callerID)
	ctx = context.WithValue(ctx, middleware.RoleKey, "admin")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	fuego.HTTPHandler[any, UpdateRoleRequest, any](s, h.UpdateRole,
		fuego.BaseRoute{Path: "/admin/users/{id}/role", Method: http.MethodPut})(rec, req)
	return rec
}

// Re-sending the stored role is not a change: it must not bump the token
// version, and so must not end the target's sessions. Redis is down here, so a
// revoke would surface as a 503.
func TestAdminUpdateRole_UnchangedRoleDoesNotRevoke(t *testing.T) {
	h, s, _, callerID, targetID, mr := newResetPasswordHarness(t)
	mr.Close()

	if rec := serveUpdateRole(t, s, h, callerID, targetID, "user"); rec.Code != http.StatusOK {
		t.Fatalf("unchanged role status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// A real change still reports the failed revoke instead of a silent success,
	// which also proves this harness would catch a call to the revoke path.
	if rec := serveUpdateRole(t, s, h, callerID, targetID, "admin"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("changed role status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

// TestAdminUpdateRole_RevokeFailureIsRetryable pins that a role change whose
// revoke fails stores nothing, so the retry still sees a change, revokes, and
// raises the target's token version. Storing the role first would make the
// retry a no-op and leave the old role claim alive in a live access token.
func TestAdminUpdateRole_RevokeFailureIsRetryable(t *testing.T) {
	h, s, db, callerID, targetID, mr := newResetPasswordHarness(t)
	storedRole := func() string {
		var role string
		testutil.NoErr(t, db.Raw(`SELECT role FROM admin_users WHERE id = ?`, targetID).Scan(&role).Error)
		return role
	}

	mr.Close()
	if rec := serveUpdateRole(t, s, h, callerID, targetID, "admin"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("revoke down: status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if got := storedRole(); got != "user" {
		t.Fatalf("role after failed revoke = %q, want user (kept for retry)", got)
	}

	testutil.NoErr(t, mr.Restart())
	if rec := serveUpdateRole(t, s, h, callerID, targetID, "admin"); rec.Code != http.StatusOK {
		t.Fatalf("retry: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := storedRole(); got != "admin" {
		t.Fatalf("role after retry = %q, want admin", got)
	}
	if _, err := mr.Get("user:" + targetID.String() + ":tv"); err != nil {
		t.Fatalf("retry did not bump token version: %v", err)
	}
}

// revokeSessions on the retry path: the role is already stored, so the retry
// must revoke instead of returning a silent 200. Redis is down, so a revoke is
// the only thing that can turn this into a 503.
func TestAdminUpdateRole_SameRoleRetryRevokes(t *testing.T) {
	h, s, _, callerID, targetID, mr := newResetPasswordHarness(t)
	mr.Close()

	if rec := serveUpdateRoleBody(t, s, h, callerID, targetID, `{"role":"user","revokeSessions":true}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("retry revoke down: status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

// The same retry with Redis up completes: 200 and the target's token version is
// raised, which is what ends a session minted with the old role.
func TestAdminUpdateRole_SameRoleRetryBumpsTokenVersion(t *testing.T) {
	h, s, _, callerID, targetID, mr := newResetPasswordHarness(t)

	// A revoked state to compare against: the key may be absent before.
	if rec := serveUpdateRoleBody(t, s, h, callerID, targetID, `{"role":"user","revokeSessions":true}`); rec.Code != http.StatusOK {
		t.Fatalf("retry status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if _, err := mr.Get("user:" + targetID.String() + ":tv"); err != nil {
		t.Fatalf("retry did not bump token version: %v", err)
	}
}
