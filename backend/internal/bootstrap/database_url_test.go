package bootstrap

import (
	"net/url"
	"testing"

	"weddingdb/internal/config"
)

// The DB_* fallback must survive URL-special characters in user and password.
func TestDatabaseURL_EscapesCredentials(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DB_USER", "u@x")
	t.Setenv("DB_PASSWORD", "a b:/@")
	t.Setenv("DB_HOST", "::1")
	u, err := url.Parse(DatabaseURL(config.Env{}))
	if err != nil {
		t.Fatal(err)
	}
	pass, _ := u.User.Password()
	if u.User.Username() != "u@x" || pass != "a b:/@" || u.Hostname() != "::1" || u.Port() != "5432" {
		t.Fatalf("parsed %q/%q host %q port %q", u.User.Username(), pass, u.Hostname(), u.Port())
	}
}
