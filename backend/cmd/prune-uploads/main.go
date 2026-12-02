// Command prune-uploads lists or deletes files in the uploads directory that no
// .hash-index line names, left behind by a failed index append or a crash.
//
// Usage: go run ./cmd/prune-uploads -dir ./uploads [-older 24h] [-delete]
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const indexPathName = ".hash-index"

func main() {
	dir := flag.String("dir", "./uploads", "uploads directory to prune")
	older := flag.Duration("older", 24*time.Hour, "only prune files modified more than this ago")
	del := flag.Bool("delete", false, "delete candidates instead of listing them")
	flag.Parse()

	if err := run(*dir, *older, *del); err != nil {
		fmt.Fprintln(os.Stderr, "prune-uploads:", err)
		os.Exit(1)
	}
}

func run(dir string, older time.Duration, del bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// A missing index means nothing is known to be referenced: refuse rather
	// than treat every file as an orphan.
	index, err := os.ReadFile(filepath.Join(dir, indexPathName))
	if err != nil {
		return fmt.Errorf("read %s: %w", indexPathName, err)
	}

	candidates, err := pruneCandidates(index, entries, dir, time.Now().Add(-older))
	if err != nil {
		return err
	}

	var failures []error
	for _, path := range candidates {
		fmt.Println(path)
		if !del {
			continue
		}
		if err := os.Remove(path); err != nil {
			failures = append(failures, err)
			fmt.Fprintln(os.Stderr, "delete failed:", err)
		}
	}
	fmt.Printf("%d candidate(s)\n", len(candidates))
	// Exit non-zero after reporting every failed delete, not on the first one.
	return errors.Join(failures...)
}

// pruneCandidates returns the paths of unindexed regular files directly in dir
// whose modification time is before olderThan. Directory listing order is the
// sorted order os.ReadDir returns.
func pruneCandidates(index []byte, entries []os.DirEntry, dir string, olderThan time.Time) ([]string, error) {
	indexed := make(map[string]bool)
	for line := range strings.SplitSeq(string(index), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue // blank or malformed line names no file
		}
		indexed[fields[1]] = true
	}

	var candidates []string
	for _, e := range entries {
		// Symlinks are not regular, so they are skipped with subdirectories.
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if indexed[e.Name()] {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		if !info.ModTime().Before(olderThan) {
			continue
		}
		candidates = append(candidates, filepath.Join(dir, e.Name()))
	}
	return candidates, nil
}
