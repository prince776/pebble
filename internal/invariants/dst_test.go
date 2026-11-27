// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package invariants

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/stretchr/testify/require"
)

// collected reports whether ran is set within a second of collecting.
func collected(ran *atomic.Bool) bool {
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline) && !ran.Load(); {
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	return ran.Load()
}

func setOne(ran *atomic.Bool) {
	obj := new([64]byte)
	SetFinalizer(obj, func(*[64]byte) { ran.Store(true) })
}

// Outside a simulation, SetFinalizer sets the finalizer (when the build
// uses them); inside one, it sets none.
func TestDSTSetFinalizer(t *testing.T) {
	var real atomic.Bool
	setOne(&real)
	require.Equal(t, UseFinalizers, collected(&real), "real World")
	if !UseFinalizers {
		t.Skip("finalizers are off in this build (use -tags invariants)")
	}
	var sim atomic.Bool
	res := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) { setOne(&sim) })
	}, nil)
	require.NoError(t, res.Err)
	require.False(t, collected(&sim), "a finalizer set inside a simulation ran")
}

func sometimes(t *testing.T, seed uint64) uint64 {
	var bits uint64
	res := dsttest.RunSeed(seed, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			for i := 0; i < 64; i++ {
				if Sometimes(50) {
					bits |= 1 << i
				}
			}
		})
	}, nil)
	require.NoError(t, res.Err)
	return bits
}

// Inside a simulation, Sometimes draws from the World: a seed decides it.
func TestDSTSometimesFromWorld(t *testing.T) {
	if !Enabled {
		t.Skip("Sometimes is constant without the invariants tag")
	}
	seen := map[uint64]bool{}
	for seed := uint64(1); seed <= 4; seed++ {
		a := sometimes(t, seed)
		require.Equal(t, a, sometimes(t, seed), "seed %d", seed)
		seen[a] = true
	}
	require.Greater(t, len(seen), 1)
}
