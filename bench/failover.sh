#!/usr/bin/env bash
# Failover test (SPEC.md M4): steady load through the LB, `docker kill` one
# backend, measure from the kill to the last failed request using vegeta's
# per-request results, and check session stickiness. Repeats RUNS times,
# killing backend1..backend5 in turn, then prints median and max downtime and
# detection time (kill → /debug/backends shows the backend DOWN).
#
# Usage: bench/failover.sh             (or: make failover-test)
#        RETRY=off bench/failover.sh   negative control: same procedure with the LB
#                                      on deploy/docker/lb/lb.retry-off.yaml (retry
#                                      disabled). It must report failures; zero
#                                      means the measurement is broken.
# Env:   RETRY RUNS RATE DURATION KILL_AFTER KEYS MAX_DOWNTIME POLL_INTERVAL VEGETA_VERSION
#
# M8.5: one backend of 5 down leaves 4 of 5 routable, above the 50% panic
# threshold, so the LB must never enter panic mode during the series:
# lb_panic_entries_total must not change. Checked in both modes.
set -euo pipefail
cd "$(dirname "$0")/.."

RETRY=${RETRY:-on}         # on | off (negative control)
RUNS=${RUNS:-10}
RATE=${RATE:-500}           # requests per second
DURATION=${DURATION:-12}    # seconds of load per run
KILL_AFTER=${KILL_AFTER:-4} # seconds of load before the kill
KEYS=${KEYS:-100}           # fixed session keys s000..s(KEYS-1)
MAX_DOWNTIME=${MAX_DOWNTIME:-3s}
POLL_INTERVAL=${POLL_INTERVAL:-10ms} # /debug/backends poll interval for detection time
VEGETA_VERSION=${VEGETA_VERSION:-v12.12.0} # pinned; never in go.mod
LB_URL=${LB_URL:-http://localhost:8080}
STATUS_URL=${STATUS_URL:-http://127.0.0.1:9100/debug/backends}
METRICS_URL=${METRICS_URL:-http://127.0.0.1:9100/metrics}
COMPOSE=(docker compose -f deploy/docker/docker-compose.yml)
export LB_CONFIG_DIR=./lb # the tracked configs (bench/discovery.sh uses a scratch copy)
NBACKENDS=5

case "$RETRY" in
on)
	export LB_CONFIG=lb.yaml
	want_retry=true
	summary_flags=()
	;;
off)
	export LB_CONFIG=lb.retry-off.yaml
	want_retry=false
	summary_flags=(-expect-failures)
	;;
*)
	echo "RETRY must be on or off, got '$RETRY'" >&2
	exit 2
	;;
esac

OUT=bench/out/failover-retry-$RETRY-$(date -u +%Y%m%dT%H%M%SZ)
mkdir -p "$OUT"
BIN=$(mktemp -d)
trap 'rm -rf "$BIN"' EXIT

echo "==> building vegeta $VEGETA_VERSION and failoverstat"
GOBIN="$BIN" go install "github.com/tsenart/vegeta/v12@$VEGETA_VERSION"
go build -o "$BIN/failoverstat" ./bench/failoverstat
VEGETA="$BIN/vegeta"
STAT="$BIN/failoverstat"

echo "==> starting compose environment (RETRY=$RETRY, LB_CONFIG=$LB_CONFIG)"
"${COMPOSE[@]}" up -d --build --wait

# Make sure the running LB really has the requested retry setting: a stale
# container would silently turn the control into a normal run, or vice versa.
banner=$("${COMPOSE[@]}" logs --no-log-prefix lb | grep 'lb listening' | tail -1)
case "$banner" in
*"retry=$want_retry "*) echo "LB: $banner" ;;
*)
	echo "LB is not running with retry=$want_retry: '$banner'" >&2
	exit 1
	;;
esac

wait_all_up() {
	local deadline=$((SECONDS + 60)) s=""
	while :; do
		s=$(curl -fsS "$STATUS_URL" 2>/dev/null || true)
		if [ -n "$s" ] && "$STAT" allup <<<"$s"; then
			return 0
		fi
		if [ "$SECONDS" -ge "$deadline" ]; then
			echo "timed out waiting for all backends UP: $s" >&2
			return 1
		fi
		sleep 0.2
	done
}

: >"$OUT/targets.txt"
for ((k = 0; k < KEYS; k++)); do
	printf 'GET %s/\nX-Session-Id: s%03d\n\n' "$LB_URL" "$k" >>"$OUT/targets.txt"
done

{
	echo "date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "commit=$(git rev-parse HEAD) dirty=$([ -n "$(git status --porcelain)" ] && echo yes || echo no)"
	echo "mode=retry-$RETRY lb_config=deploy/docker/lb/$LB_CONFIG"
	echo "runs=$RUNS rate=$RATE duration=${DURATION}s kill_after=${KILL_AFTER}s keys=$KEYS poll_interval=$POLL_INTERVAL vegeta=$VEGETA_VERSION"
	echo "go=$(go version)"
	echo "docker=$(docker --version)"
	echo "machine=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m) cpus=$(sysctl -n hw.ncpu 2>/dev/null || nproc)"
} | tee "$OUT/env.txt"

: >"$OUT/runs.jsonl"
wait_all_up
panic_start=$(curl -fsS "$METRICS_URL" | awk '$1 == "lb_panic_entries_total" { print $2; found = 1 } END { if (!found) print "missing" }')
for ((i = 1; i <= RUNS; i++)); do
	n=$(((i - 1) % NBACKENDS + 1))
	svc=backend$n
	id=b$n
	echo "==> run $i/$RUNS: kill $svc ($id)"
	wait_all_up

	"$VEGETA" attack -targets="$OUT/targets.txt" -rate="$RATE" -duration="${DURATION}s" \
		-timeout=10s >"$OUT/run$i.bin" &
	vpid=$!
	sleep "$KILL_AFTER"

	cid=$("${COMPOSE[@]}" ps -q "$svc")
	# The watcher is already polling (the backend is UP) when the kill happens,
	# so its startup time is not part of the detection time.
	"$STAT" watch -url "$STATUS_URL" -id "$id" -interval "$POLL_INTERVAL" -timeout 15s >"$OUT/detect$i.txt" &
	wpid=$!
	sleep 0.2
	kill_ns=$("$STAT" now) # taken before the kill: docker's own latency counts against us
	docker kill "$cid" >/dev/null
	sleep 1
	state=$(docker inspect -f '{{.State.Running}} {{.State.Restarting}}' "$cid")
	if [ "$state" != "false false" ]; then
		echo "container $svc is running/restarting again ($state): restart policy interfered; aborting" >&2
		kill "$vpid" "$wpid" 2>/dev/null || true
		exit 1
	fi
	wait "$vpid"
	detect_flags=()
	if wait "$wpid" && [ -s "$OUT/detect$i.txt" ]; then
		detect_flags=(-detect-ns "$(cat "$OUT/detect$i.txt")" -poll-interval "$POLL_INTERVAL")
	else
		echo "run $i: watcher did not see $id DOWN" >&2
	fi

	"$VEGETA" encode --to json <"$OUT/run$i.bin" >"$OUT/run$i.jsonl"
	"$STAT" run -results "$OUT/run$i.jsonl" -kill-ns "$kill_ns" -killed "$id" -run "$i" ${detect_flags[@]+"${detect_flags[@]}"} | tee -a "$OUT/runs.jsonl"

	"${COMPOSE[@]}" start "$svc" >/dev/null
done
wait_all_up

panic_entries() {
	curl -fsS "$METRICS_URL" | awk '$1 == "lb_panic_entries_total" { print $2; found = 1 } END { if (!found) print "missing" }'
}
panic_end=$(panic_entries)
echo "lb_panic_entries_total: $panic_start before the first kill, $panic_end after the last run" | tee "$OUT/panic.txt"
if [ "$panic_start" = missing ] || [ "$panic_end" != "$panic_start" ]; then
	echo "panic mode entered during single-backend kills (or metric missing): $panic_start -> $panic_end" >&2
	exit 1
fi

echo
echo "==> summary (raw results in $OUT)"
"$STAT" summary -runs "$OUT/runs.jsonl" -max "$MAX_DOWNTIME" ${summary_flags[@]+"${summary_flags[@]}"} | tee "$OUT/summary.txt"
exit "${PIPESTATUS[0]}"
