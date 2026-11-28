// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F17 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=marker-durable-before-removing-old), so it builds
// only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/atomicfs"
)

// f17FS calls onRemove after each Remove.
type f17FS struct {
	vfs.FS
	onRemove func(name string)
}

func (fs *f17FS) Remove(name string) error {
	err := fs.FS.Remove(name)
	if fs.onRemove != nil {
		fs.onRemove(name)
	}
	return err
}

// TestMarkerMoveKeepsAMarker checks that a crash at any point of
// Marker.Move leaves a marker, the old value or the new one, when
// directory changes not yet synced survive a crash each on its own
// (go-dst-kit's UnorderedDirs; POSIX promises no order without a
// directory fsync). Move creates the new marker file, removes the old one,
// and only then syncs the directory, once. Fails if a crash right after
// the removal, keeping the removal but not the creation, leaves no marker
// at all: LocateMarker finds none (for the MANIFEST marker, Open then
// finds no database). The crash is Pebble's crashable MemFS with nothing
// unsynced kept (CrashClone at 0%), and the removal then applied: Pebble's
// own MemFS model never keeps an unsynced removal, so it can't show this.
func TestMarkerMoveKeepsAMarker(t *testing.T) {
	mem := vfs.NewCrashableMem()
	if err := mem.MkdirAll("d", 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := mem.OpenDir("")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Sync(); err != nil { // "d" is durable
		t.Fatal(err)
	}
	root.Close()
	var clones []*vfs.MemFS
	fs := &f17FS{FS: mem}
	m, _, err := atomicfs.LocateMarker(fs, "d", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Move("v1"); err != nil {
		t.Fatal(err)
	}
	fs.onRemove = func(name string) {
		if strings.Contains(name, "marker.test") {
			c := mem.CrashClone(vfs.CrashCloneCfg{})
			if err := c.Remove(name); err != nil {
				t.Fatal(err)
			}
			clones = append(clones, c)
		}
	}
	if err := m.Move("v2"); err != nil {
		t.Fatal(err)
	}
	m.Close()
	if len(clones) == 0 {
		t.Fatal("vacuous: the Move removed no old marker")
	}
	none := 0
	for _, c := range clones {
		_, v, err := atomicfs.LocateMarker(c, "d", "test")
		if err != nil {
			t.Fatal(err)
		}
		if v != "v1" && v != "v2" {
			none++
		}
	}
	if none > 0 {
		t.Fatalf("%d of %d crashes right after Move removed the old marker left no marker at all", none, len(clones))
	}
}

// TestMarkerRemoveObsoleteKeepsAMarker is F17's second path. A Move that
// a kill stops after it creates the new marker leaves two markers; the
// new one's directory entry is in the page cache only. The next process's
// LocateMarker takes the new one as current and RemoveObsolete removes the
// old one, with no directory sync between. A power loss that keeps the
// removal and not the creation (unordered directory changes) leaves no
// marker at all. Seed 817 of the 1000-seed hunt reached it on the format
// marker: the reopen found none and read the database as format 1.
//
// Fails if a crash right after RemoveObsolete's removal (CrashClone, with
// the removal applied) finds no marker.
func TestMarkerRemoveObsoleteKeepsAMarker(t *testing.T) {
	mem := vfs.NewCrashableMem()
	if err := mem.MkdirAll("d", 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := mem.OpenDir("")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Sync(); err != nil { // "d" is durable
		t.Fatal(err)
	}
	root.Close()
	m, _, err := atomicfs.LocateMarker(mem, "d", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Move("v1"); err != nil { // durable: Move syncs the directory
		t.Fatal(err)
	}
	m.Close()
	// The killed Move: v2's marker created and synced, the directory not.
	f, err := mem.Create("d/marker.test.000002.v2", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	var clones []*vfs.MemFS
	fs := &f17FS{FS: mem}
	m, v, err := atomicfs.LocateMarker(fs, "d", "test")
	if err != nil {
		t.Fatal(err)
	}
	if v != "v2" {
		t.Fatalf("LocateMarker found %q, want v2", v)
	}
	fs.onRemove = func(name string) {
		if strings.Contains(name, "marker.test") {
			c := mem.CrashClone(vfs.CrashCloneCfg{})
			if err := c.Remove(name); err != nil {
				t.Fatal(err)
			}
			clones = append(clones, c)
		}
	}
	if err := m.RemoveObsolete(); err != nil {
		t.Fatal(err)
	}
	m.Close()
	if len(clones) == 0 {
		t.Fatal("vacuous: RemoveObsolete removed no old marker")
	}
	for _, c := range clones {
		_, v, err := atomicfs.LocateMarker(c, "d", "test")
		if err != nil {
			t.Fatal(err)
		}
		if v != "v1" && v != "v2" {
			t.Fatalf("a crash right after RemoveObsolete removed the old marker left no marker at all (found %q)", v)
		}
	}
}
