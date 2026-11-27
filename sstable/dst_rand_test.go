// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package sstable

import (
	"testing"

	"github.com/cockroachdb/pebble/internal/invariants"
	"github.com/cockroachdb/pebble/objstorage"
	"github.com/cockroachdb/pebble/sstable/block"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/stretchr/testify/require"
)

// nextDraw runs seed, optionally writing a table with profile first, and
// returns the World's next random draw after that.
func nextDraw(t *testing.T, seed uint64, profile *block.CompressionProfile) uint64 {
	var x uint64
	res := dsttest.RunSeed(seed, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			if profile != nil {
				wr := NewWriter(&objstorage.MemObj{}, WriterOptions{World: w, Compression: profile, TableFormat: TableFormatMax})
				if err := wr.Set([]byte("a"), []byte("b")); err != nil {
					h.Fail(err)
					return
				}
				if err := wr.Close(); err != nil {
					h.Fail(err)
					return
				}
			}
			x = w.Rand().Uint64()
		})
	}, nil)
	require.NoError(t, res.Err)
	return x
}

// A writer's adaptive compressors draw their sampling seeds from its
// World; a profile without one draws nothing.
func TestDSTCompressorSeedFromWorld(t *testing.T) {
	if invariants.Enabled {
		// invariants.Sometimes draws from the same World.
		t.Skip("exact only without the invariants tag")
	}
	for seed := uint64(1); seed <= 4; seed++ {
		none := nextDraw(t, seed, nil)
		require.Equal(t, none, nextDraw(t, seed, block.SnappyCompression), "seed %d: a Snappy writer drew from the World", seed)
		require.NotEqual(t, none, nextDraw(t, seed, block.BalancedCompression), "seed %d: the Balanced writer did not draw from the World", seed)
	}
}
