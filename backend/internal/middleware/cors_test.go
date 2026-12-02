package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A guest write carries X-Mutation-Id, and a cross-origin browser asks for it in
// its preflight. A missing name in the allow list fails every one of those
// writes before the request is sent.
func TestCORS_AllowsMutationIDHeader(t *testing.T) {
	h := CORSMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("preflight reached the handler")
	}))
	req := httptest.NewRequest(http.MethodOptions, "/api/weddings/w/guests/g", nil)
	req.Header.Set("Origin", "https://example.test")
	req.Header.Set("Access-Control-Request-Method", http.MethodPut)
	req.Header.Set("Access-Control-Request-Headers", "content-type,x-mutation-id")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	allowed := rec.Header().Get("Access-Control-Allow-Headers")
	for _, name := range []string{"Content-Type", "Authorization", "X-Mutation-Id"} {
		if !strings.Contains(allowed, name) {
			t.Fatalf("Access-Control-Allow-Headers = %q, missing %s", allowed, name)
		}
	}
}
