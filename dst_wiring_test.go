// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// Every *dst.World a simulated DB holds, anywhere in its object graph
// after it has written, flushed and compacted, is the DB's own World: a
// nil one would run that part of Pebble on the real World, which the
// simulation notices only if something there waits.
// The negative case: a DB opened on the real World has none that is the
// simulated World.
func TestDSTWorldWiring(t *testing.T) {
	var bad []string
	res := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			d, err := Open("db", &Options{World: w, FS: vfs.NewDSTFS(w.FS())})
			if err != nil {
				h.Failf("open: %v", err)
				return
			}
			for i := 0; i < 100; i++ {
				if err := d.Set([]byte(fmt.Sprintf("k%03d", i)), []byte("v"), Sync); err != nil {
					h.Failf("set: %v", err)
					return
				}
			}
			if err := d.Flush(); err != nil {
				h.Failf("flush: %v", err)
				return
			}
			if err := d.Compact(context.Background(), []byte("a"), []byte("z"), false); err != nil {
				h.Failf("compact: %v", err)
				return
			}
			bad = dsttest.WorldsNot(d, w)
			if err := d.Close(); err != nil {
				h.Failf("close: %v", err)
			}
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("%d World fields aren't the DB's World:\n  %s", len(bad), strings.Join(bad, "\n  "))
	}

	// Negative case: the walk does find Worlds that differ.
	d, err := Open("", &Options{FS: vfs.NewMem()})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	sim := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("x", func(w *dst.World) {
			if len(dsttest.WorldsNot(d, w)) == 0 {
				h.Failf("the walk found no World on a real DB")
			}
		})
	}, nil)
	if sim.Err != nil {
		t.Fatal(sim.Err)
	}
}
