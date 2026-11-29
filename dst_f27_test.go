// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F27 (DST.md): TestWALCorruptionInLastBlockIsReported fails on
// Pebble as it is and passes with the candidate fix
// (DSTFIX=wal-corruption-scans-own-block); TestWALTornTailStillOpens passes
// with and without it. They build only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
)

// f27Synced writes n keys, each with Sync, into a new DB on a crashable
// MemFS, and returns the synced state (a crash clone) and its WAL's name.
// The WAL is one 32KB block (40 small keys are about 3KB).
func f27Synced(t *testing.T, n int) (*vfs.MemFS, string) {
	t.Helper()
	mem := vfs.NewCrashableMem()
	d, err := Open("db", &Options{FS: mem, FormatMajorVersion: FormatNewest})
	if err != nil {
		t.Fatal(err)
	}
	// A new DB's first WAL is created before Open ratchets the format, so
	// it has no sync chunks (F28): rotate to one created at FormatNewest.
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if err := d.Set([]byte(fmt.Sprintf("k%03d", i)), []byte(strings.Repeat("v", 50)), Sync); err != nil {
			t.Fatal(err)
		}
	}
	c := mem.CrashClone(vfs.CrashCloneCfg{})
	_ = d.Close()
	ls, err := c.List("db")
	if err != nil {
		t.Fatal(err)
	}
	var wal string
	for _, f := range ls {
		if strings.HasSuffix(f, ".log") && f > strings.TrimPrefix(wal, "db/") {
			wal = "db/" + f // the newest
		}
	}
	if wal == "" {
		t.Fatal("no WAL")
	}
	return c, wal
}

// f27Edit changes the WAL in place (and syncs it, so the change is durable).
func f27Edit(t *testing.T, fs *vfs.MemFS, wal string, edit func(size int64) (off int64, b []byte)) {
	t.Helper()
	st, err := fs.Stat(wal)
	if err != nil {
		t.Fatal(err)
	}
	off, b := edit(st.Size())
	f, err := fs.OpenReadWrite(wal, vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(b, off); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// f27Keys opens the DB and counts which of the n keys it holds.
func f27Keys(t *testing.T, fs *vfs.MemFS, n int) (int, error) {
	t.Helper()
	d, err := Open("db", &Options{FS: fs, FormatMajorVersion: FormatNewest})
	if err != nil {
		return 0, err
	}
	defer d.Close()
	got := 0
	for i := range n {
		if _, closer, err := d.Get([]byte(fmt.Sprintf("k%03d", i))); err == nil {
			got++
			closer.Close()
		}
	}
	return got, nil
}

// TestWALCorruptionInLastBlockIsReported flips one bit in the synced part
// of a WAL whose records all lie in its last (here, only) 32KB block, with
// synced records after it. The later records' sync chunks say the flipped
// one was synced, so it is a corruption, not a torn tail: Open must fail,
// not silently drop every synced write after it.
func TestWALCorruptionInLastBlockIsReported(t *testing.T) {
	const n = 40
	for _, off := range []int64{13, 40, 200, 1685} {
		t.Run(fmt.Sprint(off), func(t *testing.T) {
			fs, wal := f27Synced(t, n)
			f27Edit(t, fs, wal, func(size int64) (int64, []byte) {
				f, err := fs.Open(wal)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				b := make([]byte, 1)
				if _, err := f.ReadAt(b, off); err != nil {
					t.Fatal(err)
				}
				b[0] ^= 4
				return off, b
			})
			got, err := f27Keys(t, fs, n)
			if err == nil {
				t.Fatalf("Open succeeded with %d of %d synced keys after a bit flip at %d of the WAL", got, n, off)
			}
			if !IsCorruptionError(err) && !strings.Contains(err.Error(), "invalid chunk") {
				t.Fatalf("Open failed, but not with a corruption error: %v", err)
			}
		})
	}
}

// TestWALTornTailStillOpens appends what a crash mid-write can leave after
// the synced records: zeros, garbage, or the start of a chunk cut short.
// No later chunk vouches for it, so it is a torn tail: Open must succeed
// with every synced key.
func TestWALTornTailStillOpens(t *testing.T) {
	const n = 40
	rng := rand.New(rand.NewPCG(1, 2))
	tails := map[string]func(fs *vfs.MemFS, wal string, size int64) []byte{
		"zeros": func(*vfs.MemFS, string, int64) []byte { return make([]byte, 300) },
		"garbage": func(*vfs.MemFS, string, int64) []byte {
			b := make([]byte, 300)
			for i := range b {
				b[i] = byte(rng.Uint32())
			}
			return b
		},
		// The last 120 bytes of the WAL again, cut short: a valid-looking
		// chunk header whose payload never arrived.
		"cut chunk": func(fs *vfs.MemFS, wal string, size int64) []byte {
			f, err := fs.Open(wal)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			b := make([]byte, 120)
			if _, err := f.ReadAt(b, size-120); err != nil {
				t.Fatal(err)
			}
			return b[:60]
		},
	}
	for name, tail := range tails {
		t.Run(name, func(t *testing.T) {
			fs, wal := f27Synced(t, n)
			f27Edit(t, fs, wal, func(size int64) (int64, []byte) { return size, tail(fs, wal, size) })
			got, err := f27Keys(t, fs, n)
			if err != nil {
				t.Fatalf("Open failed on a torn tail: %v", err)
			}
			if got != n {
				t.Fatalf("a torn tail lost synced keys: %d of %d", got, n)
			}
		})
	}
}
