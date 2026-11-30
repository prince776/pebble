// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/internal/base"
	"github.com/cockroachdb/pebble/internal/dstcrdb"
	"github.com/cockroachdb/pebble/objstorage"
	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/objstorage/remote"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/sstable/tablefilters/bloom"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/wal"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/faults"
)

// W1, the contract workload (DST.md section 4). One simulated machine runs
// Pebble; the model lives outside it, in the test. Writers commit batches
// concurrently; every write goes through a batch, so the model knows each
// one's sequence number (Batch.SeqNum, read white-box), and a batch a
// crash interrupted is judged by the sequence number it had been given,
// or by having none. The checks:
//
//   - C1: what was acknowledged durable survives every crash: a Sync
//     commit, a SyncWait, a Flush (everything visible when it started).
//   - C2: the recovered state is the model after exactly the batches with
//     sequence numbers below some S at least the durable floor: whole
//     batches, no gaps.
//   - C3: Open succeeds after every crash (retrying while the disk is
//     full or failing during the fault phase), without panicking.
//   - C4: reads equal the model: through a snapshot or an iterator exactly
//     at its sequence number; a plain Get at some sequence number between
//     the visible one when it started and when it ended.
//   - C5: iterators are ordered, within their bounds, and Prev after Next
//     returns where it came from.
//   - C8: once faults stop, writes, a flush and a manual compaction finish
//     within a bound, and Close returns.
//   - C10: Pebble's own assertions (this runs with the invariants tag) and
//     CheckLevels after every Open.
//   - C11: a Fatalf is a fail-stop only on an injected disk error in the
//     WAL or MANIFEST write path; any other fails the seed. So is
//     atomicfs.Marker's panic when a directory fsync fails (Pebble's
//     "fsync errors are unrecoverable" stance): the machine restarts, and
//     the checks after a crash then judge what the stop left.
//
// C6 (checkpoints), C7 (ingest) and C9 (leaked goroutines) come with the
// next part of the workload.

// w1cfg is a seed's configuration, drawn from the seed.
type w1cfg struct {
	keys        int
	writers     int
	readers     int
	maxBatch    int
	memtable    uint64
	l0Compact   int
	lbase       int64
	targetFile  int64
	cacheSize   int64
	compactions int
	bytesPerSync,
	walBytesPerSync int
	format    FormatMajorVersion
	largeVals float64 // share of values of 4-32KB
	syncShare float64 // share of batches committed with Sync
	waitShare float64 // share of synced batches committed with ApplyNoSyncWait+SyncWait
	// ingestBand is the number of top keys only ingests write (0: none):
	// ingests there overlap no memtable, so they go into the LSM at once,
	// above any unflushed batch (the way CockroachDB ingests into spans it
	// isn't writing to). Without it nearly every W1 ingest overlaps a
	// memtable and becomes a flushable ingest.
	ingestBand int

	// powerLoss, if not 0, is the mean time from a boot to a power loss
	// W1 causes itself (in the fault phase): with the swarm's crashes,
	// often kills that keep the page cache, too few crashes lost unsynced
	// writes for torn writes and holes to reach most seeds.
	powerLoss time.Duration
	// walLayout puts the WAL on a second disk, mounted at "wal" (Mount):
	// walNone, walOwnDisk (WALDir there) or walFailover (the failover
	// secondary there, the primary in the data directory), with failover's
	// thresholds scaled to the fault phase.
	walLayout int
	failover  wal.FailoverOptions
	// crdbKeys runs on CockroachDB's comparer and key schema
	// (cockroachkvs, via its mirror internal/dstcrdb): key k is version k%4 of roach key "r<k/4>", the bare
	// key first, then three MVCC timestamps, newest first (w1Model.key).
	crdbKeys bool
	// bloom puts a bloom filter (10 bits a key) on every level's tables,
	// for Get and SeekPrefixGE.
	bloom bool
	// sdBand is the number of bottom keys written only by SingleDelete's
	// discipline (0: none): writer 0 alone writes them, a Set when the key
	// is absent and a SingleDelete when it is present, so each SingleDelete
	// meets exactly one Set (its contract). Nothing else writes them.
	sdBand int
	// merges makes a share of the writers' sets Merges, under a merger
	// whose result is the newest operand (w1Merger): the model reads a
	// Merge as a Set, and Pebble's merging must still pick the newest.
	merges bool
	// rangeKeys has writers write range keys (RangeKeySet, Unset, Delete)
	// and readers check them, masking too under crdbKeys (w1Model's
	// range-key slots).
	rangeKeys bool

	chk *w1Checks  // the run's named checks (set by w1, not drawn)
	cor *w1Corrupt // the run's silent corruptions (set by w1, not drawn)
	sig *w1Signals // guided exploration's signals (set by w1, not drawn)
	// ext is the run's external object store (set by w1, not drawn): in
	// memory, outside the simulated disks, so it outlives every crash, as
	// an object store would. External ingests write their files there.
	ext remote.Storage
}

func drawW1(seed uint64) w1cfg {
	r := rand.New(rand.NewPCG(seed, 0x9ebb1e))
	c := w1cfg{
		keys:        16 + r.IntN(113),
		writers:     1 + r.IntN(3),
		readers:     r.IntN(4),
		maxBatch:    []int{1, 4, 20}[r.IntN(3)],
		memtable:    uint64(64+r.IntN(960)) << 10,
		l0Compact:   2 + r.IntN(3),
		lbase:       int64(64+r.IntN(960)) << 10,
		targetFile:  int64(16+r.IntN(240)) << 10,
		cacheSize:   int64(64+r.IntN(960)) << 10,
		compactions: 1 + r.IntN(4),
		format:      FormatMinSupported + FormatMajorVersion(r.IntN(int(FormatNewest-FormatMinSupported)+1)),
		largeVals:   []float64{0, 0.05, 0.2}[r.IntN(3)],
		syncShare:   []float64{0, 0.2, 0.7}[r.IntN(3)],
		waitShare:   []float64{0, 0.5}[r.IntN(2)],
	}
	if r.IntN(2) == 0 {
		c.bytesPerSync = (16 + r.IntN(512)) << 10
	}
	if r.IntN(2) == 0 {
		c.walBytesPerSync = (16 + r.IntN(512)) << 10
	}
	// Drawn after everything above, so each seed keeps its earlier draws.
	if r.IntN(2) == 0 {
		c.ingestBand = max(4, c.keys/4)
	}
	if r.IntN(4) != 0 {
		c.powerLoss = time.Duration(50+r.IntN(350)) * time.Millisecond
	}
	c.walLayout = []int{walNone, walNone, walOwnDisk, walFailover}[r.IntN(4)]
	c.bloom = r.IntN(2) == 0
	if r.IntN(2) == 0 {
		c.sdBand = max(4, c.keys/8) &^ 3 // whole roach keys under crdbKeys
	}
	c.merges = r.IntN(2) == 0
	if c.crdbKeys = r.IntN(3) == 0; c.crdbKeys {
		c.keys &^= 3 // whole roach keys, so a bound at a multiple of 4 is a bare key
		if c.ingestBand > 0 {
			c.ingestBand = max(4, c.keys/4) &^ 3
		}
	}
	c.rangeKeys = r.IntN(2) == 0
	if c.walLayout == walFailover {
		unhealthy := []time.Duration{20, 50, 100, 200}[r.IntN(4)] * time.Millisecond
		c.failover = wal.FailoverOptions{
			PrimaryDirProbeInterval:            time.Duration(20+r.IntN(180)) * time.Millisecond,
			HealthyProbeLatencyThreshold:       []time.Duration{5, 25}[r.IntN(2)] * time.Millisecond,
			HealthyInterval:                    time.Duration(200+r.IntN(1800)) * time.Millisecond,
			UnhealthySamplingInterval:          time.Duration(5+r.IntN(45)) * time.Millisecond,
			UnhealthyOperationLatencyThreshold: func() (time.Duration, bool) { return unhealthy, true },
			ElevatedWriteStallThresholdLag:     time.Second,
		}
	}
	// Drawn last (targeted, DST.md §31), so each seed keeps its earlier draws.
	if c.crdbKeys && c.format >= FormatColumnarBlocks && r.IntN(2) == 0 { // fde0deb1's: row blocks
		c.format = FormatMinSupported + FormatMajorVersion(r.IntN(int(FormatColumnarBlocks-FormatMinSupported)))
	}
	return c
}

const (
	walNone = iota
	walOwnDisk
	walFailover
)

// The WAL's directories on the second disk (w1cfg.walLayout).
const (
	w1WALDir       = "wal/primary"
	w1WALSecondary = "wal/secondary"
)

func (c w1cfg) String() string {
	return fmt.Sprintf("keys=%d writers=%d readers=%d maxBatch=%d memtable=%dKB l0=%d lbase=%dKB target=%dKB cache=%dKB compactions=%d bytesPerSync=%d walBytesPerSync=%d format=%s large=%.2f sync=%.1f wait=%.1f band=%d powerloss=%v wal=%s crdb=%v",
		c.keys, c.writers, c.readers, c.maxBatch, c.memtable>>10, c.l0Compact, c.lbase>>10, c.targetFile>>10, c.cacheSize>>10,
		c.compactions, c.bytesPerSync, c.walBytesPerSync, c.format, c.largeVals, c.syncShare, c.waitShare, c.ingestBand, c.powerLoss, []string{"data dir", "own disk", "failover"}[c.walLayout], c.crdbKeys)
}

func (c w1cfg) options(w *dst.World, h *dsttest.Harness, mach *dsttest.Machine, el *EventListener) *Options {
	o := &Options{
		World:                       w,
		FS:                          vfs.NewDSTFS(w.FS()),
		FormatMajorVersion:          c.format,
		MemTableSize:                c.memtable,
		MemTableStopWritesThreshold: 4,
		L0CompactionThreshold:       c.l0Compact,
		L0StopWritesThreshold:       64,
		LBaseMaxBytes:               c.lbase,
		CacheSize:                   c.cacheSize,
		BytesPerSync:                c.bytesPerSync,
		WALBytesPerSync:             c.walBytesPerSync,
		Logger:                      &w1Logger{h: h, mach: mach, chk: c.chk, sig: c.sig},
		EventListener:               el,
	}
	o.CompactionConcurrencyRange = func() (int, int) { return 1, c.compactions }
	o.Merger = w1Merger
	if c.ext != nil {
		o.Experimental.RemoteStorage = remote.MakeSimpleFactory(map[remote.Locator]remote.Storage{w1ExtLocator: c.ext})
	}
	if c.bloom {
		for i := range o.Levels {
			o.Levels[i].TableFilterPolicy = func() TableFilterPolicy { return bloom.FilterPolicy(10) }
		}
	}
	if c.crdbKeys {
		o.Comparer = &dstcrdb.Comparer
		o.KeySchema = dstcrdb.KeySchema.Name
		o.KeySchemas = sstable.MakeKeySchemas(&dstcrdb.KeySchema)
	}
	switch c.walLayout {
	case walOwnDisk:
		o.WALDir = w1WALDir
	case walFailover:
		o.WALFailover = &WALFailoverOptions{Secondary: wal.Dir{FS: o.FS, Dirname: w1WALSecondary}, FailoverOptions: c.failover}
	}
	for i := range o.TargetFileSizes {
		o.TargetFileSizes[i] = c.targetFile << i
	}
	return o
}

// ---- Fatalf: fail-stop only on a disk error in the WAL or MANIFEST ----

// w1Fatal is a Fatalf's message, as failStop judges it.
type w1Fatal struct{ msg string }

func (f w1Fatal) String() string { return "pebble Fatalf: " + f.msg }

// w1Logger is Pebble's logger in the simulation. Its Fatalf is os.Exit's:
// the process stops where it is, running no deferred function (a panic
// would unwind through code that never expects to be unwound, as
// rotateWAL's caller's deferred Unlock of the mutex rotateWAL released).
type w1Logger struct {
	h    *dsttest.Harness
	mach *dsttest.Machine
	chk  *w1Checks
	sig  *w1Signals // log templates as markers (nil: none)
}

func (l *w1Logger) Infof(format string, args ...any) {
	l.sig.logMark("INFO", format, args...)
	l.h.Logf("pebble: "+format, args...)
}
func (l *w1Logger) Errorf(format string, args ...any) {
	l.sig.logMark("ERROR", format, args...)
	l.h.Logf("pebble error: "+format, args...)
}
func (l *w1Logger) Fatalf(format string, args ...any) {
	chk := l.chk
	msg := fmt.Sprintf(format, args...)
	if failStop(w1Fatal{msg}) {
		// Pebble stops on purpose; a supervisor restarts it.
		l.h.Logf("Fatalf stopped the process: %s", msg)
		l.h.Sometimes("fail-stop on a disk error")
		mach := l.mach
		l.h.Go(func(w *dst.World) {
			w.Sleep(200 * time.Millisecond)
			mach.Restart()
		})
	} else {
		chk.failf(l.h, "C11: a Fatalf that is no fail-stop on a disk error: %s", msg)
	}
	l.mach.Kill() // the calling goroutine stops here
}

// fatalSites are the Fatalfs of the WAL and MANIFEST write paths, where
// Pebble stops on purpose because it can't continue safely after a disk
// error (C11).
var fatalSites = []string{
	"pebble: fatal commit error",
	"pebble: error creating new WAL",
	"pebble: error closing WAL",
	"MANIFEST flush failed",
	"MANIFEST sync failed",
	"MANIFEST set current failed",
	// F21's candidate fix: a failover WAL whose writer failed and that
	// doesn't, or can't, switch.
	"pebble: WAL ",
}

// failStop reports whether a panic is Pebble stopping on purpose, caused
// by an injected disk error: a Fatalf at one of fatalSites, or the
// version-set update's (whose message is the error itself, so it must
// name a MANIFEST), commitWrite's panic with a WAL write's error, or a
// flushable ingest's Fatalf with one.
func failStop(v any) bool {
	if err, ok := v.(error); ok && diskErr(err) && markerPanic(err) {
		return true
	}
	if err, ok := v.(error); ok {
		// commitWrite panics with the WAL's write error itself: the same
		// stop as the fatal commit error, so the same rule.
		msg := err.Error()
		return diskErr(err) && (strings.Contains(msg, ".log") || strings.Contains(msg, "MANIFEST-"))
	}
	f, ok := v.(w1Fatal)
	if !ok || !diskErrText(f.msg) {
		return false
	}
	for _, s := range fatalSites {
		if strings.HasPrefix(f.msg, s) {
			return true
		}
	}
	// A flushable ingest's WAL write (handleIngestAsFlushable) stops with
	// the WAL's error itself, like commitWrite.
	return strings.Contains(f.msg, "MANIFEST-") || walErrText(f.msg)
}

// markerPanic reports whether err is atomicfs.Marker's panic on a failed
// directory fsync (Move's, and SyncDir's under the F13 fixes): its stack,
// recorded by errors.WithStack, runs through the Marker.
func markerPanic(err error) bool {
	return strings.Contains(fmt.Sprintf("%+v", err), "atomicfs.(*Marker)")
}

// walErrText reports whether s is an operation on a WAL file failing.
func walErrText(s string) bool {
	return regexp.MustCompile(`^[a-z]+ \S*/[0-9]+\.log: `).MatchString(s)
}

func diskErrText(s string) bool {
	return strings.Contains(s, syscall.EIO.Error()) || strings.Contains(s, syscall.ENOSPC.Error())
}

func diskErr(err error) bool {
	return err != nil && (errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENOSPC) || diskErrText(err.Error()))
}

// ---- keys and values ----

// w1Key is key i in W1's own key format ("k%03d").
func w1Key(i int) []byte { return []byte(fmt.Sprintf("k%03d", i)) }

// w1CRDBKey is key i in cockroachkvs's format (w1cfg.crdbKeys): version
// i%4 of roach key "r%03d" (i/4). Version 0 is the bare key; 1 to 3 are
// MVCC timestamps in descending order (3.0, 2.5, 2.0: a logical part
// too), as CockroachDB's comparer orders them, so keys sort by i.
func w1CRDBKey(i int) []byte {
	roach := []byte(fmt.Sprintf("r%03d", i/4))
	switch i % 4 {
	case 0:
		return dstcrdb.EncodeKey(nil, roach, nil)
	case 1:
		return dstcrdb.EncodeMVCCKey(nil, roach, 3, 0)
	case 2:
		return dstcrdb.EncodeMVCCKey(nil, roach, 2, 5)
	default:
		return dstcrdb.EncodeMVCCKey(nil, roach, 2, 0)
	}
}

// key is key i in the run's key format (0 to cfg.keys: the last is the
// upper bound of everything).
func (m *w1Model) key(i int) []byte { return m.keyBytes[i] }

// prefix is the range of keys sharing key k's prefix (the comparer's
// Split): the key alone, or, for cockroachkvs keys, its roach key's four
// versions.
func (m *w1Model) prefix(k int) (int, int) {
	if m.cfg.crdbKeys {
		return k &^ 3, k&^3 + 4
	}
	return k, k + 1
}

// keyIndex is the index of key, if it is one of the run's keys below
// cfg.keys.
func (m *w1Model) keyIndex(key []byte) (int, bool) {
	k, ok := m.keyIdx[string(key)]
	return k, ok && k < m.cfg.keys
}

// A value names its key and write ("kKKK/ID/" then filler from the ID),
// so a read identifies the write it came from, byte for byte.
func w1Value(key int, id uint32, size int) []byte {
	b := []byte(fmt.Sprintf("k%03d/%d/", key, id))
	for i := len(b); i < size; i++ {
		b = append(b, byte(id*31+uint32(i)*7))
	}
	return b
}

// ---- the model ----

type w1Op struct {
	// 's' set, 'm' merge, 'd' delete, 'x' single delete, 'r' delete range
	// [key, end); on range-key slots (w1Model.slot): 'R' set to id (0: an
	// unset) every stride-th slot in [key, end), 'D' clear [key, end).
	kind   byte
	key    int
	end    int
	stride int
	id     uint32
	nbytes int
}

type w1Batch struct {
	name   string
	ops    []w1Op
	b      *Batch // until it is resolved: its header holds the sequence number
	seq    base.SeqNum
	acked  bool
	synced bool
	// ingest: an ingested sstable (C7), at one sequence number (two with
	// an excise). Its durability is the MANIFEST's, not the WAL's: an
	// acknowledged ingest survives on its own, and one in flight at a
	// crash may or may not.
	ingest bool
	excise bool
}

// end is the first sequence number after b's.
func (b *w1Batch) end() base.SeqNum {
	switch {
	case b.ingest && b.excise:
		return b.seq + 2
	case b.ingest:
		return b.seq + 1
	}
	return b.seq + base.SeqNum(len(b.ops))
}

type w1Model struct {
	cor      *w1Corrupt     // the run's silent corruptions (w1cfg.cor)
	sig      *w1Signals     // guided exploration's signals (w1cfg.sig)
	keyBytes [][]byte       // key i (key)
	keyIdx   map[string]int // keyIndex
	// A state is a value id per key (0: absent), then, with range keys,
	// one per (unit, suffix) (slot): a range key's value there. A unit is
	// what range-key bounds can split: a key, or a roach key's four
	// versions under crdbKeys (bounds are bare keys there).
	units, nsfx, nslots int
	sfx                 [][]byte // the range-key suffixes, newest first
	sfxTS               []int    // their timestamps (wall*100+logical; crdbKeys)
	// sfxRowSpans are the key spans of external ingests with a synthetic
	// suffix into row blocks (fde0deb1's precondition; targeted, DST.md
	// §31), for the near-miss marker in checkIterIn.
	sfxRowSpans [][2]int
	// minFormat is the format every Open must find at least (C16): the
	// configured one, raised by each ratchet that returned; maxFormat
	// the highest one asked for.
	minFormat, maxFormat FormatMajorVersion
	// leftOpen are the files still open after a Close that failed (C13
	// doesn't apply to it): C13 for a later Close of the same boot leaves
	// them out. A boot clears it (a crash closes everything).
	leftOpen []string
	ckpts    int // checkpoints taken (they are named by it)
	extObjs  int // external objects written (they are named by it)
	excises  int // excises tried (w1Masks' F8b needs one)
	cfg      w1cfg
	sizes    map[uint32]int // value id -> size
	keyOf    map[uint32]int
	nextID   uint32
	batches  []*w1Batch
	// durable: every batch with a sequence number below it must survive
	// any crash.
	durable base.SeqNum
}

func newW1Model(c w1cfg) *w1Model {
	m := &w1Model{cfg: c, sizes: map[uint32]int{}, keyOf: map[uint32]int{}, nextID: 1, minFormat: c.format, maxFormat: c.format,
		keyIdx: map[string]int{}}
	for i := range c.keys + 1 {
		k := w1Key(i)
		if c.crdbKeys {
			k = w1CRDBKey(i)
		}
		m.keyBytes = append(m.keyBytes, k)
		m.keyIdx[string(k)] = i
	}
	m.units, m.nslots = c.keys, c.keys
	switch {
	case c.rangeKeys && c.crdbKeys:
		// Between the points' timestamps (3.0, 2.5, 2.0), so a mask
		// hides some versions and not others.
		m.units = c.keys / 4
		m.sfxTS = []int{400, 201, 100}
		for _, ts := range m.sfxTS {
			m.sfx = append(m.sfx, dstcrdb.NewTimestampSuffix(uint64(ts/100), uint32(ts%100)))
		}
	case c.rangeKeys:
		m.sfx = [][]byte{nil} // the default comparer has no suffixes
	}
	m.nsfx = len(m.sfx)
	m.nslots = c.keys + m.units*m.nsfx
	return m
}

// unitKey is unit u's first key (u = units: the upper bound of all).
func (m *w1Model) unitKey(u int) int {
	if m.cfg.crdbKeys {
		return 4 * u
	}
	return u
}

func (m *w1Model) unitOf(k int) int {
	if m.cfg.crdbKeys {
		return k / 4
	}
	return k
}

// slot is the state's index of the range key at unit u, suffix s.
func (m *w1Model) slot(u, s int) int { return m.cfg.keys + u*m.nsfx + s }

func (m *w1Model) slotName(i int) string {
	if i < m.cfg.keys {
		return fmt.Sprintf("k%03d", i)
	}
	u, s := (i-m.cfg.keys)/m.nsfx, (i-m.cfg.keys)%m.nsfx
	return fmt.Sprintf("rk%03d@%d", m.unitKey(u), s)
}

// pointTS is versioned key k's timestamp (w1CRDBKey), 0 for a bare key.
func pointTS(k int) int { return []int{0, 300, 205, 200}[k%4] }

// checkFormat is C16: an open DB's format is at least every format a
// ratchet returned for (and the configured one, which Open ratchets to),
// and no more than the highest asked for.
func (m *w1Model) checkFormat(d *DB, when string) error {
	if f := d.FormatMajorVersion(); f < m.minFormat || f > m.maxFormat {
		return fmt.Errorf("C16: %s: format %s, want %s to %s (a ratchet that returned is durable)", when, f, m.minFormat, m.maxFormat)
	}
	return nil
}

func (m *w1Model) newValue(key, size int) uint32 {
	id := m.nextID
	m.nextID++
	m.sizes[id], m.keyOf[id] = size, key
	return id
}

func (m *w1Model) value(id uint32) []byte { return w1Value(m.keyOf[id], id, m.sizes[id]) }

// resolve reads the sequence number of every batch that has been given
// one: committed, in flight, or interrupted by a crash.
func (m *w1Model) resolve() {
	for _, b := range m.batches {
		if b.seq == 0 && b.b != nil {
			b.seq = batchSeq(b.b)
		}
	}
}

// batchSeq is the sequence number b was given (0: none yet). A large
// batch committed as a flushable keeps it there: Pebble drops its data.
func batchSeq(b *Batch) base.SeqNum {
	if b.flushable != nil {
		return b.flushable.seqNum
	}
	if len(b.data) == 0 {
		return 0
	}
	return b.SeqNum()
}

// sequenced returns the batches with sequence numbers, in order.
func (m *w1Model) sequenced() []*w1Batch {
	m.resolve()
	var out []*w1Batch
	for _, b := range m.batches {
		if b.seq != 0 {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

func apply(state []uint32, b *w1Batch) {
	for _, op := range b.ops {
		switch op.kind {
		case 's', 'm': // a Merge's result is its newest operand (w1Merger)
			state[op.key] = op.id
		case 'd', 'x': // 'x' a SingleDelete: it meets exactly one Set (sdBand)
			state[op.key] = 0
		case 'r', 'D':
			clear(state[op.key:op.end])
		case 'R':
			for i := op.key; i < op.end; i += op.stride {
				state[i] = op.id
			}
		}
	}
}

// stateAt is the state with exactly the batches below sequence number s.
func (m *w1Model) stateAt(s base.SeqNum) []uint32 {
	state := make([]uint32, m.nslots)
	for _, b := range m.sequenced() {
		if b.seq >= s {
			break
		}
		apply(state, b)
	}
	return state
}

// statesIn returns the states at every batch boundary in [lo, hi] (and at
// lo), each with the boundary it is at.
//
// An ingest in flight (sequenced, not acknowledged) may still fail, and a
// failed one leaves its sequence number a gap that later batches publish
// past: so the states without it are candidates too.
func (m *w1Model) statesIn(lo, hi base.SeqNum) (states [][]uint32, at []base.SeqNum) {
	seq := m.sequenced()
	states, at = statesOf(m.nslots, seq, lo, hi)
	if slices.ContainsFunc(seq, func(b *w1Batch) bool { return b.ingest && !b.acked }) {
		s2, a2 := statesOf(m.nslots, slices.DeleteFunc(slices.Clone(seq), func(b *w1Batch) bool { return b.ingest && !b.acked }), lo, hi)
		states, at = append(states, s2...), append(at, a2...)
	}
	return states, at
}

func statesOf(n int, seq []*w1Batch, lo, hi base.SeqNum) (states [][]uint32, at []base.SeqNum) {
	state := make([]uint32, n)
	i := 0
	for ; i < len(seq) && seq[i].seq < lo; i++ {
		apply(state, seq[i])
	}
	states, at = append(states, slices.Clone(state)), append(at, lo)
	for ; i < len(seq) && seq[i].seq < hi; i++ {
		apply(state, seq[i])
		states, at = append(states, slices.Clone(state)), append(at, seq[i].end())
	}
	return states, at
}

func (m *w1Model) describe(state []uint32) string {
	var parts []string
	for k, id := range state {
		if id != 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", m.slotName(k), id))
		}
	}
	return "{" + strings.Join(parts, " ") + "}"
}

// A w1Match is a way a recovered state is explained: the WAL's batches
// below s, the acknowledged ingests, and the one in flight if withLast.
type w1Match struct {
	s        base.SeqNum
	withLast bool
}

func w1Included(b *w1Batch, s base.SeqNum, withLast bool, inFlight *w1Batch) bool {
	if b.ingest {
		return b.acked || (b == inFlight && withLast)
	}
	return b.end() <= s
}

// w1Matches returns every way the batches seq (in sequence order) explain
// got, read at sequence number visible, by boundary; and the ingest in
// flight, if any.
func w1Matches(nslots int, seq []*w1Batch, got []uint32, visible base.SeqNum) (matches []w1Match, inFlight *w1Batch, err error) {
	// The recovered state must be the WAL's batches below some boundary,
	// with every acknowledged ingest, and perhaps the one in flight, each
	// at its own sequence number.
	for _, b := range seq {
		if b.ingest && !b.acked && b.seq < visible {
			inFlight = b
		}
	}
	for _, b := range seq {
		if b.ingest && b.acked && b.seq >= visible {
			return nil, nil, fmt.Errorf("C1: an acknowledged ingest (%s @%d) is above the recovered sequence number %d", b.name, b.seq, visible)
		}
	}
	include := func(b *w1Batch, s base.SeqNum, withLast bool) bool {
		return w1Included(b, s, withLast, inFlight)
	}
	// Incrementally: prefix holds what is included below the boundary;
	// the ingests above it go on top.
	for _, withLast := range []bool{false, true} {
		if withLast && inFlight == nil {
			continue
		}
		prefix := make([]uint32, nslots)
		try := func(s base.SeqNum, from int) {
			state := slices.Clone(prefix)
			for _, b := range seq[from:] {
				if b.seq < visible && b.ingest && include(b, s, withLast) {
					apply(state, b)
				}
			}
			if slices.Equal(state, got) {
				matches = append(matches, w1Match{s, withLast})
			}
		}
		try(0, 0)
		for i, b := range seq {
			if b.seq >= visible {
				break
			}
			if include(b, b.end(), withLast) {
				apply(prefix, b)
			}
			if !b.ingest {
				try(b.end(), i+1)
			}
		}
	}
	slices.SortStableFunc(matches, func(a, b w1Match) int { return cmp.Compare(a.s, b.s) })
	return matches, inFlight, nil
}

// recoverAt finds the prefix a recovered state is: the largest batch
// boundary S <= visible whose state matches (C2), which must be at least
// the durable floor (C1). It drops the batches at or after S, which the
// crash took, and every batch that never got a sequence number.
func (m *w1Model) recoverAt(got []uint32, visible base.SeqNum, kill bool) (base.SeqNum, error) {
	matches, inFlight, err := w1Matches(m.nslots, m.sequenced(), got, visible)
	if err != nil {
		return 0, err
	}
	include := func(b *w1Batch, s base.SeqNum, withLast bool) bool {
		return w1Included(b, s, withLast, inFlight)
	}
	if len(matches) == 0 {
		// Explained without the acknowledged ingests? Then they were lost.
		var noIngests []*w1Batch
		var lost []string
		for _, b := range m.sequenced() {
			if !b.ingest {
				noIngests = append(noIngests, b)
			} else if b.acked {
				lost = append(lost, fmt.Sprintf("%s @%d", b.name, b.seq))
			}
		}
		if ms, _, _ := w1Matches(m.nslots, noIngests, got, visible); len(ms) > 0 && len(lost) > 0 {
			return 0, fmt.Errorf("C1: the recovered state is the batches below %d without the acknowledged ingests (lost one of: %s)", ms[len(ms)-1].s, strings.Join(lost, ", "))
		}
		want := m.stateAt(m.durable)
		var diffs []string
		for k := range got {
			if got[k] != want[k] {
				diffs = append(diffs, fmt.Sprintf("%s: got %d, the durable floor's state has %d", m.slotName(k), got[k], want[k]))
			}
		}
		if len(diffs) > 8 {
			diffs = append(diffs[:8], fmt.Sprintf("and %d more", len(diffs)-8))
		}
		return 0, fmt.Errorf("C2: the recovered state is no prefix of the batches (whole batches by sequence number, no gaps): %s", strings.Join(diffs, "; "))
	}
	mt := matches[len(matches)-1]
	s := mt.s
	// The floor is a sequence number (a flush acknowledges everything
	// below the visible one), and Pebble's sequence numbers can run ahead
	// of its batches: a MANIFEST's LastSeqNum counts batches a later power
	// loss took. So S below the floor is a loss only if a batch sits
	// between them.
	if s < m.durable && m.anyBatchIn(s, m.durable) {
		return 0, fmt.Errorf("C1: the recovered state is the batches below %d, but everything below %d was acknowledged durable (%s)",
			s, m.durable, m.lostDurable(s))
	}
	var kept []*w1Batch
	for _, b := range m.batches {
		if b.seq != 0 && b.seq < visible && include(b, s, mt.withLast) {
			b.b = nil
			b.acked = b.acked || b.ingest // recovered: durable now
			kept = append(kept, b)
		}
	}
	m.batches = kept
	if !kill {
		m.durable = s // a power loss: what was recovered was on the platter
	}
	return s, nil
}

// anyBatchIn reports whether a sequenced batch starts in [lo, hi).
func (m *w1Model) anyBatchIn(lo, hi base.SeqNum) bool {
	return slices.ContainsFunc(m.sequenced(), func(b *w1Batch) bool { return b.seq >= lo && b.seq < hi })
}

func (m *w1Model) lostDurable(s base.SeqNum) string {
	var names []string
	for _, b := range m.sequenced() {
		if b.seq >= s && b.seq < m.durable {
			names = append(names, fmt.Sprintf("%s @%d (acked %v, synced %v)", b.name, b.seq, b.acked, b.synced))
		}
	}
	if len(names) > 5 {
		names = append(names[:5], fmt.Sprintf("and %d more", len(names)-5))
	}
	return "lost: " + strings.Join(names, ", ")
}

// whoWrote names the batch that wrote value id, for failure messages.
func (m *w1Model) whoWrote(id uint32) string {
	if id == 0 {
		return "absent"
	}
	for _, b := range m.batches {
		for _, op := range b.ops {
			if (op.kind == 's' || op.kind == 'm' || op.kind == 'R') && op.id == id {
				return fmt.Sprintf("%d was written by %s, seq %d, acked %v", id, b.name, b.seq, b.acked)
			}
		}
	}
	return fmt.Sprintf("%d was written by a batch the model dropped", id)
}

func (m *w1Model) markDurable(s base.SeqNum) {
	m.sig.durable()
	if s > m.durable {
		m.durable = s
	}
}

// decode identifies the write a value read for key came from.
func (m *w1Model) decode(key int, v []byte) (uint32, error) {
	parts := strings.SplitN(string(v[:min(len(v), 32)]), "/", 3)
	if len(parts) < 3 {
		return 0, fmt.Errorf("k%03d: garbage value (%d bytes): %q", key, len(v), v[:min(len(v), 32)])
	}
	id64, err := strconv.ParseUint(parts[1], 10, 32)
	id := uint32(id64)
	k, ok := m.keyOf[id]
	if err != nil || !ok || k != key || parts[0] != fmt.Sprintf("k%03d", key) {
		return 0, fmt.Errorf("k%03d: a value never written to it (%d bytes): %q", key, len(v), v[:min(len(v), 32)])
	}
	if !bytes.Equal(v, m.value(id)) {
		return 0, fmt.Errorf("k%03d: write %d's value is corrupt (%d bytes, want %d)", key, id, len(v), m.sizes[id])
	}
	return id, nil
}

// ---- reading the database ----

func visible(d *DB) base.SeqNum { return d.mu.versions.visibleSeqNum.Load() }

// readAll scans the whole keyspace with an iterator and returns the state
// it saw and the sequence number it read at.
func readAll(d *DB, m *w1Model) ([]uint32, base.SeqNum, error) {
	var opts *IterOptions
	if m.nsfx > 0 {
		opts = &IterOptions{KeyTypes: IterKeyTypePointsAndRanges}
	}
	it, err := d.NewIter(opts)
	if err != nil {
		return nil, 0, err
	}
	got := make([]uint32, m.nslots)
	prev := -1 // keys sort by index, in either key format
	for valid := it.First(); valid; valid = it.Next() {
		hasPoint, hasRange := it.HasPointAndRange()
		if hasRange && it.RangeKeyChanged() {
			rs, re, keys, err := m.rangeKey(it)
			if err != nil {
				it.Close()
				return nil, 0, err
			}
			if m.unitKey(m.unitOf(rs)) != rs || m.unitKey(m.unitOf(re)) != re {
				it.Close()
				return nil, 0, fmt.Errorf("C5: an unbounded scan's range key [%s, %s) is cut inside a roach key (no range key bound is there)", m.slotName(rs), m.slotName(re))
			}
			for u := m.unitOf(rs); u < m.unitOf(re); u++ {
				for _, rk := range keys {
					got[m.slot(u, rk[0])] = uint32(rk[1])
				}
			}
		}
		if !hasPoint {
			continue
		}
		k, ok := m.keyIndex(it.Key())
		if !ok {
			it.Close()
			return nil, 0, fmt.Errorf("C4: a key never written: %q", it.Key())
		}
		if k <= prev {
			it.Close()
			return nil, 0, fmt.Errorf("C5: scan out of order: %q then %q", m.key(prev), it.Key())
		}
		prev = k
		v, err := it.ValueAndErr()
		if err != nil {
			it.Close()
			return nil, 0, err
		}
		if got[k], err = m.decode(k, v); err != nil {
			it.Close()
			return nil, 0, fmt.Errorf("C4: %w", err)
		}
	}
	seq := it.seqNum
	if err := it.Close(); err != nil {
		return nil, 0, err
	}
	return got, seq, nil
}

// rangeKey reads the iterator's range key: its bounds (key indexes, at
// unit boundaries) and its keys (suffix index, value id), in suffix order.
func (m *w1Model) rangeKey(it *Iterator) (start, end int, keys [][2]int, err error) {
	s, e := it.RangeBounds()
	var ok1, ok2 bool
	start, ok1 = m.keyIdx[string(s)]
	end, ok2 = m.keyIdx[string(e)]
	if !ok1 || !ok2 || start >= end {
		return 0, 0, nil, fmt.Errorf("C4: a range key's bounds are no keys written: [%q, %q)", s, e)
	}
	for _, rk := range it.RangeKeys() {
		si := slices.IndexFunc(m.sfx, func(x []byte) bool { return bytes.Equal(x, rk.Suffix) })
		if si < 0 {
			return 0, 0, nil, fmt.Errorf("C4: range key [%s, %s) has a suffix never written: %q", m.slotName(start), m.slotName(end), rk.Suffix)
		}
		id, err := m.decode(m.cfg.keys, rk.Value)
		if err != nil {
			return 0, 0, nil, fmt.Errorf("C4: range key [%s, %s)@%d: %v", m.slotName(start), m.slotName(end), si, err)
		}
		if n := len(keys); n > 0 && keys[n-1][0] >= si {
			return 0, 0, nil, fmt.Errorf("C5: range key [%s, %s): its keys are out of suffix order: @%d after @%d", m.slotName(start), m.slotName(end), si, keys[n-1][0])
		}
		keys = append(keys, [2]int{si, int(id)})
	}
	return start, end, keys, nil
}

// rangePositions is what a full scan of an iterator over [lo, hi) with
// key types kt yields in a state, under a mask at timestamp mask (0: none):
// every point not masked, and every range key at its start (clipped to
// lo), with neighbouring units that hold the same range keys as one
// (defragmented). A position reads "kKKK", then "=ID" for a point, then
// "[kS,kE)@s=ID..." for a range key over it.
func (m *w1Model) rangePositions(state []uint32, lo, hi, mask int, kt IterKeyType) (out []string, masked int) {
	if kt == IterKeyTypePointsOnly { // no range keys, so no mask either
		for k := lo; k < hi; k++ {
			if state[k] != 0 {
				out = append(out, w1Position(k, state[k], 0, 0, nil))
			}
		}
		return out, 0
	}
	keysAt := func(k int) [][2]int {
		var ks [][2]int
		for s := range m.nsfx {
			if id := state[m.slot(m.unitOf(k), s)]; id != 0 {
				ks = append(ks, [2]int{s, int(id)})
			}
		}
		return ks
	}
	same := func(a, b [][2]int) bool { return slices.Equal(a, b) }
	for k := lo; k < hi; k++ {
		ks := keysAt(k)
		start := len(ks) > 0 && (k == lo || !same(keysAt(k-1), ks))
		pt := state[k]
		if kt == IterKeyTypeRangesOnly {
			pt = 0
		}
		if pt != 0 && mask != 0 && k%4 != 0 {
			// The newest range key at or below the mask hides the point
			// versions older than it (RangeKeyMasking).
			active := 0
			for _, rk := range ks {
				if ts := m.sfxTS[rk[0]]; ts <= mask {
					active = max(active, ts)
				}
			}
			if pointTS(k) < active {
				pt = 0
				masked++
			}
		}
		if !start && pt == 0 {
			continue
		}
		var rs, re int
		if len(ks) > 0 {
			for rs = k; rs > lo && same(keysAt(rs-1), ks); rs-- {
			}
			for re = k + 1; re < hi && same(keysAt(re), ks); re++ {
			}
		}
		out = append(out, w1Position(k, pt, rs, re, ks))
	}
	return out, masked
}

func w1Position(k int, pt uint32, rs, re int, ks [][2]int) string {
	p := fmt.Sprintf("k%03d", k)
	if pt != 0 {
		p += fmt.Sprintf("=%d", pt)
	}
	if len(ks) > 0 {
		p += fmt.Sprintf("[k%03d,k%03d)", rs, re)
		for _, rk := range ks {
			p += fmt.Sprintf("@%d=%d", rk[0], rk[1])
		}
	}
	return p
}

// checkRanges scans an iterator with range keys over random bounds both
// ways (masked at a random timestamp under crdbKeys), then up to twice
// more after SetOptions with other bounds, key types or mask (or the same
// ones: SetOptions' fast path). C5 if a scan's directions disagree or step
// out of order or bounds; C4 if no one state it may read explains every
// scan (rangePositions). It returns how many points the masks hid,
// whether there were range keys, and how many scans it checked.
//
// For an indexed batch's iterator, mutate writes more to the batch before
// each SetOptions (which must refresh the iterator's view of it), and
// view(scan, state) is what scan reads over a state of the DB: the batch
// as it was then, on top.
func checkRanges(r dst.Rand, m *w1Model, kind string,
	newIter func(*IterOptions) (*Iterator, [][]uint32, error),
	mutate func(), view func(scan int, state []uint32) []uint32) (masked int, ranges bool, nscans int, err error) {
	if view == nil {
		view = func(_ int, state []uint32) []uint32 { return state }
	}
	type scan struct {
		lo, hi, mask int
		kt           IterKeyType
		what         string
		got          []string
	}
	draw := func(kt IterKeyType) (*IterOptions, scan) {
		sc := scan{kt: kt}
		sc.lo = r.IntN(m.cfg.keys)
		sc.hi = sc.lo + 1 + r.IntN(m.cfg.keys-sc.lo)
		o := &IterOptions{KeyTypes: kt, LowerBound: m.key(sc.lo), UpperBound: m.key(sc.hi)}
		sc.what = fmt.Sprintf("%s [k%03d, k%03d)", map[IterKeyType]string{IterKeyTypePointsOnly: "points", IterKeyTypeRangesOnly: "ranges", IterKeyTypePointsAndRanges: "points and ranges"}[kt], sc.lo, sc.hi)
		if m.cfg.crdbKeys && r.IntN(3) != 0 {
			sc.mask = []int{500, 300, 201, 150}[r.IntN(4)]
			o.RangeKeyMasking.Suffix = dstcrdb.NewTimestampSuffix(uint64(sc.mask/100), uint32(sc.mask%100))
			sc.what += fmt.Sprintf(" masked at %d", sc.mask)
		}
		return o, sc
	}
	opts, cur := draw(IterKeyTypePointsAndRanges)
	it, cands, err := newIter(opts)
	if err != nil {
		return 0, false, 0, err
	}
	defer it.Close()
	var scans []scan
	for round := 0; ; round++ {
		lo, hi := cur.lo, cur.hi
		pos := func() (string, error) {
			k, ok := m.keyIndex(it.Key())
			if !ok || k < lo || k >= hi {
				return "", fmt.Errorf("C5: %s iterator (%s) yielded %q", kind, cur.what, it.Key())
			}
			hasPoint, hasRange := it.HasPointAndRange()
			var pt uint32
			if hasPoint {
				v, err := it.ValueAndErr()
				if err != nil {
					return "", err
				}
				if pt, err = m.decode(k, v); err != nil {
					return "", fmt.Errorf("C4: %s iterator: %v", kind, err)
				}
			}
			var rs, re int
			var ks [][2]int
			if hasRange {
				if rs, re, ks, err = m.rangeKey(it); err != nil {
					return "", fmt.Errorf("%s iterator: %w", kind, err)
				}
				if rs < lo || re > hi || k < rs || k >= re {
					return "", fmt.Errorf("C5: %s iterator (%s) at k%03d has a range key over [k%03d, k%03d)", kind, cur.what, k, rs, re)
				}
			}
			return w1Position(k, pt, rs, re, ks), nil
		}
		var fwd, bwd []string
		for valid := it.First(); valid; valid = it.Next() {
			p, err := pos()
			if err != nil {
				return 0, false, 0, err
			}
			fwd = append(fwd, p)
		}
		if err := it.Error(); err != nil {
			return 0, false, 0, err
		}
		for valid := it.Last(); valid; valid = it.Prev() {
			p, err := pos()
			if err != nil {
				return 0, false, 0, err
			}
			bwd = append(bwd, p)
		}
		if err := it.Error(); err != nil {
			return 0, false, 0, err
		}
		slices.Reverse(bwd)
		if !slices.Equal(fwd, bwd) {
			return 0, false, 0, fmt.Errorf("C5: %s iterator (%s): forward %v, backward %v", kind, cur.what, fwd, bwd)
		}
		cur.got = fwd
		scans = append(scans, cur)
		ranges = ranges || slices.ContainsFunc(fwd, func(p string) bool { return strings.Contains(p, "[") })
		if round == 2 || r.IntN(2) == 0 {
			break
		}
		// SetOptions: the same options a quarter of the time, else new ones.
		if r.IntN(4) != 0 {
			opts, cur = draw([]IterKeyType{IterKeyTypePointsOnly, IterKeyTypeRangesOnly, IterKeyTypePointsAndRanges}[r.IntN(3)])
		}
		cur.what = "after SetOptions, " + cur.what
		if mutate != nil {
			mutate()
		}
		it.SetOptions(opts)
	}
	for _, c := range cands {
		total, ok := 0, true
		for j, sc := range scans {
			want, n := m.rangePositions(view(j, c), sc.lo, sc.hi, sc.mask, sc.kt)
			if !slices.Equal(sc.got, want) {
				ok = false
				break
			}
			total += n
		}
		if ok {
			return total, ranges, len(scans), nil
		}
	}
	// Report the first scan the latest state doesn't explain.
	last := cands[len(cands)-1]
	for j, sc := range scans {
		if want, _ := m.rangePositions(view(j, last), sc.lo, sc.hi, sc.mask, sc.kt); !slices.Equal(sc.got, want) {
			return 0, ranges, 0, fmt.Errorf("C4: %s iterator (%s; scans %d) yielded %v, but the latest state it may read yields %v",
				kind, sc.what, len(scans), sc.got, want)
		}
	}
	return 0, ranges, 0, fmt.Errorf("C4: %s iterator: no one state it may read explains its %d scans", kind, len(scans))
}

// A move is one iterator call and what it returned: whether the iterator
// was valid, and then its key and the write its value came from.
type w1Move struct {
	op    string // First, Last, SeekGE, SeekLT, SeekPrefixGE, Next, Prev; SetBounds, Clone (no result)
	arg   int
	arg2  int // SetBounds: the upper bound (arg the lower)
	valid bool
	key   int
	id    uint32
}

func (mv w1Move) String() string {
	op := mv.op
	switch mv.op {
	case "SeekGE", "SeekLT", "SeekPrefixGE":
		op = fmt.Sprintf("%s(k%03d)", mv.op, mv.arg)
	case "SetBounds":
		return fmt.Sprintf("SetBounds(k%03d, k%03d)", mv.arg, mv.arg2)
	case "Clone":
		return "Clone"
	}
	if !mv.valid {
		return op + "→-"
	}
	return fmt.Sprintf("%s→k%03d=%d", op, mv.key, mv.id)
}

// modelMoves replays moves over state's keys in [lo, hi) and returns the
// index of the first move whose result differs (-1: none). prefix is the
// range of keys sharing key k's prefix (the comparer's Split), for
// SeekPrefixGE: until the next absolute positioning, the iterator sees
// only that prefix's keys.
func modelMoves(state []uint32, lo, hi int, moves []w1Move, prefix func(k int) (int, int)) (int, w1Move) {
	var keys []int
	inBounds := func(from, to int) {
		keys = keys[:0]
		for k := max(lo, from); k < min(hi, to); k++ {
			if state[k] != 0 {
				keys = append(keys, k)
			}
		}
	}
	inBounds(lo, hi)
	pos := -1
	for i, mv := range moves {
		switch mv.op {
		case "SetBounds", "Clone", "First", "Last", "SeekGE", "SeekLT":
			if mv.op == "SetBounds" {
				lo, hi = mv.arg, mv.arg2
			}
			inBounds(lo, hi) // leaves prefix mode
		case "SeekPrefixGE":
			inBounds(prefix(mv.arg))
		}
		switch mv.op {
		case "SetBounds", "Clone":
			pos = -1
			if want := (w1Move{op: mv.op, arg: mv.arg, arg2: mv.arg2}); want != mv {
				return i, want
			}
			continue
		case "SeekPrefixGE":
			pos = sort.SearchInts(keys, max(mv.arg, lo))
		case "First":
			pos = 0
		case "Last":
			pos = len(keys) - 1
		case "SeekGE":
			pos = sort.SearchInts(keys, max(mv.arg, lo))
		case "SeekLT":
			pos = sort.SearchInts(keys, min(mv.arg, hi)) - 1
		case "Next":
			pos = min(pos+1, len(keys))
		case "Prev":
			pos = max(pos-1, -1)
		}
		want := w1Move{op: mv.op, arg: mv.arg, arg2: mv.arg2}
		if pos >= 0 && pos < len(keys) {
			want.valid, want.key, want.id = true, keys[pos], state[keys[pos]]
		}
		if want != mv {
			return i, want
		}
	}
	return -1, w1Move{}
}

// checkIter runs one iterator over a random span and direction, checks
// order and bounds as it goes (C5), and then that some state among cands
// explains every move's result (C4). It returns the candidates that do.
func checkIter(r dst.Rand, m *w1Model, kind string,
	newIter func(*IterOptions) (*Iterator, [][]uint32, error)) ([][]uint32, error) {
	return checkIterIn(r, m, kind, 0, m.cfg.keys, newIter)
}

// checkIterIn is checkIter with the iterator's span inside [from, to):
// bounded, unless that is every key.
func checkIterIn(r dst.Rand, m *w1Model, kind string, from, to int,
	newIter func(*IterOptions) (*Iterator, [][]uint32, error)) ([][]uint32, error) {
	lo := from + r.IntN(to-from)
	hi := lo + 1 + r.IntN(to-lo)
	opts := &IterOptions{}
	if r.IntN(2) == 0 || from != 0 || to != m.cfg.keys {
		opts.LowerBound, opts.UpperBound = m.key(lo), m.key(hi)
	} else {
		lo, hi = 0, m.cfg.keys
	}
	it, cands, err := newIter(opts)
	if err != nil {
		return cands, err
	}
	defer func() { it.Close() }() // it may be a clone by then
	lo0, hi0 := lo, hi            // the bounds the model replays from (SetBounds changes lo, hi)
	var moves []w1Move
	// fde0deb1's near miss (targeted, DST.md §31): a versioned probe (a
	// SeekLT, a SeekGE or a new lower bound) inside a synthetic-suffix
	// external file in row blocks, where IsLowerBound compares the
	// file's on-disk suffix.
	nearSfx := func(k int) {
		if !m.cfg.crdbKeys || k%4 == 0 || m.sig == nil {
			return
		}
		for _, sp := range m.sfxRowSpans {
			if k >= sp[0] && k < sp[1] {
				m.sig.h.Sometimes("a versioned probe into a synthetic-suffix external file in row blocks")
				return
			}
		}
	}
	do := func(op string, arg int, ok bool) (bool, error) {
		if op == "SeekLT" || op == "SeekGE" {
			nearSfx(arg)
		}
		mv := w1Move{op: op, arg: arg, valid: ok}
		if ok {
			k, kok := m.keyIndex(it.Key())
			if !kok {
				return false, fmt.Errorf("C4: %s iterator yielded a key never written: %q", kind, it.Key())
			}
			if k < lo || k >= hi {
				return false, fmt.Errorf("C5: %s iterator yielded k%03d outside its bounds [k%03d, k%03d) (moves: %v)", kind, k, lo, hi, append(moves, mv))
			}
			v, err := it.ValueAndErr()
			if err != nil {
				return false, err
			}
			id, err := m.decode(k, v)
			if err != nil {
				return false, fmt.Errorf("C4: %s iterator: %v", kind, err)
			}
			mv.key, mv.id = k, id
			if n := len(moves); n > 0 && moves[n-1].valid {
				prev := moves[n-1].key
				if (op == "Next" && k <= prev) || (op == "Prev" && k >= prev) {
					return false, fmt.Errorf("C5: %s iterator: %s from k%03d went to k%03d (moves: %v)", kind, op, prev, k, append(moves, mv))
				}
			}
		} else if err := it.Error(); err != nil {
			return false, err
		}
		moves = append(moves, mv)
		return ok, nil
	}
	reverse := r.IntN(2) == 0
	var valid bool
	switch x := r.IntN(3); {
	case x == 0 && !reverse:
		valid, err = do("First", 0, it.First())
	case x == 0:
		valid, err = do("Last", 0, it.Last())
	case !reverse:
		s := lo + r.IntN(hi-lo)
		valid, err = do("SeekGE", s, it.SeekGE(m.key(s)))
	default:
		s := lo + 1 + r.IntN(hi-lo)
		valid, err = do("SeekLT", s, it.SeekLT(m.key(s)))
	}
	for steps := 0; err == nil && steps < 64; steps++ {
		// Now and then an absolute move: new bounds, a prefix seek (then
		// Nexts within the prefix), or a clone; each ends positioned.
		if x := r.IntN(12); x < 3 || !valid {
			if x >= 3 && !valid {
				break
			}
			switch x {
			case 0: // SetBounds, then from the new bounds' end
				nlo := from + r.IntN(to-from)
				nhi := nlo + 1 + r.IntN(to-nlo)
				it.SetBounds(m.key(nlo), m.key(nhi))
				nearSfx(nlo)
				moves = append(moves, w1Move{op: "SetBounds", arg: nlo, arg2: nhi})
				lo, hi = nlo, nhi
				if reverse {
					valid, err = do("Last", 0, it.Last())
				} else {
					valid, err = do("First", 0, it.First())
				}
			case 1: // SeekPrefixGE, Nexts in the prefix, then back to a SeekGE
				s := lo + r.IntN(hi-lo)
				ok, e := do("SeekPrefixGE", s, it.SeekPrefixGE(m.key(s)))
				for n := 0; e == nil && ok && n < 6; n++ {
					ok, e = do("Next", 0, it.Next())
				}
				if err = e; err != nil {
					break
				}
				if reverse {
					valid, err = do("SeekLT", s+1, it.SeekLT(m.key(s+1)))
				} else {
					valid, err = do("SeekGE", s, it.SeekGE(m.key(s)))
				}
			case 2: // Clone (unpositioned, the same view), then a seek
				c, e := it.Clone(CloneOptions{})
				if e != nil {
					err = e
					break
				}
				it.Close()
				it = c
				moves = append(moves, w1Move{op: "Clone"})
				s := lo + r.IntN(hi-lo)
				if reverse {
					valid, err = do("SeekLT", s+1, it.SeekLT(m.key(s+1)))
				} else {
					valid, err = do("SeekGE", s, it.SeekGE(m.key(s)))
				}
			}
			if err != nil || !valid {
				break
			}
		}
		k := moves[len(moves)-1].key
		if r.IntN(8) == 0 { // C5: a step back and forth returns here
			back, fwd := "Prev", "Next"
			if reverse {
				back, fwd = fwd, back
			}
			var ok bool
			if ok, err = do(back, 0, map[string]func() bool{"Prev": it.Prev, "Next": it.Next}[back]()); err != nil {
				break
			}
			if ok {
				if _, err = do(fwd, 0, map[string]func() bool{"Prev": it.Prev, "Next": it.Next}[fwd]()); err != nil {
					break
				}
			} else if reverse {
				_, err = do("SeekGE", k, it.SeekGE(m.key(k)))
			} else {
				_, err = do("SeekLT", k+1, it.SeekLT(m.key(k+1)))
			}
			if err != nil {
				break
			}
			if last := moves[len(moves)-1]; !last.valid || last.key != k {
				return cands, fmt.Errorf("C5: %s iterator: a step %s and back from k%03d didn't return there (moves: %v)", kind, back, k, moves)
			}
		}
		if reverse {
			valid, err = do("Prev", 0, it.Prev())
		} else {
			valid, err = do("Next", 0, it.Next())
		}
	}
	if err != nil {
		return cands, err
	}
	var kept [][]uint32
	var at int
	var want w1Move
	for _, c := range cands {
		i, w := modelMoves(c, lo0, hi0, moves, m.prefix)
		if i < 0 {
			kept = append(kept, c)
		} else {
			at, want = i, w
		}
	}
	if len(kept) == 0 {
		return cands, fmt.Errorf("C4: %s iterator (bounds [k%03d, k%03d)): move %d gave %v, but the latest state it may read has %v (moves: %v; that state: %s)",
			kind, lo, hi, at, moves[at], want, moves, m.describe(cands[len(cands)-1]))
	}
	return kept, nil
}

// ---- the harness ----

const (
	featReopen    = "clean reopen"
	featSnapshots = "snapshots"
	featAdmin     = "flush and compact"
	featIngest    = "ingest"
	featCkpt      = "checkpoint"
	// featEFOS makes the snapshot reads eventually file-only snapshots
	// (C4 within their protected ranges), which, unlike plain snapshots,
	// mix with IngestAndExcise.
	featEFOS = "eventually file-only snapshots"
	// featRatchet ratchets the format major version mid-run (C16).
	featRatchet = "format ratchets"
	// featExternal makes two thirds of ingests (those without an excise)
	// external files, with a synthetic prefix, and under crdbKeys
	// sometimes a synthetic suffix.
	featExternal = "external ingest"
)

// A w1Ckpt is a checkpoint taken, to open after a later power loss (C6):
// it must hold the batches below some boundary at least floor (all
// acknowledged before it began with WithFlushedWAL, else all synced), as
// the model knew them when it returned.
type w1Ckpt struct {
	dir     string
	floor   base.SeqNum
	batches []*w1Batch
}

// w1Events counts what the event listener sees, for coverage markers.
type w1Events struct {
	flushing, compacting int
	compactions          int
	manifests            int
	walRecycled          int
	bgErrors             int

	// C12: with now and fail set, more than c12Burst background errors
	// within c12Window of simulated time fail the run.
	now      func() time.Time
	fail     func(format string, args ...any)
	errTimes []time.Time

	// sdMisuse is the first SingleDelete misuse Pebble reported (C17).
	sdMisuse string

	// sometimes (h.Sometimes) marks WAL failover's moves.
	sometimes   func(string)
	onSecondary bool

	// walCreated, if set, is told of each WAL Pebble creates (C15: its
	// wire format).
	walCreated func(path string)

	// sig, if set, counts MANIFEST edits and background errors (signals).
	sig *w1Signals
}

// C12: a failing background job backs off. Pebble's own TODOs in DB.flush
// and handleCompactFailure ("count consecutive ... errors and backoff")
// state the intent, and #6139 is upstream's report of the loop. 50 errors
// in 100ms is a hot loop: a job with any backoff retries a handful of
// times there, even with every compaction slot failing at once.
const (
	c12Burst  = 50
	c12Window = 100 * time.Millisecond
)

// mark is a signal's marker (nil sig: none).
func (e *w1Events) mark(name string) {
	if e.sig != nil {
		e.sig.h.Sometimes(name)
	}
}

// edit counts a MANIFEST edit (signals).
func (e *w1Events) edit() {
	if e.sig != nil {
		e.sig.edits++
	}
}

func (e *w1Events) backgroundError(err error) {
	e.sig.backgroundError(err)
	e.bgErrors++
	if e.now == nil {
		return
	}
	now := e.now()
	e.errTimes = append(e.errTimes, now)
	if len(e.errTimes) > c12Burst {
		e.errTimes = e.errTimes[len(e.errTimes)-c12Burst:]
	}
	if len(e.errTimes) == c12Burst && now.Sub(e.errTimes[0]) <= c12Window {
		e.fail("C12: %d background errors within %v, a retry loop without backoff (the last: %v)",
			c12Burst, now.Sub(e.errTimes[0]), err)
		e.now = nil
	}
}

// sdCheck is C17, after a state check passed: no SingleDelete misuse
// reported since the run began.
func (e *w1Events) sdCheck() error {
	if e.sdMisuse != "" {
		return fmt.Errorf("C17: Pebble reported %s, but W1 keeps SingleDelete's contract", e.sdMisuse)
	}
	return nil
}

func (e *w1Events) listener() *EventListener {
	return &EventListener{
		FlushBegin:      func(FlushInfo) { e.flushing++ },
		FlushEnd:        func(FlushInfo) { e.flushing--; e.edit() },
		CompactionBegin: func(CompactionInfo) { e.compacting++ },
		CompactionEnd:   func(CompactionInfo) { e.compacting--; e.compactions++; e.edit() },
		ManifestCreated: func(ManifestCreateInfo) {
			e.manifests++
			if e.sig != nil {
				e.sig.edits = 0
			}
		},
		TableIngested:   func(TableIngestInfo) { e.edit() },
		WriteStallBegin: func(info WriteStallBeginInfo) { e.mark("event: write stall: " + info.Reason) },
		LowDiskSpace:    func(LowDiskSpaceInfo) { e.mark("event: low disk space") },
		BackgroundError: e.backgroundError,
		// C17: W1 keeps SingleDelete's contract (sdBand), so Pebble must
		// never see a SingleDelete meet anything but its one Set. Judged at
		// the next state check (sdCheck): a history that broke (C1, C2)
		// breaks the discipline too, and that is the failure to report.
		PossibleAPIMisuse: func(info PossibleAPIMisuseInfo) {
			if e.sdMisuse == "" && (info.Kind == IneffectualSingleDelete || info.Kind == NondeterministicSingleDelete) {
				e.sdMisuse = info.String()
			}
		},
		WALCreated: func(info WALCreateInfo) {
			if info.RecycledFileNum != 0 {
				e.walRecycled++
			}
			if e.walCreated != nil && info.Err == nil {
				e.walCreated(info.Path)
			}
			if e.sometimes == nil || info.Err != nil {
				return
			}
			switch secondary := strings.HasPrefix(info.Path, w1WALSecondary); {
			case secondary:
				e.sometimes("WAL failover: a WAL written on the secondary")
				e.onSecondary = true
			case e.onSecondary:
				e.sometimes("WAL failover: back on the primary")
				e.onSecondary = false
			}
		},
	}
}

// w1 runs the contract workload and its checks.
func w1(h *dsttest.Harness) {
	c := drawW1(h.Seed())
	c.chk = newW1Checks(h)
	c.cor = &w1Corrupt{h: h}
	c.chk.cor = c.cor
	h.OnCorrupt(func(_ *dsttest.Machine, x dsttest.Corruption) { c.cor.corrupted(x) })
	c.ext = remote.NewInMem()
	m := newW1Model(c)
	m.cor = c.cor
	h.Logf("pebble W1 config: %v", c)
	h.OnPanic(func(v any) bool {
		if failStop(v) {
			return true
		}
		// One of Pebble's own assertions (C10): reported as that check,
		// which the next step fails the seed with; the process dies, as
		// it would.
		if err, ok := v.(error); ok && errors.IsAssertionFailure(err) {
			c.chk.failf(h, "C10: a Pebble assertion failed: %v", err)
			return true
		}
		return false
	})
	reopen, snapshots, admin, ingest, ckpt := h.Feature(featReopen), h.Feature(featSnapshots), h.Feature(featAdmin), h.Feature(featIngest), h.Feature(featCkpt)
	var ckpts []*w1Ckpt
	boots := 0
	quietDone, finalDone := false, false
	ev := &w1Events{now: h.World().Now, fail: func(format string, args ...any) { c.chk.failf(h, format, args...) }, sometimes: h.Sometimes, walCreated: c.cor.walCreated}
	c.sig = w1NewSignals(h, ev, c.cor)
	m.sig = c.sig
	c.sig.ckptsPending = func() int { return len(ckpts) }
	var machOpts []dsttest.MachineOption
	if c.walLayout != walNone {
		machOpts = append(machOpts, dsttest.Mount("wal"))
	}
	var mach *dsttest.Machine
	mach = h.Machine("db", func(w *dst.World) {
		c.cor.register(w)
		boots++
		m.leftOpen = nil
		if c.powerLoss > 0 && h.Phase() == dsttest.Faulty {
			boot := boots
			h.Go(func(w *dst.World) {
				w.Sleep(time.Duration(w.Rand().Int64N(int64(2 * c.powerLoss))))
				if boots != boot || mach.Dead() || h.Phase() != dsttest.Faulty {
					return
				}
				h.Sometimes("power loss mid-workload")
				mach.Crash()
				w.Sleep(time.Duration(50+w.Rand().IntN(250)) * time.Millisecond)
				mach.Restart()
			})
		}
		inFlight := 0
		for _, b := range m.batches {
			if !b.acked {
				inFlight++
			}
		}
		if boots > 1 {
			if inFlight > 0 {
				h.Sometimes("crash with a commit in flight")
			}
			if ev.flushing > 0 {
				h.Sometimes("crash during a flush")
			}
			if ev.compacting > 0 {
				h.Sometimes("crash during a compaction")
			}
		}
		ev.flushing, ev.compacting = 0, 0
		d, err := w1Open(h, w, c, mach, ev)
		if err != nil {
			c.chk.failf(h, "C3: Open after %s: %v", map[bool]string{true: "a crash", false: "boot"}[boots > 1], err)
			return
		}
		kill := boots > 1 && mach.Killed()
		c.cor.format = d.FormatMajorVersion()
		if c.crdbKeys && d.FormatMajorVersion() >= FormatColumnarBlocks {
			h.Sometimes("CockroachDB keys in columnar blocks")
		}
		if err := m.checkFormat(d, "after Open"); err != nil {
			c.chk.failf(h, "%v", err)
			return
		}
		// The LSM's own consistency first (C10), then its contents.
		if err := d.CheckLevels(nil); err != nil && !c.cor.diskErr(err) {
			c.chk.failf(h, "C10: CheckLevels after Open: %v", err)
			return
		}
		if err := w1Metrics(d, w1Masked(h, m)); err != nil {
			c.chk.failf(h, "after Open: %v", err)
			return
		}
		got, seq, err := readAll(d, m)
		for attempt := 0; c.cor.diskErr(err) && (h.Phase() == dsttest.Faulty || attempt < 50); attempt++ {
			h.Sometimes("read after Open failed with a disk error")
			w.Sleep(100 * time.Millisecond)
			got, seq, err = readAll(d, m)
		}
		if err != nil {
			c.chk.failf(h, "after Open: %v", err)
			return
		}
		ackedBefore := 0
		for _, b := range m.batches {
			if b.acked {
				ackedBefore++
			}
		}
		s, err := m.recoverAt(got, seq, kill)
		if err != nil {
			c.chk.failf(h, "after %s (boot %d): %v", map[bool]string{true: "a kill", false: "a crash"}[kill], boots, err)
			return
		}
		if boots > 1 {
			h.Sometimes("recovered after a crash")
			if kill {
				h.Sometimes("recovered after a kill")
			}
			ackedAfter := 0
			for _, b := range m.batches {
				if b.acked {
					ackedAfter++
				}
			}
			if ackedAfter < ackedBefore {
				h.Sometimes("unsynced acknowledged writes lost")
			}
		}
		if err := ev.sdCheck(); err != nil {
			c.chk.failf(h, "after recovery (boot %d): %v", boots, err)
			return
		}
		w.Logf("model: recovered the batches below %d (durable %d): %s", s, m.durable, m.describe(m.stateAt(s)))
		// C6: the checkpoints taken before this crash open and hold what
		// they promised. One the disk won't let us open waits for the next.
		for len(ckpts) > 0 {
			err := w1CheckCkpt(h, w, c, mach, m, ckpts[0])
			if c.cor.diskErr(err) {
				break
			}
			if err != nil {
				c.chk.failf(h, "%v", err)
				return
			}
			h.Sometimes("checkpoint opened after a crash")
			dir := ckpts[0].dir
			ckpts = ckpts[1:]
			// Checked: forget it first, so a crash inside the removal
			// leaves garbage, not a half-removed checkpoint to check.
			_ = vfs.NewDSTFS(w.FS()).RemoveAll(dir)
		}
		if quietDone {
			running := len(pebbleGoroutines(mach))
			if err := d.Close(); err != nil {
				c.chk.failf(h, "close after the final power loss: %v", err)
				return
			}
			if err := w1Closed(h, w, mach, m, running, "close after the final power loss", d); err != nil {
				c.chk.failf(h, "%v", err)
				return
			}
			finalDone = true
			return
		}
		w1Run(h, w, mach, m, d, c, ev, reopen, snapshots, admin, ingest, ckpt, &ckpts, func(err error) {
			if err != nil {
				c.chk.failf(h, "%v", err)
			}
			quietDone = true
		})
	}, machOpts...)
	c.sig.mach = mach
	h.Final(w1FinalName("C8"), func(w *dst.World) error {
		if !quietDone && !c.cor.over() { // a corrupt DB needn't finish
			return errors.New("C8: the quiet run after the fault phase never finished")
		}
		return nil
	})
	h.Final(w1FinalName("C3"), func(w *dst.World) error {
		if !quietDone || c.cor.over() {
			return nil // C8 failed, or the DB is known corrupt
		}
		mach.Crash()
		mach.Restart()
		for range 3000 {
			if finalDone || c.cor.over() {
				return nil
			}
			w.Sleep(10 * time.Millisecond)
		}
		return errors.New("C3: after the final power loss the database never finished recovering")
	})
	h.Expect("recovered after a crash", "crash with a commit in flight", "crash during a flush", "unsynced acknowledged writes lost", "read at a snapshot", "iterator checked", "ingest", "ingest and excise", "ingest overlapping a memtable",
		"checkpoint opened after a crash", "checkpoint with a flushed WAL", "power loss right after a checkpoint",
		"recovered after a kill", "crash during a compaction", "snapshot read across a compaction",
		"clean reopen", "fail-stop on a disk error", "closed with Pebble goroutines running")
	// Last, after C3's final recovery has reported.
	h.Final("C15's torn-tail reports end with the run", func(w *dst.World) error {
		c.cor.unregister(mach.World())
		return nil
	})
}

// pebbleGoroutines is the machine's live goroutines that Pebble started:
// all but the harness's (the boot, and functions named w1...).
func pebbleGoroutines(mach *dsttest.Machine) []string {
	var out []string
	for _, g := range mach.Goroutines() {
		if !strings.HasPrefix(g, "pebble.w1") && !strings.HasSuffix(g, ".main") {
			out = append(out, g)
		}
	}
	return out
}

// w1Closed checks that the database just closed, the machine's only one,
// left none of its goroutines running (C9): they must all have returned
// within 1s. running is how many there were before the Close.
// It also checks C13, if d is the DB that Close returned nil for: no file
// it opened is still open (Close releases everything, an implicit
// contract), within the same 1s.
func w1Closed(h *dsttest.Harness, w *dst.World, mach *dsttest.Machine, m *w1Model, running int, what string, d *DB) error {
	if running > 0 {
		h.Sometimes("closed with Pebble goroutines running")
	}
	// The files open on the machine (go-dst-kit's OpenFiles), when Close
	// returned nil, but those an earlier failed Close left open.
	open := func() []string {
		if d == nil {
			return nil
		}
		names := mach.OpenFiles()
		for _, n := range m.leftOpen {
			if i := slices.Index(names, n); i >= 0 {
				names = slices.Delete(names, i, i+1)
			}
		}
		return names
	}
	if d == nil {
		defer func() { m.leftOpen = mach.OpenFiles() }()
	}
	// 1s, plus the time the machine couldn't make progress in it (a disk
	// stall, a pause): a goroutine blocked on a stalled fsync is late, not
	// leaked.
	start := w.Now()
	for w.Since(start) < time.Second+w1Held(mach, start, w.Now()) {
		if len(pebbleGoroutines(mach)) == 0 && len(open()) == 0 {
			return nil
		}
		w.Sleep(10 * time.Millisecond)
	}
	if len(pebbleGoroutines(mach)) == 0 && len(open()) == 0 {
		return nil
	}
	if g := pebbleGoroutines(mach); len(g) > 0 {
		return fmt.Errorf("C9: %s: goroutines still running 1s after Close: %v", what, g)
	}
	return fmt.Errorf("C13: %s: files still open 1s after Close: %v", what, open())
}

// w1Held is how long, between from and to, the machine was held up: a
// disk stalled or the machine paused (overlapping intervals counted once).
// A time-bounded check allows for it, as raft's leadership bound does.
func w1Held(mach *dsttest.Machine, from, to time.Time) time.Duration {
	return heldWithin(append(mach.Timeline().Of(dsttest.Stalled).Intervals(), mach.Timeline().Of(dsttest.Paused).Intervals()...), from, to)
}

// heldWithin is the length of [from, to) covered by the union of ivs; an
// interval with a zero To is still open (it runs to to).
func heldWithin(ivs []dsttest.Interval, from, to time.Time) time.Duration {
	type span struct{ a, b time.Time }
	var spans []span
	for _, iv := range ivs {
		a, b := iv.From, iv.To
		if b.IsZero() || b.After(to) {
			b = to
		}
		if a.Before(from) {
			a = from
		}
		if b.After(a) {
			spans = append(spans, span{a, b})
		}
	}
	slices.SortFunc(spans, func(x, y span) int { return x.a.Compare(y.a) })
	var total time.Duration
	var end time.Time
	for _, sp := range spans {
		if sp.a.Before(end) {
			sp.a = end
		}
		if sp.b.After(sp.a) {
			total += sp.b.Sub(sp.a)
			end = sp.b
		}
	}
	return total
}

// w1CheckCkpt opens checkpoint ck and checks it holds a prefix of its
// batches no shorter than its floor (C6).
func w1CheckCkpt(h *dsttest.Harness, w *dst.World, c w1cfg, mach *dsttest.Machine, m *w1Model, ck *w1Ckpt) error {
	opts := c.options(w, h, mach, (&w1Events{}).listener())
	opts.ErrorIfNotExists = true
	// A checkpoint holds its WALs in its own directory: copied from the
	// WAL directory and the failover secondary (checkpoint.go).
	opts.WALDir, opts.WALFailover = "", nil
	d, err := Open(ck.dir, opts)
	if err != nil {
		if c.cor.diskErr(err) {
			return err
		}
		return fmt.Errorf("C6: checkpoint %s doesn't open after a crash: %v", ck.dir, err)
	}
	got, seq, err := readAll(d, m)
	if cerr := d.Close(); err == nil && c.cor.diskErr(cerr) {
		err = cerr
	}
	if err != nil {
		if c.cor.diskErr(err) {
			return err
		}
		return fmt.Errorf("C6: checkpoint %s: %v", ck.dir, err)
	}
	matches, _, err := w1Matches(m.nslots, ck.batches, got, seq)
	if err != nil {
		return fmt.Errorf("C6: checkpoint %s: %v", ck.dir, err)
	}
	if len(matches) == 0 || matches[len(matches)-1].s < ck.floor {
		return fmt.Errorf("C6: checkpoint %s holds %s, which is no prefix of the batches at least to %d", ck.dir, m.describe(got), ck.floor)
	}
	// Strict C6, the contract from checkpoint.go's doc comment: the
	// checkpoint "will be equivalent to an iterator that acquired this same
	// visible sequence number". Read with WithFlushedWAL's doc (only it
	// guarantees the writes committed before the call), a checkpoint is one
	// prefix of the commit sequence, ingests included: unlike a crash,
	// where an acknowledged ingest is durable on its own and may outlive
	// an earlier unsynced batch (the rule above).
	state := make([]uint32, m.nslots)
	var at []base.SeqNum
	if slices.Equal(state, got) {
		at = append(at, 0)
	}
	for _, b := range ck.batches {
		if b.seq >= seq {
			break
		}
		apply(state, b)
		if slices.Equal(state, got) {
			at = append(at, b.end())
		}
	}
	if len(at) == 0 || at[len(at)-1] < ck.floor {
		return fmt.Errorf("C6: strict (contract from checkpoint.go's doc comment): checkpoint %s holds %s, which is no single prefix of the commit sequence at least to %d, ingests included (a crash's rule explains it: the batches below %d plus the acknowledged ingests)",
			ck.dir, m.describe(got), ck.floor, matches[len(matches)-1].s)
	}
	return nil
}

// w1Open opens the database, retrying while the disk fails or is full
// (C3 allows that during the fault phase; afterwards it must open).
func w1Open(h *dsttest.Harness, w *dst.World, c w1cfg, mach *dsttest.Machine, ev *w1Events) (*DB, error) {
	for attempt := 0; ; attempt++ {
		d, err := Open("db", c.options(w, h, mach, ev.listener()))
		if err == nil {
			c.sig.opened(d)
			return d, nil
		}
		c.sig.openFailed()
		if !c.cor.diskErr(err) || (h.Phase() != dsttest.Faulty && attempt > 50) {
			return nil, err
		}
		h.Sometimes("Open failed with a disk error")
		w.Sleep(100 * time.Millisecond)
	}
}

// w1Run is one incarnation's workload, until the fault phase ends; then
// the quiet run.
func w1Run(h *dsttest.Harness, w *dst.World, mach *dsttest.Machine, m *w1Model, d *DB, c w1cfg, ev *w1Events, reopen, snapshots, admin, ingest, ckpt bool, ckpts *[]*w1Ckpt, done func(error)) {
	r := w.Rand()
	cur := d
	nextIngest := 0
	efos := snapshots && h.Feature(featEFOS)
	external := ingest && h.Feature(featExternal)
	sdStopped := false // band writes stop after a disk error (c.sdBand)
	ratchets := h.Feature(featRatchet)
	var excised [][2]int // the spans of the excises that returned, in order
	var life dst.RWMutex // ops share it; a clean close and reopen takes it
	stop, failed := false, false
	fail := func(format string, args ...any) {
		if !failed {
			c.chk.failf(h, format, args...)
		}
		failed, stop = true, true
	}
	var wg dst.WaitGroup

	valueSize := func() int {
		if r.Float64() < c.largeVals {
			return 4<<10 + r.IntN(28<<10)
		}
		return 16 + r.IntN(300)
	}

	writer := func(wid int) {
		for !stop && h.Phase() == dsttest.Faulty {
			life.RLock()
			if stop { // a check failed (or was judged after a corruption) while we waited: cur may be closed
				life.RUnlock()
				break
			}
			b := cur.NewBatch()
			mb := &w1Batch{b: b}
			var names []string
			n := 1 + r.IntN(c.maxBatch)
			bandBatch := wid == 0 && c.sdBand > 0 && !sdStopped && r.IntN(4) == 0
			if bandBatch {
				n = 0 // a SingleDelete-discipline batch instead
				k := r.IntN(c.sdBand)
				var err error
				if m.stateAt(visible(cur))[k] != 0 {
					mb.ops = append(mb.ops, w1Op{kind: 'x', key: k})
					names = append(names, fmt.Sprintf("singledel k%03d", k))
					err = b.SingleDelete(m.key(k), nil)
					h.Sometimes("SingleDelete")
				} else {
					id := m.newValue(k, valueSize())
					mb.ops = append(mb.ops, w1Op{kind: 's', key: k, id: id})
					names = append(names, fmt.Sprintf("k%03d=%d", k, id))
					err = b.Set(m.key(k), m.value(id), nil)
				}
				if err != nil {
					fail("batch op: %v", err)
				}
			}
			for range n {
				k := c.sdBand + r.IntN(c.keys-c.ingestBand-c.sdBand)
				var err error
				if m.nsfx > 0 && r.IntN(6) == 0 {
					u0 := r.IntN(m.units)
					u1 := min(m.units, u0+1+r.IntN(4))
					sx := r.IntN(m.nsfx)
					lo, hi := m.key(m.unitKey(u0)), m.key(m.unitKey(u1))
					span := fmt.Sprintf("k%03d-k%03d", m.unitKey(u0), m.unitKey(u1))
					switch x := r.IntN(5); {
					case x < 3:
						id := m.newValue(c.keys, 12)
						mb.ops = append(mb.ops, w1Op{kind: 'R', key: m.slot(u0, sx), end: m.slot(u1, sx), stride: m.nsfx, id: id})
						names = append(names, fmt.Sprintf("rangekeyset %s@%d=%d", span, sx, id))
						err = b.RangeKeySet(lo, hi, m.sfx[sx], m.value(id), nil)
						h.Sometimes("RangeKeySet")
					case x == 3:
						mb.ops = append(mb.ops, w1Op{kind: 'R', key: m.slot(u0, sx), end: m.slot(u1, sx), stride: m.nsfx})
						names = append(names, fmt.Sprintf("rangekeyunset %s@%d", span, sx))
						err = b.RangeKeyUnset(lo, hi, m.sfx[sx], nil)
						h.Sometimes("RangeKeyUnset")
					default:
						mb.ops = append(mb.ops, w1Op{kind: 'D', key: m.slot(u0, 0), end: m.slot(u1, 0)})
						names = append(names, fmt.Sprintf("rangekeydel %s", span))
						err = b.RangeKeyDelete(lo, hi, nil)
						h.Sometimes("RangeKeyDelete")
					}
					if err != nil {
						fail("batch op: %v", err)
					}
					continue
				}
				switch x := r.IntN(20); {
				case x < 14 && c.merges && r.IntN(3) == 0:
					id := m.newValue(k, valueSize())
					mb.ops = append(mb.ops, w1Op{kind: 'm', key: k, id: id})
					names = append(names, fmt.Sprintf("merge k%03d=%d", k, id))
					err = b.Merge(m.key(k), m.value(id), nil)
					h.Sometimes("Merge")
				case x < 14:
					id := m.newValue(k, valueSize())
					mb.ops = append(mb.ops, w1Op{kind: 's', key: k, id: id})
					names = append(names, fmt.Sprintf("k%03d=%d", k, id))
					err = b.Set(m.key(k), m.value(id), nil)
				case x < 18:
					mb.ops = append(mb.ops, w1Op{kind: 'd', key: k})
					names = append(names, fmt.Sprintf("del k%03d", k))
					err = b.Delete(m.key(k), nil)
				default:
					end := min(c.keys-c.ingestBand, k+1+r.IntN(8))
					mb.ops = append(mb.ops, w1Op{kind: 'r', key: k, end: end})
					names = append(names, fmt.Sprintf("delrange k%03d-k%03d", k, end))
					err = b.DeleteRange(m.key(k), m.key(end), nil)
				}
				if err != nil {
					fail("batch op: %v", err)
				}
			}
			synced := r.Float64() < c.syncShare
			wait := synced && r.Float64() < c.waitShare
			mb.name = fmt.Sprintf("w%d batch(sync %v)[%s]", wid, synced, strings.Join(names, " "))
			m.batches = append(m.batches, mb)
			var err error
			switch {
			case wait:
				if err = cur.ApplyNoSyncWait(b, Sync); err == nil {
					err = b.SyncWait()
				}
			case synced:
				err = b.Commit(Sync)
			default:
				err = b.Commit(NoSync)
			}
			switch {
			case err == nil:
				mb.seq, mb.acked, mb.synced = batchSeq(b), true, synced
				mb.b = nil
				c.sig.acked(synced)
				w.Logf("model: %s -> seq %d", mb.name, mb.seq)
				if synced {
					m.markDurable(mb.end())
					if wait {
						h.Sometimes("SyncWait")
					}
				}
				b.Close()
			case c.cor.diskErr(err):
				h.Sometimes("commit failed with a disk error")
				if bandBatch {
					// It may or may not be applied: no more band writes this
					// boot, so a SingleDelete never meets two Sets.
					sdStopped = true
				}
			default:
				fail("%s: %v", mb.name, err)
			}
			life.RUnlock()
			if r.IntN(3) == 0 {
				w.Sleep(time.Duration(r.IntN(2000)) * time.Microsecond)
			}
		}
	}

	// ratchetOnce ratchets the format up by one or more versions (C16):
	// once it returns, every later Open finds at least that format; a
	// ratchet that failed with a disk error may or may not have moved it.
	ratchetOnce := func() {
		f := cur.FormatMajorVersion()
		if f >= FormatNewest {
			return
		}
		target := f + 1 + FormatMajorVersion(r.IntN(int(FormatNewest-f)))
		m.maxFormat = max(m.maxFormat, target)
		switch err := cur.RatchetFormatMajorVersion(target); {
		case err == nil:
			m.minFormat = max(m.minFormat, target)
			c.cor.format = target
			if got := cur.FormatMajorVersion(); got != target {
				fail("C16: ratcheted to %s, the DB reports %s", target, got)
				return
			}
			w.Logf("model: format ratcheted from %s to %s", f, target)
			h.Sometimes("format ratcheted")
			// The adversarial moment for C16: power fails as soon as it
			// returns.
			if r.IntN(3) == 0 {
				h.Sometimes("power loss right after a ratchet")
				h.Go(func(w *dst.World) {
					w.Sleep(200 * time.Millisecond)
					mach.Restart()
				})
				mach.Crash() // the calling goroutine stops here
			}
		case c.cor.diskErr(err):
			h.Sometimes("format ratchet failed with a disk error")
		default:
			fail("C16: ratchet from %s to %s: %v", f, target, err)
		}
	}

	// efosOnce reads through an eventually file-only snapshot (C4): every
	// read inside its protected ranges agrees on one state, at a sequence
	// number between the visible ones before and after it was made,
	// whether it has become file-only or not, and across an excise of its
	// ranges (which forces the transition). k is in its first range. With
	// spans, those are its ranges, and during runs right after it is made
	// (an excise of them: the adversarial moment); writeKey, if not -1, is
	// written first.
	efosOnce := func(k int, spans [][2]int, writeKey int, during func()) {
		if c.ingestBand > 0 && r.IntN(2) == 0 {
			k = c.keys - c.ingestBand + r.IntN(c.ingestBand) // where the ingests (and excises) go
		}
		var ranges []KeyRange
		for i := range 1 + r.IntN(2) {
			if during != nil {
				break
			}
			lo := r.IntN(c.keys)
			if i == 0 {
				lo = max(0, k-r.IntN(8))
			}
			hi := min(c.keys, lo+1+r.IntN(24))
			if i == 0 {
				hi = max(hi, k+1)
			}
			spans = append(spans, [2]int{lo, hi})
		}
		// The ranges must be ordered and disjoint: merge what overlaps.
		slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
		for i := 1; i < len(spans); i++ {
			if spans[i][0] <= spans[i-1][1] {
				spans[i-1][1] = max(spans[i-1][1], spans[i][1])
				spans = slices.Delete(spans, i, i+1)
				i--
			}
		}
		for _, sp := range spans {
			ranges = append(ranges, KeyRange{Start: m.key(sp[0]), End: m.key(sp[1])})
		}
		if writeKey >= 0 {
			k := writeKey
			b := cur.NewBatch()
			id := m.newValue(k, valueSize())
			mb := &w1Batch{name: fmt.Sprintf("efos k%03d=%d", k, id), ops: []w1Op{{kind: 's', key: k, id: id}}, b: b}
			m.batches = append(m.batches, mb)
			if err := b.Set(m.key(k), m.value(id), nil); err != nil {
				fail("batch op: %v", err)
				return
			}
			switch err := b.Commit(NoSync); {
			case err == nil:
				mb.seq, mb.acked, mb.b = batchSeq(b), true, nil
				w.Logf("model: %s -> seq %d", mb.name, mb.seq)
				b.Close()
			case c.cor.diskErr(err):
			default:
				fail("%s: %v", mb.name, err)
				return
			}
		}
		lo := visible(cur)
		es := cur.NewEventuallyFileOnlySnapshot(ranges)
		cands, _ := m.statesIn(lo, visible(cur))
		nExcised := len(excised)
		defer es.Close()
		if during != nil {
			during()
		}
		w.Sleep(time.Duration(r.IntN(200)) * time.Millisecond)
		if r.IntN(3) == 0 {
			ctx, cancel := dst.WithTimeout(w, context.Background(), time.Second)
			err := es.WaitForFileOnlySnapshot(ctx, time.Duration(r.IntN(2))*time.Millisecond)
			cancel()
			switch {
			case err == nil:
				h.Sometimes("efos became file-only")
			case errors.Is(err, context.DeadlineExceeded) || c.cor.diskErr(err):
			default:
				fail("C4: efos: WaitForFileOnlySnapshot: %v", err)
				return
			}
			w.Sleep(time.Duration(r.IntN(50)) * time.Millisecond)
		}
		reads := 1 + r.IntN(3)
		if during != nil {
			reads = 3 + r.IntN(4) // after the excise: look hard
		}
		for range reads {
			sp := spans[r.IntN(len(spans))]
			if r.IntN(2) == 0 {
				k := sp[0] + r.IntN(sp[1]-sp[0])
				v, closer, err := es.Get(m.key(k))
				var ferr error
				cands, ferr = filterGet(m, k, v, err, cands)
				if closer != nil {
					closer.Close()
				}
				if ferr != nil {
					fail("C4: efos (ranges %v): %v", spans, ferr)
					return
				}
				continue
			}
			var err error
			cands, err = checkIterIn(r, m, fmt.Sprintf("efos (ranges %v)", spans), sp[0], sp[1], func(o *IterOptions) (*Iterator, [][]uint32, error) {
				it, err := es.NewIter(o)
				return it, cands, err
			})
			if err != nil {
				if !c.cor.diskErr(err) {
					fail("%v", err)
				}
				return
			}
		}
		for _, x := range excised[nExcised:] {
			for _, sp := range spans {
				if x[0] < sp[1] && sp[0] < x[1] {
					h.Sometimes("efos read across an excise of its range")
				}
			}
		}
		h.Sometimes("read at an eventually file-only snapshot")
	}

	// indexedOnce reads through an indexed batch that it writes and then
	// discards: its iterator (checkRanges) sees the DB at one state with
	// the batch on top, and SetOptions refreshes it to the batch's later
	// writes; a Get sees the batch at once.
	indexedOnce := func() {
		ib := cur.NewIndexedBatch()
		defer ib.Close()
		var ops []w1Op
		var marks []int // len(ops) at each scan
		write := func() {
			for range 1 + r.IntN(6) {
				k := r.IntN(c.keys)
				var err error
				switch x := r.IntN(10); {
				case x < 4:
					id := m.newValue(k, valueSize())
					ops = append(ops, w1Op{kind: 's', key: k, id: id})
					err = ib.Set(m.key(k), m.value(id), nil)
				case x < 5:
					id := m.newValue(k, valueSize())
					ops = append(ops, w1Op{kind: 'm', key: k, id: id})
					err = ib.Merge(m.key(k), m.value(id), nil)
				case x < 7:
					ops = append(ops, w1Op{kind: 'd', key: k})
					err = ib.Delete(m.key(k), nil)
				case x < 8 || m.nsfx == 0:
					end := min(c.keys, k+1+r.IntN(8))
					ops = append(ops, w1Op{kind: 'r', key: k, end: end})
					err = ib.DeleteRange(m.key(k), m.key(end), nil)
				default:
					u0 := r.IntN(m.units)
					u1 := min(m.units, u0+1+r.IntN(4))
					sx := r.IntN(m.nsfx)
					lo, hi := m.key(m.unitKey(u0)), m.key(m.unitKey(u1))
					if x == 8 {
						id := m.newValue(c.keys, 12)
						ops = append(ops, w1Op{kind: 'R', key: m.slot(u0, sx), end: m.slot(u1, sx), stride: m.nsfx, id: id})
						err = ib.RangeKeySet(lo, hi, m.sfx[sx], m.value(id), nil)
					} else {
						ops = append(ops, w1Op{kind: 'D', key: m.slot(u0, 0), end: m.slot(u1, 0)})
						err = ib.RangeKeyDelete(lo, hi, nil)
					}
				}
				if err != nil {
					fail("indexed batch op: %v", err)
				}
			}
			marks = append(marks, len(ops))
		}
		write()
		view := func(scan int, state []uint32) []uint32 {
			st := slices.Clone(state)
			apply(st, &w1Batch{ops: ops[:marks[scan]]})
			return st
		}
		_, _, nscans, err := checkRanges(r, m, "indexed batch", func(o *IterOptions) (*Iterator, [][]uint32, error) {
			lo := visible(cur)
			it, err := ib.NewIter(o)
			cands, _ := m.statesIn(lo, visible(cur))
			return it, cands, err
		}, write, view)
		switch {
		case err != nil && !c.cor.diskErr(err):
			fail("%v", err)
			return
		case err == nil:
			h.Sometimes("an indexed batch's iterator checked")
			if nscans > 1 {
				h.Sometimes("an indexed batch's iterator checked after a refresh")
			}
		}
		// A Get through the batch sees all of it, over the DB's state now.
		k := r.IntN(c.keys)
		lo := visible(cur)
		v, closer, err := ib.Get(m.key(k))
		if closer != nil {
			defer closer.Close()
		}
		states, _ := m.statesIn(lo, visible(cur))
		marks = append(marks, len(ops))
		for i := range states {
			states[i] = view(len(marks)-1, states[i])
		}
		if err := checkGet(m, k, v, err, states); err != nil && !c.cor.diskErr(err) {
			fail("C4: indexed batch get: %v", err)
		}
	}

	readOnce := func() {
		k := r.IntN(c.keys)
		if r.IntN(10) == 0 {
			indexedOnce()
			return
		}
		if (m.nsfx > 0 && r.IntN(3) == 0) || r.IntN(8) == 0 {
			masked, ranges, nscans, err := checkRanges(r, m, "db", func(o *IterOptions) (*Iterator, [][]uint32, error) {
				lo := visible(cur)
				it, err := cur.NewIter(o)
				cands, _ := m.statesIn(lo, visible(cur))
				return it, cands, err
			}, nil, nil)
			switch {
			case err != nil && !c.cor.diskErr(err):
				fail("%v", err)
			case err == nil && ranges:
				h.Sometimes("an iterator read range keys")
			}
			if masked > 0 {
				h.Sometimes("a range key masked a point")
			}
			if nscans > 1 {
				h.Sometimes("an iterator checked after SetOptions")
			}
			return
		}
		switch x := r.IntN(4); {
		case x == 0 && efos:
			efosOnce(k, nil, -1, nil)
		case x == 0 && snapshots:
			// A snapshot reads one state, at some sequence number between
			// the visible ones before and after it was taken: every read
			// through it must agree on that one.
			lo := visible(cur)
			s := cur.NewSnapshot()
			cands, _ := m.statesIn(lo, visible(cur))
			before := ev.compactions
			w.Sleep(time.Duration(r.IntN(50)) * time.Millisecond)
			v, closer, err := s.Get(m.key(k))
			cands, err = filterGet(m, k, v, err, cands)
			if err != nil {
				fail("C4: snapshot: %v", err)
			}
			if closer != nil {
				closer.Close()
			}
			if _, err := checkIter(r, m, "snapshot", func(o *IterOptions) (*Iterator, [][]uint32, error) {
				it, err := s.NewIter(o)
				return it, cands, err
			}); err != nil && !c.cor.diskErr(err) {
				fail("%v", err)
			}
			if ev.compactions > before {
				h.Sometimes("snapshot read across a compaction")
			}
			h.Sometimes("read at a snapshot")
			s.Close()
		case x == 1:
			if _, err := checkIter(r, m, "db", func(o *IterOptions) (*Iterator, [][]uint32, error) {
				lo := visible(cur)
				it, err := cur.NewIter(o)
				cands, _ := m.statesIn(lo, visible(cur))
				return it, cands, err
			}); err != nil && !c.cor.diskErr(err) {
				fail("%v", err)
			}
			h.Sometimes("iterator checked")
		default:
			lo := visible(cur)
			v, closer, err := cur.Get(m.key(k))
			if closer != nil {
				defer closer.Close()
			}
			hi := visible(cur)
			states, _ := m.statesIn(lo, hi)
			if err := checkGet(m, k, v, err, states); err != nil {
				fail("C4: get between seq %d and %d: %v", lo, hi, err)
			}
		}
	}
	reader := func() {
		for !stop && h.Phase() == dsttest.Faulty {
			life.RLock()
			if stop {
				life.RUnlock()
				break
			}
			readOnce()
			life.RUnlock()
			if r.IntN(2) == 0 {
				w.Sleep(time.Duration(r.IntN(3000)) * time.Microsecond)
			}
		}
	}
	// ingestOnce ingests one sstable of sets and deletions over a span,
	// sometimes excising the span first (C7). Plain snapshots and excises
	// don't mix (an excise removes data below it that an older snapshot may
	// read); eventually file-only snapshots do, by contract.
	//
	// withEFOS makes it an excise under an eventually file-only snapshot
	// of its span, where the format allows.
	ingestOnce := func(withEFOS bool) {
		lo := c.sdBand + r.IntN(c.keys-c.sdBand) // never the SingleDelete band
		inBand := c.ingestBand > 0 && r.IntN(4) != 0
		if inBand {
			lo = c.keys - c.ingestBand + r.IntN(c.ingestBand)
		}
		hi := min(c.keys, lo+1+r.IntN(16))
		canExcise := (!snapshots || efos) && cur.FormatMajorVersion() >= FormatMinForSharedObjects
		excise := canExcise && (withEFOS || r.IntN(3) == 0)
		if excise && c.crdbKeys {
			// An excise span must be prefix keys (bare roach keys): whole
			// roach keys, from a multiple of 4.
			lo, hi = lo&^3, min(c.keys, (hi+3)&^3)
		}
		// An external file: its keys lack their first byte (the synthetic
		// prefix restores it). Under crdbKeys its bounds are bare keys, and
		// with a synthetic suffix (version sfxV of every roach key) it holds
		// bare keys only, one per roach key.
		ext := external && !excise && cur.FormatMajorVersion() >= FormatSyntheticPrefixSuffix && r.IntN(3) != 0
		sfxV := 0
		if ext && c.crdbKeys {
			lo, hi = lo&^3, min(c.keys, (hi+3)&^3)
			if lo < c.sdBand {
				lo = c.sdBand
			}
			if lo >= hi {
				return
			}
			if r.IntN(2) == 0 {
				sfxV = 1 + r.IntN(3)
			}
		}
		mb := &w1Batch{ingest: true, excise: excise}
		if excise {
			m.excises++
		}
		var names []string
		if ext {
			names = append(names, "external")
			if sfxV > 0 {
				names = append(names, fmt.Sprintf("suffix@%d", sfxV))
			}
		}
		if excise {
			mb.ops = append(mb.ops, w1Op{kind: 'r', key: lo, end: hi})
			if m.nsfx > 0 { // an excise takes the span's range keys too
				mb.ops = append(mb.ops, w1Op{kind: 'D', key: m.slot(m.unitOf(lo), 0), end: m.slot(m.unitOf(hi), 0)})
			}
			names = append(names, fmt.Sprintf("excise k%03d-k%03d", lo, hi))
		}
		path := fmt.Sprintf("ingest-%d.sst", nextIngest)
		nextIngest++
		fs := cur.opts.FS
		var wable objstorage.Writable
		if ext {
			// Named once per run: the store outlives boots, and Pebble
			// knows an external backing by its name.
			path = fmt.Sprintf("ext-%d.sst", m.extObjs)
			m.extObjs++
			obj, err := c.ext.CreateObject(path)
			if err != nil {
				fail("external ingest: create %s: %v", path, err)
				return
			}
			wable = objstorageprovider.NewRemoteWritable(obj)
		} else {
			f, err := fs.Create(path, vfs.WriteCategoryUnspecified)
			if err != nil {
				if !c.cor.diskErr(err) {
					fail("ingest: create %s: %v", path, err)
				}
				return
			}
			wable = objstorageprovider.NewFileWritable(f)
		}
		wr := sstable.NewWriter(wable, cur.opts.MakeWriterOptions(0, cur.TableFormat()))
		var err error
		step := 1
		if sfxV > 0 {
			step = 4
		}
		for k0 := lo; k0 < hi && err == nil; k0 += step {
			k, fk := k0, m.key(k0) // the model's key, the file's key
			if sfxV > 0 {
				k = k0 + sfxV // the bare key, read with version sfxV
			}
			if ext {
				fk = fk[1:]
			}
			switch x := r.IntN(4); {
			case x < 2:
				id := m.newValue(k, valueSize())
				mb.ops = append(mb.ops, w1Op{kind: 's', key: k, id: id})
				names = append(names, fmt.Sprintf("k%03d=%d", k, id))
				err = wr.Set(fk, m.value(id))
			case x == 2:
				mb.ops = append(mb.ops, w1Op{kind: 'd', key: k})
				names = append(names, fmt.Sprintf("del k%03d", k))
				err = wr.Delete(fk)
			}
		}
		if cerr := wr.Close(); err == nil {
			err = cerr
		}
		if err != nil || len(mb.ops) == 0 || (excise && len(mb.ops) == 1) {
			if ext {
				_ = c.ext.Delete(path)
				if err != nil {
					fail("external ingest: write %s: %v", path, err)
				}
				return
			}
			_ = fs.Remove(path)
			if err != nil && !c.cor.diskErr(err) {
				fail("ingest: write %s: %v", path, err)
			}
			return
		}
		mb.name = fmt.Sprintf("ingest[%s]", strings.Join(names, " "))
		m.batches = append(m.batches, mb)
		cur.opts.private.dstIngestSeqNum = func(s base.SeqNum) { mb.seq = s }
		var stats IngestOperationStats
		switch {
		case excise && efos && (withEFOS || r.IntN(2) == 0):
			// An eventually file-only snapshot over the span, made just
			// before the excise, read after it.
			// The snapshot's range reaches past the excise, and a write
			// there leaves a memtable it must read, which the excise itself
			// doesn't overlap: the excise must still wait for its flush (so
			// the snapshot becomes file-only before the excise cuts the
			// LSM), as ingest.go's exciseOverlapBounds explains.
			sp := [2]int{max(0, lo-1-r.IntN(4)), min(c.keys, hi+1+r.IntN(4))}
			var outside []int
			for k := sp[0]; k < sp[1]; k++ {
				if (k < lo || k >= hi) && k >= c.sdBand {
					outside = append(outside, k)
				}
			}
			writeKey := -1
			if len(outside) > 0 {
				writeKey = outside[r.IntN(len(outside))]
			}
			// A flush first, so the span's data is in sstables (what an
			// excise cuts) and no memtable overlaps the excise itself (which
			// would make it wait anyway).
			if err := cur.Flush(); err != nil && !c.cor.diskErr(err) {
				fail("flush before an excise under a snapshot: %v", err)
				return
			}
			efosOnce(lo, [][2]int{sp}, writeKey, func() {
				stats, err = cur.IngestAndExcise(context.Background(), []string{path}, nil, nil, KeyRange{Start: m.key(lo), End: m.key(hi)})
				if err == nil {
					excised = append(excised, [2]int{lo, hi})
				}
			})
			if err == nil {
				excised = excised[:len(excised)-1] // appended again below
			}
		case excise:
			stats, err = cur.IngestAndExcise(context.Background(), []string{path}, nil, nil, KeyRange{Start: m.key(lo), End: m.key(hi)})
		case ext:
			size, serr := c.ext.Size(path)
			if serr != nil {
				fail("external ingest: size of %s: %v", path, serr)
				return
			}
			ef := ExternalFile{Locator: w1ExtLocator, ObjName: path, Size: uint64(size),
				StartKey: m.key(lo), EndKey: m.key(hi), HasPointKey: true, SyntheticPrefix: m.key(lo)[:1]}
			if sfxV > 0 {
				ts := pointTS(sfxV)
				ef.SyntheticSuffix = dstcrdb.NewTimestampSuffix(uint64(ts/100), uint32(ts%100))
			}
			stats, err = cur.IngestExternalFiles(context.Background(), []ExternalFile{ef})
			if err == nil {
				h.Sometimes("external ingest")
				if sfxV > 0 {
					h.Sometimes("external ingest with a synthetic suffix")
					if cur.TableFormat() < sstable.TableFormatPebblev5 { // fde0deb1's precondition (targeted)
						h.Sometimes("external ingest with a synthetic suffix into row blocks")
						m.sfxRowSpans = append(m.sfxRowSpans, [2]int{lo, hi})
					}
				}
			}
		default:
			stats, err = cur.IngestWithStats(context.Background(), []string{path})
		}
		cur.opts.private.dstIngestSeqNum = nil
		switch {
		case err == nil:
			mb.acked, mb.synced = true, true
			w.Logf("model: %s -> seq %d", mb.name, mb.seq)
			h.Sometimes("ingest")
			if excise {
				h.Sometimes("ingest and excise")
				excised = append(excised, [2]int{lo, hi})
			}
			if stats.MemtableOverlappingFiles > 0 {
				if c.sig != nil {
					c.sig.overlapping++
				}
				h.Sometimes("ingest overlapping a memtable")
			} else {
				h.Sometimes("ingest straight into the LSM")
			}
		case c.cor.diskErr(err):
			// Not applied: forget it (its sequence number, if it got one, is
			// a gap).
			m.batches = slices.DeleteFunc(m.batches, func(b *w1Batch) bool { return b == mb })
			_ = fs.Remove(path)
			h.Sometimes("ingest failed with a disk error")
			return
		default:
			fail("%s: %v", mb.name, err)
			return
		}
		// C7: visible at once, shadowing what was there.
		for _, op := range mb.ops {
			if op.kind == 'r' || op.kind == 'D' {
				continue
			}
			lo := visible(cur)
			v, closer, err := cur.Get(m.key(op.key))
			states, _ := m.statesIn(lo, visible(cur))
			if err := checkGet(m, op.key, v, err, states); err != nil && !c.cor.diskErr(err) {
				fail("C7: right after %s @%d: %v", mb.name, mb.seq, err)
			}
			if closer != nil {
				closer.Close()
			}
		}
	}
	// checkpointOnce takes a checkpoint (C6), checked at the next boot.
	checkpointOnce := func() {
		flushed := r.IntN(2) == 0
		m.resolve()
		floor := m.durable
		if flushed {
			for _, b := range m.batches {
				if b.acked && b.seq != 0 && !b.ingest {
					floor = max(floor, b.end())
				}
			}
		}
		m.ckpts++
		dir := fmt.Sprintf("ckpt-%d", m.ckpts)
		var opts []CheckpointOption
		if flushed {
			opts = append(opts, WithFlushedWAL())
		}
		cur.opts.private.dstCheckpointFloor = func() base.SeqNum { return floor }
		err := cur.Checkpoint(dir, opts...)
		cur.opts.private.dstCheckpointFloor = nil
		if err != nil {
			if !c.cor.diskErr(err) {
				fail("C6: checkpoint %s: %v", dir, err)
			}
			_ = cur.opts.FS.RemoveAll(dir)
			return
		}
		ck := &w1Ckpt{dir: dir, floor: floor}
		for _, b := range m.sequenced() { // in sequence order, as w1Matches wants
			cp := *b
			cp.b = nil
			ck.batches = append(ck.batches, &cp)
		}
		*ckpts = append(*ckpts, ck)
		h.Sometimes("checkpoint")
		if flushed {
			h.Sometimes("checkpoint with a flushed WAL")
		}
		// The adversarial moment for C6: power fails as soon as it returns,
		// before anything else syncs a directory (which would commit the
		// directory journal, the checkpoint's names with it).
		if r.IntN(3) == 0 {
			h.Sometimes("power loss right after a checkpoint")
			h.Go(func(w *dst.World) {
				w.Sleep(200 * time.Millisecond)
				mach.Restart()
			})
			mach.Crash() // the calling goroutine stops here
		}
	}
	flushOnce := func() {
		life.RLock()
		if stop {
			life.RUnlock()
			return
		}
		at := visible(cur)
		if err := cur.Flush(); err == nil {
			m.markDurable(at)
			h.Sometimes("flush")
		} else if !c.cor.diskErr(err) {
			fail("flush: %v", err)
		}
		life.RUnlock()
	}
	compactOnce := func() {
		life.RLock()
		if stop {
			life.RUnlock()
			return
		}
		lo := r.IntN(c.keys)
		hi := lo + 1 + r.IntN(c.keys-lo)
		if err := cur.Compact(context.Background(), m.key(lo), m.key(hi), r.IntN(2) == 0); err == nil {
			h.Sometimes("manual compaction")
		} else if !c.cor.diskErr(err) {
			fail("compact: %v", err)
		}
		life.RUnlock()
	}
	administrator := func() {
		// Coverage: each feature that's on is used soon after every boot,
		// in a random order, before fail-stops and full disks can take the
		// fault phase (a 3s phase left a third of the seeds with a feature
		// on but never reached).
		var firsts []func()
		if ckpt {
			firsts = append(firsts, func() { life.RLock(); checkpointOnce(); life.RUnlock() })
		}
		if ingest {
			firsts = append(firsts, func() { life.RLock(); ingestOnce(false); life.RUnlock() })
		}
		if ingest && efos {
			firsts = append(firsts, func() { life.RLock(); ingestOnce(true); life.RUnlock() })
		}
		if ratchets {
			firsts = append(firsts, func() { life.RLock(); ratchetOnce(); life.RUnlock() })
		}
		if admin {
			firsts = append(firsts, flushOnce, compactOnce)
		}
		r.Shuffle(len(firsts), func(i, j int) { firsts[i], firsts[j] = firsts[j], firsts[i] })
		for _, f := range firsts {
			w.Sleep(time.Duration(r.IntN(20)) * time.Millisecond)
			if stop || h.Phase() != dsttest.Faulty {
				return
			}
			f()
		}
		for !stop && h.Phase() == dsttest.Faulty {
			w.Sleep(time.Duration(5+r.IntN(100)) * time.Millisecond)
			if stop || h.Phase() != dsttest.Faulty {
				return
			}
			if ckpt && r.IntN(4) == 0 {
				life.RLock()
				checkpointOnce()
				life.RUnlock()
				continue
			}
			if ratchets && r.IntN(8) == 0 {
				life.RLock()
				ratchetOnce()
				life.RUnlock()
				continue
			}
			if ingest && r.IntN(2) == 0 {
				life.RLock()
				ingestOnce(efos && r.IntN(3) == 0)
				life.RUnlock()
				continue
			}
			switch x := r.IntN(10); {
			case x < 4 && admin:
				flushOnce()
			case x < 7 && admin:
				compactOnce()
			case x < 8 && reopen:
				life.Lock()
				if err := w1Metrics(cur, w1Masked(h, m)); err != nil {
					fail("before a clean close: %v", err)
					life.Unlock()
					return
				}
				running := len(pebbleGoroutines(mach))
				closeErr := cur.Close()
				if closeErr != nil && !c.cor.diskErr(closeErr) {
					fail("close: %v", closeErr)
					life.Unlock()
					return
				}
				closed := cur
				if closeErr != nil {
					closed = nil // a failed Close: C13 doesn't apply
				}
				if err := w1Closed(h, w, mach, m, running, "clean close", closed); err != nil {
					fail("%v", err)
					life.Unlock()
					return
				}
				d2, err := w1Open(h, w, c, mach, ev)
				if err == nil {
					if ferr := m.checkFormat(d2, "after a clean reopen"); ferr != nil {
						fail("%v", ferr)
						life.Unlock()
						return
					}
				}
				if err != nil {
					fail("C3: reopen after a clean close: %v", err)
					life.Unlock()
					return
				}
				cur = d2
				got, _, err := readAll(cur, m)
				switch {
				case c.cor.diskErr(err):
				case err != nil:
					fail("after a clean reopen: %v", err)
				default:
					// A Close that failed (a WAL write hit a disk error) may
					// lose acknowledged unsynced writes, like a kill; one
					// that succeeded loses nothing acknowledged.
					m.resolve()
					var all base.SeqNum
					for _, b := range m.batches {
						if b.acked && b.seq != 0 && !b.ingest {
							all = max(all, b.end())
						}
					}
					s, err := m.recoverAt(got, visible(cur), true)
					switch {
					case err != nil:
						fail("after a clean reopen: %v", err)
					case closeErr == nil && s < all:
						fail("C2: a clean close and reopen lost acknowledged writes: recovered the batches below %d, acknowledged up to %d", s, all)
					case closeErr != nil && s < all:
						h.Sometimes("a failed close lost unsynced writes")
					}
				}
				h.Sometimes("clean reopen")
				life.Unlock()
			}
		}
	}
	for i := range c.writers {
		wg.Go(w, func() { writer(i) })
	}
	for range c.readers {
		wg.Go(w, reader)
	}
	wg.Go(w, administrator)
	wg.Wait()
	if failed {
		return
	}
	err := w1Quiet(h, w, mach, m, cur, c)
	if err == nil {
		err = ev.sdCheck()
	}
	done(err)
}

// filterGet keeps the candidate states a Get's result agrees with; a
// disk error keeps them all.
func filterGet(m *w1Model, k int, v []byte, err error, cands [][]uint32) ([][]uint32, error) {
	if m.cor.diskErr(err) {
		return cands, nil
	}
	var kept [][]uint32
	for _, c := range cands {
		if checkGet(m, k, v, err, [][]uint32{c}) == nil {
			kept = append(kept, c)
		}
	}
	if len(kept) == 0 {
		return cands, checkGet(m, k, v, err, cands)
	}
	return kept, nil
}

func checkGet(m *w1Model, k int, v []byte, err error, states [][]uint32) error {
	var id uint32
	switch {
	case errors.Is(err, ErrNotFound):
	case m.cor.diskErr(err):
		return nil
	case err != nil:
		return fmt.Errorf("get k%03d: %v", k, err)
	default:
		var derr error
		if id, derr = m.decode(k, v); derr != nil {
			return derr
		}
	}
	var held []uint32
	for _, s := range states {
		if s[k] == id {
			return nil
		}
		held = append(held, s[k])
	}
	return fmt.Errorf("read k%03d = %d, the model held %v (%s)", k, id, slices.Compact(held), m.whoWrote(id))
}

// w1Quiet checks the state, then liveness (C8): writes, a flush and a
// full manual compaction finish within a bound, and Close returns; then a
// reopen and a synced probe that the final power loss must keep.
func w1Quiet(h *dsttest.Harness, w *dst.World, mach *dsttest.Machine, m *w1Model, d *DB, c w1cfg) error {
	check := func(when string) error {
		got, seq, err := readAll(d, m)
		// A read the faulty phase failed may still be in flight (a table
		// open another reader shares): it surfaces once, and a retry reads.
		for attempt := 0; c.cor.diskErr(err) && when == "at the start" && attempt < 50; attempt++ {
			h.Sometimes("quiet run: a read failed by the faulty phase surfaced")
			w.Sleep(100 * time.Millisecond)
			got, seq, err = readAll(d, m)
		}
		if err != nil {
			return fmt.Errorf("quiet run, %s: %v", when, err)
		}
		if want := m.stateAt(seq); !slices.Equal(got, want) {
			return fmt.Errorf("C4: quiet run, %s: read %s, want %s", when, m.describe(got), m.describe(want))
		}
		return nil
	}
	if err := check("at the start"); err != nil {
		return err
	}
	done := dst.MakeChan[error](w, 1)
	w.Go(func() {
		for i := range min(c.keys-c.sdBand, 10) {
			k := c.sdBand + i // never the SingleDelete band
			b := d.NewBatch()
			id := m.newValue(k, 64)
			mb := &w1Batch{name: fmt.Sprintf("quiet k%03d=%d", k, id), ops: []w1Op{{kind: 's', key: k, id: id}}, b: b}
			m.batches = append(m.batches, mb)
			b.Set(m.key(k), m.value(id), nil)
			if err := b.Commit(NoSync); err != nil {
				done.Send(fmt.Errorf("C8: quiet run: commit: %v", err))
				return
			}
			mb.seq, mb.acked, mb.b = batchSeq(b), true, nil
			b.Close()
		}
		at := visible(d)
		if err := d.Flush(); err != nil {
			done.Send(fmt.Errorf("C8: quiet run: flush: %v", err))
			return
		}
		m.markDurable(at)
		if err := d.Compact(context.Background(), m.key(0), m.key(c.keys), false); err != nil {
			done.Send(fmt.Errorf("C8: quiet run: compact: %v", err))
			return
		}
		done.Send(nil)
	})
	// 60s, plus the time the machine was held up in it (none, as stalls
	// end with the fault phase, unless that changes).
	var err error
	start, timedOut := w.Now(), true
	for timedOut {
		wait := start.Add(60*time.Second + w1Held(mach, start, w.Now())).Sub(w.Now())
		if wait <= 0 {
			break
		}
		dst.Select(w,
			dst.OnRecv(done, func(e error, _ bool) { err, timedOut = e, false }),
			dst.OnRecv(w.After(wait), func(time.Time, bool) {}),
		)
	}
	if timedOut {
		return errors.New("C8: quiet run: writes, a flush and a compaction didn't finish within 60s")
	}
	if err != nil {
		return err
	}
	if err := check("after the flush and compaction"); err != nil {
		return err
	}
	if err := d.CheckLevels(nil); err != nil {
		return fmt.Errorf("C10: quiet run: CheckLevels: %v", err)
	}
	if err := w1Metrics(d, w1Masked(h, m)); err != nil {
		return fmt.Errorf("quiet run: %v", err)
	}
	running := len(pebbleGoroutines(mach))
	if err := d.Close(); err != nil {
		return fmt.Errorf("C8: quiet run: close: %v", err)
	}
	if err := w1Closed(h, w, mach, m, running, "quiet run, close", d); err != nil {
		return err
	}
	d2, err := Open("db", c.options(w, h, mach, nil))
	if err != nil {
		return fmt.Errorf("C3: quiet run: reopen: %v", err)
	}
	d = d2
	if err := check("after a clean reopen"); err != nil {
		return err
	}
	b := d.NewBatch()
	pk := c.sdBand // never the SingleDelete band
	id := m.newValue(pk, 64)
	mb := &w1Batch{name: fmt.Sprintf("probe k%03d=%d", pk, id), ops: []w1Op{{kind: 's', key: pk, id: id}}, b: b}
	m.batches = append(m.batches, mb)
	b.Set(m.key(pk), m.value(id), nil)
	if err := b.Commit(Sync); err != nil {
		return fmt.Errorf("quiet run: synced probe: %v", err)
	}
	mb.seq, mb.acked, mb.synced, mb.b = batchSeq(b), true, true, nil
	m.markDurable(mb.seq + 1)
	b.Close()
	return nil
}

// w1ExtLocator names the run's external object store (w1cfg.ext).
var w1ExtLocator = remote.MakeLocator("ext")

// w1Merger's Merge result is the newest operand: order-sensitive (merging
// in the wrong order picks an older one), and a result the model decodes
// as the write it came from.
var w1Merger = &Merger{
	Name: "w1.newest",
	Merge: func(key, value []byte) (ValueMerger, error) {
		return &w1Newest{v: slices.Clone(value)}, nil
	},
}

type w1Newest struct{ v []byte }

func (n *w1Newest) MergeNewer(value []byte) error { n.v = slices.Clone(value); return nil }
func (n *w1Newest) MergeOlder(value []byte) error { return nil }
func (n *w1Newest) Finish(includesBase bool) ([]byte, io.Closer, error) {
	return n.v, nil, nil
}

// w1Faults are the faults W1 runs under: crashes (power loss and kills),
// torn writes, holes, unordered directory changes and power loss inside
// I/O; disk errors (full disks, EIO on fsync, writes, reads, directory
// operations, directory fsyncs and closes); and gray failure, for the
// disk stalls (100ms to 30s, ending with the fault phase), slow disks and
// a slow machine's short stalls (the network kinds don't apply to one
// machine).
var w1Faults = fault.Enable("host.power-loss", "process.kill", "disk.full", "disk.errors", "points.latency").Enable(faults.Disk...).Enable(faults.Gray...)

// w1Recovery is the recovery phase: long enough for C8's quiet run on a
// slow disk (Gray: fsyncs 10 to 100 times slower, up to about 200ms on
// average, and slow disks stay slow), which takes dozens of fsyncs. With
// 3s, 7 of 300 seeds with a slow disk failed C8 only for time; with 30s
// they pass, and a sweep takes no longer (idle simulated time is free).
const w1Recovery = 30 * time.Second

// TestDSTW1 is the contract workload's sweep (50 seeds: the quick tier).
func TestDSTW1(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 50, Faults: w1Faults, FaultPhase: 3 * time.Second, RecoveryPhase: w1Recovery}, w1)
}
