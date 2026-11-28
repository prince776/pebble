// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/prince776/go-dst-kit/dst"
)

// w1FS is each DB's file system in W1. It does two things simfs doesn't
// (yet):
//
//   - A failed operation takes simulated time, as on a real disk, where the
//     simulated one answers at once. ENOSPC costs enospcCost: a write to a
//     full disk fails in the syscall, with no device I/O (which is why a
//     retry loop without backoff, #6139, reaches 10^4-10^5 attempts a
//     second). EIO costs the seed's device error latency, eio: NVMe fails
//     fast, SCSI and cloud block devices retry inside (Linux's SCSI
//     command timeout is 30s, with retries); drawn log-uniform from 1ms to
//     1s, capped there to keep runs moving. Other errors (a file that
//     doesn't exist) cost nothing. A flat 1ms used to be charged for
//     every failure: it made #6139's loop a quiet 1,000 retries a second.
//   - It keeps the files the DB has open, for C13 (open files after a
//     clean Close).
type w1FS struct {
	vfs.FS
	w    *dst.World
	eio  time.Duration
	mu   dst.Mutex
	open map[*w1File]string
}

const enospcCost = 10 * time.Microsecond

func newW1FS(w *dst.World, fs vfs.FS, eio time.Duration) *w1FS {
	return &w1FS{FS: fs, w: w, eio: eio, open: map[*w1File]string{}}
}

func (fs *w1FS) cost(err error) error {
	switch {
	case err == nil:
	case errors.Is(err, syscall.ENOSPC) || strings.Contains(err.Error(), syscall.ENOSPC.Error()):
		fs.w.Sleep(enospcCost)
	case errors.Is(err, syscall.EIO) || strings.Contains(err.Error(), syscall.EIO.Error()):
		fs.w.Sleep(fs.eio)
	}
	return err
}

func (fs *w1FS) wrap(name string, f vfs.File, err error) (vfs.File, error) {
	if err != nil {
		return nil, fs.cost(err)
	}
	wf := &w1File{File: f, fs: fs}
	fs.mu.Lock()
	fs.open[wf] = name
	fs.mu.Unlock()
	return wf, nil
}

// openFiles returns the names of the files open now, sorted.
func (fs *w1FS) openFiles() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var names []string
	for _, n := range fs.open {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (fs *w1FS) Create(name string, cat vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.Create(name, cat)
	return fs.wrap(name, f, err)
}

func (fs *w1FS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.Open(name, opts...)
	return fs.wrap(name, f, err)
}

func (fs *w1FS) OpenReadWrite(name string, cat vfs.DiskWriteCategory, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.OpenReadWrite(name, cat, opts...)
	return fs.wrap(name, f, err)
}

func (fs *w1FS) OpenDir(name string) (vfs.File, error) {
	f, err := fs.FS.OpenDir(name)
	return fs.wrap(name, f, err)
}

func (fs *w1FS) ReuseForWrite(oldname, newname string, cat vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.ReuseForWrite(oldname, newname, cat)
	return fs.wrap(newname, f, err)
}

func (fs *w1FS) Link(oldname, newname string) error {
	return fs.cost(fs.FS.Link(oldname, newname))
}

func (fs *w1FS) Remove(name string) error { return fs.cost(fs.FS.Remove(name)) }

func (fs *w1FS) RemoveAll(name string) error { return fs.cost(fs.FS.RemoveAll(name)) }

func (fs *w1FS) Rename(oldname, newname string) error {
	return fs.cost(fs.FS.Rename(oldname, newname))
}

func (fs *w1FS) MkdirAll(dir string, perm os.FileMode) error {
	return fs.cost(fs.FS.MkdirAll(dir, perm))
}

func (fs *w1FS) Unwrap() vfs.FS { return fs.FS }

type w1File struct {
	vfs.File
	fs *w1FS
}

func (f *w1File) Close() error {
	f.fs.mu.Lock()
	delete(f.fs.open, f)
	f.fs.mu.Unlock()
	return f.fs.cost(f.File.Close())
}

func (f *w1File) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	if err == io.EOF {
		return n, err
	}
	return n, f.fs.cost(err)
}

func (f *w1File) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if err == io.EOF {
		return n, err
	}
	return n, f.fs.cost(err)
}

func (f *w1File) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	return n, f.fs.cost(err)
}

func (f *w1File) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	return n, f.fs.cost(err)
}

func (f *w1File) Preallocate(off, n int64) error { return f.fs.cost(f.File.Preallocate(off, n)) }

func (f *w1File) Sync() error { return f.fs.cost(f.File.Sync()) }

func (f *w1File) SyncData() error { return f.fs.cost(f.File.SyncData()) }

func (f *w1File) SyncTo(length int64) (bool, error) {
	full, err := f.File.SyncTo(length)
	return full, f.fs.cost(err)
}

// w1Metrics is C14: Pebble's metrics agree with their definitions.
//
//   - BlobFiles.ReferencedValueSize, the values in live blob files that live
//     tables reference, is at most ValueSize, all the values in live blob
//     files (metrics.go defines both; #5064 is the difference gone negative).
//     ReferencedBackingValueSize is left out: its doc calls it an
//     overestimate.
//   - The blob statistics Pebble keeps incrementally equal a recount from
//     the current version: the referenced value size, the sum of the live
//     tables' blob references; the value size, the sum of the live blob
//     files'.
//   - No unsigned field of Metrics is above 2^62: a count or size gone
//     negative wraps around to near 2^64.
func w1Metrics(d *DB) error {
	m := d.Metrics()
	if m.BlobFiles.ReferencedValueSize > m.BlobFiles.ValueSize {
		return errors.Newf("C14: BlobFiles.ReferencedValueSize %d > ValueSize %d", m.BlobFiles.ReferencedValueSize, m.BlobFiles.ValueSize)
	}
	if path := wrappedNegative(reflect.ValueOf(*m), "Metrics"); path != "" {
		return errors.Newf("C14: %s, a count or size gone negative", path)
	}
	// The manifest lock as well as DB.mu: an edit applies to the blob
	// statistics, then writes the MANIFEST with DB.mu dropped, and only then
	// installs its version.
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mu.versions.logLock()
	defer d.mu.versions.logUnlock()
	v := d.mu.versions.currentVersion()
	var refs, values uint64
	for l := range v.Levels {
		for t := range v.Levels[l].All() {
			for _, ref := range t.BlobReferences {
				refs += ref.ValueSize
			}
		}
	}
	for f := range v.BlobFiles.All() {
		values += f.Physical.ValueSize
	}
	stats, _ := d.mu.versions.latest.blobFiles.Stats()
	if stats.ReferencedValueSize != refs || stats.ValueSize != values {
		return errors.Newf("C14: blob statistics drifted: referenced value size %d, recounted %d; value size %d, recounted %d",
			stats.ReferencedValueSize, refs, stats.ValueSize, values)
	}
	return nil
}

// wrappedNegative returns the path of an unsigned field of v above 2^62, if
// any.
func wrappedNegative(v reflect.Value, path string) string {
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				if p := wrappedNegative(v.Field(i), path+"."+f.Name); p != "" {
					return p
				}
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			if p := wrappedNegative(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); p != "" {
				return p
			}
		}
	case reflect.Uint64, reflect.Uint:
		if v.Uint() > 1<<62 {
			return fmt.Sprintf("%s = %d", path, v.Uint())
		}
	case reflect.Int64, reflect.Int:
		if v.Int() < 0 && v.Type() != reflect.TypeOf(time.Duration(0)) {
			return fmt.Sprintf("%s = %d", path, v.Int())
		}
	}
	return ""
}
