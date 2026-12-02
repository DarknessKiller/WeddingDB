package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const day = 24 * time.Hour

// touch creates name in dir with an explicit modification time.
func touch(t *testing.T, dir, name string, mod time.Time) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func candidates(t *testing.T, dir string, index []byte, olderThan time.Time) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pruneCandidates(index, entries, dir, olderThan)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	return got
}

func TestIndexedFileIsNeverCandidate(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "abc12345-keep.jpg", time.Now().Add(-30*day))
	index := []byte("deadbeef abc12345-keep.jpg\n")

	if got := candidates(t, dir, index, time.Now()); len(got) != 0 {
		t.Fatalf("indexed file listed as candidate: %v", got)
	}
}

func TestUnindexedOldFileIsCandidate(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "orphan.jpg", time.Now().Add(-30*day))
	index := []byte("deadbeef indexed.jpg\n")

	got := candidates(t, dir, index, time.Now())
	want := []string{filepath.Join(dir, "orphan.jpg")}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestUnindexedNewFileIsNotCandidate(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "fresh.jpg", time.Now())

	if got := candidates(t, dir, nil, time.Now().Add(-day)); len(got) != 0 {
		t.Fatalf("too-new file listed as candidate: %v", got)
	}
}

func TestSkippedEntryKinds(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-30 * day)
	touch(t, dir, ".hash-index", old)
	touch(t, dir, ".hash-index.lock", old)
	touch(t, dir, "indexed.jpg", old)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "indexed.jpg"), filepath.Join(dir, "link.jpg")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if got := candidates(t, dir, []byte("deadbeef indexed.jpg\n"), time.Now()); len(got) != 0 {
		t.Fatalf("non-regular or indexed entries listed as candidates: %v", got)
	}
}

func TestMissingIndexIsError(t *testing.T) {
	if err := run(t.TempDir(), day, false); err == nil {
		t.Fatal("run succeeded without an index")
	}
}

func TestBlankAndMalformedIndexLines(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "orphan.jpg", time.Now().Add(-30*day))
	index := []byte("\n   \nlonely-token\n")

	got := candidates(t, dir, index, time.Now())
	if len(got) != 1 || !strings.HasSuffix(got[0], "orphan.jpg") {
		t.Fatalf("got %v, want only orphan.jpg", got)
	}
}
