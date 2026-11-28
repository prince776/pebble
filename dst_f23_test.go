// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F23 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=compaction-first-checks-error), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/internal/testkeys"
	"github.com/cockroachdb/pebble/vfs"
)

// TestCompactionKeepsDataOnReadError checks that a compaction whose input
// read fails (EIO) either fails or keeps every key. Two L0 tables hold the
// same 200 keys, and each holds a range key too. A cold reopen and a Get
// load the tables and their first point blocks, so the reads that a
// compaction makes next are its range-key block reads.
//
// Fails if a compaction over a failing read succeeds and leaves fewer
// than 200 keys. compact.Iter.First doesn't read its input's error when
// the input's First returns nil. The interleaving iterator returns nil on
// a range-key error, and its Close drops that error. So the compaction
// sees an empty input, writes nothing, succeeds, and deletes its inputs.
// The rangeKeys=false case is the control: with no range keys, every
// failing read fails the compaction.
func TestCompactionKeepsDataOnReadError(t *testing.T) {
	key := func(i int) []byte { return []byte(fmt.Sprintf("k%05d", i)) }
	for _, rangeKeys := range []bool{false, true} {
		t.Run(fmt.Sprintf("rangeKeys=%v", rangeKeys), func(t *testing.T) {
			dir := t.TempDir()
			fs := &f15FS{FS: vfs.Default}
			open := func(dir string) *DB {
				opts := &Options{FS: fs, FormatMajorVersion: FormatNewest, DisableAutomaticCompactions: true, Comparer: testkeys.Comparer}
				d, err := Open(filepath.Join(dir, "db"), opts)
				if err != nil {
					t.Fatal(err)
				}
				return d
			}
			d := open(dir)
			for round := range 2 {
				for i := range 200 {
					if err := d.Set(key(i), []byte(strings.Repeat("v", 100)), nil); err != nil {
						t.Fatal(err)
					}
				}
				if rangeKeys {
					if err := d.RangeKeySet(key(10*round), key(10*round+50), []byte("@5"), []byte("rk"), nil); err != nil {
						t.Fatal(err)
					}
				}
				if err := d.Flush(); err != nil {
					t.Fatal(err)
				}
			}
			var tables []string
			for _, ls := range d.DebugCurrentVersion().AllLevelsAndSublevels() {
				for m := range ls.All() {
					tables = append(tables, fmt.Sprintf("%s.sst", m.TableBacking.DiskFileNum))
				}
			}
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
			failed := 0
			for _, table := range tables {
				for skip := range 8 {
					// A copy of the DB per case: a compaction that succeeds
					// changes it.
					cdir := t.TempDir()
					if _, err := vfs.Clone(vfs.Default, vfs.Default, filepath.Join(dir, "db"), filepath.Join(cdir, "db")); err != nil {
						t.Fatal(err)
					}
					d := open(cdir)
					if _, closer, err := d.Get(key(0)); err != nil {
						t.Fatal(err)
					} else {
						closer.Close()
					}
					fs.skip.Store(int64(skip))
					fs.target.Store(table)
					fs.armed.Store(true)
					err := d.Compact(context.Background(), key(0), key(1000), false)
					fs.armed.Store(false)
					if err != nil {
						failed++
					}
					it, _ := d.NewIter(nil)
					n := 0
					for valid := it.First(); valid; valid = it.Next() {
						n++
					}
					if cerr := it.Close(); cerr != nil {
						t.Fatal(cerr)
					}
					if n != 200 {
						t.Errorf("a compaction with read %d of %s failing returned %v and left %d of 200 keys", skip+1, table, err, n)
					}
					if err := d.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
			if failed == 0 {
				t.Fatal("no compaction failed: no read failed, so the test checked nothing")
			}
		})
	}
}
