// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F33 (DST.md): with the other known fixes on (knownFixes; without
// blob-rewrite-abort's, a failed rewrite panics on its buffer pool first), it
// fails without the candidate fix (DSTFIX=blob-rewrite-reports-failure: 26,227
// failed rewrites of the same file in 2s, none reported) and passes with it.
// It builds only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/vfs"
)

// TestBlobRewriteOfCorruptFileIsReported makes a blob file half garbage, so
// that a blob file rewrite picks it, corrupts the middle of it, and reopens
// the DB with automatic compactions on. Every rewrite of that file fails.
// The failure must reach the compaction loop: reported as a background
// error, and the file not picked again at once. Fails if, within 2s, the
// rewrite is retried 10 times or more, or no background error reports it.
func TestBlobRewriteOfCorruptFileIsReported(t *testing.T) {
	mem := vfs.NewMem()
	var mu sync.Mutex
	rewrites, failed, bgErrs := 0, 0, 0
	opts := func(listen bool) *Options {
		o := &Options{FS: mem, FormatMajorVersion: FormatNewest, DisableAutomaticCompactions: !listen}
		o.Experimental.ValueSeparationPolicy = func() ValueSeparationPolicy {
			return ValueSeparationPolicy{
				Enabled:                  true,
				MinimumSize:              256,
				MinimumMVCCGarbageSize:   1 << 10,
				MaxBlobReferenceDepth:    10,
				RewriteMinimumAge:        0,
				GarbageRatioLowPriority:  0.01,
				GarbageRatioHighPriority: 0.02,
			}
		}
		if listen {
			o.EventListener = &EventListener{
				BlobFileRewriteEnd: func(info BlobFileRewriteInfo) {
					mu.Lock()
					defer mu.Unlock()
					rewrites++
					if info.Err != nil {
						failed++
					}
				},
				BackgroundError: func(error) { mu.Lock(); bgErrs++; mu.Unlock() },
				DataCorruption:  func(DataCorruptionInfo) {}, // the default is fatal
			}
		}
		return o
	}
	d, err := Open("db", opts(false))
	if err != nil {
		t.Fatal(err)
	}
	key := func(i int) []byte { return []byte(fmt.Sprintf("k%03d", i)) }
	for i := range 100 {
		if err := d.Set(key(i), []byte(strings.Repeat("a", 300)), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Flush(); err != nil {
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
	// Overwrite half the keys and compact: their old values in the first
	// blob file become garbage.
	for i := 0; i < 100; i += 2 {
		if err := d.Set(key(i), []byte(strings.Repeat("b", 300)), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := d.Compact(context.Background(), key(0), key(100), false); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	f27Edit(t, mem, blob, func(size int64) (int64, []byte) {
		f, err := mem.Open(blob)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b := make([]byte, 1)
		if _, err := f.ReadAt(b, size/3); err != nil {
			t.Fatal(err)
		}
		b[0] ^= 0x10
		return size / 3, b
	})

	d, err = Open("db", opts(true))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	time.Sleep(2 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	t.Logf("in 2s: %d blob file rewrites, %d failed; %d background errors", rewrites, failed, bgErrs)
	if failed == 0 {
		t.Fatal("no blob file rewrite failed: the test didn't reach the corrupt file")
	}
	if failed >= 10 {
		t.Errorf("the corrupt blob file's rewrite was retried %d times in 2s", failed)
	}
	if bgErrs == 0 {
		t.Errorf("the failed rewrite was never reported as a background error")
	}
}
