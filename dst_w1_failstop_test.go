// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"io/fs"
	"syscall"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/atomicfs"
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
