package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-fuego/fuego"
	"github.com/redis/go-redis/v9"
)

const refreshTokensDDL = `CREATE TABLE refresh_tokens (id TEXT PRIMARY KEY, admin_id TEXT, wedding_id TEXT,
	token TEXT NOT NULL UNIQUE, expires_at DATETIME, created_at DATETIME,
	rotated_at DATETIME, replaced_by TEXT, token_version INTEGER DEFAULT 0)`

// seedAuthBucketLimit fills the current per-IP auth bucket to the limit.
func seedAuthBucketLimit(t *testing.T, mr *miniredis.Miniredis, ip string) {
	t.Helper()
	bucket := fmt.Sprintf("ratelimit:auth:ip:%s:%d", ip, time.Now().Unix())
	testutil.NoErr(t, mr.Set(bucket, "25"))
	mr.SetTTL(bucket, time.Second)
}

// newRateLimitRedis gives each test its own miniredis and client.
func newRateLimitRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { testutil.NoErr(t, rdb.Close()) })
	return mr, rdb
}

// SelectWedding is authenticated but still an auth entry point: it shares the
// per-IP auth burst limit, so a call past 25 in one second is a 429.
func TestSelectWedding_RateLimited(t *testing.T) {
	mr, rdb := newRateLimitRedis(t)
	svc := services.NewAuthService(nil, nil, nil, "secret", rdb)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Use(s, AuthRateMiddleware(svc))
	fuego.Post(s, "/api/auth/select-wedding", NewAuthHandler(svc, nil).SelectWedding)

	selectWedding := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/select-wedding",
			strings.NewReader(`{"weddingId":"x","refreshToken":"y"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "1.2.3.4:5678"
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec.Code
	}

	// Under the limit the request goes on to fail on the bad wedding id.
	if code := selectWedding(); code != http.StatusBadRequest {
		t.Fatalf("first request: status = %d, want 400 (bad wedding id, not limited)", code)
	}
	// Seed the current second's bucket at the limit; retry in case it ticks over.
	limited := false
	for range 3 {
		seedAuthBucketLimit(t, mr, "1.2.3.4")
		if selectWedding() == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("select-wedding over the per-second auth limit was not limited")
	}
}

// Logout takes an arbitrary refresh token from an unauthenticated caller, so it
// must share the per-IP auth burst limit.
func TestLogout_RateLimited(t *testing.T) {
	mr, rdb := newRateLimitRedis(t)
	db := newSQLite(t, refreshTokensDDL)
	svc := services.NewAuthService(nil, nil, repository.NewTokenRepo(db), "secret", rdb)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Use(s, AuthRateMiddleware(svc))
	fuego.Post(s, "/api/auth/logout", NewAuthHandler(svc, nil).Logout)

	logout := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/logout",
			strings.NewReader(`{"refreshToken":"`+strings.Repeat("x", 32)+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "5.6.7.8:5678"
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec.Code
	}

	limited := false
	for range 3 {
		seedAuthBucketLimit(t, mr, "5.6.7.8")
		if logout() == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("logout over the per-second auth limit was not limited")
	}
}

// A forced password change skips the current-password proof and pays for bcrypt,
// so ChangePassword must be limited before that work.
func TestChangePassword_RateLimited(t *testing.T) {
	mr, rdb := newRateLimitRedis(t)
	db := newSQLite(t, adminUsersDDL)
	adminRepo := repository.NewAdminRepo(db)
	svc := services.NewAuthService(adminRepo, nil, nil, "secret", rdb)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	fuego.Use(s, AuthRateMiddleware(svc))
	fuego.Post(s, "/api/auth/change-password", NewAuthHandler(svc, adminRepo).ChangePassword)

	changePassword := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password",
			strings.NewReader(`{"currentPassword":"","password":"NewPassw0rd!"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "9.9.9.9:5678"
		rec := httptest.NewRecorder()
		s.Mux.ServeHTTP(rec, req)
		return rec.Code
	}

	limited := false
	for range 3 {
		seedAuthBucketLimit(t, mr, "9.9.9.9")
		if changePassword() == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("change-password over the per-second auth limit was not limited")
	}
}
