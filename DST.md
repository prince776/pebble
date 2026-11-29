# Deterministic simulation testing of Pebble

This fork (`prince776/pebble`, branch `dst`, from upstream `4b082f41`,
2026-04-10) is meant to run Pebble under
[go-dst-kit](https://github.com/prince776/go-dst-kit): every goroutine,
lock, timer, clock read, random draw and file operation Pebble makes goes
through a `*dst.World`, real in production and simulated in tests, so a
run is decided by its seed and any failure replays exactly.

## Summary (2026-11-29: the adoption, closed out)

Pebble runs on a World end to end: the migration (section 10, a
dstmigrate pass plus `.dstmigrate/manual.py`), one workload, W1, with
checks C1–C16, 36 plants, crash, kill, disk, directory, second-disk, WAL
failover and silent-corruption faults (sections 11 and 16–29), and a
guided-exploration round (section 31). Each fix is a `dstbugs` switch
whose off path is the original code; the known ones are `knownFixes` in
dst_plants_test.go, and a sweep runs with all of them on.

**Findings.** "Same on master" means the code is unchanged on upstream
f546ea14 or later; a test fails without its switch and passes with it.

| # | What (kind) | Upstream | Fix switch | Test | Found by |
|---|---|---|---|---|---|
| F1 | blob writer Aborts after a failed Finish: nil-pointer panic (crash) | none found; same on master | blob-abort-after-finish | — (W1 seeds) | checkpoint 3 sweeps |
| F2 | CheckLevels ignores iter.Error: EIO reported as corruption (error handling) | none found | checklevels-iter-error | — | checkpoint 3 sweeps |
| F3 | failed blob rewrite leaks its FileRewriter; Evict panics (leak, crash) | none found | blob-rewrite-abort | — | checkpoint 3 sweeps |
| F4 | Open trusts an unsynced MANIFEST after a failed fsync (durability) | none found | open-trusts-unsynced-manifest | TestOpenAfterFailedManifestSyncLosesNothing | checkpoint 3 sweeps (seed 93) |
| F5 | IngestAndExcise not atomic to readers (consistency) | none open (#6085 related, closed) | excise-wait-for-publish | TestIngestAndExciseIsAtomicToReaders | checkpoint 4 sweeps |
| F6 | checkpoint before the first version edit has an empty MANIFEST | open #6254 | checkpoint-empty-manifest | TestCheckpointAfterFailedOpen | checkpoint 4 sweeps |
| F7 | failed flush retried with no backoff (hot loop) | open #6139 | background-backoff | — (C12 plant) | checkpoint 4 sweeps |
| F8 | excise can make a negative unreferenced value size (accounting) | open #5064 | excise-blob-refs-within-original | TestExciseKeeps…BelowValueSize (2) | checkpoint 4 sweeps |
| F9 | checkpoint drops a NoSync batch, keeps a later ingest (consistency) | open #6255 | checkpoint-flush-wal-after-capture | — (W1 C6 strict) | checkpoint 4 sweeps |
| F10 | syncingFile.Close leaks the fd when its sync fails (leak) | none found | syncing-close-always-closes | TestFailedFlushLeaksNoFile | the C13 open-file check |
| F11 | copyCheckpointOptions leaks the OPTIONS fd on error (leak) | open #6197 | checkpoint-options-close-on-error | TestFailedCheckpointLeaksNoFile | the C13 check |
| F12 | ZombieCount can go negative (metrics) | none found | zombie-memtables-count-memtables | TestZombieMemtablesNeverNegative | checkpoint 4 sweeps |
| F13 | marker durable before its MANIFEST (durability; DB and checkpoint) | #5825, fixed after the base (79b311b8, 15b500fb) | manifest-durable-before-marker, checkpoint-manifest-… (backports) | — | step 2: unordered directory changes |
| F14 | Open's error path closes the file cache under a running compaction (crash) | none found | open-error-waits-for-background-work | TestOpenErrorWaitsForCompactions | step 2: directory-op errors |
| F15 | excise bounds check drops data on a read EIO (data loss) | none found | excise-bounds-check-iter-error | TestExciseKeepsDataOnReadError | step 2: timed failures |
| F16 | checkpoint leaks marker handles on a failed Move (leak) | fixed after the base (4e40d1dc) | checkpoint-close-markers-on-error (backport) | TestFailedCheckpointMarkerLeaksNoFile | the C13 check |
| F17 | Marker.Move can leave no marker after a crash (durability) | none found | marker-durable-before-removing-old | TestMarkerMoveKeepsAMarker (2) | step 2: unordered directory changes |
| F18 | WaitForFileOnlySnapshot ignores its context (hang) | none found | efos-wait-honors-context | TestEFOSWaitHonorsContext | §18 EFOS workload |
| F19 | checkpoint of a WALDir DB won't open (availability) | none found | checkpoint-drops-wal-dir | TestCheckpointOfWALDirOpens | §19 second disk |
| F20 | failover WAL init leaks on three error paths (leak) | none found | failover-init-closes-on-error | TestFailedFailoverOpenLeaksNoFile | §19 WAL failover |
| F21 | a stuck failover WAL blocks commits forever (hang) | none found | failover-fail-stops-when-stuck | TestFailoverRecoversAfterBothDirsFail | §19 WAL failover |
| F22 | EFOS Get drops a blob value's read error (silent wrong value) | none found | efos-get-value-error | TestEFOSGetReportsValueError | §18/§22 reads |
| F23 | compaction loses its inputs on a range-key read error (data loss) | none found | compaction-first-checks-error | TestCompactionKeepsDataOnReadError | §24 range keys |
| F24 | catalog write error duplicates a record (invariants-only reopen failure) | none (#2894 similar) | catalog-rotates-after-write-error | TestCatalogWriteErrorWritesNoDuplicate | §28 external ingest |
| F25 | Open builds on an unsynced MANIFEST tail (fsyncgate; durability) | #984, closed stale | open-writes-new-manifest | TestOpenDoesNotBuildOnAnUnsyncedManifest | F4's root, a second way |
| F26 | a checkpoint's catalog is deleted by its first rotation (availability) | none found | catalog-checkpoint-keeps-numbering | TestCheckpointCatalogSurvivesReopens | §28 external ingest |
| F27 | WAL corruption in its last block read as a torn tail (silent loss) | new | wal-corruption-scans-own-block | TestWALCorruptionInLastBlockIsReported (+ torn-tail) | §29 corruption |
| F28 | WAL created before a format ratchet lacks sync chunks | open #6268 (known, no fix) | — (masked) | — | §29 corruption |
| F29 | MANIFEST corruption undetected (silent loss) | #4560 | manifest-corruption-checks-later-records | TestManifestCorruptionIsReported (+ torn-tail) | §29 corruption |
| F30 | SingleDelete elision panics on a read error (crash) | new; same on master | compaction-elision-returns-read-error | TestCompactionElidingSingleDeleteReturnsReadError | §30 rescore |
| F31 | failed Open leaks the failover LogWriter (leak) | new; same on master | open-error-closes-wal-writer | TestFailedOpenClosesFailoverWAL | §30 rescore |
| F32 | table stats spin forever on a corrupt blob file (livelock) | new; same on master | table-stats-skips-corrupt-blob | TestTableStatsFinishWithCorruptBlobFile | §30 corrupt half |
| F33 | failed blob rewrite never reported, retried at once (livelock) | new; same on master | blob-rewrite-reports-failure | TestBlobRewriteOfCorruptFileIsReported | §30 corrupt half |
| F34 | failed catalog load leaks the data directory handle (leak) | new; same on master | catalog-open-closes-on-error | TestFailedCatalogLoadLeaksNoFile | **guided exploration** (§31) |
| F35 | checkpoint under WAL failover misses records moved to a later segment (consistency; F9's second path) | comment for #6255 | checkpoint-lists-wal-after-sync | TestCheckpointUnderWALFailoverHoldsAPrefix | §31: plain sweeps' C6-strict class |
| F36 | failed MANIFEST close leaks the marker's directory handle (leak) | new; same on master | version-set-close-closes-marker | TestCloseWithFailedManifestCloseLeaksNoFile | §31: a plain find in the fde0deb1 cells |
| F37 | a failed catalog marker Move removes the catalog file the marker may name: the DB never opens again (availability) | new; same on master | catalog-keeps-file-on-marker-error | TestCatalogMarkerErrorKeepsTheDBOpenable | **guided exploration** (§31, a fork of 4772) |
| F38 | the catalog's Checkpoint leaks its marker's handle on a failed Move or SyncDir (leak) | Move path: 4e40d1dc's catalog.go half (backported); SyncDir path: new, still on master | catalog-checkpoint-closes-marker | TestCatalogCheckpointMarkerErrorLeaksNoFile | **guided exploration** (§31, a fork of 4660) |

Backports of upstream fixes after the base: f546ea14 (#6253,
compaction-keeps-value-error), 47a8eb6e (excise-seqnum-to-apply), and
d9a912e8 with 077bb4f9 (catalog-durable-before-marker). #6229 (open
upstream) has a test, `TestRecordQueuePushKeepsItsEntry`, and a candidate
fix, record-queue-push-clears-first.

**The blind benchmark (section 13, rescored in section 30):** found 7 of
13 (one in part) against 0 at the frozen baseline; reachable but not hit
3 (47a8eb6e, #6229, fde0deb1); not applicable or not a bug 3.

**Guided exploration (section 31).** On the five common plants it ties
plain (1083 against 1188 runs to the first find over four first seeds; 7
of 20 finds were forks, three of them clearly sooner). At the rare end,
its finds are F34, F37 and F38, real bugs no plain sweep of the same
windows hit (F37 and F38 in the last round of cells, after the near-miss
marker changed what it steered by).
Two lessons beyond memberlist's saturated quantity: #6229 is outside
search (a one-push window, not a capped state: lifting the caps made the
quantity climb from 77 to 6465 and still can't steer the last push), and
fde0deb1 needs a probe inside one block's suffix gap (guidance doubled
the runs that reach its precondition, and a near-miss marker was reached
in 48 guided runs but never forked from: about 2.5% of forks anchor on a
marker at all, spread over about 100 markers; a library question, a
marker priority, is with Prince).

**Upstream drafts (section 27, none posted):** F23, F25 (on #984), F26,
F27, F29 (on #4560), F34, F35 (on #6255), F36, F37, F38, and #6229's test
and fix.

**Open:**
- Seed 2130 (C1, an acknowledged synced excise-ingest lost; WAL on its
  own disk, after a failed Open): open, §30.
- Nondeterministic seeds 53, 113, 150, 365, 430, 703, 956: Pebble-side
  data with identical draws and yields (seed 430 traced in §31; not the
  GC, not per-P pools, not the harness's maps); next step written there.
- Parked seed 1834 ("Release called on a BufferPool with in-use
  buffers"), possibly the blob-rewrite path of F33 (a hypothesis).
- F1, F2, F3, F7, F9, F13 have W1 seeds and plants but no plain unit test.
- dstlint's 13 standing hits (pooled values holding a dst.Chan or
  Timer, a test fixture's package-level dst.Once): reviewed when the
  migration was built, not re-reviewed this round.

Blind rule (kept through checkpoint 4): Pebble's history after the base,
its issues and its PRs were not read until the benchmark list was
released.

## 1. What Pebble looks like to a simulator (from reading the base)

**I/O.** Every file operation goes through `vfs.FS` (`Options.FS`,
`WALFailover.Secondary.FS`). Outside `vfs/default_*.go` there is no `os`
file I/O in the engine (only `os.Exit` in two invariants-build
finalizers). So the disk is one adapter: a `vfs.FS` over `dst.FS`.
`vfs.FS` needs, beyond what `dst.FS` has: `Link` (checkpoints and ingest,
through `LinkOrCopy`, which copies when Link fails with anything but
exist/not-exist/permission), `Lock` (fcntl-style; flock-style
`dst.LockFile` is close enough for one process per directory),
`ReuseForWrite` (WAL recycling: rename, then write over the old bytes
without truncating), `OpenDir`+`Sync`, `SyncTo`/`SyncData`/`Preallocate`/
`Prefetch`/`Fd`, `GetDiskUsage` (`MemFS` returns `ErrUnsupported`; the
engine doesn't call it).

**Pebble's own simulated disk (reference).** `vfs.MemFS` with
`NewCrashableMem` + `CrashClone{UnsyncedDataPercent, RNG}`: each unsynced
4KB block of a file, and each unsynced directory entry, survives
independently. So Pebble's tests already assume page-granular,
out-of-order write-back inside a file (holes, and in a recycled WAL the
hole shows the old file's bytes) and independent directory entries.
go-dst-kit's simfs keeps a per-file prefix plus one torn write and an
ordered directory journal: harsher in no respect here, weaker in the
first. `errorfs` injects errors by a DSL (metamorphic injects only read
errors) and latency with real `time.Sleep`. `vfs.OnDiskFull` (ENOSPC
callback, sync.Cond) and `vfs.WithDiskHealthChecks` (two goroutines,
tickers, `crtime`) are production middleware; `Open` applies neither
when `Options.FS` is set.

**Goroutines the engine starts.** flush (`go d.flush()`), compactions
(`go d.compact`, incl. delete-only and download), table stats collector,
ingest's `validateSSTables`, `maybeScheduleCompactionAsync` from
iterators, the compaction scheduler's `periodicGranter` (ticker), the
delete pacer, the file cache's `releaseLoop`, `record.LogWriter`'s
flush loop (sync.Cond + `time.AfterFunc` sync timer), the row-block
sstable writer's write queue (row formats only), the suffix rewriter,
WAL failover's prober and monitor (own `stopper` with `wg.Go` and its
own `timeSource`), `metricsutil` and `inflight` timers, disk-health
goroutines; remote-storage pieces (shared cache, objiotracing) are off
unless configured.

**Time.** `time.Now` mostly behind `opts.private.timeNow`;
`crtime.NowMono` (CockroachDB's crlib) at 64 sites, some only metrics,
some behaviour (delete pacing, LogWriter idle/sync timing, problem
spans, failover latency); tickers and AfterFuncs as above.

**Sync.** `sync.Mutex` everywhere (`d.mu` released around I/O), `sync.Cond`
(`d.mu.compact.cond`, flusher), `*sync.WaitGroup` passed across packages
(a batch's commit wait goes into `record`'s sync queue), a lock-free
commit queue with **`runtime.Gosched` spin loops** (`commit.go` x2,
`internal/cache/clockpro.go`): under the simulator a spin holds the baton
and never ends.

**Randomness.** Global `math/rand` that changes behaviour: skiplist
heights (`arenaskl`: memtable arena use, so flush timing), `batchskl`
seed, iterator read sampling (read-triggered compactions), compressor
sampling seed, and in invariants builds `invariants.Sometimes` (44
sites: Pebble's own BUGGIFY) and buffer mangling.

**Other nondeterminism.** `sync.Pool` (allocation only, expected
harmless; the determinism check will say); invariants finalizers that
`os.Exit(1)` on an unclosed DB or memtable, which a crashed (abandoned)
DB would trigger at GC; manual (cgo) memory for memtables and the block
cache, which an abandoned DB leaks: sims build with `CGO_ENABLED=0`
(Go-allocated, GC-reclaimed; also pure-Go zstd).

**Error handling.** `Logger.Fatalf` on a failed WAL write/sync ("fatal
commit error"), failed MANIFEST flush/sync/CURRENT, failed new WAL:
fail-stop, which is fsyncgate-safe; other Fatalfs are invariant
violations. Background flush/compaction errors are retried.

**Existing crash tests.** `TestDBCompactionCrash`,
`TestCrashDuringOpenRandomized`, `TestWALFailoverRandomized` (via
`runRandomizedCrashTest`: synced batches must survive a CrashClone with
50% unsynced data; no prefix check for NoSync), `TestDBWALRotationCrash`,
`TestCrashDuringManifestWrite_LargeKeys`, the metamorphic test's
`dbRestartOp` (CrashClone with 0% unsynced, between ops). All run on
the real scheduler with wall-clock seeds, so a failure rarely replays;
none injects power loss inside an I/O call, torn writes, kills, ENOSPC,
or EIO on writes/fsyncs; none checks the NoSync prefix.

**Contract (docs).** `WriteOptions.Sync`: "Setting Sync is required for
durability... If false, and the process or machine crashes, then a
recent write may be lost" (buffered in the process, so even a kill may
lose it). `LogWriter.Close` syncs (DB.Close's doc promises nothing about
durability). Ingest, excise and flush install through a synced
MANIFEST. Checkpoint copies/links files and syncs.

## 2. Proposal (a): Pebble on a World

- `Options.World *dst.World` (nil: a package-level real World; production
  unchanged). Pebble keeps `vfs.FS` for I/O: in production the World
  supplies only goroutines, time, sync and rand, so no path rooting
  (unlike rosedb).
- Fork package `vfs/dstvfs`: `vfs.FS` over `dst.FS` (Pebble-specific, so
  in the fork). Create = remove + O_EXCL (a fresh inode, as Pebble
  requires with hard links); ReuseForWrite = rename + open without
  truncation; List from an open directory's `ReadDir` (seeded order, not
  sorted); Lock = `dst.LockFile`; Link = `dst.Link` (gap 2); SyncTo does
  nothing and returns false (legal: "no persistence guarantee");
  SyncData = Sync; Prefetch/Preallocate no-ops; Fd = InvalidFd. A
  contract test runs the same checks against `vfs.Default` and the
  adapter.
- Migration by `dstmigrate` plus a scripted `.dstmigrate/manual.py`
  rerunnable from `4b082f41` (as raft and rosedb). World expressions by
  receiver (`DB=$.opts.World`, LogWriter from `LogWriterConfig.World`,
  wal managers from `wal.Options.World`, sstable writers from
  `WriterOptions.World`, file cache and block cache from their
  constructors, which the DB calls with its World when it creates them).
- Order:
  1. Stage A (a DB on a World): root `pebble`, `record`, `wal`
     (standalone manager), `internal/cache`, `internal/genericcache`,
     `internal/deletepacer`, `objstorage/objstorageprovider`,
     `sstable` (write queue), `internal/manifest`, `ackseq`, `inflight`,
     `problemspans`, `metricsutil`, skiplists' and the iterator's rand;
     tests of those packages migrated with `-tests -test-world`.
  2. Stage B: WAL failover (prober, monitor, its timeSource),
     `vfs` disk-health and disk-full wrappers (Cockroach runs both).
  3. Deferred: remote/shared storage (`objstorage/remote`, shared cache)
     behind a fake with `dst.Call` points; `replay`, `tool`, `cmd`,
     `metamorphic` stay unmigrated (they're drivers, run on the real
     World).
- `go.mod`'s `go 1.25.3` becomes `go 1.25.0` (go1.25.0 refuses it;
  verified the base builds with the lowered directive).
- Checkpoint 2 gate: `go test -tags invariants ./...` on the base and on
  the migrated tree, compared test by test from `go test -json`. That
  suite is long; I'll time it and announce before running.

## 3. Proposal (b): faults

Inside the contract (one machine; the DB and its callers in one process):

| Fault | Why it's in | go-dst-kit |
|---|---|---|
| Interleavings (uniform, PCT) of foreground ops with flush, compaction, ingest, WAL flush loop | engine is concurrent | yes |
| Power loss: unsynced data lost, first lost write torn, power loss inside a write/sync/dir op, harsh or ordered write-back | Sync contract, recovery | yes |
| Kill (process dies, page cache kept) | the common crash | yes |
| Out-of-order write-back within a file (page holes; size past data reads zeros; in a recycled WAL a hole shows old bytes) | Pebble's own MemFS models it; ext4 writeback/XFS do it | **no** (gap 3) |
| Hard links (checkpoint, ingest) with directory-entry durability | Pebble on Linux links, doesn't copy | **no** (gap 2) |
| Disk full (ENOSPC), cap lifted in recovery | `OnDiskFull` exists for it; liveness | yes |
| EIO on fsync with Linux semantics; EIO on read/write | Fatalf paths, retries | yes |
| Slow disks; disk stalls of 100ms-seconds on one directory | WAL failover's purpose, write stalls | slow yes; stalls via fault-point latency in the adapter (no library change) |
| WAL secondary directory | failover | a second directory on the same simulated disk, stalled independently |
| `invariants.Sometimes` (Pebble's buggify) | legal rare paths | via World rand (gap 5) |

Outside: data damaged at rest, misdirected writes, a lying fsync,
another process writing the directory, renames that fail, a failed
fsync's pages later evicted (reads seeing old data; real on Linux, not
modelled yet: noted), a disk that never frees space. Network and remote
storage: out until remote storage is in scope (then fake object store
with `dst.Call`).

## 4. Proposal (c): workloads and checks

**Contract workload (W1)**, one machine, model outside it. Per seed:
memtable 64KB-1MB, small L0 thresholds and target file sizes, cache
small, compaction concurrency 1-4, WAL recycling on/off,
`WALBytesPerSync`/`BytesPerSync`, a format version (min supported to
newest), value separation on/off, default merger, WAL failover on/off
(stage B). Features (`h.Feature`) for each action class.

- Writers (1-3): Set, Delete, SingleDelete (only where the model allows),
  DeleteRange, Merge, range keys (newer formats), batches of 1-20,
  committed Sync / NoSync / `ApplyNoSyncWait`+`SyncWait`; indexed
  batches read back.
- Admin (1): Flush, AsyncFlush, Compact(span), Ingest and
  IngestAndExcise (sstables built with `sstable.Writer` on the simulated
  disk), Excise, Checkpoint (later opened and checked), LogData+Sync,
  clean Close and reopen, RatchetFormatMajorVersion.
- Readers (0-3): Get, iterators (both directions, bounds, SeekGE/LT,
  SeekPrefixGE, NextPrefix), snapshots held across flushes and
  compactions.
- Order: the tests live in package `pebble` (white box) so the model is
  exact under concurrent writers: a batch's `SeqNum()`, an ingest's
  seqnum from `TableIngestInfo.GlobalSeqNum`, a snapshot's seqnum. A
  batch that crashed mid-commit is judged by the seqnum it got (or none).
- Run: fault phase 5s, recovery phase: quiet run, full check, a synced
  probe, a final power loss, reopen, check again.

**Metamorphic under simulation (W2, after W1).** Reuse
`metamorphic`'s generator and key manager (they know the legal op
sequences: single deletes, range keys, excise, external files) and its
executor: run a generated sequence in a simulated World with
interleavings, latency, stalls, disk errors on reads (as upstream
does), and `dbRestartOp` as a real simulated power loss, and compare
its history with the same ops run fault-free. That reuses the oracle
Pebble already trusts, while the seed drives the background work.
Feasibility depends on migrating `metamorphic`'s executor (uses os,
time, rand, errgroup); I'll report before committing to it.

**Checks** (each with a planted bug behind `-tags dstbugs`; a check
whose only failure is a real bug counts as shown once its fix passes):

| # | Check | When | Planted bug it must catch |
|---|---|---|---|
| C1 | Acked durable writes survive: Sync commits, SyncWait, Flush, Ingest/Excise, LogData+Sync | every restart | `wal-sync-noop` (LogWriter reports a sync it didn't do); `ingest-manifest-nosync` |
| C2 | Recovery prefix: recovered state = model after exactly the batches with seqnum < S, for some S ≥ the durable floor (no gaps, whole batches) | every restart | `wal-drop-record` (a record skipped while later ones are written); `replay-past-corruption` (recovery skips a bad chunk and goes on); `replay-partial-batch` |
| C3 | Open succeeds after every crash (retrying on ENOSPC/EIO), no panic | every boot | `strict-tail` (a torn/zeroed tail treated as corruption) |
| C4 | Live reads = model: Get and iterators at a snapshot exactly; without one, state(S) for an S between visible-at-start and visible-at-end | each read | `snapshot-off-by-one`; `iter-skips-memtable-tombstone` |
| C5 | Iterators ordered, in bounds, Next/Prev consistent | each scan | `seekge-skips-equal` |
| C6 | Checkpoint opens after later power loss and holds a prefix including everything acked before it started | after each checkpoint, at end | `checkpoint-no-dir-sync` |
| C7 | Ingest/excise visible at once, atomic, shadow correctly | each op | `ingest-ignores-memtable-overlap` (seqnum 0 under an overlapping memtable) |
| C8 | Liveness: after faults stop, writes, a Flush and a manual Compact finish within a bound; no permanent stall; Close returns | recovery phase | `flush-stops-retrying` |
| C9 | No leaked goroutines after Close | each Close | `close-skips-compaction-wait` |
| C10 | Pebble's own assertions (invariants build), `CheckLevels` after recovery | always / each boot | already self-failing (they panic); hand-break once |
| C11 | Fatalf only as fail-stop on an injected disk error (then a kill); any other Fatalf fails the seed | always | `fatalf-on-read-eio` |

Coverage markers (`h.Expect`): crash with a commit in flight; during a
flush; during a compaction; during an ingest; during a checkpoint;
during MANIFEST rotation; a recycled WAL reused then crashed; torn tail
recovered; NoSync writes lost (prefix shorter than acked); fail-stop on
EIO; ENOSPC in flush/compaction then recovery; a snapshot read across a
compaction; failover to secondary (stage B).

## 5. Proposal (d): what go-dst-kit lacks (each needs your OK)

1. **`w.Yield()`** (new API): a scheduling point in simulation,
   `runtime.Gosched` in the real World; dstmigrate maps
   `runtime.Gosched` to it. Pebble's commit queue spins on it. Law: a
   spinning goroutine lets the one it waits for run. (`w.Sleep(0)`
   yields in simulation but not in the real World, so it isn't a
   substitute.)
2. **Hard links** (new API, optional capability like `LockFile`):
   `dst.Link(fsys, old, new)`; real World `os.Root.Link` (Go 1.25);
   simfs: a second name for the inode, a directory-journal op. Laws:
   names share data; a link is durable only after its directory's sync.
3. **Out-of-order write-back within a file** (fault, extends
   [crash-explores]): in harsh mode a file's lost writes may leave
   page-granular holes, and its size may survive past its data (zeros).
   This is rosedb's gap 4, never built; Pebble's MemFS already assumes
   it.
4. **dstmigrate: call mappings** (tool): `-map 'crtime.NowMono=...,
   (crtime.Mono).Elapsed=...'` for adopters' own clock wrappers, instead
   of hand edits for 64 sites; and `sync.WaitGroup.Go`, `*sync.WaitGroup`
   in signatures if not already handled.
5. **Randomness and the World where no World is reachable** (design
   question, my recommendation below). Leaf code with global rand
   (skiplist heights, `invariants.Sometimes`) has no World. Options:
   (i) thread a World or a seeded source into each (skiplists via the
   memtable, batches via the DB; invariants has 44 call sites and no
   owner); (ii) `dst.Current() *World`: the calling goroutine's World,
   nil outside a simulation, found the way `dst.Mutex`/`Cond` already
   find their scheduler (`sched.CurrentTask`); misuse from a raw
   goroutine during a simulation reported, not silently real.
   Recommendation: (i) wherever an owner has the World, (ii) only for
   `invariants` (it is Pebble's buggify; without it sims must build
   without the invariants tag, losing Pebble's own assertions, or stay
   nondeterministic).

Not proposed: disk stalls in the library (the adapter does them with
`dst.Inject` latency on a per-directory point), a second disk per machine
(one disk, two directories), `GetDiskUsage`, deterministic `sync.Pool`.

## 6. Proposal (e): cost and iteration speed

- Sims build `CGO_ENABLED=0 -tags invariants` (or without invariants if
  5(ii) is declined), `GOMAXPROCS=4`.
- Tiers: quick (50 seeds, 3s fault phase, while iterating), standard
  (200+, background, before commits), long sweeps announced first. No
  per-seed number until a seed runs: rosedb's smoke ran 1,000 seeds in
  2m17s; Pebble opens a DB with caches, background goroutines and many
  more mutex scheduling points, so I expect several times that per seed
  and will profile at once (likely costs: `dst.Mutex` yields on hot
  pure-memory locks such as cache shards; if so, those that never wrap a
  World operation can stay `sync.Mutex`, each justified).
- Debug logging behind `-dst.v` / an env switch only.
- Pebble's own suite (checkpoint 2) is the expensive run; I'll measure it
  once on the base and announce it.

## 7. Suspicions from reading (before any sweep; the workload is driven by the contract, not this list)

- WAL recycling plus page-granular holes: recovery must tell a recycled
  file's old records from new ones in a hole, not only at the tail.
- Fatalf on fatal commit errors: is every acked-but-unsynced path
  covered, and does a commit that failed (error returned) never become
  visible after restart? (A2-style question: a failed Sync commit may
  legally survive; documented?)
- Read EIO turned into a corruption report (problem spans) that keeps a
  span out of compactions for good: liveness.
- ENOSPC during flush: retry loop and write stall must clear once space
  returns.
- Checkpoint links sstables but copies the WAL: a NoSync prefix in the
  checkpoint, and directory syncs of the checkpoint dir.
- `ReuseForWrite` is rename + open: a power loss between them, or the
  rename durable without the directory sync.
- The `runtime.Gosched` spins depend on another goroutine making
  progress; fine in Go, a livelock only in a simulator without gap 1.

## 8. Open questions for Prince

1. Approve gaps 1-4; choose for gap 5.
2. Contract readings: is NoSync's "a recent write may be lost" a prefix
   (I read yes: the WAL is sequential and recovery stops at the first
   bad chunk)? Is a clean `Close` a sync (implementation yes, docs
   silent; rosedb's decision was "no")?
3. W2 (metamorphic under simulation) after W1, or not at all?
4. Stage B (WAL failover, disk-health and disk-full wrappers) in the
   first round, or after the first baseline?

## 9. Decisions (coordinator, 2026-11-28)

1. Library additions 1-4 and the randomness question (5): with Prince,
   pending. No go-dst-kit change until then.
2. NoSync: the recovered state is a prefix of the commit order by
   seqnum, with no gaps (as rosedb).
3. A clean Close is not a sync in the checks (as rosedb). Note: the
   implementation does sync (`LogWriter.Close` syncs the WAL). A
   stronger check that NoSync writes survive a clean Close may come
   later, once it is part of the contract.
4. W2 (metamorphic ops under simulation): yes, after W1 and its baseline.
5. Stage B (WAL failover, disk-health and disk-full wrappers): after the
   first baseline.
6. Start now: `Options.World`, the dstvfs adapter (no Link yet),
   manual.py and the stage-A dstmigrate run with the Gosched sites left
   as TODO; go directive lowered to 1.25.0. Pebble's own suite and long
   sweeps wait until the spin loops are handled.

## 10. Stage A: the migration, as built (checkpoint 2 in progress)

- `Options.World *dst.World` (nil: the real World, `internal/dstworld`);
  `EnsureDefaults` sets it, and `timeNow`/`Tiering.NowFn` follow it.
  File I/O still goes through `Options.FS` only.
- `vfs.NewDSTFS(fsys dst.FS)` (`vfs/dst_fs.go`): Pebble's FS over a
  World's filesystem. Create makes a new inode (remove, then O_EXCL),
  ReuseForWrite renames and writes over the old bytes, List keeps the
  filesystem's order, Lock is `dst.LockFile`, Link is `dst.Link`, SyncTo
  promises nothing. Tests (`vfs/dst_fs_test.go`): Pebble's own `vfs`
  datadriven test passes on it over the real World; the semantics Pebble
  relies on (Create over a link, ReuseForWrite, List, Stat, directory
  sync, Remove, exclusive locks) hold on Default, on the adapter over the
  real World, and on the simulated disk (20 seeds, marker required).
  Hand-broken twice (Create truncating in place; ReuseForWrite
  truncating): each fails the semantics test.
- Migrated by `.dstmigrate/run.sh` from `4b082f41`: dstmigrate over the
  stage-A packages (root, record, wal, internal/cache, genericcache,
  deletepacer, objstorageprovider, sstable, manifest, ackseq, inflight,
  problemspans, metricsutil) with receiver mappings, `-map` for
  `crtime.NowMono`, `Mono.Elapsed`, `Mono.ToUTC`, then `manual.py`
  (World fields and constructor parameters; every exact edit is checked
  and the script fails if one doesn't apply). Spin loops on
  `runtime.Gosched` became `w.Yield()`. Each World field read goes
  through `dstworld.Or`, so zero-value structs built in tests work.
- Constructors that take a World now: `cache.NewWithWorld` (beside
  `cache.New`), the file cache (`newFileCache`, beside `NewFileCache`),
  `deletepacer.Open`, `genericcache.New`/`Init`,
  `metricsutil.NewWindow`, `inflight.NewPollingTracker`,
  `newConcurrencyLimitScheduler`, `wal.ValidateOrInitWALDirInWorld`;
  `record.LogWriterConfig.World`, `wal.Options.World`,
  `sstable.WriterOptions.World`. Pooled sstable write tasks remake their
  channel when taken by a different World.
- Global randomness (skiplist heights, read sampling, compressor seed,
  `invariants.Sometimes`) is not yet routed: next.
- go-dst-kit gaps found while migrating, fixed on `adopt/pebble`, each
  with a test and a hand break: generic receivers with several type
  parameters, `sync.NewCond`, `WaitGroup.Go(f)`, channels of channels in
  select callbacks.
- So far: `go build ./...` and `go vet ./...` (tests included) are clean;
  the tests of record, wal, internal/cache, genericcache, deletepacer,
  inflight, metricsutil, problemspans, ackseq and vfs pass. The full
  suite against the base, test by test, is next (announced first).

### 10.1 Randomness and finalizers

Randomness that decides what Pebble does now comes from a World:

- memtable skiplist heights, which decide how much arena an entry takes,
  so when a memtable fills (`arenaskl.Skiplist.SetRand`, set by
  `memTable.init` when the World is simulated);
- read sampling, which decides read-triggered compactions (the DB's World);
- the adaptive compressors' sampling seeds, which decide each block's
  algorithm and so file bytes and sizes (`block.MakeCompressorWithRand`,
  `PhysicalBlockMaker.InitWithRand`, called by the sstable writer and the
  blob writer with their World's generator);
- `invariants.Sometimes` (Pebble's buggify) and `BufMangler`'s coin flip
  (which buffers it mangles after release), through `dst.Current()`, the
  use approved at checkpoint 1.

`invariants.SetFinalizer` does nothing inside a simulation, through
`dst.Current()` as Sometimes does: its second use, and so far its last
(approved; a third needs asking first). A simulated crash abandons a machine's
DB with everything in it open, and the finalizers would `os.Exit` from
the runtime's goroutine, outside the schedule.

`sstable/blob` joined the migrated packages. Its writer runs a queue
goroutine; `FileWriterOptions.World` now carries the World, set by
`DB.makeBlobWriterOptions`.

Left as they are:

- batch index heights (`batchskl`), which shape only an in-memory index;
- process-wide choices made at init (Go or manual allocation of cache
  values and memtables), which are fixed when built with
  `CGO_ENABLED=0`, as simulations are;
- `base.CheckComparer`, a test helper.

Tests, each hand-broken once and failing:

| Test | What it checks | Build |
|------|----------------|-------|
| `TestDSTMemtableHeightsFromWorld` | the same seed fills the arena alike; seeds differ | both |
| `TestDSTInitWithRand` | the exact number of seeds drawn per profile | both |
| `TestDSTCompressorSeedFromWorld` (sstable) and `TestDSTBlobWriterOnWorld` | a Balanced writer draws from its World and a Snappy one doesn't | without `invariants`, where Sometimes draws from the same World |
| `TestDSTSometimesFromWorld` | Sometimes draws from the World | `invariants` |
| `TestDSTSetFinalizer` | finalizers run on the real World and not in a simulation | `invariants` |

Read sampling has no test of its own yet. The W1 harness's determinism
check (each seed run twice) covers it.

`run.sh` now sets aside every added `dst_*.go`, in any package, while
dstmigrate type-checks the base, and restores them however the run ends.
Two consecutive runs give the same tree.

### 10.2 dstlint

The 14 migrated packages opt in with a `dst_simulated.go` holding
`//dst:simulated`. dstlint over them and `internal/invariants` reports
nothing in library code. Two lines are excused with `//dst:ok`: the
once-per-process allocation choice in `internal/cache/value.go`, and the
Hamlet fixture `sstable/test_fixtures.go` reads from the real disk for
Pebble's own tests. Before those excuses, dstlint reported exactly those
two lines.

What it still reports is in `_test.go` files: Pebble's own tests on
the real World (`-real-fs '*'`), which never run in a simulation.

### 10.3 First run of a DB in a simulation

`TestDSTSmoke` (root package): open, 200 synced sets, flush, close,
reopen, read back, with no faults. 50 seeds pass, with the
determinism check. Getting there found five places where the World
wasn't passed. Each silently fell back to the real World:

- `cache.NewWithWorld` started the cache's metrics goroutine on the real
  World before setting the World. It now builds the shards itself, four
  of them in a simulation, so evictions don't depend on GOMAXPROCS.
  `FileCacheShards` defaults to 4 in a simulation for the same reason.
- `wal.Options` in `Open`, the standalone manager's and the failover
  writer's `LogWriterConfig`, and the checkpoint's WAL copy.
- `Options.MakeWriterOptions`: flush and compaction tables ran their
  write queue on the real World, and the flush hung.

The last one hung without a report, which was a hole in go-dst-kit. A
`WaitGroup.Done` from a goroutine outside the World that should wake
simulated waiters skipped the wake-up. It is now reported as misuse
(go-dst-kit 9e4dd5b). A second library fix (1b2185e): a killed
goroutine's deferred `Unlock` of a mutex it had already released (the
delete pacer's "defer Unlock; Unlock; wait; Lock") crashed the process
when Shutdown unwound it. Both are on `adopt/pebble`, after main
23a5a36. `go.mod` pins main; the go.work picks up the fixes until they
merge.

Constraint for the harness: binary-fuse table filters wait on a
process-wide semaphore outside the World. Simulations use bloom filters
(the default) or none.

### 10.4 Checkpoint 2: Pebble's suite, base against migrated

`go test -tags invariants -count=1 -json -p 2 ./...` with GOMAXPROCS=4,
on 4b082f41 (only the go directive lowered) and on the migrated tree,
compared test by test.

**Result.** 926 top-level tests on the base; the migrated tree adds 9 of
its own (`TestDST*`). Every one of the 926 has the same outcome on both
trees. Both fail the same tests: internal/lint's TestGCAssert,
TestRoachVet, TestCrlfmt and TestStaticcheck, which need external
tools. Subtests named by a time-based seed or random value
(`TestIterator_RandomErrors/seed=…`, `TestBitmapRandom/p=…`,
`TestBlockWriterRandomized/…`, `TestDBCompactionCrash/k=…`) differ by
name, not by outcome. `TestDBCompactionCrash`'s subtest count varies
with its seed and with background timing. On the same seed, the two
trees fall in the same range (seed 2: base 111–115, migrated 110–115).

**Time.** The suite took 461 s of package time on the base and 463 s
migrated. Run alone, the packages that looked slow in the full run
come out close: internal/manifest 23.2 s against 25.0 s, sstable 29.4
against 29.9, rowblk 41.6 against 41.2, record 17.6 against 18.2.
sstable/colblk (6–9 s) and internal/metamorphic (28–89 s) vary more
within one tree than between the two; both are randomized.

**Bugs the runs found, all fixed.** They took three full runs:

1. **go-dst-kit (5d862e9).** Outside a simulation, `dst.WaitGroup.Wait`
   could return before the last `Done` had finished. Pebble reuses a
   batch's group straight after `Wait`, and it panicked
   (TestCheckpointCompaction failed 1 run in 25, then 0 in 50).
2. **dstmigrate (de4bc27).** A go statement's plain-identifier operands
   were read when the goroutine ran instead of at the go statement.
   TestWALHardCrashRandomized failed 20 runs in 20, then 0 in 20.
3. **This migration.**
   - TestDownloadTask's bare `DB{}` now has options.
   - World reads in ingest, stats and disk-space reporting are nil-safe.
   - Pebble's lint passes on the generated code.

## 11. Checkpoint 3: the W1 harness, its checks and plants

`dst_w1_test.go` (TestDSTW1) is the contract workload. Per seed it draws
a configuration: key count, writers, readers, batch sizes, memtable and
level sizes, cache, compaction concurrency, bytes-per-sync, format major
version, Sync/SyncWait shares. It also draws features: clean reopen,
flush and compact, ingest, checkpoint, snapshots. Writers commit batches
of sets, deletes and range deletes with NoSync, Sync, or
ApplyNoSyncWait+SyncWait. Readers do Gets, snapshots and iterators. The
administrator flushes, compacts, closes and reopens, ingests (sometimes
with an excise), and takes checkpoints. The faults are crashes, kills,
torn writes, holes, power loss inside an I/O call, ENOSPC and EIO.

**The model.** Every write is a batch at a sequence number. A batch's
number comes from its header. An ingest's number comes from a test-only
hook in `ingest`'s prepare (`opts.private.dstIngestSeqNum`), called
before its data can be seen or made durable. The checks:

- **Recovery (C1, C2).** A recovered state must be the WAL's batches
  below a boundary S at least the durable floor. It also holds every
  acknowledged ingest, and possibly the one that was in flight. An
  ingest's durability is the MANIFEST's: it survives on its own, not as
  part of a WAL prefix. That is a modelling choice. Pebble documents an
  ingest as equivalent to a batch, but not its durability relative to
  earlier unsynced writes.
- **A clean close and reopen** is judged the same way. If Close
  returned nil, nothing acknowledged may be lost. If Close failed with
  a disk error, unsynced writes may be lost.
- **Live reads (C4, C5)** are black-box. A Get, a snapshot or an
  iterator is judged against every state visible between just before
  and just after it was created. An iterator's moves (First, Last,
  SeekGE, SeekLT, Next, Prev, and steps back and forth) are replayed on
  a model iterator over each candidate state. A snapshot's Get and its
  iterator must agree on one state.
- **C6.** A checkpoint must open at the next boot (after a crash; a
  third of checkpoints get a power loss as soon as they return). It must
  hold a prefix at least to its floor. With WithFlushedWAL, the floor is
  everything acknowledged before the checkpoint began; without it, the
  durable floor.
- **C7.** Right after an ingest returns, a Get of each ingested key must
  see it.
- **C8.** A quiet run after the fault phase must finish within 60 s of
  simulated time.
- **C9.** After a Close of the machine's only open database (a clean
  reopen, the quiet run's close, the close after the final power loss),
  every goroutine Pebble started must return within 1 s. It uses
  go-dst-kit's `Machine.Goroutines` (adopt/pebble 612986d); the
  harness's own goroutines (the boot, functions named `w1...`) are left
  out.
- **C10.** CheckLevels runs at every boot.
- **C11.** A Fatalf is allowed only at the WAL and MANIFEST stop sites
  (including a flushable ingest's WAL write). It is modelled as os.Exit:
  the machine is killed on the spot and restarted 200 ms later.

A failed disk operation costs 1 ms of simulated time. DB.flush retries
without backoff (its TODO), and on a full disk that made a loop of a
million attempts in zero time.

**Plants** (`.dstmigrate/manual.py`, behind `dstbugs.Bug`;
`TestDSTPlants`, built with `-tags dstbugs`). Each plant's sweep must
fail, and every failing seed must name one of that plant's checks. The
subtest `none`, the same sweep without a plant, is the negative case.
All of them pass. The whole test takes about 3 minutes.

| Plant | Check | Seeds failing |
|---|---|---|
| wal-sync-noop | C1 (or C3: a hole mid-WAL is corruption) | 36/50 |
| wal-drop-record | C1, C2 (or C6, through the checkpoint's WAL copy) | 38/50 |
| replay-past-corruption | C1, C2, C6 | 2/300 |
| replay-partial-batch | C2 | 32/50 |
| strict-tail | C3 | 25/50 |
| snapshot-off-by-one | C4 | 14/50 |
| iter-skips-memtable-tombstone | C4, C5 | 30/50 |
| seekge-skips-equal | C4, C5 | 27/50 |
| checkpoint-no-dir-sync | C6 | 9/200 |
| ingest-ignores-memtable-overlap | C7 (C4) | 17/50 |
| flush-stops-retrying | C8 | 25/200 |
| close-leaks-delete-pacer | C9 | 50/50 |
| blob-liveness-size | C10 | 19/50 |
| fatalf-on-read-eio | C11 | 9/200 |

Changes from the plan:

- **C10.** The proposed hand break (zeroing sequence numbers in a
  compaction that isn't bottommost) is caught first by the content
  checks in every seed. It is replaced by a wrong live-value size in
  the blob reference liveness block, which reads never see.
- **Not built.** The second C1 plant, `ingest-manifest-nosync`, is not
  built; wal-sync-noop shows C1.
- **C9's plant** is `close-leaks-delete-pacer` (Close leaves the
  deletion pacer running), not `close-skips-compaction-wait`: a
  compaction Close didn't wait for usually finishes on its own within
  the bound, so it is no leak.
- **Excise and snapshots don't mix in W1.** An excise removes data that
  an older regular snapshot may still read.

**Coverage** (50 seeds, every marker in `h.Expect`): 232 recoveries
after a crash and 146 after a kill; 192 crashes with a commit in flight;
28 crashes during a flush and 26 during a compaction; 77 recoveries that
lost unsynced acknowledged writes; 143 fail-stops; 62 ingests (4 with
an excise, 60 overlapping a memtable); 18 checkpoints opened after a
crash (6 lost power as soon as they returned); 576 snapshot reads (127
across a compaction); 3664 iterators checked.

**Baseline.** 50 seeds pass on the correct tree, in 8 s, with the four
candidate fixes on (DSTFIX=blob-abort-after-finish,
checklevels-iter-error, blob-rewrite-abort,
open-trusts-unsynced-manifest). So do 200 seeds, in 29 s. Without the
F4 fix, only seed 93 fails.

### 11.1 Findings so far (candidate fixes behind dstbugs.Fix)

- **F1 `blob-abort-after-finish`.** `blob.FileWriter.Close` calls Abort
  after a failed Finish, against the Writable contract ("No further
  calls are allowed after calling Finish"). Abort then closes a nil
  file. The nil-pointer panic kills the process when a flush or
  compaction hits a disk error.
- **F2 `checklevels-iter-error`.** `gatherBlobHandles` never checks
  `iter.Error()`. A read EIO is reported by CheckLevels as corruption
  ("dangling refID").
- **F3 `blob-rewrite-abort`.** A blob-file rewrite that fails (a read
  EIO in CopyBlock) returns without closing its FileRewriter. It leaks
  the input file's file-cache reference. When the file becomes
  obsolete, `Evict` panics ("element has outstanding references"); the
  panic is unconditional. The output writer's queue goroutine also
  leaks.
- **F4 `open-trusts-unsynced-manifest`.** After a failed fsync, Linux
  keeps the failed writes readable until the host loses power, and the
  next fsync succeeds. Seed 93 runs into this:
  1. A flush's MANIFEST edit fails to sync, so Pebble stops on purpose
     (Fatalf).
  2. The process restarts on the same host. Open reads the MANIFEST
     with the edit still in it, and `RemoveObsolete` deletes the WALs
     that edit made obsolete. One of them is the intermediary WAL that
     holds a flushable ingest's only record.
  3. Power fails before any new MANIFEST is written. The edit is gone,
     and so is the WAL, so an acknowledged ingest is lost (C1).

  The same pattern would lose a flushed memtable's WAL, and the
  sstables a compaction made obsolete. Candidate fix: Open deletes
  nothing on the word of the MANIFEST it read. The obsolete WALs go to
  the WAL manager, and `deleteObsoleteFiles` waits until the first
  version edit has written a new MANIFEST. (A first version forced a
  MANIFEST rotation inside Open; three seeds then hung on C8, so it was
  dropped.)
  - `TestOpenAfterFailedManifestSyncLosesNothing` (dst_f4_test.go,
    vfs.MemFS and errorfs, no simulation) replays it deterministically:
    1. a=1 is committed with Sync.
    2. A flush's MANIFEST sync fails, and the logger's Fatalf stops that
       "process"; its later I/O fails.
    3. A restart on the same MemFS reads the unsynced edit and deletes
       the WAL.
    4. A crash clone (synced state only) is taken at the restarted Open's
       first MANIFEST create.
    5. a=1 is gone.

    It fails on the unmigrated base and on upstream master f546ea14,
    and passes with the candidate fix.
- **F5 `excise-wait-for-publish`.** IngestAndExcise isn't atomic to
  readers. Its apply step installs the new read state, with the excised
  virtual sstables and the ingested files at its sequence numbers,
  before `AllocateSeqNum` publishes those numbers. Get and NewIter take
  no DB mutex: they read the read state and the visible sequence number
  atomically. So a read in the window gets the new version at the old
  number: the excise without its ingest, with keys missing that were
  never deleted. Pebble guards the window only for
  EventuallyFileOnlySnapshot creation.
  - `TestIngestAndExciseIsAtomicToReaders` (dst_f5_test.go, real
    filesystem, no simulation) reads from another goroutine inside
    `Options.DebugCheck`, which runs just after the read state is
    installed. The read sees nothing; it should see either a, b, c
    before, or b=new after. It fails the same way on the unmigrated
    base tree. In W1 it is seeds 402 and 1951.
  - Candidate fix: a read state records the ongoing excise it holds,
    and a Get or iterator without a snapshot that would read below it
    waits (World.Yield, a real spin) until the excise is published.
  - Not covered: a regular snapshot taken before an excise and read
    after it can lose the excised data. That is what EFOS is for, and
    W1 doesn't mix snapshots with excise.
- **F6 `checkpoint-empty-manifest`: a checkpoint taken before the first
  version edit has an empty MANIFEST.** After Open loads a MANIFEST, `vs.manifest` (the
  writer) stays nil until the next version edit. Checkpoint copies
  `manifest.Size()` bytes of it, which is 0 on a nil writer. The
  checkpoint then fails to open: "malformed manifest file
  MANIFEST-000001".
  - Seed 2863: the first Open fails on a sync EIO and W1 retries it.
    The retry finds nothing to replay, so no version edit follows. The
    first checkpoint then copies an empty MANIFEST, and C6 fails at the
    next boot. It is likely, but not confirmed, that the failed Open
    left a MANIFEST and marker but no WAL.
  - A real-filesystem test fails on the base tree and on upstream
    master f546ea14: open, close, delete the WALs, reopen, write, then
    checkpoint.
  - This is upstream's open issue #6254 (see 14).
  - `TestCheckpointAfterFailedOpen` (dst_f6_test.go) is the natural
    trigger:
    1. One injected error fails the first Open's WAL create.
    2. The retried Open succeeds, and a=1 is written with Sync.
    3. A checkpoint is taken; it doesn't open.

    It fails on the base and on master f546ea14.
  - Candidate fix: when the MANIFEST writer is nil, Checkpoint copies the
    whole loaded MANIFEST (its size from Stat, under the manifest lock).
    No edit has happened since Open loaded it, because the first edit
    rotates it. With the fix, the test passes, seed 2863 passes, and
    Pebble's own Checkpoint tests pass.

- **F7 `background-backoff` (#6139, open upstream).** DB.flush retries a
  failed flush at once, with no backoff (its TODO). A full disk then
  makes a hot loop: under the honest cost model (ENOSPC fails in about
  10 µs), 50 failed flushes land within 0.5 ms (C12).
  - Candidate fix: wait before the next attempt, 1 ms doubling to 1 s,
    with `flushing` still set; a success resets the count.
  - In 200 seeds it is seeds 43, 60, 85 and others, about 1.5–5% of
    seeds: those whose disk fills while a memtable waits to flush.
  - The 1 ms flat cost of checkpoint 4 had hidden it (13, #6139).
- **F8 `excise-blob-refs-within-original` (#5064, open upstream, the
  benchmark's "negative unreferenced value size").** An excise splits a
  table into virtual tables either side of the excised span. Each blob
  reference is scaled by the virtual table's share of the original
  table's size, but the two sizes are estimated separately and can add
  up to more than the whole. The live tables then reference more blob
  values than the live blob files hold: BlobFiles.ReferencedValueSize >
  ValueSize, so the unreferenced size, their difference, is negative
  (C14).
  - `TestExciseKeepsReferencedValueSizeBelowValueSize` (dst_f8_test.go,
    real filesystem) shows it. 2,000 keys with separated values are
    flushed, then one IngestAndExcise of ten keys in the middle runs.
    The referenced size is then 218,807 against a value size of
    200,000.
  - The same scaling is on upstream master f546ea14.
  - Candidate fix: when the two sizes add up to more than the
    original's, scale both references by their sum.
- **F9 `checkpoint-flush-wal-after-capture` (#6255, open upstream).**
  Checkpoint captures the version and the visible sequence number, then
  copies the WAL from its file. A NoSync batch below that number can
  still be in the LogWriter's buffer, so the copy leaves it out while a
  later ingest (in the MANIFEST) stays.
  - Strict C6 catches it in seed 6: an ingest at 711 is present while
    batches from 699 are missing.
  - It needs an ingest that overlaps no memtable, which W1 makes only
    since the ingest band (15.2).
  - Candidate fix: after the capture, sync the WAL (an empty LogData,
    as WithFlushedWAL does before it).
  - Strict C6 is the contract from checkpoint.go's doc comment. Any
    upstream draft says so.
- **F10 `syncing-close-always-closes` (no upstream issue found).**
  vfs.syncingFile.Close syncs any dirty data first and, if that sync
  fails, returns without closing the file. A flush or compaction output
  that hits ENOSPC or EIO is aborted through Close, so its file
  descriptor leaks (C13, seed 66).
  - `TestFailedFlushLeaksNoFile` (dst_f10_test.go, errorfs on the real
    filesystem): an sstable's first write gets through, later writes and
    syncs fail, and after Close the sstable is still open.
  - The code is the same on master.
  - Candidate fix: close the file whatever the sync returned.
- **F11 `checkpoint-options-close-on-error` (#6197, open upstream).**
  copyCheckpointOptions returns io.Copy's error without closing the
  checkpoint's new OPTIONS file (C13, seed 226).
  - `TestFailedCheckpointLeaksNoFile` (dst_f10_test.go).
  - Candidate fix: close it on that path too.

- **F8, second mechanism (known base bug, no candidate fix).** wal-sync-noop's seed 5 (the
  plant only shaped the schedule) hits a path the F8 fix doesn't cover.
  An excise left two virtual tables, 11 and 12, on one backing, each
  referencing blob file 10 with an estimate of 141 bytes (304 in all,
  within the file's 304). A compaction then rewrote table 11 into table
  19, whose reference is the exact size of the values its keys use: all
  304. Table 12 keeps its 141-byte estimate, so the references come to
  445 against 304.
  - Whenever one side of an excise is compacted, its estimate is
    replaced by the exact size while the other side's estimate stays.
    The definition in metrics.go (values "actually reachable by some
    key") then fails.
  - `TestExciseThenCompactKeepsReferencedValueSizeBelowValueSize`
    (dst_f8_test.go) triggers it on a real disk, with the first
    mechanism's fix on. The first half of the keys have values that go
    to the blob file (100,000 bytes); the second half keep small values
    in the table. An excise in the second half leaves a left virtual
    table that holds every blob value and a right one that holds none;
    by size they get 76,980 and 23,019. A newer write to the left side
    and a compaction rewrite the left table, whose reference becomes the
    exact 99,900. The right table keeps 23,019: 122,919 against 100,000.
    It fails on Pebble as it is and with every DSTFIX.
  - **Counting a backing's references once does not fix it.** The test
    also computes that accounting: each backing's exact
    BackingValueSize counted once while any of its virtual tables is
    live, physical tables as they are. It gives 199,900, worse than
    the current 122,919. The compaction's output and the surviving
    backing both reference the same values, and nothing in the manifest
    says which keys are still live in the backing.
  - No sum of per-table numbers stays within ValueSize here. The fix
    needs a virtual table's exact reference, which means reading the
    table's key range at excise time (pebble avoids that I/O on
    purpose; the sstable's liveness index is per blob block, not per
    data block). The alternative is a per-file clamp. The first changes
    excise's cost. The second hides the over-count. So it stays a
    known base bug, with no candidate fix: a design question for
    upstream (#5064).
- **F12 `zombie-memtables-count-memtables` (no upstream issue found).**
  Metrics counts zombie memtables as the memtables allocated minus the
  length of the flushable queue. The queue also holds flushable ingests
  and large batches, which are not memtables. While one of them is
  queued, MemTable.ZombieCount is negative and ZombieSize wraps around
  (C14; seed 19, under flush-stops-retrying, which keeps the flushables
  queued).
  - `TestZombieMemtablesNeverNegative` (dst_f12_test.go) holds a flush at
    the creation of its output while a flushable ingest is queued, then
    reads Metrics. ZombieCount is -1.
  - The code is the same on master.
  - Candidate fix: subtract only the queue's memtables.
- **F13 `manifest-durable-before-marker` and
  `checkpoint-manifest-durable-before-marker` (#5825; fixed upstream
  after the base by 79b311b8 and 15b500fb, both benchmark items).** Found
  by step 2's first library piece, unordered directory changes
  (go-dst-kit 3b28e8c).
  - Mechanism. Rotating the MANIFEST creates it, then creates the marker
    that names it. One directory sync, in Marker.Move, makes both
    durable. A disk that keeps directory changes per name can keep the
    marker and drop the MANIFEST. Open then fails with "could not open
    manifest file ... file does not exist" (C3), and a checkpoint fails
    the same way (C6).
  - Seeds, all from the plant run on 3b28e8c:
    - seed 107 under replay-past-corruption and seed 177 under
      flush-stops-retrying fail C3. In seed 107 the last crash lost a
      single change, "create db/MANIFEST-000041".
    - seed 3 under replay-past-corruption fails C6
      ("ckpt-6/MANIFEST-000222: file does not exist"). C6 is one of that
      plant's checks, so the run counted it as a catch, but the plant
      didn't cause it.
  - The fixes are upstream's, ported behind the two switches: a
    directory sync between the MANIFEST's create and the marker's. With
    both on, all three seeds pass. Both are on in the plant sweeps.
  - No real-FS test. A real disk can't be made to drop one directory
    change and keep a later one on demand, so the seeds are the
    reproduction.
  - How often. A 300-seed sweep with all the other fixes on never hit
    it. It shows up in about 3 of the plant run's 2,650 seeds (16.7% of
    seeds draw unordered directories), so the rescore's 3,000 seeds
    should reach it.
- **F14 `open-error-waits-for-background-work` (no upstream issue
  found; open.go unchanged on master).** Found by step 2's second
  library piece, errors on directory operations, directory fsync and
  Close (go-dst-kit 6be3d58).
  - Mechanism. Open registers with the compaction scheduler and runs
    the flush of the replayed WAL. The flush can start a compaction.
    If Open then fails (in the sweeps, the data directory's fsync or
    the new WAL's create fails with EIO), its cleanup closes the file
    cache and the MANIFEST file while that compaction still runs.
  - Symptoms, in 7 of 300 seeds with all other fixes on:
    - the compaction panics with a divide by zero (the closed cache has
      no shards), seeds 96, 133, 226 and 255;
    - "evicting in-use file", seed 22;
    - the cleanup's own close panics with "element has outstanding
      references", seeds 8 and 249;
    - on a real disk, a move compaction's MANIFEST write fails with
      "file already closed" and Fatalfs.
  - `TestOpenErrorWaitsForCompactions` (dst_f14_test.go) reproduces it
    on a real disk. It builds overlapping L0 tables with unflushed WAL
    data, then reopens with an FS that holds the compaction's output and
    fails the new WAL's create. On Pebble as it is, the compaction panics
    with the same divide by zero. With the fix, Open waits and then
    returns the EIO.
  - Candidate fix (ours): before releasing anything, the error path does
    what Close does. It unregisters, marks the DB closed, cancels
    background work, and waits for compactions, flushes, table stats and
    validation. It also sets the condition variables' locks, which Open
    sets late; without that, waiting on the table stats loader is a nil
    dereference (seeds 198 and 264, on the first version of the fix).
- **F15 `excise-bounds-check-iter-error` (no upstream issue found;
  excise.go is the same on master).** Found once failing operations took
  time in simfs (go-dst-kit 3ab4253), which shifted the schedules; the
  fault is an ordinary read EIO.
  - Mechanism. An excise that splits a table reads it to find the tight
    bounds of each side. determineLeftTableBounds takes a nil from the
    point iterator's SeekLT as "no point keys left of the span" without
    checking the iterator's error (determineRightTableBounds does the same
    with SeekGE). On a read error that side has no keys, so exciseTable
    drops it, and the excise succeeds. Every key on that side of the
    table is gone, with no error.
  - Seed 130 (all other fixes on) fails C4: Get(k036) is not found,
    though k036=86 was a synced write. The LSM after the excise
    [k062, k066) keeps only the right side of the L6 table that held it.
  - `TestExciseKeepsDataOnReadError` (dst_f15_test.go) reproduces it on a
    real disk: it fails the original table's reads with EIO during an
    IngestAndExcise. On Pebble as it is, the excise succeeds and k00000 is
    not found. With the fix, the excise fails with the EIO and nothing is
    lost.
  - Candidate fix (ours): after a nil seek, return the point iterator's
    error.
- **F16 `checkpoint-close-markers-on-error` (fixed upstream after the
  base by 4e40d1dc, "vfs: fix multiple bugs").** A Checkpoint whose
  format-version or MANIFEST marker Move fails returns without closing the
  marker, leaking its handle on the checkpoint directory. It showed up as
  checkpoint-wal-unflushed seed 15 failing C13 ("files still open 1s after
  Close: [ckpt-4]"); the plant only made the schedule. Upstream's fix is
  ported behind the switch and is on in the sweeps.
  `TestFailedCheckpointMarkerLeaksNoFile` (dst_f10_test.go) fails each
  marker's create with EIO: on Pebble as it is, the checkpoint directory
  stays open after Close; with the fix nothing does.
- **F17 `marker-durable-before-removing-old` (no upstream issue found;
  Marker.Move is the same on master).** Marker.Move creates the new
  marker file, removes the old one, and syncs the directory once, after
  both. With directory changes that survive a crash each on its own
  (UnorderedDirs, the model that found F13), a crash before that sync can
  keep the removal and lose the creation: no marker at all, so for the
  MANIFEST marker, "database does not exist".
  - Seed 178 (C6): opening checkpoint ckpt-3 to check it moved its
    MANIFEST marker; the directory sync failed (EIO), the marker's panic
    stopped the process (a kill: the page cache kept both changes), and a
    power loss later kept the removal and lost the creation.
  - `TestMarkerMoveKeepsAMarker` (dst_f17_test.go): Pebble's crashable
    MemFS, crashed right after the removal with the removal kept. Pebble's
    own MemFS model never keeps an unsynced removal, so it can't show
    this. How likely the ordering is on real file systems is the open
    question: ext4 and XFS journal a directory's changes in order.
  - Candidate fix (ours): sync the directory after creating the new
    marker, before removing the old one (one more fsync per Move).
  - **A second path, found by the 1000-seed hunt (seeds 817, 880; C3,
    "format major version 1").** It is the same class of bug, reached
    another way.
    - A kill stopped a format ratchet's Move after it created marker
      000009 and before it removed 000008.
    - The next process's LocateMarker found both and took 000009 as
      current. RemoveObsolete then removed 000008 with no directory sync
      first, though 000009's entry was still only in the page cache.
    - A power loss kept the removal and lost the creation. The reopen
      found no format marker and read the database as format 1.
  - `TestMarkerRemoveObsoleteKeepsAMarker` stages it: a killed Move's
    creation, then LocateMarker, then RemoveObsolete, with a crash right
    after the removal. It fails as Pebble is.
  - The same fix now covers RemoveObsolete: sync the directory before
    removing obsolete markers. Both F17 tests pass with it.
  - The caveat stands for both paths: they need unordered directory
    changes.
  - Seed 235 first looked like a regression from this fix. It wasn't:
    that is F25 (#984). Before RemoveObsolete removes the fallback marker, the
    current marker's MANIFEST is already durable: logAndApply syncs it,
    and its directory, before Move. So the directory sync is the one
    missing piece there.
- **F18 `efos-wait-honors-context` (no upstream issue found; the same on
  master).** WaitForFileOnlySnapshot checks its context only between waits
  on compact.cond. With dur 0 (no delayed flush) and the snapshot needing
  the mutable memtable flushed, it marks that memtable for a forced flush,
  which maybeScheduleFlush ignores (it flushes immutable memtables only).
  On an idle DB it then waits forever, past its context's deadline.
  - Seed 68 (C8): an EFOS reader waited at the end of the fault phase,
    and the quiet run never finished.
  - `TestEFOSWaitHonorsContext` (dst_f18_test.go): MemFS, one write, a
    wait with a 100ms deadline and dur 0. It's still blocked 10s later on
    Pebble as it is, and returns the deadline error with the fix.
  - Candidate fix (ours): wake the wait when the context is done
    (dst.AfterDone, then Broadcast).
- **F19 `checkpoint-drops-wal-dir` (no upstream issue found; the same on
  master).** A checkpoint of a DB with a WALDir won't open with default
  options. Checkpoint copies the WALs into the checkpoint ("The WAL,
  MANIFEST, OPTIONS, and sstables will be copied into the snapshot"), and
  it comments out the OPTIONS' [WAL Failover] section for that reason. It
  keeps wal_dir, though. Open then refuses: 'directory "wal/primary" may
  contain relevant WALs but is not in WALRecoveryDirs'.
  - The ways around it: pass the original WAL directory as a recovery
    dir, which would replay the live DB's later WALs into the
    checkpoint, or set Unsafe.AllowMissingWALDirs.
  - 28 of 300 seeds failed C6 this way once the WAL went on its own disk.
  - `TestCheckpointOfWALDirOpens` (real disk). Candidate fix (ours):
    comment out wal_dir as well.
- **F20 `failover-init-closes-on-error` (no upstream issue found; the same
  on master).** The failover WAL manager's init leaks on three error paths:
  - a failed write of the secondary's failover_source file (the file
    stays open);
  - a failed OpenDir of the secondary (the primary's handle stays open);
  - a failed Stat of an initial WAL. This one leaves its monitor and prober
    goroutines running, with both directory handles open. The standalone
    manager closes on this path.

  A failed Open leaks them, and a process that retries Open leaks a set
  per attempt (the prober ticks forever). Seeds 98 and 172 failed C13, and
  seed 79 failed C9. `TestFailedFailoverOpenLeaksNoFile` (real disk, two
  cases). Candidate fix (ours): close them on those paths.
- **F21 `failover-fail-stops-when-stuck` (no upstream issue found; the same
  on master).** A failover WAL whose writer fails and can't switch stays
  failed. Commits block forever with no error, even after the disks work
  again. There are two ways in:
  - The monitor doesn't consider a switch while on the primary once the
    secondary has failed twice for the current writer.
  - A logical WAL switches at most 10 times (maxPhysicalLogs), and an
    error forces a switch at every sample. Failures on both disks use them
    up in a few samples.

  Seed 220 hit it: both disks were full, then fine again, and the quiet run
  never finished (C8). `TestFailoverRecoversAfterBothDirsFail` (real disk,
  ENOSPC on every WAL operation for 1s) is still blocked 10s later. The
  standalone WAL fail-stops on a write error. Candidate fix (ours):
  fail-stop the same way (Fatalf) when the writer has an error and doesn't
  switch, or its switch fails. A first fix that retried the primary was
  not enough: the retries ran into the switching limit.
- **F22 `efos-get-value-error` (no upstream issue found; the same on
  master).** EventuallyFileOnlySnapshot.Get returns iter.Value(). That
  drops the error of fetching a separated value, so with a blob file's
  read failing, Get returns an empty value and no error, as though it were
  the key's value.
  - background-no-backoff seed 111 caught it: C4, "efos (ranges [[5 10]]):
    k006: garbage value (0 bytes)". The plant only made the schedule; a
    read EIO came first.
  - `TestEFOSGetReportsValueError` (real disk, a blob file whose reads
    fail): on Pebble as it is, Get returns 0 bytes and no error, where
    1,024 were written.
  - Candidate fix (ours): ValueAndErr. DB.Get and Snapshot.Get go through
    getInternal and aren't affected. No other public Get returns
    iter.Value().
- **F23 `compaction-first-checks-error` (no upstream issue found; the
  same on master f546ea14).** A compaction whose first read of an input
  range-key block fails (EIO) loses every key in its inputs.
  - compact.Iter.First doesn't read its input's error when the input's
    First returns nil. iterNext does read it, and upstream's f546ea14
    (#6253) fixed a neighbouring case there.
  - The interleaving iterator returns nil on a range-key error, and its
    Close drops that error.
  - So the compaction sees an empty input, writes no output, succeeds,
    and deletes its inputs. Points go too, not just the range keys.
  - Seed 281 of the range-key workload caught it, as C4: two range keys
    missing. Its JOB 7 compacted "L0 [000061 000066] + L6 [000058] -> L6
    [] (0B)" right after an EIO reading 000066's range-key block. The
    debug stack ran from compact.NewRunner through Iter.First and the
    InterleavingIter to readRangeKeyBlock.
  - `TestCompactionKeepsDataOnReadError` (real disk): two L0 tables of
    the same 200 keys, each with a range key. A Get loads their point
    blocks first, so the compaction's next reads are the range-key block
    reads. With the first of them failing, Compact returns nil and 0 of
    200 keys remain. The control without range keys passes: every
    failing read there fails the compaction.
  - Candidate fix (ours): First reads the input's error when it returns
    nil, as iterNext does. Both tests pass with it.
- **F24 `catalog-rotates-after-write-error` (the same on master;
  invariants builds only, see below; #2894 is the same assertion from
  another cause).** When a remote object catalog write's sync fails, the
  record has already been appended to the catalog file.
  - The provider then puts the failed batch back (sharedSync) and applies
    it again at its next sync, so the file holds the record twice.
  - An invariants build then can't reopen: "version edit adds existing
    object".
  - The file also keeps being written after a failed fsync.
  - W1's external ingest found it: seed 19, C10, at a clean reopen.
  - `TestCatalogWriteErrorWritesNoDuplicate` (real disk): one external
    ingest with the catalog's sync failing, then one that succeeds. The
    reopen then panics.
  - Candidate fix (ours): after a failed write, drop the catalog file,
    so the next write rotates to a new one (a snapshot, then the batch).
  - remoteobjcat is now migrated too. Its mutex was a real sync.Mutex
    held across file system calls.
- **F25 `open-writes-new-manifest` (upstream #984, closed as stale in
  2022 without a fix; fails on master f546ea14).** F4's root, reached a
  second way. After Pebble stops itself on
  a failed MANIFEST sync, the next Open reads that MANIFEST, unsynced
  tail and all. The page cache keeps the tail readable, but after the
  failed sync it will never be durable (fsyncgate). Open serves that
  state and makes new writes durable on top of it before any new MANIFEST
  is written. A power loss then takes the tail, and the writes it
  depended on, while the new ones survive.
  - Seed 235's trace (event and info logs, and the version at the failing
    recovery):
    - Boot 9 acknowledges synced writes up to seq 945 in WAL 000068. Its
      next WAL sync fails, it writes 946–951 regardless (readable, never
      durable), and stops (Fatalf).
    - Boot 10's Open replays all of 068 (1,726 bytes) and flushes it into
      a synced table, 000074. The version edit's MANIFEST sync fails, and
      Pebble stops: that edit is readable, never durable.
    - Boot 11's Open reads MANIFEST-076 with that edit, so 068 is
      obsolete. Boot 10 died before it created a WAL, so nothing is
      replayed, and Open makes no version edit and writes no MANIFEST.
      Boot 11 serves 942–951 from table 074 and writes 952–962 (NoSync)
      into its WAL 000078. Its first flush rotates the WAL, so 078
      reaches the disk with 952–956, and starts MANIFEST-082 at 2.0046s.
    - A power loss at 2.0054s, before 082 is current, takes 076's tail.
      Boot 12 recovers from the
      MANIFEST without the flush. It replays 068 as it is on disk (596
      bytes, 942–945, the synced part), then 078 (952–956).
    - So 946–951 are gone under 952–956: a recovered state that is no
      prefix of the batches. Boot 12's MANIFEST-086 fixes that state,
      and C2 reports it after the crash before boot 15.
    - No acknowledged write is lost here. What breaks is "a recovered
      state is a prefix". With a synced write in place of 952, it would
      be C1.
  - F7's fix is not involved, on code reading. Neither upstream nor ours
    lets Open return with a replay unflushed. Open waits `for
    d.mu.compact.flushing`. A failed flush reschedules itself (upstream:
    at once) before it broadcasts. With F7's fix, the backoff sleeps
    with flushing still set. In this trace, boot 10 never returned from
    Open: Pebble stopped it. Seed 235 passes with F7's fix off (with or
    without F25), but that is another history, so the code reading
    decides.
  - logAndApply's own comment assumes the missing step: after a MANIFEST
    write error "we rely on the standard recovery mechanism run when a
    database is open. In particular, that mechanism generates a new
    MANIFEST and ensures it is synced." Open writes one only with its
    first version edit. #984 (jbowens, 2022) describes this sequence and
    proposes to "rotate MANIFEST on recovery". It was closed as stale.
  - Relation to F4. Both are Open trusting a MANIFEST tail that a
    failed sync left. F4's fix stops Open deleting files on its word.
    F25 is the other consequence: Open serves that state, and builds
    durable writes on it.
  - Candidate fix (ours): Open writes a new MANIFEST (a synced snapshot,
    and the marker) before it accepts writes, when no version edit of
    its own has written one.
    - F4's first candidate was a forced rotation inside Open, dropped
      after three seeds hung on C8. This one runs after Open's flush wait
      and the new WAL. The 1000-seed hunts with it have no C8.
    - It doesn't replace F4's fix: Open's own deletions run before it.
  - `TestOpenDoesNotBuildOnAnUnsyncedManifest` (dst_f25_test.go, MemFS
    and errorfs, F4's stopped-process logger) scripts seed 235's
    sequence:
    1. A's WAL sync fails, and A stops with a=1 written, not
       acknowledged.
    2. B's Open replays a=1. Its flush's table sync fails until a move
       compaction has rotated the MANIFEST. The retried flush's edit is
       appended, and its sync fails, so B stops inside Open.
    3. C opens, serves a=1, and writes b=2 with Sync.
    4. A crash clone has b=2 without a=1.

    Results:
    - It fails 5/5 with no fixes, and with every other fix.
    - It passes with the fix, alone or with the rest.
    - It fails 3/3 on upstream master f546ea14, Go 1.25.3, in a
      temporary worktree since removed.
  - Seed 235 fails with the fix off until F26's fix (below) moved its
    schedule. Since then it passes with the fix off too, so the test is
    the evidence. 235 passes with F17's fix off.
  - A first candidate, fsyncing the replayed WALs at Open, was wrong and
    has been replaced. Under fsyncgate a re-sync can't make those pages
    durable, and simfs models that faithfully. 235's pass with it was
    another history.
  - The test needs B's failing edit to be its second. The first edit
    after Open is a rotation, whose marker moves only after its sync,
    and B must also die before it creates a WAL.
    - Earlier scripts missed one of these and passed without the fix.
    - Two details also had to match the code: table and WAL syncs are
      SyncData, and a NoSync write reaches the WAL file only later.
- **Upstream 077bb4f9 backported: `catalog-durable-before-marker`.**
  - Once every run configured remote storage (external ingest), seeds
    384 and 957 failed C3, and seed 562 failed C6 on a checkpoint.
  - In each, the remote object catalog's marker survived a power loss
    and the catalog file it names didn't. Upstream fixed this after our
    base: sync the directory before the marker Move, in
    createNewCatalogFileLocked and in Checkpoint.
  - Seed 666 (C13: the "db" directory handle open after Close) passes
    since. That may be another history, so it is still unexplained.
- **F26 `catalog-checkpoint-keeps-numbering` (no upstream issue found;
  fails on master f546ea14).** A checkpoint of a DB with remote objects
  stops opening after its catalog's first rotation.
  - The remote object catalog names its files by its marker's iteration,
    REMOTE-OBJ-CATALOG-<NextIter>, and removes the file a new one
    replaces.
  - Checkpoint copies the catalog under the source's name, with a new
    marker at iteration 1. When the source's file is ...-000002, the
    checkpoint's first rotation writes its new file under that same name
    (Create truncates it), moves the marker, then removes "the old
    file": its own.
  - The next Open fails: "could not open remote object catalog file
    REMOTE-OBJ-CATALOG-000002 ... file does not exist".
  - Every build is affected, with no crash needed. The source reaches
    000002 by its second Open that writes a catalog batch.
  - Found by background-no-backoff's sweep, seed 23 (C6), once every run
    configured remote storage.
  - `TestCheckpointCatalogSurvivesReopens` (dst_f26_test.go, MemFS,
    external ingests):
    - It fails without the fix, with no fixes or every other fix, in
      both invariants and plain builds.
    - It passes with the fix.
    - It fails on master f546ea14.
  - Candidate fix (ours): the copy takes the name of the new marker's
    first iteration, REMOTE-OBJ-CATALOG-000001.
- **F27, F28, F29: silent corruption (§29).** F27
  `wal-corruption-scans-own-block` (a WAL corruption in its last block
  reads as a torn tail; new), F28 (a WAL created before the format
  ratchet has no sync chunks; upstream #6268, known), F29
  `manifest-corruption-checks-later-records` (a corrupt MANIFEST record
  ends replay and later edits' tables are deleted; upstream #4560, closed
  stale).
- **F24 is invariants-only.** Its reopen failure ("version edit adds
  existing object") is an assertion behind `invariants.Enabled`
  (remoteobjcat/version_edit.go).
  - #2894 hit the same assertion in 2023. Upstream judged the duplicate
    add a no-op and moved the check behind invariants (#2895).
  - `TestCatalogWriteErrorWritesNoDuplicate` without the invariants tag
    runs to its end and passes. The duplicate add overwrites.
  - Severity: an invariants build (CockroachDB's test builds) can't
    reopen. A production build is unaffected. Worth a line upstream, not
    a bug report.
- **Seed 201, F8's second mechanism (known base bug).** In the same sweep,
  seed 201 fails C14 after Open: blob file B000029 (28,609 bytes of
  values) is referenced by a compaction's output with exactly 28,609 and
  by the excised sibling with its 14,304 estimate. That is the mechanism
  above, with no candidate fix.
  The plant sweeps reach it too (replay-past-corruption and
  checkpoint-wal-unflushed seed 201, background-no-backoff seed 104: B000109
  referenced 1,427 exactly by a compaction output and 662 by an excised
  sibling's estimate, 2,089 > 1,687). Those seeds are in the plants'
  KnownBase (go-dst-kit 177e9e6): reported, not failed, and reported as
  stale once they stop failing that way.
- **Time bounds allow for a held-up machine.** C9 and C13's 1s after
  Close, and C8's 60s for the quiet run, are extended by the time a disk
  of the machine was stalled or the machine paused within them
  (Machine.DiskStalls and Pauses; w1Held, TestW1HeldWithin).


F7, F8, F9 and F11 come from checks designed after the benchmark and
the open issues were released (C12, C14, strict C6, C13). F10 was found
by the same check, but nobody had reported it.

## 12. Checkpoint 4: baseline sweeps, every failure classified

All sweeps ran at GOMAXPROCS=4, one at a time. The other heavy job on
the machine pushed the load average to 110–157 near the end.

| Sweep | Failures | Classification |
|---|---|---|
| Unfixed tree, 1000 seeds | 3, 76, 93 | F1 (seed 3), F3 (seed 76: the leaked rewrite's BufferPool, "Release called on a BufferPool with in-use buffers", a second symptom of F3), F4 (seed 93) |
| F1–F4 fixes, 3000 seeds (first F4 fix) | 404, 631, 638: C8 | the F4 candidate fix itself (a forced MANIFEST rotation inside Open); reworked |
| F1–F4 (reworked), 3000 seeds | 6 nondeterministic (67, 402, 405, 1589, 2160, 2166); 365: C8; 402: C4 | library: process-global sync.Pools carry dirty objects across seeds (fixed by `dst.Pool`); library: `runtime.Gosched` mapped to `World.Yield` in the cache's evictFile, a fairness loop (fixed by `World.Gosched`); F5 |
| After dst.Pool and Gosched, 3000 seeds | 402, 1951: C4; 690: watchdog | F5 (both pass with its fix); environment (the real-time watchdog under load; passes alone, in a new process and in two in-process sweeps of 600–749) |
| All five fixes, 3000 seeds (final; load average 20–72) | 2863: C6, a checkpoint whose MANIFEST is malformed | F6 (11.1), a Pebble bug. It shows only with the F4 fix on, because that fix changes the schedule, not because it causes the bug. A diagnostic patch (Checkpoint stats the MANIFEST when the writer is nil) makes the seed pass with all five fixes. I first blamed the F4 fix, wrongly. |

What the sweeps found:

- **Library issues, both fixed in go-dst-kit on adopt/pebble.**
  - A killed goroutine's defers run at the end-of-run unwind. Pebble's
    `pool.Get(); defer pool.Put(x); defer x.Release()` then put corrupt
    BufferPools back into process-global pools, and the next seeds in
    the process picked them up. That made the runs nondeterministic,
    with panics in later seeds. dst.Pool (law
    [pools-dont-cross-seeds]) never pools inside a simulation, and
    dstmigrate rewrites sync.Pool to it.
  - `World.Yield` waits for another goroutine's step or for a timer. In
    a loop that makes its own progress, alone, it waited until the end
    of the run. World.Gosched (law [gosched-stays-runnable]) is the
    fairness yield, and evictFile uses it.
- **Pebble findings: F1–F5** (11.1).
- **Harness issues fixed along the way** (11): Close's lost writes, the
  checkpoint list, the frozen batches' order, the flushable-ingest
  Fatalf, and the F4 fix's rotation.

**Final state.** TestDSTPlants passes in full with the five fixes on:
every plant is caught by its checks, and the plant-free sweep passes.
In the final 3000 seeds the only failure is seed 2863, which is F6.

## 13. The blind benchmark (released after checkpoint 4 was frozen at ac86b49d)

The coordinator chose these from Pebble's history after 4b082f41 and its
issues before my work started. I read them only after the results above
were committed. The benchmark is a floor.

| Item | What | Class | Why |
|---|---|---|---|
| 79b311b8 | atomicfs: marker made before the new MANIFEST is durable | out of the fault model | simfs keeps directory changes in one ordered journal, so a crash keeps a prefix of them. A marker can't survive without the MANIFEST created before it. Catching this needs unordered metadata in simfs, which would be a library proposal. |
| 15b500fb | checkpoint: the same, for the checkpoint MANIFEST | out of the fault model | the same model limit. W1 does take checkpoints and crash after them. |
| d9a912e8 | remoteobjcat: the same, for the remote catalog | out of the fault model | no remote storage is configured, and it has the same model limit |
| d40d2414 | record: syncedOffset advanced only with a WAL histogram | not applicable | `Open` always sets `PrimaryFileOpHistogram` (open.go:310–314), so every DB W1 opens advances syncedOffset. The bug needs a bare `record.LogWriter`. |
| 4e40d1dc | vfs: disk_full SyncData/SyncTo, errorfs, memfs | not applicable | W1 uses none of these wrappers; it runs on simfs. |
| 47a8eb6e | wrong excise seqnum passed to ingestApply | reachable, not hit | W1 runs IngestAndExcise. The effects are a wrong seqnum in the MANIFEST's ExciseBoundsRecord, which no W1 check reads, and an EFOS-scan panic. W1 never creates an EFOS. It needs EFOS in the workload plus a check on excise records. It is separate from F5: F5's test still fails on master, which carries this fix. |
| #6229 (open) | WAL failover: recordQueue.push zeroes its own entry, so a synced commit hangs | reachable, not hit | W1 never configures WAL failover. It needs a secondary WAL dir. |
| #6139 (open) | a failing flush retries about 10^5 times a second with no backoff | mechanism seen, not identified | 11 notes that DB.flush "retries without backoff (its TODO)" and made a million attempts in zero time on a full disk. I treated that as a cost problem and charged 1 ms per failed disk operation, which hid it. A liveness check that bounds the retries per simulated second would have flagged it. |
| #5064 (open) | negative unreferenced value size (metrics) | reachable, not hit | W1 separates values (large=0.05/0.2), but it checks no metrics. It needs a metrics invariant at each boot or close. The issue holds only a graph, so the mechanism is unknown. |
| #4560 (closed) | MANIFEST corruption undetected | out of the fault model | needs bit rot in synced data |
| fde0deb1 | rowblk IsLowerBound with a synthetic suffix | reachable, not hit | needs external ingest with suffix replacement and a model-checking read workload. W1 has neither. |
| 4d308359 | iterv2 TrySeekUsingNext in the batch-refresh path | not applicable | merging_iter_v2.go doesn't exist at the base |
| 521683ee | colblk KeySeeker equalPrefix | not a bug at the base | the commit says the only caller passes a bare prefix, which can't trigger it |

**Counts, out of 13:**
- found by the baseline: 0;
- mechanism seen but not identified: 1 (#6139);
- reachable but not hit: 4;
- out of the fault model: 4;
- not applicable or not a bug: 4.

Taken plainly, the baseline found none of the benchmark. Its own
findings, F1–F6, are all outside the list.

What would have reached more:
- a liveness check on retry rates (#6139);
- an unordered-metadata mode in simfs (the three marker commits);
- EFOS and WAL failover in the workload (47a8eb6e, #6229);
- a metrics check (#5064).

**Update (step 2, go-dst-kit 3b28e8c):** with unordered directory
changes in simfs, the sweeps now reach 79b311b8 and 15b500fb (F13, in
11.1). d9a912e8 still needs remote storage. The score above is the
frozen baseline's; the rescore (step 4) counts again.

## 14. Pebble's open issues compared with the findings (Prince's request)

Read-only, with `gh`, on 2026-11-28, against upstream master f546ea14.

**Each finding:**

| Finding | Upstream | State on master f546ea14 |
|---|---|---|
| F1 blob Abort after a failed Finish | no issue found, open or closed | sstable/blob/blob.go unchanged since the base |
| F2 CheckLevels ignores iter.Error | none found | gatherBlobHandles still never checks Error() |
| F3 a failed blob rewrite leaks its FileRewriter | none found | blob_rewrite.go unchanged |
| F4 Open deletes on the word of an unsynced MANIFEST | none found | recovery.go still removes obsolete WALs at Open (its only change adds a legacy-format check) |
| F5 IngestAndExcise isn't atomic to readers | none open. The closed #6085 is the same apply-before-publish window in ingest with a different symptom: a compaction elides a version that a snapshot at N needs. It was fixed by #5982. | TestIngestAndExciseIsAtomicToReaders still fails on master (real FS) |
| F6 empty checkpoint MANIFEST before the first version edit | **open #6254** (2026-11-14), the same error text | the real-FS test fails on master. The simulation adds a trigger: an Open retried after a disk error. |

**Other open issues against this harness:**
- **#6255**, checkpoint WAL copying drops a NoSync batch but keeps a later
  ingest. This is reachable: W1 mixes NoSync batches, ingests, and
  checkpoints without WithFlushedWAL. But C6 accepts the result. It
  judges a checkpoint like a recovery: batches below a boundary plus
  every acknowledged ingest. Catching it needs C6 to require that a
  checkpoint holding an ingest also holds every batch sequenced before
  it. Pebble documents that promise only with WithFlushedWAL.
- **#6268** (recyclable chunks after a format ratchet) and **#6267**
  (pending blocks left out of syncedOffset): out of the fault model.
  Both need corruption of synced WAL bytes.
- **#6229, #6173 and #5330**: WAL failover, which W1 doesn't configure.
- **#6197**, an fd leak in copyCheckpointOptions on an io.Copy error:
  reachable through a read EIO during a checkpoint, but nothing checks
  open files. A generic simfs open-handle count would catch it.
- **#6203**, a discarded Close error: out of the fault model, because
  simfs never fails a Close.
- **#6139**: seen, not identified (13).
- **#6175 and #5726**, hardware or platform corruption: out of the fault
  model.
- **#6168, #6074 and #6075**: features W1 doesn't use
  (DeletableValueMerger, external ingest, tool/lsm).

## 15. Next round: proposal (nothing built yet; for Prince through the coordinator)

The shape follows raft's phases 1 and 2:
1. improve the fault model and how well the sweep covers it;
2. improve the workload and checks;
3. run again and rescore against section 13.

The run rule stays fixed. W1 remains one combined sweep with every fault
kind drawn per seed. Runs use small seed counts, stop at the first few
failures, and I state the total seeds and expected time before any run
over 10 minutes.

### 15.1 The fault model

**What real deployments meet that W1 doesn't model** (CockroachDB is
the guide):

| Gap | Real-world source | Benchmark items it reaches | Where it goes |
|---|---|---|---|
| Unordered directory metadata: an unsynced create, rename or remove survives a crash without an earlier one | XFS, ext4 without a journal commit between them, and the "high I/O load" in 79b311b8's message | 79b311b8, 15b500fb (d9a912e8 needs remote storage too) | simfs (15.4) |
| Disk stalls: every operation blocks for 100 ms to tens of seconds, then resumes | the dominant disk failure in CockroachDB production; its disk-stall detector and WAL failover exist for it | #6229 (with failover), and pebble's DiskSlow and health-check paths | simfs (15.4). Gray's slow disks already exist but are off in W1, and they only cover 10–100x of a ≤2 ms sync. |
| A second disk per machine (WALDir, a failover secondary) with its own faults | CockroachDB stores with a separate WAL disk, and WAL failover | #6229, #6173, #5330 | simfs mounts (15.4) |
| Errors on directory fsync, Create, Rename, Remove, Link, Close, Stat and List | real EIO and ENOSPC hit metadata too; simfs fails only file Sync (with data), Read and Write | #6203 (Close), plus Open's and Checkpoint's dir-sync paths | simfs (15.4) |
| Corruption of synced data (bit flips, a lost or misdirected write) | #4560, #6268, #6267, #6175 and #5726 are all in this family | #4560, plus the open #6268 and #6267 | simfs (15.4), with a check: corruption is reported (an error or a fail-stop), never silently dropped, at least for WAL formats with sync offsets (≥ FormatWALSyncChunks) |
| Process pauses (GC, VM stalls) | real; pebble's disk-health timers and failover monitor read the clock | #6229 (timing) | existing Pause class, switched on in W1 |

**Thinly covered fault kinds.** These come from a 300-seed sweep with all
fixes on (`-dst.json`, per seed). "Seeds" is the share of seeds that hit
a marker at least once.

| Marker | Seeds | Per seed |
|---|---|---|
| a failed close lost unsynced writes | 0.7% | 0.01 |
| ingest failed with a disk error | 1.3% | 0.02 |
| read after Open failed with a disk error | 6.7% | 0.09 |
| disk wrote a file back out of order (holes) | 13.3% | 0.16 |
| ingest and excise | 13.7% | 0.31 |
| a process died of a panic | 15.7% | 0.20 (now only fixed bugs) |
| power loss right after a checkpoint | 17.0% | 0.25 |
| disk tore a write | 18.7% | 0.21 |
| commit failed with a disk error | 22.7% | 1.07 |
| crash during a compaction | 28.0% | 0.39 |

Two causes stand out:
- **Features drawn on but never reached.** Ingest is on in 149 seeds
  and runs in 103. Checkpoints are on in 140 and run in 79. Flush and
  compact are on in 147, and a flush happens in 87. Within a 3 s fault
  phase, fail-stops (71% of seeds) and restarts eat the time before a
  feature's first use.
- **Rare outcomes need two events to meet.** A torn write or holes need
  a crash with unsynced data; an excise needs ingest and a snapshot-free
  seed.

Proposal:
- each feature that's on gets its first use within about 100 ms of
  every boot;
- the fault rates for torn writes and holes move so that each reaches
  at least 30% of seeds;
- each rare marker gets a coverage line in the sweep summary (15.4), so
  that 30% is measured rather than guessed.

I would not lengthen the fault phase. That doubles the cost.

**The 1 ms failed-operation cost (my miss on #6139).** costlyErrFS
charged 1 ms of simulated time for every failed disk operation. With it,
DB.flush's no-backoff loop became 1,000 retries a second: quiet enough
that no check noticed, while the cost model claimed realism. Replacement:
- **ENOSPC costs about 10 µs.** A write to a full disk fails in the
  syscall, with no device I/O. That is why #6139 measured ~10^4–10^5
  retries a second.
- **EIO costs a device error latency, drawn per seed, log-uniform from
  1 ms to 1 s.** NVMe fails fast; SCSI and cloud block devices retry
  internally. Linux's SCSI command timeout is 30 s with retries. I cap
  it at 1 s to keep runs moving and record the cap in DST.md.
- **The latency moves into simfs** (15.4): any adopter's failed
  operation costs time.

Cheap ENOSPC makes a hot loop expensive to simulate. So C12 (15.3) stops
the seed within the first 100 ms of the loop, rather than leaving the
1 ms cost to mask it.

**Where the contract and our model are unclear:**
1. **C6 strictness (#6255).** checkpoint.go says the checkpoint "will be
   equivalent to an iterator that acquired this same visible sequence
   number". WithFlushedWAL's doc says only that flag guarantees "any
   writes committed before calling DB.Checkpoint". Reading the two
   together: a checkpoint is some prefix of the commit sequence
   (possibly short of the visible number without WithFlushedWAL), and
   ingests are not exempt from the prefix.
   - Today C6 uses the crash-recovery rule: batches below a boundary,
     plus every acknowledged ingest. That rule is right for a crash,
     because an ingest is durable on its own while a NoSync batch isn't.
     It accepts #6255.
   - Proposed strict C6: the checkpoint equals the model's state at one
     boundary S. S is at least the durable floor, and at least the
     visible number at the call with WithFlushedWAL. No ingest above S
     may be present.
   - This needs the coordinator's or Prince's ruling, since it goes
     beyond the documented API.
2. **Retry with backoff (#6139).** No document promises it. The
   TODOs in DB.flush and handleCompactFailure ("count consecutive …
   errors and backoff") are pebble stating the intent. C12 would assert
   it.
3. **Metrics.** No invariants are documented. metrics.go defines
   ValueSize as including the referenced values, so ReferencedValueSize
   ≤ ValueSize, and the "unreferenced" difference ≥ 0, follow from those
   definitions (#5064).
4. **Open files after Close.** This is implicit: Close releases
   everything. I'd assert it only at a clean Close.

### 15.2 The workload (CockroachDB's use as the guide)

In order of benchmark value per cost:
1. **EFOS with IngestAndExcise.** CockroachDB uses this pair to send
   and receive replica snapshots. W1 creates no EFOS today, so
   47a8eb6e's EFOS-scan panic can't happen. Add EFOS over random spans,
   read through after an excise; reads at the EFOS are checked against
   the model. This also closes F5's "not covered" note.
2. **WAL failover.** It needs simfs's second disk and stalls (15.4).
   The primary stalls, writes fail over, the primary recovers, and
   crashes happen throughout, with C1–C3 unchanged. Reaches #6229,
   #6173 and #5330.
3. **Format ratchets mid-run.** CockroachDB ratchets on cluster
   upgrade. W1 picks a format only at the start. Add
   RatchetFormatMajorVersion at random points; it reaches #6268 with
   corruption faults on.
4. **CockroachDB's key schema and comparer (cockroachkvs) on a share of
   seeds.** Add MVCC suffixes, SeekPrefixGE, and bloom filters. Add
   range keys (MVCC range tombstones: RangeKeySet/Unset/Delete, with
   masking), SingleDelete and Merge. The model grows to cover these.
   This is the read side that 521683ee and fde0deb1 live in.
5. **External ingest with synthetic suffix and prefix** (online
   restore). It needs a remote object store that outlives machine
   crashes (15.4), and the model must apply the suffix rewrite. This is
   the most costly item and the least certain to pay off; I'd do it
   last.
6. **The read workload.** Mix SeekGE, SeekLT, Next, Prev,
   SeekPrefixGE, SetBounds, SetOptions, Clone and indexed-batch
   iterators with refresh, all checked step by step against the model
   (as C4 and C5 do). Iterator bugs need this, whichever key schema is
   in use.

### 15.3 Checks, each with a plant that shows it can fail

| Check | What fails it | Plant / negative case |
|---|---|---|
| C12 progress: a failing background job backs off | more than 50 BackgroundError events from one DB within 100 ms of simulated time | base Pebble itself (#6139, once ENOSPC is cheap). A candidate backoff fix (`dstbugs.Fix("flush-backoff")`, covering compactions as well) is the negative case. The plant `background-no-backoff` disables it, so the check is shown to fail after an upstream fix too. |
| C6 strict (if ruled so) | a checkpoint holding an ingest above its boundary, or short of the visible number with WithFlushedWAL | plant `checkpoint-wal-unflushed`: the WAL copy stops at an earlier offset. It is #6255's mechanism, made certain. |
| C13 open files | any file of the DB's directory still open after a clean Close (the harness's own handles excluded) | plant `checkpoint-leaks-options-file`: copyCheckpointOptions doesn't close its source on success, the shape of #6197 on a common path. It needs simfs's open-handle list (15.4). |
| C14 metrics | at each clean Close and in the quiet run: ReferencedValueSize and ReferencedBackingValueSize ≤ ValueSize; each level's table count and size equal to what `SSTables()` lists; no uint64 field above 2^62 (a wrapped negative) | plant `blob-metrics-double-count`: one blob reference is counted twice in the referenced size |
| C15 corruption is never silent (with the corruption fault) | Open or a read succeeds with an acknowledged synced write missing, where the corrupted bytes are below the WAL's sync offset (format ≥ FormatWALSyncChunks) or in an sstable or MANIFEST | plant `wal-ignore-sync-offset`: the reader treats every invalid chunk as EOF |

### 15.4 Library (each needs Prince's OK; generic, for rosedb and go-diskqueue too)

1. **simfs unordered directory metadata** (`Options.UnorderedDirs`,
   drawn per seed from its own stream, like holes).
   - At a crash, each unsynced directory change survives on its own:
     walk the journal in order, and for each name keep a prefix of its
     changes.
   - A rename touches two names and survives on both or neither. Once
     a change to a name is dropped, every later change to it is
     dropped too.
   - A directory Sync still makes that directory's earlier changes
     durable, but no longer other directories' changes.
   - A file whose name is dropped is gone with its data, even if it was
     fsynced. That is 79b311b8's hazard.
   - Law [dirs-unordered]: the surviving changes are, per name, a
     prefix; renames are atomic; a dir Sync is a barrier for its own
     directory.
   - Tests: a test that some crash keeps a later create and drops an
     earlier one (in another name), and a negative test that ordered
     mode never does so. Hand-break: the unordered path falls back to
     the prefix rule, so the first test fails.
2. **simfs errors on metadata operations, dir fsync and Close** (EIO;
   ENOSPC on Create and Link), with per-seed rates in DiskErrors. Law:
   a failed metadata operation changes nothing.
3. **simfs stalls and mounts.**
   - Stalls: a disk stops answering for a drawn time, log-uniform from
     100 ms to 30 s, and every operation blocks; this lives in Gray.
   - Mounts: a machine may have several disks under different paths,
     each with its own faults and stalls.
4. **simfs silent corruption.** At a crash or at rest, flip a byte in a
   synced block, or write a block to the wrong offset. It goes in its
   own fault class, so adopters that don't check for corruption don't
   get it.
5. **Failed-operation latency in simfs**, replacing costlyErrFS:
   ENOSPC about 10 µs, EIO drawn per seed from 1 ms to 1 s.
6. **simfs `OpenFiles() []string`**, for C13.
7. **dsttest's sweep summary gives seeds hit, not only summed counts.**
   Sums hide thin coverage: 531 torn writes sound like plenty but are
   18.7% of seeds.
8. **A question, not yet a proposal: a simulated object store.** An
   S3-like service on its own machine, durable across the adopter's
   crashes, with the existing service-outage faults. It's needed for
   external ingest and shared storage. Pebble's remote.Storage would
   adapt to it in the fork.

### 15.5 Order and cost

1. The cost model (15.1) and C12.
2. Library items 7, 1, 2, 5 and 6, after Prince's OK.
3. C13, C14 and strict C6 if ruled; EFOS; format ratchets.
4. Stalls and mounts, then WAL failover.
5. Corruption and C15.
6. The key schema and read workload.
7. External ingest, last.

Each step goes in with its plants, a 300-seed sweep (about 45 s), and
the plant test (about 4 min). The rescore against section 13 runs at
the end: 3,000 seeds, about 10 minutes at today's speed, announced
first.

## 16. Next round, step 1: the adopter side (as built)

**Library pinned: go-dst-kit af3b28b.**
- realworld.Default() replaces dstworld.Real(); dstworld.Or calls it.
- dstbugs is go-dst-kit's; Pebble's copy is gone.
- Every check is a named Always invariant (`w1_checks_test.go`), and C3
  and C8 also have a Final.
- TestDSTPlants runs on dsttest.Plants.
- **Seeds change by design:** shard counts (the block cache, the file
  cache, the remote objects' cache) come from the World's GOMAXPROCS,
  which a simulation draws per seed. The fixed count of 4 is gone, and
  the remote provider gets the DB's World for it.
- Regeneration is byte-for-byte apart from these changes, plus
  dstmigrate's own new rewrites in test files (rand.ExpFloat64,
  rand.Int32N and runtime.GOMAXPROCS on the real World).

**The cost model** (w1FS, dst_w1_fs_test.go): ENOSPC costs 10 µs, and
EIO costs the seed's device error latency, log-uniform from 1 ms to 1 s.
Reads, opens and metadata operations are charged too.

**Checks added, each with a plant:**

| Check | Plant | Caught (seeds) |
|---|---|---|
| C12 a failing background job backs off | background-no-backoff (base Pebble without the F7 fix) | 4/200 |
| C6 strict (contract from checkpoint.go's doc comment) | checkpoint-wal-unflushed: the WAL copy keeps only durable batches, plus every ingest | 5/300, every one strict-only |
| C13 Close closes Pebble's files | checkpoint-leaks-options-file | 5/200 |
| C14 metrics agree with their definitions | blob-metrics-double-count | 33/100 |

**Workload and coverage** (300 seeds, all fixes on, `-dst.json`; share
of seeds):

| Marker | Checkpoint 4 | Now |
|---|---|---|
| ingest (on in 149 seeds) | 103 seeds | 126 |
| checkpoint (on in 140) | 79 | 115 |
| flush (on in 147) | 87 | 117 |
| disk tore a write | 18.7% | 27.3% |
| holes | 13.3% | 16.7% |
| ingest and excise | 13.7% | 15.7% |
| power loss right after a checkpoint | 17.0% | 27.3% |
| ingest straight into the LSM (new: the ingest band) | — | 29.0% |
| power loss mid-workload (new) | — | 57.7% |

- Each enabled feature is used soon after every boot, in a random order.
- W1 causes its own power losses in 3/4 of the seeds (mean 50–400 ms
  after a boot).
- Half the seeds keep the top quarter of the keys for ingests only.
- Torn writes and holes stay under 30%. The library's draw caps holes
  at a third of the seeds (unordered mode only). The approved change,
  holes in Ordered mode too, is on go-dst-kit adopt/pebble 5459370.

**replay-past-corruption** was caught in 2/300 seeds at checkpoint 4. It
fell to 0/300 under the new cost model, before W1's own power losses.
With those power losses it is caught in 6–9/300. The reach came back
through coverage, and the cost model was not touched.

**Plant run (go-dst-kit af3b28b, all twelve fixes on).** Every plant is
caught by its own checks, with two exceptions:
- **wal-sync-noop:** one seed of 36 fails C14, through F8's second
  mechanism (a Pebble bug the plant's schedule reaches, not the plant).
- **checkpoint-wal-unflushed** was nondeterministic in four seeds. Its
  limit was a package variable that parallel seeds shared. It now goes
  through LogWriterConfig, and the rerun is deterministic and caught
  5/300.

| Plant | Caught |
|---|---|
| wal-sync-noop | 36/50 (C1, C3; one C14, above) |
| wal-drop-record | 40/50 |
| replay-past-corruption | 6/300 |
| replay-partial-batch | 32/50 |
| strict-tail | 30/50 |
| snapshot-off-by-one | 13/50 |
| iter-skips-memtable-tombstone | 27/50 |
| seekge-skips-equal | 25/50 |
| checkpoint-no-dir-sync | 18/200 |
| ingest-ignores-memtable-overlap | 19/50 |
| flush-stops-retrying | 8/200 |
| close-leaks-delete-pacer | 50/50 |
| blob-liveness-size | 19/50 |
| fatalf-on-read-eio | 9/200 |
| checkpoint-wal-unflushed | 5/300 |
| checkpoint-leaks-options-file | 5/200 |
| blob-metrics-double-count | 33/100 |
| background-no-backoff | 4/200 |

**Plant run on go-dst-kit 1a96475** (main with holes in Ordered mode
and dstmigrate's select rewrite; regenerated, so seeds shifted). Every
plant is caught by its own checks only, with no exceptions. Of
wal-sync-noop's 50 seeds none now reaches F8's second mechanism
(seed 5 did before the shift). Should one again, the plant row stays
C1 and C3, and the seed is listed here as F8. A 300-seed sweep with all
fixes is clean; torn writes 27.7% of seeds, holes 33.7% (from 16.7%:
Ordered seeds now draw them too).

| Plant | Caught |
|---|---|
| wal-sync-noop | 36/50 |
| wal-drop-record | 40/50 |
| replay-past-corruption | 12/300 |
| replay-partial-batch | 32/50 |
| strict-tail | 29/50 |
| snapshot-off-by-one | 13/50 |
| iter-skips-memtable-tombstone | 28/50 |
| seekge-skips-equal | 26/50 |
| checkpoint-no-dir-sync | 16/200 |
| ingest-ignores-memtable-overlap | 19/50 |
| flush-stops-retrying | 11/200 |
| close-leaks-delete-pacer | 50/50 |
| blob-liveness-size | 19/50 |
| fatalf-on-read-eio | 6/200 |
| checkpoint-wal-unflushed | 9/300 |
| checkpoint-leaks-options-file | 3/200 |
| blob-metrics-double-count | 33/100 |
| background-no-backoff | 5/200 |

**Findings from step 1:** F7 (#6139), F8 (#5064; two mechanisms),
F9 (#6255), F10 (new), F11 (#6197) and F12 (new), all in 11.1.

## 17. Step 2: go-dst-kit's new fault classes (as run)

**Library pinned: go-dst-kit 177e9e6** (main 4ed2672 plus Plant.KnownBase).
W1 runs with Crash, Kill, Disk, DiskErrors and Gray, a 30s recovery
phase. Its FS wrapper is gone: failed operations take time in simfs
(EIO 1ms to 1s per seed, ENOSPC 10µs), and C13 reads Machine.OpenFiles.
Corrupt is not on yet (after the workload piece, with C15).

Findings from step 2 (11.1): F13 (#5825, unordered dirs), F14 (new,
metadata/dirsync errors during Open), F15 (new, an excise on a read
error), F16 (upstream 4e40d1dc, checkpoint markers left open).

A 300-seed sweep with all fixes fails only seed 201 (F8's second
mechanism). The plant run passes; KnownBase seeds reported as known base
bugs: replay-past-corruption 201, checkpoint-wal-unflushed 201,
background-no-backoff 104 (all F8b).

| Plant | Caught (KnownBase not counted) |
|---|---|
| wal-sync-noop | 42/50 |
| wal-drop-record | 33/50 |
| replay-past-corruption | 11/300 |
| replay-partial-batch | 25/50 |
| strict-tail | 25/50 |
| snapshot-off-by-one | 14/50 |
| iter-skips-memtable-tombstone | 27/50 |
| seekge-skips-equal | 23/50 |
| checkpoint-no-dir-sync | 14/200 |
| ingest-ignores-memtable-overlap | 12/50 |
| flush-stops-retrying | 9/200 |
| close-leaks-delete-pacer | 50/50 |
| blob-liveness-size | 17/50 |
| fatalf-on-read-eio | 7/200 |
| checkpoint-wal-unflushed | 2/300 |
| checkpoint-leaks-options-file | 5/200 |
| blob-metrics-double-count | 29/100 |
| background-no-backoff | 3/200 |

## 18. Step 3, the workload: eventually file-only snapshots (as built)

**Library pinned: go-dst-kit 53ebebf.** It restarts a machine after a
power loss inside I/O during the fault phase. Before, nothing brought it
back until the phase ended: 95 of 300 W1 seeds lost power inside I/O,
some 3.5ms into a 3s phase.

- **Feature "eventually file-only snapshots"** (on in about a quarter of
  the seeds: with snapshots). The snapshot reads use EFOS:
  - one or two protected ranges, merged so they are ordered and
    disjoint, biased to the ingest band;
  - Gets and bounded iterators inside them (C4, one state for every
    read);
  - sometimes WaitForFileOnlySnapshot (1s context, delayed flush 0 or
    1ms) before reading.

  Plain snapshots and IngestAndExcise don't mix. EFOS and excises do, by
  contract, so with the feature on, excises run with snapshots on.
- **The adversarial excise.** It happens early in the run and then in a
  third of the ingests. The data is flushed into sstables first. A
  write goes into the snapshot's range but outside the excise span, so a
  memtable holds what the snapshot reads and the excise itself overlaps
  none. Then the EFOS is made over the span, a little wider, and
  IngestAndExcise runs. Three to six reads follow. This is the case
  ingest.go's exciseOverlapBounds comment describes.
- **Plant `excise-ignores-efos`** (C4, 300 seeds): the excise neither
  waits for the EFOS's memtables nor asserts afterwards. 8 of 300 seeds
  caught it in its sweep.
- **C10 now includes Pebble's assertions.** A panic for which
  errors.IsAssertionFailure holds is reported as C10 ("C10 CheckLevels
  and Pebble's assertions pass"). ingest-ignores-memtable-overlap reaches
  the EFOS assertion in ingest.go, which C10 names.
- **C13 leaves out files a failed Close left open** (w1Model.leftOpen,
  cleared at each boot). C13 doesn't judge a failed Close. Its leftovers
  used to count against the next Close: seed 109, a regression from
  switching to Machine.OpenFiles, which isn't per DB as w1FS was.
- Findings: F17 (Marker.Move removes the old marker before the new one is
  durable) and F18 (WaitForFileOnlySnapshot ignores its context while it
  waits), both in 11.1. A 300-seed sweep with all fixes is clean.

## 19. Step 3, the workload: the WAL on a second disk (as built)

- **w1cfg.walLayout**, drawn last, so seeds keep their earlier draws. The
  WAL stays in the data directory in half the seeds. A quarter have
  WALDir "wal/primary" on a disk mounted at "wal" (dsttest.Mount), and a
  quarter have WAL failover with its secondary at "wal/secondary".
- **Failover's thresholds are scaled to a 3s fault phase:**
  - the unhealthy latency is 20 to 200ms;
  - samples come every 5 to 50ms;
  - probes come every 20 to 200ms, with a healthy interval of 0.2 to 2s.

  Disk stalls and full disks are per disk, so either disk can fail alone.
  Coverage marks "a WAL written on the secondary" and "back on the
  primary"; in 300 seeds, 40 seeds failed over and failed back.
- A checkpoint is opened without WALDir or failover: it holds its own
  WALs.
- **Plant `recovery-skips-wal-secondary`** (C1, C2): recovery leaves out
  the failover secondary. 35 of 300 seeds caught it in its sweep.
- Findings: F19, F20 and F21 (11.1). A 300-seed sweep with all fixes is
  clean.
- **A migration bug: nondeterminism under failover.** In
  failoverManager.init, the rewrite turned time.Now into
  dstworld.Or(wm.opts.World).Now(). But init assigns wm only at its end,
  so wm.opts.World was nil there and the real clock was read.
  - The failover_source file's timestamp then varied in length, the disk
    usage varied by a byte, and so did when a full disk filled. Two runs
    of seed 4 in one process diverged about 1 time in 5.
  - The plant run reported seeds 10, 48 and 98 as nondeterministic.
  - Fixed in manual.py (in_func: o.World). A scan for other World reads
    through a receiver before it is assigned found none.
  - The dstmigrate rewriter has no guard against this.
  - **The whole class is closed now.** dstworld.Or(nil) is
    dst.Current() rather than realworld.Default(). In production that is
    the real World, after one atomic load. In a simulation it is the
    running goroutine's World, so a nil World read too early gets the
    simulated clock. NowMono and MonoToUTC use the same rule.
    - TestOrNil checks it. The hand-break, restoring realworld.Default(),
      fails it.
    - With manual.py's exact fix reverted, two in-process runs of seed 4
      match 15 times in 15.
    - The manual.py fix stays.

## 20. Step 3, the workload: format ratchets (as built)

- **Feature "format ratchets"** (half the seeds). RatchetFormatMajorVersion
  runs early, then in about an eighth of the admin steps, from the current
  format to a newer one.
  - A third of the ratchets that return are followed at once by a power
    loss, the adversarial moment for durability: 59 of 300 seeds.
  - The features that depend on the format (excise, EFOS, blob files)
    read the DB's format as it is at each step.
- **C16 "a ratcheted format holds".** After every Open and every clean
  reopen, the format is at least the configured one and every one a
  ratchet returned for. It is also no higher than the highest one asked
  for. A ratchet that fails with a disk error may or may not have moved
  the format. Any other error fails C16.
- **Plant `ratchet-skips-marker`** (C16, C3; 100 seeds): a public
  ratchet's upgrades update the in-memory version but never move the
  format-version marker. Open's own ratchet of a new DB still writes it.
  42 of 100 seeds caught it in its sweep: most by C16, and two by C3
  (tables of the lost format, in flushable ingests that Open can't load).
- **A model fix: an ingest in flight may fail after it gets its sequence
  number.** Later batches then publish past the gap. Readers' candidate
  states (statesIn) now include the states without the in-flight ingest.
  - Seed 130 had failed C4 with the background-no-backoff plant on: an
    ingest got seq 1009, then failed with EIO.
  - It is not a Pebble bug: the ingest returned its error, and nothing
    that was acknowledged was lost.
- **Known seeds shift.** F8b (C14) is now seed 185 under
  replay-past-corruption, and 216 went stale in all three plants that
  listed it. KnownBase reported both, as designed.
- crdb-schema-drops-logical now also counts C7. A key read back as
  another version fails the read-your-ingest check as well.
- **Results:**
  - The plant run passes (26 plants).
  - The no-plant 300-seed sweep, with all fixes, is clean. No new findings.
- The plant run passes. excise-ignores-efos seed 217 reaches F8's second
  mechanism: B000014 holds 1,148 bytes of values. A compaction output
  references 835 of them exactly, and an excised sibling estimates 574, so
  the references total 1,409. The seed is in that plant's KnownBase.

## 21. Step 3, the workload: CockroachDB's key schema (as built)

- **w1cfg.crdbKeys** (a third of the seeds, drawn last). The DB runs on
  CockroachDB's comparer and columnar key schema. Key k is version k%4 of
  roach key "r<k/4>": the bare key, then MVCC timestamps 3.0, 2.5 and 2.0,
  newest first as the comparer orders them. W1's keys still sort by index.
  - The key count is a multiple of 4. Excise spans are rounded out to
    whole roach keys, since excise takes prefix keys only.
  - The model maps keys both ways (w1Model.key and keyIndex). The scan's
    order check compares indexes, not bytes.
  - In 100 seeds, 20 had CockroachDB keys in columnar blocks.
- **internal/dstcrdb** is a generated mirror of cockroachkvs/cockroachkvs.go
  (manual.py). Package pebble's tests can't import cockroachkvs, whose
  blockproperties.go imports pebble.
- **Plant `crdb-schema-drops-logical`** (C2, C4, C5, C10; 100 seeds):
  cockroachkvs's columnar key writer drops a timestamp's logical part, so
  2.5 reads back as 2.0. It is planted in the source, so the mirror has it
  too. 27 of 100 seeds caught it in its sweep, most of them through
  Pebble's own assertions (C10).
- The plant run passes with 22 plants. The keys shifted the seeds, so
  excise-ignores-efos seed 217's F8b went stale and was removed from
  KnownBase.
- readAll's "a key never written" and decode errors are now labelled C4.
  One was unlabelled, a failure of no check.
- **A model fix: an ingest in flight may fail after it gets its sequence
  number.** Later batches then publish past the gap. Readers' candidate
  states (statesIn) now include the states without the in-flight ingest.
  - Seed 130 had failed C4 with the background-no-backoff plant on: an
    ingest got seq 1009, then failed with EIO.
  - It is not a Pebble bug: the ingest returned its error, and nothing
    that was acknowledged was lost.
- **Known seeds shift.** F8b (C14) is now seed 185 under
  replay-past-corruption, and 216 went stale in all three plants that
  listed it. KnownBase reported both, as designed.
- crdb-schema-drops-logical now also counts C7. A key read back as
  another version fails the read-your-ingest check as well.
- **Results:**
  - The plant run passes (26 plants).
  - The no-plant 300-seed sweep, with all fixes, is clean. No new findings.

## 22. Step 3, the workload: the read workload (as built)

- **checkIterIn's absolute moves.** In about a quarter of its steps, and
  whenever it has run off the end, the iterator makes an absolute move.
  It ends positioned and the model replays it (modelMoves):
  - SetBounds to new random bounds, then First or Last;
  - SeekPrefixGE, up to six Nexts within the prefix, then a SeekGE or
    SeekLT back out of prefix mode;
  - Clone with the same options, replacing the iterator, then a seek.

  The model's prefix is the key itself under W1's comparer and the roach
  key's four versions under cockroachkvs (w1Model.prefix). Every move is
  checked against one state, as before, and order and bounds at each
  step (C5).
- **w1cfg.bloom** (half the seeds, drawn last) puts a 10-bit bloom filter
  on every level, for Get and SeekPrefixGE.
- **Plants:**
  - `clone-drops-bounds` (C5, C4): Clone drops the bounds. 26 of 50
    seeds.
  - `bloom-false-negative` (C4, C7): the filter says absent for a quarter
    of the hashes. 12 of 50 seeds, by Gets, by SeekPrefixGE and by C7's
    reads after an ingest.
  - The older iterator plants still catch: seekge-skips-equal 25/50,
    iter-skips-memtable-tombstone 23/50, snapshot-off-by-one 7/50.
- **Not yet built:** SetOptions, indexed-batch iterators with refresh,
  and the rest of 15.2 item 4: range keys, SingleDelete and Merge.
- **Finding F22** (11.1): EFOS.Get swallows a blob read error.
- The plants that reach seed 216's F8b list it in KnownBase.
  replay-partial-batch also names C6, since a checkpoint's WAL replay
  takes the partial batch too (seed 3).
- The 300-seed sweep with all fixes fails only seed 216, which is F8's
  second mechanism. B000017 holds 18,087 bytes of values; a compaction
  output references all 18,087 exactly, and an excised sibling's estimate
  adds 8,523.

## 23. Step 3, the workload: SingleDelete and Merge (as built)

- **SingleDelete under its contract** (w1cfg.sdBand, half the seeds). The
  bottom keys, a multiple of 4 and at least 4, form a band that only
  writer 0 writes. It writes a Set when the key is absent in the model
  and a SingleDelete when the key is present, so each SingleDelete meets
  exactly one Set.
  - Nothing else writes the band: other writers, ingests, the EFOS step's
    write, the quiet run and the probe all start above it.
  - After a band batch fails with a disk error (it may or may not be
    applied), band writes stop for that boot.
  - The model applies a SingleDelete ('x') as a delete.
- **C17 "a SingleDelete meets exactly one Set"** fails on Pebble's
  PossibleAPIMisuse event, IneffectualSingleDelete or
  NondeterministicSingleDelete. Under W1's discipline neither should
  happen.
  - The event is judged at the next state check that passes: after a
    recovery, and after the quiet run. A history that broke breaks the
    discipline too, so C1 or C2 is the failure to report.
  - C17 still catches what the state alone can't show. wal-drop-record
    once dropped a SingleDelete between two Sets, so the recovered state
    was a prefix but two Sets remained (seed 15). C17 is in that plant's
    checks now.
- **Merge** (w1cfg.merges, half the seeds): a third of the writers' sets
  become Merges, under w1Merger, whose result is the newest operand. That
  is order-sensitive and decodes as the write it came from. The model
  applies a Merge ('m') as a Set. Coverage over 300 seeds: Merge in 137,
  SingleDelete in 140.
- **The F7 candidate fix (background-backoff) now covers compactions.**
  A failed compaction waits 1ms, doubling to 1s, before it gives up its
  slot, and a success resets the wait.
  - Seed 231 failed C12: 44 compactions in 30ms on a full disk, #6139's
    compaction half. The fix had covered flushes only.
  - The background-no-backoff plant turns both off.
- **Plants:**
  - `merge-older-wins` (C4, C2, C7; 50 seeds): a forward merge takes
    older operands as newer ones. 14 of 50.
  - `singledel-keeps-set` (C4, C2, C17; 100 seeds): a compaction drops a
    SingleDelete and keeps its Set. 38 of 100.
- **A model fix: an ingest in flight may fail after it gets its sequence
  number.** Later batches then publish past the gap. Readers' candidate
  states (statesIn) now include the states without the in-flight ingest.
  - Seed 130 had failed C4 with the background-no-backoff plant on: an
    ingest got seq 1009, then failed with EIO.
  - It is not a Pebble bug: the ingest returned its error, and nothing
    that was acknowledged was lost.
- **Known seeds shift.** F8b (C14) is now seed 185 under
  replay-past-corruption, and 216 went stale in all three plants that
  listed it. KnownBase reported both, as designed.
- crdb-schema-drops-logical now also counts C7. A key read back as
  another version fails the read-your-ingest check as well.
- **Results:**
  - The plant run passes (26 plants).
  - The no-plant 300-seed sweep, with all fixes, is clean.

## 24. Step 3, the workload: range keys and masking (as built)

- **The model.** With w1cfg.rangeKeys (half the seeds), a state has one
  more slot per (unit, suffix): the range key's value there, or 0.
  - A unit is what range-key bounds can split: a key, or under crdbKeys
    a roach key's four versions (the bounds are bare keys).
  - The suffixes are timestamps 4.0, 2.1 and 1.0 under crdbKeys. They
    fall between the points' 3.0, 2.5 and 2.0, so a mask hides some
    versions and not others. Without crdbKeys there is one empty suffix.
  - Ops: 'R' sets every stride-th slot (id 0 is an Unset), and 'D'
    clears a run of slots (RangeKeyDelete, and an excise's range keys).
  - Because range keys are part of the state, every existing check
    covers them unchanged: recovery (C1, C2), checkpoints (C6), the quiet
    run, and C4 reads.
- **readAll** scans points and ranges together. Each range key's bounds
  must be keys written, at unit boundaries (C5), with suffixes and values
  written, in suffix order (C4, C5).
- **checkRanges** is a reader op, a third of reads when range keys are on.
  - It scans random bounds forward and backward. Under crdbKeys, two
    thirds of scans are masked at 5.0, 3.0, 2.01 or 1.5.
  - The two directions must agree (C5).
  - Some candidate state must explain every position (C4):
    - every point the mask doesn't hide;
    - every range key at its start, clipped to the lower bound;
    - neighbouring units with the same keys merged (defragmented);
    - the bounds and keys at each position.
- **Writers** give a sixth of their ops to RangeKeySet, Unset or Delete
  (3:1:1), over 1 to 4 units.
- **Coverage over 300 seeds:**
  - RangeKeySet in 129, Unset in 127, Delete in 126;
  - an iterator read range keys in 88;
  - a range key masked a point in 19.
- **Plants** (100 seeds each, caught by their own checks):
  - `rangekey-set-older-wins` (coalescing): 41.
  - `rangekey-unset-ignored`: 42.
  - `rangekey-delete-elided-early` (compaction elision): 33.
  - `masking-ignores-threshold`: 10 (C4).
- **F23 was found here** (11.1): a compaction loses its inputs on a
  range-key block read error. Its fix is in knownFixes.
- With all fixes, the no-plant 300-seed sweep is clean.

## 25. Step 3, the workload: iterator SetOptions (as built)

- **checkRanges runs up to two more scans after `SetOptions`.** It now
  runs on every seed: with range keys on, a third of reads; otherwise an
  eighth.
  - After each scan, half the time it calls SetOptions and scans again.
  - Three times in four the new options are fresh: new bounds, key types
    (points, ranges, or both) and, under crdbKeys, a mask.
  - The other time they are the same options, which takes SetOptions'
    fast path.
  - One candidate state must explain every scan: the iterator's view of
    the DB doesn't move.
- **rangePositions takes the key types.**
  - Points only: every point, and no mask, since there are no range keys.
  - Ranges only: the range-key starts only.
- **Coverage over 300 seeds:** an iterator was checked after SetOptions in
  185 seeds.
- **Plant `setoptions-keeps-key-types`** (C4, C5): the slow path keeps the
  old key types. Caught in 52 of 100 seeds.
  - A first plant, which skipped passing new bounds to the range-key
    stack, changed nothing. A direct test showed the same results with and
    without it, because the bounds reach the range keys another way.
  - So it was replaced, not kept as a plant that can't fail.

## 26. Step 3, the workload: indexed-batch iterators with refresh (as built)

- **indexedOnce**, a tenth of reads, opens an indexed batch, writes to it,
  reads through it, and discards it.
  - Writes: 1 to 6 Sets, Merges, Deletes and DeleteRanges, plus
    RangeKeySet and RangeKeyDelete when range keys are on. Any key works:
    the batch is never committed.
  - checkRanges reads through `ib.NewIter`. Before each SetOptions it
    writes more, and SetOptions must refresh the view.
  - Scan j must read the DB at one candidate state with the batch's
    first marks[j] ops on top (view).
  - A final `ib.Get` must see all of the batch over the DB's state now.
- **Coverage over 300 seeds:**
  - an indexed batch's iterator was checked in 191 seeds;
  - checked after a refresh in 183.
- **Plants** (C4, 100 seeds each):
  - `batch-refresh-skipped`: SetOptions doesn't refresh the view. 47.
  - `batch-iter-drops-rangedels`: the batch's own range deletions are left
    out of its iterator. 51.
- With all fixes, the no-plant 300-seed sweep is clean.
- **Checks widened in the plant run.** Each plant now also counts a check
  that catches a consequence of its own break:
  - merge-older-wins counts C5: forward and reverse merges disagree.
  - singledel-keeps-set counts C6: the resurrected key is in a
    checkpoint.
  - ingest-ignores-memtable-overlap counts C2: after a crash, the ingest
    sits below writes that came before it.
  - rangekey-delete-elided-early counts C6: the resurrected range keys
    are in a checkpoint.
  - F8b's known seed moved to 149, then went stale. No plant hits F8b in
    the last run, so there is no KnownBase entry now.
- **A determinism gap, closed.** An indexed batch's skiplists seed their
  node-height generator from the global one (batchskl Init). So once W1
  read through indexed batches, seed 31 ran differently from run to run:
  the plant run reported it, and 5 replays gave 2 to 6 distinct traces.
  - The fix is the one the memtables already had: a batch with a
    simulated World seeds its skiplists from it (Batch.dstSeed, at Init,
    Reset and the lazy range-del and range-key indexes).
  - Seeds 31 and 4 then gave one trace in 8 replays each.
  - Bisecting confirmed the cause: the commit before indexed batches was
    deterministic on seed 31.
- **Fix switches test the switch first.** The rule (dstbugs's package doc,
  learned on raft): a switch's off path must be the original code
  exactly.
  - Most conditions read only locals or fields first. Those were
    reordered to put dstbugs.Fix first:
    - checkpoint-empty-manifest
    - manifest-durable-before-marker
    - open-error-waits-for-background-work
    - checkpoint-drops-wal-dir
    - marker-durable-before-removing-old
    - blob-abort-after-finish
    - F21's first site
  - Two changed their off paths:
    - F15's off path no longer calls the iterator's Error().
    - F21's second site off path is `_ = switchToNewDir(dir)` again.
  - No switch read a lock, channel or clock before testing itself.
- **The quiet run's first read retries a disk error** (up to 50 times,
  100ms apart).
  - Seed 26's first read at 3s, just after faults stopped, failed with
    an EIO opening a table's footer, from a read failed at 2.98s. A
    second read went through.
  - An error that persists into the quiet run still fails the check.

## 27. Upstream drafts (not posted)

### F23: a compaction succeeds and deletes its inputs after a range-key block read error

**Title:** compact: a compaction that fails to read its first range-key
block succeeds with no output and deletes its inputs

**Body:**

A compaction whose input has range keys can lose all of its inputs'
data, points included, if the first read of a range-key block fails.
The compaction then reports success, installs an empty output and
deletes its inputs.

Where it happens:
- `compact.Iter.First` calls `i.iter.First()`. If that returns nil, it
  doesn't check `i.iter.Error()`. It goes on to `Next`, which sees no
  key and returns nil with `i.err` unset.
- `iterNext` does check `i.iter.Error()` when its input runs out. #6253
  (f546ea14) fixed a neighbouring case there.
- The input is a `keyspan.InterleavingIter`. When its range-key
  iterator fails in `First`, it keeps the error in `i.err` and returns
  nil, and its `Close` returns only the point iterator's error. So
  `Runner.Finish`'s `iter.Close()` doesn't surface the error either.
- So `compactAndWrite` sees an empty input and no error. The version
  edit removes the inputs and adds no outputs. In our run the event log
  read: `compacted(default) L0 [000061 000066] (12KB) + L6 [000058]
  (3.9KB) -> L6 [] (0B)`, right after an EIO reading 000066's range-key
  block, from `compact.NewRunner` → `Iter.First` →
  `InterleavingIter.First` → `LevelIter.First` → `newRangeKeyIter` →
  `readRangeKeyBlock`.

Reproduction (real disk, master f546ea14):
- Two L0 tables, each with the same 200 keys and a range key.
- Reopen, so the cache is cold, and Get one key, which loads each
  table's point blocks.
- Make the next ReadAt on one of the tables fail with EIO. The first
  such read is the compaction's range-key block read.
- `Compact` returns nil, and a full scan finds 0 of the 200 keys.
- The same test with no range keys passes: there, every failing read
  fails the compaction.

```go
// eioFS fails one ReadAt of one file, after letting skip reads through.
type eioFS struct {
	vfs.FS
	target string
	armed  atomic.Bool
	skip   atomic.Int64
}
type eioFile struct {
	vfs.File
	fs   *eioFS
	name string
}

func (fs *eioFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	f, err := fs.FS.Open(name, opts...)
	if err != nil {
		return nil, err
	}
	return &eioFile{File: f, fs: fs, name: name}, nil
}

func (f *eioFile) ReadAt(p []byte, off int64) (int, error) {
	if f.fs.armed.Load() && strings.HasSuffix(f.name, f.fs.target) && f.fs.skip.Add(-1) < 0 {
		f.fs.armed.Store(false)
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: syscall.EIO}
	}
	return f.File.ReadAt(p, off)
}

func TestCompactionRangeKeyReadError(t *testing.T) {
	dir := t.TempDir()
	efs := &eioFS{FS: vfs.Default}
	opts := &Options{FS: efs, FormatMajorVersion: FormatNewest,
		DisableAutomaticCompactions: true, Comparer: testkeys.Comparer}
	key := func(i int) []byte { return []byte(fmt.Sprintf("k%05d", i)) }
	d, err := Open(dir, opts)
	require.NoError(t, err)
	for round := range 2 {
		for i := range 200 {
			require.NoError(t, d.Set(key(i), bytes.Repeat([]byte("v"), 100), nil))
		}
		require.NoError(t, d.RangeKeySet(key(10*round), key(10*round+50), []byte("@5"), []byte("rk"), nil))
		require.NoError(t, d.Flush())
	}
	var table string
	for _, ls := range d.DebugCurrentVersion().AllLevelsAndSublevels() {
		for m := range ls.All() {
			table = fmt.Sprintf("%s.sst", m.TableBacking.DiskFileNum)
		}
	}
	require.NoError(t, d.Close())

	d, err = Open(dir, opts) // a cold cache
	require.NoError(t, err)
	defer d.Close()
	_, closer, err := d.Get(key(0)) // loads the point blocks
	require.NoError(t, err)
	closer.Close()
	efs.target = table
	efs.armed.Store(true)
	err = d.Compact(context.Background(), key(0), key(1000), false)

	it, _ := d.NewIter(nil)
	n := 0
	for valid := it.First(); valid; valid = it.Next() {
		n++
	}
	require.NoError(t, it.Close())
	// Fails on master: err == nil and n == 0.
	require.True(t, err != nil || n == 200, "Compact returned %v and left %d of 200 keys", err, n)
}
```

Suggested fix: in `compact.Iter.First`, when the input's `First` returns
nil, record its error as `iterNext` does:

```go
	if i.iterKV != nil {
		i.curSnapshotIdx, i.curSnapshotSeqNum = i.cfg.Snapshots.IndexAndSeqNum(i.iterKV.SeqNum())
	} else if err := i.iter.Error(); err != nil {
		i.err = err
		return nil
	}
```

Separately, `InterleavingIter.Close` could return its own `i.err`. Then
an error that every positioning call missed would still surface at
Close.

Validation in our fork: the fix (`compaction-first-checks-error`) passes
the test above. A 1000-seed all-fixes DST sweep with it shows no
liveness regression. The sweep's only failures were two seeds of a
separate marker bug (F17's second path) and one known blob-reference
metrics mismatch.

### F25: comment on #984 (Open builds on an unsynced MANIFEST tail)

A comment on the closed issue, which describes this sequence, rather
than a new issue.

**Comment:**

The second scenario here, recovery building on MANIFEST edits that
were left in the page cache after a failed sync, still happens on
master (f546ea14). It loses data in a test with no special filesystem
behaviour beyond Linux's after a failed fsync: the failed writes stay
readable, and a power loss drops them. It doesn't need direct I/O,
memory pressure, or a remote filesystem.

The sequence (found by a deterministic simulation; the test below
scripts it on MemFS and errorfs):

1. Process A writes a=1. The WAL's sync fails, so Pebble stops
   (`fatal commit error`). a=1 is in the WAL, readable, never durable.
2. Process B opens and replays a=1. Its flush fails once (a table
   sync); meanwhile a move compaction writes a new MANIFEST. The retried
   flush's edit, which makes A's WAL obsolete, is appended to that
   MANIFEST, and the sync fails. Pebble stops, still inside Open, before
   it has created a WAL of its own.
3. Process C opens. It reads the MANIFEST with the edit, so A's WAL is
   obsolete, and there is no WAL to replay. Open makes no version edit,
   so it writes no new MANIFEST. C serves a=1 and acknowledges b=2 with
   `Sync`.
4. Power fails. The edit is lost, and so is the WAL's tail. After
   recovery b=2 is there and a=1, which C served before it, is gone.

`logAndApply` already counts on the step that's missing:

> NB: Any error from this point on is considered fatal as we don't know
> if the MANIFEST write occurred or not. Trying to determine that is
> fraught. Instead we rely on the standard recovery mechanism run when a
> database is open. In particular, that mechanism generates a new
> MANIFEST and ensures it is synced.

Open generates a new MANIFEST only with its first version edit. When it
has nothing to replay, the edit doesn't come before Open accepts
writes. Then writes become durable on top of a MANIFEST tail that never
will be. That is the "rotate MANIFEST on recovery" proposed above. The
deletion half of this issue (Open deleting WALs on the word of that
tail) is the same root.

```go
package pebble

import (
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/cockroachdb/pebble/vfs"
	"github.com/cockroachdb/pebble/vfs/errorfs"
)

// stoppingLogger stands in for a process that dies at a Fatalf: the goroutine
// that calls it stops for good, and dead tells the FS to fail every later
// operation of that process, as if it were gone.
type stoppingLogger struct {
	dead  *atomic.Bool
	fatal chan string
	once  sync.Once
}

func (l *stoppingLogger) Infof(string, ...interface{})  {}
func (l *stoppingLogger) Errorf(string, ...interface{}) {}
func (l *stoppingLogger) Fatalf(format string, args ...interface{}) {
	l.dead.Store(true)
	l.once.Do(func() { l.fatal <- errors.Newf(format, args...).Error() })
	select {}
}

// noLockFS lets a restarted process take the lock its dead predecessor
// held (the kernel drops a dead process's locks).
type noLockFS struct{ vfs.FS }

func (noLockFS) Lock(string) (io.Closer, error) { return io.NopCloser(nil), nil }

func isManifest(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "MANIFEST-")
}

// TestOpenDoesNotBuildOnAnUnsyncedManifest runs this sequence on Linux fsync semantics, which vfs.MemFS models when a sync
// fails before reaching it: the failed writes stay readable until power is
// lost.
//
//  1. A writes a=1, and the WAL's sync fails: Pebble stops. a=1 is in the
//     WAL in the page cache, and will never be durable (not acknowledged).
//  2. B's Open replays that WAL. Its flush fails (a table's sync fails)
//     and is retried. Meanwhile a compaction (a move: no table to sync)
//     writes a new MANIFEST. The retried flush's edit, which makes A's WAL
//     obsolete, is appended to it, and that sync fails: Pebble stops,
//     inside Open, before it creates a WAL of its own.
//  3. C's Open reads the MANIFEST with the edit still in it: there is no
//     WAL to replay, so Open writes no new MANIFEST. C serves a=1 and
//     acknowledges b=2 with Sync.
//  4. Power fails. The edit is lost, and so is A's WAL tail, so a=1 is;
//     b=2, synced after a=1 was served, is not.
func TestOpenDoesNotBuildOnAnUnsyncedManifest(t *testing.T) {
	mem := vfs.NewCrashableMem()

	// 1. A.
	var deadA, armedA atomic.Bool
	logA := &stoppingLogger{dead: &deadA, fatal: make(chan string, 1)}
	fsA := errorfs.Wrap(mem, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if deadA.Load() {
			return errors.New("the process is dead")
		}
		sync := op.Kind == errorfs.OpFileSync || op.Kind == errorfs.OpFileSyncData
		if armedA.Load() && sync && strings.HasSuffix(op.Path, ".log") {
			return syscall.EIO
		}
		return nil
	}))
	dA, err := Open("db", &Options{FS: fsA, Logger: logA, DisableAutomaticCompactions: true})
	if err != nil {
		t.Fatal(err)
	}
	// An L0 table for B's move compaction.
	if err := dA.Set([]byte("z"), []byte("0"), Sync); err != nil {
		t.Fatal(err)
	}
	if err := dA.Flush(); err != nil {
		t.Fatal(err)
	}
	armedA.Store(true)
	go func() { _ = dA.Set([]byte("a"), []byte("1"), Sync) }()
	select {
	case msg := <-logA.fatal:
		t.Logf("A stopped: %s", msg) // a=1 is written, its sync failed
	case <-time.After(10 * time.Second):
		t.Fatal("vacuous: the WAL's sync failure didn't stop A")
	}

	// 2. B.
	var deadB, rotated atomic.Bool
	logB := &stoppingLogger{dead: &deadB, fatal: make(chan string, 1)}
	fsB := noLockFS{errorfs.Wrap(mem, errorfs.InjectorFunc(func(op errorfs.Op) error {
		if deadB.Load() {
			return errors.New("the process is dead")
		}
		sync := op.Kind == errorfs.OpFileSync || op.Kind == errorfs.OpFileSyncData
		switch {
		case sync && strings.HasSuffix(op.Path, ".sst") && !rotated.Load():
			return syscall.EIO
		case op.Kind == errorfs.OpCreate && strings.Contains(op.Path, "marker.manifest."):
			rotated.Store(true) // the move's MANIFEST, synced, is current
		case sync && isManifest(op.Path) && rotated.Load():
			return syscall.EIO
		}
		return nil
	}))}
	openedB := make(chan error, 1)
	go func() {
		_, err := Open("db", &Options{FS: fsB, Logger: logB, L0CompactionThreshold: 1})
		openedB <- err
	}()
	select {
	case msg := <-logB.fatal:
		t.Logf("B stopped: %s", msg)
	case err := <-openedB:
		t.Fatalf("vacuous: B's Open returned (%v) without its MANIFEST sync stopping Pebble", err)
	case <-time.After(20 * time.Second):
		t.Fatal("vacuous: B neither stopped nor returned")
	}

	// 3. C.
	dC, err := Open("db", &Options{FS: noLockFS{mem}, DisableAutomaticCompactions: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, closer, err := dC.Get([]byte("a")); err != nil {
		t.Fatalf("vacuous: C doesn't serve a=1: %v", err)
	} else {
		closer.Close()
	}
	if err := dC.Set([]byte("b"), []byte("2"), Sync); err != nil {
		t.Fatal(err)
	}
	// 4. The power loss, right after b=2's sync returned.
	crashed := mem.CrashClone(vfs.CrashCloneCfg{})

	d, err := Open("db", &Options{FS: crashed})
	if err != nil {
		t.Fatalf("Open after the power loss: %v", err)
	}
	defer d.Close()
	has := func(k string) bool {
		_, closer, err := d.Get([]byte(k))
		if err == nil {
			closer.Close()
		}
		return err == nil
	}
	if !has("b") {
		t.Fatal("vacuous: b=2, acknowledged synced, didn't survive the power loss")
	}
	if !has("a") {
		t.Fatal("after the power loss, b=2 (acknowledged synced) survived without a=1, which C served before it")
	}
}
```

Suggested fix: at the end of Open, if no version edit has written a
MANIFEST yet (`d.mu.versions.manifest == nil`), apply an empty edit
with `ForceManifestRotation`. That writes a synced snapshot and moves
the marker before Open returns:

```go
		if d.mu.versions.manifest == nil {
			if _, err := d.mu.versions.UpdateVersionLocked(func() (versionUpdate, error) {
				return versionUpdate{
					VE:                      &manifest.VersionEdit{},
					JobID:                   jobID,
					ForceManifestRotation:   true,
					InProgressCompactionsFn: func() []compactionInfo { return nil },
				}, nil
			}); err != nil {
				return nil, err
			}
		}
```

The edit goes after the new WAL is created, where Open sets the last
memtable's log number. With it the test passes. A 1000-seed DST sweep
of our fork with it has no failures. Open's own obsolete-file deletion
still runs before it. Our fork also defers that until a new MANIFEST
exists, since a power loss could otherwise take the tail after the
files are gone.

### F26: a checkpoint's remote object catalog is deleted by its first rotation

**Title:** remoteobjcat: a checkpoint's first catalog rotation deletes
its only catalog file

**Body:**

A checkpoint of a DB with remote objects can stop opening after the
checkpoint's own first catalog write. No crash is needed, and it
happens in every build. Seen on master f546ea14.

- The catalog names its files after its marker's iteration:
  `createNewCatalogFileLocked` creates
  `makeCatalogFilename(c.mu.marker.NextIter())`, moves the marker, then
  removes `c.mu.catalogFilename`, the file it replaces.
- `Catalog.Checkpoint` copies the catalog under its current name
  (`c.mu.catalogFilename`), with a new marker in the checkpoint
  directory, whose first `Move` is iteration 1.
- When the source's file is `REMOTE-OBJ-CATALOG-000002` (the source has
  rotated once, e.g. its second Open that wrote a catalog batch), the
  checkpoint's first rotation is iteration 2. Its new file therefore
  has the same name: `Create` truncates the copied file, the new state
  is written, and the marker moves. Then the "old" file is removed,
  which is the current one.
- The next Open fails: `could not open remote object catalog file
  "REMOTE-OBJ-CATALOG-000002" ... file does not exist`.

```go
package pebble

import (
	"context"
	"fmt"
	"testing"

	"github.com/cockroachdb/pebble/objstorage/objstorageprovider"
	"github.com/cockroachdb/pebble/objstorage/remote"
	"github.com/cockroachdb/pebble/sstable"
	"github.com/cockroachdb/pebble/vfs"
)

// TestCheckpointCatalogSurvivesReopens checks that a checkpoint of a DB
// with remote objects can be opened, written, and opened again.
//
// The remote object catalog names its files by its marker's iteration:
// a new catalog file is REMOTE-OBJ-CATALOG-<next iteration>, and the one
// it replaces is removed. A checkpoint copies the catalog under its
// current name, with a new marker at iteration 1. When that name is
// REMOTE-OBJ-CATALOG-000002 (the source rotated its catalog once), the
// checkpoint's first new catalog file takes the same name: it overwrites
// the current one, then removes "the old one", its own file. The next
// Open fails: the marker names a file that doesn't exist.
func TestCheckpointCatalogSurvivesReopens(t *testing.T) {
	mem := vfs.NewMem()
	ext := remote.NewInMem()
	loc := remote.MakeLocator("ext")
	opts := func() *Options {
		o := &Options{FS: mem, FormatMajorVersion: FormatNewest}
		o.RemoteStorage = remote.MakeSimpleFactory(map[remote.Locator]remote.Storage{loc: ext})
		return o
	}
	n := 0
	ingest := func(d *DB) {
		n++
		name := fmt.Sprintf("ext-%d.sst", n)
		obj, err := ext.CreateObject(name)
		if err != nil {
			t.Fatal(err)
		}
		w := sstable.NewWriter(objstorageprovider.NewRemoteWritable(obj), d.opts.MakeWriterOptions(0, d.TableFormat()))
		key := []byte(fmt.Sprintf("k%d", n))
		if err := w.Set(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		size, err := ext.Size(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.IngestExternalFiles(context.Background(), []ExternalFile{{
			Locator: loc, ObjName: name, Size: uint64(size),
			StartKey: key, EndKey: key, EndKeyIsInclusive: true, HasPointKey: true,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	catalogs := func(dir string) (names []string) {
		ls, _ := mem.List(dir)
		for _, f := range ls {
			if len(f) > 18 && f[:18] == "REMOTE-OBJ-CATALOG" {
				names = append(names, f)
			}
		}
		return names
	}

	// The source rotates its catalog once: REMOTE-OBJ-CATALOG-000002.
	for range 2 {
		d, err := Open("db", opts())
		if err != nil {
			t.Fatal(err)
		}
		ingest(d)
		if n == 2 {
			if err := d.Checkpoint("ckpt"); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("the source's catalogs: %v; the checkpoint's: %v", catalogs("db"), catalogs("ckpt"))

	// The checkpoint, opened and written: its catalog rotates.
	d, err := Open("ckpt", opts())
	if err != nil {
		t.Fatal(err)
	}
	ingest(d)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("the checkpoint's catalogs after its first rotation: %v", catalogs("ckpt"))

	d, err = Open("ckpt", opts())
	if err != nil {
		t.Fatalf("the checkpoint doesn't open again: %v", err)
	}
	defer d.Close()
	for i := 1; i <= n; i++ {
		if _, closer, err := d.Get([]byte(fmt.Sprintf("k%d", i))); err != nil {
			t.Fatalf("k%d: %v", i, err)
		} else {
			closer.Close()
		}
	}
}
```

Suggested fix: in `Catalog.Checkpoint`, copy the catalog to the name the
checkpoint's marker will give it, `makeCatalogFilename(1)`, and `Move`
the marker to that name. That keeps file names and marker iterations in
step. A guard in `createNewCatalogFileLocked` not to remove a file with
the new file's name would also stop the deletion, but the overwrite
would stay. With the fix the test passes.

### F27: a WAL corruption in its last 32KB block is read as a torn tail

New issue (no upstream match; related to, but not the same as, #6267).

**Title:** record: a WAL corruption in the WAL's last block is never
confirmed, and recovery drops the synced writes after it

**Body:**

A WAL that is corrupted in its last 32KB block (every WAL smaller than
32KB, and the tail of every WAL) replays as if it ended at the
corruption. `pebble.Open` succeeds and silently drops acknowledged
`pebble.Sync` writes after it, although the WAL holds sync chunks that
prove those bytes were synced. Seen on master f546ea14.

- On an invalid chunk, `Reader.nextChunk` calls `readAheadForCorruption`,
  which reads ahead for a WAL sync chunk whose `syncedOffset` passes
  `invalidOffset`. It starts with the **next** 32KB block
  (`r.blockNum+1`). The chunks after the invalid one in its own block are
  never examined.
- In the WAL's last block, there is no next block: read-ahead hits EOF and
  returns `ErrUnexpectedEOF`, and replay treats the WAL as torn there.
- The intact chunks right after the corrupt one, in the same block,
  record a `syncedOffset` past it. The reader has the proof in `r.buf`
  and doesn't look.

How this differs from #6267: #6267 is a wrong watermark (`flushLoop`
omits pending blocks from `syncedOffset`), so no chunk vouches for bytes
that were synced. Here the watermark is right, and a chunk in the same
block does vouch, but the reader only looks at later blocks.

Repro (MemFS, FormatNewest): open, `Flush` once so the WAL is created at
the new format (else #6268 applies: the first WAL has no sync chunks),
write 40 keys of 50 bytes, each with `Sync` (about 3KB, one block),
take a crash clone, flip one bit, reopen.

| bit flipped at | Open | synced keys kept |
|---|---|---|
| 13 | nil | 0 of 40 |
| 40 | nil | 0 of 40 |
| 200 | nil | 2 of 40 |
| 1685 | nil | 19 of 40 |

```go
func TestWALCorruptionInLastBlockIsReported(t *testing.T) {
	const n = 40
	for _, off := range []int64{13, 40, 200, 1685} {
		t.Run(fmt.Sprint(off), func(t *testing.T) {
			mem := vfs.NewCrashableMem()
			d, err := Open("db", &Options{FS: mem, FormatMajorVersion: FormatNewest})
			require.NoError(t, err)
			require.NoError(t, d.Flush()) // a WAL with sync chunks (#6268)
			for i := range n {
				require.NoError(t, d.Set([]byte(fmt.Sprintf("k%03d", i)), bytes.Repeat([]byte("v"), 50), Sync))
			}
			fs := mem.CrashClone(vfs.CrashCloneCfg{})
			require.NoError(t, d.Close())
			wal := newestLog(t, fs, "db") // the highest-numbered .log
			flipBit(t, fs, wal, off)      // read a byte, xor 4, write it back, sync
			d, err = Open("db", &Options{FS: fs, FormatMajorVersion: FormatNewest})
			if err == nil {
				got := countKeys(d, n)
				d.Close()
				t.Fatalf("Open succeeded with %d of %d synced keys after a bit flip at %d", got, n, off)
			}
			require.True(t, IsCorruptionError(err) || strings.Contains(err.Error(), "invalid chunk"), "%v", err)
		})
	}
}
```

The opposite direction must still hold: a torn tail (300 zero bytes, 300
random bytes, or the last chunk again cut short, appended after the
synced records) opens with every key. Our test does both.

Candidate fix: in `readAheadForCorruption`, before reading the next
block, scan the rest of the current block (`r.buf[:r.n]` after
`invalidOffset`) at every offset for an intact WAL sync chunk (a
WAL-sync encoding, this log's number, a valid checksum) and return the
corruption if its `syncedOffset` passes `invalidOffset`. The scan runs
only when a chunk is already invalid, so it costs nothing on a clean
replay. A chunk from a recycled file is excluded by the log number. With
it on, the torn tails above still open, and a 1000-seed simulated crash
sweep (torn writes, holes, unordered writes, no corruption) has no new
Open failures.

### F29: comment on #4560 (MANIFEST corruption is undetected)

#4560 was closed as stale on 2026-10-19, unfixed. A comment asking to
reopen it, with a repro and a fix that needs no format change.

**Comment:**

This still happens on master f546ea14, and the loss is permanent, not
just a replay that stops early.

Repro (MemFS, FormatNewest, automatic compactions off): 8 keys, each
`Set` with `Sync` and then `Flush`ed, so each is a table added by its own
synced MANIFEST edit. Take a crash clone, flip one bit in the MANIFEST,
reopen.

| bit flipped at | Open | keys kept | tables left |
|---|---|---|---|
| 20% of the MANIFEST | nil | 2 of 8 | 2 of 8 |
| 50% | nil | 4 of 8 | 4 of 8 |
| 80% | nil | 7 of 8 | 7 of 8 |

Replay stops at the corrupt record as at a clean end. The tables that
later edits added are then unreferenced, and Open's obsolete-file scan
deletes them.

A fix without MANIFEST sync offsets: `logAndApply` writes one edit and
syncs it before the next is written, so only a MANIFEST's last record
can be torn. When replay stops at an invalid record (not at EOF), look
for an intact record start (a full or first chunk with a valid checksum,
inside its block) anywhere after it. If there is one, the invalid record
was not the last: report a corruption instead of ending the replay.
This also covers an edit that fails to decode (the same break in
recovery). It is a heuristic, not proof: a corrupt **last** record still
reads as a torn one. Sync offsets in the MANIFEST, as proposed above,
would close that too.

With it, the three cases fail Open with a corruption error. A torn tail
(200 zero bytes, 200 random bytes, or the last record again cut short)
still opens with every key. A 1000-seed simulated crash sweep has no new
Open failures.

### F34: a failed Open leaks the data directory's handle when the remote object catalog fails to load

**Title:** objstorage: Open leaks a directory handle when the remote
object catalog fails to load

**Body:**

With remote storage configured, an `Open` that fails while loading the
remote object catalog leaves the data directory open. A process that
retries `Open` leaks one handle per failed attempt.

Where it happens:
- `remoteobjcat.Open` calls `atomicfs.LocateMarker`, which opens the
  directory (`fs.OpenDir`) and keeps it in the returned `Marker`.
- If `loadFromCatalogFile` or `marker.RemoveObsolete` then fails, `Open`
  returns the error without closing the marker.
- In `objstorageprovider.open`, when `remoteInit` fails after
  `p.remote.catalog` is set (for instance in `sharedcache.Open`, or in
  `ensureStorageLocked` for an object's locator), only `p.localClose()`
  runs; the catalog and the cache aren't closed.

Reproduction: a DB with `Experimental.RemoteStorage` set and a creator
ID (so a catalog file exists), closed, then reopened through a VFS that
fails reads of the `REMOTE-OBJ-CATALOG-*` file with EIO. The `Open`
fails as expected; the data directory is still open afterwards. A test
doing this is ready (a wrapping VFS that counts open files).

A fix: close the marker on those two error paths in
`remoteobjcat.Open`, and close the cache and catalog in `open` when
`remoteInit` fails. Same code on master.

### F35 (a comment for #6255): Checkpoint under WAL failover, after the WAL sync

**Comment:**

A second path to the same violation, with WAL failover configured, and
one that a WAL sync after the capture doesn't close.

`Checkpoint` takes `d.mu.log.manager.List()` at its capture and copies
only those segments. Under failover, records still queued in the
failover writer at the capture can be written to a segment created
after that list: when the primary stalls, the switch rewrites the
queue's records to a new segment in the secondary. A sync after the
capture (the fix suggested here) waits for exactly that switch, so the
records below the visible sequence number are durable, but in a segment
the copy never reads. The checkpoint keeps a later ingest (it's in the
MANIFEST) and loses the earlier write.

Reproduction: WAL failover with a controllable unhealthy-latency
threshold; stall writes to the primary's log files; a NoSync `Set` of
`a`; an `Ingest` of `z`; lower the threshold; `Checkpoint`. The
checkpoint holds `z` and not `a`. A test doing this is ready.

A fix: after the sync, take each captured log's segments from a fresh
`List()` (the copy still stops at the visible sequence number).

### #6229 (a comment): a test and a candidate fix

**Comment:**

A deterministic test for this, driving `recordQueue` directly:
`initialBufferLen` pushes of NoSync records, a `pop` of them all (a sync
completing), then a push of a synced record. That record's entry is
zeroed, and popping it reports 0 syncs, so its `Done` is never called.
With one more push before the pop, the buffer doubles first and nothing
is lost, which matches the sequence in the description: the window is a
single push.

A fix that keeps the reclaim in the producer: clear the slots in
`[lastTailObservedByProducer, t)` before writing the new entry instead
of after. The slots being cleared were freed by consumers, and the new
slot `h % m` is only among them in exactly this case, so writing last
makes it safe. The test passes with that change.

### F36: DB.Close leaks the data directory's handle when closing the MANIFEST fails

**Title:** db: Close leaks the manifest marker's directory handle when
the MANIFEST's Close fails

**Body:**

`versionSet.close` closes `vs.manifestFile` and then `vs.manifestMarker`,
returning at the first error. If closing the MANIFEST fails (close(2) can
return EIO, and the descriptor is released anyway), the marker, which
holds an open handle on the data directory, is never closed. `DB.Close`
returns the error and the handle leaks.

Reproduction: a VFS whose MANIFEST files return EIO from Close (after
closing); open a DB, write, Close. Close returns EIO and the data
directory is still open. A test doing this is ready.

A fix: close both and return the first error. Same code on master.

### F37: a failed catalog marker Move deletes the catalog the marker names

**Title:** remoteobjcat: a failed marker Move removes the new catalog
file, which the marker may already name, so the DB never opens again

**Body:**

`createNewCatalogFileLocked` writes a new `REMOTE-OBJ-CATALOG-<iter>` file
and calls `c.mu.marker.Move(filename)`. If Move returns an error, the
function closes and removes the new file. But Move's own doc says: "If
Move returns an error, the current value of the marker may be the old
value or the new value." Move creates the new marker file first; if
anything after that fails (the marker file's Sync or Close), the new
marker exists and names the file that was just removed. The next Open
locates the marker with the highest iteration and fails: "could not open
remote object catalog file ...: file does not exist". It fails at every
Open after that.

Reproduction: remote storage configured; a VFS whose marker files for
`remote-obj-catalog` return EIO from Close (after closing); the first
catalog write (`SetCreatorID`) fails with "moving marker: input/output
error"; Close and reopen: Open fails. A test doing this is ready.

A fix: when Move fails, keep the new catalog file (close it, don't remove
it). If the marker still names the old file, the new one is only an
obsolete file. Same code on master.

### F38 (the SyncDir half): the catalog's Checkpoint leaks its marker after a failed directory sync

**Comment or small issue:**

`Catalog.Checkpoint` locates the checkpoint's catalog marker (which opens
the checkpoint directory), then calls `catalogMarker.SyncDir()` before the
Move (added with the durability fix). On a SyncDir error it returns
without closing the marker, so the directory handle leaks. The Move error
path right after it does close the marker (since 4e40d1dc); this one was
missed. A fix: `_ = catalogMarker.Close()` before returning there too.

## 28. Step 3, the workload: external ingest (in progress)

- **External files.**
  - With featExternal, two thirds of ingests without an excise write
    their file to the run's in-memory object store (w1cfg.ext). The store
    is outside the simulated disks, so it outlives every crash.
  - They ingest it with IngestExternalFiles, with a synthetic prefix:
    every file key lacks its first byte.
  - Under crdbKeys, the bounds are bare keys, and half the files also get
    a synthetic suffix. Those hold bare keys only, one per roach key,
    read back as version 1, 2 or 3.
  - The model treats an external file as an ingest.
  - Objects are named once per run (m.extObjs): Pebble knows an external
    backing by its name.
- **Coverage over 300 seeds:** external ingest in 32 seeds, with a
  synthetic suffix in 5.
- **Plants:**
  - `external-drops-prefix` (C4, C7; 200 seeds): 20.
  - `external-drops-suffix` (C4, C7; 300 seeds): 4. That is low,
    because synthetic suffixes are rare (crdbKeys seeds only).
- **F8b is masked in the harness (w1Masks), not per plant.** Remote
  storage in every run moved F8b's signature onto seeds 33 and 94. Those
  seeds failed C14 in the no-plant baseline and in nearly every plant's
  sweep. Per-plant KnownBase entries went stale every time the schedule
  moved.
  - The mask is by name, like memberlist's N2. It skips only C14's
    `ReferencedValueSize > ValueSize`, and only in runs that tried an
    excise (F8b's precondition). The rest of C14 still runs.
  - Each masked failure counts as Sometimes("a known base bug masked:
    F8b").
  - Remove it once F8b has a fix switch.
  - blob-metrics-double-count, the C14 plant, still fails 53 of 100.
- **The 1000-seed all-fixes hunt with the mask, F25, F26 and the
  catalog fix: clean.**
- **The plant run: every row passes except recovery-skips-wal-secondary,
  whose seed 53 is nondeterministic (open).**
  - Across runs, seed 53 under that plant fails C1 at boot 3 or at boot
    4, about half each. Both are the plant's own check. It is the same
    at GOMAXPROCS=1 and with -dst.v.
  - Without the plant, and with a plant seed 53 never reaches
    (external-drops-prefix), it replays identically (6/6 and 4/4).
  - The logs diverge in boot 1, at about 0.69s, before any crash. Boot 1
    is a fresh DB, so the plant can only have changed which FS
    operations ran (Scan skips the secondary WAL dir). The divergence is
    an unlogged scheduling choice.
  - Surviving GOMAXPROCS=1 points at map iteration order or an unseeded
    random source, not a raw goroutine's timing.
    - Ruled out: the failover clock (the World's) and dstbugs (no state
      that schedules).
    - Candidate, not checked: checkpoint.go ranges over a map
      (virtualBackingFiles) to build a version edit.
  - Two `-dst.v` logs match through line 1166, spawn lines included.
    The first difference is w0's next batch (its draw and its time). So
    the goroutine sets matched, and a scheduling choice differed. The
    diff doesn't name the site.
  - Sorting the map ranges in VersionEdit.Encode (DeletedTables,
    DeletedBlobFiles) and in checkpoint.go (virtualBackingFiles), in a
    throwaway build, still splits it (2 at boot 3, 6 at boot 4). So
    those aren't it.
  - Production code has no direct time.Now or global math/rand calls.
    MemFS has some, but the simulation doesn't use it.
  - With go-dst-kit main's step locator (9aa30d1), extended locally to
    compare resume sites and random-stream states: at step 18996 one
    reader, with no yield, runs checkIterIn on an eventually-file-only
    snapshot's iterator. The step begins with a block-cache
    `Value.Release`. After `SetBounds`, the same `Last()` finds r004 in
    one run and nothing in the other.
  - The experiments:
    - Invariants off: deterministic (8/8, another history).
    - Releases never free (Value.free and manual.Free no-ops):
      deterministic (10/10).
    - Fresh processes: still split, so this isn't cross-run process
      state.
    - So it is use-after-release. Something reads a block buffer after
      its value is released, and what it reads depends on when.
  - Open, parked after the timebox. Not found yet: who holds the
    released handle. It is Pebble's iterator (a finding) or the harness
    reading past a Close.
  - Migration fixes made on the way (none resolves 53):
    - problemspans' clock was passed as `crtime.NowMono`, a function
      value the rewriter missed. It now runs on the World's clock.
    - Thirteen package-level sync.Pools outside the migrated packages
      are now dst.Pools (go-dst-kit [pools-dont-cross-seeds]).
- **ratchet-skips-marker also counts C10.** Seed 79 under it fails a
  Pebble assertion ("format major version 023 does not support blob
  files"). That is the plant's own effect, a DB back at an older format.
- **F24 was found here** (11.1).
- **Seed 235, resolved: F25** (11.1, upstream #984). It is not caused by
  F17's second-path fix. Two things misled the first narrowing:
  - With the fix off, the run diverges at 0.81s, long before the loss.
    The extra sync is a scheduling point and a fault draw, so the fix-off
    pass was another history, not a counterexample.
  - The history that loses data involves no marker at all.
  - Not yet understood. Seeds 817 and 880 need the format marker's half
    only.

## 29. Step 4: silent corruption (C15)

- **The fault.** TestDSTW1Corrupt is W1's faults plus go-dst-kit's
  `Faults.Corrupt`: a bit flip or a misdirected 4KB page, in live and
  durable bytes, about every 0.9s of the 3s fault phase. 50 seeds by
  default. Each is reported through `Harness.OnCorrupt`.
- **C15: corruption is never silent.** After a corruption, a run's
  failure is judged (w1Corrupt.judge, dst_w1_corrupt_test.go):
  - Pebble reported it: an error that is a corruption error or reads
    like one, an Open that fails, or a read or checkpoint that fails
    that way. The run is known corrupt and stops being judged. C8 and
    C3's finals don't apply.
  - A data check (C1, C2, C4–C7, C16, C17) that fails otherwise becomes
    C15: wrong data, passing as good.
  - Allowed: C1 or C6 (durable writes lost) when every corruption so far
    hit a WAL or a MANIFEST (or metadata that holds no data), and no
    reader took one for a torn tail that a later record proved synced.
    The model no longer holds, so the run stops there too (logged as
    "C15: allowed silent loss").
- **What tells the judge a reader was wrong** (hooks, nil in
  production, set only by the harness):
  - `record.DSTOnTornTail`: a WAL reader took an invalid chunk for a
    torn tail. It is given the largest synced offset any intact sync
    chunk after it records, in its own block (the F27 scan) or the
    blocks it read ahead. Past the invalid offset means a misread.
  - `DSTOnManifestTail`: MANIFEST replay stopped at an invalid record. It
    is told whether an intact record follows (F29's scan).
  - So the allowance is by evidence, not by file kind: it covers exactly
    the losses no reader can tell from a torn tail.
- **What is allowed, and why (classified, all by design):**
  - The last synced records of a WAL, which no later chunk vouches for.
    Seed 38: a misdirected page (from 36864, written at 102400) over
    000010.log's last synced records. Nothing after it records a synced
    offset past it, and the hook confirms it (no misread). A reader can't
    tell that from a torn tail.
  - A checkpoint's WAL copies (seeds 9, 23, 183). `wal.Copy` writes every
    record and syncs once, at Close. Each chunk's synced offset is from
    the copy's writer, which never synced before Close, so nothing
    vouches, and Pebble's own Checkpoint did sync the files (at Close)
    before returning. A corruption there is a tail case by construction.
    (checkpoint.go also writes sync chunks only for formats
    `> FormatWALSyncChunks`, where Open uses `>=`; that makes no
    difference given the above.)
  - A MANIFEST's last record (seed 94: the checkpoint's MANIFEST). With
    F29's fix on, every remaining silent MANIFEST loss is a last record.
  - A WAL without sync chunks: F28, below.
- **The C8 failures were the harness.** Seeds 25, 50, 57, 74, 137, 165
  (and 9, 23, 94, 183 once the allowance existed): an allowed loss
  returned from the machine without finishing the quiet run, so C8 fired.
  The run now ends at an allowed loss (w1Corrupt.over), and they pass.
- **Findings:**
  - **F27 `wal-corruption-scans-own-block` (new; §27 draft).** On an
    invalid chunk, readAheadForCorruption looks for a vouching sync chunk
    from the next 32KB block on, never in the rest of the corrupt chunk's
    own block. A corruption in a WAL's last block reads as a torn tail,
    and the synced writes after it are lost silently. Not #6267 (a wrong
    watermark): here the watermark is correct, in the same block.
    - `TestWALCorruptionInLastBlockIsReported` (dst_f27_test.go): bit
      flips at 13, 40, 200, 1685. Without the fix, Open succeeds with 0,
      0, 2 and 19 of 40 synced keys. With it, a corruption error. Fails
      on master f546ea14.
    - `TestWALTornTailStillOpens`: zeros, garbage, a cut chunk appended.
      Passes with and without the fix: the scan doesn't turn a torn tail
      into an Open error.
    - Candidate fix: scan the rest of the block, at every offset, for an
      intact sync chunk of this log whose synced offset passes the
      invalid one (Reader.maxSyncedInBlock). The 1000-seed all-fixes
      crash hunt (no corruption) is clean with it.
    - With the fix off, the 200-seed corrupt sweep fails C15 on seed 20
      (000068.log: "a WAL reader took the invalid chunk at 33272 for a
      torn tail, but a later chunk records 60618 synced").
  - **F28 = upstream #6268 (open, filed 2026-11-24; known, no fix).**
    The LogWriter fixes its chunk format at creation. Open creates the
    first WAL before it ratchets the format, so a new DB's first WAL
    (and the live WAL at any ratchet across FormatWALSyncChunks) has no
    sync chunks until it rotates. A corruption in it is read as a torn
    tail. Found when F27's test used a new DB's first WAL; #6268
    describes exactly this. Not a draft. The harness allows those losses
    (w1Corrupt.oldWAL: a WAL created below FormatWALSyncChunks), like a
    masked known bug. The F27 and F29 tests flush first to avoid it.
  - **F29 `manifest-corruption-checks-later-records` (= upstream #4560,
    closed stale 2026-10-19 unfixed; §27 draft is a comment there).**
    MANIFEST replay breaks on any invalid record as at EOF. A corrupt
    middle record drops every later edit, and Open's obsolete-file scan
    then deletes the tables they added: the loss is permanent.
    - `TestManifestCorruptionIsReported` (dst_f29_test.go): 8 keys, each
      flushed by its own edit; bit flips at 20%, 50%, 80%. Without the
      fix, Open succeeds with 2, 4 and 7 of 8 keys (and as many tables).
      With it, a corruption error. Fails on master.
    - `TestManifestTornTailStillOpens`: zeros, garbage, a cut record.
      Passes both ways.
    - Candidate fix: each edit is synced before the next is written, so
      only the last record can be torn. When replay stops at an invalid
      record, an intact record start after it (a full or first chunk with
      a valid checksum, inside its block; dstRecordAfter) makes it a
      corruption. A corrupt last record still reads as torn: upstream's
      proposal (sync offsets in the MANIFEST) would close that.
    - With the fix off, the corrupt sweep fails C15 on seeds 142
      (ckpt-2's MANIFEST) and 174.
- **Plant:** `wal-ignore-sync-offset` (read-ahead ignores the synced
  offsets of later blocks; C15, 200 seeds): 1 of 200, via the hook.
- **Runs (all fixes, at this commit):**
  - 200-seed corrupt sweep: clean (was 21 of 100 before F27, F29 and the
    classifications).
  - 1000-seed crash hunt (TestDSTW1, no corruption): clean.
- Seed 53 (§28) stays parked open: use-after-release, next step refcount
  tracing of the released block-cache value.

## 30. The rescore against section 13 (3000 seeds)

TestDSTW1, seeds 0–2999, every known fix on, keep going (4.5 minutes),
then TestDSTW1Corrupt the same way.

**The first pass failed 4 seeds. Each replays alone, the same way, twice:**
- **1271 (C4, "garbage value (0 bytes)") = upstream #6253, fixed on
  master by f546ea14 after our base.** A failed value-block read in a
  compaction, at the end of its input, was overwritten by the input's nil
  error: the compaction installed the key with an empty value. Backported
  as `compaction-keeps-value-error`; seed 1271 passes with it, and with
  only it.
- **1914 (C10, "Release called on a BufferPool with in-use buffers") =
  F30 `compaction-elision-returns-read-error` (new; no upstream match;
  the same on master).** While a compaction elides a SingleDelete,
  skipDueToSingleDeleteElision checks i.err right after nextInStripe,
  before the stripe change, and panics on it. nextInStripe sets i.err on a
  read error of the input (and returns newStripeNewKey, i.iterKV nil), so
  one read EIO during that compaction kills the process, in every build.
  The other `panic(i.err)` sites check for sameStripe first, where i.err
  can't be set. Unwinding, a deferred BufferPool.Release panics as well
  (its check is unconditional), and that message hides the first. Found
  from the panic's stack: go-dst-kit's scheduler now logs it (adopt/pebble).
  Candidate fix (ours): return, leaving i.err; Next's loop ends on a nil
  iterKV and the compaction fails with the error. Seed 1914 passes with it,
  and with only it. A unit test is still to do.
- **1314 (C9, record.NewLogWriter.func2 still running after Close) = F31
  `open-error-closes-wal-writer` (new; no upstream match; the same on
  master).** Manager.Close requires its writers closed ("REQUIRES:
  Writers and Readers have already been closed"). Open's error path
  closes the WAL manager (maybeCleanUp) without closing d.mu.log.writer.
  The standalone manager closes its writer anyway; the failover manager
  doesn't. So an Open that fails after creating its WAL (here an ENOSPC
  creating a later file) leaks the failover LogWriter: its flushLoop
  goroutine and its file, one set per retried Open. Found by logging each
  LogWriter's creation and close: WAL 000003's failoverWriter was never
  closed. Candidate fix (ours): close the writer before the manager on
  that path. Seed 1314 passes with it. A unit test is still to do.
- **2130 (C1: an acknowledged, synced excise-ingest lost) is open.**
  WAL on its own disk. The ingest is acked at 2.542s, then a crash. Boot
  6's Open hits a directory-sync EIO and fails. A crash then loses its
  unsynced removals (MANIFEST-000046, OPTIONS-000047, WALs 000048 and
  000053), and boot 7 recovers without the ingest.
  - It is not 47a8eb6e: backported as `excise-seqnum-to-apply`, it still
    fails.
  - It also fails with no fixes at all (as C6, another history).
  - With open-writes-new-manifest, open-trusts-unsynced-manifest or
    manifest-durable-before-marker off it passes. Each of those diverges
    long before the ingest (at 0.01–1.7s), so those passes are other
    histories and say nothing.
  - Next: trace boot 6's Open (what it deletes, and which MANIFEST the
    marker names afterwards) and boot 7's recovery.

**Second pass, with the four new switches in knownFixes: 1 of 3000
(seed 2130).** So the new fixes cause no new failure in 3000 seeds.

**Section 13, rescored (13 items):**

| Item | Baseline | Now |
|---|---|---|
| 79b311b8 marker before MANIFEST durable | out of the model | **found** (F13, unordered directories) |
| 15b500fb the same, for a checkpoint | out of the model | **found** (F13) |
| d9a912e8 the same, for the remote catalog | out of the model | **found**: seed 562, C6 (a checkpoint's catalog marker without its file) once remote storage was in every run; backported with 077bb4f9 |
| d40d2414 syncedOffset only with a histogram | not applicable | not applicable |
| 4e40d1dc vfs: multiple bugs | not applicable | **found in part**: F16 is its checkpoint.go fix (markers left open on a failed Move). The rest (disk_full, errorfs, memfs) is still not applicable |
| 47a8eb6e excise seqnum to ingestApply | reachable, not hit | reachable, not hit (EFOS is in the workload now; no check reads ExciseBoundsRecord). Backported |
| #6229 failover recordQueue.push | reachable, not hit | reachable (failover in a quarter of seeds), not hit in 3000 |
| #6139 flush retries without backoff | seen, not identified | **found** (F7) |
| #5064 negative unreferenced value size | reachable, not hit | **found** (F8) |
| #4560 MANIFEST corruption undetected | out of the model | **found** (F29, corruption faults) |
| fde0deb1 rowblk IsLowerBound, synthetic suffix | reachable, not hit | reachable (external ingest with suffixes, the read workload), not hit |
| 4d308359 iterv2 | not applicable | not applicable |
| 521683ee colblk KeySeeker | not a bug | not a bug |

**Counts:** found 7 (one in part), against 0 at the baseline; reachable
but not hit 3; not applicable or not a bug 3.

**The corrupt half (TestDSTW1Corrupt, seeds 1–3000, every fix on; run in
500-seed chunks).** Seeds 1–200 had been clean. Over 3000, about 50 seeds
failed, and two chunks hung. Classified, about an hour's timebox:
- **"pebble: closed" panics (443, 1314, 1346, 1829, 2132, 2245, 2334,
  2408): the harness.** w1Run's `fail` sets stop, but a writer or reader
  already waiting on life's read lock took it after a failed reopen and
  used the closed DB. A real failure ends the simulation, so this showed
  only once C15's judge skipped failures and let runs go on. Writers,
  readers, flushOnce and compactOnce now check stop after taking the lock.
  All 8 pass.
- **F32 `table-stats-skips-corrupt-blob` (new; the same on master; no
  upstream match): the step-limit livelocks (1109, 1144, 1964, 2378).**
  scanBlobFileProperties sets moreRemain on any error reading a blob
  file's properties. The initial table stats load never completes, and
  collectTableStats is rescheduled at once, forever: a goroutine spins on
  a corrupt blob file, with no backoff and no error reported. Candidate
  fix (ours): report a corruption error (BackgroundError) and skip that
  file; other errors still retry. All 4 pass with it.
  `TestTableStatsFinishWithCorruptBlobFile` (dst_f32_test.go, MemFS, a
  byte flipped 20–100 bytes from a blob file's end): without the fix the
  stats never load in 5s; with it they load and the corruption is
  reported.
- **F33 `blob-rewrite-reports-failure` (new; the same on master; no
  upstream match): the hangs (504, 2843).** blobFileRewriteCompaction.
  Execute returns nil even when the rewrite failed; the error goes only to
  the BlobFileRewriteEnd event. compact() never sees it: no
  BackgroundError, no backoff (F7's included), and RecordError is a TODO
  anyway ("Track problematic blob files and avoid re-picking the same blob
  file compaction"). The picker takes the same blob file again at once. In
  seed 504, blob file 46 failed its checksum 46,202 times, each attempt
  creating, syncing and removing an output file (that is what made the
  wall time explode). Candidate fix (ours): return the error, and skip a
  failed blob file for 30s (5 minutes on a corruption), as table
  compactions do with problem spans. Both pass with it. My first version
  only recorded the failure, and changed nothing: the event log showed why.
  No unit test yet.
- **C15 as C2 after a MANIFEST bit flip (225, 445, 610, 839, 2331):
  parked, the allowance unchanged.** The idea: a lost last MANIFEST
  record (a flush's edit) leaves a hole, not a lost suffix. A plain test
  didn't show it: WAL recycling keeps the flushed WAL, so the lost edit's
  data replays again. The seeds' holes need that WAL deleted or reused.
  WALs other than the last replay strictly (strictWALTail), so a WAL
  corruption can't make a hole silently.
- **Parked, with guesses:**
  - 2030 (an sstable page misdirected from 4096 to 0): block checksums
    don't cover a block's offset, so a page of whole valid blocks moved
    within a file reads as good. By design, likely.
  - 405 (ingest-1.sst, the ingest's source file, corrupted): corrupt input
    ingested. Probably reported later, or a checksum gap; unchecked.
  - 1834 (C10 BufferPool again, with F30's fix on): another site that
    panics on an iterator error, likely.
  - 2643 (failover_source plus OPTIONS): still C15 after failover_source
    became metadata (607, 1756, 2003 pass with that fix).
  - 222, 320, 1450, 1539, 1749, 1878, 2294, 2536, 2549, 2582, 2631, 2839,
    2841: mixed flips across sstables, blob files, checkpoint files and the
    MANIFEST. Not looked at.
- **2130 (W1, parked after one trace).** Boot 6's Open replays nothing
  from WAL 53 (its two writes were unsynced, lost), then hits a
  directory-sync EIO. The next crash loses its removals (MANIFEST-000046,
  OPTIONS-000047, WALs 48 and 53), and boot 7 recovers without the ingest.
  An excise ingest is only a MANIFEST edit, so the question is which
  MANIFEST boot 7's marker names. Next: log the marker target at each
  Open.
- **724 (W1, parked).** After F32 and F33 joined knownFixes, a 1000-seed
  hunt fails seed 724 C6 strict: a checkpoint holding an ingest above a
  batch it dropped, #6255's shape, with F9's fix on. A second path or a
  gap in that fix. (It passes with F33's fix off: another history.)
- **F30 and F31 tests.** `TestCompactionElidingSingleDeleteReturnsReadError`
  (dst_f30_test.go): the n-th sstable read of a SINGLEDEL-eliding
  compaction fails, n = 1..40. Without the fix the process panics (at the
  site in skipDueToSingleDeleteElision); with it, all 40 compactions fail
  with the error. `TestFailedOpenClosesFailoverWAL` (dst_f31_test.go, real
  disk): a reopen that ratchets the format fails on the format marker's
  create; without the fix the WAL file stays open, with it nothing does.
- Pebble's Infof now goes to the verbose log (not into the fingerprint:
  seed 2130 replays the same).

## 31. Guided exploration (go-dst-kit docs/guided-exploration.md)

**Rebase and pin.** go-dst-kit adopt/pebble is rebased onto main 4d0f7cc
(a fast-forward: main had merged it), plus 41a14b1: a panic that kills its
process logs its stack, in verbose mode only (the log isn't part of the
fingerprint). Pebble pins 41a14b1. main's dstmigrate rewrites the base the
same as before (no diff).
- Seeds still replay: 1000 seeds of TestDSTW1 against the old pin, traces
  compared. 2 differ (150, 365), and both are nondeterministic run to run,
  each with two traces (in one-seed sweeps: 150 gave one trace 3 times in
  4, 365 likewise). So no seed moved for the pin. 150 and 365 join seed 53
  (§28) as nondeterministic; probably the same use-after-release, not
  checked.
- The plant run on the new pin: every plant caught, at the same rates as
  before; seed 53 is still flagged nondeterministic.

**Signals** (dst_w1_signals_test.go). None schedules: they read counters
kept by the harness and the event listener, and Pebble's current version
without its mutex (a simulation runs one goroutine at a time, and these run
between steps). With the signals on, the same 1000 seeds replay with the
same traces (except 150 and 365, above).
- **Markers:** Pebble's Infof and Errorf templates (the format string, or
  for a bare "%s"/"%v" the message with file names, keys and numbers made
  generic), background errors, write stalls, low disk space. Pebble logs
  few templates itself (4 distinct Infos in 1000 seeds, two of them in
  every seed); the background errors are where the variety is: 17
  templates, at 0.1–17% of seeds.
- **Progress quantities**, from the preconditions of W1's bugs. Over 300
  seeds (high-water mark per run; "levels" as Progress buckets them):

| quantity | p50 | p90 | p99 | max | levels | runs at the top level |
|---|---|---|---|---|---|---|
| L0 sublevels (F23, F5) | 2 | 4 | 6 | 9 | 7 | 2 |
| L0 files | 2 | 5 | 10 | 15 | 10 | 1 |
| flushes and compactions in flight (F30, F32, F33) | 1 | 2 | 3 | 4 | 4 | 1 |
| acknowledged writes not yet synced (C1, F27, F28) | 16 | 817 | 2954 | 5476 | 40 | 1 |
| MANIFEST edits since its rotation (F25, F29, F4) | 6 | 20 | 48 | 56 | 18 | 2 |
| failed Opens in a row (F31, F25, F14, F20) | 1 | 12 | 23 | 27 | 16 | 1 |
| ingests overlapping a memtable (flushable ingests) | 0 | 3 | 10 | 10 | 10 | 3 |
| background errors since the last Open (F7, F21) | 0 | 2 | 5 | 9 | 7 | 2 |

  None saturates: each top level is reached by 1–3 runs of 300.
- **Abstract state:** L0 sublevels (capped at 6) and files (bucketed), which
  of L1–L6 hold files, the format (three buckets: no WAL sync chunks, older,
  newest), whether a flush or compaction runs, whether the machine is down,
  checkpoints waiting (capped at 3). Over 300 seeds: 705 distinct states,
  23 per run at the median, 293 reached by one run, 4 by more than half.
  The first version kept the exact format version: 1845 states, 890
  reached by one run, too fine to recur, so I coarsened it.

**The guided no-plant control:** TestDSTW1, every fix on, 1000 runs from
first seed 1 (keep going), about 3 minutes. 525 fresh seeds, 239 unstruck
forks, 236 struck forks, up to 6 forks deep. **No failure.**

**Cells: plain against guided.** Runs to the first find, first seeds 801,
4601, 5601, 7301 (windows clear of the base failures below), budget 1000,
KeepGoing off. Every find was replayed: all pass with the bug off and fail
with it on.

| plant (plant-run rate) | plain: 801 / 4601 / 5601 / 7301 | sum | guided | sum |
|---|---|---|---|---|
| background-no-backoff (2/200) | 70 / 28 / 2 / 164 | 264 | 119 / 28 / 2 / 51 struck fork | 200 |
| checkpoint-wal-unflushed (5/300) | 65 / 135 / 140 / 3 | 343 | 103 / 129 fork / 136 struck fork / 3 | 371 |
| excise-ignores-efos (3/300) | 59 / 35 / 7 / 148 | 249 | 91 / 40 / 7 / 37 fork (a background-error marker) | 175 |
| external-drops-suffix (4/300) | 9 / 35 / 47 / 67 | 158 | 9 / 40 / 59 / 90 | 198 |
| fatalf-on-read-eio (5/200) | 85 / 13 / 38 / 38 | 174 | 48 struck fork / 13 / 41 struck fork / 37 fork (an ENOSPC marker) | 139 |
| all five | | 1188 | | 1083 |

- 7 of the 20 guided finds were forks (4 struck); three clearly sooner than
  plain (51 vs 164, 37 vs 148, 48 vs 85). The other guided finds were
  plain's own fresh seeds, sometimes later because forks dilute them. A tie
  overall (1.1x), as the doc predicts for bugs at 1 in 30–150 seeds.
- **The rare end, 4000 runs a mode:** 47a8eb6e with its fix off: nothing
  either way (no check reads ExciseBoundsRecord). No plant (for #6229 and
  fde0deb1): plain 0 failures; guided 1, the C13 [db] base lead (the db
  directory open after Close), by a fork two deep from 4660 anchored on
  "a crash lost an unsynced remove" (path
  `4660/@28398:2674952745302040977/"a crash lost an unsynced remove"#1:4068037756414279075`),
  which plain never hit in these windows.
- **#6229 is outside search: a one-push window, not a capped state.**
  - First reading: it needs 8192 records unsynced in one failover WAL, and
    W1 caps that. "acknowledged writes not yet synced" in failover seeds:
    p50 18, p90 766, max 6330; W1's memtable (64KB–1MB), its power losses
    every ~300ms and its writers' pacing end a WAL first.
  - Lifting the caps was built and measured (then reverted): in 1 of 3
    failover seeds a 4–64MB memtable, 1-op batches, 1 sync in 2000, no
    W1 power loss and 1–40µs between batches, and a per-WAL quantity
    ("records in the current WAL since its last sync"). Its high-water
    mark rose from 77 to 6465 (seed 1) and from 303 to 3099 (seed 46), at
    2–9s of wall time per such seed.
  - But push's arithmetic makes the trigger a single push: the slot
    collides only when the push before left the queue holding exactly m
    entries and a pop (a sync completing) comes before the very next
    push. One more push first and the buffer doubles. With one writer,
    the 8192nd record since the last pop must be the synced one (at most
    about e^-1/8192 a stretch), and the hang also needs the next record
    synced. With more, any push during the sync's latency grows the
    buffer first. A fork at 8191 still needs "sync now, then sync next".
  - Climbing a quantity reaches the neighbourhood; nothing steers the
    last step. Scheduling writes around 8192 would plant the trigger.
    That differs from memberlist's saturated quantity: there the state
    was reachable and the signal blind to it; here the signal works and
    the bug sits in a window no distribution of runs lands in.
  - `TestRecordQueuePushKeepsItsEntry` (wal/dst_6229_test.go) confirms
    the window: 8192 pushes, a pop, a synced push: the entry is zeroed,
    its sync never signalled. 8193 pushes before the pop: nothing lost.
    It passes with a candidate fix (ours; #6229 is open upstream, master
    unchanged), `record-queue-push-clears-first`: clear the freed slots,
    then write.
- **Why fde0deb1 isn't reached:** it needs row-block tables, an external
  ingest with a synthetic suffix, and a seek consulting IsLowerBound. The
  suffix marker fires in 2.3% of seeds, the combination with row blocks in
  1 of 1000.
  - **Targeted change (built; any find counts as targeted, not blind):**
    a marker, "external ingest with a synthetic suffix into row blocks",
    and half the crdbKeys seeds drawn at or above FormatColumnarBlocks
    redrawn below it (drawn last, so other seeds keep every draw). The
    combination now fires in 5 of 1000 seeds (0.5%).
- **Base failures in plain sweeps of seeds 1–9000** (every fix on, leads):
  C6 strict (724, 4152, 4508, 7291, 8589: an ingest kept above a dropped
  batch, with F9's fix on), C13 [db] (3025, 8874, and guided's 4660 fork),
  C1 (2130). The corrupt cell (wal-ignore-sync-offset) is confounded: the
  corrupt test's base failure rate (about 1.7%) is above the plant's.
- **The C13 [db] class is F34 `catalog-open-closes-on-error` (new; the same
  on master; no upstream match).** remoteobjcat.Open locates the catalog's
  marker, which opens the data directory, and returns without closing it when
  loading the catalog file (or removing obsolete markers) fails. The
  provider's open, when remoteInit fails after the catalog is attached,
  closes only the local side. Every retried Open that fails there leaks a
  directory handle. Found from the guided fork of 4660 (a simfs build that
  recorded each handle's opening stack: catalog.go's LocateMarker inside
  recovery's provider Open; a read EIO on the catalog file at that Open).
  The fork path and plain seeds 3025 and 8874 fail without the fix and pass
  with it. `TestFailedCatalogLoadLeaksNoFile` (dst_f34_test.go, real disk,
  a read EIO on the catalog file at reopen): the directory stays open
  without the fix, nothing does with it. **This is guided exploration's
  find:** plain sweeps of the same four windows never hit it.
- **F33's test:** `TestBlobRewriteOfCorruptFileIsReported` (dst_f33_test.go,
  MemFS, a blob file made half garbage, corrupted, reopened with automatic
  compactions). With the other fixes on, without F33's fix: 26,227 failed
  rewrites of the same file in 2s, none reported; with it, one, reported.
  (With blob-rewrite-abort's fix off too, the failed rewrite panics on its
  buffer pool first: the parked seed 1834's message. A hypothesis, not
  checked: 1834 may be that path with another trigger; no replay shows it
  yet.)
- **#6229's lesson:** no steering climbs past a state the workload caps.
  "acknowledged writes not yet synced" fires and climbs, but W1's
  memtables rotate the WAL before 8192 records: the same lesson as
  memberlist's capped quantity.
- **The C6-strict class is F35 `checkpoint-lists-wal-after-sync`, F9's
  second path (#6255's contract, under WAL failover; the same on master).**
  All five seeds (724, 4152, 4508, 7291, 8589) run WAL failover. Checkpoint
  lists each WAL's segments at its capture and copies only those. With
  failover, records still queued in the failover writer at the capture can
  land in a segment created after the list. In 7291, F9's post-capture sync
  waited while the failover writer switched to a new segment (its LogWriter
  spawned at 148.5ms). The copy, 35 batches in 9854 bytes, missed the
  batches below the visible sequence number (87) that went there, while a
  later ingest stayed.
  - Candidate fix (ours): after F9's sync, take each captured log's
    segments from a fresh List (a log missing from it keeps its captured
    segments); the copy still stops at the visible sequence number.
  - All five fail without it and pass with it. In 7291 the two runs are
    identical up to the segment switch and first differ at the fix's re-list
    (149.2ms), so the pass is the fix's doing, not another history.
  - Upstream: belongs as a comment on #6255 (another path to the same
    violation), not a new issue. A draft only, with the other drafts; never
    posted.
- **Validation hunt with every fix (F34 and F35 included):** TestDSTW1,
  seeds 1–1000, keepgoing, 59s: 0 failures (the C6-strict seed 724 and
  the C13 [db] seeds among them now pass).
- **F35's test:** `TestCheckpointUnderWALFailoverHoldsAPrefix`
  (dst_f35_test.go, MemFS, WAL failover): a NoSync write whose primary
  write is stalled, an ingest, then a checkpoint whose sync waits for
  failover to switch. With F9's fix on and F35's off, the checkpoint holds
  the ingest but not the write (3 of 3); with both, both (3 of 3).
- **A harness fix, no escape:** manual.py (our hand-written patch, not
  dstmigrate's output) set the failover record queue's World before
  init's `*q = recordQueue{...}`, which wiped it. So `q.world` was always
  nil. pop's `dstworld.NowMono(dstworld.Or(q.world))` then took Or's nil
  branch, `dst.Current()`, which returns the calling task's World: pop
  runs on the LogWriter's flush goroutine or a Close path, both simulated
  tasks, so it read the simulated clock all along. The real World (the
  realworld.Default() that dst.Current returns outside any task) was never
  reached. It is now set after the assignment.
  - dstlint's [flags-unset-world] should have reported the literal (a
    `world` parameter at hand, the field unset) and didn't: it excuses a
    literal whose variable's World field the function assigns anywhere,
    before or after, so the earlier `q.world = world` excused it. Its doc
    says "sets later"; the code didn't compare positions. Fixed on
    go-dst-kit adopt/pebble (8b22dad): only a set after the literal's end
    excuses it; testdata has set-before-overwrite (flagged) and
    set-after (excused), and with the position check removed the new
    case goes unflagged. On the old failover writer the fixed analyzer
    reports `wal.recordQueue literal leaves world unset while world is at
    hand`; on pebble now it reports the same 13 hits as before (pooled
    values and a test fixture's dst.Once, all older than this round),
    nothing new.
  - The probe: a build counting pops with a nil queue World, by
    `dst.Current().Simulated()`, over seeds 1–400: 15,504 pops, all on a
    simulated World, 0 on the real one.
  - Traces before and after the fix, seeds 1–1000: identical except 150,
    365, 430 and 956, each of which gives two traces on either binary
    (three replays each). So 430 and 956 join 53, 150 and 365 as
    nondeterministic (open; not this fix).
- **F36 `version-set-close-closes-marker` (new; the same on master):**
  versionSet.close closes the MANIFEST file, then the manifest marker,
  returning at the first error. A MANIFEST close that fails (EIO from
  close(2), which still closes the descriptor) leaves the marker's
  directory handle open. C13 "[ckpt-3]", seed 8120 (a plain find in the
  fde0deb1 cells; a checkpoint the harness opened and closed, its MANIFEST
  close failing). Opener stacks: the leaked handle is LocateMarkerInListing
  in findCurrentManifest. Candidate fix (ours): close both, return the
  first error. 8120 fails without it, passes with it.
  `TestCloseWithFailedManifestCloseLeaksNoFile` (dst_f36_test.go, MemFS,
  EIO on the MANIFEST's close): the directory stays open without the fix,
  nothing with it.
- **The fde0deb1 rare cells, after the targeted change** (TestDSTW1, every
  fix, no plant; first seeds 801, 4601, 5601, 7301; 1000 runs each):

  | | 801 | 4601 | 5601 | 7301 |
  |---|---|---|---|---|
  | plain | 0 failed | 0 failed | 0 failed | 1 failed: run 820, seed 8120, C13 [ckpt-3] = F36 |
  | guided | 0 failed | 0 failed | 0 failed | 0 failed |

  - Neither mode reached fde0deb1. The row-blocks marker fired in 31 plain
    runs and 61 guided runs (guided: 2049 fresh seeds, 1951 forks; no fork
    anchored on that marker). So guidance doubled the time spent in the
    precondition, and it still isn't enough: the bug also needs a seek whose
    probe falls between the synthetic suffix and the on-disk one, so that
    IsLowerBound answers wrongly. That is the held near-miss marker.
  - F36 is a plain find, the rare end's only find. Guided's 7301 run
    spent 553 of its 1000 runs on fresh seeds (7301–7853), so it never
    reached seed 8120.
- **Validation hunt with every fix, F36 and #6229's included:** seeds
  1–1000, 0 failures; 8120 passes.
- **The nondeterministic seeds (53, 150, 365, 430, 956): seed 430 traced,
  timeboxed (1h), parked. Classified as Pebble-side data, not the
  schedule, the random streams or the GC; a library escape isn't excluded
  but nothing points at one.**
  - The runner's own pinpoint (DeterminismChecks on, -dst.xprocess=false)
    puts the first difference at step 24079, "in the random draws": in
    the step before it, a reader goroutine (from the cache's
    unrefAndTryRemoveFromMap to getWithReadEntry's RLock) drew a different
    number of times. 14 replays split about 5 to 9 between two paths.
  - A throwaway go-dst-kit build logging every draw and yield in that step,
    with stacks: every draw and yield before the step is the same in both
    paths. In the step, the harness's iterator check runs SetBounds then
    Last. In one path the sstable iterator's SeekLT finds its data block
    already loaded and valid (`i.dataBH == bhp.Handle &&
    PD(&i.data).Valid()` in loadDataBlock) and so skips a reload; in the
    other it reloads (a release, then the cache's RLock, a yield). So the
    iterator's state was already different, with no draw or yield to show
    it: data, not scheduling.
  - Not the GC: the same split with GOGC=off and with GOGC=1. Not
    per-P state such as a sync.Pool's local cache: the same split (8 to 6
    of 14) with the process's real GOMAXPROCS=1 and -dst.parallel=1, and
    no raw sync.Pool is left in Pebble's non-test code (every pool is a
    dst.Pool, which in a simulation always calls New). Not the
    harness's maps (W1's maps are lookups only). dstlint reports no escape
    in sstable, cache or block.
  - Left: a map iteration in Pebble's read path or LSM bookkeeping,
    logic that depends on a pointer, or a read of memory the iterator no
    longer owns (seed 430 also panics at 33.01s with "Release called on a
    BufferPool with in-use buffers", in a killed incarnation's
    table-stats goroutine, as the parked seed 1834 does). Next step: log
    the sstable iterator's state (dataBH, offset, restarts) at each
    positioning call and diff the two paths for the first silent
    difference.
- **The plant run after the fde0deb1 redraw:** every plant caught, at rates
  within a few seeds of before (largest moves: fatalf-on-read-eio 5 to 8 of
  200, checkpoint-leaks-options-file 6 to 9 of 200, external-drops-suffix 4
  to 2 of 300).
- **The near-miss experiment (targeted): fde0deb1 still unreached; two
  new guided-only finds.** The marker "a versioned probe into a
  synthetic-suffix external file in row blocks" (a SeekLT, SeekGE or new
  lower bound under crdbKeys inside such an ingest's span) fires in 4 of
  1000 plain seeds. Guided only, first seeds 801/4601/5601/7301, 1000 runs
  each: 0, 2, 0 and 0 failures. The marker was reached in 38, 5, 1 and 4
  runs and anchored no fork.
  - **Why it was never forked: dilution.** Forks per cell: 438–500
    step-anchored (progress, states and goroutine-site pairs) against
    9–13 marker-anchored, spread over 8–11 distinct markers out of about
    100 reached, one or two forks each. Markers share the weight-1 class
    with order and pair features, and inside it a feature weighs
    1/(runs that reached it), so a marker reached in 38 runs weighs less
    than any one-run pair. A test can't say "this marker matters more":
    a library question (a priority or target marker), with Prince.
  - **F37 `catalog-keeps-file-on-marker-error` (new; the same on
    master).** Run 761 from 4601, path `4772/@22927:3700279171227382704`:
    C3, "could not open remote object catalog file
    REMOTE-OBJ-CATALOG-000006: file does not exist". Logging every catalog
    file operation with its stack: the rotation created catalog 000006,
    the marker's Move created marker 000006 and then failed (the marker
    file's Close: EIO), and createNewCatalogFileLocked, on that error,
    removed catalog 000006. Move's doc says that after an error the
    marker may name the new value, and here it does: every later Open
    fails. Not d9a912e8/077bb4f9 (those order durability; no crash is
    involved). Candidate fix (ours): when Move fails, keep the new file.
    The path fails without it and passes with it;
    `TestCatalogMarkerErrorKeepsTheDBOpenable` likewise.
  - **F38 `catalog-checkpoint-closes-marker`.** Run 398, path
    `4660/@13633:6531066250156269282!/@15466:6028257626301113154` (a
    struck fork, then a fork): C13 "[ckpt-9]". Opener stacks: the leaked
    handle is LocateMarker in the catalog's Checkpoint; the checkpoint
    marker's Move failed (its Close: EIO) and Checkpoint returned without
    closing the marker. Upstream fixed that path in 4e40d1dc's catalog.go
    half (F16 is its checkpoint.go half), so this backports it; master
    still returns without closing after a failed SyncDir (077bb4f9's),
    which the switch also closes (ours). The path fails without it and
    passes with it; `TestCatalogCheckpointMarkerErrorLeaksNoFile` likewise.
  - Seeds 113 and 703 are nondeterministic too (two traces in four
    replays each), making seven: 53, 113, 150, 365, 430, 703, 956.
- **Validation with every fix (F37 and F38 included):** seeds 1–1000, 0
  failures; both guided paths pass.
