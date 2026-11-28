// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F8 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=excise-blob-refs-within-original), so it builds
// only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// TestExciseKeepsReferencedValueSizeBelowValueSize checks Metrics'
// definition of the blob value sizes across excises: the values that live
// tables reference (BlobFiles.ReferencedValueSize) are a part of all the
// values in live blob files (ValueSize). An excise splits a table into
// virtual tables on either side of the excised span, scaling each blob
// reference by the virtual table's share of the table's size; the two
// shares are estimated separately and can add up to more than the whole.
func TestExciseKeepsReferencedValueSizeBelowValueSize(t *testing.T) {
	dir := t.TempDir()
	opts := &Options{FS: vfs.Default, FormatMajorVersion: FormatNewest}
	opts.Experimental.ValueSeparationPolicy = func() ValueSeparationPolicy {
		return ValueSeparationPolicy{Enabled: true, MinimumSize: 32, MinimumMVCCGarbageSize: 32, MaxBlobReferenceDepth: 10}
	}
	d, err := Open(filepath.Join(dir, "db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	key := func(i int) []byte { return []byte(fmt.Sprintf("k%05d", i)) }
	const n = 2000
	for i := range n {
		if err := d.Set(key(i), []byte(strings.Repeat(fmt.Sprintf("%d", i%10), 100)), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		m := d.Metrics()
		t.Logf("%s: ReferencedValueSize %d, ValueSize %d", when, m.BlobFiles.ReferencedValueSize, m.BlobFiles.ValueSize)
		if m.BlobFiles.ReferencedValueSize > m.BlobFiles.ValueSize {
			t.Fatalf("%s: BlobFiles.ReferencedValueSize %d > ValueSize %d: the unreferenced value size is negative",
				when, m.BlobFiles.ReferencedValueSize, m.BlobFiles.ValueSize)
		}
	}
	check("after the flush")
	// Excise spans in the middle of what's left, one after another: each
	// splits a (virtual) table in two.
	for i, lo := range []int{1000, 500, 1500, 250, 1750, 750, 1250} {
		path := filepath.Join(dir, fmt.Sprintf("ingest-%d.sst", i))
		f, err := vfs.Default.Create(path, vfs.WriteCategoryUnspecified)
		if err != nil {
			t.Fatal(err)
		}
		w := sstable.NewWriter(objstorageprovider.NewFileWritable(f), d.opts.MakeWriterOptions(0, d.TableFormat()))
		if err := w.Set(key(lo), []byte("new")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := d.IngestAndExcise(context.Background(), []string{path}, nil, nil, KeyRange{Start: key(lo), End: key(lo + 10)}); err != nil {
			t.Fatal(err)
		}
		check(fmt.Sprintf("after excise %d [%s, %s)", i, key(lo), key(lo+10)))
	}
}
