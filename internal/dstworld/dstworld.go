// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Package dstworld holds the real World that Pebble uses when it is given
// none (Options.World nil): plain goroutines, the real clock, real
// randomness. Simulation tests give Pebble a simulated World instead.
package dstworld

import (
	"time"

	"github.com/cockroachdb/crlib/crtime"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

// real is the real World. Pebble does its file I/O through vfs.FS, not
// through the World's FS, so the World's root directory is never used.
var real = realworld.New(realworld.Options{})

// Real returns the real World.
func Real() *dst.World { return real }

// Or returns w, or the real World if w is nil.
func Or(w *dst.World) *dst.World {
	if w == nil {
		return real
	}
	return w
}

// monoRef is the instant simulated monotonic readings count from, so
// they are the same in every process (crtime's count from process start).
var monoRef = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// NowMono is crtime.NowMono on w's clock (dstmigrate -map rewrites the
// calls to it). A nil w is the real World (a zero-value struct's).
func NowMono(w *dst.World) crtime.Mono {
	if w == nil || !w.Simulated() {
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
	if w == nil || !w.Simulated() {
		return m.ToUTC()
	}
	return monoRef.Add(time.Duration(m)).UTC()
}
