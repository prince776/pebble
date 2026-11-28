// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F5 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=excise-wait-for-publish), so it builds only with
// the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// TestIngestAndExciseIsAtomicToReaders checks that a read never sees an
// IngestAndExcise's excise without its ingested data. The DB holds a, b
// and c; IngestAndExcise excises [a, d) and ingests b=new. A read must see
// either {a, b, c} (before) or {b=new} (after).
//
// The read is made at the moment the ingest installs its new read state
// (Options.DebugCheck runs there, on the ingesting goroutine, before the
// ingest's sequence number is published), from another goroutine: Get
// and NewIter take no DB mutex, so a reader can run there in production
// too. (A read may wait for the ingest to publish; the ingest waits for
// it only so long.)
func TestIngestAndExciseIsAtomicToReaders(t *testing.T) {
	dir := t.TempDir()
	var armed atomic.Bool
	var seen []string
	var readErr error
	done := make(chan struct{})
	opts := &Options{
		FS:                 vfs.Default,
		FormatMajorVersion: FormatNewest,
		DebugCheck: func(d *DB) error {
			if !armed.CompareAndSwap(true, false) {
				return nil
			}
			go func() {
				defer close(done)
				it, err := d.NewIter(nil)
				if err != nil {
					readErr = err
					return
				}
				for ok := it.First(); ok; ok = it.Next() {
					seen = append(seen, string(it.Key())+"="+string(it.Value()))
				}
				readErr = errors.CombineErrors(it.Error(), it.Close())
			}()
			// Give the read time to finish here; a read that waits for the
			// ingest to publish finishes after IngestAndExcise instead.
			select {
			case <-done:
			case <-time.After(200 * time.Millisecond):
			}
			return nil
		},
	}
	d, err := Open(filepath.Join(dir, "db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, k := range []string{"a", "b", "c"} {
		if err := d.Set([]byte(k), []byte("old"), Sync); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Flush(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, "ingest.sst")
	f, err := vfs.Default.Create(path, vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatal(err)
	}
	w := sstable.NewWriter(objstorageprovider.NewFileWritable(f), d.opts.MakeWriterOptions(0, d.TableFormat()))
	if err := w.Set([]byte("b"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	armed.Store(true)
	if _, err := d.IngestAndExcise(context.Background(), []string{path}, nil, nil, KeyRange{Start: []byte("a"), End: []byte("d")}); err != nil {
		t.Fatal(err)
	}
	if armed.Load() {
		t.Fatal("the ingest installed no read state (DebugCheck never ran)")
	}
	<-done
	if readErr != nil {
		t.Fatal(readErr)
	}
	before, after := "[a=old b=old c=old]", "[b=new]"
	if got := fmtKeys(seen); got != before && got != after {
		t.Fatalf("a read during IngestAndExcise saw %s: neither the state before it (%s) nor after (%s)", got, before, after)
	}
}

func fmtKeys(ks []string) string {
	s := "["
	for i, k := range ks {
		if i > 0 {
			s += " "
		}
		s += k
	}
	return s + "]"
}
