// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

//go:build dstbugs

package pebble

// W1's signals for guided exploration (go-dst-kit's
// docs/guided-exploration.md): what a fork can start from. None of them
// schedules anything (no goroutine, no World call, no lock): they read
// counters the harness and Pebble's event listener keep, and Pebble's
// current version without its mutex (a simulation runs one goroutine at a
// time, and these run between steps). So a seed runs as it did without
// them.
//   - Pebble's log templates (Infof, Errorf) and background errors as
//     markers, numbers, file names and keys made generic;
//   - progress quantities from the preconditions of W1's bugs (w1Signals);
//   - an abstract state: the LSM's shape, coarsely, and what runs.

import (
	"fmt"
	"hash/fnv"
	"os"
	"regexp"
	"strings"

	"github.com/cockroachdb/pebble/internal/manifest"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// w1Signals is a run's signals' state.
type w1Signals struct {
	h    *dsttest.Harness
	mach *dsttest.Machine
	ev   *w1Events
	cor  *w1Corrupt
	db   *DB // the DB the last Open returned (stale after a crash: down says so)

	unsynced     int64 // acknowledged NoSync writes since the last durable point
	edits        int64 // MANIFEST edits (flushes, compactions, ingests) since its last rotation
	failedOpens  int64 // Opens that failed in a row
	overlapping  int64 // ingests that overlapped a memtable (flushable ingests), this run
	diskErrs     int64 // background errors since the last Open
	ckptsPending func() int

	names  []string        // the progress quantities
	top    []int64         // their high-water marks
	states map[uint64]bool // the states reached (DSTSIGSTATS only)
}

func w1NewSignals(h *dsttest.Harness, ev *w1Events, cor *w1Corrupt) *w1Signals {
	s := &w1Signals{h: h, ev: ev, cor: cor}
	ev.sig = s
	h.State(s.state)
	for _, p := range []struct {
		name string
		fn   func() int64
	}{
		// F23, F5, the stall checks: a deep L0 is where compactions are
		// forced, picked wide, and where reads cross many files.
		{"L0 sublevels", func() int64 { return int64(len(s.version().L0SublevelFiles)) }},
		{"L0 files", func() int64 { return int64(s.version().Levels[0].Len()) }},
		// F30, F8, F32, F33: background jobs racing each other and the
		// workload.
		{"flushes and compactions in flight", func() int64 { return int64(max(ev.flushing, 0) + max(ev.compacting, 0)) }},
		// C1, F27, F28, #6267: how much a crash can lose.
		{"acknowledged writes not yet synced", func() int64 { return s.unsynced }},
		// F25, F29, F4: a long MANIFEST tail is what an Open replays.
		{"MANIFEST edits since its rotation", func() int64 { return s.edits }},
		// F31, F25, F14, F20: an Open that fails, again.
		{"failed Opens in a row", func() int64 { return s.failedOpens }},
		// flushable ingests (#5330, 47a8eb6e's neighbours, F5).
		{"ingests overlapping a memtable", func() int64 { return s.overlapping }},
		// F7, F21, F24: a background job that keeps failing.
		{"background errors since the last Open", func() int64 { return s.diskErrs }},
	} {
		fn, i := p.fn, len(s.names)
		s.names = append(s.names, p.name)
		s.top = append(s.top, 0)
		h.Progress(p.name, func() int64 {
			v := fn()
			s.top[i] = max(s.top[i], v)
			return v
		})
	}
	if os.Getenv("DSTSIGSTATS") != "" { // a run's high-water marks and states, for tuning the signals
		s.states = map[uint64]bool{}
		h.Final("signals' statistics", func(*dst.World) error {
			fmt.Fprintf(os.Stderr, "SIGSTATS %d states=%d", h.Seed(), len(s.states))
			for i, n := range s.names {
				fmt.Fprintf(os.Stderr, " %q=%d", n, s.top[i])
			}
			fmt.Fprint(os.Stderr, " hashes=")
			for st := range s.states {
				fmt.Fprintf(os.Stderr, "%x,", st)
			}
			fmt.Fprintln(os.Stderr)
			return nil
		})
	}
	return s
}

var w1EmptyVersion = &manifest.Version{}

// version is the DB's current version, read without its mutex (see above).
func (s *w1Signals) version() *manifest.Version {
	if s == nil || s.db == nil || s.db.mu.versions == nil || s.db.mu.versions.versions.Front() == nil || s.db.mu.versions.versions.Empty() {
		return w1EmptyVersion
	}
	if v := s.db.mu.versions.currentVersion(); v != nil {
		return v
	}
	return w1EmptyVersion
}

// state is W1's abstract state: the LSM's shape (L0's sublevels and files,
// bucketed; which of L1–L6 hold files), the format version (in three), whether a
// flush or compaction runs, whether the machine is down, and how many
// checkpoints wait to be checked (capped).
func (s *w1Signals) state() uint64 {
	v := s.version()
	h := fnv.New64a()
	var b [8]byte
	b[0] = byte(min(len(v.L0SublevelFiles), 6))
	b[1] = byte(min(v.Levels[0].Len()/2, 5))
	for i := 1; i < len(v.Levels); i++ {
		if v.Levels[i].Len() > 0 {
			b[2] |= 1 << i
		}
	}
	if s.cor != nil { // the format, in three: no WAL sync chunks, older, newest
		switch f := s.cor.format; {
		case f >= FormatNewest:
			b[3] = 2
		case f >= FormatWALSyncChunks:
			b[3] = 1
		}
	}
	if s.ev.flushing > 0 {
		b[4] |= 1
	}
	if s.ev.compacting > 0 {
		b[4] |= 2
	}
	if s.mach != nil && s.mach.Dead() {
		b[4] |= 4
	}
	if s.ckptsPending != nil {
		b[5] = byte(min(s.ckptsPending(), 3))
	}
	h.Write(b[:6])
	st := h.Sum64()
	if s.states != nil {
		s.states[st] = true
	}
	return st
}

func (s *w1Signals) opened(d *DB) {
	if s != nil {
		s.db, s.failedOpens, s.diskErrs, s.unsynced = d, 0, 0, 0
	}
}

func (s *w1Signals) openFailed() {
	if s != nil {
		s.failedOpens++
	}
}

func (s *w1Signals) acked(synced bool) {
	if s == nil {
		return
	}
	if synced {
		s.unsynced = 0
	} else {
		s.unsynced++
	}
}

func (s *w1Signals) durable() {
	if s != nil {
		s.unsynced = 0
	}
}

// Generic parts of a log line: file names, keys, then numbers.
var (
	w1LogFile = regexp.MustCompile(`[\w./-]*\d{6}\.(log|sst|blob)|[\w./-]*(MANIFEST|OPTIONS|REMOTE-OBJ-CATALOG|marker\.[\w-]+)[-.]\d+[\w.-]*`)
	w1LogKey  = regexp.MustCompile(`\b(rk|k)\d{3}\w*`)
	w1LogNum  = regexp.MustCompile(`\d+(\.\d+)?(ns|µs|ms|s|m|h|B|KB|MB)?`)
	w1LogVerb = regexp.MustCompile(`%[-+# 0-9.]*[a-zA-Z]`)
)

// w1LogTemplate is a log call's template: its format string, unless that
// is mostly verbs ("%s", "%v: %s"), and then the message, made generic.
func w1LogTemplate(format string, args ...any) string {
	t := format
	if len(strings.TrimSpace(w1LogVerb.ReplaceAllString(format, ""))) < 8 {
		t = fmt.Sprintf(format, args...)
		t = w1LogFile.ReplaceAllString(t, "FILE")
		t = w1LogKey.ReplaceAllString(t, "KEY")
		t = w1LogNum.ReplaceAllString(t, "N")
	}
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i]
	}
	if len(t) > 100 {
		t = t[:100]
	}
	return t
}

func (s *w1Signals) logMark(level, format string, args ...any) {
	if s != nil {
		s.h.Sometimes("log: " + level + " " + w1LogTemplate(format, args...))
	}
}

func (s *w1Signals) backgroundError(err error) {
	if s != nil {
		s.diskErrs++
		s.h.Sometimes("background error: " + w1LogTemplate("%v", err))
	}
}
