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

	"github.com/cockroachdb/pebble/internal/manifest"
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

// TestExciseThenCompactKeepsReferencedValueSizeBelowValueSize is F8's
// second mechanism (DST.md §11.1, seen first in the plant sweep): an excise
// leaves two virtual tables on one backing, each with a blob reference
// estimated from its share of the table's size. Compacting one of them
// gives its output an exact reference, while the other keeps its estimate;
// when the values sit unevenly across the key space, the exact count and the
// sibling's estimate add up to more than the blob file holds. It turns on
// the first mechanism's candidate fix (excise-blob-refs-within-original),
// so the excise alone stays within ValueSize and only the compaction can
// push the sum over. There is no candidate fix for this one: it fails.
//
// It also computes what the sum would be if each backing's references
// counted once rather than per virtual table (the backing's exact
// BackingValueSize, once per backing, while any of its virtual tables is
// live), and logs whether that accounting would stay within ValueSize.
func TestExciseThenCompactKeepsReferencedValueSizeBelowValueSize(t *testing.T) {
	t.Setenv("DSTFIX", "excise-blob-refs-within-original")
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
	// The first half of the keys have values big enough to go to a blob
	// file; the second half keep theirs in the table.
	const n = 2000
	for i := range n {
		v := strings.Repeat(fmt.Sprintf("%d", i%10), 100)
		if i >= n/2 {
			v = v[:20]
		}
		if err := d.Set(key(i), []byte(v), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	once := func() (sum uint64) {
		backings := map[*manifest.TableBacking]bool{}
		for _, ls := range d.DebugCurrentVersion().AllLevelsAndSublevels() {
			for m := range ls.All() {
				for _, ref := range m.BlobReferences {
					if !m.Virtual {
						sum += ref.ValueSize
					} else if !backings[m.TableBacking] {
						sum += ref.BackingValueSize
					}
				}
				if m.Virtual {
					backings[m.TableBacking] = true
				}
			}
		}
		return sum
	}
	check := func(when string) {
		m := d.Metrics()
		o := once()
		t.Logf("%s: ReferencedValueSize %d, counted once per backing %d, ValueSize %d\n%s",
			when, m.BlobFiles.ReferencedValueSize, o, m.BlobFiles.ValueSize, d.DebugString())
		if o > m.BlobFiles.ValueSize {
			t.Logf("%s: counting each backing once would also exceed ValueSize (%d > %d)", when, o, m.BlobFiles.ValueSize)
		}
		if m.BlobFiles.ReferencedValueSize > m.BlobFiles.ValueSize {
			t.Fatalf("%s: BlobFiles.ReferencedValueSize %d > ValueSize %d: the unreferenced value size is negative",
				when, m.BlobFiles.ReferencedValueSize, m.BlobFiles.ValueSize)
		}
	}
	check("after the flush")
	// Excise a span among the small values: the left virtual table holds
	// every separated value, the right one none, but each is estimated by
	// size.
	lo := 1500
	path := filepath.Join(dir, "ingest.sst")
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
	check(fmt.Sprintf("after the excise of [%s, %s)", key(lo), key(lo+10)))
	// Compact the left virtual table alone, twice: the first compaction
	// moves it down a level as it is; the second merges it with a newer
	// write to one of its keys, so the output is a physical table whose
	// reference is exact, while the right virtual table keeps its estimate.
	if err := d.Compact(context.Background(), key(0), key(lo), false); err != nil {
		t.Fatal(err)
	}
	check(fmt.Sprintf("after compacting [%s, %s)", key(0), key(lo)))
	if err := d.Set(key(0), []byte("small"), nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := d.Compact(context.Background(), key(0), key(lo), false); err != nil {
		t.Fatal(err)
	}
	check(fmt.Sprintf("after rewriting %s and compacting [%s, %s) again", key(0), key(0), key(lo)))
}
