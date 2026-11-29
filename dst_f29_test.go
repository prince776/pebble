// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F29 (DST.md): TestManifestCorruptionIsReported fails on Pebble as
// it is and passes with the candidate fix
// (DSTFIX=manifest-corruption-checks-later-records);
// TestManifestTornTailStillOpens passes with and without it. They build only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
)

// f29Synced makes a DB whose n keys each reached an sstable through its own
// flush (a MANIFEST edit, synced), and returns the synced state (a crash
// clone) and its current MANIFEST.
func f29Synced(t *testing.T, n int) (*vfs.MemFS, string) {
	t.Helper()
	mem := vfs.NewCrashableMem()
	d, err := Open("db", &Options{FS: mem, FormatMajorVersion: FormatNewest, DisableAutomaticCompactions: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		if err := d.Set([]byte(fmt.Sprintf("k%03d", i)), []byte("v"), Sync); err != nil {
			t.Fatal(err)
		}
		if err := d.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	c := mem.CrashClone(vfs.CrashCloneCfg{})
	_ = d.Close()
	ls, err := c.List("db")
	if err != nil {
		t.Fatal(err)
	}
	var man string
	for _, f := range ls {
		if strings.HasPrefix(f, "MANIFEST-") && f > strings.TrimPrefix(man, "db/") {
			man = "db/" + f
		}
	}
	if man == "" {
		t.Fatal("no MANIFEST")
	}
	return c, man
}

// TestManifestCorruptionIsReported flips one bit in a MANIFEST record that
// has synced records after it. Only a MANIFEST's last record can be torn,
// so this is a corruption: Open must fail, not replay up to it and drop the
// later edits (and the synced writes they hold).
func TestManifestCorruptionIsReported(t *testing.T) {
	const n = 8
	for _, frac := range []float64{0.2, 0.5, 0.8} {
		t.Run(fmt.Sprint(frac), func(t *testing.T) {
			fs, man := f29Synced(t, n)
			var off int64
			f27Edit(t, fs, man, func(size int64) (int64, []byte) {
				off = int64(float64(size) * frac)
				f, err := fs.Open(man)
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
				t.Fatalf("Open succeeded with %d of %d synced keys after a bit flip at %d of the MANIFEST", got, n, off)
			}
			if !IsCorruptionError(err) {
				t.Fatalf("Open failed, but not with a corruption error: %v", err)
			}
		})
	}
}

// TestManifestTornTailStillOpens appends what a crash mid-append can leave:
// zeros, garbage, or a copy of the last record cut short. Nothing intact
// follows it, so it is a torn tail: Open must succeed with every key.
func TestManifestTornTailStillOpens(t *testing.T) {
	const n = 8
	rng := rand.New(rand.NewPCG(3, 4))
	tails := map[string]func(fs *vfs.MemFS, man string, size int64) []byte{
		"zeros": func(*vfs.MemFS, string, int64) []byte { return make([]byte, 200) },
		"garbage": func(*vfs.MemFS, string, int64) []byte {
			b := make([]byte, 200)
			for i := range b {
				b[i] = byte(rng.Uint32())
			}
			return b
		},
		"cut record": func(fs *vfs.MemFS, man string, size int64) []byte {
			f, err := fs.Open(man)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			b := make([]byte, 60)
			if _, err := f.ReadAt(b, size-60); err != nil {
				t.Fatal(err)
			}
			return b[:30]
		},
	}
	for name, tail := range tails {
		t.Run(name, func(t *testing.T) {
			fs, man := f29Synced(t, n)
			f27Edit(t, fs, man, func(size int64) (int64, []byte) { return size, tail(fs, man, size) })
			got, err := f27Keys(t, fs, n)
			if err != nil {
				t.Fatalf("Open failed on a torn MANIFEST tail: %v", err)
			}
			if got != n {
				t.Fatalf("a torn MANIFEST tail lost keys: %d of %d", got, n)
			}
		})
	}
}
