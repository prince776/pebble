// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F21 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=failover-fail-stops-when-stuck), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"fmt"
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

// f21Logger records Fatalf instead of exiting.
type f21Logger struct {
	fatal chan string
}

func (l f21Logger) Infof(string, ...any)  {}
func (l f21Logger) Errorf(string, ...any) {}
func (l f21Logger) Fatalf(format string, args ...any) {
	select {
	case l.fatal <- fmt.Sprintf(format, args...):
	default:
	}
}

// TestFailoverRecoversAfterBothDirsFail checks that a WAL failover whose
// directories both fail either makes progress once they work again or
// stops the process (Fatalf), as the standalone WAL does on a write error.
// Fails if a synced commit made while every WAL create, write and sync
// failed (both disks full, say) is still blocked 10s after the errors
// stop, with no Fatalf: the monitor stops switching on the primary once
// the secondary has failed twice for the current writer, and the
// primary's writer, with its error, never writes again.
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
	logger := f21Logger{fatal: make(chan string, 1)}
	d, err := Open(filepath.Join(dir, "db"), &Options{
		FS:     fs,
		Logger: logger,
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
	case msg := <-logger.fatal:
		t.Logf("the process stopped: %s", msg) // the DB is left as a stopped process leaves it
	case <-time.After(10 * time.Second):
		t.Fatal("a synced commit made while both WAL dirs failed is still blocked 10s after they work again")
	}
}
