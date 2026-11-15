package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const keepBackups = 30

// backups keeps dated OPML copies of the feed list in dir, as files to copy elsewhere if the database is ever
// lost or broken: courant-YYYYMMDD-HHMMSS.mmm.opml, the newest keepBackups of them. The milliseconds keep two
// backups of one second apart, such as the one at start and the one after `-import`.
type backups struct {
	st  *store
	dir string
	mu  sync.Mutex
}

// save writes a backup unless the newest one already holds the same feeds. It logs a failure rather than
// returning it: a backup going wrong must not undo or block the change that triggered it.
func (b *backups) save() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.write(); err != nil {
		log.Printf("backup: %v", err)
	}
}

func (b *backups) write() error {
	var buf bytes.Buffer
	if err := writeOPML(&buf, b.st); err != nil {
		return err
	}
	if err := os.MkdirAll(b.dir, 0o755); err != nil {
		return err
	}
	names, err := b.list()
	if err != nil {
		return err
	}
	if len(names) > 0 {
		if last, err := os.ReadFile(filepath.Join(b.dir, names[len(names)-1])); err == nil && bytes.Equal(last, buf.Bytes()) {
			return nil
		}
	}
	name := "courant-" + time.Now().Format("20060102-150405.000") + ".opml"
	tmp := filepath.Join(b.dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(b.dir, name)); err != nil { // a backup is whole or absent, never half
		os.Remove(tmp)
		return err
	}
	if !slices.Contains(names, name) {
		names = append(names, name)
	}
	for len(names) > keepBackups {
		if err := os.Remove(filepath.Join(b.dir, names[0])); err != nil {
			return fmt.Errorf("pruning old backups: %w", err)
		}
		names = names[1:]
	}
	return nil
}

// list returns the backup file names, oldest first: their dated names sort that way.
func (b *backups) list() ([]string, error) {
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, "courant-") && strings.HasSuffix(n, ".opml") && e.Type().IsRegular() {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names, nil
}
