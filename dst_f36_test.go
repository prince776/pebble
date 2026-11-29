// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F36 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=version-set-close-closes-marker), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
)

// f36CloseErrFS makes Close of a MANIFEST file return EIO while armed,
// after closing it (as close(2) does).
type f36CloseErrFS struct {
	vfs.FS
	armed *atomic.Bool
}

type f36File struct {
	vfs.File
	armed *atomic.Bool
}

func (f *f36File) Close() error {
	err := f.File.Close()
	if err == nil && f.armed.Load() {
		return syscall.EIO
	}
	return err
}

func (fs f36CloseErrFS) wrap(name string, f vfs.File, err error) (vfs.File, error) {
	if err != nil || !strings.Contains(fs.PathBase(name), "MANIFEST") {
		return f, err
	}
	return &f36File{File: f, armed: fs.armed}, nil
}

func (fs f36CloseErrFS) Create(name string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.Create(name, c)
	return fs.wrap(name, f, err)
}

func (fs f36CloseErrFS) ReuseForWrite(o, n string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.ReuseForWrite(o, n, c)
	return fs.wrap(n, f, err)
}

// TestCloseWithFailedManifestCloseLeaksNoFile checks that DB.Close releases
// every file when closing the MANIFEST fails (EIO from close). Fails if a
// file (the data directory, held by the manifest's marker) stays open.
func TestCloseWithFailedManifestCloseLeaksNoFile(t *testing.T) {
	var armed atomic.Bool
	fs := &f10OpenFS{FS: f36CloseErrFS{FS: vfs.NewMem(), armed: &armed}, open: map[*f10File]string{}}
	d, err := Open("db", &Options{FS: fs, FormatMajorVersion: FormatNewest})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Set([]byte("a"), []byte("1"), Sync); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	t.Logf("Close: %v", d.Close())
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, n := range fs.open {
		t.Errorf("still open after Close: %s", n)
	}
}
