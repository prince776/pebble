// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package blob

import (
	"testing"

	"github.com/cockroachdb/pebble/internal/invariants"
	"github.com/cockroachdb/pebble/internal/base"
	"github.com/cockroachdb/pebble/objstorage"
	"github.com/cockroachdb/pebble/sstable/block"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/stretchr/testify/require"
)

func nextDraw(t *testing.T, seed uint64, profile *block.CompressionProfile) uint64 {
	var x uint64
	res := dsttest.RunSeed(seed, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			if profile != nil {
				fw := NewFileWriter(base.DiskFileNum(1), &objstorage.MemObj{}, FileWriterOptions{World: w, Compression: profile})
				fw.AddValue([]byte("value"), false)
				if _, err := fw.Close(); err != nil {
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

// A blob writer runs its queue goroutine on its World (a simulated run
// completes) and draws its compressors' seeds from it.
func TestDSTBlobWriterOnWorld(t *testing.T) {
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
