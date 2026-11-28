// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F10 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=syncing-close-always-closes), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// f10OpenFS counts the files open through it.
type f10OpenFS struct {
	vfs.FS
	mu   sync.Mutex
	open map[*f10File]string
}

type f10File struct {
	vfs.File
	fs *f10OpenFS
}

func (fs *f10OpenFS) track(name string, f vfs.File, err error) (vfs.File, error) {
	if err != nil {
		return nil, err
	}
	tf := &f10File{File: f, fs: fs}
	fs.mu.Lock()
	fs.open[tf] = name
	fs.mu.Unlock()
	return tf, nil
}

func (fs *f10OpenFS) Create(name string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.Create(name, c)
	return fs.track(name, f, err)
}

func (fs *f10OpenFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.Open(name, opts...)
	return fs.track(name, f, err)
}

func (fs *f10OpenFS) OpenReadWrite(name string, c vfs.DiskWriteCategory, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.OpenReadWrite(name, c, opts...)
	return fs.track(name, f, err)
}

func (fs *f10OpenFS) OpenDir(name string) (vfs.File, error) {
	f, err := fs.FS.OpenDir(name)
	return fs.track(name, f, err)
}

func (fs *f10OpenFS) ReuseForWrite(o, n string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.ReuseForWrite(o, n, c)
	return fs.track(n, f, err)
}

func (f *f10File) Close() error {
	f.fs.mu.Lock()
	delete(f.fs.open, f)
	f.fs.mu.Unlock()
	return f.File.Close()
}

// TestFailedFlushLeaksNoFile checks that a DB that is closed leaves no file
// open, after a flush whose sstable writes fail with ENOSPC (the disk is
// full, after its first write got through). The flush aborts its output
// through syncingFile.Close, which syncs the dirty data first, and used to
// return the sync's error without closing the file.
func TestFailedFlushLeaksNoFile(t *testing.T) {
	// Once full: an sstable's first write gets through, and its later
	// writes and syncs fail (the disk filled up while it was written).
	var full atomic.Bool
	var writes atomic.Int32
	inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
		if !full.Load() || !strings.HasSuffix(op.Path, ".sst") {
			return nil
		}
		switch op.Kind {
		case errorfs.OpFileWrite, errorfs.OpFileWriteAt:
			if writes.Add(1) > 1 {
				return syscall.ENOSPC
			}
		case errorfs.OpFileSync, errorfs.OpFileSyncData, errorfs.OpFileSyncTo:
			return syscall.ENOSPC
		}
		return nil
	})
	fs := &f10OpenFS{FS: errorfs.Wrap(vfs.Default, inj), open: map[*f10File]string{}}
	opts := &Options{FS: fs}
	failed := make(chan struct{}, 1)
	opts.EventListener = &EventListener{BackgroundError: func(error) {
		select {
		case failed <- struct{}{}:
		default:
		}
	}}
	d, err := Open(filepath.Join(t.TempDir(), "db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		if err := d.Set([]byte{byte(i)}, make([]byte, 100000), nil); err != nil {
			t.Fatal(err)
		}
	}
	full.Store(true)
	if _, err := d.AsyncFlush(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-failed: // the flush failed on the full disk
	case <-time.After(10 * time.Second):
		t.Fatal("the flush didn't fail")
	}
	full.Store(false) // space again: the retried flush succeeds
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Logf("Close: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.open) > 0 {
		var names []string
		for _, n := range fs.open {
			names = append(names, n)
		}
		t.Fatalf("files still open after Close: %v", names)
	}
}

// TestFailedCheckpointLeaksNoFile is F11 (#6197): a checkpoint whose new
// OPTIONS file can't be written (the disk is full) must not leave that
// file open. copyCheckpointOptions returned io.Copy's error without
// closing it (DSTFIX=checkpoint-options-close-on-error is the candidate
// fix).
func TestFailedCheckpointLeaksNoFile(t *testing.T) {
	dir := t.TempDir()
	var full atomic.Bool
	inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
		if full.Load() && strings.Contains(op.Path, "checkpoint") && strings.Contains(op.Path, "OPTIONS") &&
			(op.Kind == errorfs.OpFileWrite || op.Kind == errorfs.OpFileWriteAt) {
			return syscall.ENOSPC
		}
		return nil
	})
	fs := &f10OpenFS{FS: errorfs.Wrap(vfs.Default, inj), open: map[*f10File]string{}}
	d, err := Open(filepath.Join(dir, "db"), &Options{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Set([]byte("a"), []byte("1"), Sync); err != nil {
		t.Fatal(err)
	}
	full.Store(true)
	if err := d.Checkpoint(filepath.Join(dir, "checkpoint")); err == nil {
		t.Fatal("the checkpoint succeeded: the injected error didn't happen")
	}
	full.Store(false)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, n := range fs.open {
		t.Errorf("still open after the failed checkpoint and Close: %s", n)
	}
}

// TestFailedCheckpointMarkerLeaksNoFile is F16 (DST.md): a checkpoint
// whose marker can't be moved (here, its new marker file can't be
// created) returns without closing the marker, so the marker's handle on
// the checkpoint directory stays open. It fails on Pebble as it is and
// passes with DSTFIX=checkpoint-close-markers-on-error (upstream's
// 4e40d1dc). Fails if a file or directory is still open after the failed
// checkpoint and Close.
func TestFailedCheckpointMarkerLeaksNoFile(t *testing.T) {
	for _, marker := range []string{"marker.format-version", "marker.manifest"} {
		t.Run(marker, func(t *testing.T) {
			dir := t.TempDir()
			var armed atomic.Bool
			inj := errorfs.InjectorFunc(func(op errorfs.Op) error {
				if armed.Load() && filepath.Base(filepath.Dir(op.Path)) == "checkpoint" && strings.HasPrefix(filepath.Base(op.Path), marker) && op.Kind == errorfs.OpCreate {
					return syscall.EIO
				}
				return nil
			})
			fs := &f10OpenFS{FS: errorfs.Wrap(vfs.Default, inj), open: map[*f10File]string{}}
			d, err := Open(filepath.Join(dir, "db"), &Options{FS: fs})
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Set([]byte("a"), []byte("1"), Sync); err != nil {
				t.Fatal(err)
			}
			armed.Store(true)
			err = d.Checkpoint(filepath.Join(dir, "checkpoint"))
			if err == nil {
				t.Fatal("the checkpoint succeeded: the injected error didn't happen")
			}
			t.Logf("the checkpoint failed: %v", err)
			armed.Store(false)
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
			fs.mu.Lock()
			defer fs.mu.Unlock()
			for _, n := range fs.open {
				t.Errorf("still open after the failed checkpoint and Close: %s", n)
			}
		})
	}
}
