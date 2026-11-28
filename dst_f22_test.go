// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F22 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=efos-get-value-error), so it builds only with the
// dstbugs tag.

//go:build dstbugs

package pebble

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
)

// TestEFOSGetReportsValueError checks that a Get through an eventually
// file-only snapshot reports a failure to read the value. Fails if, with
// the value in a blob file whose reads fail (EIO), EFOS.Get returns no
// error and a value other than the one written (it returns iter.Value(),
// which drops the error: an empty value, as though it were the key's).
func TestEFOSGetReportsValueError(t *testing.T) {
	dir := t.TempDir()
	fs := &f15FS{FS: vfs.Default}
	open := func() *DB {
		opts := &Options{FS: fs, FormatMajorVersion: FormatNewest, DisableAutomaticCompactions: true}
		opts.Experimental.ValueSeparationPolicy = func() ValueSeparationPolicy {
			return ValueSeparationPolicy{Enabled: true, MinimumSize: 64, MinimumMVCCGarbageSize: 64, MaxBlobReferenceDepth: 10}
		}
		d, err := Open(filepath.Join(dir, "db"), opts)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := open()
	want := []byte(strings.Repeat("v", 1024))
	if err := d.Set([]byte("a"), want, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d = open() // a cold cache: the Get must read the blob file
	defer d.Close()
	es := d.NewEventuallyFileOnlySnapshot([]KeyRange{{Start: []byte("a"), End: []byte("b")}})
	defer es.Close()
	fs.target.Store(".blob")
	fs.armed.Store(true)
	v, closer, err := es.Get([]byte("a"))
	got := bytes.Clone(v)
	if closer != nil {
		closer.Close()
	}
	fs.armed.Store(false)
	if err == nil && !bytes.Equal(got, want) {
		t.Fatalf("EFOS.Get returned no error and a %d-byte value, not the %d bytes written, while the blob file's reads failed", len(got), len(want))
	}
	t.Logf("EFOS.Get: %d bytes, %v", len(got), err)
}
