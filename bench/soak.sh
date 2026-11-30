#!/usr/bin/env bash
# Soak test (M8.5): constant RATE through the LB for SOAK_DURATION on the
# pinned M8 setup, to decide whether the LB's memory growth seen in M8 is a
# leak. Fresh containers. Every SAMPLE_EVERY s the LB's /metrics is saved
# (goroutines, heap in use, open fds, RSS, plus context series); heap and
# goroutine profiles are taken HEAP_START_AT s into the load and
# HEAP_END_BEFORE s before its end, and diffed. bench/soakstat prints the
# series, latency per bin, the slopes per half and the verdict (its package
# comment has the rule).
#
# Setup, as bench/load.sh: vegeta in a container on the compose network
# (target lb:8080), docker-compose.load.yml cpusets, LB GOMAXPROCS must equal
# its cpuset size, same 10,000 X-Session-Id keys.
#
# Usage: bench/soak.sh   (or: make soak-test)
# Env:   RATE SOAK_DURATION SAMPLE_EVERY HEAP_START_AT HEAP_END_BEFORE KEYS
#        LB_CONFIG VEGETA_CPUSET LB_CPUSET BACKEND_CPUSET PROM_CPUSET VEGETA_VERSION
set -euo pipefail
cd "$(dirname "$0")/.."

RATE=${RATE:-5000}
SOAK_DURATION=${SOAK_DURATION:-1800}
SAMPLE_EVERY=${SAMPLE_EVERY:-30}
HEAP_START_AT=${HEAP_START_AT:-60}
HEAP_END_BEFORE=${HEAP_END_BEFORE:-10}
KEYS=${KEYS:-10000}
export VEGETA_CPUSET=${VEGETA_CPUSET:-0-2}
export LB_CPUSET=${LB_CPUSET:-3-5}
export BACKEND_CPUSET=${BACKEND_CPUSET:-6-8}
export PROM_CPUSET=${PROM_CPUSET:-9}
export VEGETA_VERSION=${VEGETA_VERSION:-v12.12.0} # pinned; never in go.mod
export LB_CONFIG=${LB_CONFIG:-lb.yaml}
export LB_CONFIG_DIR=./lb
export LB_GOGC=100
METRICS_URL=${METRICS_URL:-http://127.0.0.1:9100/metrics}
STATUS_URL=${STATUS_URL:-http://127.0.0.1:9100/debug/backends}
PPROF_URL=${PPROF_URL:-http://127.0.0.1:9100/debug/pprof}
COMPOSE=(docker compose -f deploy/docker/docker-compose.yml -f deploy/docker/docker-compose.load.yml)
VEGETA_CTR=lb-vegeta-soak
NBACKENDS=5

if [ "$HEAP_START_AT" -ge $((SOAK_DURATION - HEAP_END_BEFORE)) ]; then
	echo "HEAP_START_AT ($HEAP_START_AT) must be before SOAK_DURATION - HEAP_END_BEFORE" >&2
	exit 2
fi

now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
sleep_until() {
	local d
	d=$(awk -v t="$1" -v n="$(now)" 'BEGIN { d = t - n; if (d > 0) printf "%.3f", d; else print 0 }')
	[ "$d" != 0 ] && sleep "$d"
	return 0
}
add() { awk -v a="$1" -v b="$2" 'BEGIN { printf "%.3f", a + b }'; }
cpuset_size() {
	echo "$1" | awk -F, '{ n = 0; for (i = 1; i <= NF; i++) { split($i, r, "-"); n += (r[2] == "" ? 1 : r[2] - r[1] + 1) } print n }'
}

TS=$(date -u +%Y%m%dT%H%M%SZ)
OUT=bench/out/soak-$TS
COUT=/out/soak-$TS
mkdir -p "$OUT/metrics" "$OUT/pprof"
BIN=$(mktemp -d)
cleanup() {
	local p
	for p in $(jobs -p); do kill "$p" 2>/dev/null || true; done
	docker rm -f "$VEGETA_CTR" >/dev/null 2>&1 || true
	rm -rf "$BIN"
}
trap cleanup EXIT

# About 230 bytes per request in vegeta's attack.bin (M8); want 2x free.
need=$((RATE * SOAK_DURATION * 230 * 2 / 1024))
free=$(df -k "$OUT" | awk 'NR == 2 { print $4 }')
if [ "$free" -lt "$need" ]; then
	echo "need ~$((need / 1024)) MiB free for attack.bin (x2), have $((free / 1024)) MiB" >&2
	exit 2
fi

echo "==> building soakstat and the vegeta $VEGETA_VERSION image"
go build -o "$BIN/soakstat" ./bench/soakstat
"${COMPOSE[@]}" --profile load build vegeta

echo "==> fresh compose environment, pinned (vegeta $VEGETA_CPUSET, lb $LB_CPUSET, backends $BACKEND_CPUSET, prometheus $PROM_CPUSET), LB_CONFIG=$LB_CONFIG"
docker rm -f "$VEGETA_CTR" >/dev/null 2>&1 || true
"${COMPOSE[@]}" down --remove-orphans
"${COMPOSE[@]}" up -d --build --wait

deadline=$((SECONDS + 60))
until [ "$(curl -fsS "$STATUS_URL" 2>/dev/null | grep -o '"state":"UP"' | wc -l | tr -d ' ')" = "$NBACKENDS" ]; do
	if [ "$SECONDS" -ge "$deadline" ]; then
		echo "timed out waiting for $NBACKENDS backends UP" >&2
		exit 1
	fi
	sleep 0.2
done
banner=$("${COMPOSE[@]}" logs --no-log-prefix lb | grep 'lb listening' | tail -1)
got=$(echo "$banner" | sed -n 's/.*gomaxprocs=\([0-9]*\).*/\1/p')
if [ "$got" != "$(cpuset_size "$LB_CPUSET")" ]; then
	echo "LB gomaxprocs=$got, want $(cpuset_size "$LB_CPUSET"): '$banner'" >&2
	exit 1
fi
case "$banner" in *"pprof=true"*) ;; *)
	echo "the soak needs pprof: true in deploy/docker/lb/$LB_CONFIG: '$banner'" >&2
	exit 1
	;;
esac

"${COMPOSE[@]}" --profile load run -d --name "$VEGETA_CTR" --entrypoint sleep vegeta 2147483647 >/dev/null
awk -v n="$KEYS" 'BEGIN { for (i = 0; i < n; i++) printf "GET http://lb:8080/\nX-Session-Id: k%05d\n\n", i }' >"$OUT/targets.txt"

{
	echo "date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "commit=$(git rev-parse HEAD) dirty=$([ -n "$(git status --porcelain)" ] && echo yes || echo no)"
	echo "rate=$RATE soak_duration=${SOAK_DURATION}s sample_every=${SAMPLE_EVERY}s heap_profiles_at=${HEAP_START_AT}s,$((SOAK_DURATION - HEAP_END_BEFORE))s keys=$KEYS lb_config=$LB_CONFIG"
	echo "cpusets: vegeta=$VEGETA_CPUSET lb=$LB_CPUSET backends=$BACKEND_CPUSET prometheus=$PROM_CPUSET (Docker VM vCPUs)"
	echo "lb_banner=$banner"
	echo "machine=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m) hw.ncpu=$(sysctl -n hw.ncpu 2>/dev/null || nproc)"
	echo "os=$(sw_vers -productName 2>/dev/null) $(sw_vers -productVersion 2>/dev/null)"
	echo "docker=$(docker --version) vm_ncpu=$(docker info --format '{{.NCPU}}')"
	echo "go=$(go version) vegeta=$VEGETA_VERSION"
} | tee "$OUT/env.txt"

# Profiles: heap with gc=1 (in-use after a GC) and goroutines, both as raw
# protobuf (diffable) and goroutines also as text.
profile() { # profile NAME
	curl -fsS "$PPROF_URL/heap?gc=1" >"$OUT/pprof/heap-$1.pb.gz"
	curl -fsS "$PPROF_URL/goroutine" >"$OUT/pprof/goroutine-$1.pb.gz"
	curl -fsS "$PPROF_URL/goroutine?debug=1" >"$OUT/pprof/goroutine-$1.txt"
}

echo
echo "==> soak: $RATE rps for ${SOAK_DURATION}s"
(while :; do
	s=$(docker stats --no-stream --format '{{json .}}' 2>/dev/null || true)
	t=$(now)
	[ -n "$s" ] && printf '%s\n' "$s" | sed "s/^/$t /"
	sleep "$SAMPLE_EVERY"
done) >"$OUT/stats.txt" &

t0=$(now)
docker exec "$VEGETA_CTR" vegeta attack -targets="$COUT/targets.txt" -rate="$RATE" \
	-duration="${SOAK_DURATION}s" -timeout=10s -max-body=0 -output="$COUT/attack.bin" &
vpid=$!
(sleep_until "$(add "$t0" "$HEAP_START_AT")" && profile start) &
ppid1=$!
(sleep_until "$(add "$t0" "$((SOAK_DURATION - HEAP_END_BEFORE))")" && profile end) &
ppid2=$!

# Samples at 0, SAMPLE_EVERY, ... below SOAK_DURATION, plus one 1 s before
# the end, so every sample is under load.
k=0
: >"$OUT/samples.tsv"
for rel in $(awk -v d="$SOAK_DURATION" -v e="$SAMPLE_EVERY" 'BEGIN { for (t = 0; t < d - 1; t += e) print t; print d - 1 }'); do
	sleep_until "$(add "$t0" "$rel")"
	ts=$(now)
	f=$(printf 'metrics/%04d.txt' "$k")
	curl -fsS "$METRICS_URL" >"$OUT/$f"
	printf '%d\t%s\t%s\t%s\n' "$k" "$ts" "$(awk -v a="$ts" -v b="$t0" 'BEGIN { printf "%.3f", a - b }')" "$f" >>"$OUT/samples.tsv"
	k=$((k + 1))
	if [ $((k % 10)) = 0 ]; then
		echo "  t=${rel}s: $(awk '$1 == "go_goroutines" || $1 == "go_memstats_heap_inuse_bytes" || $1 == "process_resident_memory_bytes" || $1 == "process_open_fds" { printf "%s=%s ", $1, $2 }' "$OUT/$f")"
	fi
done
wait "$ppid1" "$ppid2"
wait "$vpid"
curl -fsS "$METRICS_URL" >"$OUT/metrics-after.txt"
"${COMPOSE[@]}" logs --no-log-prefix --timestamps lb >"$OUT/lb.log" 2>&1 || true

echo "==> heap and goroutine diffs (end - start)"
for idx in inuse_space inuse_objects; do
	go tool pprof -top -nodecount=40 -sample_index="$idx" -diff_base="$OUT/pprof/heap-start.pb.gz" "$OUT/pprof/heap-end.pb.gz" >"$OUT/pprof/heap-diff-$idx.txt" 2>&1
	go tool pprof -top -nodecount=40 -sample_index="$idx" "$OUT/pprof/heap-end.pb.gz" >"$OUT/pprof/heap-end-$idx.txt" 2>&1
done
go tool pprof -top -nodecount=40 -diff_base="$OUT/pprof/goroutine-start.pb.gz" "$OUT/pprof/goroutine-end.pb.gz" >"$OUT/pprof/goroutine-diff.txt" 2>&1
head -20 "$OUT/pprof/heap-diff-inuse_space.txt"
head -15 "$OUT/pprof/goroutine-diff.txt"

echo
echo "==> analysis (raw output in $OUT)"
t0ns=$(awk -v t="$t0" 'BEGIN { printf "%d", t * 1e9 }')
docker exec "$VEGETA_CTR" sh -c "vegeta report <$COUT/attack.bin" | tee "$OUT/vegeta-report.txt"
docker exec "$VEGETA_CTR" sh -c "vegeta encode --to csv <$COUT/attack.bin" |
	"$BIN/soakstat" -dir "$OUT" -rate "$RATE" -duration "$SOAK_DURATION" -bin "$SAMPLE_EVERY" -t0 "$t0ns" | tee "$OUT/verdict.txt"
