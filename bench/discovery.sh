#!/usr/bin/env bash
# Discovery test (SPEC.md M6): static hot-reload under steady load.
#
# The LB runs on a scratch copy of deploy/docker/lb/ (LB_CONFIG_DIR), so the
# tracked config is never edited. backend6 (b6) runs in compose but is not in
# the config. Each run, under vegeta load over KEYS session keys:
#   ADD_AT     (+ random 0..PHASE_JITTER_MS) replace lb.yaml (by rename) with a
#              copy that adds b6
#   REMOVE_AT  (+ random 0..PHASE_JITTER_MS) replace it with the original
#   INVALID_AT replace it with a truncated, unparseable file; for HOLD seconds
#              /debug/backends must not change and the parse-error counter
#              must go up
#   then       restore the original; /debug/backends must not change
# discoverystat reports, per run and as median/max:
#   (a)  add write -> b6 listed in /debug/backends (in the ring, RECOVERING)
#   (a') add write -> b6 UP
#   (b)  add write -> first request answered by b6 (vegeta send time)
#   remove write -> b6 gone, and -> last request b6 answered
#   failed requests per phase, keys moved to b6 vs theory 1/(N+1), unnecessary
#   moves, and keys back on their original owner after the removal.
# It fails unless: 0 failed requests, (a) <= MAX_APPEAR every run, 0
# unnecessary moves, every key back on its owner, and the invalid write and
# the restore changed nothing.
#
# Usage: bench/discovery.sh   (or: make discovery-test)
# Env:   RUNS RATE KEYS DURATION ADD_AT REMOVE_AT INVALID_AT HOLD RESTORE_HOLD
#        MAX_APPEAR PHASE_JITTER_MS POLL_INTERVAL VEGETA_VERSION
set -euo pipefail
cd "$(dirname "$0")/.."

RUNS=${RUNS:-10}
RATE=${RATE:-500}              # requests per second
KEYS=${KEYS:-1000}             # fixed session keys s0000..s(KEYS-1)
DURATION=${DURATION:-36}       # seconds of load per run
ADD_AT=${ADD_AT:-5}            # seconds into the load
REMOVE_AT=${REMOVE_AT:-17}
INVALID_AT=${INVALID_AT:-24}
HOLD=${HOLD:-6s}               # invalid file must change nothing for this long (3 polls)
RESTORE_HOLD=${RESTORE_HOLD:-3s}
MAX_APPEAR=${MAX_APPEAR:-3s}
# The LB polls the file every 2 s. Writes at whole seconds after the load
# starts would hit the same point of that cycle every run, so each add and
# removal is delayed by a random 0..PHASE_JITTER_MS more to sample it.
PHASE_JITTER_MS=${PHASE_JITTER_MS:-2000}
POLL_INTERVAL=${POLL_INTERVAL:-10ms} # /debug/backends poll interval
VEGETA_VERSION=${VEGETA_VERSION:-v12.12.0} # pinned; never in go.mod
LB_URL=${LB_URL:-http://localhost:8080}
STATUS_URL=${STATUS_URL:-http://127.0.0.1:9100/debug/backends}
METRICS_URL=${METRICS_URL:-http://127.0.0.1:9100/metrics}
COMPOSE=(docker compose -f deploy/docker/docker-compose.yml)
NBACKENDS=5
NEW_ID=b6
NEW_ADDR=backend6:9000

OUT=bench/out/discovery-$(date -u +%Y%m%dT%H%M%SZ)
CONF="$PWD/$OUT/conf"     # mounted at /etc/lb in the LB container
VARIANTS="$PWD/$OUT/variants"
mkdir -p "$CONF" "$VARIANTS"
BIN=$(mktemp -d)
trap 'rm -rf "$BIN"' EXIT

cp deploy/docker/lb/lb.yaml "$CONF/lb.yaml"
cp deploy/docker/lb/lb.yaml "$VARIANTS/base.yaml"
if ! tail -1 "$VARIANTS/base.yaml" | grep -q '^  - {id: b5,'; then
	echo "deploy/docker/lb/lb.yaml must end with the backends list (last entry b5)" >&2
	exit 2
fi
{ cat "$VARIANTS/base.yaml"; echo "  - {id: $NEW_ID, addr: \"$NEW_ADDR\"}"; } >"$VARIANTS/add.yaml"
# A half-written file: the YAML ends mid-mapping, so it does not parse.
{ cat "$VARIANTS/base.yaml"; printf '  - {id: b7, addr'; } >"$VARIANTS/invalid.yaml"

echo "==> building vegeta $VEGETA_VERSION and discoverystat"
GOBIN="$BIN" go install "github.com/tsenart/vegeta/v12@$VEGETA_VERSION"
go build -o "$BIN/discoverystat" ./bench/discoverystat
VEGETA="$BIN/vegeta"
STAT="$BIN/discoverystat"

echo "==> starting compose environment (LB_CONFIG_DIR=$CONF)"
export LB_CONFIG=lb.yaml LB_CONFIG_DIR="$CONF"
"${COMPOSE[@]}" up -d --build --wait

banner=$("${COMPOSE[@]}" logs --no-log-prefix lb | grep 'lb listening' | tail -1)
case "$banner" in
*"discovery=static/2s)"*) echo "LB: $banner" ;;
*)
	echo "LB is not running static discovery with a 2 s poll: '$banner'" >&2
	exit 1
	;;
esac
mounted=$("${COMPOSE[@]}" exec -T lb cat /etc/lb/lb.yaml)
if [ "$mounted" != "$(cat "$CONF/lb.yaml")" ]; then
	echo "the LB container does not see $CONF/lb.yaml at /etc/lb/lb.yaml" >&2
	exit 1
fi
if ! "${COMPOSE[@]}" exec -T backend6 wget -qO- http://127.0.0.1:9000/healthz >/dev/null; then
	echo "backend6 is not serving" >&2
	exit 1
fi

wait_ready() {
	local deadline=$((SECONDS + 60))
	until "$STAT" allup -status "$STATUS_URL" -n "$NBACKENDS" 2>/dev/null; do
		if [ "$SECONDS" -ge "$deadline" ]; then
			"$STAT" allup -status "$STATUS_URL" -n "$NBACKENDS" || true
			echo "timed out waiting for exactly $NBACKENDS backends UP" >&2
			return 1
		fi
		sleep 0.2
	done
}

: >"$OUT/targets.txt"
for ((k = 0; k < KEYS; k++)); do
	printf 'GET %s/\nX-Session-Id: s%04d\n\n' "$LB_URL" "$k" >>"$OUT/targets.txt"
done

{
	echo "date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "commit=$(git rev-parse HEAD) dirty=$([ -n "$(git status --porcelain)" ] && echo yes || echo no)"
	echo "lb_config=deploy/docker/lb/lb.yaml (scratch copy in $OUT/conf, directory-mounted)"
	echo "runs=$RUNS rate=$RATE duration=${DURATION}s keys=$KEYS phase_jitter_ms=$PHASE_JITTER_MS add_at=${ADD_AT}s remove_at=${REMOVE_AT}s invalid_at=${INVALID_AT}s hold=$HOLD restore_hold=$RESTORE_HOLD poll_interval=$POLL_INTERVAL vegeta=$VEGETA_VERSION"
	echo "go=$(go version)"
	echo "docker=$(docker --version)"
	echo "machine=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m) cpus=$(sysctl -n hw.ncpu 2>/dev/null || nproc)"
} | tee "$OUT/env.txt"

apply() { # apply <variant> <mode> <out> [extra flags]
	local variant=$1 mode=$2 out=$3
	shift 3
	"$STAT" apply -src "$VARIANTS/$variant.yaml" -dst "$CONF/lb.yaml" -status "$STATUS_URL" \
		-mode "$mode" -id "$NEW_ID" -interval "$POLL_INTERVAL" "$@" >"$out"
}

: >"$OUT/runs.jsonl"
for ((i = 1; i <= RUNS; i++)); do
	echo "==> run $i/$RUNS"
	wait_ready

	"$VEGETA" attack -targets="$OUT/targets.txt" -rate="$RATE" -duration="${DURATION}s" \
		-timeout=10s >"$OUT/run$i.bin" &
	vpid=$!
	t0=$SECONDS
	until_t() { while [ $((SECONDS - t0)) -lt "$1" ]; do sleep 0.05; done; }
	phase_sleep() { sleep "$(awk -v r="$RANDOM" -v m="$PHASE_JITTER_MS" 'BEGIN { printf "%.3f", (r % (m + 1)) / 1000 }')"; }

	until_t "$ADD_AT"
	phase_sleep
	apply add present "$OUT/add$i.json"
	until_t "$REMOVE_AT"
	phase_sleep
	apply base absent "$OUT/remove$i.json"
	until_t "$INVALID_AT"
	apply invalid unchanged "$OUT/invalid$i.json" -hold "$HOLD" -metrics "$METRICS_URL"
	apply base unchanged "$OUT/restore$i.json" -hold "$RESTORE_HOLD"
	if [ $((SECONDS - t0)) -ge "$DURATION" ]; then
		echo "run $i: the schedule overran the ${DURATION}s load; raise DURATION" >&2
		kill "$vpid" 2>/dev/null || true
		exit 1
	fi
	wait "$vpid"

	"$VEGETA" encode --to json <"$OUT/run$i.bin" >"$OUT/run$i.jsonl"
	"$STAT" run -results "$OUT/run$i.jsonl" -add "$OUT/add$i.json" -remove "$OUT/remove$i.json" \
		-invalid "$OUT/invalid$i.json" -restore "$OUT/restore$i.json" -id "$NEW_ID" -n "$NBACKENDS" -run "$i" \
		| tee -a "$OUT/runs.jsonl" | cut -c1-200
done

"${COMPOSE[@]}" logs --no-log-prefix lb >"$OUT/lb.log" 2>&1
curl -fsS "$METRICS_URL" >"$OUT/metrics.txt"

echo
echo "==> summary (raw results in $OUT)"
"$STAT" summary -runs "$OUT/runs.jsonl" -max-appear "$MAX_APPEAR" | tee "$OUT/summary.txt"
status=${PIPESTATUS[0]}
echo "note: the LB is still running on the scratch config in $CONF; 'make up' switches it back to deploy/docker/lb/."
exit "$status"
