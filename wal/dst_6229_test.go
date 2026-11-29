// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

// #6229 (DST.md §31): it fails on Pebble as it is, and passes with the
// candidate fix (DSTFIX=record-queue-push-clears-first), so it builds only
// with the dstbugs tag.

//go:build dstbugs

package wal

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prometheus/client_golang/prometheus"
)

// TestRecordQueuePushKeepsItsEntry drives recordQueue through #6229's
// sequence: a push that leaves the queue exactly full (initialBufferLen
// entries), a pop of them all (a sync completing), then a push of a synced
// record. Fails if that record's entry was zeroed, so popping it never
// signals its sync. It also checks the window is one push wide: with one
// more push before the pop, the buffer grows and nothing is lost.
func TestRecordQueuePushKeepsItsEntry(t *testing.T) {
	for _, extra := range []int{0, 1} {
		var q recordQueue
		q.init(nil, prometheus.NewHistogram(prometheus.HistogramOpts{Name: "test"}))
		for i := 0; i < initialBufferLen+extra; i++ {
			q.push([]byte("x"), SyncOptions{}, nil, 0, 0, nil)
		}
		q.pop(uint32(initialBufferLen+extra-1), nil)
		wg := &dst.WaitGroup{}
		wg.Add(1)
		var syncErr error
		idx, _, _ := q.push([]byte("y"), SyncOptions{Done: wg, Err: &syncErr}, nil, 0, 0, nil)
		if n := q.pop(idx, nil); n != 1 {
			t.Errorf("%d pushes before the pop: popping the synced record found %d syncs, want 1 (its entry was zeroed)",
				initialBufferLen+extra, n)
			continue
		}
		wg.Wait()
	}
}
