// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

//go:build dstbugs

package pebble

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dsttest"
)

// knownFixes are the candidate fixes for findings so far (DST.md): the
// plant sweeps run with them on, so that a failure is the plant's.
const knownFixes = "blob-abort-after-finish,checklevels-iter-error,blob-rewrite-abort,open-trusts-unsynced-manifest,excise-wait-for-publish,checkpoint-empty-manifest,background-backoff,excise-blob-refs-within-original,checkpoint-flush-wal-after-capture,syncing-close-always-closes"

// A plant is a bug planted behind dstbugs.Bug, and the checks that must
// catch it: its sweep must fail, and every failure must name one of them.
type plant struct {
	name   string
	checks []string
	seeds  int
	why    string
}

var w1Plants = []plant{
	{"wal-sync-noop", []string{"C1", "C3"}, 50, "the WAL reports a sync it didn't do: synced writes are lost to a power loss (C1), or a hole in the WAL's middle is found as corruption (C3)"},
	{"wal-drop-record", []string{"C1", "C2", "C6"}, 50, "a record never reaches the WAL while later ones do: a gap after a crash, or in a checkpoint's copy of the WAL"},
	{"replay-past-corruption", []string{"C1", "C2", "C6"}, 300, "replay skips a bad chunk and goes on: later records without earlier ones"},
	{"replay-partial-batch", []string{"C2"}, 50, "replay applies part of a batch"},
	{"strict-tail", []string{"C3"}, 50, "a torn tail of the newest WAL is taken for corruption: Open fails"},
	{"snapshot-off-by-one", []string{"C4"}, 50, "a snapshot reads one sequence number short: part of a batch"},
	{"iter-skips-memtable-tombstone", []string{"C4", "C5"}, 50, "the memtable iterator steps over point deletions going forward (not back)"},
	{"seekge-skips-equal", []string{"C4", "C5"}, 50, "SeekGE lands past a key equal to its target"},
	{"checkpoint-no-dir-sync", []string{"C6"}, 200, "a checkpoint's directory isn't synced: a power loss takes its files"},
	{"ingest-ignores-memtable-overlap", []string{"C7", "C4"}, 50, "an ingest overlapping a memtable goes beneath it: reads find the memtable's older data"},
	{"flush-stops-retrying", []string{"C8"}, 200, "after a failed flush no flush runs again: writes stall for good"},
	{"close-leaks-delete-pacer", []string{"C9"}, 50, "Close leaves the deletion pacer's goroutine running"},
	{"blob-liveness-size", []string{"C10"}, 50, "sstables record a wrong size for their live blob values: invisible to reads"},
	{"fatalf-on-read-eio", []string{"C11"}, 200, "a read error in table stats stops the process"},
	{"checkpoint-wal-unflushed", []string{"C6"}, 300, "a checkpoint's WAL copy stops short of its sequence number while its MANIFEST keeps later ingests (#6255's shape)"},
	{"checkpoint-leaks-options-file", []string{"C13"}, 200, "a checkpoint leaves the OPTIONS file it copied open (#6197's shape)"},
	{"blob-metrics-double-count", []string{"C14"}, 100, "a new table's blob reference counts twice in BlobFiles.ReferencedValueSize"},
	{"background-no-backoff", []string{"C12"}, 200, "a failed flush is retried at once (Pebble without the F7 fix): a full disk makes a hot loop"},
}

// w1Sweep sweeps W1 with the given plant (none: "") and the known fixes.
func w1Sweep(t *testing.T, bug string, seeds int) dsttest.Report {
	t.Setenv("DSTBUG", bug)
	t.Setenv("DSTFIX", knownFixes)
	return dsttest.Sweep(dsttest.Options{
		Seeds: seeds, KeepGoing: true, DeterminismChecks: -1, Faults: w1Faults,
		FaultPhase: 3 * time.Second, RecoveryPhase: 3 * time.Second,
	}, w1)
}

// TestDSTPlants shows each W1 check failing on its plant, for the right
// reason: every failing seed's error names one of the plant's checks.
// The negative case: the same sweep with no plant finds nothing.
func TestDSTPlants(t *testing.T) {
	only := os.Getenv("DSTPLANT") // run one plant: DSTPLANT=name
	t.Run("none", func(t *testing.T) {
		if only != "" && only != "none" {
			t.Skip()
		}
		rep := w1Sweep(t, "", 50)
		if !rep.OK() {
			for _, f := range rep.Failed {
				t.Errorf("seed %d: %v", f.Seed, f.Err)
			}
		}
	})
	for _, p := range w1Plants {
		t.Run(p.name, func(t *testing.T) {
			if only != "" && only != p.name {
				t.Skip()
			}
			rep := w1Sweep(t, p.name, p.seeds)
			if len(rep.Failed) == 0 {
				t.Fatalf("%s (%s): no seed of %d failed", p.name, p.why, rep.Runs)
			}
			right := 0
			for _, f := range rep.Failed {
				msg := f.Err.Error()
				ok := false
				for _, c := range p.checks {
					ok = ok || strings.Contains(msg, c+":")
				}
				if ok {
					right++
				} else {
					t.Errorf("%s: seed %d failed for another reason: %s", p.name, f.Seed, firstLine(msg))
				}
			}
			t.Logf("%s: %d of %d seeds failed, %d for %v; first: seed %d: %s", p.name, len(rep.Failed), rep.Runs, right, p.checks,
				rep.Failed[0].Seed, firstLine(rep.Failed[0].Err.Error()))
		})
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return fmt.Sprint(s)
}
