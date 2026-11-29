// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F35 (DST.md): with F9's fix on (DSTFIX=checkpoint-flush-wal-after-
// capture; without it the checkpoint misses the write through F9's own
// path), it fails without the candidate fix (checkpoint-lists-wal-after-sync)
// and passes with it, so it builds only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/wal"
)

// f35FS stalls writes to the primary WAL directory's log files while
// stalled is set, until release is closed.
type f35FS struct {
	vfs.FS
	stalled atomic.Bool
	release chan struct{}
}

type f35File struct {
	vfs.File
	fs *f35FS
}

func (fs *f35FS) wrap(name string, f vfs.File, err error) (vfs.File, error) {
	if err != nil || fs.PathDir(name) != "db" || !strings.HasSuffix(name, ".log") {
		return f, err
	}
	return &f35File{File: f, fs: fs}, nil
}

func (fs *f35FS) Create(name string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.Create(name, c)
	return fs.wrap(name, f, err)
}

func (fs *f35FS) ReuseForWrite(o, n string, c vfs.DiskWriteCategory) (vfs.File, error) {
	f, err := fs.FS.ReuseForWrite(o, n, c)
	return fs.wrap(n, f, err)
}

func (f *f35File) Write(p []byte) (int, error) {
	if f.fs.stalled.Load() {
		<-f.fs.release
	}
	return f.File.Write(p)
}

// TestCheckpointUnderWALFailoverHoldsAPrefix checks Checkpoint's contract (a
// consistent point in time) when WAL failover switches segments during the
// checkpoint. A NoSync write "a" sits in the WAL's queue, its write to the
// primary stalled; an ingest of "z" follows; then a checkpoint, whose WAL
// sync (F9's fix) waits until failover moves the queued records to a
// segment in the secondary. Fails if the checkpoint holds the ingest but
// not the earlier write.
func TestCheckpointUnderWALFailoverHoldsAPrefix(t *testing.T) {
	fs := &f35FS{FS: vfs.NewMem(), release: make(chan struct{})}
	var threshold atomic.Int64
	threshold.Store(int64(time.Hour))
	opts := &Options{
		FS:                 fs,
		FormatMajorVersion: FormatNewest,
		WALFailover: &WALFailoverOptions{
			Secondary: wal.Dir{FS: fs, Dirname: "secondary"},
			FailoverOptions: wal.FailoverOptions{
				PrimaryDirProbeInterval:      time.Hour,
				HealthyProbeLatencyThreshold: time.Hour,
				HealthyInterval:              time.Hour,
				UnhealthySamplingInterval:    50 * time.Millisecond,
				UnhealthyOperationLatencyThreshold: func() (time.Duration, bool) {
					return time.Duration(threshold.Load()), true
				},
				ElevatedWriteStallThresholdLag: time.Hour,
			},
		},
	}
	if err := fs.MkdirAll("secondary", 0755); err != nil {
		t.Fatal(err)
	}
	d, err := Open("db", opts)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			close(fs.release)
		}
	}
	defer func() {
		release()
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()

	f, err := fs.Create("z.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatal(err)
	}
	w := sstable.NewWriter(objstorageprovider.NewFileWritable(f), d.opts.MakeWriterOptions(0, d.TableFormat()))
	if err := errors.CombineErrors(w.Set([]byte("z"), []byte("ingested")), w.Close()); err != nil {
		t.Fatal(err)
	}

	fs.stalled.Store(true)
	if err := d.Set([]byte("a"), []byte("written first"), NoSync); err != nil {
		t.Fatal(err)
	}
	if err := d.Ingest(context.Background(), []string{"z.sst"}); err != nil {
		t.Fatal(err)
	}
	// The primary's write of "a" has been stalled since before the ingest;
	// from now on failover counts it as unhealthy, and switches to the
	// secondary at its next sample (50ms), after Checkpoint's capture.
	threshold.Store(int64(5 * time.Millisecond))
	if err := d.Checkpoint("ckpt"); err != nil {
		t.Fatal(err)
	}
	release()

	c, err := Open("ckpt", &Options{FS: fs, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	has := func(k string) bool {
		_, closer, err := c.Get([]byte(k))
		if errors.Is(err, ErrNotFound) {
			return false
		} else if err != nil {
			t.Fatal(err)
		}
		closer.Close()
		return true
	}
	a, z := has("a"), has("z")
	t.Logf("checkpoint holds a: %v, z: %v", a, z)
	if z && !a {
		t.Errorf("the checkpoint holds the ingest of z but not the earlier write of a: no point in time")
	}
	if !z {
		t.Errorf("the checkpoint lacks the ingest of z, which completed before it")
	}
}
