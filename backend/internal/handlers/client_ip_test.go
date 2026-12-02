package handlers

import (
	"net/http"
	"testing"
)

// One IPv6 /64 is a single subscriber; per-/128 keys let it rotate addresses
// past every login and IP limit.
func TestClientIP_BucketsIPv6By64(t *testing.T) {
	for _, tc := range []struct{ remote, want string }{
		{"[2001:db8:1:2::1]:1234", "2001:db8:1:2::/64"},
		{"[2001:db8:1:2:ffff:ffff:ffff:ffff]:80", "2001:db8:1:2::/64"},
		{"[2001:db8:1:3::1]:1234", "2001:db8:1:3::/64"},
		{"203.0.113.7:1234", "203.0.113.7"},
		{"[::ffff:203.0.113.7]:1234", "::ffff:203.0.113.7"},
		{"203.0.113.7", "203.0.113.7"},
	} {
		if got := clientIP(&http.Request{RemoteAddr: tc.remote}); got != tc.want {
			t.Errorf("clientIP(%q) = %q, want %q", tc.remote, got, tc.want)
		}
	}
}
