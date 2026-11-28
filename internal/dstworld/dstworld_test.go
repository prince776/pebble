// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package dstworld

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/realworld"
)

// TestOrNil checks what a nil World means. Fails if, outside a
// simulation, Or(nil) isn't the real World; or if, on a simulated
// goroutine, Or(nil) isn't its World, or NowMono(nil)
// doesn't read its clock (the real clock leaking into a simulation through
// a World not yet set).
func TestOrNil(t *testing.T) {
	if Or(nil) != realworld.Default() {
		t.Fatal("outside a simulation, Or(nil) isn't the real World")
	}
	var got, sim *dst.World
	var monoNil, monoW time.Duration
	rep := dsttest.Sweep(dsttest.Options{Seeds: 1}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			w.Sleep(500 * time.Millisecond)
			sim, got = w, Or(nil)
			monoNil, monoW = time.Duration(NowMono(nil)), time.Duration(NowMono(w))
		})
	})
	if !rep.OK() {
		t.Fatalf("%+v", rep.Failed)
	}
	if got != sim || !got.Simulated() {
		t.Fatalf("on a simulated goroutine, Or(nil) is %p, not its World %p", got, sim)
	}
	if monoNil != monoW {
		t.Fatalf("on a simulated goroutine, NowMono(nil) = %v, NowMono(w) = %v", monoNil, monoW)
	}
}
