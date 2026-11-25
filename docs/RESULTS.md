# Results

Every number here is recorded with the exact command, commit hash, machine, and date. Values are copied from the raw output below, without rounding or estimates.

## Environment (M3 runs)

M4 failover runs have their own environment block under [M4: failover](#m4-failover).

| | |
|---|---|
| Commit | `6b44dae8df43482c65beaa483a0150c47a76e096` ("M3: consistent hashing + session affinity"), clean tree (`git status --porcelain` empty before and after the runs) |
| Machine | Apple M1 Pro, 10 CPUs (`hw.ncpu`), 17179869184 bytes RAM (`hw.memsize`, 16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Go | go1.25.5 darwin/arm64 |
| Date | 2026-11-25, runs started 20:41:38 UTC |

Environment commands: `git rev-parse HEAD`, `go version`, `sysctl -n machdep.cpu.brand_string hw.ncpu hw.memsize`, `sw_vers`, `date -u`.

## Summary

| Claim | Value | Command | Commit | Machine | Date |
|---|---|---|---|---|---|
| Ring lookup (hash 32-char key + binary search + owner), N=50, vnodes=150 | 73.29–76.94 ns/op over 5 runs, 0 allocs/op | `go test -bench=. -benchmem -run='^$' -count=5 ./internal/hashring ./internal/proxy` | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Ring lookup, N=5 / 10 / 20 | 57.02–59.08 / 59.70–61.71 / 63.67–65.77 ns/op, 0 allocs/op | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Cookie session-key extraction + `HashRing.Select`, N=50 | 90.24–92.17 ns/op, 0 allocs/op | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Session key: cookie / X-Session-ID / client IP | 0 allocs/op on all three | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Request ID present | 0 allocs/op | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Keys moved, add 1 backend to N=20 | 4.8698% (48698 of 1000000), theory 4.7619% | `go run ./cmd/rebalance-sim -keys 1000000 -vnodes 150 -seed 1` | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Keys moved, remove 1 of N=20 (all 20 choices) | mean 5.0000%, max 5.5616% (removing b19) | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Keys moved, add 1 backend to N=50 | 2.0180% (20180 of 1000000), theory 1.9608% | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Keys moved, remove 1 of N=50 (all 50 choices) | mean 2.0000%, max 2.4037% (removing b0) | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Unnecessary moves (every N and operation measured) | 0 keys (0.0000%) | same | `6b44dae` | Apple M1 Pro | 2026-11-25 |
| Failover, retry on: failed requests over 10 `docker kill`s at 500 rps | 0 of 60000 (6000 per run) | `make failover-test` | `282bc6c` | Apple M1 Pro | 2026-11-25 |
| Failover, retry on: downtime (kill → send time of last failed request) | median 0.000 ms, max 0.000 ms (no request failed) | same | `282bc6c` | Apple M1 Pro | 2026-11-25 |
| Failover, retry on: detection (kill → `/debug/backends` shows DOWN, 10 ms polls) | median 69.108 ms, max 117.086 ms | same | `282bc6c` | Apple M1 Pro | 2026-11-25 |
| Failover, retry on: session check | 10/10 runs OK; 17–25 keys moved per run, each to one survivor; no other key moved | same | `282bc6c` | Apple M1 Pro | 2026-11-25 |
| Failover control, retry off: failed requests | 39 of 60000 (3–5 per run, all 502) | `RETRY=off make failover-test` | `282bc6c` | Apple M1 Pro | 2026-11-25 |
| Failover control, retry off: downtime | median 65.070 ms, max 112.125 ms | same | `282bc6c` | Apple M1 Pro | 2026-11-25 |
| Failover control, retry off: detection | median 74.982 ms, max 124.980 ms | same | `282bc6c` | Apple M1 Pro | 2026-11-25 |

How to read these numbers:

- **Benchmarks.** Ranges are the min and max of the 5 `-count=5` runs. These are Go microbenchmarks of the routing code alone, on one machine, in a tight loop. They don't include network or proxy time and they aren't production p99 latencies. The `lb_routing_decision_seconds` histogram (M5) and load testing (M8) measure those.
- **Redistribution, remove.** The mean over all N removals always equals 1/N. Removing b_i moves exactly the keys b_i owned, so across the N runs every key moves exactly once. The **max** is the informative number for removal.
- **"< 5%" target (SPEC §1).** With vnodes=150 and seed=1, it holds:
  - for adding a backend at N=20 and N=50;
  - for removing any backend only at N=50.
  At N=20 the worst removal moved 5.5616% of keys. A resume claim must name the N and operation it refers to. For example: "at most 2.4037% of keys moved when any one of 50 backends was removed, 2.0180% when one was added, 0 unnecessary moves (1M keys)".

## Raw output: benchmarks

Command:

```
go test -bench=. -benchmem -run='^$' -count=5 ./internal/hashring ./internal/proxy
```

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/hashring
cpu: Apple M1 Pro
BenchmarkLookup/N=5-10         	19542528	        59.08 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=5-10         	20723106	        57.67 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=5-10         	20894092	        58.03 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=5-10         	20762592	        57.02 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=5-10         	21320193	        57.32 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=10-10        	20225485	        59.77 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=10-10        	20061758	        59.70 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=10-10        	20104038	        60.20 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=10-10        	20007112	        60.72 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=10-10        	19544503	        61.71 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=20-10        	17978773	        65.77 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=20-10        	18582562	        64.61 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=20-10        	18610998	        64.69 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=20-10        	18666631	        65.57 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=20-10        	18716173	        63.67 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=50-10        	16531411	        73.52 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=50-10        	16363812	        73.29 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=50-10        	15645404	        76.94 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=50-10        	16439246	        75.55 ns/op	       0 B/op	       0 allocs/op
BenchmarkLookup/N=50-10        	16377733	        73.65 ns/op	       0 B/op	       0 allocs/op
PASS
ok  	github.com/zhengyicoding/load_balancer/internal/hashring	24.393s
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkSessionKey/cookie-10         	15350535	        70.50 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/cookie-10         	17357793	        70.12 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/cookie-10         	17487771	        68.36 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/cookie-10         	17305060	        69.64 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/cookie-10         	17517586	        67.93 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/header-10         	62001350	        19.18 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/header-10         	61083726	        19.91 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/header-10         	61004282	        19.58 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/header-10         	62709166	        19.23 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/header-10         	63198085	        19.09 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/ip-10             	83891391	        14.58 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/ip-10             	83787180	        14.44 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/ip-10             	84057399	        14.60 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/ip-10             	81467318	        14.64 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/ip-10             	81498900	        14.76 ns/op	       0 B/op	       0 allocs/op
BenchmarkSessionKey/new-10            	 1825693	       657.9 ns/op	     224 B/op	       7 allocs/op
BenchmarkSessionKey/new-10            	 1848322	       640.2 ns/op	     224 B/op	       7 allocs/op
BenchmarkSessionKey/new-10            	 1898637	       632.5 ns/op	     224 B/op	       7 allocs/op
BenchmarkSessionKey/new-10            	 1864035	       643.6 ns/op	     224 B/op	       7 allocs/op
BenchmarkSessionKey/new-10            	 1858582	       636.1 ns/op	     224 B/op	       7 allocs/op
BenchmarkRoute/N=5-10                 	13956037	        86.33 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=5-10                 	13846926	        86.30 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=5-10                 	13957402	        86.26 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=5-10                 	13923663	        87.60 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=5-10                 	13260522	        89.01 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=50-10                	13103529	        90.24 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=50-10                	13151836	        90.77 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=50-10                	13144280	        92.17 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=50-10                	12850075	        91.60 ns/op	       0 B/op	       0 allocs/op
BenchmarkRoute/N=50-10                	13164480	        91.14 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestID/present-10         	48915784	        24.34 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestID/present-10         	50134213	        24.03 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestID/present-10         	49416184	        24.50 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestID/present-10         	47920292	        24.54 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestID/present-10         	50051354	        24.23 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestID/generated-10       	 3194883	       379.5 ns/op	      48 B/op	       2 allocs/op
BenchmarkRequestID/generated-10       	 3198620	       380.1 ns/op	      48 B/op	       2 allocs/op
BenchmarkRequestID/generated-10       	 3210510	       374.6 ns/op	      48 B/op	       2 allocs/op
BenchmarkRequestID/generated-10       	 3153942	       384.6 ns/op	      48 B/op	       2 allocs/op
BenchmarkRequestID/generated-10       	 3114242	       381.8 ns/op	      48 B/op	       2 allocs/op
PASS
ok  	github.com/zhengyicoding/load_balancer/internal/proxy	48.302s
```

Benchmark contents:
- `BenchmarkLookup`: `hashring.Hash(key)` + `Lookup` + `Owner` over 16384 pre-generated 32-hex-character keys.
- `BenchmarkSessionKey`: `sessionKey` on one request per case. `new` covers issuing a cookie: random ID, Set-Cookie, upstream cookie.
- `BenchmarkRoute`: cookie session key + `HashRing.Select` on a snapshot loaded from `pool.Pool`.
- `BenchmarkRequestID`: `requestID(r)` with the header present or missing.

## Raw output: redistribution simulator

Command:

```
go run ./cmd/rebalance-sim -keys 1000000 -vnodes 150 -seed 1
```

```
keys=1000000 vnodes=150 seed=1

### Add one backend

| N | added | moved | moved % | unnecessary | unnecessary % | theory % | min keys | max keys | mean keys | stddev keys |
|---|---|---|---|---|---|---|---|---|---|---|
| 5 | b5 | 151037 | 15.1037 | 0 | 0.0000 | 16.6667 | 147890 | 182328 | 166666.67 | 13740.49 |
| 10 | b10 | 94491 | 9.4491 | 0 | 0.0000 | 9.0909 | 78904 | 102940 | 90909.09 | 6929.76 |
| 20 | b20 | 48698 | 4.8698 | 0 | 0.0000 | 4.7619 | 38441 | 54459 | 47619.05 | 3654.60 |
| 50 | b50 | 20180 | 2.0180 | 0 | 0.0000 | 1.9608 | 16779 | 23720 | 19607.84 | 1520.14 |

### Remove one backend (every choice of removed backend)

| N | runs | mean moved % | max moved % | max moved (count, removed) | mean unnecessary % | max unnecessary % | max unnecessary (count, removed) | theory % |
|---|---|---|---|---|---|---|---|---|
| 5 | 5 | 20.0000 | 21.2899 | 212899, b4 | 0.0000 | 0.0000 | 0, b0 | 20.0000 |
| 10 | 10 | 10.0000 | 11.6814 | 116814, b7 | 0.0000 | 0.0000 | 0, b0 | 10.0000 |
| 20 | 20 | 5.0000 | 5.5616 | 55616, b19 | 0.0000 | 0.0000 | 0, b0 | 5.0000 |
| 50 | 50 | 2.0000 | 2.4037 | 24037, b0 | 0.0000 | 0.0000 | 0, b0 | 2.0000 |

moved: keys whose backend changed. unnecessary: moved keys whose old and new backend were both unchanged members.
theory: add one to N = 1/(N+1); remove one from N = 1/N (the removed backend's expected share).
add: min/max/mean/stddev are keys per backend on the ring after the change.
remove: means are over the N runs (removing b0..b{N-1} in turn); max is the worst single run.
```

## M4: failover

### Environment (M4 runs)

| | |
|---|---|
| Commit | `282bc6c25d46d6cdaaca6fd6c1275908a730ac16` ("M4: health checking + failover"), clean tree (the script records `dirty=no`; raw output goes to gitignored `bench/out/`) |
| Machine | Apple M1 Pro, 10 CPUs, 17179869184 bytes RAM (16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Go | go1.25.5 darwin/arm64 |
| Docker | Docker version 29.9.3, build 5457199 (Docker Desktop; LB, 5 backends and Prometheus from `deploy/docker/docker-compose.yml`) |
| Load generator | vegeta v12.12.0 (`go install github.com/tsenart/vegeta/v12@v12.12.0` into a temp dir, not in go.mod), on the same host as Docker |
| Date | 2026-11-25. Normal mode started 22:02:15 UTC, control 22:04:40 UTC |

Commands, run one after the other from the repo root:

```
make failover-test              # normal mode: deploy/docker/lb.yaml (retry.enabled: true)
RETRY=off make failover-test    # negative control: deploy/docker/lb.retry-off.yaml (retry.enabled: false)
```

Both use the same procedure (`bench/failover.sh` defaults):
- **Load:** vegeta at 500 rps for 12 s per run, cycling over 100 fixed `X-Session-Id` keys (`s000`–`s099`).
- **Kill:** 4 s into the load, `docker kill` one backend. backend1–backend5 are killed in turn, twice, for 10 runs. Before the next run the backend is restarted and the script waits until `/debug/backends` shows all 5 UP.
- **Check:** the script checks that the restart policy did not bring the killed container back during the run.
- **Config check:** the two configs differ only in `retry.enabled` (enforced by `TestRetryOffControlMatchesCompose`). The script checks the running LB's startup banner for the expected `retry=` value.
- **Health settings:** probes every 500 ms ±10% with a 300 ms timeout; DOWN after 2 failed probes or 3 passive failures within 5 s; `proxy.dial_timeout` is 500 ms.

### Definitions

- **Failed request:** a vegeta result with a transport error or a non-2xx status.
- **Downtime:** the send timestamp of the last failed request minus the kill time, or 0 if nothing failed. The kill time is taken just *before* `docker kill` runs, so the command's own latency counts against the LB.
- **last_fail_done_ms:** when that last failed request completed (send time + latency) minus the kill time.
- **Detection:** the kill time to the arrival of the first `/debug/backends` response showing the killed backend DOWN. A watcher polls every 10 ms, starting before the kill. This is an upper bound: the transition happened at most one poll interval plus one poll round trip earlier. It also includes the time `docker kill` itself takes.
- **Session check:** before the kill, every key hit exactly one backend (its owner). After the kill, keys owned by the killed backend show `killed* X+`: they move to one survivor X and stay there. Keys owned by other backends never move.

### Results

| | Retry on (normal) | Retry off (control) |
|---|---|---|
| Failed requests | **0** of 60000 | 39 of 60000 (3, 3, 3, 5, 4, 3, 5, 3, 5, 5 per run) |
| Downtime, median / max | **0.000 ms / 0.000 ms** | 65.070 ms / 112.125 ms |
| Last failure completed, max | — (none) | 571.050 ms |
| Detection, median / max | 69.108 ms / 117.086 ms | 74.982 ms / 124.980 ms |
| Session check | 10/10 OK | 10/10 OK |
| SPEC target "max downtime < 3 s" | met | (control; not a target) |

How to read these numbers:

- **The control shows the measurement can see failures.** With retry off, every run had failed requests and non-zero downtime. With retry on, the same procedure and analyzer counted none. The summary would have failed the control if any run had shown 0 failures (`-expect-failures`).
- **Why retry-on has zero failures.** The killed backend's connection failures are passive failures. At about 100 rps per backend, 3 of them arrive within milliseconds and mark it DOWN, which is why detection is tens of ms rather than probe-bound. Each of those requests is retried once on the next routable backend clockwise. Retry-on had 0 failures in all 10 runs; with retry off the same window cost 3–5 requests per run. Most control runs failed exactly 3, the passive threshold.
- **The control's slow failures.** All 39 failures were `502 Bad Gateway` as vegeta saw them. 9 of them had latency ≥ 500 ms, which fits the 500 ms `proxy.dial_timeout`: after `docker kill`, some connection attempts time out instead of being refused. Those 9 produce the ~560 ms `last_fail_done_ms` values. The other 30 completed in under 500 ms.
- **Detection includes `docker kill`.** It's measured from just before the command, so it includes Docker's own latency and the poll resolution. Both are larger than the LB's own reaction: the in-process test (`TestFailoverIntegration`) marks a killed backend DOWN in about 1–2 ms.
- **Scope.** One machine, with vegeta, Docker Desktop and all containers sharing it. Every request is a GET with no body (retryable). Non-idempotent requests and requests with a body are never retried, so they would see failures like the control's during the detection window. Per-run detection ranged from 38.334 to 124.980 ms across both modes.
- **Resume wording should match what was measured.** For example: "0 failed requests across 10 backend kills at 500 rps (retry on); with retry disabled, 3–5 failed requests per kill and at most 112 ms of client-visible errors; dead backend marked DOWN within 125 ms of `docker kill` (upper bound)." Don't state "< 3 s downtime" without saying that the measured value was 0.

### Raw output: normal mode (`make failover-test`)

```
date_utc=2026-11-25T22:02:15Z
commit=282bc6c25d46d6cdaaca6fd6c1275908a730ac16 dirty=no
mode=retry-on lb_config=deploy/docker/lb.yaml
runs=10 rate=500 duration=12s kill_after=4s keys=100 poll_interval=10ms vegeta=v12.12.0
go=go version go1.25.5 darwin/arm64
docker=Docker version 29.9.3, build 5457199
machine=Apple M1 Pro cpus=10
```

```
run  killed  requests  failed   downtime_ms last_fail_done_ms  detection_ms keys_moved  session
1    b1          6000       0         0.000             0.000        42.893         25       OK
2    b2          6000       0         0.000             0.000        60.554         20       OK
3    b3          6000       0         0.000             0.000        82.702         18       OK
4    b4          6000       0         0.000             0.000       107.085         20       OK
5    b5          6000       0         0.000             0.000       117.086         17       OK
6    b1          6000       0         0.000             0.000        38.334         25       OK
7    b2          6000       0         0.000             0.000        77.661         20       OK
8    b3          6000       0         0.000             0.000        57.997         18       OK
9    b4          6000       0         0.000             0.000        52.760         20       OK
10   b5          6000       0         0.000             0.000        83.376         17       OK

runs=10  total_failed=0  median_downtime_ms=0.000  max_downtime_ms=0.000  max_last_fail_done_ms=0.000  limit=3s
median_detection_ms=69.108  max_detection_ms=117.086  (kill -> first /debug/backends response showing DOWN; poll interval [10] ms; upper bound by at most one interval + one poll round trip)
PASS
```

### Raw output: control (`RETRY=off make failover-test`)

```
date_utc=2026-11-25T22:04:40Z
commit=282bc6c25d46d6cdaaca6fd6c1275908a730ac16 dirty=no
mode=retry-off lb_config=deploy/docker/lb.retry-off.yaml
runs=10 rate=500 duration=12s kill_after=4s keys=100 poll_interval=10ms vegeta=v12.12.0
go=go version go1.25.5 darwin/arm64
docker=Docker version 29.9.3, build 5457199
machine=Apple M1 Pro cpus=10
```

```
run  killed  requests  failed   downtime_ms last_fail_done_ms  detection_ms keys_moved  session
1    b1          6000       3        54.908            55.659        63.388         25       OK
2    b2          6000       3        57.637            62.380        66.416         20       OK
3    b3          6000       3        44.116            44.972        45.513         18       OK
4    b4          6000       5        77.849           562.189        89.270         20       OK
5    b5          6000       4       112.125           566.711       124.980         17       OK
6    b1          6000       3        47.255            48.010        60.160         25       OK
7    b2          6000       5        72.503           558.956        83.548         20       OK
8    b3          6000       3        49.753            50.772        50.976         18       OK
9    b4          6000       5        76.227           571.050        90.729         20       OK
10   b5          6000       5       108.675           557.417       119.267         17       OK

runs=10  total_failed=39  median_downtime_ms=65.070  max_downtime_ms=112.125  max_last_fail_done_ms=571.050  limit=3s
median_detection_ms=74.982  max_detection_ms=124.980  (kill -> first /debug/backends response showing DOWN; poll interval [10] ms; upper bound by at most one interval + one poll round trip)
mode: negative control (-expect-failures): every run must show failures
PASS
```

Failure breakdown for the control, from vegeta's per-request results (`bench/out/failover-retry-off-20261125T220433Z/run[0-9]*.jsonl`):

```
30 (502, '502 Bad Gateway', 'latency<500ms')
9 (502, '502 Bad Gateway', 'latency>=500ms')
total 39
```
