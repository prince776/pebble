// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F25 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=open-writes-new-manifest), so it builds only with
// the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// TestOpenDoesNotBuildOnAnUnsyncedManifest replays F25, seed 235's
// sequence, on Linux fsync semantics, which vfs.MemFS models when a sync
// fails before reaching it: the failed writes stay readable until power is
// lost.
//
//  1. A writes a=1, and the WAL's sync fails: Pebble stops. a=1 is in the
//     WAL in the page cache, and will never be durable (not acknowledged).
//  2. B's Open replays that WAL. Its flush fails (a table's sync fails)
//     and is retried. Meanwhile a compaction (a move: no table to sync)
//     writes a new MANIFEST. The retried flush's edit, which makes A's WAL
//     obsolete, is appended to it, and that sync fails: Pebble stops,
//     inside Open, before it creates a WAL of its own.
//  3. C's Open reads the MANIFEST with the edit still in it: there is no
//     WAL to replay, so Open writes no new MANIFEST. C serves a=1 and
//     acknowledges b=2 with Sync.
//  4. Power fails. The edit is lost, and so is A's WAL tail, so a=1 is;
//     b=2, synced after a=1 was served, is not.
func TestOpenDoesNotBuildOnAnUnsyncedManifest(t *testing.T) {
	mem := vfs.NewCrashableMem()

	// 1. A.
	var deadA, armedA atomic.Bool
	logA := &f4Logger{dead: &deadA, fatal: make(chan string, 1)}
	fsA := errorfs.Wrap(mem, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if deadA.Load() {
			return errors.New("the process is dead")
		}
		sync := op.Kind == errorfs.OpFileSync || op.Kind == errorfs.OpFileSyncData
		if armedA.Load() && sync && strings.HasSuffix(op.Path, ".log") {
			return syscall.EIO
		}
		return nil
	}))
	dA, err := Open("db", &Options{FS: fsA, Logger: logA, DisableAutomaticCompactions: true})
	if err != nil {
		t.Fatal(err)
	}
	// An L0 table for B's move compaction.
	if err := dA.Set([]byte("z"), []byte("0"), Sync); err != nil {
		t.Fatal(err)
	}
	if err := dA.Flush(); err != nil {
		t.Fatal(err)
	}
	armedA.Store(true)
	go func() { _ = dA.Set([]byte("a"), []byte("1"), Sync) }()
	select {
	case msg := <-logA.fatal:
		t.Logf("A stopped: %s", msg) // a=1 is written, its sync failed
	case <-time.After(10 * time.Second):
		t.Fatal("vacuous: the WAL's sync failure didn't stop A")
	}

	// 2. B.
	var deadB, rotated atomic.Bool
	logB := &f4Logger{dead: &deadB, fatal: make(chan string, 1)}
	fsB := f4NoLockFS{errorfs.Wrap(mem, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if deadB.Load() {
			return errors.New("the process is dead")
		}
		sync := op.Kind == errorfs.OpFileSync || op.Kind == errorfs.OpFileSyncData
		switch {
		case sync && strings.HasSuffix(op.Path, ".sst") && !rotated.Load():
			return syscall.EIO
		case op.Kind == errorfs.OpCreate && strings.Contains(op.Path, "marker.manifest."):
			rotated.Store(true) // the move's MANIFEST, synced, is current
		case sync && isManifest(op.Path) && rotated.Load():
			return syscall.EIO
		}
		return nil
	}))}
	openedB := make(chan error, 1)
	go func() {
		_, err := Open("db", &Options{FS: fsB, Logger: logB, L0CompactionThreshold: 1})
		openedB <- err
	}()
	select {
	case msg := <-logB.fatal:
		t.Logf("B stopped: %s", msg)
	case err := <-openedB:
		t.Fatalf("vacuous: B's Open returned (%v) without its MANIFEST sync stopping Pebble", err)
	case <-time.After(20 * time.Second):
		t.Fatal("vacuous: B neither stopped nor returned")
	}

	// 3. C.
	dC, err := Open("db", &Options{FS: f4NoLockFS{mem}, DisableAutomaticCompactions: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, closer, err := dC.Get([]byte("a")); err != nil {
		t.Fatalf("vacuous: C doesn't serve a=1: %v", err)
	} else {
		closer.Close()
	}
	if err := dC.Set([]byte("b"), []byte("2"), Sync); err != nil {
		t.Fatal(err)
	}
	// 4. The power loss, right after b=2's sync returned.
	crashed := mem.CrashClone(vfs.CrashCloneCfg{})

	d, err := Open("db", &Options{FS: crashed})
	if err != nil {
		t.Fatalf("Open after the power loss: %v", err)
	}
	defer d.Close()
	has := func(k string) bool {
		_, closer, err := d.Get([]byte(k))
		if err == nil {
			closer.Close()
		}
		return err == nil
	}
	if !has("b") {
		t.Fatal("vacuous: b=2, acknowledged synced, didn't survive the power loss")
	}
	if !has("a") {
		t.Fatal("after the power loss, b=2 (acknowledged synced) survived without a=1, which C served before it")
	}
}
