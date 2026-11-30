#!/usr/bin/env bash
# M9 acceptance: curl the LB N times without a cookie (each request is a new
# session, so the ring spreads them) and tally which backend answered, from
# the backend's echoed "id" (the EC2 instance ID). lb_requests_total is
# scraped before and after, so requests from other clients (internet scanners
# on port 80) show up as the difference from N.
#
# Usage: bench/aws/spread.sh   (or: make aws-spread)    Env: N (default 30)
source "$(dirname "$0")/lib.sh"
N=${N:-30}

need_aws
load_outputs
check_metrics
new_out spread
build_awsstat

log "debug/backends: $(curl -sf -m 5 "$METRICS_URL/debug/backends")" | tee "$OUT/backends-before.txt"
scrape "$OUT/metrics-before.txt"
: >"$OUT/responses.tsv"
for i in $(seq 1 "$N"); do
	body=$(curl -s -m 5 -w '\t%{http_code}' "$LB_URL/" | tr -d '\n') || body=$'curl-error\t000'
	printf '%s\t%s\n' "$(utc)" "$body" >>"$OUT/responses.tsv"
done
scrape "$OUT/metrics-after.txt"

{
	echo "== $N requests to $LB_URL (no cookie) =="
	echo "by HTTP code:"
	cut -f3 "$OUT/responses.tsv" | sort | uniq -c
	echo "by backend (echoed id):"
	cut -f2 "$OUT/responses.tsv" | jq -R -r '(fromjson? // {}) | .id // "non-json"' | sort | uniq -c
	echo
	"$AWSSTAT" reqs -before "$OUT/metrics-before.txt" -after "$OUT/metrics-after.txt" -sent "$N"
} | tee "$OUT/summary.txt"
echo "raw output: $OUT"
