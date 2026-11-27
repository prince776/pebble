// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package vfs

import (
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/errors/oserror"
	"github.com/prince776/go-dst-kit/dst"
)

// NewDSTFS returns an FS over a go-dst-kit World's filesystem: the
// operating system's (rooted at a directory) in the real World, a
// simulated disk that a crash can tear and lose unsynced data from in a
// simulated one.
//
// A World's filesystem is rooted, so names are taken relative to its
// root: "/a/b", "a/b" and "./a/b" are the same file. Hard links need a
// filesystem that is a dst.Linker (both Worlds' are); locks need a
// dst.Locker. SyncTo syncs nothing and reports so (a legal answer: it
// promises no persistence), SyncData is Sync, and Preallocate and
// Prefetch do nothing. GetDiskUsage is unsupported, as for MemFS.
func NewDSTFS(fsys dst.FS) FS { return &dstFS{fsys: fsys} }

type dstFS struct{ fsys dst.FS }

var _ FS = (*dstFS)(nil)

// name is p as the World's filesystem takes it: clean, relative to its
// root.
func (*dstFS) name(p string) string {
	p = strings.TrimLeft(path.Clean("/"+p), "/")
	if p == "" {
		return "."
	}
	return p
}

func (y *dstFS) open(name string, flag int) (*dstFile, error) {
	f, err := y.fsys.OpenFile(y.name(name), flag, 0o666)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &dstFile{File: f}, nil
}

// Create removes any file at name first, so the new file is a new inode
// (a hard link to the old one keeps the old data), as Default does.
func (y *dstFS) Create(name string, category DiskWriteCategory) (File, error) {
	for {
		f, err := y.open(name, os.O_RDWR|os.O_CREATE|os.O_EXCL)
		if !oserror.IsExist(err) {
			if err != nil {
				return nil, err
			}
			return f, nil
		}
		if err := y.fsys.Remove(y.name(name)); err != nil && !oserror.IsNotExist(err) {
			return nil, errors.WithStack(err)
		}
	}
}

func (y *dstFS) Link(oldname, newname string) error {
	return errors.WithStack(dst.Link(y.fsys, y.name(oldname), y.name(newname)))
}

func (y *dstFS) Open(name string, opts ...OpenOption) (File, error) {
	f, err := y.open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	for _, opt := range opts {
		opt.Apply(f)
	}
	return f, nil
}

func (y *dstFS) OpenReadWrite(name string, category DiskWriteCategory, opts ...OpenOption) (File, error) {
	f, err := y.open(name, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	for _, opt := range opts {
		opt.Apply(f)
	}
	return f, nil
}

func (y *dstFS) OpenDir(name string) (File, error) {
	f, err := y.open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (y *dstFS) Remove(name string) error {
	return errors.WithStack(y.fsys.Remove(y.name(name)))
}

func (y *dstFS) RemoveAll(name string) error {
	return errors.WithStack(y.fsys.RemoveAll(y.name(name)))
}

func (y *dstFS) Rename(oldname, newname string) error {
	return errors.WithStack(y.fsys.Rename(y.name(oldname), y.name(newname)))
}

// ReuseForWrite renames the old file and opens it for writing without
// truncating, as Default does: what isn't overwritten keeps its old bytes.
func (y *dstFS) ReuseForWrite(oldname, newname string, category DiskWriteCategory) (File, error) {
	if err := y.Rename(oldname, newname); err != nil {
		return nil, err
	}
	f, err := y.open(newname, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (y *dstFS) MkdirAll(dir string, perm os.FileMode) error {
	return errors.WithStack(y.fsys.MkdirAll(y.name(dir), perm))
}

// Lock takes the World's advisory lock on name (flock semantics: a second
// Lock of the same file fails, also in this process, and the lock dies
// with the process).
func (y *dstFS) Lock(name string) (io.Closer, error) {
	unlock, err := dst.LockFile(y.fsys, y.name(name))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return closerFunc(unlock), nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// List returns the names in dir in the order the filesystem gives them
// (seeded in a simulation, unspecified on a real one), not sorted.
func (y *dstFS) List(dir string) ([]string, error) {
	f, err := y.fsys.OpenFile(y.name(dir), os.O_RDONLY, 0)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

func (y *dstFS) Stat(name string) (FileInfo, error) {
	fi, err := y.fsys.Stat(y.name(name))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return dstFileInfo{fi}, nil
}

func (*dstFS) PathBase(p string) string               { return path.Base(p) }
func (*dstFS) PathJoin(elem ...string) string         { return path.Join(elem...) }
func (*dstFS) PathDir(p string) string                { return path.Dir(p) }
func (*dstFS) Unwrap() FS                             { return nil }
func (*dstFS) GetDiskUsage(string) (DiskUsage, error) { return DiskUsage{}, ErrUnsupported }

// dstFileInfo is a FileInfo on no particular device.
type dstFileInfo struct{ fs.FileInfo }

func (dstFileInfo) DeviceID() DeviceID { return DeviceID{} }

// dstFile is a File over a World's file.
type dstFile struct{ dst.File }

var _ File = (*dstFile)(nil)

func (f *dstFile) Preallocate(offset, length int64) error { return nil }

func (f *dstFile) Stat() (FileInfo, error) {
	fi, err := f.File.Stat()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return dstFileInfo{fi}, nil
}

// SyncTo queues nothing and promises nothing (fullSync false), which the
// interface allows: durability comes from a later Sync.
func (f *dstFile) SyncTo(length int64) (fullSync bool, err error) { return false, nil }

func (f *dstFile) SyncData() error                           { return f.File.Sync() }
func (f *dstFile) Prefetch(offset int64, length int64) error { return nil }
func (f *dstFile) Fd() uintptr                               { return InvalidFd }
