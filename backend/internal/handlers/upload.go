package handlers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
)

var magicBytes = map[string][]byte{
	".jpg":  {0xff, 0xd8, 0xff},
	".jpeg": {0xff, 0xd8, 0xff},
	".png":  {0x89, 0x50, 0x4e, 0x47},
	".gif":  {0x47, 0x49, 0x46, 0x38},
	".webp": {0x52, 0x49, 0x46, 0x46}, // RIFF header
}

// matchesSignature checks the file's first bytes against the extension. SVG has
// three legal starts: a UTF-8 BOM, an XML prolog, or a bare <svg root.
func matchesSignature(ext string, head []byte) bool {
	if ext == ".svg" {
		head = bytes.TrimPrefix(head, []byte{0xef, 0xbb, 0xbf})
		return bytes.HasPrefix(head, []byte("<?xml")) || bytes.HasPrefix(head, []byte("<svg"))
	}
	return bytes.HasPrefix(head, magicBytes[ext])
}

// maxUploadFileBytes is the advertised per-file limit.
const maxUploadFileBytes = 5 * 1024 * 1024

// maxUploadBytes caps the whole multipart envelope: the file limit plus 1 MiB
// of multipart framing and headers.
const maxUploadBytes = maxUploadFileBytes + 1024*1024

// minUploadFreeBytes is the free space below which a new upload is refused, so a
// full disk cannot truncate a write halfway.
const minUploadFreeBytes = 1024 * 1024 * 1024

// lockExclusiveNonBlocking is syscall.LOCK_EX plus syscall.LOCK_NB: exclusive,
// but it fails at once instead of waiting for a wedged holder (NFS/CIFS, paused
// process). Written as addition because changed code carries no bitwise
// operators; the two flag values are disjoint, so the sum is the flag set.
const lockExclusiveNonBlocking = syscall.LOCK_EX + syscall.LOCK_NB

// lockRetryAttempts and lockRetryDelay bound the wait for the index lock at
// about 500 ms before the upload proceeds without it.
const (
	lockRetryAttempts = 20
	lockRetryDelay    = 25 * time.Millisecond
)

// statfs is syscall.Statfs behind a variable so tests can force a full disk
// without filling one.
var statfs = syscall.Statfs

type UploadHandler struct{}

func NewUploadHandler() *UploadHandler {
	return &UploadHandler{}
}

// closeLogged closes c and logs a failure the caller cannot act on.
func closeLogged(c io.Closer) {
	if err := c.Close(); err != nil {
		slog.Warn("close failed", "err", err)
	}
}

// removeLogged deletes a partly written upload, which is not in the index.
func removeLogged(path string) {
	if err := os.Remove(path); err != nil {
		slog.Warn("remove partial upload failed", "path", path, "err", err)
	}
}

// indexedFile returns the stored filename for hash when the index lists it and
// that file still exists. A stale entry whose file was deleted is skipped, so
// the caller writes the bytes again and never answers a URL that 404s.
func indexedFile(uploadDir, hash string) (string, bool) {
	idx, err := os.ReadFile(filepath.Join(uploadDir, ".hash-index"))
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(idx), "\n") {
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 || parts[0] != hash {
			continue
		}
		// A file left empty by a crash before its bytes were durable must not be
		// served: without bytes the dedupe hit would keep it forever.
		info, err := os.Stat(filepath.Join(uploadDir, parts[1]))
		if err == nil && info.Size() > 0 {
			return parts[1], true
		}
	}
	return "", false
}

// lockIndexFile takes the exclusive index lock without waiting on a wedged
// holder: it retries a non-blocking lock for about 500 ms and reports whether
// it got one.
func lockIndexFile(f *os.File) bool {
	var err error
	for range lockRetryAttempts {
		if err = syscall.Flock(int(f.Fd()), lockExclusiveNonBlocking); err == nil {
			return true
		}
		// Only contention is worth waiting for; a permanent failure (bad fd, no
		// lock support on the filesystem) would burn the full retry budget.
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			break
		}
		time.Sleep(lockRetryDelay)
	}
	slog.Warn("lock upload index failed", "err", err)
	return false
}

func (h *UploadHandler) Upload(c fuego.ContextWithBody[any]) (any, error) {
	if RoleFromContext(c.Context()) != "admin" && WeddingIDFromContext(c.Context()) == nil {
		return nil, fuego.ForbiddenError{Title: "no wedding scope"}
	}
	r := c.Request()
	r.Body = http.MaxBytesReader(c.Response(), r.Body, maxUploadBytes)
	file, header, err := r.FormFile("file")
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, fuego.HTTPError{Status: http.StatusRequestEntityTooLarge, Title: "File too large (max 5 MiB)"}
		}
		return nil, fuego.BadRequestError{Title: "No file provided"}
	}
	defer closeLogged(file)
	if header.Size > maxUploadFileBytes {
		return nil, fuego.HTTPError{Status: http.StatusRequestEntityTooLarge, Title: "File too large (max 5 MiB)"}
	}

	// Validate file type
	ext := strings.ToLower(filepath.Ext(header.Filename))
	allowed := map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".svg": true}
	if !allowed[ext] {
		return nil, fuego.BadRequestError{Title: "File type not allowed. Use JPG, PNG, GIF, WebP, or SVG"}
	}

	// Validate magic bytes (mmap-backed multipart Files can legally return io.EOF on the last read)
	headerBuf := make([]byte, 16)
	n, err := file.Read(headerBuf)
	if err != nil && n == 0 {
		return nil, fuego.BadRequestError{Title: "Failed to read file"}
	}
	if _, err := file.Seek(0, 0); err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to read file"}
	}
	if !matchesSignature(ext, headerBuf[:n]) {
		return nil, fuego.BadRequestError{Title: "File content does not match extension"}
	}

	// Create uploads directory
	uploadDir := "./uploads"
	if err := os.MkdirAll(uploadDir, 0755); err != nil {
		slog.Warn("upload save failed", "path", uploadDir, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to create upload directory"}
	}

	// Compute SHA256 hash of file content
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to read file"}
	}
	hash := hex.EncodeToString(hasher.Sum(nil))

	// Check if file with same hash already exists via index file. This fast path
	// takes no lock; the authoritative lookup happens under the lock after the
	// write, where a concurrent identical upload may have indexed its own copy.
	indexPath := filepath.Join(uploadDir, ".hash-index")
	lockPath := indexPath + ".lock"
	if filename, ok := indexedFile(uploadDir, hash); ok {
		return map[string]any{
			"url":      "/uploads/" + filename,
			"filename": filename,
			"hash":     hash,
		}, nil
	}

	// Refuse new files when the uploads filesystem is nearly full or out of
	// inodes; either truncates the write. Statfs failure is not fatal: best
	// effort only.
	var st syscall.Statfs_t
	if err := statfs(uploadDir, &st); err != nil {
		slog.Warn("upload storage check failed", "err", err)
	} else if st.Bavail*uint64(st.Bsize) < minUploadFreeBytes || (st.Files > 0 && st.Ffree == 0) {
		return nil, fuego.HTTPError{Status: http.StatusInsufficientStorage, Title: "Upload storage is full"}
	}

	// Save new file with hash as prefix. The bytes are written before the lock
	// so uploads do not serialize behind the slowest disk write.
	filename := fmt.Sprintf("%s-%s%s", hash[:8], uuid.New().String()[:8], ext)
	filePath := filepath.Join(uploadDir, filename)

	dst, err := os.Create(filePath)
	if err != nil {
		slog.Warn("upload save failed", "path", filePath, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to save file"}
	}

	// Reset file pointer to beginning for writing
	if _, err := file.Seek(0, 0); err != nil {
		slog.Warn("upload save failed", "path", filePath, "err", err)
		closeLogged(dst)
		removeLogged(filePath)
		return nil, fuego.InternalServerError{Title: "Failed to save file"}
	}
	if _, err := dst.ReadFrom(file); err != nil {
		slog.Warn("upload save failed", "path", filePath, "err", err)
		closeLogged(dst)
		removeLogged(filePath)
		return nil, fuego.InternalServerError{Title: "Failed to save file"}
	}
	// Sync before close: an indexed file must be durable, not only in page cache.
	if err := dst.Sync(); err != nil {
		slog.Warn("upload save failed", "path", filePath, "err", err)
		closeLogged(dst)
		removeLogged(filePath)
		return nil, fuego.InternalServerError{Title: "Failed to save file"}
	}
	closeLogged(dst)

	// The lock covers only the index lookup and append.
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		slog.Warn("upload index lock unavailable", "err", err)
	} else {
		defer closeLogged(lockFile)
		if lockIndexFile(lockFile) {
			defer func() {
				if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN); err != nil {
					slog.Warn("unlock upload index failed", "err", err)
				}
			}()
		}
	}
	// Another upload of the same content may have indexed its copy while this one
	// wrote its file: keep the indexed file and drop ours.
	if existing, ok := indexedFile(uploadDir, hash); ok {
		removeLogged(filePath)
		return map[string]any{
			"url":      "/uploads/" + existing,
			"filename": existing,
			"hash":     hash,
		}, nil
	}

	// Append hash to index file, under the lock taken before the lookup.
	f, err := os.OpenFile(indexPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err == nil {
		if _, err = fmt.Fprintf(f, "%s %s\n", hash, filename); err == nil {
			// The file is already fsynced: an unsynced index line would make
			// prune-uploads treat a live file as an orphan after 24h.
			err = f.Sync()
		}
		closeLogged(f)
	}
	if err != nil {
		// An unindexed file is pruned after 24h while the client still uses its
		// URL, so the upload fails and the file goes with it.
		slog.Warn("write upload index failed", "err", err)
		removeLogged(filePath)
		return nil, fuego.InternalServerError{Title: "Failed to save file"}
	}

	c.SetStatus(201)
	return map[string]any{
		"url":      "/uploads/" + filename,
		"filename": filename,
		"hash":     hash,
	}, nil
}
