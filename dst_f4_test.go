// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F4 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=open-trusts-unsynced-manifest), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// f4Logger stands in for a process that dies at a Fatalf: the goroutine
// that calls it stops for good, and dead tells the FS to fail every later
// operation of that process, as if it were gone.
type f4Logger struct {
	dead  *atomic.Bool
	fatal chan string
	once  sync.Once
}

func (l *f4Logger) Infof(string, ...interface{})  {}
func (l *f4Logger) Errorf(string, ...interface{}) {}
func (l *f4Logger) Fatalf(format string, args ...interface{}) {
	l.dead.Store(true)
	l.once.Do(func() { l.fatal <- errors.Newf(format, args...).Error() })
	select {}
}

// f4NoLockFS lets a restarted process take the lock its dead predecessor
// held (the kernel drops a dead process's locks).
type f4NoLockFS struct{ vfs.FS }

func (f4NoLockFS) Lock(string) (io.Closer, error) { return io.NopCloser(nil), nil }

func isManifest(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "MANIFEST-")
}

// TestOpenAfterFailedManifestSyncLosesNothing replays F4 on Linux fsync
// semantics, which vfs.MemFS models when a sync fails before reaching it:
// the failed writes stay readable until power is lost.
//
//  1. a=1 is committed with Sync. A flush writes it to an sstable, and its
//     MANIFEST edit (which makes the WAL holding a=1 obsolete) fails to
//     sync: Pebble stops on purpose (Fatalf).
//  2. The process restarts on the same host. Open reads the MANIFEST with
//     the edit still in it and deletes that WAL.
//  3. Power fails before Open writes a new MANIFEST: the edit is lost, and
//     so is the WAL. a=1 must still be there.
func TestOpenAfterFailedManifestSyncLosesNothing(t *testing.T) {
	mem := vfs.NewCrashableMem()

	// 1. The first process.
	var dead1, armed atomic.Bool
	log1 := &f4Logger{dead: &dead1, fatal: make(chan string, 1)}
	fs1 := errorfs.Wrap(mem, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if dead1.Load() {
			return errors.New("the process is dead")
		}
		if armed.Load() && op.Kind == errorfs.OpFileSync && isManifest(op.Path) {
			return syscall.EIO
		}
		return nil
	}))
	d1, err := Open("db", &Options{FS: fs1, Logger: log1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d1.Set([]byte("a"), []byte("1"), Sync); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	if _, err := d1.AsyncFlush(); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-log1.fatal:
		t.Logf("the first process stopped: %s", msg)
	case <-time.After(10 * time.Second):
		t.Fatal("the flush's MANIFEST sync failure didn't stop Pebble")
	}
	// d1 is abandoned: its goroutines are stopped or see a dead FS.

	// 2. The restart on the same host; 3. power fails just before Open
	// creates a new MANIFEST (or, if it creates none, right after Open).
	var dead2 atomic.Bool
	var crashed *vfs.MemFS
	var mu sync.Mutex
	powerLoss := func() {
		mu.Lock()
		defer mu.Unlock()
		if crashed == nil {
			crashed = mem.CrashClone(vfs.CrashCloneCfg{})
			dead2.Store(true)
		}
	}
	log2 := &f4Logger{dead: &dead2, fatal: make(chan string, 1)}
	fs2 := f4NoLockFS{errorfs.Wrap(mem, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if op.Kind == errorfs.OpCreate && isManifest(op.Path) {
			powerLoss()
		}
		if dead2.Load() {
			return errors.New("the power is off")
		}
		return nil
	}))}
	opened := make(chan error, 1)
	go func() {
		_, err := Open("db", &Options{FS: fs2, Logger: log2})
		opened <- err
	}()
	select {
	case err := <-opened:
		t.Logf("the restarted Open returned: %v", err)
	case msg := <-log2.fatal:
		t.Logf("the restarted process stopped: %s", msg)
	case <-time.After(10 * time.Second):
		t.Fatal("the restarted Open neither returned nor stopped")
	}
	powerLoss()

	// After the power loss.
	d3, err := Open("db", &Options{FS: crashed})
	if err != nil {
		t.Fatalf("Open after the power loss: %v", err)
	}
	defer d3.Close()
	v, closer, err := d3.Get([]byte("a"))
	if err != nil {
		t.Fatalf("the acknowledged, synced write a=1 is lost: %v", err)
	}
	defer closer.Close()
	if string(v) != "1" {
		t.Fatalf("a=%q, want 1", v)
	}
}
