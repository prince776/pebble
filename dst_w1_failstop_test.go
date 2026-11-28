// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"io/fs"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/atomicfs"
	"github.com/prince776/go-dst-kit/dsttest"
)

// dirSyncFailFS fails every directory fsync with EIO.
type dirSyncFailFS struct{ vfs.FS }

func (f dirSyncFailFS) OpenDir(name string) (vfs.File, error) {
	d, err := f.FS.OpenDir(name)
	if err != nil {
		return nil, err
	}
	return dirSyncFailFile{File: d, name: name}, nil
}

type dirSyncFailFile struct {
	vfs.File
	name string
}

func (f dirSyncFailFile) Sync() error {
	return &fs.PathError{Op: "sync", Path: f.name, Err: syscall.EIO}
}

// TestW1FailStopMarker checks C11's rule for atomicfs.Marker's panic: a
// Marker whose directory fsync fails with EIO panics, and failStop accepts
// that panic as a fail-stop. Fails if: the Marker doesn't panic, failStop
// rejects its panic, or failStop accepts the same error wrapped with a stack
// outside the Marker, or a Marker-shaped panic that isn't a disk error.
func TestW1FailStopMarker(t *testing.T) {
	mem := vfs.NewMem()
	if err := mem.MkdirAll("db", 0o755); err != nil {
		t.Fatal(err)
	}
	m, _, err := atomicfs.LocateMarker(dirSyncFailFS{mem}, "db", "manifest")
	if err != nil {
		t.Fatal(err)
	}
	var got any
	func() {
		defer func() { got = recover() }()
		_ = m.Move("MANIFEST-000001")
	}()
	if got == nil {
		t.Fatal("Marker.Move with a failing directory fsync didn't panic")
	}
	if !failStop(got) {
		t.Fatalf("failStop rejects Marker's directory-fsync panic: %v", got)
	}
	// The negatives: the same disk error with a stack from here, and a
	// Marker's stack with no disk error.
	elsewhere := errors.WithStack(&fs.PathError{Op: "sync", Path: "db", Err: syscall.EIO})
	if failStop(elsewhere) {
		t.Fatalf("failStop accepts a directory-fsync error panicking outside the Marker: %v", elsewhere)
	}
	// A Marker panic without a disk error: wrap the real panic's stack
	// around a different cause.
	notDisk := errors.WithSecondaryError(errors.New("not a disk error"), got.(error))
	if !markerPanic(notDisk) {
		t.Fatal("the negative case lost the Marker's stack")
	}
	if failStop(notDisk) {
		t.Fatal("failStop accepts a panic that isn't a disk error")
	}
}

// TestW1RecoverAtSeqNumGap checks C1's rule when Pebble's sequence
// numbers run ahead of its batches (seed 55 on go-dst-kit 3b28e8c: a
// MANIFEST's LastSeqNum counted batches a power loss then took, and a
// flush acknowledged everything below the visible sequence number). A
// recovered state below the durable floor is a loss only if a batch sits
// between them. Fails if: the gap alone fails C1, or (the negative) a
// batch between the recovered prefix and the floor goes missing without
// failing C1.
func TestW1RecoverAtSeqNumGap(t *testing.T) {
	model := func(withMiddle bool) *w1Model {
		m := newW1Model(w1cfg{keys: 4})
		a, b := m.newValue(0, 8), m.newValue(1, 8)
		m.batches = append(m.batches, &w1Batch{name: "a", ops: []w1Op{{kind: 's', key: 0, id: a}}, seq: 10, acked: true})
		if withMiddle {
			m.batches = append(m.batches, &w1Batch{name: "middle", ops: []w1Op{{kind: 's', key: 1, id: b}}, seq: 50, acked: true})
		}
		m.durable = 100 // a flush acknowledged everything below 100
		return m
	}
	got := []uint32{1, 0, 0, 0} // batch a only
	if _, err := model(false).recoverAt(got, 100, false); err != nil {
		t.Fatalf("a sequence-number gap with no batch in it failed: %v", err)
	}
	if _, err := model(true).recoverAt(got, 100, false); err == nil || !strings.Contains(err.Error(), "C1:") {
		t.Fatalf("losing the batch between the recovered prefix and the floor gave %v, want C1", err)
	}
}

// TestW1HeldWithin checks the allowance time-bounded checks make for a
// held-up machine (C8, C9, C13). Fails if heldWithin counts time outside
// the window, counts overlapping stalls twice, ignores a stall still on,
// or counts anything for a window no stall touches.
func TestW1HeldWithin(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	iv := func(a, b float64) dsttest.Interval {
		if b < 0 {
			return dsttest.Interval{From: at(a)}
		}
		return dsttest.Interval{From: at(a), To: at(b)}
	}
	for _, c := range []struct {
		name     string
		ivs      []dsttest.Interval
		from, to float64
		want     float64
	}{
		{"none", nil, 0, 10, 0},
		{"outside", []dsttest.Interval{iv(0, 1), iv(11, 12)}, 2, 10, 0},
		{"clipped", []dsttest.Interval{iv(0, 3), iv(9, 20)}, 2, 10, 2},
		{"overlapping once", []dsttest.Interval{iv(3, 6), iv(4, 8)}, 0, 10, 5},
		{"still on", []dsttest.Interval{iv(7, -1)}, 0, 10, 3},
		{"nested", []dsttest.Interval{iv(2, 9), iv(3, 4)}, 0, 10, 7},
	} {
		got := heldWithin(c.ivs, at(c.from), at(c.to))
		if want := time.Duration(c.want * float64(time.Second)); got != want {
			t.Errorf("%s: %v, want %v", c.name, got, want)
		}
	}
}
