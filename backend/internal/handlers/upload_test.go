package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"weddingdb/internal/middleware"
	"weddingdb/internal/services"
	"weddingdb/internal/testutil"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-fuego/fuego"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// runUpload drives the upload controller via fuego's HTTPHandler, isolated in a
// temp CWD so ./uploads stays out of the repo tree.
func runUpload(t *testing.T, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	t.Chdir(t.TempDir())
	return postUpload(t, fuego.NewServer(fuego.WithAddr(":0")), filename, content)
}

func postUpload(t *testing.T, s *fuego.Server, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	return postUploadWith(t, s, NewUploadHandler(), filename, content)
}

func postUploadWith(t *testing.T, s *fuego.Server, h *UploadHandler, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/upload", &body)
	req = req.WithContext(context.WithValue(req.Context(), middleware.RoleKey, "admin"))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()

	handler := fuego.HTTPHandler[any, any, any](s, h.Upload, fuego.BaseRoute{Path: "/upload", Method: http.MethodPost})
	handler(rec, req)
	return rec
}

func TestUpload_RegisteredRoutesRequireWedding(t *testing.T) {
	t.Chdir(t.TempDir())
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { testutil.NoErr(t, rdb.Close()) })
	const secret = "test-secret"
	auth := services.NewAuthService(nil, nil, nil, secret, rdb)
	s := fuego.NewServer(fuego.WithoutStartupMessages())
	RegisterRoutes(s, auth, nil, nil, nil, nil, nil, nil)
	wid := uuid.New()
	for _, tc := range []struct {
		name    string
		role    string
		wedding *uuid.UUID
		status  int
	}{
		{"unassigned user", "user", nil, http.StatusForbidden},
		{"assigned user", "user", &wid, http.StatusCreated},
		{"admin", "admin", nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := services.AccessClaims{AdminID: uuid.New(), Role: tc.role, WeddingID: tc.wedding, RegisteredClaims: jwt.RegisteredClaims{ID: uuid.NewString(), ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
			testutil.NoErr(t, err)
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			file, err := mw.CreateFormFile("file", "test.jpg")
			testutil.NoErr(t, err)
			_, err = file.Write([]byte{0xff, 0xd8, 0xff})
			testutil.NoErr(t, err)
			testutil.NoErr(t, mw.Close())
			req := httptest.NewRequest(http.MethodPost, "/api/upload", &body)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			s.Mux.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.wedding == nil && tc.role == "user" {
				if _, err := os.Stat("uploads"); !os.IsNotExist(err) {
					t.Fatalf("upload directory created or stat failed: %v", err)
				}
			}
		})
	}
}

// TestUpload_SVGAccepted covers the three legal SVG starts: a bare <svg root, a
// UTF-8 BOM, and an XML prolog.
func TestUpload_SVGAccepted(t *testing.T) {
	for name, content := range map[string][]byte{
		"bare":   []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"bom":    append([]byte{0xef, 0xbb, 0xbf}, `<svg xmlns="http://www.w3.org/2000/svg"></svg>`...),
		"prolog": []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`),
	} {
		t.Run(name, func(t *testing.T) {
			rec := runUpload(t, "logo.svg", content)
			if rec.Code < 200 || rec.Code >= 300 {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestUpload_SVGWithWrongContentRejected(t *testing.T) {
	rec := runUpload(t, "logo.svg", []byte(`definitely not svg`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
}

func TestUpload_TinyFileNotRejectedByEOFRead(t *testing.T) {
	// 3 bytes == the full JPEG magic; pre-fix this died as "Failed to read file"
	// because io.Read returns io.EOF on the final short read.
	rec := runUpload(t, "a.jpg", []byte{0xff, 0xd8, 0xff})
	if rec.Code < 200 || rec.Code >= 300 { // success statuses (fuego POST → 201)
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestUpload_OverLimitRejected413(t *testing.T) {
	content := make([]byte, 6*1024*1024)
	content[0], content[1], content[2] = 0xff, 0xd8, 0xff // jpeg magic prefix
	rec := runUpload(t, "big.jpg", content)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestUpload_MagicMismatchRejected(t *testing.T) {
	rec := runUpload(t, "evil.png", []byte("definitely not a png"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
}

func TestUpload_RejectsUnknownExtension(t *testing.T) {
	rec := runUpload(t, "x.exe", []byte("MZ"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
}

// fakeStatfs returns a handler whose free-space and inode checks answer with
// st, so the guards can be exercised without a full filesystem.
func fakeStatfs(t *testing.T, st syscall.Statfs_t) *UploadHandler {
	t.Helper()
	h := NewUploadHandler()
	h.statfs = func(_ string, got *syscall.Statfs_t) error {
		*got = st
		return nil
	}
	return h
}

// storedFileCount counts uploads excluding the dot-prefixed index and lock files.
func storedFileCount(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("uploads")
	if os.IsNotExist(err) {
		return 0
	}
	testutil.NoErr(t, err)
	files := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			files++
		}
	}
	return files
}

// A full disk must answer 507 before any file is written, or the write would be
// truncated halfway.
func TestUpload_FullDiskRejected507(t *testing.T) {
	t.Chdir(t.TempDir())
	rec := postUploadWith(t, fuego.NewServer(fuego.WithAddr(":0")), fakeStatfs(t, syscall.Statfs_t{Bavail: 0, Bsize: 1, Files: 100, Ffree: 1}), "a.jpg", []byte{0xff, 0xd8, 0xff, 0x00, 0x05})
	if rec.Code != http.StatusInsufficientStorage {
		t.Fatalf("status = %d, want 507, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Upload storage is full") {
		t.Fatalf("body = %s, want the storage-full title", rec.Body.String())
	}
	if n := storedFileCount(t); n != 0 {
		t.Fatalf("uploads holds %d files, want 0", n)
	}
}

// Exhausted inodes fail a create just as a full disk does, so they answer the
// same 507.
func TestUpload_NoFreeInodesRejected507(t *testing.T) {
	t.Chdir(t.TempDir())
	rec := postUploadWith(t, fuego.NewServer(fuego.WithAddr(":0")), fakeStatfs(t, syscall.Statfs_t{Bavail: 1 << 30, Bsize: 1 << 20, Files: 100, Ffree: 0}), "a.jpg", []byte{0xff, 0xd8, 0xff, 0x00, 0x06})
	if rec.Code != http.StatusInsufficientStorage {
		t.Fatalf("status = %d, want 507, body = %s", rec.Code, rec.Body.String())
	}
	if n := storedFileCount(t); n != 0 {
		t.Fatalf("uploads holds %d files, want 0", n)
	}
}

// A wedged index-lock holder must cost one bounded wait, not a stuck request:
// the upload still answers 201 within the retry ceiling.
func TestUpload_IndexLockHeldStillUploads(t *testing.T) {
	t.Chdir(t.TempDir())
	testutil.NoErr(t, os.MkdirAll("uploads", 0755))
	lock, err := os.OpenFile(filepath.Join("uploads", ".hash-index.lock"), os.O_CREATE|os.O_RDWR, 0644)
	testutil.NoErr(t, err)
	t.Cleanup(func() {
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
			t.Logf("unlock: %v", err)
		}
		testutil.NoErr(t, lock.Close())
	})
	testutil.NoErr(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))

	start := time.Now()
	rec := postUpload(t, fuego.NewServer(fuego.WithAddr(":0")), "a.jpg", []byte{0xff, 0xd8, 0xff, 0x00, 0x07})
	elapsed := time.Since(start)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("upload took %v with the index lock held, want under the 2s retry ceiling", elapsed)
	}
	if n := storedFileCount(t); n != 1 {
		t.Fatalf("uploads holds %d files, want 1", n)
	}
}

// indexLines counts the entries in the upload hash index.
func indexLines(t *testing.T) int {
	t.Helper()
	idx, err := os.ReadFile("uploads/.hash-index")
	testutil.NoErr(t, err)
	return len(strings.Split(strings.TrimSpace(string(idx)), "\n"))
}

// An indexed file must hold bytes. A crash between the write returning and the
// data being durable can leave an empty file listed in the index, and dedupe
// would then serve that empty file forever.
func TestIndexedFile_RequiresNonEmptyFile(t *testing.T) {
	dir := t.TempDir()
	hash := strings.Repeat("ab", 32)
	const idx = ".hash-index"

	t.Run("zero-byte file is a miss", func(t *testing.T) {
		testutil.NoErr(t, os.WriteFile(filepath.Join(dir, "empty.jpg"), nil, 0644))
		testutil.NoErr(t, os.WriteFile(filepath.Join(dir, idx), []byte(hash+" empty.jpg\n"), 0644))
		if name, ok := indexedFile(dir, hash); ok {
			t.Fatalf("indexedFile = %q, true; want a miss for an empty file", name)
		}
	})

	t.Run("non-empty file is a hit", func(t *testing.T) {
		testutil.NoErr(t, os.WriteFile(filepath.Join(dir, "full.jpg"), []byte{0xff, 0xd8, 0xff}, 0644))
		testutil.NoErr(t, os.WriteFile(filepath.Join(dir, idx), []byte(hash+" full.jpg\n"), 0644))
		name, ok := indexedFile(dir, hash)
		if !ok || name != "full.jpg" {
			t.Fatalf("indexedFile = %q, %v; want full.jpg, true", name, ok)
		}
	})

	t.Run("missing file is a miss", func(t *testing.T) {
		testutil.NoErr(t, os.WriteFile(filepath.Join(dir, idx), []byte(hash+" gone.jpg\n"), 0644))
		if name, ok := indexedFile(dir, hash); ok {
			t.Fatalf("indexedFile = %q, true; want a miss for a missing file", name)
		}
	})
}

// Identical content answers the same URL and leaves one file: the index lookup
// and append share one exclusive lock, so a second upload cannot miss the entry
// the first wrote and store a duplicate.
func TestUpload_DuplicateContentReturnsSameURL(t *testing.T) {
	t.Chdir(t.TempDir())
	s := fuego.NewServer(fuego.WithAddr(":0"))
	jpeg := []byte{0xff, 0xd8, 0xff, 0x00, 0x01}

	first := postUpload(t, s, "a.jpg", jpeg)
	second := postUpload(t, s, "b.jpg", jpeg)
	// The dedupe hit answers 200 with the stored file; the fresh write is a 201.
	if first.Code != http.StatusCreated || second.Code >= 300 {
		t.Fatalf("statuses = %d/%d, want 201 then a 2xx dedupe hit: %s / %s",
			first.Code, second.Code, first.Body.String(), second.Body.String())
	}
	urlOf := func(rec *httptest.ResponseRecorder) string {
		var got map[string]any
		testutil.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &got))
		url, _ := got["url"].(string)
		return url
	}
	if u1, u2 := urlOf(first), urlOf(second); u1 != u2 {
		t.Fatalf("urls = %q and %q, want the stored file", u1, u2)
	}
	entries, err := os.ReadDir("uploads")
	testutil.NoErr(t, err)
	files := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			files++
		}
	}
	if files != 1 {
		t.Fatalf("uploads holds %d files, want 1", files)
	}
	if lines := indexLines(t); lines != 1 {
		t.Fatalf("index holds %d entries, want 1", lines)
	}
}

// A hash miss writes one file and one index line, so the lookup and the append
// agree on what is stored.
func TestUpload_NewHashWritesOneFileAndOneIndexLine(t *testing.T) {
	rec := runUpload(t, "a.jpg", []byte{0xff, 0xd8, 0xff, 0x00, 0x02})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	entries, err := os.ReadDir("uploads")
	testutil.NoErr(t, err)
	files := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			files++
		}
	}
	if files != 1 {
		t.Fatalf("uploads holds %d files, want 1", files)
	}
	if lines := indexLines(t); lines != 1 {
		t.Fatalf("index holds %d entries, want 1", lines)
	}
}

// A file that never reaches the index must not survive: prune-uploads deletes
// unindexed files after 24h, so answering 201 would hand the client a URL that
// dies later.
func TestUpload_IndexWriteFailureDiscardsFile(t *testing.T) {
	t.Chdir(t.TempDir())
	testutil.NoErr(t, os.MkdirAll(filepath.Join("uploads", ".hash-index"), 0755))
	rec := postUpload(t, fuego.NewServer(fuego.WithAddr(":0")), "a.png", []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01})
	if rec.Code >= 200 && rec.Code < 300 {
		t.Fatalf("status = %d, want an error when the index cannot be written: %s", rec.Code, rec.Body.String())
	}
	if n := storedFileCount(t); n != 0 {
		t.Fatalf("uploads holds %d files, want 0: an unindexed file would be pruned while still in use", n)
	}
}

// A hash-index hit whose file was removed must not answer a dead URL: the upload
// writes the file again and answers 201 with a path that exists.
func TestUpload_StaleIndexEntryIsRewritten(t *testing.T) {
	t.Chdir(t.TempDir())
	s := fuego.NewServer(fuego.WithAddr(":0"))
	jpeg := []byte{0xff, 0xd8, 0xff, 0x00, 0x03}

	urlOf := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		var got map[string]any
		testutil.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &got))
		url, _ := got["url"].(string)
		return url
	}

	first := postUpload(t, s, "a.jpg", jpeg)
	if first.Code != http.StatusCreated {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	firstURL := urlOf(first)
	testutil.NoErr(t, os.Remove("."+firstURL))

	second := postUpload(t, s, "b.jpg", jpeg)
	if second.Code != http.StatusCreated {
		t.Fatalf("status = %d, want a fresh 201 for a stale index hit, body %s", second.Code, second.Body.String())
	}
	if secondURL := urlOf(second); secondURL == firstURL {
		t.Fatalf("url = %q, want a new file after the stored one was deleted", secondURL)
	}
	if _, err := os.Stat("." + urlOf(second)); err != nil {
		t.Fatalf("returned url has no file: %v", err)
	}
	// The stale entry stays and the rewrite appends its own line.
	if lines := indexLines(t); lines != 2 {
		t.Fatalf("index holds %d entries, want 2", lines)
	}
	entries, err := os.ReadDir("uploads")
	testutil.NoErr(t, err)
	files := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			files++
		}
	}
	if files != 1 {
		t.Fatalf("uploads holds %d files, want 1", files)
	}
}
