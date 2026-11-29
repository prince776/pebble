// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F32 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=table-stats-skips-corrupt-blob), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/vfs"
)

// TestTableStatsFinishWithCorruptBlobFile corrupts a byte of a blob file's
// tail (its properties block or footer) and reopens the DB. The initial
// table stats load reads every blob file's properties; a corrupt one fails
// every time, so the load must give up on it (and report it), not retry it
// forever. Fails if TableStatsLoaded doesn't fire within 5s: the stats
// goroutine is still retrying, without pause.
func TestTableStatsFinishWithCorruptBlobFile(t *testing.T) {
	for _, back := range []int64{20, 40, 60, 80, 100} {
		t.Run(fmt.Sprint(back), func(t *testing.T) {
			mem := vfs.NewMem()
			opts := func() *Options {
				// Values of 256 bytes or more go to blob files by default.
				return &Options{FS: mem, FormatMajorVersion: FormatNewest, DisableAutomaticCompactions: true}
			}
			d, err := Open("db", opts())
			if err != nil {
				t.Fatal(err)
			}
			for i := range 20 {
				if err := d.Set([]byte(fmt.Sprintf("k%03d", i)), []byte(strings.Repeat("v", 300)), nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.Flush(); err != nil {
				t.Fatal(err)
			}
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
			ls, err := mem.List("db")
			if err != nil {
				t.Fatal(err)
			}
			var blob string
			for _, f := range ls {
				if strings.HasSuffix(f, ".blob") {
					blob = "db/" + f
				}
			}
			if blob == "" {
				t.Fatal("no blob file")
			}
			f27Edit(t, mem, blob, func(size int64) (int64, []byte) {
				f, err := mem.Open(blob)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				b := make([]byte, 1)
				if _, err := f.ReadAt(b, size-back); err != nil {
					t.Fatal(err)
				}
				b[0] ^= 0x10
				return size - back, b
			})

			loaded := make(chan struct{})
			var bgErrs []string
			o := opts()
			o.EventListener = &EventListener{
				TableStatsLoaded: func(TableStatsInfo) { close(loaded) },
				BackgroundError:  func(err error) { bgErrs = append(bgErrs, err.Error()) },
				// The default is fatal; this test is about what happens next.
				DataCorruption: func(DataCorruptionInfo) {},
			}
			d, err = Open("db", o)
			if err != nil {
				t.Logf("Open failed (the corruption is found there): %v", err)
				return
			}
			defer d.Close()
			select {
			case <-loaded:
				t.Logf("table stats loaded; background errors: %q", bgErrs)
			case <-time.After(5 * time.Second):
				t.Fatalf("table stats never finished loading after a corruption at %d bytes from the end of %s", back, blob)
			}
		})
	}
}
