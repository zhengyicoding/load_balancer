#!/usr/bin/env bash
# Load test (SPEC.md M8): vegeta at fixed rates against the LB and against the
# backends directly (no LB), each run analyzed by bench/loadstat.
#
# Measurement setup (why, in docs/RESULTS.md M8):
#   - vegeta runs as a container on the compose network and hits lb:8080 or
#     backendN:9000 directly. Docker Desktop's host port forwarding is not in
#     the request path.
#   - deploy/docker/docker-compose.load.yml pins each role to its own Docker VM
#     vCPUs (vegeta 0-2, lb 3-5, backends 6-8, prometheus 9 by default). The
#     LB's GOMAXPROCS (from its startup banner) must equal its cpuset size.
#   - Fresh containers before the series. Load starts only after Prometheus
#     has scraped the LB once.
#   - Each run is one continuous attack of WARMUP+DURATION s. The measured
#     window is [host time at WARMUP, +DURATION) for the vegeta results, the
#     docker stats samples and the LB /metrics diff alike.
#
# Targets (same KEYS X-Session-Id keys, same request, for every target):
#   lb             http://lb:8080/
#   direct-rr      key i -> backend((i mod 5)+1):9000, round-robin, no LB (the baseline)
#   direct-single  every key -> backend1:9000 (one backend's capacity; context only)
#
# Extra series after the main one (each labelled, never mixed into it):
#   HOST_COMPARE=1  one run at HOST_COMPARE_RATE with vegeta on the macOS host
#                   via localhost:8080, i.e. through Docker Desktop's port
#                   forwarding. Shows the forwarding cost; not an LB result.
#   PROFILE=1       one lb run at PROFILE_RATE with a CPU profile of the LB
#                   (/debug/pprof/profile, PROFILE_SECONDS long, starting
#                   PROFILE_AT s into the measured window).
#   T3_PREVIEW=1    recreates the LB on T3_CPUSET (default 3-4, i.e. 2 vCPUs)
#                   and does one lb run at T3_RATE: a preview of the M9
#                   t3.small, not an M9 result. The LB stays on 2 vCPUs
#                   until the next `make up` or bench/load.sh.
#
# Usage: bench/load.sh   (or: make load-test)
# Env:   RATES DURATION WARMUP REPS COOLDOWN KEYS TARGETS HOST_COMPARE
#        HOST_COMPARE_RATE PROFILE PROFILE_RATE PROFILE_AT PROFILE_SECONDS
#        T3_PREVIEW T3_CPUSET T3_RATE VEGETA_CPUSET LB_CPUSET BACKEND_CPUSET
#        PROM_CPUSET VEGETA_VERSION LABEL LB_GOGC LB_CONFIG
#
# LB_CONFIG picks the LB config in deploy/docker/lb/ (default lb.yaml). M8.5
# uses LB_CONFIG=lb.panic-off.yaml as the panic-off control; the banner must
# show the config's panic threshold.
set -euo pipefail
cd "$(dirname "$0")/.."

RATES=${RATES:-"1000 5000 10000"}
DURATION=${DURATION:-60}
WARMUP=${WARMUP:-10}
REPS=${REPS:-3}
COOLDOWN=${COOLDOWN:-15}
KEYS=${KEYS:-10000}
TARGETS=${TARGETS:-"lb direct-rr direct-single"}
HOST_COMPARE=${HOST_COMPARE:-1}
HOST_COMPARE_RATE=${HOST_COMPARE_RATE:-5000}
PROFILE=${PROFILE:-1}
PROFILE_RATE=${PROFILE_RATE:-5000}
PROFILE_AT=${PROFILE_AT:-20}
PROFILE_SECONDS=${PROFILE_SECONDS:-30}
T3_PREVIEW=${T3_PREVIEW:-0}
T3_CPUSET=${T3_CPUSET:-3-4}
T3_RATE=${T3_RATE:-5000}
LABEL=${LABEL:-main} # label of the RATES x REPS x TARGETS series (e.g. a diagnostic)
export LB_GOGC=${LB_GOGC:-100} # GOGC for the LB (Go default 100); diagnostics only
export VEGETA_CPUSET=${VEGETA_CPUSET:-0-2}
export LB_CPUSET=${LB_CPUSET:-3-5}
export BACKEND_CPUSET=${BACKEND_CPUSET:-6-8}
export PROM_CPUSET=${PROM_CPUSET:-9}
export VEGETA_VERSION=${VEGETA_VERSION:-v12.12.0} # pinned; never in go.mod
export LB_CONFIG=${LB_CONFIG:-lb.yaml}
export LB_CONFIG_DIR=./lb # the tracked configs (bench/discovery.sh uses a scratch copy)
PROM_URL=${PROM_URL:-http://localhost:9090}
METRICS_URL=${METRICS_URL:-http://127.0.0.1:9100/metrics}
STATUS_URL=${STATUS_URL:-http://127.0.0.1:9100/debug/backends}
PPROF_URL=${PPROF_URL:-http://127.0.0.1:9100/debug/pprof/profile}
COMPOSE=(docker compose -f deploy/docker/docker-compose.yml -f deploy/docker/docker-compose.load.yml)
VEGETA_CTR=lb-vegeta-bench # name contains "vegeta": loadstat maps it to the vegeta cpuset
NBACKENDS=5

if [ "$COOLDOWN" -lt 11 ]; then
	# The Prometheus query for an LB run is at t_end+5 s and needs the scrape
	# after it (5 s interval) to have landed.
	echo "COOLDOWN must be ≥ 11 s (got $COOLDOWN)" >&2
	exit 2
fi

now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
sleep_until() { # sleep_until UNIX_SECONDS (fractional)
	local d
	d=$(awk -v t="$1" -v n="$(now)" 'BEGIN { d = t - n; if (d > 0) printf "%.3f", d; else print 0 }')
	[ "$d" != 0 ] && sleep "$d"
	return 0
}
add() { awk -v a="$1" -v b="$2" 'BEGIN { printf "%.3f", a + b }'; }
cpuset_size() { # "0-2,5" -> 4
	echo "$1" | awk -F, '{ n = 0; for (i = 1; i <= NF; i++) { split($i, r, "-"); n += (r[2] == "" ? 1 : r[2] - r[1] + 1) } print n }'
}
cpuset_max() { # highest CPU index in a cpuset
	echo "$1" | tr ',-' '\n\n' | sort -n | tail -1
}

TS=$(date -u +%Y%m%dT%H%M%SZ)
OUT=bench/out/load-$TS
COUT=/out/load-$TS # the same directory inside the vegeta container
mkdir -p "$OUT/runs"
BIN=$(mktemp -d)
STATS_PID=""
stop_stats() { # the sampling loop and its in-flight docker stats | sed
	if [ -n "$STATS_PID" ]; then
		pkill -P "$STATS_PID" 2>/dev/null || true
		kill "$STATS_PID" 2>/dev/null || true
		wait "$STATS_PID" 2>/dev/null || true
	fi
	STATS_PID=""
}
cleanup() {
	stop_stats
	docker rm -f "$VEGETA_CTR" >/dev/null 2>&1 || true
	rm -rf "$BIN"
}
trap cleanup EXIT

vm_cpus=$(docker info --format '{{.NCPU}}')
for cs in "$VEGETA_CPUSET" "$LB_CPUSET" "$BACKEND_CPUSET" "$PROM_CPUSET" "$T3_CPUSET"; do
	if [ "$(cpuset_max "$cs")" -ge "$vm_cpus" ]; then
		echo "cpuset $cs needs more than the Docker VM's $vm_cpus CPUs" >&2
		exit 2
	fi
done

echo "==> building loadstat, promstat and the vegeta $VEGETA_VERSION image"
go build -o "$BIN/loadstat" ./bench/loadstat
go build -o "$BIN/promstat" ./bench/promstat
"${COMPOSE[@]}" --profile load build vegeta
if [ "$HOST_COMPARE" = 1 ]; then
	GOBIN="$BIN" go install "github.com/tsenart/vegeta/v12@$VEGETA_VERSION"
fi

echo "==> fresh compose environment, pinned (vegeta $VEGETA_CPUSET, lb $LB_CPUSET, backends $BACKEND_CPUSET, prometheus $PROM_CPUSET)"
docker rm -f "$VEGETA_CTR" >/dev/null 2>&1 || true
"${COMPOSE[@]}" down --remove-orphans
"${COMPOSE[@]}" up -d --build --wait

wait_all_up() {
	local deadline=$((SECONDS + 60)) n
	while :; do
		n=$(curl -fsS "$STATUS_URL" 2>/dev/null | grep -o '"state":"UP"' | wc -l | tr -d ' ' || true)
		[ "$n" = "$NBACKENDS" ] && return 0
		if [ "$SECONDS" -ge "$deadline" ]; then
			echo "timed out waiting for $NBACKENDS backends UP" >&2
			return 1
		fi
		sleep 0.2
	done
}

# Waits until Prometheus has at least one sample of the LB's routing histogram
# newer than $1 (unix seconds), so every load window has scrapes from its start.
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

# The panic threshold in deploy/docker/lb/$LB_CONFIG, as the LB banner prints
# it (%g): "0.5", "0". Missing means the default, 0.5.
want_panic() {
	local v
	v=$(sed -n 's/^[[:space:]]*panic_threshold:[[:space:]]*\([0-9.]*\).*/\1/p' "deploy/docker/lb/$LB_CONFIG" | head -1)
	awk -v v="${v:-0.5}" 'BEGIN { printf "%g\n", v }'
}

# Checks the LB banner: GOMAXPROCS must equal the size of the LB's cpuset, the
# panic threshold must match $LB_CONFIG, and pprof must be on when PROFILE=1.
# Prints the banner.
check_banner() {
	local want=$1 banner got panic
	banner=$("${COMPOSE[@]}" logs --no-log-prefix lb | grep 'lb listening' | tail -1)
	got=$(echo "$banner" | sed -n 's/.*gomaxprocs=\([0-9]*\).*/\1/p')
	if [ "$got" != "$want" ]; then
		echo "LB gomaxprocs=$got, want $want (cpuset $LB_CPUSET): '$banner'" >&2
		return 1
	fi
	panic=$(echo "$banner" | sed -n 's/.* panic=\([0-9.]*\).*/\1/p')
	if [ "$panic" != "$(want_panic)" ]; then
		echo "LB panic=$panic, want $(want_panic) from deploy/docker/lb/$LB_CONFIG: '$banner'" >&2
		return 1
	fi
	if [ "$PROFILE" = 1 ]; then
		case "$banner" in
		*"pprof=true"*) ;;
		*)
			echo "PROFILE=1 needs pprof: true in deploy/docker/lb/$LB_CONFIG: '$banner'" >&2
			return 1
			;;
		esac
	fi
	echo "$banner"
}

wait_all_up
banner=$(check_banner "$(cpuset_size "$LB_CPUSET")")
echo "LB: $banner"
first_scrape=$(wait_prom_scrape "$(now)")
echo "Prometheus scraped the LB at $first_scrape"

# One idle vegeta container for the whole series. Each attack is a docker exec
# into it, so container start-up is not inside any run.
"${COMPOSE[@]}" --profile load run -d --name "$VEGETA_CTR" --entrypoint sleep vegeta 2147483647 >/dev/null

{
	echo "date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "commit=$(git rev-parse HEAD) dirty=$([ -n "$(git status --porcelain)" ] && echo yes || echo no)"
	echo "lb_config=$LB_CONFIG panic_threshold=$(want_panic)"
	echo "label=$LABEL lb_gogc=$LB_GOGC rates=$RATES duration=${DURATION}s warmup=${WARMUP}s reps=$REPS cooldown=${COOLDOWN}s keys=$KEYS targets=$TARGETS"
	echo "host_compare=$HOST_COMPARE@$HOST_COMPARE_RATE profile=$PROFILE@$PROFILE_RATE(at ${PROFILE_AT}s for ${PROFILE_SECONDS}s) t3_preview=$T3_PREVIEW@$T3_RATE(cpuset $T3_CPUSET)"
	echo "cpusets: vegeta=$VEGETA_CPUSET lb=$LB_CPUSET backends=$BACKEND_CPUSET prometheus=$PROM_CPUSET (Docker VM vCPUs; macOS schedules them across physical P- and E-cores)"
	echo "applied cpusets:"
	docker inspect -f '  {{.Name}} {{.HostConfig.CpusetCpus}}' $("${COMPOSE[@]}" ps -q) "$VEGETA_CTR"
	echo "lb_banner=$banner"
	echo "prometheus_first_scrape=$first_scrape"
	echo "machine=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m) hw.ncpu=$(sysctl -n hw.ncpu 2>/dev/null || nproc) hw.memsize=$(sysctl -n hw.memsize 2>/dev/null || echo ?)"
	echo "perflevels: P=$(sysctl -n hw.perflevel0.physicalcpu 2>/dev/null || echo ?) E=$(sysctl -n hw.perflevel1.physicalcpu 2>/dev/null || echo ?)"
	echo "os=$(sw_vers -productName 2>/dev/null) $(sw_vers -productVersion 2>/dev/null) ($(sw_vers -buildVersion 2>/dev/null))"
	echo "docker_vm: ncpu=$vm_cpus memtotal=$(docker info --format '{{.MemTotal}}') kernel=$(docker info --format '{{.KernelVersion}}') os=$(docker info --format '{{.OperatingSystem}}')"
	echo "docker=$(docker --version) server=$(docker version --format '{{.Server.Version}}') platform=$(docker version --format '{{.Server.Platform.Name}}')"
	echo "go=$(go version)"
	# A `go install` build has no version stamped in, so -version only shows the Go runtime.
	echo "vegeta=$VEGETA_VERSION (image $(docker inspect -f '{{.Config.Image}}' "$VEGETA_CTR"); $(docker exec "$VEGETA_CTR" vegeta -version 2>&1 | grep Runtime | tr -s ' '))"
	echo "prometheus=$(docker inspect -f '{{.Config.Image}}' "$("${COMPOSE[@]}" ps -q prometheus)")"
} | tee "$OUT/env.txt"

echo "==> targets: $KEYS keys"
awk -v n="$KEYS" 'BEGIN { for (i = 0; i < n; i++) printf "GET http://lb:8080/\nX-Session-Id: k%05d\n\n", i }' >"$OUT/targets-lb.txt"
awk -v n="$KEYS" -v nb="$NBACKENDS" 'BEGIN { for (i = 0; i < n; i++) printf "GET http://backend%d:9000/\nX-Session-Id: k%05d\n\n", i % nb + 1, i }' >"$OUT/targets-direct-rr.txt"
awk -v n="$KEYS" 'BEGIN { for (i = 0; i < n; i++) printf "GET http://backend1:9000/\nX-Session-Id: k%05d\n\n", i }' >"$OUT/targets-direct-single.txt"
awk -v n="$KEYS" 'BEGIN { for (i = 0; i < n; i++) printf "GET http://localhost:8080/\nX-Session-Id: k%05d\n\n", i }' >"$OUT/targets-host.txt"

# run_one LABEL TARGET RATE REP GENERATOR [DURATION]
#   GENERATOR is container (vegeta in $VEGETA_CTR) or host (vegeta on macOS).
run_one() {
	local label=$1 target=$2 rate=$3 rep=$4 gen=$5 dur=${6:-$DURATION}
	local name="$label-$target-$rate-r$rep" dir rel host_start ws t_end vpid ppid=""
	rel=runs/$name
	dir=$OUT/$rel
	mkdir -p "$dir"
	echo
	echo "==> [$name] $rate rps, ${WARMUP}s warmup + ${dur}s measured, generator=$gen"

	(while :; do
		s=$(docker stats --no-stream --format '{{json .}}' 2>/dev/null || true)
		t=$(now)
		[ -n "$s" ] && printf '%s\n' "$s" | sed "s/^/$t /"
	done) >"$dir/stats.txt" &
	STATS_PID=$!
	sleep 2 # at least one sample before load

	host_start=$(now)
	if [ "$gen" = container ]; then
		docker exec "$VEGETA_CTR" vegeta attack -targets="$COUT/targets-$target.txt" -rate="$rate" \
			-duration="$((WARMUP + dur))s" -timeout=10s -output="$COUT/$rel/attack.bin" &
	else
		"$BIN/vegeta" attack -targets="$OUT/targets-host.txt" -rate="$rate" \
			-duration="$((WARMUP + dur))s" -timeout=10s -output="$dir/attack.bin" &
	fi
	vpid=$!
	ws=$(add "$host_start" "$WARMUP")
	sleep_until "$ws"
	ws=$(now) # the measured window starts here, for every data source
	if [ "$target" = lb ]; then
		curl -fsS "$METRICS_URL" >"$dir/metrics-start.txt"
	fi
	if [ "$label" = profile ]; then
		(sleep_until "$(add "$ws" "$PROFILE_AT")" &&
			curl -fsS "$PPROF_URL?seconds=$PROFILE_SECONDS" >"$dir/cpu.pprof") &
		ppid=$!
	fi
	wait "$vpid"
	t_end=$(now)
	if [ "$target" = lb ]; then
		curl -fsS "$METRICS_URL" >"$dir/metrics-end.txt"
		# LB log lines of the run (panic enter/leave, health transitions),
		# with Docker's timestamps.
		"${COMPOSE[@]}" logs --no-log-prefix --timestamps --since "$(awk -v t="$host_start" 'BEGIN { printf "%d", t - 1 }')" lb >"$dir/lb.log" 2>&1 || true
	fi
	[ -n "$ppid" ] && wait "$ppid"
	sleep 2 # one sample after load
	stop_stats

	if [ "$gen" = container ]; then
		docker exec -w "$COUT/$rel" "$VEGETA_CTR" sh -c 'vegeta report <attack.bin >vegeta-report.txt && vegeta encode --to csv <attack.bin >results.csv'
	else
		"$BIN/vegeta" report <"$dir/attack.bin" >"$dir/vegeta-report.txt"
		"$BIN/vegeta" encode --to csv <"$dir/attack.bin" >"$dir/results.csv"
	fi

	local vcs="\"vegeta\":\"$VEGETA_CPUSET\","
	[ "$gen" = host ] && vcs="" # vegeta is not in the VM; no cpuset cap to check
	printf '{"label":"%s","target":"%s","rate":%d,"rep":%d,"warmup_s":%s,"duration_s":%s,"host_start":%s,"window_start":%s,"generator":"%s","cpusets":{%s"lb":"%s","backends":"%s","prometheus":"%s","vm_cpus":"%s"}}\n' \
		"$label" "$target" "$rate" "$rep" "$WARMUP" "$dur" "$host_start" "$ws" "$gen" "$vcs" \
		"$LB_CPUSET" "$BACKEND_CPUSET" "$PROM_CPUSET" "$vm_cpus" >"$dir/meta.json"

	if [ "$target" = lb ]; then
		# Window (t_end+5-dur, t_end+5]: its first sample is after the warmup,
		# and the idle cooldown adds no observations.
		sleep_until "$(add "$t_end" 11)"
		local qt
		qt=$(add "$t_end" 5)
		curl -fsS -G "$PROM_URL/api/v1/query" --data-urlencode "time=$qt" \
			--data-urlencode "query=sum(increase(lb_routing_decision_seconds_bucket[${dur}s])) by (le)" >"$dir/prom-buckets.json"
		"$BIN/promstat" bucket -file "$dir/prom-buckets.json" -label "prometheus [${dur}s] @ t_end+5s" >"$dir/prom-routing.txt" 2>&1 || true
	fi
	if [ "$label" = profile ]; then
		go tool pprof -top -nodecount=40 "$dir/cpu.pprof" >"$dir/pprof-top.txt" 2>&1
		go tool pprof -top -cum -nodecount=40 "$dir/cpu.pprof" >"$dir/pprof-top-cum.txt" 2>&1
		echo "  profile: $dir/cpu.pprof (top in pprof-top.txt, pprof-top-cum.txt)"
	fi
	"$BIN/loadstat" run -dir "$dir" | tee "$dir/row.txt"
	sleep_until "$(add "$t_end" "$COOLDOWN")"
}

for ((rep = 1; rep <= REPS; rep++)); do
	for rate in $RATES; do
		for target in $TARGETS; do
			run_one "$LABEL" "$target" "$rate" "$rep" container
		done
	done
done

if [ "$HOST_COMPARE" = 1 ]; then
	run_one host-compare lb "$HOST_COMPARE_RATE" 1 host
fi

if [ "$PROFILE" = 1 ]; then
	run_one profile lb "$PROFILE_RATE" 1 container "$((PROFILE_AT + PROFILE_SECONDS + 5))"
fi

if [ "$T3_PREVIEW" = 1 ]; then
	echo
	echo "==> t3.small preview: recreating the LB on cpuset $T3_CPUSET"
	export LB_CPUSET=$T3_CPUSET
	"${COMPOSE[@]}" up -d --wait lb
	wait_all_up
	banner=$(check_banner "$(cpuset_size "$LB_CPUSET")")
	echo "LB: $banner" | tee -a "$OUT/env.txt"
	wait_prom_scrape "$(now)" >/dev/null
	run_one t3-preview lb "$T3_RATE" 1 container
fi

echo
echo "==> summary (raw output in $OUT)"
"$BIN/loadstat" summary -dir "$OUT/runs" | tee "$OUT/summary.txt"
