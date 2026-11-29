// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F34 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=catalog-open-closes-on-error), so it builds only with
// the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/pebble/objstorage/remote"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// TestFailedCatalogLoadLeaksNoFile checks that an Open whose remote object
// catalog fails to load releases what it opened. The DB has remote storage
// configured (so a catalog file exists); the reopen's read of that file
// fails (EIO). Fails if a file (the data directory, held by the catalog's
// marker) stays open after the failed Open.
func TestFailedCatalogLoadLeaksNoFile(t *testing.T) {
	dir := t.TempDir()
	var armed atomic.Bool
	inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
		if armed.Load() && strings.Contains(op.Path, "REMOTE-OBJ-CATALOG") &&
			(op.Kind == errorfs.OpFileRead || op.Kind == errorfs.OpFileReadAt) {
			return syscall.EIO
		}
		return nil
	})
	fs := &f10OpenFS{FS: errorfs.Wrap(vfs.Default, inj), open: map[*f10File]string{}}
	store := remote.NewInMem()
	opts := func() *Options {
		o := &Options{FS: fs, FormatMajorVersion: FormatNewest}
		o.Experimental.RemoteStorage = remote.MakeSimpleFactory(map[remote.Locator]remote.Storage{remote.MakeLocator("f34"): store})
		return o
	}
	d, err := Open(filepath.Join(dir, "db"), opts())
	if err != nil {
		t.Fatal(err)
	}
	// The catalog file is written when the DB first records a creator ID.
	if err := d.SetCreatorID(1); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	if _, err := Open(filepath.Join(dir, "db"), opts()); err == nil {
		t.Fatal("Open succeeded: the injected error didn't happen")
	} else {
		t.Logf("Open failed: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, n := range fs.open {
		t.Errorf("still open after the failed Open: %s", n)
	}
}
