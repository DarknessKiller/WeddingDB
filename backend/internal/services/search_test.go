package services

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCapSearchQuery(t *testing.T) {
	long := strings.Repeat("婚礼", 200) // 400 runes, 1200 bytes
	got := capSearchQuery(long)
	if n := utf8.RuneCountInString(got); n != maxSearchQueryRunes {
		t.Fatalf("capped length = %d runes, want %d", n, maxSearchQueryRunes)
	}
	if !strings.HasPrefix(long, got) {
		t.Fatal("capped query must be a prefix of the input")
	}
	if got := capSearchQuery("Alice"); got != "Alice" {
		t.Fatalf("short query changed: %q", got)
	}
}

// A NUL byte or invalid UTF-8 makes Postgres raise an encoding error, so the
// service rejects it before the query runs.
func TestInvalidSearchQuery(t *testing.T) {
	cases := map[string]struct {
		query   string
		invalid bool
	}{
		"plain":     {query: "Alice"},
		"chinese":   {query: "婚礼"},
		"empty":     {query: ""},
		"nul":       {query: "Ali\x00ce", invalid: true},
		"nul only":  {query: "\x00", invalid: true},
		"bad utf8":  {query: "\xff", invalid: true},
		"truncated": {query: "婚\xe7", invalid: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := invalidSearchQuery(tc.query); got != tc.invalid {
				t.Fatalf("invalidSearchQuery(%q) = %v, want %v", tc.query, got, tc.invalid)
			}
		})
	}
}

// A query Postgres cannot encode must answer an empty list instead of an error
// through the whole service. The rune cap is covered by TestCapSearchQuery:
// sqlite has no ILIKE, so an oversized but valid query cannot run here.
func TestGuestServiceSearch_UndecodableQuery(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	queries := []string{"Ali\x00ce", "\xff"}
	for i, query := range queries {
		got, err := svc.Search(context.Background(), wid, query)
		if err != nil {
			t.Fatalf("query %d err = %v, want nil", i, err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("query %d = %#v, want an empty non-nil slice", i, got)
		}
	}
}
