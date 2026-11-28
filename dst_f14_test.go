// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F14 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=open-error-waits-for-background-work), so it builds
// only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/vfs"
)

// f14FS, once armed, holds the second sstable created (the first is the
// flush at Open, the second a compaction's output) until released, and
// fails the creation of a WAL, once that compaction is held, with EIO.
type f14FS struct {
	vfs.FS
	mu       sync.Mutex
	armed    bool
	ssts     int
	held     chan struct{} // closed when the compaction's output is held
	release  chan struct{}
	heldOnce sync.Once
}

func (fs *f14FS) hook(name string) error {
	fs.mu.Lock()
	armed := fs.armed
	if armed && strings.HasSuffix(name, ".sst") {
		fs.ssts++
		n := fs.ssts
		fs.mu.Unlock()
		if n == 2 {
			fs.heldOnce.Do(func() { close(fs.held) })
			<-fs.release
		}
		return nil
	}
	fs.mu.Unlock()
	if armed && strings.HasSuffix(name, ".log") {
		select {
		case <-fs.held:
		case <-time.After(5 * time.Second):
		}
		return &os_PathError{op: "create", path: name}
	}
	return nil
}

// os_PathError is an EIO, as the os package reports one.
type os_PathError struct{ op, path string }

func (e *os_PathError) Error() string { return e.op + " " + e.path + ": " + syscall.EIO.Error() }
func (e *os_PathError) Unwrap() error { return syscall.EIO }

func (fs *f14FS) Create(name string, cat vfs.DiskWriteCategory) (vfs.File, error) {
	if err := fs.hook(name); err != nil {
		return nil, err
	}
	return fs.FS.Create(name, cat)
}

func (fs *f14FS) ReuseForWrite(oldname, newname string, cat vfs.DiskWriteCategory) (vfs.File, error) {
	if err := fs.hook(newname); err != nil {
		return nil, err
	}
	return fs.FS.ReuseForWrite(oldname, newname, cat)
}

// TestOpenErrorWaitsForCompactions checks that an Open that fails releases
// nothing a background job still uses. Reopening a database whose WAL has
// data flushes it at Open, and the flush can start a compaction; if Open
// then fails (here, creating the new WAL fails with EIO), it closes the
// file cache, so it must first wait for that compaction. Fails if Open
// returns while the compaction is still running; on Pebble as it is, the
// compaction usually gets there first and panics on the closed file cache
// (a divide by zero over its zero shards), which fails the test binary.
func TestOpenErrorWaitsForCompactions(t *testing.T) {
	dir := t.TempDir()
	fs := &f14FS{FS: vfs.Default, held: make(chan struct{}), release: make(chan struct{})}
	opts := &Options{FS: fs, L0CompactionThreshold: 2, DisableAutomaticCompactions: true}
	d, err := Open(filepath.Join(dir, "db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		for j := range 10 {
			// The same keys each time: overlapping L0 tables, which a
			// compaction must rewrite (not move).
			if err := d.Set([]byte(fmt.Sprintf("k%02d", j)), []byte(fmt.Sprint(i)), nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	// Unflushed data in the WAL, for the flush at Open.
	if err := d.Set([]byte("k-wal"), []byte("v"), Sync); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	fs.mu.Lock()
	fs.armed = true
	fs.mu.Unlock()
	opts = &Options{FS: fs, L0CompactionThreshold: 2}
	type result struct {
		d   *DB
		err error
	}
	done := make(chan result, 1)
	go func() {
		d, err := Open(filepath.Join(dir, "db"), opts)
		done <- result{d, err}
	}()
	select {
	case <-fs.held:
	case <-time.After(10 * time.Second):
		t.Fatal("no compaction started during Open")
	}
	select {
	case r := <-done:
		// Open returned while the compaction is held: on base, the closed
		// file cache is what the compaction will use next. It stays held,
		// so the test process doesn't panic.
		t.Fatalf("Open returned (%v) while a compaction it started was still running", r.err)
	case <-time.After(500 * time.Millisecond):
	}
	close(fs.release)
	r := <-done
	if r.err == nil {
		r.d.Close()
		t.Fatal("Open succeeded although creating its WAL failed")
	}
	t.Logf("Open waited for the compaction, then failed: %v", r.err)
}
