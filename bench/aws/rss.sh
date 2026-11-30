#!/usr/bin/env bash
# M9: the M8.5 idle-RSS question on Linux/EC2. In M8.5 (Docker Desktop VM) the
# idle LB's RSS grew 106 -> 436 MiB while Go reported ~870 MiB of heap
# released to the OS. This samples the LB's /metrics every SAMPLE_EVERY over
# three phases and prints RSS next to Go's heap accounting (awsstat rss):
#   idle0  IDLE0 s before load
#   load   LOAD_RATE rps for LOAD_DURATION s, vegeta on the LAPTOP over the
#          internet (a modest rate; not an AWS load test and not comparable
#          to M8 latency numbers)
#   idle   IDLE s after load
# At each phase boundary it records over SSM: transparent hugepage settings,
# the LB process's smaps_rollup (AnonHugePages) and its cgroup memory.stat,
# to test the THP-rebacking hypothesis. lb_requests_total is scraped before
# and after; requests beyond vegeta's count are other clients (scanners).
#
# Usage: bench/aws/rss.sh   (or: make aws-rss)
# Env:   LOAD_RATE (100) LOAD_DURATION (180) IDLE0 (60) IDLE (600) SAMPLE_EVERY (10)
#        VEGETA_VERSION (v12.12.0)
source "$(dirname "$0")/lib.sh"
LOAD_RATE=${LOAD_RATE:-100}
LOAD_DURATION=${LOAD_DURATION:-180}
IDLE0=${IDLE0:-60}
IDLE=${IDLE:-600}
SAMPLE_EVERY=${SAMPLE_EVERY:-10}
VEGETA_VERSION=${VEGETA_VERSION:-v12.12.0}

need_aws
load_outputs
check_metrics
new_out rss
build_awsstat
GOBIN="$BIN" go install "github.com/tsenart/vegeta/v12@$VEGETA_VERSION"
{
	echo "load=laptop-side vegeta $VEGETA_VERSION, ${LOAD_RATE} rps x ${LOAD_DURATION}s over the internet"
	echo "phases: idle0=${IDLE0}s load=${LOAD_DURATION}s idle=${IDLE}s, sample every ${SAMPLE_EVERY}s"
} >>"$OUT/env.txt"
mkdir -p "$OUT/metrics" "$OUT/ssm"

# Memory picture from the LB host (pid and cgroup of the lb container).
host_snapshot() { # label
	ssm_run "$LB_INSTANCE" '
set -u
echo "== uptime"; uptime
echo "== THP"; for f in enabled defrag khugepaged/defrag; do printf "%s: " $f; cat /sys/kernel/mm/transparent_hugepage/$f; done
pid=$(docker inspect -f "{{.State.Pid}}" lb); cid=$(docker inspect -f "{{.Id}}" lb)
echo "== lb pid=$pid restarts=$(docker inspect -f "{{.RestartCount}}" lb) oomkilled=$(docker inspect -f "{{.State.OOMKilled}}" lb)"
echo "== /proc/$pid/status"; grep -E "^(VmRSS|RssAnon|RssFile|RssShmem|VmHWM|VmSwap)" /proc/$pid/status
echo "== smaps_rollup"; cat /proc/$pid/smaps_rollup
cg=; for d in /sys/fs/cgroup/system.slice/docker-$cid.scope /sys/fs/cgroup/docker/$cid; do [ -d $d ] && cg=$d; done
echo "== cgroup $cg"; [ -n "$cg" ] && { cat $cg/memory.current; grep -E "^(anon|file|anon_thp|kernel|sock|inactive_anon|active_anon) " $cg/memory.stat; }
echo "== free -m"; free -m
' >"$OUT/ssm/$1.txt" || true
}

: >"$OUT/samples.tsv"
k=0
sample() { # phase
	local t f
	t=$(now_ms)
	f=metrics/$(printf '%04d' "$k").txt
	if scrape "$OUT/$f"; then
		printf '%d\t%s\t%s\t%s\n' "$k" "$t" "$1" "$f" >>"$OUT/samples.tsv"
	else
		log "scrape $k failed"
	fi
	k=$((k + 1))
}
phase() { # name seconds
	local end=$(($(date +%s) + $2))
	while [ "$(date +%s)" -lt "$end" ]; do
		sample "$1"
		sleep "$SAMPLE_EVERY"
	done
}

scrape "$OUT/metrics-before.txt"
host_snapshot 0-start
log "idle0 ${IDLE0}s"
phase idle0 "$IDLE0"
host_snapshot 1-before-load

log "load ${LOAD_RATE} rps x ${LOAD_DURATION}s (laptop-side)"
echo "GET $LB_URL/" | "$BIN/vegeta" attack -rate "$LOAD_RATE" -duration "${LOAD_DURATION}s" -timeout 10s >"$OUT/attack.bin" &
ATTACK=$!
phase load "$LOAD_DURATION"
wait "$ATTACK"
"$BIN/vegeta" report <"$OUT/attack.bin" >"$OUT/vegeta-report.txt"
"$BIN/vegeta" report -type=json <"$OUT/attack.bin" >"$OUT/vegeta-report.json"
host_snapshot 2-after-load

log "idle ${IDLE}s"
phase idle "$IDLE"
sample idle
host_snapshot 3-end
scrape "$OUT/metrics-after.txt"

SENT=$(jq -r '.requests' "$OUT/vegeta-report.json")
{
	echo "== LB memory: RSS vs Go accounting ($(wc -l <"$OUT/samples.tsv" | tr -d ' ') samples) =="
	"$AWSSTAT" rss -dir "$OUT"
	echo
	echo "== load phase (laptop-side vegeta, ${LOAD_RATE} rps, over the internet) =="
	cat "$OUT/vegeta-report.txt"
	echo
	"$AWSSTAT" reqs -before "$OUT/metrics-before.txt" -after "$OUT/metrics-after.txt" -sent "$SENT"
	echo
	for f in "$OUT"/ssm/*.txt; do
		echo "== host snapshot $(basename "$f" .txt) =="
		grep -E "THP|enabled|defrag|^== lb|VmRSS|RssAnon|RssFile|AnonHugePages|^anon|^anon_thp|^file " "$f" || true
	done
} | tee "$OUT/summary.txt"
echo "raw output: $OUT"
