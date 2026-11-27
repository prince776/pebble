// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"fmt"
	"testing"

	"github.com/cockroachdb/pebble/internal/base"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/stretchr/testify/require"
)

// memtableFill fills a simulated memtable's point skiplist with the same
// keys and returns the arena it took. Node heights decide that size.
func memtableFill(t *testing.T, seed uint64) uint32 {
	var size uint32
	res := dsttest.RunSeed(seed, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			m := newMemTable(memTableOptions{Options: &Options{World: w}, size: 4 << 20})
			for i := 0; i < 2000; i++ {
				k := base.MakeInternalKey([]byte(fmt.Sprintf("key-%05d", i)), base.SeqNum(i+1), base.InternalKeyKindSet)
				if err := m.skl.Add(k, []byte("v")); err != nil {
					h.Fail(err)
					return
				}
			}
			size = m.skl.Size()
		})
	}, nil)
	require.NoError(t, res.Err)
	require.NotZero(t, size)
	return size
}

// A simulated memtable's skiplist heights come from its World: the same
// seed fills the arena to the same size, and seeds differ.
func TestDSTMemtableHeightsFromWorld(t *testing.T) {
	sizes := map[uint32]bool{}
	for seed := uint64(1); seed <= 8; seed++ {
		a, b := memtableFill(t, seed), memtableFill(t, seed)
		require.Equal(t, a, b, "seed %d filled the arena to different sizes", seed)
		sizes[a] = true
	}
	require.Greater(t, len(sizes), 1, "every seed filled the arena alike: heights are not drawn")
}
