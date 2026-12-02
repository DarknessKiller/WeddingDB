package services

import (
	"context"
	"errors"
	"testing"

	"weddingdb/internal/testutil"
)

// TestLogin_UnknownEmailRunsBcrypt guards against user enumeration by timing:
// an unknown email must still pay for one bcrypt comparison.
func TestLogin_UnknownEmailRunsBcrypt(t *testing.T) {
	svc, _, _ := newIntegrationAuthService(t, "secret")
	calls := 0
	orig := svc.compareHash
	svc.compareHash = func(h, p []byte) error { calls++; return orig(h, p) }
	t.Cleanup(func() { svc.compareHash = orig })

	if _, err := svc.Login(context.Background(), "nobody@example.test", "whatever"); err == nil {
		t.Fatal("expected invalid credentials")
	}
	if calls != 1 {
		t.Fatalf("bcrypt compares on unknown email = %d, want 1", calls)
	}
}

// Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, which the
// login path would report as an outage. Such an address is not an account, so
// it must read as a wrong credential before any query runs; the closed database
// stands in for that rejection.
func TestLogin_InvalidTextEmailIsInvalidCredentials(t *testing.T) {
	svc, _, db := newIntegrationAuthService(t, "secret")
	sqlDB, err := db.DB()
	testutil.NoErr(t, err)
	testutil.NoErr(t, sqlDB.Close())

	calls := 0
	orig := svc.compareHash
	svc.compareHash = func(h, p []byte) error { calls++; return orig(h, p) }
	t.Cleanup(func() { svc.compareHash = orig })

	for _, email := range []string{"a\x00b@example.test", "bad\xff@example.test"} {
		if _, err := svc.Login(context.Background(), email, "whatever"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("Login(%q) err = %v, want ErrInvalidCredentials", email, err)
		}
	}
	if calls != 2 {
		t.Fatalf("bcrypt compares = %d, want 2", calls)
	}
}
