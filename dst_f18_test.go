// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// Finding F18 (DST.md): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=efos-wait-honors-context), so it builds only with
// the dstbugs tag.

//go:build dstbugs

package pebble

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/vfs"
)

// TestEFOSWaitHonorsContext checks that WaitForFileOnlySnapshot returns
// once its context is done. Fails if, on an idle DB whose mutable memtable
// holds what the snapshot needs, a wait with no delayed flush (dur 0) and
// a 100ms deadline hasn't returned 10s later (it waits on compact.cond,
// which nothing signals).
func TestEFOSWaitHonorsContext(t *testing.T) {
	d, err := Open("", &Options{FS: vfs.NewMem()})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Set([]byte("a"), []byte("1"), nil); err != nil {
		t.Fatal(err)
	}
	es := d.NewEventuallyFileOnlySnapshot([]KeyRange{{Start: []byte("a"), End: []byte("b")}})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- es.WaitForFileOnlySnapshot(ctx, 0) }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("WaitForFileOnlySnapshot: %v", err)
		}
		t.Logf("returned: %v", err)
	case <-time.After(10 * time.Second):
		// The waiter is stuck; leave the DB open rather than hang in Close.
		t.Fatal("WaitForFileOnlySnapshot(ctx with a 100ms deadline, 0) still blocked 10s later")
	}
	es.Close()
	d.Close()
}
