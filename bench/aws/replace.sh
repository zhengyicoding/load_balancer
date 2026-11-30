#!/usr/bin/env bash
# M9 acceptance: terminate one backend instance and show the Auto Scaling
# group replacing it and the LB discovering the replacement.
#
# Records, on the laptop clock (UTC, ms):
#   - /debug/backends every POLL_INTERVAL (awsstat poll) from before the
#     terminate until the replacement is UP and the victim is gone,
#   - light client traffic (one curl every TRAFFIC_EVERY s) with codes,
#   - lb_requests_total before and after (other clients show as the excess),
# then fetches the ASG scaling activities, the replacement's LaunchTime and
# boot log, and the LB's container log (docker logs -t) via SSM Run Command.
#
# This TERMINATES an instance, so it requires CONFIRM=yes.
# Usage: CONFIRM=yes bench/aws/replace.sh   (or: CONFIRM=yes make aws-replace)
# Env:   VICTIM (default: first InService instance), POLL_INTERVAL (1s),
#        TRAFFIC_EVERY (0.5), TIMEOUT (1500 s)
source "$(dirname "$0")/lib.sh"
POLL_INTERVAL=${POLL_INTERVAL:-1s}
TRAFFIC_EVERY=${TRAFFIC_EVERY:-0.5}
TIMEOUT=${TIMEOUT:-1500}

if [ "${CONFIRM:-}" != yes ]; then
	echo "replace.sh terminates a backend instance; set CONFIRM=yes" >&2
	exit 2
fi
need_aws
load_outputs
check_metrics
new_out replace
build_awsstat

asg_json() { aws autoscaling describe-auto-scaling-groups --auto-scaling-group-names "$ASG" --output json; }
asg_json >"$OUT/asg-before.json"
VICTIM=${VICTIM:-$(jq -r '[.AutoScalingGroups[0].Instances[] | select(.LifecycleState=="InService") | .InstanceId] | sort | .[0]' "$OUT/asg-before.json")}
DESIRED=$(jq -r '.AutoScalingGroups[0].DesiredCapacity' "$OUT/asg-before.json")
backends=$(curl -sf -m 5 "$METRICS_URL/debug/backends")
echo "$backends" >"$OUT/backends-before.json"
if [ "$(jq -r --arg v "$VICTIM" '.[] | select(.id==$v) | .state' <<<"$backends")" != UP ]; then
	echo "victim $VICTIM is not UP in /debug/backends: $backends" >&2
	exit 1
fi
echo "victim=$VICTIM desired=$DESIRED" >>"$OUT/env.txt"
log "victim $VICTIM; ASG $ASG desired $DESIRED; backends $backends"

scrape "$OUT/metrics-before.txt"
"$AWSSTAT" poll -url "$METRICS_URL/debug/backends" -interval "$POLL_INTERVAL" -out "$OUT/polls.tsv" &
POLLER=$!
(
	while :; do
		r=$(curl -s -m 5 -o /dev/null -w '%{http_code}' "$LB_URL/") || r=000
		printf '%s\t%s\n' "$(now_ms)" "$r"
		sleep "$TRAFFIC_EVERY"
	done
) >"$OUT/traffic.tsv" &
TRAFFIC=$!
cleanup() {
	kill "$POLLER" "$TRAFFIC" 2>/dev/null || true
	wait "$POLLER" "$TRAFFIC" 2>/dev/null || true
	rm -rf "$BIN"
}
trap cleanup EXIT
sleep 5 # baseline polls

T0=$(now_ms)
echo "t0_terminate_ms=$T0" >>"$OUT/env.txt"
log "terminating $VICTIM"
aws ec2 terminate-instances --instance-ids "$VICTIM" --output json >"$OUT/terminate.json"

done_=0
for _ in $(seq 1 $((TIMEOUT / 5))); do
	sleep 5
	last=$(tail -n 1 "$OUT/polls.tsv" | cut -f2-)
	case "$last" in ERR*) continue ;; esac
	gone=$(jq -r --arg v "$VICTIM" '[.[] | select(.id==$v)] | length == 0' <<<"$last")
	newup=$(jq -r --slurpfile b "$OUT/backends-before.json" \
		'[.[] | select(.state=="UP") | .id] - [$b[0][].id] | length > 0' <<<"$last")
	log "victim gone=$gone replacement UP=$newup $last"
	if [ "$gone" = true ] && [ "$newup" = true ]; then
		done_=1
		break
	fi
done
sleep 5 # trailing polls
kill "$TRAFFIC" 2>/dev/null || true
wait "$TRAFFIC" 2>/dev/null || true
scrape "$OUT/metrics-after.txt"
kill "$POLLER" 2>/dev/null || true
wait "$POLLER" 2>/dev/null || true
[ "$done_" = 1 ] || log "TIMEOUT after ${TIMEOUT}s: replacement not UP or victim still listed"

asg_json >"$OUT/asg-after.json"
aws autoscaling describe-scaling-activities --auto-scaling-group-name "$ASG" --max-items 10 --output json >"$OUT/scaling-activities.json"
REPL=$(jq -r --slurpfile b "$OUT/backends-before.json" '[.[] | .id] - [$b[0][].id] | .[]' <<<"$(curl -sf -m 5 "$METRICS_URL/debug/backends")" | head -n 1)
echo "replacement=${REPL:-none}" >>"$OUT/env.txt"
aws ec2 describe-instances --instance-ids "$VICTIM" ${REPL:+"$REPL"} --output json >"$OUT/instances.json"

log "fetching logs over SSM"
ssm_run "$LB_INSTANCE" "docker logs -t lb 2>&1 | grep -E '$VICTIM|${REPL:-NONE}|panic|discovery' | tail -n 200" >"$OUT/lb-log.txt" || true
[ -n "$REPL" ] && { ssm_run "$REPL" 'cat /var/log/backend-boot.log | grep step=' >"$OUT/replacement-boot.txt" || true; }

N_SENT=$(wc -l <"$OUT/traffic.tsv" | tr -d ' ')
{
	echo "== replacement timeline (victim $VICTIM, replacement ${REPL:-none}) =="
	"$AWSSTAT" timeline -poll "$OUT/polls.tsv" -victim "$VICTIM" -t0 "$T0"
	echo
	echo "== ASG activities (UTC, AWS clock) =="
	jq -r '.Activities[] | [.StartTime, (.EndTime // "-"), .StatusCode, .Description] | @tsv' "$OUT/scaling-activities.json"
	echo
	echo "== instances (AWS clock) =="
	jq -r '.Reservations[].Instances[] | [.InstanceId, .State.Name, .LaunchTime] | @tsv' "$OUT/instances.json"
	echo
	echo "== replacement boot steps (instance clock, UTC) =="
	cat "$OUT/replacement-boot.txt" 2>/dev/null || echo "(none)"
	echo
	echo "== LB log lines (docker logs -t; LB host clock) =="
	cat "$OUT/lb-log.txt"
	echo
	echo "== client traffic during the run (1 curl every ${TRAFFIC_EVERY}s) =="
	cut -f2 "$OUT/traffic.tsv" | sort | uniq -c
	"$AWSSTAT" reqs -before "$OUT/metrics-before.txt" -after "$OUT/metrics-after.txt" -sent "$N_SENT"
} | tee "$OUT/summary.txt"
echo "raw output: $OUT"
[ "$done_" = 1 ]
