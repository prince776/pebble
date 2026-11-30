// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/internal/base"
	"github.com/cockroachdb/pebble/record"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// C15, corruption is never silent (DST.md 15.3). TestDSTW1Corrupt runs W1
// with go-dst-kit's silent corruption (disk.corrupt): now and then a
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
// Without disk.corrupt nothing is corrupted, and W1 is unchanged.

// TestDSTW1Corrupt is W1 with silent corruption (C15's sweep).
func TestDSTW1Corrupt(t *testing.T) {
	f := w1Faults
	f = f.Enable("disk.corrupt")
	dsttest.Run(t, dsttest.Options{Seeds: 50, Faults: f, FaultPhase: 3 * time.Second, RecoveryPhase: w1Recovery}, w1)
}

// w1Corrupt is what a run's silent corruptions did (Harness.OnCorrupt).
// Its methods take a nil receiver: a run without corruption.
type w1Corrupt struct {
	h        *dsttest.Harness
	files    []string           // the corrupted files, in order
	oldWAL   bool               // a WAL written without sync chunks was corrupted
	format   FormatMajorVersion // the DB's format, as of its last Open or ratchet
	syncWALs map[string]bool    // the WALs (by file name) written with sync chunks
	detected string             // what Pebble said when it first reported a corruption
	kinds    map[string]int     // the corrupted files by kind (w1CorruptKind)
	misread  string             // the first time a reader took a corruption for a torn tail
	excused  string             // the loss, allowed (silentAllowed), that ended the run's checks
}

// over says whether the run's checks have ended: Pebble reported a
// corruption, or an allowed silent loss left the model wrong. Either way the
// run stops, and its final checks (C8, C3) don't apply.
func (k *w1Corrupt) over() bool { return k != nil && (k.detected != "" || k.excused != "") }

// w1CorruptKind is a corrupted file's kind: what may lose data silently.
func w1CorruptKind(file string) string {
	switch b := path.Base(file); {
	case strings.HasSuffix(b, ".log"):
		return "wal"
	case strings.HasPrefix(b, "MANIFEST-"):
		return "manifest"
	case strings.HasPrefix(b, "OPTIONS-"), strings.HasPrefix(b, "marker."), strings.HasSuffix(b, ".dbtmp"),
		b == "failover_source": // a WAL directory's identifier, no data
		return "meta"
	default:
		return "data" // sstables, blob files, catalogs, identifiers: checksummed or checked
	}
}

// Torn-tail reports from Pebble's readers (record.DSTOnTornTail,
// DSTOnManifestTail) reach the run whose World the reader runs in.
var w1Torn = struct {
	sync.Mutex
	runs map[*dst.World]*w1Corrupt
}{runs: map[*dst.World]*w1Corrupt{}}

func init() {
	record.DSTOnTornTail = func(_ uint32, invalid, maxSynced uint64) {
		if k := w1TornRun(); k.happened() { // a torn tail without a corruption is a crash's
			if invalid != math.MaxUint64 && maxSynced > invalid {
				k.misreadf("a WAL reader took the invalid chunk at %d for a torn tail, but a later chunk records %d synced", invalid, maxSynced)
			} else {
				k.h.Sometimes("a WAL corruption nothing after it vouched for, read as a torn tail")
			}
		}
	}
	DSTOnManifestTail = func(laterValid bool) {
		if k := w1TornRun(); k.happened() {
			if laterValid {
				k.misreadf("MANIFEST replay stopped at an invalid record with an intact one after it")
			} else {
				k.h.Sometimes("a MANIFEST's torn or corrupt last record, read as its end")
			}
		}
	}
}

func w1TornRun() *w1Corrupt {
	w1Torn.Lock()
	defer w1Torn.Unlock()
	return w1Torn.runs[dst.Current()]
}

// register routes the torn-tail reports of the machine whose World w is to
// k, until the run ends (unregister).
func (k *w1Corrupt) register(w *dst.World) {
	w1Torn.Lock()
	w1Torn.runs[w] = k
	w1Torn.Unlock()
}

func (k *w1Corrupt) unregister(w *dst.World) {
	w1Torn.Lock()
	delete(w1Torn.runs, w)
	w1Torn.Unlock()
}

func (k *w1Corrupt) misreadf(format string, args ...any) {
	if k.misread == "" && k.happened() {
		k.misread = fmt.Sprintf(format, args...)
	}
}

// silentAllowed says whether the run's corruptions may lose data silently:
// each hit a WAL or a MANIFEST (or metadata that holds no data), and no
// reader read one as a torn tail that a later record proved synced. A
// corruption a reader can't tell from a torn tail is a loss by design:
// the last synced records of a WAL, which no later chunk vouches for (a
// checkpoint's WAL copies have none at all: wal.Copy syncs once, at
// Close), a WAL without sync chunks, a MANIFEST's last record.
func (k *w1Corrupt) silentAllowed() bool {
	if k.misread != "" || k.kinds["data"] > 0 {
		return false
	}
	return k.kinds["wal"]+k.kinds["manifest"] > 0
}

func (k *w1Corrupt) happened() bool { return k != nil && len(k.files) > 0 }

// corrupted records a corruption (OnCorrupt).
func (k *w1Corrupt) corrupted(c dsttest.Corruption) {
	what := fmt.Sprintf("%s (%s at %d)", c.File, c.Kind, c.Off)
	if c.Kind == "misdirected write" {
		what = fmt.Sprintf("%s (%s at %d, from %d)", c.File, c.Kind, c.Off, c.From)
	}
	k.files = append(k.files, what)
	if strings.HasSuffix(c.File, ".log") && !k.syncWALs[path.Base(c.File)] {
		// Without WAL sync chunks, a WAL reader can't tell a corrupt
		// record from a torn tail: it stops there, silently. A WAL created
		// before the format reached FormatWALSyncChunks has none: a new
		// DB's first WAL, and the live WAL at a ratchet (F28, upstream
		// #6268, known, no fix: allowed here). Durable
		// writes after it may be lost (C1, or C6 for a checkpoint's copy);
		// what it recovers is still a prefix (C2). A checkpoint's WAL is a
		// copy of the DB's, under the same name.
		k.oldWAL = true
		k.h.Sometimes("a WAL corrupted without sync chunks")
	}
	if k.kinds == nil {
		k.kinds = map[string]int{}
	}
	k.kinds[w1CorruptKind(c.File)]++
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

// walCreated records a WAL Pebble created (w1Events.walCreated). Its
// writer picks the wire format once, at creation, from the DB's format then:
// a WAL created during Open has the format from before Open's ratchet, the
// last one W1 saw; after Open, Open's (F28: so a new DB's first WAL has no
// sync chunks, whatever format it opens at).
func (k *w1Corrupt) walCreated(p string) {
	if k.syncWALs == nil {
		k.syncWALs = map[string]bool{}
	}
	k.syncWALs[path.Base(p)] = k.format >= FormatWALSyncChunks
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
	if k.over() {
		return "", true // the run is known corrupt; nothing after is judged
	}
	// Pebble said so: an Open, read or checkpoint that failed with a
	// corruption error, or Pebble's own message for one.
	if w1CorruptText.MatchString(msg) && (id == "" || w1DataChecks[id] || id == "C3" || id == "C10" || id == "C11") {
		k.detect(msg)
		return "", true
	}
	// An Open that fails is never silent, whatever it says: a flipped WAL
	// secondary identifier is "wrong disk may be mounted", a misdirected
	// MANIFEST page can name a table that's gone.
	if id == "C3" || (id == "C6" && strings.Contains(msg, "doesn't open")) {
		k.detect(msg)
		k.h.Sometimes("Open failed after a corruption")
		return "", true
	}
	if (id == "C1" || id == "C6") && k.silentAllowed() {
		if k.oldWAL {
			k.h.Sometimes("durable writes lost to a WAL corruption without sync chunks (allowed)")
		}
		k.h.Sometimes("durable writes lost to a corruption no reader can tell from a torn tail (allowed)")
		k.excused = msg // the model no longer holds: the run stops here
		k.h.Logf("C15: allowed silent loss after %s: %s", k.describe(), msg)
		return "", true
	}
	if w1DataChecks[id] {
		return "C15", false
	}
	return id, false
}

// describe lists the corruptions, for a C15 failure.
func (k *w1Corrupt) describe() string {
	d := strings.Join(k.files, "; ")
	if k.misread != "" {
		d += "; " + k.misread
	}
	return d
}
