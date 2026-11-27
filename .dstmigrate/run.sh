#!/bin/sh
# Re-run the Pebble migration from the base commit (4b082f41): dstmigrate,
# then the hand edits in manual.py. Files written for the simulation
# (dst_*.go in the root package) are set aside meanwhile.
# Usage: .dstmigrate/run.sh  (from the repo root)
set -e
if [ -z "$DSTMIGRATE" ]; then
	DSTMIGRATE=$(mktemp -d)/dstmigrate
	(cd ../go-dst-kit-pebble/dstlint && GOTOOLCHAIN=go1.25.0 go build -o "$DSTMIGRATE" ./cmd/dstmigrate)
fi
BASE=4b082f41
PKGS=". ./record ./wal ./internal/cache ./internal/genericcache ./internal/deletepacer ./objstorage/objstorageprovider ./sstable ./internal/manifest ./internal/ackseq ./internal/inflight ./internal/problemspans ./internal/metricsutil"
WORLDS='DB=$.opts.World,EventuallyFileOnlySnapshot=$.db.opts.World,ConcurrencyLimitScheduler=dstworld.Or($.world),LogWriter=dstworld.Or($.world),failoverMonitor=dstworld.Or($.opts.stopper.world),dirProber=dstworld.Or($.world),failoverManager=dstworld.Or($.opts.World),shard=dstworld.Or($.world),readEntry=dstworld.Or($.readShard.shard.world),DeletePacer=dstworld.Or($.world),Window=dstworld.Or($.world),Tracker=dstworld.Or($.world),writeQueue=dstworld.Or($.world),stopper=dstworld.Or($.world)'
CR=github.com/cockroachdb/crlib/crtime
DW=github.com/cockroachdb/pebble/internal/dstworld
MAPS="$CR.NowMono=$DW.NowMono,($CR.Mono).Elapsed=$DW.MonoElapsed,($CR.Mono).ToUTC=$DW.MonoToUTC"
mkdir -p .dstmigrate/aside
for f in dst_*.go; do case $f in dst_recv.go) rm -f $f;; *) [ -f "$f" ] && mv "$f" .dstmigrate/aside/;; esac; done
git checkout -q $BASE -- $(git ls-tree -r --name-only $BASE | grep '\.go$')
GOTOOLCHAIN=go1.25.0 "$DSTMIGRATE" -tests -test-world 'dstworld.Real()' -real-fs '*' -world "$WORLDS" -map "$MAPS" $PKGS 2>&1 | grep -v '^rewrote' || true
python3 .dstmigrate/manual.py
mv .dstmigrate/aside/*.go . 2>/dev/null || true
gofmt -w $(git diff --name-only $BASE -- '*.go') dst_recv.go
git reset -q
