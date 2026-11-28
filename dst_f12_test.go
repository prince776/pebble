// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F12 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=zombie-memtables-count-memtables), so it builds
// only with the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// TestZombieMemtablesNeverNegative checks Metrics' zombie memtables while
// a flushable ingest waits in the flush queue: they are memtables no
// longer in the queue (metrics.go), so never fewer than none. Metrics
// subtracted the queue's length, ingests included, from the memtables
// allocated. A flush is held at its output's creation to keep the ingest
// queued.
func TestZombieMemtablesNeverNegative(t *testing.T) {
	dir := t.TempDir()
	var hold atomic.Bool
	release := make(chan struct{})
	reached := make(chan struct{}, 1)
	fs := errorfs.Wrap(vfs.Default, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if hold.Load() && op.Kind == errorfs.OpCreate && strings.HasSuffix(op.Path, ".sst") && !strings.Contains(op.Path, "ingest") {
			select {
			case reached <- struct{}{}:
			default:
			}
			<-release
		}
		return nil
	}))
	d, err := Open(filepath.Join(dir, "db"), &Options{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Set([]byte("a"), []byte("1"), nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ingest.sst")
	f, err := vfs.Default.Create(path, vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatal(err)
	}
	w := sstable.NewWriter(objstorageprovider.NewFileWritable(f), d.opts.MakeWriterOptions(0, d.TableFormat()))
	if err := w.Set([]byte("a"), []byte("2")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	hold.Store(true)
	stats, err := d.IngestWithStats(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if stats.MemtableOverlappingFiles == 0 {
		t.Fatal("the ingest overlapped no memtable: no flushable ingest")
	}
	<-reached // the flush is held, the ingest still queued
	m := d.Metrics()
	close(release)
	hold.Store(false)
	t.Logf("MemTable.Count %d, ZombieCount %d, ZombieSize %d", m.MemTable.Count, m.MemTable.ZombieCount, m.MemTable.ZombieSize)
	if m.MemTable.ZombieCount < 0 || m.MemTable.ZombieSize > 1<<62 {
		t.Errorf("zombie memtables: count %d, size %d (a negative gone around)", m.MemTable.ZombieCount, m.MemTable.ZombieSize)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
}
