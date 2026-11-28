// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F24 (DST.md): it fails on Pebble as it is (an invariants
// build), and passes with the candidate fix
// (DSTFIX=catalog-rotates-after-write-error), so it builds only with the
// dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/objstorage/remote"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// f24FS fails Syncs of files whose names contain target while armed.
type f24FS struct {
	vfs.FS
	target string
	armed  atomic.Bool
}

type f24File struct {
	vfs.File
	fs   *f24FS
	name string
}

func (fs *f24FS) Create(name string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.Create(name, c)
	if err != nil {
		return nil, err
	}
	return &f24File{File: f, fs: fs, name: name}, nil
}

func (f *f24File) Sync() error {
	if f.fs.armed.Load() && strings.Contains(filepath.Base(f.name), f.fs.target) {
		return &fs.PathError{Op: "sync", Path: f.name, Err: syscall.EIO}
	}
	return f.File.Sync()
}

// TestCatalogWriteErrorWritesNoDuplicate checks that a remote object
// catalog write that fails (its sync, EIO) doesn't leave the catalog
// unopenable. The provider puts a failed batch back and applies it again
// at its next sync (sharedSync), but the failed write had already
// appended the batch's record to the catalog file, so the file gets it
// twice.
//
// Fails if, after an external ingest whose catalog sync fails and one
// that succeeds, the reopen fails or panics ("version edit adds existing
// object" under invariants).
func TestCatalogWriteErrorWritesNoDuplicate(t *testing.T) {
	dir := t.TempDir()
	efs := &f24FS{FS: vfs.Default, target: "REMOTE-OBJ-CATALOG"}
	store := remote.NewInMem()
	loc := remote.MakeLocator("ext")
	opts := &Options{FS: efs, FormatMajorVersion: FormatNewest}
	opts.Experimental.RemoteStorage = remote.MakeSimpleFactory(map[remote.Locator]remote.Storage{loc: store})
	d, err := Open(filepath.Join(dir, "db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	ingest := func(i int) error {
		name := fmt.Sprintf("ext-%d.sst", i)
		obj, err := store.CreateObject(name)
		if err != nil {
			t.Fatal(err)
		}
		w := sstable.NewWriter(objstorageprovider.NewRemoteWritable(obj), d.opts.MakeWriterOptions(0, d.TableFormat()))
		if err := w.Set([]byte(fmt.Sprintf("%03d", i)), []byte("v")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		size, _ := store.Size(name)
		_, err = d.IngestExternalFiles(context.Background(), []ExternalFile{{Locator: loc, ObjName: name, Size: uint64(size),
			StartKey: []byte(fmt.Sprintf("k%03d", i)), EndKey: []byte(fmt.Sprintf("k%03d", i+1)), HasPointKey: true, SyntheticPrefix: []byte("k")}})
		return err
	}
	if err := ingest(1); err != nil {
		t.Fatal(err)
	}
	efs.armed.Store(true)
	err = ingest(2)
	efs.armed.Store(false)
	t.Logf("ingest with the catalog sync failing: %v", err)
	if err == nil {
		t.Fatal("vacuous: the ingest with the catalog sync failing succeeded")
	}
	if err := ingest(3); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("reopen panicked: %v", r)
			}
		}()
		d, err = Open(filepath.Join(dir, "db"), opts)
	}()
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	d.Close()
}
