package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weddingdb/internal/repository"

	"github.com/go-fuego/fuego"
)

// A display-name address parses, but storing it makes an account that can never
// log in by its bare address, so both account endpoints refuse it.
func TestAccountCreate_RejectsDisplayNameEmail(t *testing.T) {
	db := newSQLite(t, adminUsersDDL, userWeddingsDDL)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Post(s, "/api/users", NewAdminHandler(repository.NewAdminRepo(db), nil).Create)
	fuego.Post(s, "/register", NewAuthHandler(nil, nil).Register)

	for _, path := range []string{"/api/users", "/register"} {
		for _, email := range []string{"Jane Tan <jane@x.com>", "jane@x.com (jane)"} {
			body := `{"email":"` + email + `","name":"Jane","password":"valid-pass1!"}`
			req := withAdmin(httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			s.Mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid email format") {
				t.Errorf("%s %q: status = %d, body %s, want 400 Invalid email format", path, email, rec.Code, rec.Body.String())
			}
		}
	}
}
