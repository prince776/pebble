// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F26 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=catalog-checkpoint-keeps-numbering), so it builds
// only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"fmt"
	"testing"

	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/objstorage/remote"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// TestCheckpointCatalogSurvivesReopens checks that a checkpoint of a DB
// with remote objects can be opened, written, and opened again.
//
// The remote object catalog names its files by its marker's iteration:
// a new catalog file is REMOTE-OBJ-CATALOG-<next iteration>, and the one
// it replaces is removed. A checkpoint copies the catalog under its
// current name, with a new marker at iteration 1. When that name is
// REMOTE-OBJ-CATALOG-000002 (the source rotated its catalog once), the
// checkpoint's first new catalog file takes the same name: it overwrites
// the current one, then removes "the old one", its own file. The next
// Open fails: the marker names a file that doesn't exist.
func TestCheckpointCatalogSurvivesReopens(t *testing.T) {
	mem := vfs.NewMem()
	ext := remote.NewInMem()
	loc := remote.MakeLocator("ext")
	opts := func() *Options {
		o := &Options{FS: mem, FormatMajorVersion: FormatNewest}
		o.Experimental.RemoteStorage = remote.MakeSimpleFactory(map[remote.Locator]remote.Storage{loc: ext})
		return o
	}
	n := 0
	ingest := func(d *DB) {
		n++
		name := fmt.Sprintf("ext-%d.sst", n)
		obj, err := ext.CreateObject(name)
		if err != nil {
			t.Fatal(err)
		}
		w := sstable.NewWriter(objstorageprovider.NewRemoteWritable(obj), d.opts.MakeWriterOptions(0, d.TableFormat()))
		key := []byte(fmt.Sprintf("k%d", n))
		if err := w.Set(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		size, err := ext.Size(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.IngestExternalFiles(context.Background(), []ExternalFile{{
			Locator: loc, ObjName: name, Size: uint64(size),
			StartKey: key, EndKey: key, EndKeyIsInclusive: true, HasPointKey: true,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	catalogs := func(dir string) (names []string) {
		ls, _ := mem.List(dir)
		for _, f := range ls {
			if len(f) > 18 && f[:18] == "REMOTE-OBJ-CATALOG" {
				names = append(names, f)
			}
		}
		return names
	}

	// The source rotates its catalog once: REMOTE-OBJ-CATALOG-000002.
	for range 2 {
		d, err := Open("db", opts())
		if err != nil {
			t.Fatal(err)
		}
		ingest(d)
		if n == 2 {
			if err := d.Checkpoint("ckpt"); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("the source's catalogs: %v; the checkpoint's: %v", catalogs("db"), catalogs("ckpt"))

	// The checkpoint, opened and written: its catalog rotates.
	d, err := Open("ckpt", opts())
	if err != nil {
		t.Fatal(err)
	}
	ingest(d)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("the checkpoint's catalogs after its first rotation: %v", catalogs("ckpt"))

	d, err = Open("ckpt", opts())
	if err != nil {
		t.Fatalf("the checkpoint doesn't open again: %v", err)
	}
	defer d.Close()
	for i := 1; i <= n; i++ {
		if _, closer, err := d.Get([]byte(fmt.Sprintf("k%d", i))); err != nil {
			t.Fatalf("k%d: %v", i, err)
		} else {
			closer.Close()
		}
	}
}
