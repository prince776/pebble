// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F21 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=failover-retries-errored-primary), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
	"github.com/cockroachdb/pebble/wal"
)

// TestFailoverRecoversAfterBothDirsFail checks that WAL failover makes
// progress again once its directories work again. Fails if a synced
// commit made while every WAL create, write and sync failed (both disks
// full, say) is still blocked 10s after the errors stop: the monitor stops
// switching on the primary once the secondary has failed twice for the
// current writer, and the primary's writer, with its error, never writes.
func TestFailoverRecoversAfterBothDirsFail(t *testing.T) {
	dir := t.TempDir()
	var armed atomic.Bool
	inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
		if !armed.Load() || !strings.HasSuffix(op.Path, ".log") {
			return nil
		}
		switch op.Kind {
		case errorfs.OpCreate, errorfs.OpReuseForWrite, errorfs.OpFileWrite, errorfs.OpFileWriteAt, errorfs.OpFileSync, errorfs.OpFileSyncData:
			return syscall.ENOSPC
		}
		return nil
	})
	fs := errorfs.Wrap(vfs.Default, inj)
	d, err := Open(filepath.Join(dir, "db"), &Options{
		FS: fs,
		WALFailover: &WALFailoverOptions{
			Secondary: wal.Dir{FS: fs, Dirname: filepath.Join(dir, "secondary")},
			FailoverOptions: wal.FailoverOptions{
				UnhealthySamplingInterval:          10 * time.Millisecond,
				UnhealthyOperationLatencyThreshold: func() (time.Duration, bool) { return 20 * time.Millisecond, true },
				PrimaryDirProbeInterval:            10 * time.Millisecond,
				HealthyInterval:                    100 * time.Millisecond,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	done := make(chan error, 1)
	go func() { done <- d.Set([]byte("a"), []byte("1"), Sync) }()
	time.Sleep(time.Second)
	armed.Store(false)
	select {
	case err := <-done:
		t.Logf("the commit returned: %v", err)
		d.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("a synced commit made while both WAL dirs failed is still blocked 10s after they work again")
	}
}
