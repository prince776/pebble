#!/bin/sh
# Re-run the Pebble migration from the base commit (4b082f41): dstmigrate,
# then the hand edits in manual.py.
# Usage: .dstmigrate/run.sh  (from the repo root)
set -e
if [ -z "$DSTMIGRATE" ]; then
	DSTMIGRATE=$(mktemp -d)/dstmigrate
	(cd ../go-dst-kit-pebble/dstlint && GOTOOLCHAIN=go1.25.0 go build -o "$DSTMIGRATE" ./cmd/dstmigrate)
fi
BASE=4b082f41
PKGS=". ./record ./wal ./internal/cache ./internal/genericcache ./internal/deletepacer ./objstorage/objstorageprovider ./objstorage/objstorageprovider/remoteobjcat ./sstable ./sstable/blob ./internal/manifest ./internal/ackseq ./internal/inflight ./internal/problemspans ./internal/metricsutil"
WORLDS='DB=$.opts.World,EventuallyFileOnlySnapshot=$.db.opts.World,ConcurrencyLimitScheduler=dstworld.Or($.world),LogWriter=dstworld.Or($.world),failoverMonitor=dstworld.Or($.opts.stopper.world),dirProber=dstworld.Or($.world),failoverManager=dstworld.Or($.opts.World),shard=dstworld.Or($.world),readEntry=dstworld.Or($.readShard.shard.world),DeletePacer=dstworld.Or($.world),Window=dstworld.Or($.world),Tracker=dstworld.Or($.world),writeQueue=dstworld.Or($.world),stopper=dstworld.Or($.world),FileWriter=dstworld.Or($.world)'
CR=github.com/cockroachdb/crlib/crtime
DW=github.com/cockroachdb/pebble/internal/dstworld
MAPS="$CR.NowMono=$DW.NowMono,($CR.Mono).Elapsed=$DW.MonoElapsed,($CR.Mono).ToUTC=$DW.MonoToUTC"
# Files written for the simulation (dst_*.go, in any package) name things
# the base lacks, so they would stop dstmigrate type-checking: set them
# aside, keeping their paths, and put them back however the run ends.
rm -f dst_recv.go
ASIDE=.dstmigrate/aside
mkdir -p $ASIDE
find . -path ./.dstmigrate -prune -o -name 'dst_*.go' -print | while read -r f; do
	mkdir -p "$ASIDE/$(dirname "$f")" && mv "$f" "$ASIDE/$f"
done
restore() { (cd $ASIDE && find . -name 'dst_*.go' -print) | while read -r f; do mv "$ASIDE/$f" "$f"; done; }
trap restore EXIT
git checkout -q $BASE -- $(git ls-tree -r --name-only $BASE | grep '\.go$')
GOTOOLCHAIN=go1.25.0 "$DSTMIGRATE" -tests -test-world 'github.com/prince776/go-dst-kit/realworld.Default()' -real-fs '*' -world "$WORLDS" -map "$MAPS" $PKGS 2>&1 | grep -v '^rewrote' || true
python3 .dstmigrate/manual.py
restore
gofmt -w $(git diff --name-only $BASE -- '*.go') dst_recv.go
git reset -q
