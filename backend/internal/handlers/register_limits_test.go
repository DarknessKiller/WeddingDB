package handlers

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weddingdb/internal/config"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
)

func TestRegisterRoutesJSONBodyLimit(t *testing.T) {
	_, rdb := newRateLimitRedis(t)
	s := config.NewFuegoServer(config.Env{Port: "0"}, "test")
	RegisterRoutes(s, services.NewAuthService(nil, nil, nil, "secret", rdb), nil, nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"limit", `{}` + strings.Repeat(" ", 1048574), http.StatusBadRequest},
		{"over limit", `{}` + strings.Repeat(" ", 1048575), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.ContentLength = -1
			w := httptest.NewRecorder()
			s.Mux.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}

	// The limit must hold for a content type no handler parses as JSON.
	r := httptest.NewRequest(http.MethodPost, "/api/auth/register",
		strings.NewReader(strings.Repeat("a", 1048577)))
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	s.Mux.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("text/plain status %d, want 413: %s", w.Code, w.Body.String())
	}
}

// countingReader flags any read of the request body.
type countingReader struct{ reads int }

func (r *countingReader) Read([]byte) (int, error) {
	r.reads++
	return 0, io.EOF
}

// A limited IP must get 429 before the body-buffer middleware reads the body,
// for both the auth burst limit and register's per-IP credential limit.
func TestAuthRate_RunsBeforeBodyBuffering(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  func() string
		seed string
	}{
		{"auth burst", func() string {
			return fmt.Sprintf("ratelimit:auth:ip:1.2.3.4:%d", time.Now().Unix())
		}, "25"},
		{"register credential", func() string { return "ratelimit:reg:ip:1.2.3.4" }, "10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mr, rdb := newRateLimitRedis(t)
			s := config.NewFuegoServer(config.Env{Port: "0"}, "test")
			RegisterRoutes(s, services.NewAuthService(nil, nil, nil, "secret", rdb), nil, nil, nil, nil, nil, nil)

			limited := false
			for range 3 {
				testutil.NoErr(t, mr.Set(tc.key(), tc.seed))
				mr.SetTTL(tc.key(), time.Second)
				var body countingReader
				req := httptest.NewRequest(http.MethodPost, "/api/auth/register", &body)
				req.Header.Set("Content-Type", "application/json")
				req.ContentLength = -1
				req.RemoteAddr = "1.2.3.4:5678"
				rec := httptest.NewRecorder()
				s.Mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusTooManyRequests {
					continue
				}
				if body.reads != 0 {
					t.Fatalf("body read %d times before the rate limit answered 429", body.reads)
				}
				if !strings.Contains(rec.Body.String(), `"title"`) {
					t.Fatalf("429 body %s missing title", rec.Body.String())
				}
				limited = true
				break
			}
			if !limited {
				t.Fatal("over-limit register request was never answered 429")
			}
		})
	}
}

// Public self-registration stops inserting non-admin accounts at the cap, and
// still registers below it.
func TestRegister_AccountCap(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed int
		want int
	}{
		{"under cap", services.MaxUserAccounts - 1, http.StatusCreated},
		{"at cap", services.MaxUserAccounts, http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newSQLite(t, adminUsersDDL)
			users := make([]models.AdminUser, 0, tc.seed)
			for range tc.seed {
				id := uuid.New()
				users = append(users, models.AdminUser{ID: id, Email: id.String() + "@x.test", Role: "user"})
			}
			if len(users) > 0 {
				testutil.NoErr(t, db.CreateInBatches(&users, 500).Error)
			}
			h := NewAuthHandler(nil, repository.NewAdminRepo(db))
			s := fuego.NewServer(fuego.WithoutStartupMessages())
			fuego.Post(s, "/register", h.Register)

			req := httptest.NewRequest(http.MethodPost, "/register",
				strings.NewReader(`{"email":"new@x.test","password":"NewPassw0rd!","name":"New"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			s.Mux.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			var n int64
			testutil.NoErr(t, db.Model(&models.AdminUser{}).Where("email = ?", "new@x.test").Count(&n).Error)
			wantRows := int64(0)
			if tc.want == http.StatusCreated {
				wantRows = 1
			}
			if n != wantRows {
				t.Fatalf("new account rows = %d, want %d", n, wantRows)
			}
		})
	}
}
