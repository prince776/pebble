// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F19 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=checkpoint-drops-wal-dir), so it builds only with
// the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"path/filepath"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
)

// TestCheckpointOfWALDirOpens checks that a checkpoint of a DB whose WAL
// is in a WALDir opens with default options: Checkpoint copies the WALs
// into the checkpoint ("The WAL, MANIFEST, OPTIONS, and sstables will be
// copied into the snapshot"). Fails if Open refuses the checkpoint, or it
// lacks a write the WAL alone held.
func TestCheckpointOfWALDirOpens(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(filepath.Join(dir, "db"), &Options{FS: vfs.Default, WALDir: filepath.Join(dir, "wal")})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Set([]byte("a"), []byte("1"), Sync); err != nil { // in the WAL only
		t.Fatal(err)
	}
	ck := filepath.Join(dir, "checkpoint")
	if err := d.Checkpoint(ck); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ck, &Options{FS: vfs.Default, ErrorIfNotExists: true})
	if err != nil {
		t.Fatalf("the checkpoint doesn't open: %v", err)
	}
	defer c.Close()
	v, closer, err := c.Get([]byte("a"))
	if err != nil {
		t.Fatalf("the checkpoint lacks a: %v", err)
	}
	defer closer.Close()
	if string(v) != "1" {
		t.Fatalf("a = %q in the checkpoint", v)
	}
}
