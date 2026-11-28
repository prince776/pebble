// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/internal/base"
	"github.com/prince776/go-dst-kit/dsttest"
)

// C15, corruption is never silent (DST.md 15.3). TestDSTW1Corrupt runs W1
// with go-dst-kit's silent corruption (Faults.Corrupt): now and then a
// byte of a file flips, or a page of it holds another page's content, in
// reads and on disk alike, with no error. Pebble checksums its WALs,
// MANIFESTs, sstables and blob files, so a corruption must be reported
// (an error, a failed Open, a stop) or be harmless. It must never pass as
// good data.
//
// Once a corruption has happened (w1Corrupt), W1 judges failures this way:
//   - Pebble reports it: an error that says so, from Open, a read, a
//     checkpoint, a background job. From then on the run checks nothing
//     more ("detected"): the data is known bad and was not served as good.
//   - A data check fails with no such error (C1, C2, C4, C5, C6, C7, C16,
//     C17): the corrupted data passed as good. That is C15, unless the
//     corruption is one Pebble is allowed not to see (w1Corrupt.allowed).
//   - The other checks (liveness, resources, metrics) keep their names.
//
// Without Faults.Corrupt nothing is corrupted, and W1 is unchanged.

// TestDSTW1Corrupt is W1 with silent corruption (C15's sweep).
func TestDSTW1Corrupt(t *testing.T) {
	f := w1Faults
	f.Corrupt = true
	dsttest.Run(t, dsttest.Options{Seeds: 50, Faults: f, FaultPhase: 3 * time.Second, RecoveryPhase: w1Recovery}, w1)
}

// w1Corrupt is what a run's silent corruptions did (Harness.OnCorrupt).
// Its methods take a nil receiver: a run without corruption.
type w1Corrupt struct {
	h        *dsttest.Harness
	files    []string           // the corrupted files, in order
	oldWAL   bool               // a WAL was corrupted while the format had no sync chunks
	format   FormatMajorVersion // the DB's format, as of its last Open or ratchet
	detected string             // what Pebble said when it first reported a corruption
}

func (k *w1Corrupt) happened() bool { return k != nil && len(k.files) > 0 }

// corrupted records a corruption (OnCorrupt).
func (k *w1Corrupt) corrupted(c dsttest.Corruption) {
	k.files = append(k.files, fmt.Sprintf("%s (%s at %d)", c.File, c.Kind, c.Off))
	if strings.HasSuffix(c.File, ".log") && k.format < FormatWALSyncChunks {
		// Before WAL sync chunks, a WAL reader can't tell a corrupt
		// record from a torn tail: it stops there, silently. Durable
		// writes after it may be lost (C1); what it recovers is still a
		// prefix (C2).
		k.oldWAL = true
		k.h.Sometimes("a WAL corrupted without sync chunks")
	}
	k.h.Sometimes("a silent corruption")
	switch path.Ext(c.File) {
	case ".log":
		k.h.Sometimes("a WAL corrupted")
	case ".sst":
		k.h.Sometimes("an sstable corrupted")
	case ".blob":
		k.h.Sometimes("a blob file corrupted")
	default:
		if strings.Contains(c.File, "MANIFEST") {
			k.h.Sometimes("a MANIFEST corrupted")
		}
	}
}

// w1CorruptText is how Pebble says data is corrupt, where an error lost
// base.ErrCorruption's mark on the way (a wrapped string).
var w1CorruptText = regexp.MustCompile(`(?i)corrupt|checksum|invalid chunk|pebble/record|bad magic|unknown record|invalid (batch|table|block|manifest)`)

// reported says whether err reports a corruption, after one happened: then
// W1 tolerates it like a disk error, and the run is detected.
func (k *w1Corrupt) reported(err error) bool {
	if !k.happened() || err == nil {
		return false
	}
	if !base.IsCorruptionError(err) && !w1CorruptText.MatchString(err.Error()) {
		return false
	}
	k.detect(err.Error())
	return true
}

func (k *w1Corrupt) detect(what string) {
	if k.detected == "" {
		k.detected = what
		k.h.Sometimes("Pebble reported a corruption")
	}
}

// diskErr is diskErr, and after a corruption also an error reporting it.
func (k *w1Corrupt) diskErr(err error) bool { return diskErr(err) || k.reported(err) }

// w1DataChecks are the checks a corrupted value passing as good fails.
var w1DataChecks = map[string]bool{"C1": true, "C2": true, "C4": true, "C5": true, "C6": true, "C7": true, "C16": true, "C17": true}

// judge maps a failure of check id (or "" for none) after a corruption to
// what it is: skip it (Pebble reported the corruption, or the corruption is
// allowed to be silent), or record it as check to (C15 for a data check).
func (k *w1Corrupt) judge(id, msg string) (to string, skip bool) {
	if !k.happened() {
		return id, false
	}
	if k.detected != "" {
		return "", true // the run is known corrupt; nothing after is judged
	}
	// Pebble said so: an Open, read or checkpoint that failed with a
	// corruption error, or Pebble's own message for one.
	if w1CorruptText.MatchString(msg) && (id == "" || w1DataChecks[id] || id == "C3" || id == "C10" || id == "C11") {
		k.detect(msg)
		return "", true
	}
	if id == "C1" && k.oldWAL {
		k.h.Sometimes("durable writes lost to a WAL corruption without sync chunks (allowed)")
		return "", true
	}
	if w1DataChecks[id] {
		return "C15", false
	}
	return id, false
}

// describe lists the corruptions, for a C15 failure.
func (k *w1Corrupt) describe() string { return strings.Join(k.files, "; ") }
