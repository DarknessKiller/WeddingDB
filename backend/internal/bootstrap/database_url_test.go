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

// The DB_* fallback keeps plaintext only for a loopback database; any other
// host defaults to TLS unless DB_SSLMODE says otherwise.
func TestDatabaseURL_SSLModes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		host       string
		sslmodeEnv string
		want       string
	}{
		{"localhost default", "", "", "disable"},
		{"loopback ip default", "127.0.0.1", "", "disable"},
		{"ipv6 loopback default", "::1", "", "disable"},
		{"remote default", "db.example.com", "", "require"},
		{"remote explicit verify-full", "db.example.com", "verify-full", "verify-full"},
		{"remote explicit disable", "db.example.com", "disable", "disable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "")
			t.Setenv("DB_HOST", tc.host)
			t.Setenv("DB_SSLMODE", tc.sslmodeEnv)
			u, err := url.Parse(DatabaseURL(config.Env{}))
			if err != nil {
				t.Fatal(err)
			}
			if got := u.Query().Get("sslmode"); got != tc.want {
				t.Fatalf("sslmode = %q, want %q", got, tc.want)
			}
		})
	}
}
