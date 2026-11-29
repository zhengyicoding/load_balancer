#!/usr/bin/env bash
# make tla: model-check tla/LoadBalancer.tla with TLC (M7).
#
#   1. LoadBalancer.cfg          correct model, safety: every safety property holds
#                                (3 backends x 3 sessions)
#   2. LoadBalancerLiveness.cfg  correct model, liveness: CrashDetected and
#                                RequestsAnswered hold (3 backends x 1 session,
#                                -lncheck final; docs/ARCHITECTURE.md says why)
#   3. LoadBalancerBuggy.cfg     retry off: must violate RetryCoversDialFailure, with
#                                a first-attempt dial error as the counterexample
#   4. mutations                 each cfg checks only its target property, which
#                                must be reported violated (TLC stops at the first
#                                counterexample); no Probe fairness -> CrashDetected
#   5. witnesses                 each "this never happens" must be violated
#
# TLA_FULL=1 (make tla-full, slow: each is a full 3 x 3 safety search) also
# checks that retry-off and each safety mutation violate nothing else.
#
# Every run's wall time is printed, and a summary with the total at the end.
#
# Any other outcome fails the target. tla2tools.jar is downloaded once to
# bin/ (gitignored) and checked against a pinned SHA-256; it is never committed.
# Logs and generated cfgs go to tla/states/ (gitignored).
set -euo pipefail

TLA2TOOLS_VERSION=${TLA2TOOLS_VERSION:-v1.7.4}
# GitHub publishes no digest for this asset; pinned on first download
# (2,274,532 bytes, manifest X-Git-Revision 5a47802b5c391f59ecdd44117981f4ff8c0656ba).
TLA2TOOLS_SHA256=${TLA2TOOLS_SHA256:-936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88}
TLC_WORKERS=${TLC_WORKERS:-auto}
TLA_FULL=${TLA_FULL:-0}

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
jar=$root/bin/tla2tools.jar
out=$here/states
cd "$here"

die() { echo "make tla: $*" >&2; exit 1; }

# --- Java ---------------------------------------------------------------
command -v java >/dev/null 2>&1 || die "java not found; install a JDK (11+)"
jv=$(java -version 2>&1 | head -1) || die "java -version failed: $jv"
major=$(echo "$jv" | sed -E 's/.*version "([0-9]+)(\.[0-9]+)*.*/\1/')
[ "$major" = 1 ] && major=$(echo "$jv" | sed -E 's/.*version "1\.([0-9]+).*/\1/')
[[ "$major" =~ ^[0-9]+$ ]] && [ "$major" -ge 11 ] || die "need Java 11+, have: $jv"

# --- tla2tools.jar ------------------------------------------------------
sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
if [ ! -f "$jar" ] || [ "$(sha "$jar")" != "$TLA2TOOLS_SHA256" ]; then
    mkdir -p "$(dirname "$jar")"
    tmp=$(mktemp "${TMPDIR:-/tmp}/tla2tools.XXXXXX")
    trap 'rm -f "$tmp"' EXIT
    url=https://github.com/tlaplus/tlaplus/releases/download/$TLA2TOOLS_VERSION/tla2tools.jar
    echo "downloading $url"
    curl -fsSL -o "$tmp" "$url"
    got=$(sha "$tmp")
    [ "$got" = "$TLA2TOOLS_SHA256" ] || die "tla2tools.jar SHA-256 mismatch: got $got, want $TLA2TOOLS_SHA256"
    mv "$tmp" "$jar"
fi

rm -rf "$out"
mkdir -p "$out/cfg" "$out/log"

# --- helpers ------------------------------------------------------------
# tlc NAME CFG WORKERS [TLC ARGS...]: run TLC, log to states/log/NAME.log,
# set $rc and $secs (wall time), and append "NAME SECS" to states/times.
tlc() {
    local name=$1 cfg=$2 workers=$3 t0=$SECONDS
    shift 3
    rc=0
    java -XX:+UseParallelGC -cp "$jar" tlc2.TLC -config "$cfg" -workers "$workers" "$@" \
        -metadir "$out/meta/$name" MCLoadBalancer.tla >"$out/log/$name.log" 2>&1 || rc=$?
    rm -rf "$out/meta/$name"
    secs=$((SECONDS - t0))
    echo "$name $secs" >>"$out/times"
}

fmt() { printf '%dm%02ds' $(($1 / 60)) $(($1 % 60)); }

# stats NAME: TLC's distinct states, depth and time for a run.
stats() {
    local log=$out/log/$1.log
    local states depth time
    states=$(grep -E 'distinct states found' "$log" | tail -1 | sed -E 's/.* ([0-9,]+) distinct states found.*/\1/')
    depth=$(grep -E 'depth of the complete state graph search is' "$log" | sed -E 's/.* is ([0-9]+)\./\1/')
    # TLC prints no search depth when it reports a liveness violation.
    if [ -z "$depth" ] && grep -q '^Error: Temporal properties were violated' "$log"; then
        depth=n/a
    fi
    time=$(grep -E '^Finished in' "$log" | sed -E 's/^Finished in ([^ ]+) .*/\1/')
    local wall
    wall=$(awk -v n="$1" '$1 == n { print $2 }' "$out/times" | tail -1)
    echo "distinct states ${states:-?}, depth ${depth:-?}, TLC ${time:-?}, wall $(fmt "${wall:-0}")"
}

# violated NAME: "KIND PROPERTY" that TLC reported violated, if any.
violated() {
    sed -nE 's/^Error: (Invariant|Action property) ([A-Za-z0-9_]+) is violated.*/\1 \2/p' \
        "$out/log/$1.log" | head -1
}

expect_ok() {
    local name=$1
    if [ "$rc" -ne 0 ] || ! grep -q 'Model checking completed. No error has been found.' "$out/log/$name.log"; then
        die "$name: expected no error, got exit $rc (see tla/states/log/$name.log)"
    fi
}

# TLC exits 12 for a violated invariant and 13 for a violated action
# property (it treats [][A]_v as a temporal property).
expect_violation() {
    local name=$1 want=$2 got kind code
    got=$(violated "$name")
    kind=${got% *}
    case $kind in Invariant) code=12 ;; "Action property") code=13 ;; *) code=x ;; esac
    if [ "${got##* }" != "$want" ] || [ "$rc" != "$code" ]; then
        die "$name: expected $want violated, got '${got:-none}' (exit $rc; see tla/states/log/$name.log)"
    fi
}

# TLC reports a violated liveness property as "Temporal properties were
# violated" (no name) with exit 13, so each liveness mutation run checks
# exactly one property.
expect_liveness_violation() {
    local name=$1
    if [ "$rc" != 13 ] || ! grep -q '^Error: Temporal properties were violated' "$out/log/$name.log"; then
        die "$name: expected a liveness violation, got exit $rc (see tla/states/log/$name.log)"
    fi
}

# gencfg NAME BUG RETRY INVARIANTS PROPERTIES [SPEC [SESSIONS]]: write
# states/cfg/NAME.cfg. SESSIONS is 3 (default) or 1 (the liveness model).
gencfg() {
    local f=$out/cfg/$1.cfg spec=${6:-Spec} sess="MCSessions  Pref <- MCPref"
    [ "${7:-3}" = 1 ] && sess="MCSessions1  Pref <- MCPref1"
    {
        echo "SPECIFICATION $spec"
        echo "CONSTANTS"
        echo "    b1 = b1  b2 = b2  b3 = b3  s1 = s1  s2 = s2  s3 = s3  None = None"
        echo "    Backends <- MCBackends  Sessions <- $sess"
        echo "    RetryEnabled = $3  MaxInflight = 1  Bug = \"$2\""
        [ -n "$4" ] && echo "INVARIANTS $4"
        [ -n "$5" ] && echo "PROPERTIES $5"
    } >"$f"
    echo "$f"
}

safety="AffinityHolds NeverRouteToDown NeverCompleteOnDead RetryCoversDialFailure"
without() { local x out=""; for x in $safety; do [ "$x" = "$1" ] || out="$out $x"; done; echo "$out"; }

t_start=$SECONDS

# --- 1. correct model, safety -------------------------------------------
echo "== LoadBalancer.cfg (correct model, safety; 3 backends x 3 sessions)"
tlc correct LoadBalancer.cfg "$TLC_WORKERS"
expect_ok correct
echo "   OK: no error. $(stats correct)"

# --- 2. correct model, liveness -----------------------------------------
# -lncheck final: check liveness once on the complete graph instead of
# periodically during the search (each check walks the whole graph so far).
echo "== LoadBalancerLiveness.cfg (correct model, liveness; 3 backends x 1 session)"
tlc liveness LoadBalancerLiveness.cfg "$TLC_WORKERS" -lncheck final
expect_ok liveness
echo "   OK: no error. $(stats liveness)"

# --- 3. retry off -------------------------------------------------------
echo "== LoadBalancerBuggy.cfg (retry off)"
tlc buggy LoadBalancerBuggy.cfg 1
expect_violation buggy RetryCoversDialFailure
# The counterexample must be a first-attempt dial error of a retryable
# request: the last step takes a "dial" slot with att 1, rt TRUE to None,
# answering 502.
log=$out/log/buggy.log
pre=$(grep -E '^/\\ inflight = ' "$log" | tail -2 | head -1)
post=$(grep -E '^/\\ inflight = ' "$log" | tail -1)
last_rsp=$(grep -E '^/\\ rsp = ' "$log" | tail -1)
for frag in 'att |-> 1' 'rt |-> TRUE' 'ph |-> "dial"'; do
    [[ "$pre" == *"$frag"* ]] || die "buggy: counterexample's request is not a first-attempt retryable dial ($pre)"
done
[ "$post" = '/\ inflight = <<None>>' ] && [ "$last_rsp" = '/\ rsp = "502"' ] ||
    die "buggy: counterexample does not end in a 502 dial-error answer ($post, $last_rsp)"
echo "   OK: RetryCoversDialFailure violated by a first-attempt dial error -> 502. $(stats buggy)"
echo "      before: ${pre#/\\ }"
echo "      after:  ${post#/\\ }, ${last_rsp#/\\ }"
if [ "$TLA_FULL" = 1 ]; then
    tlc buggy-others "$(gencfg buggy-others none FALSE TypeOK "$(without RetryCoversDialFailure)")" "$TLC_WORKERS"
    expect_ok buggy-others
    echo "   OK (full): the other three safety properties hold with retry off. $(stats buggy-others)"
fi

# --- 4. mutations: each violates its target -----------------------------
echo "== mutations"
for m in anytarget:AffinityHolds routedown:NeverRouteToDown brokenok:NeverCompleteOnDead; do
    bug=${m%%:*} target=${m#*:}
    tlc "mut-$bug" "$(gencfg "mut-$bug" "$bug" TRUE TypeOK "$target")" 1
    expect_violation "mut-$bug" "$target"
    echo "   OK: Bug=$bug violates $target ($(stats "mut-$bug"))"
    if [ "$TLA_FULL" = 1 ]; then
        tlc "mut-$bug-others" "$(gencfg "mut-$bug-others" "$bug" TRUE TypeOK "$(without "$target")")" "$TLC_WORKERS"
        expect_ok "mut-$bug-others"
        echo "   OK (full): Bug=$bug violates nothing else ($(stats "mut-$bug-others"))"
    fi
done
# Liveness: without weak fairness on Probe, a prober may stop delivering
# results, so a crashed backend can stay UP forever. Periodic liveness
# checking (no -lncheck final) finds the lasso early.
tlc mut-noprobefair "$(gencfg mut-noprobefair none TRUE TypeOK CrashDetected SpecNoProbeFairness 1)" "$TLC_WORKERS"
expect_liveness_violation mut-noprobefair
echo "   OK: no Probe fairness violates CrashDetected ($(stats mut-noprobefair))"

# --- 5. non-vacuity witnesses -------------------------------------------
echo "== witnesses (each must be violated)"
for w in W1_DeadButSuspectState W2_StaleProbeOK W3_RetryDispatched W4_RetrySucceeded \
         W5_CrashMidFlight W6_DialAfterDownState W7_PassiveDown W8_StragglerState \
         W9_FailedOverState W10_Failback W11_NoBackendState W12_SecondDialError; do
    if [[ "$w" == *State ]]; then
        cfg=$(gencfg "$w" none TRUE "$w" "")
    else
        cfg=$(gencfg "$w" none TRUE "" "$w")
    fi
    tlc "$w" "$cfg" 1
    expect_violation "$w" "$w"
    steps=$(grep -cE '^State [0-9]+:' "$out/log/$w.log")
    echo "   OK: $w reachable in $steps states, wall $(fmt "$secs")"
done

echo "== wall time per run"
while read -r n t; do printf '   %-28s %s\n' "$n" "$(fmt "$t")"; done <"$out/times"
echo "   total (make tla)             $(fmt $((SECONDS - t_start)))"
echo "make tla: all checks passed (logs in tla/states/log/)"
