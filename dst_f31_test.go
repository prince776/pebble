// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F31 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=open-error-closes-wal-writer), so it builds only with
// the dstbugs tag.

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

// TestFailedOpenClosesFailoverWAL checks that an Open with WAL failover that
// fails after creating its WAL closes that WAL's writer. The reopen ratchets
// the format, and the format marker's create fails (EIO): Open has created
// its WAL by then. Fails if a file stays open after the failed Open (the
// WAL's LogWriter, whose flush goroutine also keeps running). The
// standalone WAL manager closes its writer itself; the failover one relies
// on its caller (Manager.Close: "REQUIRES: Writers and Readers have already
// been closed").
func TestFailedOpenClosesFailoverWAL(t *testing.T) {
	dir := t.TempDir()
	var armed atomic.Bool
	inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
		if armed.Load() && op.Kind == errorfs.OpCreate && strings.Contains(op.Path, "marker.format-version") {
			return syscall.EIO
		}
		return nil
	})
	fs := &f10OpenFS{FS: errorfs.Wrap(vfs.Default, inj), open: map[*f10File]string{}}
	opts := func(f FormatMajorVersion) *Options {
		return &Options{
			FS:                 fs,
			FormatMajorVersion: f,
			WALFailover:        &WALFailoverOptions{Secondary: wal.Dir{FS: fs, Dirname: filepath.Join(dir, "secondary")}},
		}
	}
	d, err := Open(filepath.Join(dir, "db"), opts(FormatMinSupported))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	if _, err := Open(filepath.Join(dir, "db"), opts(FormatNewest)); err == nil {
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
