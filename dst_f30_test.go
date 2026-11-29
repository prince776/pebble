// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F30 (DST.md): it fails on Pebble as it is (the test binary panics)
// and passes with the candidate fix
// (DSTFIX=compaction-elision-returns-read-error), so it builds only with the
// dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// TestCompactionElidingSingleDeleteReturnsReadError compacts a SINGLEDEL of
// "k000" (in L0) onto L6, which holds a SET of every key, one key per block,
// with no snapshot: the compaction elides the SINGLEDEL and the SET, then
// reads on. For each n, the n-th sstable read of the compaction fails (EIO).
// A failed read must fail the compaction with an error, wherever it lands;
// without the fix, a read that fails while the iterator steps past the
// elided SET panics the process ("Release called on a BufferPool with in-use
// buffers", raised while unwinding the first panic).
func TestCompactionElidingSingleDeleteReturnsReadError(t *testing.T) {
	const keys = 30
	failed := 0
	for n := int64(1); n <= 40; n++ {
		var armed atomic.Bool
		var reads atomic.Int64
		inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
			if armed.Load() && op.Kind == errorfs.OpFileReadAt && strings.HasSuffix(op.Path, ".sst") && reads.Add(1) == n {
				return syscall.EIO
			}
			return nil
		})
		opts := &Options{
			FS:                          errorfs.Wrap(vfs.NewMem(), inj),
			FormatMajorVersion:          FormatNewest,
			DisableAutomaticCompactions: true,
			// Each table open is a fresh read, not a cached one.
			CacheSize: 1,
		}
		for i := range opts.Levels {
			opts.Levels[i] = LevelOptions{BlockSize: 1, IndexBlockSize: 1}
		}
		d, err := Open("db", opts)
		if err != nil {
			t.Fatal(err)
		}
		key := func(i int) []byte { return []byte(fmt.Sprintf("k%03d", i)) }
		for i := range keys {
			if err := d.Set(key(i), []byte("v"), nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.Flush(); err != nil {
			t.Fatal(err)
		}
		if err := d.Compact(context.Background(), key(0), key(keys), false); err != nil { // to L6
			t.Fatal(err)
		}
		if err := d.SingleDelete(key(0), nil); err != nil {
			t.Fatal(err)
		}
		if err := d.Flush(); err != nil {
			t.Fatal(err)
		}
		armed.Store(true)
		if err := d.Compact(context.Background(), key(0), key(keys), false); err != nil {
			failed++
		}
		armed.Store(false)
		if err := d.Close(); err != nil {
			t.Logf("n=%d: close: %v", n, err)
		}
	}
	if failed == 0 {
		t.Fatal("no injected read failed a compaction: the test didn't inject where it meant to")
	}
	t.Logf("%d of 40 compactions failed with the read error, none panicked", failed)
}
