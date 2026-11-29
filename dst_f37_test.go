// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Findings F37 and F38 (DST.md): each test fails on Pebble as it is, and
// passes with its candidate fix (DSTFIX=catalog-keeps-file-on-marker-error,
// DSTFIX=catalog-checkpoint-closes-marker), so they build only with the
// dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/objstorage/remote"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// f37CloseErrFS makes Close of a file whose path matches fail with EIO
// while armed, after closing it (as close(2) does).
type f37CloseErrFS struct {
	vfs.FS
	armed *atomic.Bool
	match func(path string) bool
}

type f37File struct {
	vfs.File
	armed *atomic.Bool
}

func (f *f37File) Close() error {
	err := f.File.Close()
	if err == nil && f.armed.Load() {
		return syscall.EIO
	}
	return err
}

func (fs f37CloseErrFS) Create(name string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.Create(name, c)
	if err != nil || !fs.match(name) {
		return f, err
	}
	return &f37File{File: f, armed: fs.armed}, nil
}

var f37Locator = remote.MakeLocator("f37")

func f37Options(fs vfs.FS, store remote.Storage) *Options {
	o := &Options{FS: fs, FormatMajorVersion: FormatNewest}
	o.Experimental.RemoteStorage = remote.MakeSimpleFactory(map[remote.Locator]remote.Storage{f37Locator: store})
	return o
}

// TestCatalogMarkerErrorKeepsTheDBOpenable checks Marker.Move's contract
// from the catalog's side: after a failed Move the marker may name the new
// catalog file, so that file must survive. The first catalog write (setting
// the creator ID) creates the catalog file and moves the marker to it; the
// new marker file's Close fails (EIO). Fails if the DB can't be opened
// afterwards.
func TestCatalogMarkerErrorKeepsTheDBOpenable(t *testing.T) {
	var armed atomic.Bool
	fs := f37CloseErrFS{FS: vfs.NewMem(), armed: &armed, match: func(p string) bool {
		return strings.Contains(p, "marker.remote-obj-catalog")
	}}
	store := remote.NewInMem()
	d, err := Open("db", f37Options(fs, store))
	if err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	t.Logf("SetCreatorID: %v", d.SetCreatorID(1))
	armed.Store(false)
	_ = d.Close()
	d, err = Open("db", f37Options(fs, store))
	if err != nil {
		t.Fatalf("reopen after a failed catalog marker Move: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestCatalogCheckpointMarkerErrorLeaksNoFile checks that a checkpoint
// whose remote-catalog marker Move fails (the marker file's Close: EIO)
// releases the checkpoint directory's handle. Fails if a file stays open
// after the failed Checkpoint and the DB's Close.
func TestCatalogCheckpointMarkerErrorLeaksNoFile(t *testing.T) {
	var armed atomic.Bool
	inner := f37CloseErrFS{FS: vfs.NewMem(), armed: &armed, match: func(p string) bool {
		return strings.HasPrefix(p, "ckpt") && strings.Contains(p, "marker.remote-obj-catalog")
	}}
	fs := &f10OpenFS{FS: inner, open: map[*f10File]string{}}
	store := remote.NewInMem()
	d, err := Open("db", f37Options(fs, store))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetCreatorID(1); err != nil {
		t.Fatal(err)
	}
	// An external file, so the checkpoint has remote objects and copies the
	// catalog.
	obj, err := store.CreateObject("x.sst")
	if err != nil {
		t.Fatal(err)
	}
	w := sstable.NewWriter(objstorageprovider.NewRemoteWritable(obj), d.opts.MakeWriterOptions(0, d.TableFormat()))
	if err := errors.CombineErrors(w.Set([]byte("x"), []byte("1")), w.Close()); err != nil {
		t.Fatal(err)
	}
	size, err := store.Size("x.sst")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.IngestExternalFiles(context.Background(), []ExternalFile{{Locator: f37Locator, ObjName: "x.sst",
		Size: uint64(size), StartKey: []byte("x"), EndKey: []byte("y"), HasPointKey: true}}); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	t.Logf("Checkpoint: %v", d.Checkpoint("ckpt"))
	armed.Store(false)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, n := range fs.open {
		t.Errorf("still open after the failed Checkpoint and Close: %s", n)
	}
}
