// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Package dstworld helps Pebble run on a World: the one in Options.World
// when a simulation gives one, else the calling goroutine's World
// (dst.Current(): the real World, realworld.Default(), outside a
// simulation), and crtime's monotonic clock on it.
package dstworld

import (
	"time"

	"github.com/cockroachdb/crlib/crtime"
	"github.com/prince776/go-dst-kit/dst"
	_ "github.com/prince776/go-dst-kit/realworld" // dst.Current's real World
)

// Or returns w or, if w is nil, the calling goroutine's World
// (dst.Current). In production that is the real World, at the cost of one
// atomic load; in a simulation it is the running machine's, so a World
// read too early (through a struct not yet set up) still gets the
// simulated clock and randomness, not the real ones.
func Or(w *dst.World) *dst.World {
	if w == nil {
		return dst.Current()
	}
	return w
}

// monoRef is the instant simulated monotonic readings count from, so
// they are the same in every process (crtime's count from process start).
var monoRef = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// NowMono is crtime.NowMono on w's clock (dstmigrate -map rewrites the
// calls to it). A nil w is the calling goroutine's World (Or).
func NowMono(w *dst.World) crtime.Mono {
	if w = Or(w); !w.Simulated() {
		return crtime.NowMono()
	}
	return crtime.Mono(w.Now().Sub(monoRef))
}

// MonoElapsed is m.Elapsed() on w's clock.
func MonoElapsed(w *dst.World, m crtime.Mono) time.Duration {
	return time.Duration(NowMono(w) - m)
}

// MonoToUTC is m.ToUTC() on w's clock.
func MonoToUTC(w *dst.World, m crtime.Mono) time.Time {
	if w = Or(w); !w.Simulated() {
		return m.ToUTC()
	}
	return monoRef.Add(time.Duration(m)).UTC()
}
