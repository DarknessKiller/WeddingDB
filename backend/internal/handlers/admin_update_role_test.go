package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"weddingdb/internal/middleware"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
)

func serveUpdateRole(t *testing.T, s *fuego.Server, h *AdminHandler, callerID, targetID uuid.UUID, role string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/admin/users/"+targetID.String()+"/role",
		strings.NewReader(`{"role":"`+role+`"}`))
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
