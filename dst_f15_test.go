// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F15 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=excise-bounds-check-iter-error), so it builds only
// with the dstbugs tag.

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
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// f15FS fails reads of one file with EIO while armed.
type f15FS struct {
	vfs.FS
	target atomic.Value // string: the file name's suffix
	armed  atomic.Bool
	skip   atomic.Int64 // reads of the target to let through first
}

type f15File struct {
	vfs.File
	fs   *f15FS
	name string
}

func (fs *f15FS) wrap(name string, f vfs.File, err error) (vfs.File, error) {
	if err != nil {
		return nil, err
	}
	return &f15File{File: f, fs: fs, name: name}, nil
}

func (fs *f15FS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.Open(name, opts...)
	return fs.wrap(name, f, err)
}

func (f *f15File) fail() bool {
	t, _ := f.fs.target.Load().(string)
	return f.fs.armed.Load() && t != "" && strings.HasSuffix(f.name, t) && f.fs.skip.Add(-1) < 0
}

func (f *f15File) ReadAt(p []byte, off int64) (int, error) {
	if f.fail() {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: syscall.EIO}
	}
	return f.File.ReadAt(p, off)
}

func (f *f15File) Read(p []byte) (int, error) {
	if f.fail() {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: syscall.EIO}
	}
	return f.File.Read(p)
}

// TestExciseKeepsDataOnReadError checks that an excise either keeps the
// data outside its span or fails. An excise that splits a table reads the
// table to find the tight bounds of what is left on each side
// (determineLeftTableBounds, determineRightTableBounds). Fails if, with
// that read failing (EIO), the excise succeeds and the keys outside its
// span are gone: the failed SeekLT returned nil, which reads as "no keys
// to the left", and the left side was dropped.
func TestExciseKeepsDataOnReadError(t *testing.T) {
	dir := t.TempDir()
	fs := &f15FS{FS: vfs.Default}
	key := func(i int) []byte { return []byte(fmt.Sprintf("k%05d", i)) }
	open := func() *DB {
		opts := &Options{FS: fs, FormatMajorVersion: FormatNewest, DisableAutomaticCompactions: true}
		d, err := Open(filepath.Join(dir, "db"), opts)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := open()
	for i := range 2000 {
		if err := d.Set(key(i), []byte(strings.Repeat("v", 100)), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen: a cold block cache, so the excise must read the table.
	d = open()
	defer d.Close()
	d.waitTableStats()
	var table string
	for _, ls := range d.DebugCurrentVersion().AllLevelsAndSublevels() {
		for m := range ls.All() {
			table = fmt.Sprintf("%s.sst", m.TableBacking.DiskFileNum)
		}
	}

	path := filepath.Join(dir, "ingest.sst")
	f, err := vfs.Default.Create(path, vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatal(err)
	}
	w := sstable.NewWriter(objstorageprovider.NewFileWritable(f), d.opts.MakeWriterOptions(0, d.TableFormat()))
	if err := w.Set(key(1000), []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	fs.target.Store(table)
	fs.armed.Store(true)
	_, err = d.IngestAndExcise(context.Background(), []string{path}, nil, nil, KeyRange{Start: key(1000), End: key(1010)})
	fs.armed.Store(false)
	if err != nil {
		t.Logf("the excise failed, keeping the data: %v", err)
		return
	}
	for _, k := range []int{0, 999, 1500, 1999} {
		if _, closer, err := d.Get(key(k)); err != nil {
			t.Fatalf("after an excise of [%s, %s) whose table read failed, %s: %v (the excise succeeded)", key(1000), key(1010), key(k), err)
		} else {
			closer.Close()
		}
	}
}
