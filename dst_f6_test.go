// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F6 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=checkpoint-empty-manifest), so it builds only with
// the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// TestCheckpointAfterFailedOpen checks that a checkpoint taken after an
// Open that was retried opens. The first Open of a new store fails to
// create its WAL (one injected error), after writing the MANIFEST and its
// marker. The retry finds no WAL to replay, so no version edit writes a
// new MANIFEST, and Checkpoint used to copy 0 bytes of the loaded one: the
// checkpoint doesn't open ("malformed manifest file").
func TestCheckpointAfterFailedOpen(t *testing.T) {
	dir := t.TempDir()
	dbDir := filepath.Join(dir, "db")
	var failed atomic.Bool
	fs := errorfs.Wrap(vfs.Default, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if op.Kind == errorfs.OpCreate && strings.HasSuffix(op.Path, ".log") && failed.CompareAndSwap(false, true) {
			return errors.New("injected error creating the WAL")
		}
		return nil
	}))
	if d, err := Open(dbDir, &Options{FS: fs}); err == nil {
		d.Close()
		t.Fatal("the first Open succeeded: the injected error didn't happen")
	}
	d, err := Open(dbDir, &Options{FS: fs})
	if err != nil {
		t.Fatalf("the retried Open: %v", err)
	}
	if err := d.Set([]byte("a"), []byte("1"), Sync); err != nil {
		t.Fatal(err)
	}
	ckDir := filepath.Join(dir, "checkpoint")
	if err := d.Checkpoint(ckDir); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ckDir, &Options{FS: vfs.Default, ErrorIfNotExists: true})
	if err != nil {
		t.Fatalf("the checkpoint doesn't open: %v", err)
	}
	defer c.Close()
	v, closer, err := c.Get([]byte("a"))
	if err != nil {
		t.Fatalf("the checkpoint lost a: %v", err)
	}
	defer closer.Close()
	if string(v) != "1" {
		t.Fatalf("the checkpoint holds a=%q, want 1", v)
	}
}
