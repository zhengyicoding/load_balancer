#!/usr/bin/env bash
# Metrics acceptance run (SPEC.md M5): steady load through the LB, one backend
# killed and restarted mid-run so the health/failover/retry metrics move, then
# query Prometheus and save every raw API response.
#
# Timeline (seconds after load start):
#   0 ............ 25 kill $KILL_SVC ... 40 restart it ........... 60 end
#   [5, 24] is the steady-state window: all backends UP, no kill yet.
#
# Reported (in $OUT/verdict.txt), each from the raw bucket counts, never an
# interpolated value presented as exact:
#   steady: p99 bucket over [5 s, 24 s]   (pre-kill)
#   full:   p99 bucket over [0 s, 60 s]   (includes the kill and restart)
# plus your exact query, histogram_quantile(... [1m]) at load end, shown
# verbatim and labelled as Prometheus' interpolation.
#
# Usage: bench/metrics.sh   (or: make metrics-test)
# Env:   RATE DURATION KEYS KILL_SVC KILL_AT RESTART_AT STEADY_FROM STEADY_TO VEGETA_VERSION
set -euo pipefail
cd "$(dirname "$0")/.."

RATE=${RATE:-1000}
DURATION=${DURATION:-60}
KEYS=${KEYS:-100}
KILL_SVC=${KILL_SVC:-backend3}
KILL_AT=${KILL_AT:-25}
RESTART_AT=${RESTART_AT:-40}
STEADY_FROM=${STEADY_FROM:-5}
STEADY_TO=${STEADY_TO:-24}
SCRAPE_WAIT=${SCRAPE_WAIT:-15} # ≥ 2 scrape intervals (5 s) after load end
VEGETA_VERSION=${VEGETA_VERSION:-v12.12.0} # pinned; never in go.mod
LB_URL=${LB_URL:-http://localhost:8080}
PROM_URL=${PROM_URL:-http://localhost:9090}
METRICS_URL=${METRICS_URL:-http://127.0.0.1:9100/metrics}
STATUS_URL=${STATUS_URL:-http://127.0.0.1:9100/debug/backends}
COMPOSE=(docker compose -f deploy/docker/docker-compose.yml)
export LB_CONFIG=lb.yaml
export LB_CONFIG_DIR=./lb # the tracked configs (bench/discovery.sh uses a scratch copy)

if [ "$STEADY_TO" -ge "$KILL_AT" ] || [ "$RESTART_AT" -ge "$DURATION" ]; then
	echo "need STEADY_TO < KILL_AT and RESTART_AT < DURATION" >&2
	exit 2
fi
if [ $((STEADY_TO - STEADY_FROM)) -lt 10 ]; then
	# increase() needs ≥ 2 samples in the window; Prometheus scrapes every 5 s.
	echo "need STEADY_TO - STEADY_FROM ≥ 10 s (two scrape intervals)" >&2
	exit 2
fi

OUT=bench/out/metrics-$(date -u +%Y%m%dT%H%M%SZ)
mkdir -p "$OUT"
BIN=$(mktemp -d)
trap 'rm -rf "$BIN"' EXIT

echo "==> building vegeta $VEGETA_VERSION and promstat"
GOBIN="$BIN" go install "github.com/tsenart/vegeta/v12@$VEGETA_VERSION"
go build -o "$BIN/promstat" ./bench/promstat
VEGETA="$BIN/vegeta"
STAT="$BIN/promstat"

echo "==> starting compose environment"
"${COMPOSE[@]}" up -d --build --wait

wait_all_up() {
	local deadline=$((SECONDS + 60)) n
	while :; do
		n=$(curl -fsS "$STATUS_URL" 2>/dev/null | grep -o '"state":"UP"' | wc -l | tr -d ' ' || true)
		[ "$n" = 5 ] && return 0
		if [ "$SECONDS" -ge "$deadline" ]; then
			echo "timed out waiting for 5 backends UP" >&2
			return 1
		fi
		sleep 0.2
	done
}
wait_all_up

# Don't start load until Prometheus has scraped this LB process at least once.
# Otherwise the first sample lands mid-load (M5: 9.32 s in) and the windows
# below silently start later than they say.
wait_prom_scrape() {
	local after=$1 deadline=$((SECONDS + 30)) ts
	while :; do
		ts=$(curl -fsS -G "$PROM_URL/api/v1/query" --data-urlencode 'query=timestamp(lb_routing_decision_seconds_count)' 2>/dev/null |
			sed -n 's/.*"value":\[[0-9.]*,"\([0-9.]*\)"\].*/\1/p' || true)
		if [ -n "$ts" ] && awk -v t="$ts" -v a="$after" 'BEGIN { exit !(t > a) }'; then
			echo "$ts"
			return 0
		fi
		if [ "$SECONDS" -ge "$deadline" ]; then
			echo "timed out waiting for Prometheus to scrape the LB" >&2
			return 1
		fi
		sleep 0.5
	done
}
lb_started=$(date -u -j -f '%Y-%m-%dT%H:%M:%S' "$(docker inspect -f '{{.State.StartedAt}}' "$("${COMPOSE[@]}" ps -q lb)" | cut -c1-19)" +%s)
first_scrape=$(wait_prom_scrape "$lb_started")
echo "==> Prometheus has scraped the LB (sample at $first_scrape, LB started at $lb_started)"

: >"$OUT/targets.txt"
for ((k = 0; k < KEYS; k++)); do
	printf 'GET %s/\nX-Session-Id: s%03d\n\n' "$LB_URL" "$k" >>"$OUT/targets.txt"
done

{
	echo "date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "commit=$(git rev-parse HEAD) dirty=$([ -n "$(git status --porcelain)" ] && echo yes || echo no)"
	echo "rate=$RATE duration=${DURATION}s keys=$KEYS kill=$KILL_SVC@${KILL_AT}s restart@${RESTART_AT}s steady=[${STEADY_FROM}s,${STEADY_TO}s] vegeta=$VEGETA_VERSION"
	echo "go=$(go version)"
	echo "docker=$(docker --version)"
	echo "prometheus=$(docker inspect -f '{{.Config.Image}}' "$("${COMPOSE[@]}" ps -q prometheus)")"
	echo "machine=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m) cpus=$(sysctl -n hw.ncpu 2>/dev/null || nproc)"
	echo "lb_started=$lb_started prometheus_first_scrape_after_lb_start=$first_scrape"
} | tee "$OUT/env.txt"

echo "==> load: $RATE rps for ${DURATION}s"
t0=$(date +%s)
"$VEGETA" attack -targets="$OUT/targets.txt" -rate="$RATE" -duration="${DURATION}s" -timeout=10s >"$OUT/attack.bin" &
vpid=$!

sleep_until() { # sleep until t0 + $1 seconds
	local d=$((t0 + $1 - $(date +%s)))
	[ "$d" -gt 0 ] && sleep "$d"
	return 0
}
sleep_until "$KILL_AT"
cid=$("${COMPOSE[@]}" ps -q "$KILL_SVC")
echo "==> t=$(($(date +%s) - t0))s: docker kill $KILL_SVC"
docker kill "$cid" >/dev/null
sleep_until "$RESTART_AT"
echo "==> t=$(($(date +%s) - t0))s: start $KILL_SVC"
"${COMPOSE[@]}" start "$KILL_SVC" >/dev/null
wait "$vpid"
t_end=$((t0 + DURATION))
echo "t0=$t0 end=$t_end kill_at=$((t0 + KILL_AT)) restart_at=$((t0 + RESTART_AT))" | tee -a "$OUT/env.txt"

"$VEGETA" report <"$OUT/attack.bin" | tee "$OUT/vegeta-report.txt"

echo "==> waiting ${SCRAPE_WAIT}s for final scrapes"
sleep "$SCRAPE_WAIT"

query() { # query FILE TIME PROMQL — saves the raw API response
	curl -fsS -G "$PROM_URL/api/v1/query" --data-urlencode "query=$3" --data-urlencode "time=$2" >"$OUT/$1"
	printf '%s @ %s\n  %s\n' "$1" "$2" "$3" >>"$OUT/queries.txt"
}
: >"$OUT/queries.txt"
steady_w=$((STEADY_TO - STEADY_FROM))
steady_t=$((t0 + STEADY_TO))
# Your exact query, at load end: its 1 m window is the last 60 s of load.
query p99-full-1m.json "$t_end" 'histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[1m])) by (le))'
query buckets-full.json "$t_end" "sum(increase(lb_routing_decision_seconds_bucket[${DURATION}s])) by (le)"
query p99-steady.json "$steady_t" "histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[${steady_w}s])) by (le))"
query buckets-steady.json "$steady_t" "sum(increase(lb_routing_decision_seconds_bucket[${steady_w}s])) by (le)"

curl -fsS "$METRICS_URL" >"$OUT/metrics.txt"
grep -E '^(# (HELP|TYPE) )?lb_' "$OUT/metrics.txt" >"$OUT/metrics-lb.txt"
curl -fsS "$STATUS_URL" >"$OUT/backends.json"

echo
echo "==> verdict (raw responses in $OUT)"
{
	echo "## steady state: t=[${STEADY_FROM}s, ${STEADY_TO}s] before the kill, all backends UP"
	"$STAT" bucket -file "$OUT/buckets-steady.json" -label steady -lt 0.001 || true
	"$STAT" value -file "$OUT/p99-steady.json" -label steady || true
	echo
	echo "## full run: t=[0s, ${DURATION}s], includes kill of $KILL_SVC at ${KILL_AT}s and restart at ${RESTART_AT}s"
	"$STAT" bucket -file "$OUT/buckets-full.json" -label full -lt 0.001 || true
	"$STAT" value -file "$OUT/p99-full-1m.json" -label "full, rate[1m] at load end" || true
} 2>&1 | tee "$OUT/verdict.txt"
# promstat prints "promstat: ..." on any failure, including a p99 bucket not < 1 ms.
if grep -q "^promstat:" "$OUT/verdict.txt"; then
	echo "FAIL" >&2
	exit 1
fi
echo "PASS: p99 bucket upper bound < 1 ms in both windows"
