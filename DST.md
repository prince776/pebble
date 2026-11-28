# Deterministic simulation testing of Pebble

This fork (`prince776/pebble`, branch `dst`, from upstream `4b082f41`,
2026-04-10) is meant to run Pebble under
[go-dst-kit](https://github.com/prince776/go-dst-kit): every goroutine,
lock, timer, clock read, random draw and file operation Pebble makes goes
through a `*dst.World`, real in production and simulated in tests, so a
run is decided by its seed and any failure replays exactly.

Status (2026-11-28): **checkpoint 1 reviewed** (section 9); building
what doesn't depend on the open library decisions. Blind
rule: Pebble's history after the base, its issues and its PRs are not
read until the benchmark list is released.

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
