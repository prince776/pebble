// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/prince776/go-dst-kit/dsttest"
)

// w1CheckNames are W1's checks (DST.md section 11), as dsttest names
// them: each is an Always invariant, so a failure carries its check's
// name and dsttest.Plants can tell which check caught a plant. C8 and C3
// each have a Final check as well (w1: w1FinalName).
var w1CheckNames = map[string]string{
	"C1":  "C1 acknowledged durable writes survive",
	"C2":  "C2 a recovered state is a prefix of the batches",
	"C3":  "C3 the database opens",
	"C4":  "C4 reads see a state that was visible",
	"C5":  "C5 iterators are ordered and within bounds",
	"C6":  "C6 a checkpoint opens and holds a prefix",
	"C7":  "C7 an ingest is visible once it returns",
	"C8":  "C8 a quiet run finishes",
	"C9":  "C9 Close stops Pebble's goroutines",
	"C10": "C10 CheckLevels and Pebble's assertions pass",
	"C11": "C11 Fatalf only at its stop sites",
	"C12": "C12 a failing background job backs off",
	"C13": "C13 Close closes Pebble's files",
	"C14": "C14 metrics agree with their definitions",
	"C15": "C15 corruption is never silent",
	"C16": "C16 a ratcheted format holds",
	"C17": "C17 a SingleDelete meets exactly one Set",
}

// w1Checks holds the first failure of each check in a run. The workload
// finds a failure where it happens (a recovery, a read, a Close) and
// records it here; the check's Always invariant reports it at the next
// step.
type w1Checks struct {
	failed map[string]error
	cor    *w1Corrupt // the run's silent corruptions: failures after one are judged by it
}

func newW1Checks(h *dsttest.Harness) *w1Checks {
	c := &w1Checks{failed: map[string]error{}}
	for id, name := range w1CheckNames {
		h.Always(name, func() error { return c.failed[id] })
	}
	return c
}

var checkLabel = regexp.MustCompile(`\b(C[0-9]+):`)

// failf records a failure for the check its message names ("C6: ..."
// anywhere in it, the first such label); a message naming none is a
// failure of no check (the workload met an error it can't judge), failed
// at once.
func (c *w1Checks) failf(h *dsttest.Harness, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	id := ""
	if m := checkLabel.FindStringSubmatch(msg); m != nil {
		if _, ok := w1CheckNames[m[1]]; ok {
			id = m[1]
		}
	}
	if to, skip := c.cor.judge(id, msg); skip {
		return
	} else if to != id {
		msg = fmt.Sprintf("%s: after a silent corruption (%s), %s", to, c.cor.describe(), msg)
		id = to
	}
	if id != "" {
		if c.failed[id] == nil {
			c.failed[id] = errors.New(msg)
		}
		return
	}
	h.Fail(errors.New(msg))
}

// w1FinalName is the name of check id's Final part (C8: the quiet run
// finished by the end; C3: the database recovered after the final power
// loss).
func w1FinalName(id string) string { return w1CheckNames[id] + ", at the end" }

// w1Check returns the names a plant caught by check id may fail with.
func w1Check(ids ...string) []string {
	var names []string
	for _, id := range ids {
		names = append(names, w1CheckNames[id])
		if id == "C3" || id == "C8" {
			names = append(names, w1FinalName(id))
		}
	}
	return names
}
