package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"
)

const keepBackups = 30

// backupName is a backup's file name, which save gives it: a file of another name in the folder, such as one saved
// from Feeds › Export (courant-YYYY-MM-DD.opml), is never taken for an old backup and deleted.
var backupName = regexp.MustCompile(`^courant-\d{8}-\d{6}\.\d{3}\.opml$`)

// backups keeps dated OPML copies of the feed list in dir, as files to copy elsewhere if the database is ever
// lost or broken: courant-YYYYMMDD-HHMMSS.mmm.opml, the newest keepBackups of them. The milliseconds keep two
// backups of one second apart, such as the one at start and the one after `-import`.
type backups struct {
	st  *store
	dir string
	mu  sync.Mutex
	bg  sync.WaitGroup // the backups started with later, still under way
}

// later saves a backup off its caller's path, for one that has a time to keep (Add feed): a slow drive doesn't hold
// its answer up. wait waits for those still under way, as the end of the program does.
func (b *backups) later() { b.bg.Go(b.save) }

func (b *backups) wait() { b.bg.Wait() }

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
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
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
	tmp, err := os.CreateTemp(b.dir, ".courant-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(buf.Bytes())
	if writeErr == nil {
		writeErr = tmp.Sync() // on the drive before it takes its name: a power cut can't leave an empty backup
	}
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmp.Name(), filepath.Join(b.dir, name)); err != nil { // a backup is whole or absent, never half
		return err
	}
	if err := syncDir(b.dir); err != nil { // its name on the drive too; failing that, it's there, if not yet for good
		log.Printf("backup: %s is saved, but its folder couldn't be flushed to the drive: %v", name, err)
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
		if n := e.Name(); backupName.MatchString(n) && e.Type().IsRegular() {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return names, nil
}
