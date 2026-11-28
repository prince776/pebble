// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F20 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=failover-init-closes-on-error), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
	"github.com/cockroachdb/pebble/wal"
)

// TestFailedFailoverOpenLeaksNoFile checks that an Open with WAL failover
// that fails setting up the WAL manager releases what it opened. Fails if,
// after Open fails on a write of the secondary's failover_source file, or
// on a Stat of a WAL the manager is given (EIO), a file stays open (the
// second also leaves the manager's monitor and prober running: their
// directory handles are among those files).
func TestFailedFailoverOpenLeaksNoFile(t *testing.T) {
	for _, c := range []struct {
		name string
		hit  func(op errorfs.Op) bool
	}{
		{"failover_source write", func(op errorfs.Op) bool {
			return strings.HasSuffix(op.Path, "failover_source") && (op.Kind == errorfs.OpFileWrite || op.Kind == errorfs.OpFileWriteAt)
		}},
		{"WAL stat", func(op errorfs.Op) bool {
			return strings.HasSuffix(op.Path, ".log") && op.Kind == errorfs.OpStat
		}},
	} {
		t.Run(c.name, func(t *testing.T) { testFailedFailoverOpen(t, c.hit) })
	}
}

func testFailedFailoverOpen(t *testing.T, hit func(op errorfs.Op) bool) {
	dir := t.TempDir()
	var armed atomic.Bool
	inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
		if armed.Load() && hit(op) {
			return syscall.EIO
		}
		return nil
	})
	fs := &f10OpenFS{FS: errorfs.Wrap(vfs.Default, inj), open: map[*f10File]string{}}
	opts := func() *Options {
		return &Options{FS: fs, WALFailover: &WALFailoverOptions{Secondary: wal.Dir{FS: fs, Dirname: filepath.Join(dir, "secondary")}}}
	}
	d, err := Open(filepath.Join(dir, "db"), opts())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	if _, err := Open(filepath.Join(dir, "db"), opts()); err == nil {
		t.Fatal("Open succeeded: the injected error didn't happen")
	} else {
		t.Logf("Open failed: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, n := range fs.open {
		t.Errorf("still open after the failed Open: %s", n)
	}
}
