# Hand edits after dstmigrate: where the tool can't know the World, and
# the World fields and constructor parameters that carry it.
import re, sys

failed = []

def sub(path, old, new, count=1):
    """Replace old with new in path, exactly count times (0: all, at least once)."""
    s = open(path).read()
    n = s.count(old)
    if n == 0 or (count and n != count):
        failed.append(f"{path}: expected {count or 'some'} of {old!r}, found {n}")
        return
    open(path, 'w').write(s.replace(old, new))

def in_func(path, func, old, new):
    """Replace every old with new inside the body of func (a 'func ...' header prefix)."""
    s = open(path).read()
    i = s.find(func)
    if i < 0:
        failed.append(f"{path}: no {func!r}")
        return
    j = s.find('\n}\n', i)
    body = s[i:j]
    if old not in body:
        failed.append(f"{path}: {old!r} not in {func!r}")
        return
    open(path, 'w').write(s[:i] + body.replace(old, new) + s[j:])

def imports(path, *pkgs):
    s = open(path).read()
    for p in pkgs:
        if '"%s"' % p not in s:
            s = s.replace('import (\n', 'import (\n\t"%s"\n' % p, 1)
    open(path, 'w').write(s)

DST = "github.com/prince776/go-dst-kit/dst"
DW = "github.com/cockroachdb/pebble/internal/dstworld"
RW = "github.com/prince776/go-dst-kit/realworld"
DB_ = "github.com/prince776/go-dst-kit/dstbugs"

# ---- options.go: Options.World ----
sub('options.go', '''	// FS provides the interface for persistent file storage.
	//
	// The default value uses the underlying operating system's file system.
	FS vfs.FS
''', '''	// FS provides the interface for persistent file storage.
	//
	// The default value uses the underlying operating system's file system.
	FS vfs.FS

	// World provides goroutines, time, locks that wait and randomness (see
	// github.com/prince776/go-dst-kit). Nil means the real World: plain
	// goroutines and the real clock. Simulation tests set a simulated one
	// (and an FS over its disk), so a run is decided by its seed. File I/O
	// always goes through FS, not the World.
	World *dst.World
''')
sub('options.go', '''	if o.Experimental.Tiering.NowFn == nil {
		o.Experimental.Tiering.NowFn = time.Now
	}
	if o.private.timeNow == nil {
		o.private.timeNow = time.Now
	}''', '''	o.World = dstworld.Or(o.World)
	if o.Experimental.Tiering.NowFn == nil {
		o.Experimental.Tiering.NowFn = o.World.Now
	}
	if o.private.timeNow == nil {
		o.private.timeNow = o.World.Now
	}''')
imports('options.go', DST, DW)

# ---- open.go ----
in_func('open.go', 'func Open(dirname string, opts *Options)', '__w', 'opts.World')
sub('open.go', 'opts.Cache = cache.New(opts.CacheSize)', 'opts.Cache = cache.NewWithWorld(opts.World, opts.CacheSize)')
sub('open.go', 'd.compactionScheduler = newConcurrencyLimitScheduler(defaultTimeSource{})',
    'd.compactionScheduler = newConcurrencyLimitScheduler(opts.World, defaultTimeSource{world: opts.World})')
sub('open.go', 'd.iterTracker = inflight.NewPollingTracker(iterTrackOpts.PollInterval',
    'd.iterTracker = inflight.NewPollingTracker(opts.World, iterTrackOpts.PollInterval')

# ---- the commit pipeline ----
sub('commit.go', '''type commitEnv struct {
''', '''type commitEnv struct {
	// world is the DB's World.
	world *dst.World
''')
in_func('commit.go', 'func newCommitPipeline(env commitEnv)', '__w', 'dstworld.Or(env.world)')
in_func('commit.go', 'func newCommitPipeline(env commitEnv)', 'p := &commitPipeline{', 'p := &commitPipeline{\n\t\tpending: commitQueue{world: env.world},')
in_func('commit.go', 'func (p *commitPipeline) Commit(', '__w', 'dstworld.Or(p.env.world)')
in_func('commit.go', 'func (p *commitPipeline) AllocateSeqNum(', '__w', 'dstworld.Or(p.env.world)')
in_func('commit.go', 'func (p *commitPipeline) publish(', '__w', 'dstworld.Or(p.env.world)')
in_func('commit.go', 'func (q *commitQueue) enqueue(', '__w', 'dstworld.Or(q.world)')
sub('commit.go', '''	slots [record.SyncConcurrency]atomic.Pointer[Batch]
}''', '''	slots [record.SyncConcurrency]atomic.Pointer[Batch]
	// world spins (enqueue waits for a slot with World.Yield).
	world *dst.World
}''')

# ---- batch.go: a batch's World is its DB's ----
in_func('batch.go', 'func (b *Batch) SyncWait() error', '__w', 'b.world()')
sub('batch.go', '''// SyncWait is to be used in conjunction with DB.ApplyNoSyncWait.''', '''// world is the World of the batch's DB, or the real World.
func (b *Batch) world() *dst.World {
	if b.db != nil {
		return b.db.opts.World
	}
	return realworld.Default()
}

// SyncWait is to be used in conjunction with DB.ApplyNoSyncWait.''')
imports('batch.go', RW)

# ---- version_set.go, table_stats.go, event.go, ingest.go ----
in_func('version_set.go', 'func (vs *versionSet) UpdateVersionLocked(', '__w', 'dstworld.Or(vs.opts.World)')
sub('table_stats.go', 'sanityCheckStats(c.TableMetadata, &c.TableStats, d.opts.Logger, "collected stats")',
    'sanityCheckStats(d.opts.World, c.TableMetadata, &c.TableStats, d.opts.Logger, "collected stats")')
sub('table_stats.go', 'func sanityCheckStats(\n', 'func sanityCheckStats(\n\tw *dst.World,\n')
in_func('table_stats.go', 'func sanityCheckStats(', '__w', 'dstworld.Or(w)')
sub('event.go', 'func (r *lowDiskSpaceReporter) Report(availBytes, totalBytes uint64, el *EventListener) {',
    'func (r *lowDiskSpaceReporter) Report(w *dst.World, availBytes, totalBytes uint64, el *EventListener) {')
in_func('event.go', 'func (r *lowDiskSpaceReporter) Report(', '__w', 'dstworld.Or(w)')
sub('compaction.go', 'd.lowDiskSpaceReporter.Report(space.AvailBytes', 'd.lowDiskSpaceReporter.Report(d.opts.World, space.AvailBytes')
for f in ['func ingestLoad1(', 'func ingestLoad1External(', 'func ingestSynthesizeShared(']:
    in_func('ingest.go', f, '__w', 'dstworld.Or(opts.World)')
in_func('iterator.go', 'func (i *Iterator) Close() error', '__w.Go(', 'i.readState.db.opts.World.Go(')

# ---- compaction_scheduler.go ----
sub('compaction_scheduler.go', 'func newConcurrencyLimitScheduler(ts schedulerTimeSource) *ConcurrencyLimitScheduler {',
    'func newConcurrencyLimitScheduler(w *dst.World, ts schedulerTimeSource) *ConcurrencyLimitScheduler {')
in_func('compaction_scheduler.go', 'func newConcurrencyLimitScheduler(', '__w', 'w')
in_func('compaction_scheduler.go', 'func newConcurrencyLimitScheduler(', 's := &ConcurrencyLimitScheduler{', 's := &ConcurrencyLimitScheduler{\n\t\tworld: w,')
sub('compaction_scheduler.go', 'type defaultTimeSource struct{}', 'type defaultTimeSource struct{ world *dst.World }')
sub('compaction_scheduler.go', 'func (defaultTimeSource) newTicker(duration time.Duration) schedulerTicker {',
    'func (ts defaultTimeSource) newTicker(duration time.Duration) schedulerTicker {')
in_func('compaction_scheduler.go', 'func (ts defaultTimeSource) newTicker(', '__w', 'dstworld.Or(ts.world)')

# ---- record: LogWriterConfig.World ----
sub('record/log_writer.go', '''	QueueSemChan dst.Chan[struct{}]''', '''	QueueSemChan dst.Chan[struct{}]

	// World runs the flush loop and its timers (nil: the real World).
	World *dst.World''')
in_func('record/log_writer.go', 'func NewLogWriter(', '__w', 'r.world')
in_func('record/log_writer.go', 'func NewLogWriter(', '	r := &LogWriter{\n', '	r := &LogWriter{\n\t\tworld: dstworld.Or(logWriterConfig.World),\n')
imports('record/log_writer.go', DW)

# ---- wal ----
sub('wal/wal.go', '''type Options struct {
''', '''type Options struct {
	// World runs the managers' goroutines and timers (nil: the real World).
	World *dst.World
''')
imports('wal/wal.go', DST)
for fn in ['func (m *StandaloneManager) init(o Options, initial Logs) error {']:
    in_func('wal/standalone_manager.go', fn, '__w', 'dstworld.Or(o.World)')
in_func('wal/standalone_manager.go', 'func (m *StandaloneManager) Create(', '__w', 'dstworld.Or(m.o.World)')
in_func('wal/failover_writer.go', 'func (q *recordQueue) pop(', '__w', 'dstworld.Or(q.world)')
# The queue's World is set after init's struct assignment (setting it
# before, as this did, was wiped by the assignment: pop then read the real
# clock for its latency sample, a metric only).
sub('wal/failover_writer.go', 'func (q *recordQueue) init(failoverWriteAndSyncLatency prometheus.Histogram) {',
    'func (q *recordQueue) init(world *dst.World, failoverWriteAndSyncLatency prometheus.Histogram) {')
sub('wal/failover_writer.go', '''		failoverWriteAndSyncLatency: failoverWriteAndSyncLatency,
	}
}''', '''		failoverWriteAndSyncLatency: failoverWriteAndSyncLatency,
	}
	q.world = world
}''')
# #6229 record-queue-push-clears-first (open upstream; fix ours): push writes
# its entry, then clears the slots consumers freed since the previous push;
# when that push left the queue exactly full and a pop came between, the
# clearing reaches the new slot and zeroes it (a synced commit then never
# hears of its sync). Candidate fix: clear first, then write.
sub('wal/failover_writer.go', '''	q.mu.RLock()
	q.buffer[int(h)%m] = recordQueueEntry{
		p:          p,
		opts:       opts,
		refCount:   refCount,
		writeStart: writeStart,
	}
	// Reclaim memory for consumed entries. We couldn't do that in pop since
	// multiple consumers are popping using CAS and that immediately transfers
	// ownership to the producer.
	for i := q.lastTailObservedByProducer; i < t; i++ {
		q.buffer[int(i)%m] = recordQueueEntry{}
	}''', '''	q.mu.RLock()
	if dstbugs.Fix("record-queue-push-clears-first") {
		for i := q.lastTailObservedByProducer; i < t; i++ {
			q.buffer[int(i)%m] = recordQueueEntry{}
		}
	}
	q.buffer[int(h)%m] = recordQueueEntry{
		p:          p,
		opts:       opts,
		refCount:   refCount,
		writeStart: writeStart,
	}
	// Reclaim memory for consumed entries. We couldn't do that in pop since
	// multiple consumers are popping using CAS and that immediately transfers
	// ownership to the producer.
	for i := q.lastTailObservedByProducer; i < t && !dstbugs.Fix("record-queue-push-clears-first"); i++ {
		q.buffer[int(i)%m] = recordQueueEntry{}
	}''')
imports('wal/failover_writer.go', DB_)
sub('wal/failover_writer.go', 'ww.q.init(opts.failoverWriteAndSyncLatency)', 'ww.q.init(opts.world, opts.failoverWriteAndSyncLatency)')
in_func('wal/failover_writer.go', 'func (ww *failoverWriter) WriteRecord(', '__w', 'dstworld.Or(ww.opts.world)')
sub('wal/failover_writer.go', '''type failoverWriterOpts struct {
''', '''type failoverWriterOpts struct {
	world  *dst.World
''')
sub('wal/failover_manager.go', '''		wn:                          wn,
		logger:                      wm.opts.Logger,''', '''		world:                       wm.opts.World,
		wn:                          wn,
		logger:                      wm.opts.Logger,''')
sub('wal/failover_manager.go', 'func generateStableIdentifier() (string, error) {', 'func generateStableIdentifier(w *dst.World) (string, error) {')
in_func('wal/failover_manager.go', 'func generateStableIdentifier(', '__w', 'w')
sub('wal/failover_manager.go', 'func newStopper() *stopper {', 'func newStopper(w *dst.World) *stopper {')
in_func('wal/failover_manager.go', 'func newStopper(', '__w', 'w')
sub('wal/failover_manager.go', 'func (defaultTime) now() time.Time {', 'func (t defaultTime) now() time.Time {')
in_func('wal/failover_manager.go', 'func (t defaultTime) now(', '__w', 'dstworld.Or(t.world)')
sub('wal/failover_manager.go', 'func (defaultTime) newTicker(duration time.Duration) tickerI {', 'func (t defaultTime) newTicker(duration time.Duration) tickerI {')
in_func('wal/failover_manager.go', 'func (t defaultTime) newTicker(', '__w', 'dstworld.Or(t.world)')

# ---- sstable: WriterOptions.World ----
in_func('sstable/write_queue.go', 'func newWriteQueue(', '__w', 'writer.opts.World')
in_func('sstable/colblk_writer.go', 'func newColumnarWriter(', '__w', 'dstworld.Or(o.World)')
in_func('sstable/suffix_rewriter.go', 'func rewriteDataBlocksInParallel(', '__w', 'dstworld.Or(o.World)')

# ---- internal packages: constructors take the World ----
in_func('internal/inflight/in_flight.go', 'func NewPollingTracker(', '__w', 'w')
sub('internal/inflight/in_flight.go', 'func NewPollingTracker(\n', 'func NewPollingTracker(\n\tw *dst.World,\n')
# value.go's package-level draw runs once per process, only in cgo
# invariants builds (sims build without cgo): it stays global.
sub('internal/cache/value.go', '__w.Rand().IntN(2)', 'rand.IntN(2)')
imports('internal/cache/value.go', 'math/rand/v2')

# ---- more World fields and constructors ----
sub('compaction_scheduler.go', '''type ConcurrencyLimitScheduler struct {
	ts schedulerTimeSource''', '''type ConcurrencyLimitScheduler struct {
	world *dst.World
	ts    schedulerTimeSource''')
sub('record/log_writer.go', '''type LogWriter struct {
''', '''type LogWriter struct {
	// world runs the flush loop and the sync timer.
	world *dst.World
''')
# wal failover: the stopper carries the World.
sub('wal/failover_manager.go', '''type stopper struct {
''', '''type stopper struct {
	world *dst.World
''')
in_func('wal/failover_manager.go', 'func newStopper(', 'return &stopper{', 'return &stopper{\n\t\tworld: w,')
sub('wal/failover_manager.go', 'stopper := newStopper()', 'stopper := newStopper(dstworld.Or(o.World))')
sub('wal/failover_manager.go', 'identifier, err := generateStableIdentifier()', 'identifier, err := generateStableIdentifier(dstworld.Or(wm.opts.World))')
sub('wal/failover_manager.go', 'type defaultTime struct{}', 'type defaultTime struct{ world *dst.World }')
sub('wal/failover_manager.go', 'o.timeSource = defaultTime{}', 'o.timeSource = defaultTime{world: dstworld.Or(o.World)}')
sub('wal/failover_manager.go', '''type dirProber struct {
	fs vfs.FS''', '''type dirProber struct {
	world *dst.World
	fs    vfs.FS''')
in_func('wal/failover_manager.go', 'func (p *dirProber) init(', '''	*p = dirProber{
		fs:                  fs,''', '''	*p = dirProber{
		world:               stopper.world,
		fs:                  fs,''')
in_func('wal/failover_manager.go', 'func (p *dirProber) init(', 'dst.MakeChan[bool](dstworld.Or(p.world), 0)', 'dst.MakeChan[bool](dstworld.Or(stopper.world), 0)')
imports('wal/failover_manager.go', DW)
# block cache
sub('internal/cache/cache.go', '''type Cache struct {
''', '''type Cache struct {
	world   *dst.World
''')
sub('internal/cache/cache.go', '''func NewWithShards(size int64, shards int) *Cache {
	c := &Cache{
''', '''func NewWithShards(size int64, shards int) *Cache { return newWithShards(nil, size, shards) }

// NewWithWorld is New for a cache whose readers wait, and whose metrics
// goroutine runs, in w (nil: the real World). Its shards follow w's
// GOMAXPROCS (a simulation's is drawn per seed).
func NewWithWorld(w *dst.World, size int64) *Cache { return newCache(w, size) }

// setWorld gives the cache and its shards w.
func (c *Cache) setWorld(w *dst.World) {
	c.world = dstworld.Or(w)
	for i := range c.shards {
		c.shards[i].world = c.world
	}
}

func newWithShards(w *dst.World, size int64, shards int) *Cache {
	c := &Cache{
''')
sub('internal/cache/cache.go', '''func New(size int64) *Cache {
''', '''func New(size int64) *Cache { return newCache(nil, size) }

// newCache is New in w (nil: the real World).
func newCache(w *dst.World, size int64) *Cache {
''')
sub('internal/cache/cache.go', '''	m := 4 * __w.GOMAXPROCS()''', '''	m := 4 * dstworld.Or(w).GOMAXPROCS()''')
sub('internal/cache/cache.go', '''		m = 4
	}
	return NewWithShards(size, m)''', '''		m = 4
	}
	return newWithShards(w, size, m)''')
sub('internal/cache/cache.go', '''		c.shards[i].init(size / int64(len(c.shards)))
	}''', '''		c.shards[i].init(size / int64(len(c.shards)))
	}
	c.setWorld(w)''')
sub('internal/cache/clockpro.go', '''type shard struct {
''', '''type shard struct {
	world *dst.World
''')
imports('internal/cache/cache.go', DST, DW)
imports('internal/cache/clockpro.go', DST)
# file cache
sub('internal/genericcache/shard.go', '''type shard[K Key, V any, InitOpts any] struct {
''', '''type shard[K Key, V any, InitOpts any] struct {
	world *dst.World
''')
sub('internal/genericcache/shard.go', '''func (s *shard[K, V, InitOpts]) Init(
	capacity int,''', '''func (s *shard[K, V, InitOpts]) Init(
	w *dst.World,
	capacity int,''')
sub('internal/genericcache/shard.go', '''	*s = shard[K, V, InitOpts]{
''', '''	*s = shard[K, V, InitOpts]{
		world:          w,
''')
sub('internal/genericcache/cache.go', '''func New[K Key, V any, InitOpts any](
	capacity int,''', '''func New[K Key, V any, InitOpts any](
	w *dst.World,
	capacity int,''')
sub('internal/genericcache/cache.go', 'c.Init(capacity, numShards, initValueFn, releaseValueFn)', 'c.Init(w, capacity, numShards, initValueFn, releaseValueFn)')
sub('internal/genericcache/cache.go', '''func (c *Cache[K, V, InitOpts]) Init(
	capacity int,''', '''func (c *Cache[K, V, InitOpts]) Init(
	w *dst.World,
	capacity int,''')
sub('internal/genericcache/cache.go', 'c.shards[i].Init(shardCapacity, initValueFn, releaseValueFn)', 'c.shards[i].Init(w, shardCapacity, initValueFn, releaseValueFn)')
imports('internal/genericcache/cache.go', DST)
# delete pacer
sub('internal/deletepacer/delete_pacer.go', '''func Open(
	opts Options,''', '''func Open(
	w *dst.World, opts Options,''')
in_func('internal/deletepacer/delete_pacer.go', 'func Open(', '__w', 'w')
in_func('internal/deletepacer/delete_pacer.go', 'func Open(', '	dp := &DeletePacer{\n', '	dp := &DeletePacer{\n\t\tworld:           w,\n')
sub('internal/deletepacer/delete_pacer.go', '''type DeletePacer struct {
''', '''type DeletePacer struct {
	world           *dst.World
''')
sub('obsolete_files.go', '''	return deletepacer.Open(
''', '''	return deletepacer.Open(
		opts.World,
''')
sub('internal/deletepacer/rate_calc.go', '__w.Now().Format(time.Stamp)', 'time.Duration(now)')
# metrics window, iterator tracker
sub('internal/metricsutil/window.go', '''func NewWindow[M any](collectFn CollectFn[M]) *Window[M] {
	return &Window[M]{collectFn: collectFn}
}''', '''func NewWindow[M any](w *dst.World, collectFn CollectFn[M]) *Window[M] {
	return &Window[M]{world: dstworld.Or(w), collectFn: collectFn}
}''')
sub('internal/metricsutil/window.go', '''type Window[M any] struct {
''', '''type Window[M any] struct {
	world     *dst.World
''')
imports('internal/metricsutil/window.go', DW)
sub('internal/cache/cache.go', 'c.metricsWindow = metricsutil.NewWindow[HitsAndMisses](c.hitsAndMisses)', 'c.metricsWindow = metricsutil.NewWindow[HitsAndMisses](c.world, c.hitsAndMisses)')
sub('internal/inflight/in_flight.go', '''type Tracker struct {
''', '''type Tracker struct {
	world *dst.World
''')
in_func('internal/inflight/in_flight.go', 'func NewPollingTracker(', '	t := newTracker(crsync.NumShards())\n', '	t := newTracker(crsync.NumShards())\n\tt.world = w\n')
# sstable writers
sub('sstable/options.go', '''type WriterOptions struct {
''', '''type WriterOptions struct {
	// World runs the writer's background goroutines (nil: the real World).
	World *dst.World

''')
sub('sstable/options.go', '''func (o WriterOptions) ensureDefaults() WriterOptions {
''', '''func (o WriterOptions) ensureDefaults() WriterOptions {
	o.World = dstworld.Or(o.World)
''')
imports('sstable/options.go', DST, DW)
sub('sstable/write_queue.go', '''type writeQueue struct {
''', '''type writeQueue struct {
	world  *dst.World
''')
in_func('sstable/write_queue.go', 'func newWriteQueue(', '	w := &writeQueue{}', '	w := &writeQueue{world: writer.opts.World}')

# LogWriter: the sync timer's closure is built before r exists.
in_func('record/log_writer.go', 'func NewLogWriter(', 'return r.world.AfterFunc(d, f)', 'return world.AfterFunc(d, f)')
in_func('record/log_writer.go', 'func NewLogWriter(', '		world: dstworld.Or(logWriterConfig.World),\n', '		world: world,\n')
in_func('record/log_writer.go', 'func NewLogWriter(', '	r := &LogWriter{\n', '	world := dstworld.Or(logWriterConfig.World)\n	r := &LogWriter{\n')
# Pooled write tasks: a task's channel belongs to one World, so a task
# taken from the pool by another World gets a new one.
sub('sstable/rowblk_writer.go', '''		t := &writeTask{}
		t.compressionDone = dst.MakeChan[bool](__w, 1)
		return t''', '''		return &writeTask{}''')
sub('sstable/rowblk_writer.go', '''	writeTask := writeTaskPool.Get().(*writeTask)
''', '''	writeTask := writeTaskPool.Get().(*writeTask)
	if writeTask.world != w.opts.World {
		writeTask.world = w.opts.World
		writeTask.compressionDone = dst.MakeChan[bool](w.opts.World, 1)
	}
''')
sub('sstable/write_queue.go', '''	compressionDone dst.Chan[bool]
	buf             *dataBlockBuf''', '''	compressionDone dst.Chan[bool]
	world           *dst.World // compressionDone's
	buf             *dataBlockBuf''')

# RawRowWriter keeps its options' World (write queue, write tasks).
sub('sstable/rowblk_writer.go', '''	w := &RawRowWriter{
		meta: WriterMetadata{''', '''	w := &RawRowWriter{
		world: o.World,
		meta: WriterMetadata{''')
sub('sstable/rowblk_writer.go', '''type RawRowWriter struct {
''', '''type RawRowWriter struct {
	world *dst.World
''')
sub('sstable/rowblk_writer.go', 'w.opts.World', 'dstworld.Or(w.world)', 0)
sub('sstable/write_queue.go', 'writer.opts.World', 'dstworld.Or(writer.world)', 0)
in_func('sstable/suffix_rewriter.go', 'func rewriteDataBlocksInParallel(', 'o.World', 'opts.World')
# The failover monitor's World is its stopper's; the secondary
# directory's identifier is drawn from the DB's World.
sub('wal/failover_writer.go', '''type recordQueue struct {
''', '''type recordQueue struct {
	world *dst.World
''')
sub('wal/failover_manager.go', 'func ValidateOrInitWALDir(walDir Dir) (Dir, error) {', '''func ValidateOrInitWALDir(walDir Dir) (Dir, error) {
	return ValidateOrInitWALDirInWorld(nil, walDir)
}

// ValidateOrInitWALDirInWorld is ValidateOrInitWALDir drawing a new
// identifier from w's randomness (nil: the real World).
func ValidateOrInitWALDirInWorld(w *dst.World, walDir Dir) (Dir, error) {''')
sub('wal/failover_manager.go', 'generateStableIdentifier(dstworld.Or(wm.opts.World))', 'generateStableIdentifier(dstworld.Or(w))')
sub('open.go', 'walDir, err := wal.ValidateOrInitWALDir(walOpts.Secondary)', 'walDir, err := wal.ValidateOrInitWALDirInWorld(opts.World, walOpts.Secondary)')

imports('table_stats.go', DST)
imports('event.go', DST)
# The file cache: NewFileCache keeps its signature (the real World); the
# DB makes its own with its World.
sub('file_cache.go', '''func NewFileCache(numShards int, size int) *FileCache {
''', '''func NewFileCache(numShards int, size int) *FileCache { return newFileCache(nil, numShards, size) }

// newFileCache is NewFileCache for a cache whose goroutines and waits are
// in w (nil: the real World).
func newFileCache(w *dst.World, numShards int, size int) *FileCache {
''')
sub('file_cache.go', 'c.c.Init(size, numShards, initFn, releaseFn)', 'c.c.Init(dstworld.Or(w), size, numShards, initFn, releaseFn)')
sub('file_cache.go', 'fc = NewFileCache(opts.Experimental.FileCacheShards, fileCacheSize)', 'fc = newFileCache(opts.World, opts.Experimental.FileCacheShards, fileCacheSize)')
sub('file_cache.go', '		c = cache.New(opts.CacheSize)\n', '		c = cache.NewWithWorld(opts.World, opts.CacheSize)\n')
imports('file_cache.go', DST, DW)
sub('open.go', 'opts.FileCache = NewFileCache(opts.Experimental.FileCacheShards, fileCacheSize)', 'opts.FileCache = newFileCache(opts.World, opts.Experimental.FileCacheShards, fileCacheSize)')

# Tests calling constructors that now take a World: the real one.
import os
def resub(path, pattern, repl):
    t = open(path).read()
    u, n = re.subn(pattern, repl, t)
    if n == 0:
        failed.append(f"{path}: no match for {pattern!r}")
        return
    open(path, 'w').write(u)

import glob
def test_files(d):
    return sorted(glob.glob(os.path.join(d, '*_test.go')))
for p in test_files('internal/deletepacer'):
    if re.search(r'\bOpen\(', open(p).read()):
        resub(p, r'\bOpen\(', 'Open(realworld.Default(), ')
for p in test_files('internal/genericcache'):
    if re.search(r'\bNew\[[^\]]*\]\(', open(p).read()):
        resub(p, r'\b(New\[[^\]]*\]\()', r'\1realworld.Default(), ')
for p in test_files('internal/inflight'):
    if 'NewPollingTracker(' in open(p).read():
        resub(p, r'NewPollingTracker\(', 'NewPollingTracker(realworld.Default(), ')
for p in test_files('internal/metricsutil'):
    if 'NewWindow' in open(p).read():
        resub(p, r'(NewWindow(\[[^\]]*\])?\()', r'\1realworld.Default(), ')
resub('compaction_scheduler_test.go', r'newConcurrencyLimitScheduler\(', 'newConcurrencyLimitScheduler(realworld.Default(), ')
for p in test_files('wal'):
    if 'newStopper()' in open(p).read():
        resub(p, r'newStopper\(\)', 'newStopper(realworld.Default())')
for p in test_files('internal/deletepacer') + test_files('internal/genericcache') + test_files('internal/inflight') + test_files('internal/metricsutil') + test_files('wal') + ['compaction_scheduler_test.go']:
    if 'realworld.Default()' in open(p).read():
        imports(p, RW)

for root, dirs, files in os.walk('.'):
    if '/.git' in root or root.startswith('./cmd') or '/testdata' in root or root.startswith('./internal/dstworld'):
        continue
    for f in files:
        if f.endswith('.go'):
            p = os.path.join(root, f)
            if 'dstworld.' in open(p).read():
                imports(p, DW)

# ---- randomness that decides behaviour ----
# Skiplist heights decide how much of a memtable's arena an entry takes,
# so when it fills and flushes: a simulated memtable draws them from its
# World.
sub('internal/arenaskl/skl.go', '''	// If set to true by tests, then extra delays are added to make it easier to
	// detect unusual race conditions.
	testing bool
}''', '''	// If set to true by tests, then extra delays are added to make it easier to
	// detect unusual race conditions.
	testing bool

	// rnd draws node heights (nil: the global generator). See SetRand.
	rnd func() uint32
}

// SetRand makes the skiplist draw node heights from fn instead of the
// global generator, until the next Reset (a simulation's memtables draw
// from their World, so a run is decided by its seed).
func (s *Skiplist) SetRand(fn func() uint32) { s.rnd = fn }''')
sub('internal/arenaskl/skl.go', '''	rnd := rand.Uint32()
	h := uint32(1)''', '''	var rnd uint32
	if s.rnd != nil {
		rnd = s.rnd()
	} else {
		rnd = rand.Uint32()
	}
	h := uint32(1)''')
sub('mem_table.go', '''	m.rangeKeySkl.Reset(arena, m.cmp)
	m.reserved = arena.Size()''', '''	m.rangeKeySkl.Reset(arena, m.cmp)
	if w := opts.World; w != nil && w.Simulated() {
		r := w.Rand()
		m.skl.SetRand(r.Uint32)
		m.rangeDelSkl.SetRand(r.Uint32)
		m.rangeKeySkl.SetRand(r.Uint32)
	}
	m.reserved = arena.Size()''')
# Read sampling decides read-triggered compactions.
sub('iterator.go', 'i.readSampling.bytesUntilReadSampling += uint64(__w.Rand().Uint32N(2 * uint32(samplingPeriod)))',
    'i.readSampling.bytesUntilReadSampling += uint64(i.readState.db.opts.World.Rand().Int64N(int64(2 * uint32(samplingPeriod))))')
sub('iterator.go', 'if __w.Rand().Uint64N(i.readSampling.bytesUntilReadSampling) > bytesRead {',
    'if uint64(i.readState.db.opts.World.Rand().Int64N(int64(i.readSampling.bytesUntilReadSampling))) > bytesRead {')
# An indexed batch's skiplists draw node heights from a generator seeded
# from the global one (batchskl Init), so a simulated run that reads
# through indexed batches isn't decided by its seed (seed 31 differed
# between runs). Batches with a simulated World seed them from it, as the
# memtables draw from it (SetRand above).
sub('internal/batchskl/skl.go', '''// Init the skiplist to empty and re-initialize.''', '''// SetSeed reseeds the generator that draws node heights (a simulation's
// batches seed it from their World, so a run is decided by its seed).
func (s *Skiplist) SetSeed(seed uint64) { s.rand.Seed(0, seed) }

// Init the skiplist to empty and re-initialize.''')
sub('batch.go', '''	i.batch.index.Init(&i.batch.data, comparer.Compare, comparer.AbbreviatedKey)
''', '''	i.batch.index.Init(&i.batch.data, comparer.Compare, comparer.AbbreviatedKey)
	i.batch.dstSeed(i.batch.index)
''')
for kind in ('rangeDelIndex', 'rangeKeyIndex'):
    s_old = '''b.%s = batchskl.NewSkiplist(&b.data, b.comparer.Compare, b.comparer.AbbreviatedKey)''' % kind
    s_new = s_old + "\n\t\t\tb.dstSeed(b.%s)" % kind
    # two sites each (apply, and the deferred op), different indents
    src = open('batch.go').read()
    assert src.count(s_old) == 2, (kind, src.count(s_old))
    src = src.replace('''\t\t\t\t\t\t''' + s_old, '''\t\t\t\t\t\t''' + s_old + "\n\t\t\t\t\t\tb.dstSeed(b.%s)" % kind)
    src = src.replace('''\t\t\t''' + s_old + "\n\t\t}", '''\t\t\t''' + s_old + "\n\t\t\tb.dstSeed(b.%s)\n\t\t}" % kind)
    open('batch.go', 'w').write(src)
sub('batch.go', '''	if b.index != nil {
		b.index.Init(&b.data, b.comparer.Compare, b.comparer.AbbreviatedKey)
	}
}''', '''	if b.index != nil {
		b.index.Init(&b.data, b.comparer.Compare, b.comparer.AbbreviatedKey)
		b.dstSeed(b.index)
	}
}

// dstSeed seeds a skiplist of b's from b's DB's World, if simulated.
func (b *Batch) dstSeed(s *batchskl.Skiplist) {
	if b.db != nil {
		if w := b.db.opts.World; w != nil && w.Simulated() {
			s.SetSeed(w.Rand().Uint64())
		}
	}
}''')

# invariants.Sometimes is Pebble's buggify: no World reaches it (44 call
# sites, no owner), so it is dst.Current's one use (approved).
sub('internal/invariants/on.go', '''	return rand.Uint32N(100) < uint32(percent)''', '''	return dst.Current().Rand().IntN(100) < percent //dst:ok no World reaches invariants (Prince, checkpoint 1)''')
sub('internal/invariants/on.go', '''	if rand.Uint32N(2) == 0 {''', '''	if dst.Current().Rand().IntN(2) == 0 { //dst:ok as Sometimes''')
sub('internal/invariants/on.go', '''	"math/rand/v2"
''', '')
imports('internal/invariants/on.go', DST)

# The adaptive compressor's sampling seed decides which algorithm each
# block gets, so file bytes and sizes: writers draw it from their World.
sub('sstable/block/compressor.go', '''func MakeCompressor(profile *CompressionProfile) Compressor {
	c := Compressor{''', '''func MakeCompressor(profile *CompressionProfile) Compressor {
	return MakeCompressorWithRand(profile, rand.Uint64)
}

// MakeCompressorWithRand is MakeCompressor drawing the adaptive
// compressors' sampling seeds from seed (a simulation's World).
func MakeCompressorWithRand(profile *CompressionProfile, seed func() uint64) Compressor {
	c := Compressor{''')
sub('sstable/block/compressor.go', '''maybeAdaptiveCompressor(profile, profile.DataBlocks)''', '''maybeAdaptiveCompressor(profile, profile.DataBlocks, seed)''')
sub('sstable/block/compressor.go', '''maybeAdaptiveCompressor(profile, profile.ValueBlocks)''', '''maybeAdaptiveCompressor(profile, profile.ValueBlocks, seed)''')
sub('sstable/block/compressor.go', '''	profile *CompressionProfile, setting CompressionSetting,
) compression.Compressor {''', '''	profile *CompressionProfile, setting CompressionSetting, seed func() uint64,
) compression.Compressor {''')
sub('sstable/block/compressor.go', '''			SamplingSeed:    rand.Uint64(),''', '''			SamplingSeed:    seed(),''')
sub('sstable/block/physical.go', '''	compressionCounters *ByKind[LogicalBytesCompressed],
) {
	p.Compressor = MakeCompressor(profile)''', '''	compressionCounters *ByKind[LogicalBytesCompressed],
) {
	p.InitWithRand(profile, checksumType, compressionCounters, nil)
}

// InitWithRand is Init drawing the compressor's seeds from seed (nil: the
// global generator).
func (p *PhysicalBlockMaker) InitWithRand(
	profile *CompressionProfile,
	checksumType ChecksumType,
	compressionCounters *ByKind[LogicalBytesCompressed],
	seed func() uint64,
) {
	if seed == nil {
		p.Compressor = MakeCompressor(profile)
	} else {
		p.Compressor = MakeCompressorWithRand(profile, seed)
	}''')
sub('sstable/layout.go', '''	w.physBlockMaker.Init(opts.Compression, opts.Checksum, opts.CompressionCounters)''',
    '''	w.physBlockMaker.InitWithRand(opts.Compression, opts.Checksum, opts.CompressionCounters, dstworld.Or(opts.World).Rand().Uint64)''')
# Blob files: the writer's queue goroutine and compressor follow a World.
sub('sstable/blob/blob.go', '''	// Only CPUMeasurer.MeasureCPUBlobFileSecondary is used.
	CpuMeasurer base.CPUMeasurer
}''', '''	// Only CPUMeasurer.MeasureCPUBlobFileSecondary is used.
	CpuMeasurer base.CPUMeasurer
	// World runs the writer's queue goroutine (nil: the real World).
	World *dst.World
}''')
sub('sstable/blob/blob.go', '''	cpuMeasurer    base.CPUMeasurer
	writeQueue     struct {''', '''	cpuMeasurer    base.CPUMeasurer
	world          *dst.World
	writeQueue     struct {''')
sub('sstable/blob/blob.go', '''	fw.physBlockMaker.Init(opts.Compression, opts.ChecksumType, opts.CompressionCounters)''',
    '''	fw.world = opts.World
	fw.physBlockMaker.InitWithRand(opts.Compression, opts.ChecksumType, opts.CompressionCounters, dstworld.Or(opts.World).Rand().Uint64)''')
sub('sstable/blob/blob.go', 'dst.MakeChan[compressedBlock](__w, 0)', 'dst.MakeChan[compressedBlock](dstworld.Or(fw.world), 0)')
sub('sstable/blob/blob.go', 'fw.writeQueue.wg.Go(__w, fw.drainWriteQueue)', 'fw.writeQueue.wg.Go(dstworld.Or(fw.world), fw.drainWriteQueue)')
imports("sstable/blob/blob.go", DST, DW)
imports("sstable/layout.go", DW)
sub('options.go', '''		ChecksumType:        block.ChecksumTypeCRC32c,
		FlushGovernor: block.MakeFlushGovernor(''', '''		ChecksumType:        block.ChecksumTypeCRC32c,
		World:               d.opts.World,
		FlushGovernor: block.MakeFlushGovernor(''')

# Invariants finalizers assert that objects were closed, and os.Exit when
# one wasn't. A simulated crash abandons a machine's DB with everything in
# it open, and finalizers run on the runtime's goroutine, outside any
# World: a simulated object gets none (dst.Current, as Sometimes).
sub('internal/invariants/invariants.go', '''func SetFinalizer(obj, finalizer interface{}) {
	if UseFinalizers {''', '''//
// Inside a simulation, setting a finalizer does nothing: a simulated crash
// abandons objects that were never closed, and finalizers would run
// outside the simulation's schedule.
func SetFinalizer(obj, finalizer interface{}) {
	if UseFinalizers {
		if finalizer != nil && dst.Current().Simulated() { //dst:ok no World reaches invariants (as Sometimes)
			return
		}''')
imports('internal/invariants/invariants.go', DST)

# Escapes dstlint reports in library code, excused.
sub('internal/cache/value.go', '''var valueEntryGoAllocated = !buildtags.Cgo || (invariants.UseFinalizers && rand.IntN(2) == 0)''',
    '''var valueEntryGoAllocated = !buildtags.Cgo || (invariants.UseFinalizers && rand.IntN(2) == 0) //dst:ok once per process; constant without cgo, as simulations build''')
sub('sstable/test_fixtures.go', '''		f, err := os.Open(filepath.FromSlash("testdata/h.txt"))''', '''		f, err := os.Open(filepath.FromSlash("testdata/h.txt")) //dst:ok fixtures for Pebble's own tests, on the real disk''')

# Shard counts from GOMAXPROCS decide evictions: the World's count, which a
# simulation draws per seed (dstmigrate writes w.GOMAXPROCS()).
sub('options.go', '''		o.Experimental.FileCacheShards = __w.GOMAXPROCS()''', '''		o.Experimental.FileCacheShards = dstworld.Or(o.World).GOMAXPROCS()''')
imports('options.go', DW)
# The remote objects' cache shards by GOMAXPROCS too: the provider gets
# the DB's World.
sub('objstorage/objstorageprovider/provider.go', '''type Settings struct {
	Logger base.Logger
''', '''type Settings struct {
	Logger base.Logger
	// World is the DB's (nil: the real World).
	World *dst.World
''')
imports('objstorage/objstorageprovider/provider.go', DST)
sub('objstorage/objstorageprovider/remote.go', '''			numShards = 2 * __w.GOMAXPROCS()''', '''			numShards = 2 * dstworld.Or(p.st.World).GOMAXPROCS()''')
imports('objstorage/objstorageprovider/remote.go', DW)
sub('options.go', '''	s := objstorageprovider.Settings{
		Logger: o.Logger,
	}''', '''	s := objstorageprovider.Settings{
		Logger: o.Logger,
		World:  o.World,
	}''')

# Every WAL writer runs its flush loop on the DB's World.
sub('open.go', '''	walOpts := wal.Options{
		Primary:              rs.dirs.WALPrimary,''', '''	walOpts := wal.Options{
		World:                opts.World,
		Primary:              rs.dirs.WALPrimary,''')
sub('wal/standalone_manager.go', '''	w := record.NewLogWriter(newLogFile, newLogNum, record.LogWriterConfig{
		WALMinSyncInterval:  m.o.MinSyncInterval,''', '''	w := record.NewLogWriter(newLogFile, newLogNum, record.LogWriterConfig{
		World:               m.o.World,
		WALMinSyncInterval:  m.o.MinSyncInterval,''')
sub('wal/failover_writer.go', '''			record.LogWriterConfig{
				WALMinSyncInterval:        ww.opts.minSyncInterval,''', '''			record.LogWriterConfig{
				World:                     ww.opts.world,
				WALMinSyncInterval:        ww.opts.minSyncInterval,''')
sub('checkpoint.go', '''		ckErr = wal.Copy(fs, destDir, log, visibleSeqNum, record.LogWriterConfig{
			WriteWALSyncOffsets:''', '''		ckErr = wal.Copy(fs, destDir, log, visibleSeqNum, record.LogWriterConfig{
			World:               d.opts.World,
			WriteWALSyncOffsets:''')

# The DB's table writers (flushes, compactions) run on its World.
sub('options.go', '''	writerOpts := sstable.WriterOptions{
		TableFormat:                format,''', '''	writerOpts := sstable.WriterOptions{
		World:                      o.World,
		TableFormat:                format,''')

# Pebble's lint wants assertion panics: dstmigrate's unreachable select
# fallthrough becomes errors.AssertionFailedf.
import subprocess as _sp
for _f in _sp.run(['grep', '-rl', '--include=*.go', 'panic("dstmigrate: no select case ran")', '.'], capture_output=True, text=True).stdout.split():
    _f = _f.removeprefix('./')
    _s = open(_f).read().replace('panic("dstmigrate: no select case ran")', 'panic(errors.AssertionFailedf("dstmigrate: no select case ran"))')
    open(_f, 'w').write(_s)
    imports(_f, 'github.com/cockroachdb/errors')

# Tests that build a bare DB: the migrated code reads d.opts.World.
sub('download_test.go', '''	d := DB{
		cmp:         cmp,
		objProvider: objProvider,
	}''', '''	d := DB{
		cmp:         cmp,
		objProvider: objProvider,
		opts:        &Options{World: realworld.Default()},
	}''')
imports('download_test.go', RW)

# The commit pipeline runs on the DB's World (found by the wiring test
# and the unset-World lint prototype).
sub('open.go', '''	d.commit = newCommitPipeline(commitEnv{
		logSeqNum:     &d.mu.versions.logSeqNum,''', '''	d.commit = newCommitPipeline(commitEnv{
		world:         opts.World,
		logSeqNum:     &d.mu.versions.logSeqNum,''')
# A pooled write task keeps its channel's World with the channel.
sub('sstable/write_queue.go', '''	*task = writeTask{
		indexEntrySep:   base.InvalidInternalKey,
		compressionDone: task.compressionDone,
	}''', '''	*task = writeTask{
		indexEntrySep:   base.InvalidInternalKey,
		compressionDone: task.compressionDone,
		world:           task.world,
	}''')

# The DST harness's model learns an ingest's sequence number as it is
# allocated, before its data can be seen or made durable (test-only hook,
# nil outside dst_w1_test.go).
sub('options.go', '''		testingBeforeIngestApplyFunc func()
''', '''		testingBeforeIngestApplyFunc func()
		// dstIngestSeqNum, if set, is told each ingest's sequence number as
		// it is allocated (the DST harness).
		dstIngestSeqNum func(base.SeqNum)
''')
sub('ingest.go', '''	prepare := func(seqNum base.SeqNum) {
		assignedSeqNum = seqNum
''', '''	prepare := func(seqNum base.SeqNum) {
		assignedSeqNum = seqNum
		if d.opts.private.dstIngestSeqNum != nil {
			d.opts.private.dstIngestSeqNum(seqNum)
		}
''')

# dstlint [flags-unset-world]: Clone of a nil *Options has no World to
# carry over.
sub('options.go', '''	if o == nil {
		return &Options{}
	}
	n := *o''', '''	if o == nil {
		return &Options{} //dst:ok o is nil: there is no World to carry over
	}
	n := *o''')

# evictFile's runtime.Gosched is a fairness yield in a loop that makes
# its own progress, not a spin-wait: World.Gosched, not dstmigrate's
# World.Yield (which waits for another goroutine's step or a timer, and
# alone stalled seed 365's quiet run until the end of the run).
sub('internal/cache/clockpro.go', '''		dstworld.Or(c.world).Yield()
	}
}''', '''		dstworld.Or(c.world).Gosched()
	}
}''')

# F5: IngestAndExcise installs its new read state (the excised virtual
# sstables, the ingested ones at its unpublished sequence numbers) before
# it publishes those sequence numbers. A Get or iterator created in
# between reads the new version at the old sequence number: the excise
# without its ingest (data missing that was never deleted). Candidate fix
# (excise-wait-for-publish): a read state remembers the ongoing excise
# its version holds, and a read that would see it unpublished waits for
# the publish (imminent: the excise holds the commit pipeline's turn).
sub('read_state.go', '''type readState struct {
	db        *DB
	refcnt    atomic.Int32
	current   *manifest.Version
	memtables flushableList
}''', '''type readState struct {
	db        *DB
	refcnt    atomic.Int32
	current   *manifest.Version
	memtables flushableList
	// pendingExcise is the sequence number of an excise current holds that
	// may not be published yet (0: none).
	pendingExcise base.SeqNum
}

// settleRead returns the read state and sequence number a read without a
// snapshot reads at, given the read state s it loaded: s and the visible
// sequence number, once that covers any excise s holds. Until then it
// waits (the excise's publish is imminent) and loads both again, the
// read state first, as every read does.
func (d *DB) settleRead(s *readState) (*readState, base.SeqNum) {
	seqNum := d.mu.versions.visibleSeqNum.Load()
	for s.pendingExcise != 0 && seqNum <= s.pendingExcise {
		s.unref()
		dstworld.Or(d.opts.World).Yield()
		s = d.loadReadState()
		seqNum = d.mu.versions.visibleSeqNum.Load()
	}
	return s, seqNum
}''')
sub('read_state.go', '''	s.refcnt.Store(1)
	s.current.Ref()''', '''	s.refcnt.Store(1)
	if dstbugs.Fix("excise-wait-for-publish") {
		for seqNum := range d.mu.snapshots.ongoingExcises {
			s.pendingExcise = max(s.pendingExcise, seqNum)
		}
	}
	s.current.Ref()''')
imports('read_state.go', 'github.com/cockroachdb/pebble/internal/base', 'github.com/cockroachdb/pebble/internal/dstworld', DB_)
sub('get.go', '''	if s != nil {
		seqNum = s.seqNum
	} else {
		seqNum = d.mu.versions.visibleSeqNum.Load()
	}''', '''	if s != nil {
		seqNum = s.seqNum
	} else {
		readState, seqNum = d.settleRead(readState)
	}''')
sub('db.go', '''		if seqNum == 0 {
			seqNum = d.mu.versions.visibleSeqNum.Load()
		}
		newIters = d.newIters''', '''		if seqNum == 0 {
			if readState != nil {
				readState, seqNum = d.settleRead(readState)
			} else {
				seqNum = d.mu.versions.visibleSeqNum.Load()
			}
		}
		newIters = d.newIters''')

# ---- planted bugs (dstbugs.Bug; off unless built with dstbugs; DST.md) ----
# C1 wal-sync-noop: the WAL reports a sync it didn't do.
sub('record/log_writer.go', '''func (w *LogWriter) syncWithLatency() (time.Duration, error) {
''', '''func (w *LogWriter) syncWithLatency() (time.Duration, error) {
	if dstbugs.Bug("wal-sync-noop") {
		return 0, nil
	}
''')
# C2 wal-drop-record: some records never reach the WAL (decided by their
# bytes, so a seed replays), while later ones do.
sub('record/log_writer.go', '''	for i := 0; i == 0 || len(p) > 0; i++ {
		p = w.emitFragment(i, p)
	}

	if ps.syncRequested() {''', '''	drop := dstbugs.Bug("wal-drop-record") && len(p) > 12 && crc32.ChecksumIEEE(p)%17 == 0
	for i := 0; !drop && (i == 0 || len(p) > 0); i++ {
		p = w.emitFragment(i, p)
	}

	if ps.syncRequested() {''')
imports('record/log_writer.go', DB_, 'hash/crc32')
# C2 replay-past-corruption: replay skips a bad chunk's block and goes on.
sub('record/record.go', '''	r.begin = r.end
	r.err = r.nextChunk(true)
	if errors.Is(r.err, ErrInvalidChunk) || errors.Is(r.err, ErrZeroedChunk) {''', '''	r.begin = r.end
	r.err = r.nextChunk(true)
	for dstbugs.Bug("replay-past-corruption") && (errors.Is(r.err, ErrInvalidChunk) || errors.Is(r.err, ErrZeroedChunk)) {
		r.end = r.n // skip the rest of the block
		r.err = r.nextChunk(true)
	}
	if errors.Is(r.err, ErrInvalidChunk) || errors.Is(r.err, ErrZeroedChunk) {''')
imports('record/record.go', DB_)
# C2 replay-partial-batch: replay applies only a batch's first entry.
sub('recovery.go', '''		if err := b.SetRepr(buf.Bytes()); err != nil {
			return nil, 0, err
		}
		seqNum := b.SeqNum()''', '''		if err := b.SetRepr(buf.Bytes()); err != nil {
			return nil, 0, err
		}
		if dstbugs.Bug("replay-partial-batch") && b.Count() > 1 {
			br := b.Reader()
			if _, _, _, ok, err := br.Next(); ok && err == nil {
				part := slices.Clone(buf.Bytes()[:buf.Len()-len(br)])
				batchrepr.SetCount(part, 1)
				b = Batch{}
				b.db = d
				if err := b.SetRepr(part); err != nil {
					return nil, 0, err
				}
			}
		}
		seqNum := b.SeqNum()''')
# C3 strict-tail: a torn tail of the newest WAL is taken for corruption.
sub('recovery.go', '''			} else if errors.Is(err, record.ErrUnexpectedEOF) && !strictWALTail {
				break''', '''			} else if errors.Is(err, record.ErrUnexpectedEOF) && !strictWALTail && !dstbugs.Bug("strict-tail") {
				break''')
imports('recovery.go', DB_)
# C4 snapshot-off-by-one: a snapshot reads one sequence number short.
sub('db.go', '''		seqNum: d.mu.versions.visibleSeqNum.Load(),''', '''		seqNum: d.mu.versions.visibleSeqNum.Load() - snapshotBug(),''')
s_snap = '''
// snapshotBug is the planted snapshot-off-by-one (DST.md).
func snapshotBug() base.SeqNum {
	if dstbugs.Bug("snapshot-off-by-one") {
		return 1
	}
	return 0
}
'''
# C4 iter-skips-memtable-tombstone: the memtable's iterator steps over
# point deletions.
sub('internal/arenaskl/iterator.go', '''func (it *Iterator) Next() *base.InternalKV {
	it.nd = it.list.getNext(it.nd, 0)''', '''func (it *Iterator) Next() *base.InternalKV {
	kv := it.next()
	for dstbugs.Bug("iter-skips-memtable-tombstone") && kv != nil && kv.K.Kind() == base.InternalKeyKindDelete {
		kv = it.next()
	}
	return kv
}

func (it *Iterator) next() *base.InternalKV {
	it.nd = it.list.getNext(it.nd, 0)''')
imports('internal/arenaskl/iterator.go', DB_)
# C5 seekge-skips-equal: SeekGE lands past a key equal to its target.
sub('iterator.go', '''func (i *Iterator) SeekGE(key []byte) bool {
	return i.SeekGEWithLimit(key, nil) == IterValid''', '''func (i *Iterator) SeekGE(key []byte) bool {
	if dstbugs.Bug("seekge-skips-equal") {
		key = append(slices.Clip(key), 0)
	}
	return i.SeekGEWithLimit(key, nil) == IterValid''')
imports('iterator.go', DB_)
# C6 checkpoint-no-dir-sync: a checkpoint doesn't sync its directory, so
# a power loss after it returns may take its files' names.
sub('checkpoint.go', '''	// Sync and close the checkpoint directory.
	ckErr = dir.Sync()''', '''	// Sync and close the checkpoint directory.
	if !dstbugs.Bug("checkpoint-no-dir-sync") {
		ckErr = dir.Sync()
	}''')
imports('checkpoint.go', DB_)
# C7 ingest-ignores-memtable-overlap: an ingest that overlaps a memtable
# goes into the LSM at once, beneath the memtable's older data.
sub('ingest.go', '''		if mem == nil {
			// No overlap with any of the queued flushables, so no need to queue
			// after them.''', '''		if dstbugs.Bug("ingest-ignores-memtable-overlap") {
			mem = nil
		}
		if mem == nil {
			// No overlap with any of the queued flushables, so no need to queue
			// after them.''')
# C4 excise-ignores-efos: an excise neither waits for the memtables an
# overlapping eventually file-only snapshot reads (which would make it
# file-only first) nor checks for one after: the snapshot later becomes
# file-only on a version the excise has already cut.
sub('ingest.go', '''			overlapBounds = append(overlapBounds, exciseOverlapBounds(
				d.cmp, &d.mu.snapshots.snapshotList, args.ExciseSpan, seqNum)...)''', '''			if !dstbugs.Bug("excise-ignores-efos") {
				overlapBounds = append(overlapBounds, exciseOverlapBounds(
					d.cmp, &d.mu.snapshots.snapshotList, args.ExciseSpan, seqNum)...)
			}''')
sub('ingest.go', '''	if exciseSpan.Valid() {
		for s := d.mu.snapshots.root.next; s != &d.mu.snapshots.root; s = s.next {''', '''	if exciseSpan.Valid() && !dstbugs.Bug("excise-ignores-efos") {
		for s := d.mu.snapshots.root.next; s != &d.mu.snapshots.root; s = s.next {''')
imports('ingest.go', DB_)
# C8 flush-stops-retrying: after a failed flush, no flush runs again.
sub('compaction.go', '''			// TODO(peter): count consecutive flush errors and backoff.
			d.opts.EventListener.BackgroundError(err)
		}
		d.mu.compact.flushing = false''', '''			// TODO(peter): count consecutive flush errors and backoff.
			d.opts.EventListener.BackgroundError(err)
			if dstbugs.Bug("flush-stops-retrying") {
				return // flushing stays set: no flush is scheduled again
			}
		}
		d.mu.compact.flushing = false''')
imports('compaction.go', DB_)
# F7 background-backoff (#6139): DB.flush retries a failed flush at once,
# with no backoff (its TODO), so a full disk makes a hot loop of flushes.
# Candidate fix: wait before the next attempt, 1ms doubling to 1s, while
# flushing stays set (so nothing else schedules one); a success resets it.
# The plant background-no-backoff turns the fix off again (C12).
sub('compaction.go', '''			if dstbugs.Bug("flush-stops-retrying") {
				return // flushing stays set: no flush is scheduled again
			}
		}
		d.mu.compact.flushing = false''', '''			if dstbugs.Bug("flush-stops-retrying") {
				return // flushing stays set: no flush is scheduled again
			}
			if dstbugs.Fix("background-backoff") && !dstbugs.Bug("background-no-backoff") {
				d.mu.compact.dstFlushErrs++
				delay := min(time.Second, time.Millisecond<<min(d.mu.compact.dstFlushErrs-1, 10))
				d.mu.Unlock()
				dstworld.Or(d.opts.World).Sleep(delay)
				d.mu.Lock()
			}
		} else {
			d.mu.compact.dstFlushErrs = 0
		}
		d.mu.compact.flushing = false''')
sub('db.go', '''			// True when a flush is in progress.
			flushing bool
''', '''			// True when a flush is in progress.
			flushing bool
			// Consecutive failed flushes (the background-backoff fix).
			dstFlushErrs int
''')
# The same fix for compactions (handleCompactFailure's TODO): a failed
# compaction waits before giving up its slot, 1ms doubling to 1s, so the
# picker doesn't run it again at once; a success resets it.
sub('compaction.go', '''			if compactErr != nil {
				d.handleCompactFailure(c, compactErr)
			}''', '''			if compactErr != nil {
				d.handleCompactFailure(c, compactErr)
				if dstbugs.Fix("background-backoff") && !dstbugs.Bug("background-no-backoff") {
					d.mu.compact.dstCompactErrs++
					delay := min(time.Second, time.Millisecond<<min(d.mu.compact.dstCompactErrs-1, 10))
					d.mu.Unlock()
					dstworld.Or(d.opts.World).Sleep(delay)
					d.mu.Lock()
				}
			} else {
				d.mu.compact.dstCompactErrs = 0
			}''')
sub('db.go', '''			// Consecutive failed flushes (the background-backoff fix).
			dstFlushErrs int
''', '''			// Consecutive failed flushes (the background-backoff fix).
			dstFlushErrs int
			// Consecutive failed compactions (the same fix).
			dstCompactErrs int
''')
imports('compaction.go', DW, 'time')
# C6 (strict) checkpoint-wal-unflushed: the checkpoint's WAL copy keeps
# only the batches the harness's model holds durable (below
# dstCheckpointFloor), as if the rest were still buffered: #6255's shape at
# its worst, made certain. Every ingest stays (its WAL record, or its place
# in the MANIFEST), so the checkpoint is a crash's state (durable batches
# plus ingests), not a prefix. Only without WithFlushedWAL, which promises
# every committed write.
sub('options.go', '''		dstIngestSeqNum func(base.SeqNum)
''', '''		dstIngestSeqNum func(base.SeqNum)
		// dstCheckpointFloor, if set, is the sequence number below which
		// the DST harness holds batches durable (the plant
		// checkpoint-wal-unflushed).
		dstCheckpointFloor func() base.SeqNum
''')
sub('wal/reader.go', '''		b, err := io.ReadAll(rec)
		if err != nil {
			return errors.Wrapf(err, "copying WAL file %s", ll.Num)
		}
		if _, err := w.WriteRecord(b); err != nil {''', '''		b, err := io.ReadAll(rec)
		if err != nil {
			return errors.Wrapf(err, "copying WAL file %s", ll.Num)
		}
		if limit := base.SeqNum(cfg.DSTCopyBelow); limit != 0 && h.SeqNum >= limit {
			r := batchrepr.Read(b)
			if kind, _, _, ok, _ := r.Next(); !ok || kind != base.InternalKeyKindIngestSST {
				continue // the plant checkpoint-wal-unflushed: "still buffered"
			}
		}
		if _, err := w.WriteRecord(b); err != nil {''')
sub('record/log_writer.go', '''type LogWriterConfig struct {
''', '''type LogWriterConfig struct {
	// DSTCopyBelow, if not zero, makes wal.Copy leave out the batches (not
	// the ingests) at or above it (the plant checkpoint-wal-unflushed).
	DSTCopyBelow uint64

''')
sub('checkpoint.go', '''	for _, log := range allLogicalLogs {
		ckErr = wal.Copy(fs, destDir, log, visibleSeqNum, record.LogWriterConfig{''', '''	var dstCopyBelow uint64
	if dstbugs.Bug("checkpoint-wal-unflushed") && !opt.flushWAL && d.opts.private.dstCheckpointFloor != nil {
		dstCopyBelow = uint64(max(1, d.opts.private.dstCheckpointFloor()))
	}
	for _, log := range allLogicalLogs {
		ckErr = wal.Copy(fs, destDir, log, visibleSeqNum, record.LogWriterConfig{
			DSTCopyBelow:        dstCopyBelow,''')
# C13 checkpoint-leaks-options-file: copyCheckpointOptions doesn't close
# the OPTIONS file it read (the shape of #6197, on the common path).
sub('checkpoint.go', '''	f, err := fs.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(f)''', '''	f, err := fs.Open(srcPath)
	if err != nil {
		return err
	}
	if !dstbugs.Bug("checkpoint-leaks-options-file") {
		defer f.Close()
	}
	b, err := io.ReadAll(f)''')
# F8 excise-blob-refs-within-original (#5064): an excise splits a table
# into virtual tables either side of the span and scales each blob
# reference by its table's share of the original's size, but the two sizes
# are estimated separately and can add up to more than the whole: the live
# tables then reference more blob values than the live blob files hold
# (BlobFiles.ReferencedValueSize > ValueSize, a negative unreferenced
# size). Candidate fix: when they do, scale both by their sum instead.
sub('excise.go', '''			rightTable = nil
		}
	}
	return leftTable, rightTable, nil''', '''			rightTable = nil
		}
	}
	if dstbugs.Fix("excise-blob-refs-within-original") && leftTable != nil && rightTable != nil {
		if sum := leftTable.Size + rightTable.Size; sum > m.Size {
			determineExcisedTableBlobReferences(m.BlobReferences, sum, leftTable, d.FormatMajorVersion())
			determineExcisedTableBlobReferences(m.BlobReferences, sum, rightTable, d.FormatMajorVersion())
		}
	}
	return leftTable, rightTable, nil''')
imports('excise.go', DB_)
# C14 blob-metrics-double-count: a new table's blob reference is counted
# twice in the referenced value size.
sub('internal/manifest/blob_metadata.go', '''			cbf.referencedValueSize += refSize
			s.stats.ReferencedValueSize += ref.ValueSize
			s.stats.ReferencedBackingValueSize += refSize
			s.stats.ReferencesCount++
		}
	}

	// Remove references to blob files from deleted tables.''', '''			cbf.referencedValueSize += refSize
			s.stats.ReferencedValueSize += ref.ValueSize
			if dstbugs.Bug("blob-metrics-double-count") {
				s.stats.ReferencedValueSize += ref.ValueSize
			}
			s.stats.ReferencedBackingValueSize += refSize
			s.stats.ReferencesCount++
		}
	}

	// Remove references to blob files from deleted tables.''')
imports('internal/manifest/blob_metadata.go', DB_)
# F9 checkpoint-flush-wal-after-capture (#6255): Checkpoint captures the
# version (the ingests in it included) and the visible sequence number,
# then copies the WAL from its file; a NoSync batch below that number can
# still sit in the LogWriter's buffer, so the copy leaves it out while a
# later ingest stays. Candidate fix: after the capture, sync the WAL (an
# empty LogData, as WithFlushedWAL does before it) so every record below
# the captured number is in the file before the copy.
sub('checkpoint.go', '''	current.Ref()
	d.mu.versions.logUnlock()
	d.mu.Unlock()
	defer current.Unref()
''', '''	current.Ref()
	d.mu.versions.logUnlock()
	d.mu.Unlock()
	defer current.Unref()
	if dstbugs.Fix("checkpoint-flush-wal-after-capture") && !d.opts.DisableWAL {
		if err := d.LogData(nil /* data */, Sync); err != nil {
			return err
		}
	}
''')
# F10 syncing-close-always-closes: syncingFile.Close syncs dirty data
# first and, if that sync fails, returns without closing the file: a
# flush or compaction output that hits ENOSPC or EIO is aborted through
# Close, and its file descriptor leaks (C13). Candidate fix: close the file
# whatever the sync returned.
sub('vfs/syncing_file.go', '''			if _, err := f.File.SyncTo(off); err != nil {
				return err
			}
			f.ratchetSyncOffset(off)
		} else if err := f.Sync(); err != nil {
			return errors.WithStack(err)
		}''', '''			if _, err := f.File.SyncTo(off); err != nil {
				if dstbugs.Fix("syncing-close-always-closes") {
					return errors.CombineErrors(err, f.File.Close())
				}
				return err
			}
			f.ratchetSyncOffset(off)
		} else if err := f.Sync(); err != nil {
			if dstbugs.Fix("syncing-close-always-closes") {
				return errors.CombineErrors(errors.WithStack(err), f.File.Close())
			}
			return errors.WithStack(err)
		}''')
imports('vfs/syncing_file.go', DB_)
# F11 checkpoint-options-close-on-error (#6197): copyCheckpointOptions
# returns io.Copy's error without closing the checkpoint's new OPTIONS
# file: a full disk or EIO during a checkpoint leaks its descriptor (C13).
# Candidate fix: close it on that path too.
sub('checkpoint.go', '''	_, err = io.Copy(nf, &buf)
	if err != nil {
		return err
	}
	return errors.CombineErrors(nf.Sync(), nf.Close())''', '''	_, err = io.Copy(nf, &buf)
	if err != nil {
		if dstbugs.Fix("checkpoint-options-close-on-error") {
			return errors.CombineErrors(err, nf.Close())
		}
		return err
	}
	return errors.CombineErrors(nf.Sync(), nf.Close())''')
# F12 zombie-memtables-count-memtables: Metrics counts the zombie
# memtables as the memtables allocated less the flushable queue's length,
# and their bytes likewise, but the queue holds flushable ingests and large
# batches too, which are no memtables: while one is queued, ZombieCount is
# negative and ZombieSize wraps around (C14). Candidate fix: subtract only
# the queue's memtables.
sub('db.go', '''	metrics.MemTable.ZombieCount = d.memTableCount.Load() - metrics.MemTable.Count
	metrics.MemTable.ZombieSize = uint64(d.memTableReserved.Load()) - metrics.MemTable.Size
''', '''	metrics.MemTable.ZombieCount = d.memTableCount.Load() - metrics.MemTable.Count
	metrics.MemTable.ZombieSize = uint64(d.memTableReserved.Load()) - metrics.MemTable.Size
	if dstbugs.Fix("zombie-memtables-count-memtables") {
		var liveCount int64
		var liveSize uint64
		for _, e := range d.mu.mem.queue {
			if m, ok := e.flushable.(*memTable); ok {
				liveCount++
				liveSize += m.totalBytes()
			}
		}
		metrics.MemTable.ZombieCount = d.memTableCount.Load() - liveCount
		metrics.MemTable.ZombieSize = uint64(d.memTableReserved.Load()) - liveSize
	}
''')
# C9 close-leaks-delete-pacer: Close doesn't stop the deletion pacer, so
# its goroutine outlives the DB.
sub('db.go', '''	d.deletePacer.Close()''', '''	if !dstbugs.Bug("close-leaks-delete-pacer") {
		d.deletePacer.Close()
	}''')
# C10 blob-liveness-size: an sstable's blob reference liveness records
# a wrong size for a block's live values. Reads never look at it (only
# blob file rewrites, to judge garbage); CheckLevels does.
sub('sstable/blob_reference_index.go', '''	state.currentBlock.valuesSize += valueSize
''', '''	state.currentBlock.valuesSize += valueSize
	if dstbugs.Bug("blob-liveness-size") {
		state.currentBlock.valuesSize++
	}
''')
imports('sstable/blob_reference_index.go', DB_)
# C11 fatalf-on-read-eio: a table-stats read error stops the process.
sub('table_stats.go', '''				return fill, wideTombstones, false
				}
				// Set `moreRemain` so we'll try again.
				moreRemain = true
				d.opts.EventListener.BackgroundError(err)''', '''				return fill, wideTombstones, false
				}
				if dstbugs.Bug("fatalf-on-read-eio") {
					d.opts.Logger.Fatalf("pebble: loading table stats: %v", err)
				}
				// Set `moreRemain` so we'll try again.
				moreRemain = true
				d.opts.EventListener.BackgroundError(err)''')
imports('table_stats.go', DB_)

sub('db.go', '''// NewSnapshot returns a point-in-time view of the current DB state. Iterators''', '''// snapshotBug is the planted snapshot-off-by-one (DST.md).
func snapshotBug() base.SeqNum {
	if dstbugs.Bug("snapshot-off-by-one") {
		return 1
	}
	return 0
}

// NewSnapshot returns a point-in-time view of the current DB state. Iterators''')
imports('db.go', DB_)
imports('recovery.go', 'slices', 'github.com/cockroachdb/pebble/batchrepr')
imports('iterator.go', 'slices')

# ---- candidate fixes for findings (dstbugs.Fix; off unless built with dstbugs) ----
# F1: blob.FileWriter.Close calls Abort after a failed Finish, which the
# Writable contract forbids ("No further calls are allowed after calling
# Finish"): fileBufferedWritable.Abort closes the nil file Finish left.
sub('sstable/blob/blob.go', '''	err := func() error {
		if w.writeQueue.err != nil {
			return w.writeQueue.err
		}
''', '''	finished := false // Finish was called: no Abort after it
	err := func() error {
		if w.writeQueue.err != nil {
			return w.writeQueue.err
		}
''')
sub('sstable/blob/blob.go', '''		w.stats.FileLen += uint64(len(footerBuf))
		return w.w.Finish()
	}()
	if err != nil {
		w.err = err
		w.w.Abort()''', '''		w.stats.FileLen += uint64(len(footerBuf))
		finished = true
		return w.w.Finish()
	}()
	if err != nil {
		w.err = err
		if !dstbugs.Fix("blob-abort-after-finish") || !finished {
			w.w.Abort()
		}''')
imports('sstable/blob/blob.go', DB_)

# F2: CheckLevels' gatherBlobHandles ends its scan at the first nil KV and
# never asks the iterator for an error: a read error mid-table gives a
# partial set of blob handles, reported as a dangling reference.
sub('level_checker.go', '''			referenced[refID][blockID] = vi
		}
	}
	return referenced, nil
}''', '''			referenced[refID][blockID] = vi
		}
	}
	if dstbugs.Fix("checklevels-iter-error") {
		if err := iter.Error(); err != nil {
			return nil, err
		}
	}
	return referenced, nil
}''')
imports('level_checker.go', DB_)

# F3: a blob file rewrite that fails (CopyBlock's read error, say) returns
# without closing its FileRewriter: the input file's file-cache reference
# leaks (evicting that file once obsolete then panics: "element has
# outstanding references"), and the output writer's queue goroutine waits
# forever.
sub('sstable/blob/rewrite.go', '''// Close finishes writing the output blob file and releases resources.
func (rw *FileRewriter) Close() (FileWriterStats, error) {''', '''// Abort gives up on the output blob file and releases resources.
func (rw *FileRewriter) Abort() {
	rw.w.abort()
	_ = rw.f.Close()
}

// Close finishes writing the output blob file and releases resources.
func (rw *FileRewriter) Close() (FileWriterStats, error) {''')
sub('sstable/blob/blob.go', '''// Close finishes writing the blob file.
func (w *FileWriter) Close() (FileWriterStats, error) {''', '''// abort gives up on the blob file: it stops the write queue and aborts the
// writable.
func (w *FileWriter) abort() {
	if w.w == nil {
		return
	}
	w.writeQueue.ch.Close()
	w.writeQueue.wg.Wait()
	w.w.Abort()
	w.w = nil
}

// Close finishes writing the blob file.
func (w *FileWriter) Close() (FileWriterStats, error) {''')
sub('blob_rewrite.go', '''	// Perform the rewrite.
	stats, err := rewriter.Rewrite(ctx)
	if err != nil {
		return objstorage.ObjectMetadata{}, nil, err
	}''', '''	// Perform the rewrite.
	stats, err := rewriter.Rewrite(ctx)
	if err != nil {
		if dstbugs.Fix("blob-rewrite-abort") {
			rewriter.rw.Abort()
		}
		return objstorage.ObjectMetadata{}, nil, err
	}''')
imports('blob_rewrite.go', DB_)

# F4: Open deletes obsolete WALs (and, later in Open, other obsolete files)
# on the word of the MANIFEST it just read. After a failed fsync of the
# MANIFEST and a restart on the same host, that MANIFEST may hold edits
# that never reached the disk (Linux keeps them readable after the EIO);
# a power loss before the next MANIFEST is written then takes the edits,
# while the WALs they made obsolete are gone: acknowledged writes lost.
# Candidate fix: delete nothing at Open (obsolete WALs and other files
# alike) until the first version edit has written a new MANIFEST.
sub('recovery.go', '''	// Remove any WAL files that are already obsolete. Pebble keeps some old WAL
	// files around for recycling.
	for _, w := range rs.walsObsolete {''', '''	if !dstbugs.Fix("open-trusts-unsynced-manifest") {
		rs.removeObsoleteWALs(opts)
	}
	return err
}

// removeObsoleteWALs removes the WAL files that are already obsolete.
func (rs *recoveredState) removeObsoleteWALs(opts *Options) {
	// Remove any WAL files that are already obsolete. Pebble keeps some old WAL
	// files around for recycling.
	for _, w := range rs.walsObsolete {''')
sub('recovery.go', '''				Err:     rmErr,
			})
		}
	}
	return err
}''', '''				Err:     rmErr,
			})
		}
	}
}''')
sub('open.go', '''	walManager, err := wal.Init(walOpts, rs.walsReplay)''', '''	initialWALs := rs.walsReplay
	if dstbugs.Fix("open-trusts-unsynced-manifest") {
		// The obsolete WALs go to the manager, which deletes them with
		// the other obsolete files: after the next MANIFEST is written.
		initialWALs = append(slices.Clone(rs.walsObsolete), rs.walsReplay...)
	}
	walManager, err := wal.Init(walOpts, initialWALs)''')
imports('open.go', 'slices')
sub('obsolete_files.go', '''	if d.mu.fileDeletions.disableCount > 0 {
		return
	}
	_, noRecycle := d.opts.Cleaner.(base.NeedsFileContents)''', '''	if d.mu.fileDeletions.disableCount > 0 {
		return
	}
	if dstbugs.Fix("open-trusts-unsynced-manifest") && d.mu.versions.manifest == nil {
		// The MANIFEST in use is the one Open read, which may hold edits
		// that never reached the disk: delete nothing on its word until a
		// new one is written (the first version edit writes one).
		return
	}
	_, noRecycle := d.opts.Cleaner.(base.NeedsFileContents)''')
imports('obsolete_files.go', DB_)
imports('open.go', DB_)

# F6: after Open loads a MANIFEST, versionSet.manifest (the writer) stays
# nil until the next version edit, and Checkpoint copied manifest.Size()
# bytes of the MANIFEST: 0 on a nil writer, so the checkpoint holds an
# empty MANIFEST and doesn't open. Candidate fix: with no writer, the
# MANIFEST in use is the one Open read, unchanged since (an edit would
# have rotated it), so copy all of it.
sub('checkpoint.go', '''	manifestSize := d.mu.versions.manifest.Size()
''', '''	manifestSize := d.mu.versions.manifest.Size()
	if dstbugs.Fix("checkpoint-empty-manifest") && d.mu.versions.manifest == nil {
		// No version edit since Open loaded this MANIFEST (the first one
		// rotates it), so the whole file is the current version.
		fi, err := d.opts.FS.Stat(base.MakeFilepath(d.opts.FS, d.dirname, base.FileTypeManifest, manifestFileNum))
		if err != nil {
			d.mu.versions.logUnlock()
			d.mu.Unlock()
			return err
		}
		manifestSize = fi.Size()
	}
''')
imports('checkpoint.go', DB_)

# F13 (#5825; upstream's fixes 79b311b8 and 15b500fb, after the base,
# ported behind switches): a MANIFEST and the marker naming it were made
# durable by one directory sync after both were created, so a disk with
# unordered directory changes could keep the marker and drop the MANIFEST.
# Sync the directory between the two.
sub('vfs/atomicfs/marker.go', '''	a.obsoleteFiles = nil
	return nil
}
''', '''	a.obsoleteFiles = nil
	return nil
}

// SyncDir syncs the directory to ensure that any file creations or removals
// within the directory are durable (upstream 79b311b8, used behind DSTFIX
// manifest-durable-before-marker).
func (a *Marker) SyncDir() error {
	if err := a.dirFD.Sync(); err != nil {
		// Fsync errors are unrecoverable.
		// See https://wiki.postgresql.org/wiki/Fsync_Errors and
		// https://danluu.com/fsyncgate.
		panic(errors.WithStack(err))
	}
	return nil
}
''')
sub('version_set.go', '''	if err == nil {
		// NB: Move() is responsible for syncing the data directory.
		if err = vs.manifestMarker.Move(''', '''	if dstbugs.Fix("manifest-durable-before-marker") && err == nil {
		// Upstream 79b311b8: make the MANIFEST durable before the marker.
		if err = vs.manifestMarker.SyncDir(); err != nil {
			vs.opts.Logger.Fatalf("MANIFEST directory sync failed: %v", err)
		}
	}
	if err == nil {
		// NB: Move() is responsible for syncing the data directory.
		if err = vs.manifestMarker.Move(''')
sub('version_set.go', '''				return errors.Wrap(err, "MANIFEST create failed")
			}
		}
''', '''				return errors.Wrap(err, "MANIFEST create failed")
			}
			if dstbugs.Fix("manifest-durable-before-marker") {
				// Upstream 79b311b8: make the MANIFEST durable before the marker.
				if err := vs.manifestMarker.SyncDir(); err != nil {
					return errors.Wrap(err, "MANIFEST directory sync failed")
				}
			}
		}
''')
imports('version_set.go', DB_)
sub('checkpoint.go', '''	if err := manifestMarker.Move(base.MakeFilename(base.FileTypeManifest, manifestFileNum)); err != nil {''', '''	if dstbugs.Fix("checkpoint-manifest-durable-before-marker") {
		// Upstream 15b500fb: make the MANIFEST durable before the marker.
		if err := manifestMarker.SyncDir(); err != nil {
			return err
		}
	}
	if err := manifestMarker.Move(base.MakeFilename(base.FileTypeManifest, manifestFileNum)); err != nil {''')

# F14 (no upstream issue found): Open's error path, after the compaction
# scheduler is registered and the flush at Open has run, closes the file
# cache while a compaction that flush triggered is still running: the
# compaction then panics (a divide by zero on the closed cache's shards,
# "evicting in-use file") or the close panics ("element has outstanding
# references"). Candidate fix (ours): before releasing anything, do what
# Close does: unregister from the scheduler, mark the DB closed, cancel
# background work and wait for compactions, flushes, table stats and
# validation to finish.
sub('open.go', '''		if r := recover(); db == nil {
			// If there's an unused, recycled memtable, we need to release its memory.''', '''		if r := recover(); db == nil {
			if dstbugs.Fix("open-error-waits-for-background-work") && compactionSchedulerRegistered {
				// Stop and wait for background work as Close does, before
				// releasing what it uses.
				d.compactionScheduler.Unregister()
				compactionSchedulerRegistered = false
				d.mu.Lock()
				// Open sets these late; the table stats loader may already run.
				d.mu.tableStats.cond.L = &d.mu.Mutex
				d.mu.tableValidation.cond.L = &d.mu.Mutex
				d.closed.Store(errors.WithStack(ErrClosed))
				d.closedCh.Close()
				d.bgCtxCancel()
				for d.mu.compact.compactingCount > 0 || d.mu.compact.downloadingCount > 0 || d.mu.compact.flushing {
					d.mu.compact.cond.Wait()
				}
				for d.mu.tableStats.loading {
					d.mu.tableStats.cond.Wait()
				}
				for d.mu.tableValidation.validating {
					d.mu.tableValidation.cond.Wait()
				}
				d.mu.Unlock()
			}
			// If there's an unused, recycled memtable, we need to release its memory.''')

# F15 (no upstream issue found; excise.go the same on master): an excise
# that splits a table reads it to find the tight bounds of each side, and
# takes a nil from the point iterator's SeekLT (SeekGE) as "no point keys
# on this side" without checking its error. A read error (EIO) then drops
# that side of the table from the LSM: its keys are gone, silently.
# Candidate fix (ours): check the iterator's error after a nil seek.
sub('excise.go', '''		if kv := iters.Point().SeekLT(exciseSpanStart, base.SeekLTFlagsNone); kv != nil {
			leftTable.ExtendPointKeyBounds(cmp, originalTable.PointKeyBounds.Smallest(), kv.K.Clone())
		}''', '''		if kv := iters.Point().SeekLT(exciseSpanStart, base.SeekLTFlagsNone); kv != nil {
			leftTable.ExtendPointKeyBounds(cmp, originalTable.PointKeyBounds.Smallest(), kv.K.Clone())
		} else if dstbugs.Fix("excise-bounds-check-iter-error") && iters.Point().Error() != nil {
			return iters.Point().Error()
		}''')
sub('excise.go', '''			rightTable.ExtendPointKeyBounds(cmp, kv.K.Clone(), originalTable.PointKeyBounds.Largest())
		}''', '''			rightTable.ExtendPointKeyBounds(cmp, kv.K.Clone(), originalTable.PointKeyBounds.Largest())
		} else if dstbugs.Fix("excise-bounds-check-iter-error") && iters.Point().Error() != nil {
			return iters.Point().Error()
		}''')

# F16 (fixed upstream after the base by 4e40d1dc, a benchmark item, which
# ported here behind a switch): Checkpoint returns from a failed Move of
# the format-version marker, or of the MANIFEST marker, without closing the
# marker, leaking its directory handle on the checkpoint's directory.
sub('checkpoint.go', '''		ckErr = versionMarker.Move(formatVers.String())
		if ckErr != nil {
			return ckErr
		}''', '''		ckErr = versionMarker.Move(formatVers.String())
		if ckErr != nil {
			if dstbugs.Fix("checkpoint-close-markers-on-error") {
				_ = versionMarker.Close() // upstream 4e40d1dc
			}
			return ckErr
		}''')
sub('checkpoint.go', '''	if err := manifestMarker.Move(base.MakeFilename(base.FileTypeManifest, manifestFileNum)); err != nil {
		return err
	}''', '''	if err := manifestMarker.Move(base.MakeFilename(base.FileTypeManifest, manifestFileNum)); err != nil {
		if dstbugs.Fix("checkpoint-close-markers-on-error") {
			_ = manifestMarker.Close() // upstream 4e40d1dc
		}
		return err
	}''')

# F17 (no upstream issue found; Move is the same on master): Marker.Move
# creates the new marker, removes the old one, and syncs the directory
# once, after both. A crash before that sync that keeps the removal but
# not the creation (unordered directory changes) leaves no marker at all:
# for the MANIFEST marker, no database. Candidate fix (ours): sync the
# directory after creating the new marker, before removing the old one.
# F17's second path: RemoveObsolete removes the markers LocateMarker found
# obsolete with no directory sync first, though the current one may be a
# killed Move's creation, still unsynced. Same fix: sync the directory
# before removing.
sub('vfs/atomicfs/marker.go', '''func (a *Marker) RemoveObsolete() error {
	for i, filename := range a.obsoleteFiles {''', '''func (a *Marker) RemoveObsolete() error {
	if dstbugs.Fix("marker-durable-before-removing-old") && len(a.obsoleteFiles) > 0 {
		// The current marker is durable before an older one can go.
		if err := a.dirFD.Sync(); err != nil {
			panic(errors.WithStack(err))
		}
	}
	for i, filename := range a.obsoleteFiles {''')
sub('vfs/atomicfs/marker.go', '''	if err := f.Close(); err != nil {
		return err
	}

	// Remove the now defunct file.''', '''	if err := f.Close(); err != nil {
		return err
	}
	if dstbugs.Fix("marker-durable-before-removing-old") && oldFilename != "" {
		// The new marker is durable before the old one can go.
		if err := a.dirFD.Sync(); err != nil {
			// Fsync errors are unrecoverable (as below).
			panic(errors.WithStack(err))
		}
	}

	// Remove the now defunct file.''')

imports('vfs/atomicfs/marker.go', DB_)
# F18 (no upstream issue found; the same on master): WaitForFileOnlySnapshot
# checks its context only between waits on compact.cond. With dur 0 (no
# delayed flush) and the snapshot needing the mutable memtable flushed, it
# only forces a flush of that memtable, which maybeScheduleFlush ignores
# (it flushes immutable ones): on an idle DB it then waits forever, past
# its context's deadline. Candidate fix (ours): wake the wait when the
# context is done.
sub('snapshot.go', '''func (es *EventuallyFileOnlySnapshot) waitForFlush(ctx context.Context, dur time.Duration) error {
	es.db.mu.Lock()''', '''func (es *EventuallyFileOnlySnapshot) waitForFlush(ctx context.Context, dur time.Duration) error {
	if dstbugs.Fix("efos-wait-honors-context") {
		stop := dst.AfterDone(ctx, func() {
			es.db.mu.Lock()
			es.db.mu.compact.cond.Broadcast()
			es.db.mu.Unlock()
		})
		defer stop()
	}
	es.db.mu.Lock()''')
imports('snapshot.go', DST, DB_)

# F19 (no upstream issue found; the same on master): Checkpoint copies the
# WALs into the checkpoint and comments out the OPTIONS' [WAL Failover]
# section for that reason, but keeps wal_dir. Open then refuses the
# checkpoint ("directory ... may contain relevant WALs but is not in
# WALRecoveryDirs") unless given the original WAL directory as a recovery
# dir, which would replay the live DB's later WALs into it, or
# Unsafe.AllowMissingWALDirs. Candidate fix (ours): comment out wal_dir too.
sub('checkpoint.go', '''		visitKeyValue: func(startOff, endOff int, section, key, value string) error {
			if section == "WAL Failover" {
				buf.WriteString("# ")
			}''', '''		visitKeyValue: func(startOff, endOff int, section, key, value string) error {
			if section == "WAL Failover" {
				buf.WriteString("# ")
			} else if dstbugs.Fix("checkpoint-drops-wal-dir") && section == "Options" && key == "wal_dir" {
				buf.WriteString("# ")
			}''')

# F20 (no upstream issue found; the same on master): the failover WAL
# manager's init returns on a failed write of the secondary's
# failover_source file without closing it, on a failed OpenDir of the
# secondary without closing the primary's handle, and on a failed Stat of an
# initial WAL with its monitor and prober goroutines running and both
# directories open (the standalone manager closes there): a failed Open
# leaks them, and a process retrying Open leaks a set per attempt (the
# prober ticks forever). Candidate fix (ours): close them on those paths.
sub('wal/failover_manager.go', '''		o.Primary.Dirname,
		dstworld.Or(wm.opts.World).Now(),
	)); err != nil {
		return errors.Newf("failed to write metadata to WAL secondary dir: %v", err)''', '''		o.Primary.Dirname,
		dstworld.Or(wm.opts.World).Now(),
	)); err != nil {
		if dstbugs.Fix("failover-init-closes-on-error") {
			_ = f.Close()
		}
		return errors.Newf("failed to write metadata to WAL secondary dir: %v", err)''')
sub('wal/failover_manager.go', '''		f, err := dir.FS.OpenDir(dir.Dirname)
		if err != nil {
			return err
		}''', '''		f, err := dir.FS.OpenDir(dir.Dirname)
		if err != nil {
			if dstbugs.Fix("failover-init-closes-on-error") {
				for j := range i {
					_ = dirs[j].File.Close()
				}
			}
			return err
		}''')
sub('wal/failover_manager.go', '''		wm.initialObsolete, err = appendDeletableLogs(wm.initialObsolete, ll)
		if err != nil {
			return err
		}''', '''		wm.initialObsolete, err = appendDeletableLogs(wm.initialObsolete, ll)
		if err != nil {
			if dstbugs.Fix("failover-init-closes-on-error") {
				// The monitor and prober run, and the dirs are open: stop
				// and close them, as the standalone manager does here.
				_ = wm.Close()
			}
			return err
		}''')
imports('wal/failover_manager.go', DB_)

# F21 (no upstream issue found; the same on master): a failover WAL whose
# writer fails and can't switch stays failed: commits block forever, with no
# error, even after the disks work again. Two ways in: (1) the monitor
# doesn't consider a switch while on the primary once the secondary has
# failed twice for the current writer (a misconfigured secondary); (2) a
# logical WAL switches at most maxPhysicalLogs (10) times, and an error
# forces a switch at every sample, so failures on both disks use them up in
# a few samples. A writer with an error never writes again. The standalone
# WAL fail-stops on a write error. Candidate fix (ours): fail-stop the same
# way when the writer has an error and doesn't switch, or its switch fails.
sub('wal/failover_manager.go', '''	FailoverOptions
	stopper *stopper
}''', '''	FailoverOptions
	stopper *stopper
	logger  base.Logger // for F21's fail-stop (nil: none)
}''')
sub('wal/failover_manager.go', '''	fmOpts := failoverMonitorOptions{
		dirs:            dirs,
		FailoverOptions: o.FailoverOptions,
		stopper:         stopper,
	}''', '''	fmOpts := failoverMonitorOptions{
		dirs:            dirs,
		FailoverOptions: o.FailoverOptions,
		stopper:         stopper,
		logger:          o.Logger,
	}''')
sub('wal/failover_manager.go', '''				if switchDir {
					lastWriter.numSwitches++''', '''				if dstbugs.Fix("failover-fail-stops-when-stuck") && !switchDir && writerErr != nil && m.opts.logger != nil {
					// A writer with an error never writes again, and there
					// is no switch: fail-stop, as the standalone WAL does on a
					// write error, rather than block every commit forever.
					m.opts.logger.Fatalf("pebble: WAL %s failed and failover won't switch: %v", m.opts.dirs[dirIndex].Dirname, writerErr)
				}
				if switchDir {
					lastWriter.numSwitches++''')
sub('wal/failover_manager.go', '''					if m.mu.writer != nil {
						_ = m.mu.writer.switchToNewDir(dir)
					}
					m.mu.Unlock()''', '''					if m.mu.writer != nil {
						if !dstbugs.Fix("failover-fail-stops-when-stuck") {
							_ = m.mu.writer.switchToNewDir(dir)
						} else if err := m.mu.writer.switchToNewDir(dir); err != nil && writerErr != nil && m.opts.logger != nil {
							m.mu.Unlock()
							m.opts.logger.Fatalf("pebble: WAL %s failed and failover can't switch: %v (%v)", m.opts.dirs[1-dirIndex].Dirname, writerErr, err)
							continue
						}
					}
					m.mu.Unlock()''')

# C1/C2 recovery-skips-wal-secondary: recovery reads the WALs of the primary
# and the recovery dirs but not the failover secondary: what failover wrote
# there is lost (or leaves a gap) after a crash.
sub('open.go', '''	dirs := []wal.Dir{d.WALPrimary}
	if d.WALSecondary.Dirname != "" {''', '''	dirs := []wal.Dir{d.WALPrimary}
	if d.WALSecondary.Dirname != "" && !dstbugs.Bug("recovery-skips-wal-secondary") {''')

# Migration fix: in failoverManager.init the rewrite resolved time.Now's
# World as wm.opts.World, but init sets wm only at its end: wm.opts.World is
# nil there, so it read the real clock (the failover_source file's
# timestamp, whose length then varied: a nondeterministic disk usage).
# init's World is o.World.
in_func('wal/failover_manager.go', 'func (wm *failoverManager) init(', 'wm.opts.World', 'o.World')

# C16 ratchet-skips-marker: a RatchetFormatMajorVersion updates the
# in-memory version but never moves the format-version marker: after a
# restart the DB is back at the old format. (Open's own ratchet, from
# FormatMinSupported for a new DB, still writes it.)
sub('db.go', '''			vers atomic.Uint64
			// marker is the atomic marker for the format major version.''', '''			vers atomic.Uint64
			// dstSkipMarker is the ratchet-skips-marker plant: set by
			// RatchetFormatMajorVersion while it runs.
			dstSkipMarker bool
			// marker is the atomic marker for the format major version.''')
sub('format_major_version.go', '''	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ratchetFormatMajorVersionLocked(fmv)''', '''	d.mu.Lock()
	defer d.mu.Unlock()
	if dstbugs.Bug("ratchet-skips-marker") {
		d.mu.formatVers.dstSkipMarker = true
		defer func() { d.mu.formatVers.dstSkipMarker = false }()
	}
	return d.ratchetFormatMajorVersionLocked(fmv)''')
sub('format_major_version.go', '''func (d *DB) finalizeFormatVersUpgrade(formatVers FormatMajorVersion) error {
	if err := d.writeFormatVersionMarker(formatVers); err != nil {''', '''func (d *DB) finalizeFormatVersUpgrade(formatVers FormatMajorVersion) error {
	if d.mu.formatVers.dstSkipMarker {
		d.mu.formatVers.vers.Store(uint64(formatVers))
		d.opts.EventListener.FormatUpgrade(formatVers)
		return nil
	}
	if err := d.writeFormatVersionMarker(formatVers); err != nil {''')
imports('format_major_version.go', DB_)

# C4/C5 crdb-schema-drops-logical: CockroachDB's columnar key writer drops
# an MVCC timestamp's logical part: the key read back is another version
# (2.5 reads as 2.0). Planted in cockroachkvs.go, so the dstcrdb mirror
# below has it too.
sub('cockroachkvs/cockroachkvs.go', '''		kw.logicalTimes.Set(row, uint64(binary.BigEndian.Uint32(key[keyPrefixLen+8:keyPrefixLen+12])))''', '''		if !dstbugs.Bug("crdb-schema-drops-logical") {
			kw.logicalTimes.Set(row, uint64(binary.BigEndian.Uint32(key[keyPrefixLen+8:keyPrefixLen+12])))
		}''')
imports('cockroachkvs/cockroachkvs.go', DB_)

# C5 clone-drops-bounds: an iterator's Clone, asked for the same options,
# drops its bounds: the clone reads past them.
sub('iterator.go', '''	if opts.IterOptions == nil {
		opts.IterOptions = &i.opts
	}''', '''	if opts.IterOptions == nil {
		opts.IterOptions = &i.opts
	}
	if dstbugs.Bug("clone-drops-bounds") {
		o := *opts.IterOptions
		o.LowerBound, o.UpperBound = nil, nil
		opts.IterOptions = &o
	}''')
imports('iterator.go', DB_)

# C4 bloom-false-negative: the bloom filter says a key it holds is absent,
# for one hash in four: a Get or SeekPrefixGE skips a table that has it.
sub('sstable/tablefilters/bloom/bloom.go', '''func (d decoderImpl) MayContain(filter, key []byte) bool {
	return mayContain(filter, hash(key))
}''', '''func (d decoderImpl) MayContain(filter, key []byte) bool {
	if h := hash(key); dstbugs.Bug("bloom-false-negative") && h%4 == 0 {
		return false
	}
	return mayContain(filter, hash(key))
}''')
imports('sstable/tablefilters/bloom/bloom.go', DB_)

# F22 (no upstream issue found; the same on master): EventuallyFileOnly
# Snapshot.Get returns iter.Value(), which drops the error of fetching a
# separated value: with a blob file's read failing, Get returns an empty
# value and no error, as though it were the key's value. Candidate fix
# (ours): use ValueAndErr.
sub('snapshot.go', '''	if !es.db.equal(iter.Key(), key) {
		return nil, nil, firstError(iter.Close(), ErrNotFound)
	}
	return iter.Value(), iter, nil''', '''	if !es.db.equal(iter.Key(), key) {
		return nil, nil, firstError(iter.Close(), ErrNotFound)
	}
	if dstbugs.Fix("efos-get-value-error") {
		v, err := iter.ValueAndErr()
		if err != nil {
			return nil, nil, firstError(err, iter.Close())
		}
		return v, iter, nil
	}
	return iter.Value(), iter, nil''')

# C4 merge-older-wins: a forward merge of a key's operands takes each older
# operand as a newer one: the oldest wins, not the newest.
sub('iterator.go', '''		case InternalKeyKindMerge:
			// We've hit another Merge value. Merge with the existing value and
			// continue looping.
			var iterValue []byte
			iterValue, _, i.err = i.iterKV.Value(nil)
			if i.err != nil {
				return
			}
			i.err = valueMerger.MergeOlder(iterValue)''', '''		case InternalKeyKindMerge:
			// We've hit another Merge value. Merge with the existing value and
			// continue looping.
			var iterValue []byte
			iterValue, _, i.err = i.iterKV.Value(nil)
			if i.err != nil {
				return
			}
			if dstbugs.Bug("merge-older-wins") {
				i.err = valueMerger.MergeNewer(iterValue)
			} else {
				i.err = valueMerger.MergeOlder(iterValue)
			}''')
# C4 singledel-keeps-set: a compaction that finds a SingleDelete over its
# Set drops the SingleDelete but keeps the Set: the key comes back.
sub('internal/compact/iterator.go', '''		case base.InternalKeyKindSet, base.InternalKeyKindMerge:
			// This SingleDelete deletes the Set/Merge, and we can now elide the
			// SingleDel as well.''', '''		case base.InternalKeyKindSet, base.InternalKeyKindMerge:
			if dstbugs.Bug("singledel-keeps-set") {
				return false // the SingleDel is dropped; the Set is yielded next
			}
			// This SingleDelete deletes the Set/Merge, and we can now elide the
			// SingleDel as well.''')
imports('internal/compact/iterator.go', DB_)
# F23 compaction-first-checks-error: compact.Iter.First doesn't read its
# input's error when the input's First returns nil, and the interleaving
# iterator's Close drops a range-key error. So a compaction whose first
# input range-key block read fails (EIO) sees an empty input, writes no
# output, succeeds and deletes its inputs: every key in them is lost.
# Candidate fix: First reads the input's error when it returns nil, as
# iterNext does.
sub('internal/compact/iterator.go', '''		i.iterKV = i.iter.First()
		i.nextMeta = base.KVMeta{}
	}

	if i.iterKV != nil {
		i.curSnapshotIdx, i.curSnapshotSeqNum = i.cfg.Snapshots.IndexAndSeqNum(i.iterKV.SeqNum())
	}''', '''		i.iterKV = i.iter.First()
		i.nextMeta = base.KVMeta{}
	}

	if i.iterKV != nil {
		i.curSnapshotIdx, i.curSnapshotSeqNum = i.cfg.Snapshots.IndexAndSeqNum(i.iterKV.SeqNum())
	} else if dstbugs.Fix("compaction-first-checks-error") {
		if err := i.iter.Error(); err != nil {
			i.err = err
			return nil
		}
	}''')

# Range-key plants, one per operation (W1's checkRanges and readAll, C4):
# rangekey-set-older-wins: of two RangeKeySets at one suffix, the older
# wins (coalescing, on reads and in compactions).
# rangekey-unset-ignored: a RangeKeyUnset shadows nothing.
sub('internal/rangekey/coalesce.go', '''		if keys[i].Kind() == base.InternalKeyKindRangeKeyDelete {
			deleteIdx = i
			break
		}
		dst = append(dst, keys[i])''', '''		if keys[i].Kind() == base.InternalKeyKindRangeKeyDelete {
			deleteIdx = i
			break
		}
		if dstbugs.Bug("rangekey-unset-ignored") && keys[i].Kind() == base.InternalKeyKindRangeKeyUnset {
			continue
		}
		if dstbugs.Bug("rangekey-set-older-wins") && keys[i].Kind() == base.InternalKeyKindRangeKeySet {
			if j := slices.IndexFunc(dst, func(k keyspan.Key) bool {
				return k.Kind() == base.InternalKeyKindRangeKeySet && suffixCmp(k.Suffix, keys[i].Suffix) == 0
			}); j >= 0 {
				dst[j] = keys[i] // the older Set takes the newer one's place
				continue
			}
		}
		dst = append(dst, keys[i])''')
imports('internal/rangekey/coalesce.go', DB_)
# rangekey-delete-elided-early: a compaction drops a RangeKeyDelete even
# when older range keys may lie below its output (not the bottommost
# data): they come back.
sub('internal/compact/spans.go', '''		if (keys[j].Kind() == base.InternalKeyKindRangeKeyUnset || keys[j].Kind() == base.InternalKeyKindRangeKeyDelete) &&
			c.elider.ShouldElide(start, end) {''', '''		if (keys[j].Kind() == base.InternalKeyKindRangeKeyUnset || keys[j].Kind() == base.InternalKeyKindRangeKeyDelete) &&
			(c.elider.ShouldElide(start, end) || (dstbugs.Bug("rangekey-delete-elided-early") && keys[j].Kind() == base.InternalKeyKindRangeKeyDelete)) {''')
imports('internal/compact/spans.go', DB_)
# masking-ignores-threshold: every range key masks, not only those at or
# below RangeKeyMasking.Suffix.
sub('range_keys.go', '''				if m.suffixCmp(s.Keys[j].Suffix, m.parent.opts.RangeKeyMasking.Suffix) < 0 {
					continue
				}''', '''				if m.suffixCmp(s.Keys[j].Suffix, m.parent.opts.RangeKeyMasking.Suffix) < 0 && !dstbugs.Bug("masking-ignores-threshold") {
					continue
				}''')
imports('range_keys.go', DB_)

# setoptions-keeps-key-types: SetOptions' slow path keeps the old key
# types (points, ranges, or both) when it copies the new options.
sub('iterator.go', '''	// Slow path.

	// The options changed. Save the new ones to i.opts.
	if boundsEqual {''', '''	// Slow path.
	dstOldKeyTypes := i.opts.KeyTypes

	// The options changed. Save the new ones to i.opts.
	if boundsEqual {''')
sub('iterator.go', '''	// Even though this is not a positioning operation, the invalidation of the
	// iterator stack means we cannot optimize Seeks by using Next.
	i.invalidate()''', '''	if dstbugs.Bug("setoptions-keeps-key-types") {
		i.opts.KeyTypes = dstOldKeyTypes
	}
	// Even though this is not a positioning operation, the invalidation of the
	// iterator stack means we cannot optimize Seeks by using Next.
	i.invalidate()''')

# Indexed-batch plants (W1's indexedOnce, C4):
# batch-refresh-skipped: SetOptions doesn't refresh an iterator's view of
# its indexed batch: writes made since it was opened stay unseen.
sub('iterator.go', '''		nextBatchSeqNum := (base.SeqNum(len(i.batch.batch.data)) | base.SeqNumBatchBit)
		if nextBatchSeqNum != i.batch.batchSeqNum {''', '''		nextBatchSeqNum := (base.SeqNum(len(i.batch.batch.data)) | base.SeqNumBatchBit)
		if nextBatchSeqNum != i.batch.batchSeqNum && !dstbugs.Bug("batch-refresh-skipped") {''')
# batch-iter-drops-rangedels: an indexed batch's iterator leaves out the
# batch's own range deletions: keys it deleted show through.
sub('db.go', '''			var rangeDelIter keyspan.FragmentIterator
			if i.batch.rangeDelIter.Count() > 0 {''', '''			var rangeDelIter keyspan.FragmentIterator
			if i.batch.rangeDelIter.Count() > 0 && !dstbugs.Bug("batch-iter-drops-rangedels") {''')

# F24 catalog-rotates-after-write-error: a remote object catalog write
# whose sync fails has already appended its record; the provider puts the
# batch back and applies it again at its next sync, so the catalog file
# holds it twice and an invariants build can't reopen ("version edit adds
# existing object"). The file is also written on after a failed fsync.
# Candidate fix (ours): after a failed write, drop the file, so the next
# write rotates to a new one (a snapshot of the objects, then the batch).
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	return writeRecord(ve, c.mu.catalogFile, c.mu.catalogRecWriter)
}''', '''	err := writeRecord(ve, c.mu.catalogFile, c.mu.catalogRecWriter)
	if err != nil && dstbugs.Fix("catalog-rotates-after-write-error") {
		_ = c.closeCatalogFile()
	}
	return err
}''')
imports('objstorage/objstorageprovider/remoteobjcat/catalog.go', DB_)

# F25 open-writes-new-manifest: after Pebble stops itself on a failed
# MANIFEST sync, the next Open reads that MANIFEST, unsynced tail and all
# (the page cache keeps it readable; after the failed sync it will never
# be durable: fsyncgate), and serves and builds on it. logAndApply's
# comment says recovery "generates a new MANIFEST and ensures it is
# synced", but Open writes one only with its first version edit, so writes
# made durable in between can outlive the tail they depend on (seed 235: a
# replay flush's edit, and the WAL tail it made obsolete, both lost to a
# power loss after the next boot synced new writes). Candidate fix (ours):
# Open writes a new MANIFEST (a synced snapshot, and the marker) before it
# accepts writes.
sub('open.go', '''		// This isn't strictly necessary as we don't use the log number for
		// memtables being flushed, only for the next unflushed memtable.
		d.mu.mem.queue[len(d.mu.mem.queue)-1].logNum = newLogNum
	}''', '''		// This isn't strictly necessary as we don't use the log number for
		// memtables being flushed, only for the next unflushed memtable.
		d.mu.mem.queue[len(d.mu.mem.queue)-1].logNum = newLogNum

		if dstbugs.Fix("open-writes-new-manifest") && d.mu.versions.manifest == nil {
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
	}''')

# catalog-durable-before-marker (upstream 077bb4f9, after our base): the
# remote object catalog's new file must be durable before the marker that
# names it. Seeds 384 and 957 (C3, "could not open remote object catalog
# file") once every run configured remote storage: a power loss with
# unordered directory changes kept the marker and lost the file.
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''		if err := writeRecord(&ve, file, recWriter); err != nil {
			return err
		}

		// Move the marker to the new filename. Move handles syncing the data
		// directory as well.''', '''		if err := writeRecord(&ve, file, recWriter); err != nil {
			return err
		}
		if dstbugs.Fix("catalog-durable-before-marker") {
			// Upstream 077bb4f9: the catalog file is durable before the marker.
			if err := c.mu.marker.SyncDir(); err != nil {
				return err
			}
		}

		// Move the marker to the new filename. Move handles syncing the data
		// directory as well.''')

# The same upstream fix in the catalog's Checkpoint (seed 562, C6: a
# checkpoint's catalog marker named a catalog file a power loss took).
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	catalogMarker, _, err := atomicfs.LocateMarker(fs, dir, catalogMarkerName)
	if err != nil {
		return err
	}
	if err := catalogMarker.Move(c.mu.catalogFilename); err != nil {''', '''	catalogMarker, _, err := atomicfs.LocateMarker(fs, dir, catalogMarkerName)
	if err != nil {
		return err
	}
	if dstbugs.Fix("catalog-durable-before-marker") {
		// Upstream 077bb4f9: the catalog file is durable before the marker.
		if err := catalogMarker.SyncDir(); err != nil {
			return err
		}
	}
	if err := catalogMarker.Move(c.mu.catalogFilename); err != nil {''')

# External-ingest plants (W1's external ingest; C4, C7):
# external-drops-prefix: an external file's synthetic prefix isn't applied.
# external-drops-suffix: its synthetic suffix isn't applied: the file's
# bare keys show instead of the versions it was ingested as.
sub('ingest.go', '''	meta.SyntheticPrefixAndSuffix = sstable.MakeSyntheticPrefixAndSuffix(e.SyntheticPrefix, e.SyntheticSuffix)''', '''	dstPrefix, dstSuffix := e.SyntheticPrefix, e.SyntheticSuffix
	if dstbugs.Bug("external-drops-prefix") {
		dstPrefix = nil
	}
	if dstbugs.Bug("external-drops-suffix") {
		dstSuffix = nil
	}
	meta.SyntheticPrefixAndSuffix = sstable.MakeSyntheticPrefixAndSuffix(dstPrefix, dstSuffix)''')

# F26 catalog-checkpoint-keeps-numbering: the remote object catalog names
# its files by its marker's iteration (REMOTE-OBJ-CATALOG-<NextIter>) and
# removes the file it replaces. Checkpoint copied the catalog under the
# source's name, with a new marker at iteration 1: when that name was
# ...-000002, the checkpoint's first rotation wrote its new file under the
# same name and then removed it as the old one, and the checkpoint no
# longer opened (seed 23 under background-no-backoff, C6). Candidate fix
# (ours): the copy takes the name of the new marker's first iteration.
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	existingCatalogFilepath := filepath.Join(c.dirname, c.mu.catalogFilename)
	destPath := filepath.Join(dir, c.mu.catalogFilename)''', '''	existingCatalogFilepath := filepath.Join(c.dirname, c.mu.catalogFilename)
	destName := c.mu.catalogFilename
	if dstbugs.Fix("catalog-checkpoint-keeps-numbering") {
		// The checkpoint's marker is new: its first Move is iteration 1.
		destName = makeCatalogFilename(1)
	}
	destPath := filepath.Join(dir, destName)''')
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	if err := catalogMarker.Move(c.mu.catalogFilename); err != nil {
		return err
	}
	return catalogMarker.Close()''', '''	if err := catalogMarker.Move(destName); err != nil {
		return err
	}
	return catalogMarker.Close()''')

# C15 wal-ignore-sync-offset: the WAL reader never confirms a corruption
# from a later chunk's synced offset, so a corrupt record in the synced
# part of a WAL reads as a torn tail: recovery stops there silently, and
# durable writes after it are lost.
sub('record/record.go', '''				if syncedOffset > r.invalidOffset {''', '''				if syncedOffset > r.invalidOffset && !dstbugs.Bug("wal-ignore-sync-offset") {''')

# problemspans timed its expirations with crtime.NowMono passed as a
# function value, which the rewriter (it rewrites calls) missed: the real
# clock. Its time is the calling goroutine's World's (found while chasing
# seed 53's nondeterminism under recovery-skips-wal-secondary).
sub('internal/problemspans/set.go', '''	s.init(cmp, crtime.NowMono)''', '''	s.init(cmp, func() crtime.Mono { return dstworld.NowMono(nil) })''')
imports('internal/problemspans/set.go', DW)

# Package-level sync.Pools outside the migrated packages are dst.Pools: in a
# simulation Get always calls New and Put drops, so no object carries one
# seed's state into another, nor one run's into its determinism rerun
# (go-dst-kit [pools-dont-cross-seeds]). internal/manual's pools hold the
# block cache's memory.
for f in ['sstable/valblk/writer.go', 'sstable/colblk/keyspan.go', 'sstable/rowblk/rowblk_fragment_iter.go',
          'sstable/tablefilters/binaryfuse/hash_collector.go', 'sstable/tablefilters/binaryfuse/filter.go',
          'sstable/tablefilters/bloom/hash_collector.go', 'sstable/block/physical.go', 'internal/rangedel/rangedel.go',
          'internal/arenaskl/iterator.go', 'internal/compression/zstd_nocgo.go', 'internal/compression/adaptive.go']:
    src = open(f).read()
    n = len(re.findall(r'^var \w+ = sync\.Pool\{', src, re.M))
    if n != 1:
        failed.append(f"{f}: expected 1 package-level sync.Pool, found {n}")
        continue
    src = re.sub(r'^var (\w+) = sync\.Pool\{', r'var \1 = dst.Pool{', src, flags=re.M)
    if not re.search(r'\bsync\.[A-Z]', src[src.index(')', src.index('import (')):]):
        src = src.replace('\t"sync"\n', '', 1)
    open(f, 'w').write(src)
    imports(f, DST)
sub('internal/intern/intern.go', '''import "sync"

var pool = sync.Pool{''', '''import "github.com/prince776/go-dst-kit/dst"

var pool = dst.Pool{''')
sub('internal/manual/manual_nocgo.go', '''var pools [bits.UintSize]sync.Pool''', '''var pools [bits.UintSize]dst.Pool''')
sub('internal/manual/manual_nocgo.go', '''	"sync"
''', '''''')
imports('internal/manual/manual_nocgo.go', DST)

# F27 wal-corruption-scans-own-block: on an invalid chunk, the WAL reader
# confirms a corruption only from a later chunk whose synced offset passes
# the invalid one, and readAheadForCorruption starts with the next 32KB
# block: chunks later in the corrupt chunk's own block are never looked at.
# A corruption in a WAL's last block then reads as a torn tail, and the
# synced, acknowledged writes after it are lost silently (C15). Candidate
# fix (ours): first scan the rest of that block, at every offset, for an
# intact WAL sync chunk (its encoding, log number and checksum) whose
# synced offset passes the invalid one.
sub('record/record.go', '''		r.loggerForTesting.logf("Starting read ahead for corruption. Block corrupted %d.\\n", r.blockNum)
	}
''', '''		r.loggerForTesting.logf("Starting read ahead for corruption. Block corrupted %d.\\n", r.blockNum)
	}
	if dstbugs.Fix("wal-corruption-scans-own-block") && r.maxSyncedInBlock() > r.invalidOffset {
		return r.err
	}
''')
sub('record/record.go', '''// readAheadForCorruption scans ahead in the log to detect corruption.''', '''// maxSyncedInBlock returns the largest synced offset that an intact WAL
// sync chunk (its encoding, log number and checksum) records, at any offset
// in the rest of the block holding the invalid chunk (r.buf[:r.n], after
// r.invalidOffset), or 0 if there is none. Past r.invalidOffset, the invalid
// chunk was synced, so it is a corruption, not a torn tail (F27, DST.md).
func (r *Reader) maxSyncedInBlock() uint64 {
	var max uint64
	base := uint64(r.blockNum) * blockSize
	if r.blockNum < 0 || r.invalidOffset < base || r.invalidOffset >= base+uint64(r.n) {
		return 0
	}
	for p := int(r.invalidOffset-base) + 1; p+walSyncHeaderSize <= r.n; p++ {
		enc := r.buf[p+6]
		if int(enc) >= len(headerFormatMappings) || headerFormatMappings[enc].wireFormat != walSyncWireFormat {
			continue
		}
		length := int(binary.LittleEndian.Uint16(r.buf[p+4 : p+6]))
		end := p + walSyncHeaderSize + length
		if end > r.n || binary.LittleEndian.Uint32(r.buf[p+7:p+11]) != r.logNum {
			continue
		}
		if binary.LittleEndian.Uint32(r.buf[p:p+4]) != crc.New(r.buf[p+6:end]).Value() {
			continue
		}
		if so := binary.LittleEndian.Uint64(r.buf[p+11 : p+19]); so > max {
			max = so
		}
	}
	return max
}

// readAheadForCorruption scans ahead in the log to detect corruption.''')

# F29 manifest-corruption-checks-later-records: MANIFEST replay stops at
# the first invalid record, as at a clean end, even when valid records follow
# it. Each edit is synced before Pebble relies on it, so only the last record
# can be torn: an invalid record followed by a valid one is corruption, and
# replay silently drops every edit after it (synced writes lost). Candidate
# fix (ours): on an invalid record, scan the rest of the file for an intact
# chunk that starts a record (full or first, its checksum valid, within its
# block); if there is one, fail Open with a corruption error. A torn last
# record (zeros, garbage, a cut chunk, or its own later chunks) has none.
sub('recovery.go', '''	rr := record.NewReader(manifestFile, 0 /* logNum */)
	for {
		r, err := rr.Next()
		if err == io.EOF || record.IsInvalidRecord(err) {
			break
		}''', '''	rr := record.NewReader(manifestFile, 0 /* logNum */)
	for {
		dstOff := rr.Offset()
		r, err := rr.Next()
		if err == io.EOF || record.IsInvalidRecord(err) {
			if dstbugs.Fix("manifest-corruption-checks-later-records") && err != io.EOF {
				if later, ok := dstRecordAfter(opts.FS, manifestPath, dstOff); ok {
					return nil, base.CorruptionErrorf("pebble: corruption in manifest file %q: an invalid record at offset %d, and a valid one at %d after it",
						errors.Safe(manifestFilename), dstOff, later)
				}
			}
			break
		}''')
sub('recovery.go', '''		err = ve.Decode(r)
		if err != nil {
			// Break instead of returning an error if the record is corrupted
			// or invalid.
			if err == io.EOF || record.IsInvalidRecord(err) {
				break
			}''', '''		err = ve.Decode(r)
		if err != nil {
			// Break instead of returning an error if the record is corrupted
			// or invalid.
			if err == io.EOF || record.IsInvalidRecord(err) {
				if dstbugs.Fix("manifest-corruption-checks-later-records") {
					if later, ok := dstRecordAfter(opts.FS, manifestPath, dstOff); ok {
						return nil, base.CorruptionErrorf("pebble: corruption in manifest file %q: an invalid record at offset %d, and a valid one at %d after it",
							errors.Safe(manifestFilename), dstOff, later)
					}
				}
				break
			}''')
s_add = '''
// dstRecordAfter reports the offset of an intact record start in the file
// after offset off, if any: a full or first chunk (record's legacy
// encodings, as a MANIFEST is written) whose checksum is valid and which
// lies within its 32KB block (F29, DST.md).
func dstRecordAfter(fs vfs.FS, path string, off int64) (int64, bool) {
	f, err := fs.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return 0, false
	}
	const header, block = 7, 32 << 10
	for p := int(off) + 1; p+header <= len(b); p++ {
		if typ := b[p+6]; typ != 1 && typ != 2 {
			continue
		}
		end := p + header + int(binary.LittleEndian.Uint16(b[p+4:p+6]))
		if end > len(b) || p%block+header+(end-p-header) > block {
			continue
		}
		if binary.LittleEndian.Uint32(b[p:p+4]) == crc.New(b[p+6:end]).Value() {
			return int64(p), true
		}
	}
	return 0, false
}
'''
src=open('recovery.go').read()
open('recovery.go','w').write(src.rstrip('\n')+'\n'+s_add)
imports('recovery.go', 'github.com/cockroachdb/pebble/internal/crc')

# C15's judge (not a switch): when a WAL reader takes an invalid chunk for
# a torn tail, DSTOnTornTail is told the invalid chunk's offset and the
# largest synced offset an intact chunk after it records, in its own block
# or later ones. Larger than the invalid offset: the chunk was synced, so
# this was a corruption, and the reader was wrong to call it a tail.
sub('record/record.go', '''// readAheadForCorruption scans ahead in the log to detect corruption.''', '''// DSTOnTornTail, if set (by W1's C15), is told when a reader takes an
// invalid chunk for a torn tail: its log number, the invalid chunk's offset,
// and the largest synced offset an intact WAL sync chunk after it records
// (0 if none). For a simulation only: production never sets it.
var DSTOnTornTail func(logNum uint32, invalidOffset, maxSyncedAfter uint64)

// readAheadForCorruption scans ahead in the log to detect corruption.''')
sub('record/record.go', '''	if dstbugs.Fix("wal-corruption-scans-own-block") && r.maxSyncedInBlock() > r.invalidOffset {
		return r.err
	}
''', '''	if dstbugs.Fix("wal-corruption-scans-own-block") && r.maxSyncedInBlock() > r.invalidOffset {
		return r.err
	}
	var dstMaxSynced uint64
	if DSTOnTornTail != nil {
		dstMaxSynced = r.maxSyncedInBlock()
	}
''')
sub('record/record.go', '''			if r.loggerForTesting != nil {
				r.loggerForTesting.logf("\\tEncountered io.EOF; returning ErrUnexpectedEOF since no sync offset found.\\n")
			}
			return ErrUnexpectedEOF''', '''			if r.loggerForTesting != nil {
				r.loggerForTesting.logf("\\tEncountered io.EOF; returning ErrUnexpectedEOF since no sync offset found.\\n")
			}
			if DSTOnTornTail != nil {
				DSTOnTornTail(r.logNum, r.invalidOffset, dstMaxSynced)
			}
			return ErrUnexpectedEOF''')
sub('record/record.go', '''				syncedOffset := binary.LittleEndian.Uint64(r.buf[r.begin-headerSize+11 : r.begin-headerSize+19])''', '''				syncedOffset := binary.LittleEndian.Uint64(r.buf[r.begin-headerSize+11 : r.begin-headerSize+19])
				if syncedOffset > dstMaxSynced {
					dstMaxSynced = syncedOffset
				}''')

# C15's judge for MANIFESTs (not a switch): when MANIFEST replay stops at an
# invalid record, DSTOnManifestTail is told whether an intact record follows
# it (then it was a corruption, not a torn last record: F29).
sub('recovery.go', '''			if dstbugs.Fix("manifest-corruption-checks-later-records") && err != io.EOF {''', '''			if DSTOnManifestTail != nil && err != io.EOF {
				_, later := dstRecordAfter(opts.FS, manifestPath, dstOff)
				DSTOnManifestTail(later)
			}
			if dstbugs.Fix("manifest-corruption-checks-later-records") && err != io.EOF {''')
src=open('recovery.go').read()
open('recovery.go','w').write(src.rstrip('\n')+'''

// DSTOnManifestTail, if set (by W1's C15), is told when MANIFEST replay
// stops at an invalid record: whether an intact record follows it. For a
// simulation only: production never sets it.
var DSTOnManifestTail func(laterValid bool)
''')

# compaction-keeps-value-error (upstream f546ea14, #6253, after our base):
# iterNext overwrote a recorded value read error with the input's nil
# error when the input ran out, so a compaction installed the key with an
# empty value. Seed 1271 of the 3000-seed rescore (C4, "garbage value (0
# bytes)").
sub('internal/compact/iterator.go', '''	if i.iterKV == nil {
		i.err = i.iter.Error()
	}
	return i.iterKV != nil''', '''	if i.iterKV == nil {
		if !dstbugs.Fix("compaction-keeps-value-error") {
			i.err = i.iter.Error()
		} else if err := i.iter.Error(); err != nil {
			// Preserve a value-fetch error when the input is exhausted
			// without an error.
			i.err = err
		}
	}
	return i.iterKV != nil''')

# F30 compaction-elision-returns-read-error: skipDueToSingleDeleteElision
# checks i.err right after nextInStripe, before the stripe change, and
# panics on it. nextInStripe sets i.err on a read error of the compaction's
# input (returning newStripeNewKey, i.iterKV nil), so a read EIO while a
# compaction elides a SingleDelete kills the process, in every build. (The
# other panic(i.err) sites check for sameStripe first, where i.err can't be
# set.) The deferred BufferPool.Release then panics too ("in-use buffers"),
# hiding the first. Seed 1914 of the 3000-seed rescore (C10). Candidate fix
# (ours): return, leaving i.err; Next's loop ends on i.iterKV == nil and
# the compaction fails with the error.
sub('internal/compact/iterator.go', '''		stripeChange := i.nextInStripe()
		if i.err != nil {
			panic(i.err)
		}''', '''		stripeChange := i.nextInStripe()
		if i.err != nil {
			if dstbugs.Fix("compaction-elision-returns-read-error") {
				return
			}
			panic(i.err)
		}''')
sub('internal/compact/iterator.go', '''				change := i.nextInStripe()
				if i.err != nil {
					panic(i.err)
				}''', '''				change := i.nextInStripe()
				if i.err != nil {
					if dstbugs.Fix("compaction-elision-returns-read-error") {
						return
					}
					panic(i.err)
				}''')

# F31 open-error-closes-wal-writer: Manager.Close requires its writers to
# be closed, and Open's error path closes the WAL manager (maybeCleanUp)
# without closing d.mu.log.writer. The standalone manager closes its writer
# itself; the failover manager doesn't, so an Open that fails after
# creating its WAL leaks the LogWriter (its flushLoop goroutine and its
# file), one per retry. Seed 1314 of the 3000-seed rescore (C9). Candidate
# fix (ours): close the writer first (deferred after the manager's close,
# so it runs before it).
sub('open.go', '''	defer maybeCleanUp(walManager.Close)
	d.mu.log.manager = walManager
''', '''	defer maybeCleanUp(walManager.Close)
	d.mu.log.manager = walManager
	if dstbugs.Fix("open-error-closes-wal-writer") {
		defer maybeCleanUp(func() error {
			if d.mu.log.writer == nil {
				return nil
			}
			_, err := d.mu.log.writer.Close()
			d.mu.log.writer = nil
			return err
		})
	}
''')

# excise-seqnum-to-apply (upstream 47a8eb6e, after our base; a section 13
# benchmark item): ingest passed the first table's seqnum to ingestApply as
# the excise's, so the MANIFEST's ExciseBoundsRecord held the wrong one.
sub('ingest.go', '''		if args.ExciseSpan.Valid() {
			seqNum++ // the first seqNum is reserved for the excise.
		}''', '''		exciseSeqNum := seqNum + 1 // as at the base: the first table's
		if dstbugs.Fix("excise-seqnum-to-apply") {
			exciseSeqNum = seqNum
		}
		if args.ExciseSpan.Valid() {
			seqNum++ // the first seqNum is reserved for the excise.
		}''')
sub('ingest.go', '''		ve, manifestUpdateDuration, err = d.ingestApply(ctx, jobID, loadResult, mut, args.ExciseSpan, args.ExciseBoundsPolicy, seqNum, args.SkipRemoteProbe)''', '''		applySeqNum := seqNum
		if dstbugs.Fix("excise-seqnum-to-apply") && args.ExciseSpan.Valid() {
			applySeqNum = exciseSeqNum
		}
		ve, manifestUpdateDuration, err = d.ingestApply(ctx, jobID, loadResult, mut, args.ExciseSpan, args.ExciseBoundsPolicy, applySeqNum, args.SkipRemoteProbe)''')

# F32 table-stats-skips-corrupt-blob: scanBlobFileProperties sets moreRemain
# on any error reading a blob file's properties, so the initial table stats
# load never completes and collectTableStats is rescheduled at once, forever:
# a corrupt blob file keeps a goroutine spinning (no backoff, no error
# reported). Seeds 1109, 1144, 1964, 2378 of the corrupt rescore (the step
# limit). Candidate fix (ours): a corruption error is reported
# (BackgroundError) and the file skipped; other errors still retry.
for old in ('''		v, err := d.fileCache.findOrCreateBlob(ctx, f.Physical, block.InitFileReadStats{})
		if err != nil {
			// Set moreRemain so we'll try again.
			moreRemain = true
			continue
		}''', '''		blobProps, err := blobReader.ReadProperties(ctx)
		v.Unref()
		if err != nil {
			// Set moreRemain so we'll try again.
			moreRemain = true
			continue
		}'''):
	new = old.replace('''		if err != nil {
			// Set moreRemain so we'll try again.''', '''		if err != nil {
			if dstbugs.Fix("table-stats-skips-corrupt-blob") && base.IsCorruptionError(err) {
				d.opts.EventListener.BackgroundError(err)
				continue
			}
			// Set moreRemain so we'll try again.''')
	sub('table_stats.go', old, new)

# F33 blob-rewrite-reports-failure: blobFileRewriteCompaction.Execute
# returns nil even when the rewrite failed (it only passes the error to the
# BlobFileRewriteEnd event), so compact() never sees it: no BackgroundError,
# no backoff, and RecordError (a TODO: "Track problematic blob files and
# avoid re-picking the same blob file compaction") wouldn't record it anyway.
# The picker picks the same blob file again at once. A corrupt blob file
# fails every rewrite: an endless loop, each attempt creating, syncing and
# removing an output file. Seeds 504 and 2843 of the corrupt rescore (a
# hang: blob file 46 failed its checksum 46,202 times in seed 504).
# Candidate fix (ours): return the error, and, as table compactions do with
# problem spans, skip that blob file for 30s after a failure, or 5 minutes
# on a corruption.
sub('db.go', '''	problemSpans problemspans.ByLevel
''', '''	problemSpans problemspans.ByLevel
	// dstFailedBlobs (F33's fix) holds the blob files whose rewrite failed,
	// with when they may be picked again. Protected by mu.
	dstFailedBlobs map[base.BlobFileID]time.Time
''')
sub('compaction_picker.go', '''	problemSpans *problemspans.ByLevel
}
''', '''	problemSpans *problemspans.ByLevel
	// dstFailedBlobs (F33's fix): blob files not to rewrite until then.
	dstFailedBlobs map[base.BlobFileID]time.Time
}
''')
sub('compaction_picker.go', '''	candidate, ok := p.latestVersionState.blobFiles.ReplacementCandidate()
	if !ok {
		// None meet the heuristic.
		return nil
	}
''', '''	candidate, ok := p.latestVersionState.blobFiles.ReplacementCandidate()
	if !ok {
		// None meet the heuristic.
		return nil
	}
	if dstbugs.Fix("blob-rewrite-reports-failure") {
		if until, failed := env.dstFailedBlobs[candidate.FileID]; failed && p.opts.private.timeNow().Before(until) {
			return nil
		}
	}
''')
imports('compaction_picker.go', "time", DB_)
sub('compaction.go', '''	if !d.problemSpans.IsEmpty() {
		env.problemSpans = &d.problemSpans
	}
	return env''', '''	if !d.problemSpans.IsEmpty() {
		env.problemSpans = &d.problemSpans
	}
	if dstbugs.Fix("blob-rewrite-reports-failure") {
		env.dstFailedBlobs = d.dstFailedBlobs
	}
	return env''')
sub('compaction.go', '''	c.RecordError(&d.problemSpans, err)
	// TODO(peter): count consecutive compaction errors and backoff.''', '''	c.RecordError(&d.problemSpans, err)
	if dstbugs.Fix("blob-rewrite-reports-failure") {
		if bc, ok := c.(*blobFileRewriteCompaction); ok {
			expiration := 30 * time.Second
			if IsCorruptionError(err) {
				expiration = 5 * time.Minute
			}
			if d.dstFailedBlobs == nil {
				d.dstFailedBlobs = map[base.BlobFileID]time.Time{}
			}
			d.dstFailedBlobs[bc.input.FileID] = d.opts.private.timeNow().Add(expiration)
		}
	}
	// TODO(peter): count consecutive compaction errors and backoff.''')

sub('blob_rewrite.go', '''	d.opts.EventListener.BlobFileRewriteEnd(info)
	return nil
}''', '''	d.opts.EventListener.BlobFileRewriteEnd(info)
	if dstbugs.Fix("blob-rewrite-reports-failure") {
		return err
	}
	return nil
}''')

# F34 catalog-open-closes-on-error: remoteobjcat.Open locates the catalog's
# marker (which opens the data directory) and returns without closing it
# when loading the catalog file or removing obsolete markers fails; and the
# provider's open, when remoteInit fails after the catalog is attached,
# closes only the local side. A retried Open leaks a directory handle per
# failure (C13 "[db]": seeds 3025, 8874, and a guided fork of 4660 two deep,
# which plain sweeps of the same windows never hit). Candidate fix (ours):
# close what was opened on those paths.
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	if c.mu.catalogFilename != "" {
		if err := c.loadFromCatalogFile(c.mu.catalogFilename); err != nil {
			return nil, CatalogContents{}, err
		}
		if err := c.mu.marker.RemoveObsolete(); err != nil {
			return nil, CatalogContents{}, err
		}''', '''	if c.mu.catalogFilename != "" {
		if err := c.loadFromCatalogFile(c.mu.catalogFilename); err != nil {
			if dstbugs.Fix("catalog-open-closes-on-error") {
				_ = c.mu.marker.Close()
			}
			return nil, CatalogContents{}, err
		}
		if err := c.mu.marker.RemoveObsolete(); err != nil {
			if dstbugs.Fix("catalog-open-closes-on-error") {
				_ = c.mu.marker.Close()
			}
			return nil, CatalogContents{}, err
		}''')
imports('objstorage/objstorageprovider/remoteobjcat/catalog.go', DB_)
sub('objstorage/objstorageprovider/provider.go', '''	if err := p.remoteInit(); err != nil {
		_ = p.localClose()
		return nil, err
	}''', '''	if err := p.remoteInit(); err != nil {
		if dstbugs.Fix("catalog-open-closes-on-error") {
			if p.remote.cache != nil {
				_ = p.remote.cache.Close()
			}
			if p.remote.catalog != nil {
				_ = p.remote.catalog.Close()
			}
		}
		_ = p.localClose()
		return nil, err
	}''')
imports('objstorage/objstorageprovider/provider.go', DB_)

# F35 checkpoint-lists-wal-after-sync (F9's second path, under WAL
# failover): Checkpoint lists the WALs' segments at its capture. With WAL
# failover, records still queued in the failover writer at the capture can
# reach a segment created after that list (F9's sync, which pushes them out,
# is one way), so the copy, reading only the listed segments, leaves out
# batches below the visible sequence number while a later ingest (in the
# MANIFEST) stays: strict C6, seeds 724, 4152, 4508, 7291, 8589, all with
# failover. Candidate fix (ours): after F9's sync, take each captured log's
# segments from a fresh list (a log the fresh list lacks keeps its captured
# segments); the copy still stops at the visible sequence number.
sub('checkpoint.go', '''	if dstbugs.Fix("checkpoint-flush-wal-after-capture") && !d.opts.DisableWAL {
		if err := d.LogData(nil /* data */, Sync); err != nil {
			return err
		}
	}
''', '''	if dstbugs.Fix("checkpoint-flush-wal-after-capture") && !d.opts.DisableWAL {
		if err := d.LogData(nil /* data */, Sync); err != nil {
			return err
		}
		if dstbugs.Fix("checkpoint-lists-wal-after-sync") {
			fresh := d.mu.log.manager.List()
			for i := range allLogicalLogs {
				for _, f := range fresh {
					if f.Num == allLogicalLogs[i].Num {
						allLogicalLogs[i] = f
					}
				}
			}
		}
	}
''')

# F36 version-set-close-closes-marker: versionSet.close closes the MANIFEST
# file and then the manifest marker, returning at the first error, so a
# MANIFEST close that fails (EIO from close(2), which still closes the fd)
# leaves the marker's directory handle open: C13 "[ckpt-3]", seed 8120,
# on a checkpoint the harness opened and closed. Candidate fix (ours):
# close both and return the first error. The same on master.
sub('version_set.go', '''func (vs *versionSet) close() error {
	if vs.manifestFile != nil {
		if err := vs.manifestFile.Close(); err != nil {
			return err
		}
	}''', '''func (vs *versionSet) close() error {
	if dstbugs.Fix("version-set-close-closes-marker") {
		var err error
		if vs.manifestFile != nil {
			err = vs.manifestFile.Close()
		}
		if vs.manifestMarker != nil {
			err = firstError(err, vs.manifestMarker.Close())
		}
		return err
	}
	if vs.manifestFile != nil {
		if err := vs.manifestFile.Close(); err != nil {
			return err
		}
	}''')
imports('version_set.go', DB_)

# F37 catalog-keeps-file-on-marker-error: createNewCatalogFileLocked removes
# the new catalog file when its marker Move fails. Move's contract says that
# after an error the marker may name the new value: a Move whose new marker
# file was created and then failed (a Close EIO, say) leaves that marker in
# place, and the next Open locates it and can't find the catalog it names.
# C3 "could not open remote object catalog file ... does not exist" (a
# guided fork of 4772). Candidate fix (ours): when Move fails, close the
# new file but keep it; an unnamed one is only an obsolete file.
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	recWriter := record.NewWriter(file)
	err = func() error {''', '''	recWriter := record.NewWriter(file)
	dstMoveFailed := false
	err = func() error {''')
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''		if err := c.mu.marker.Move(filename); err != nil {
			return errors.Wrap(err, "moving marker")
		}''', '''		if err := c.mu.marker.Move(filename); err != nil {
			dstMoveFailed = true
			return errors.Wrap(err, "moving marker")
		}''')
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	if err != nil {
		_ = recWriter.Close()
		_ = file.Close()
		_ = c.fs.Remove(filepath)
		return err
	}''', '''	if err != nil {
		_ = recWriter.Close()
		_ = file.Close()
		if !(dstMoveFailed && dstbugs.Fix("catalog-keeps-file-on-marker-error")) {
			_ = c.fs.Remove(filepath)
		}
		return err
	}''')

# catalog-checkpoint-closes-marker: the catalog's Checkpoint returns from a
# failed Move of the checkpoint's catalog marker without closing it, leaking
# its handle on the checkpoint directory (C13 "[ckpt-9]", a guided fork of
# 4660: the marker file's Close failed with EIO). That half is upstream
# 4e40d1dc's catalog.go fix (F16 is its checkpoint.go half), backported
# here. Master still returns without closing on a failed SyncDir before the
# Move (077bb4f9's sync); closing there too is ours.
sub('objstorage/objstorageprovider/remoteobjcat/catalog.go', '''	if dstbugs.Fix("catalog-durable-before-marker") {
		// Upstream 077bb4f9: the catalog file is durable before the marker.
		if err := catalogMarker.SyncDir(); err != nil {
			return err
		}
	}
	if err := catalogMarker.Move(destName); err != nil {
		return err
	}''', '''	if dstbugs.Fix("catalog-durable-before-marker") {
		// Upstream 077bb4f9: the catalog file is durable before the marker.
		if err := catalogMarker.SyncDir(); err != nil {
			if dstbugs.Fix("catalog-checkpoint-closes-marker") {
				_ = catalogMarker.Close()
			}
			return err
		}
	}
	if err := catalogMarker.Move(destName); err != nil {
		if dstbugs.Fix("catalog-checkpoint-closes-marker") {
			_ = catalogMarker.Close()
		}
		return err
	}''')

# W1's cockroachkvs keys (w1cfg.crdbKeys): package pebble's tests can't
# import cockroachkvs (its blockproperties.go imports pebble), so its
# comparer and key schema (cockroachkvs.go alone, which doesn't) are
# mirrored into internal/dstcrdb, regenerated here from the source.
os.makedirs('internal/dstcrdb', exist_ok=True)
src = open('cockroachkvs/cockroachkvs.go').read()
assert src.count('\npackage cockroachkvs\n') == 1
src = src.replace('\npackage cockroachkvs\n', """
// Package dstcrdb is a generated mirror of cockroachkvs/cockroachkvs.go
// (.dstmigrate/manual.py), for W1 in package pebble, which can't import
// cockroachkvs. Don't edit it: edit the source and regenerate.
package dstcrdb
""", 1)
open('internal/dstcrdb/cockroachkvs.go', 'w').write(src)

if failed:
    sys.exit("manual.py:\n  " + "\n  ".join(failed))
