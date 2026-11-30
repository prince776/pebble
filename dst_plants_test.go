// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

//go:build dstbugs

package pebble

import (
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dsttest"
)

// knownFixes are the candidate fixes for findings so far (DST.md): the
// plant sweeps run with them on, so that a failure is the plant's.
const knownFixes = "blob-abort-after-finish,checklevels-iter-error,blob-rewrite-abort,open-trusts-unsynced-manifest,excise-wait-for-publish,checkpoint-empty-manifest,background-backoff,excise-blob-refs-within-original,checkpoint-flush-wal-after-capture,syncing-close-always-closes,checkpoint-options-close-on-error,zombie-memtables-count-memtables,manifest-durable-before-marker,checkpoint-manifest-durable-before-marker,open-error-waits-for-background-work,excise-bounds-check-iter-error,checkpoint-close-markers-on-error,marker-durable-before-removing-old,efos-wait-honors-context,checkpoint-drops-wal-dir,failover-init-closes-on-error,failover-fail-stops-when-stuck,efos-get-value-error,compaction-first-checks-error,catalog-rotates-after-write-error,open-writes-new-manifest,catalog-durable-before-marker,catalog-checkpoint-keeps-numbering,wal-corruption-scans-own-block,manifest-corruption-checks-later-records,compaction-keeps-value-error,compaction-elision-returns-read-error,open-error-closes-wal-writer,excise-seqnum-to-apply,table-stats-skips-corrupt-blob,blob-rewrite-reports-failure,catalog-open-closes-on-error,checkpoint-lists-wal-after-sync,version-set-close-closes-marker,record-queue-push-clears-first,catalog-keeps-file-on-marker-error,catalog-checkpoint-closes-marker"

// w1Plants are W1's planted bugs (dsttest.Plants): each must be caught by
// its own checks. Known base bugs with no fix are masked in the harness
// (w1Masks), not listed per plant.

var w1Plants = []dsttest.Plant{
	{Bug: "wal-sync-noop", Checks: w1Check("C1", "C3"), Seeds: 50, Why: "the WAL reports a sync it didn't do: synced writes are lost to a power loss (C1), or a hole in the WAL's middle is found as corruption (C3)"},
	{Bug: "wal-drop-record", Checks: w1Check("C1", "C2", "C6", "C17"), Seeds: 50, Why: "a record never reaches the WAL while later ones do: a gap after a crash, or in a checkpoint's copy of the WAL (C17 when the gap is a SingleDelete between two Sets, which the state alone can't show)"},
	{Bug: "replay-past-corruption", Checks: w1Check("C1", "C2", "C6"), Seeds: 300, Why: "replay skips a bad chunk and goes on: later records without earlier ones"},
	{Bug: "replay-partial-batch", Checks: w1Check("C2", "C1", "C6"), Seeds: 50, Why: "replay applies part of a batch: no prefix (C2), or one that matches only below the durable floor (C1)"},
	{Bug: "strict-tail", Checks: w1Check("C3"), Seeds: 50, Why: "a torn tail of the newest WAL is taken for corruption: Open fails"},
	{Bug: "snapshot-off-by-one", Checks: w1Check("C4"), Seeds: 50, Why: "a snapshot reads one sequence number short: part of a batch"},
	{Bug: "iter-skips-memtable-tombstone", Checks: w1Check("C4", "C5"), Seeds: 50, Why: "the memtable iterator steps over point deletions going forward (not back)"},
	{Bug: "seekge-skips-equal", Checks: w1Check("C4", "C5"), Seeds: 50, Why: "SeekGE lands past a key equal to its target"},
	{Bug: "checkpoint-no-dir-sync", Checks: w1Check("C6"), Seeds: 200, Why: "a checkpoint's directory isn't synced: a power loss takes its files"},
	{Bug: "ingest-ignores-memtable-overlap", Checks: w1Check("C7", "C4", "C10", "C2"), Seeds: 50, Why: "an ingest overlapping a memtable goes beneath it: reads find the memtable's older data (C7, C4), or a later flush puts the older data above it, which CheckLevels sees (C10)"},
	{Bug: "flush-stops-retrying", Checks: w1Check("C8"), Seeds: 200, Why: "after a failed flush no flush runs again: writes stall for good"},
	{Bug: "close-leaks-delete-pacer", Checks: w1Check("C9"), Seeds: 50, Why: "Close leaves the deletion pacer's goroutine running"},
	{Bug: "blob-liveness-size", Checks: w1Check("C10"), Seeds: 50, Why: "sstables record a wrong size for their live blob values: invisible to reads"},
	{Bug: "fatalf-on-read-eio", Checks: w1Check("C11"), Seeds: 200, Why: "a read error in table stats stops the process"},
	{Bug: "checkpoint-wal-unflushed", Checks: w1Check("C6"), Seeds: 300, Why: "a checkpoint's WAL copy keeps only the durable batches, and every ingest (#6255's shape): a crash's state, no prefix (the strict rule)"},
	{Bug: "checkpoint-leaks-options-file", Checks: w1Check("C13"), Seeds: 200, Why: "a checkpoint leaves the OPTIONS file it copied open (#6197's shape)"},
	{Bug: "blob-metrics-double-count", Checks: w1Check("C14"), Seeds: 100, Why: "a new table's blob reference counts twice in BlobFiles.ReferencedValueSize"},
	{Bug: "excise-ignores-efos", Checks: w1Check("C4"), Seeds: 300, Why: "an excise doesn't make an overlapping eventually file-only snapshot file-only first: the snapshot then reads a version the excise has cut"},
	{Bug: "recovery-skips-wal-secondary", Checks: w1Check("C1", "C2"), Seeds: 300, Why: "recovery doesn't read the WAL failover secondary: what failover wrote there is lost, or leaves a gap, after a crash"},
	{Bug: "ratchet-skips-marker", Checks: w1Check("C16", "C3", "C10"), Seeds: 100, Why: "a format upgrade never moves the format-version marker: after a restart the DB is back at the old format (C16), or holds tables that format can't read: it doesn't open (C3), or a Pebble assertion catches it (C10)"},
	{Bug: "crdb-schema-drops-logical", Checks: w1Check("C2", "C4", "C5", "C7", "C10"), Seeds: 100, Why: "CockroachDB's columnar key writer drops a timestamp's logical part: a key reads back as another version"},
	{Bug: "clone-drops-bounds", Checks: w1Check("C5", "C4"), Seeds: 50, Why: "an iterator's Clone drops its bounds: the clone reads past them"},
	{Bug: "bloom-false-negative", Checks: w1Check("C4", "C7"), Seeds: 50, Why: "the bloom filter says a key it holds is absent: a Get or SeekPrefixGE skips the table that has it"},
	{Bug: "merge-older-wins", Checks: w1Check("C4", "C2", "C5", "C7"), Seeds: 50, Why: "a forward merge takes older operands as newer ones: the oldest wins"},
	{Bug: "singledel-keeps-set", Checks: w1Check("C4", "C2", "C6", "C17"), Seeds: 100, Why: "a compaction drops a SingleDelete but keeps the Set it deleted: the key comes back"},
	{Bug: "rangekey-set-older-wins", Checks: w1Check("C4", "C2"), Seeds: 100, Why: "of two RangeKeySets at one suffix, the older wins"},
	{Bug: "rangekey-unset-ignored", Checks: w1Check("C4", "C2"), Seeds: 100, Why: "a RangeKeyUnset shadows nothing: the Set it unset comes back"},
	{Bug: "rangekey-delete-elided-early", Checks: w1Check("C4", "C2", "C6"), Seeds: 100, Why: "a compaction drops a RangeKeyDelete above older range keys: they come back"},
	{Bug: "masking-ignores-threshold", Checks: w1Check("C4"), Seeds: 100, Why: "every range key masks points, not only those at or below the mask's suffix"},
	{Bug: "setoptions-keeps-key-types", Checks: w1Check("C4", "C5"), Seeds: 100, Why: "SetOptions' slow path keeps the old key types"},
	{Bug: "batch-refresh-skipped", Checks: w1Check("C4"), Seeds: 100, Why: "SetOptions doesn't refresh an iterator's view of its indexed batch"},
	{Bug: "batch-iter-drops-rangedels", Checks: w1Check("C4"), Seeds: 100, Why: "an indexed batch's iterator leaves out the batch's own range deletions"},
	{Bug: "external-drops-prefix", Checks: w1Check("C4", "C7"), Seeds: 200, Why: "an external file's synthetic prefix isn't applied"},
	{Bug: "external-drops-suffix", Checks: w1Check("C4", "C7"), Seeds: 300, Why: "an external file's synthetic suffix isn't applied: its bare keys show instead of the versions it was ingested as"},
	{Bug: "wal-ignore-sync-offset", Checks: w1Check("C15"), Seeds: 200, Why: "the WAL reader treats every invalid chunk as a torn tail: a corrupt synced record ends recovery silently", Options: func(o *dsttest.Options) { o.Faults = o.Faults.Enable("disk.corrupt") }},
	{Bug: "background-no-backoff", Checks: w1Check("C12"), Seeds: 200, Why: "a failed flush is retried at once (Pebble without the F7 fix): a full disk makes a hot loop"},
}

// TestDSTPlants shows each W1 check failing on its plant, for the right
// reason: every failing seed fails one of the plant's checks. The negative
// case: the same sweep with no plant finds nothing.
func TestDSTPlants(t *testing.T) {
	t.Setenv("DSTFIX", knownFixes)
	plants := w1Plants
	if only := os.Getenv("DSTPLANT"); only != "" { // run one plant: DSTPLANT=name
		plants = nil
		for _, p := range w1Plants {
			if p.Bug == only {
				plants = append(plants, p)
			}
		}
	}
	dsttest.Plants(t, dsttest.Options{
		Seeds: 50, KeepGoing: true, DeterminismChecks: -1, Faults: w1Faults,
		FaultPhase: 3 * time.Second, RecoveryPhase: w1Recovery,
	}, w1, plants)
}
