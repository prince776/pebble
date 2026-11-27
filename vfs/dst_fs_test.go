// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package vfs

import (
	"github.com/cockroachdb/errors"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/cockroachdb/errors/oserror"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/stretchr/testify/require"
)

// The adapter on the real World passes Pebble's own FS test (the same
// datadriven file Default and MemFS pass).
func TestDSTFSPassesVFSTest(t *testing.T) {
	runTestVFS(t, NewDSTFS(realworld.New(realworld.Options{Dir: t.TempDir()}).FS()), "")
}

// checkDSTFS runs the FS semantics Pebble relies on against fs, reporting
// the first difference.
func checkDSTFS(fs FS) error {
	write := func(name, contents string) error {
		f, err := fs.Create(name, WriteCategoryUnspecified)
		if err != nil {
			return err
		}
		if _, err := f.Write([]byte(contents)); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		return f.Close()
	}
	read := func(name string) (string, error) {
		f, err := fs.Open(name)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		return string(b), err
	}
	expect := func(name, want string) error {
		got, err := read(name)
		if err != nil || got != want {
			return errors.Errorf("%s reads %q (%v), want %q", name, got, err, want)
		}
		return nil
	}
	if err := fs.MkdirAll("/db/wal", 0o755); err != nil {
		return err
	}
	// Names are relative to the root, with or without a leading slash.
	if err := write("/db/foo", "foo"); err != nil {
		return err
	}
	if err := expect("db/foo", "foo"); err != nil {
		return err
	}
	// Create over a hard link makes a new file: the link keeps the old data.
	if err := fs.Link("db/foo", "db/bar"); err != nil {
		return err
	}
	if err := write("db/bar", "bar"); err != nil {
		return err
	}
	if err := expect("db/foo", "foo"); err != nil {
		return errors.Errorf("after Create over a link: %w", err)
	}
	if err := fs.Link("db/foo", "db/bar"); !oserror.IsExist(err) {
		return errors.Errorf("Link onto an existing name: %v, want an exist error", err)
	}
	// ReuseForWrite keeps the old bytes it doesn't overwrite.
	if err := write("db/wal/000001.log", "old-old-old"); err != nil {
		return err
	}
	f, err := fs.ReuseForWrite("db/wal/000001.log", "db/wal/000002.log", WriteCategoryUnspecified)
	if err != nil {
		return err
	}
	if _, err := f.Write([]byte("new")); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := expect("db/wal/000002.log", "new-old-old"); err != nil {
		return errors.Errorf("after ReuseForWrite: %w", err)
	}
	if _, err := fs.Stat("db/wal/000001.log"); !oserror.IsNotExist(err) {
		return errors.Errorf("the reused file's old name: %v, want not-exist", err)
	}
	// List, Stat, a directory sync, Remove.
	names, err := fs.List("db")
	if err != nil {
		return err
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"bar", "foo", "wal"}) {
		return errors.Errorf("List(db) = %v", names)
	}
	if fi, err := fs.Stat("db/foo"); err != nil || fi.Size() != 3 || fi.IsDir() {
		return errors.Errorf("Stat(db/foo) = %v, %v", fi, err)
	}
	d, err := fs.OpenDir("db")
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		return errors.Errorf("directory sync: %w", err)
	}
	d.Close()
	if err := fs.Remove("db/bar"); err != nil {
		return err
	}
	if _, err := fs.Open("db/bar"); !oserror.IsNotExist(err) {
		return errors.Errorf("Open of a removed file: %v, want not-exist", err)
	}
	// Locks are exclusive until released.
	l, err := fs.Lock("db/LOCK")
	if err != nil {
		return err
	}
	if _, err := fs.Lock("db/LOCK"); err == nil {
		return errors.New("a second Lock of a held lock succeeded")
	}
	if err := l.Close(); err != nil {
		return err
	}
	l, err = fs.Lock("db/LOCK")
	if err != nil {
		return errors.Errorf("Lock after release: %w", err)
	}
	return l.Close()
}

// The adapter behaves the same on the real World and on the simulated
// disk, and as Default does (the checks pass on Default too, so they
// describe the operating system, not the adapter).
func TestDSTFSSemantics(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, checkDSTFS(&prefixFS{FS: Default, dir: dir}))
	})
	t.Run("real", func(t *testing.T) {
		require.NoError(t, checkDSTFS(NewDSTFS(realworld.New(realworld.Options{Dir: t.TempDir()}).FS())))
	})
	t.Run("simulated", func(t *testing.T) {
		dsttest.Run(t, dsttest.Options{Seeds: 20}, func(h *dsttest.Harness) {
			h.Machine("db", func(w *dst.World) {
				if err := checkDSTFS(NewDSTFS(w.FS())); err != nil {
					h.Fail(err)
					return
				}
				h.Sometimes("checks passed")
			})
			h.Expect("checks passed")
		})
	})
}

// prefixFS is Default under a directory, so the checks' names stay inside
// it.
type prefixFS struct {
	FS
	dir string
}

func (p *prefixFS) at(name string) string { return p.FS.PathJoin(p.dir, name) }
func (p *prefixFS) Create(name string, c DiskWriteCategory) (File, error) {
	return p.FS.Create(p.at(name), c)
}
func (p *prefixFS) Link(o, n string) error { return p.FS.Link(p.at(o), p.at(n)) }
func (p *prefixFS) Open(name string, opts ...OpenOption) (File, error) {
	return p.FS.Open(p.at(name), opts...)
}
func (p *prefixFS) OpenDir(name string) (File, error) { return p.FS.OpenDir(p.at(name)) }
func (p *prefixFS) Remove(name string) error          { return p.FS.Remove(p.at(name)) }
func (p *prefixFS) ReuseForWrite(o, n string, c DiskWriteCategory) (File, error) {
	return p.FS.ReuseForWrite(p.at(o), p.at(n), c)
}
func (p *prefixFS) MkdirAll(dir string, perm os.FileMode) error {
	return p.FS.MkdirAll(p.at(dir), perm)
}
func (p *prefixFS) Lock(name string) (io.Closer, error) { return p.FS.Lock(p.at(name)) }
func (p *prefixFS) List(dir string) ([]string, error)   { return p.FS.List(p.at(dir)) }
func (p *prefixFS) Stat(name string) (FileInfo, error)  { return p.FS.Stat(p.at(name)) }
