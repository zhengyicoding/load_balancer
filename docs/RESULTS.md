# Results

Every number here is recorded with the exact command, commit hash, machine, and date. Values are copied from the raw output below, without rounding or estimates.

## Environment (M3 runs)

M4 failover runs, M5 metrics runs, M6 discovery runs and the M7 TLC run have their own environment blocks under [M4: failover](#m4-failover), [M5: metrics](#m5-metrics), [M6: discovery](#m6-discovery) and [M7: TLA+ model checking](#m7-tla-model-checking).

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
| Routing decision p99 (`lb_routing_decision_seconds`, Select only), 1000 rps, N=5, incl. one backend kill + restart | falls in the ≤ 2.5 µs bucket (resolution (1 µs, 2.5 µs]): steady state, full run, and exact over all 60000 requests (99.4133% ≤ 2.5 µs) | `make metrics-test` | `d7d3c8e` | Apple M1 Pro | 2026-11-25 |
| Metrics on the request path: allocs/op before → after M5 (`BenchmarkHandler` owner-up / owner-down / retry) | 32 → 32 / 32 → 32 / 49 → 49 | `go test -run='^$' -bench=BenchmarkHandler -benchmem -count=5 ./internal/proxy` | `b90524a` vs `d7d3c8e` | Apple M1 Pro | 2026-11-25 |
| `BenchmarkHandler` ns/op median, before → after M5, default GC (owner-up) | 5056.0 → 6136.0 (+1080.0); cause unproven, see M5 section | same | `b90524a` vs `d7d3c8e` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: add write → new backend in the ring (`/debug/backends`), 10 runs at 500 rps, N=5 → 6 | median 1359.9 ms, max 1985.5 ms | `make discovery-test` | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: add write → first request served by the new backend (includes 3 health probes) | median 2322.1 ms, max 2991.0 ms | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: remove write → backend gone from `/debug/backends` | median 1191.8 ms, max 1966.0 ms | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: failed requests during add, removal, invalid write and restore | 0 of 180000 | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: keys moved on add (1000 keys, same in every run) | 179 (17.90%), all to the new backend, 0 unnecessary; theory 16.67%; all 1000 back on their original backend after removal | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: invalid YAML write | membership and health unchanged in all 10 runs; parse-error counter +3 per 6 s hold | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| TLA+ safety (`NeverRouteToDown`, `NeverCompleteOnDead`, `AffinityHolds`, `RetryCoversDialFailure`), 3 backends × 3 sessions | no violation; 10311616 distinct states, depth 36, exhaustive | `make tla` | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| TLA+ liveness (`CrashDetected`, `RequestsAnswered`), 3 backends × 1 session, weak fairness | no violation; 3703744 distinct states, depth 36, exhaustive | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| TLA+ checks have teeth: retry off, 3 safety mutations, 1 liveness mutation | each reported its target property violated (retry off: `RetryCoversDialFailure`, by a first-attempt dial error answered 502) | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| TLA+ non-vacuity witnesses W1–W12 | all 12 reached (traces of 2–7 states) | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| `make tla` wall time, end to end | 29m39s (safety 3m41s, liveness 25m35s, every other run ≤ 4 s) | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |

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


## M5: metrics

### Environment (M5 runs)

| | |
|---|---|
| Commit | `d7d3c8e01a2dd4b80e060cca22826530d3abdd30` ("M5: metrics + observability"), clean tree (the script records `dirty=no`) |
| Machine | Apple M1 Pro, 10 CPUs, 17179869184 bytes RAM (16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Go | go1.25.5 darwin/arm64 |
| Docker | Docker version 29.9.3, build 5457199 (Docker Desktop), Prometheus `prom/prometheus:v3.5.0` scraping `lb:9100` every 5 s |
| Load generator | vegeta v12.12.0 (installed to a temp dir, not in go.mod), same host as Docker |
| Date | 2026-11-25. `make down` at 22:37:27 UTC, then `make metrics-test` (load started at unix 1795646257 = 22:37:37 UTC). Benchmarks from 22:39:28 UTC |

Commands, run one after the other from the repo root:

```
make down            # fresh LB and Prometheus processes, so /metrics counters cover only this run
make metrics-test    # bench/metrics.sh with defaults
```

Procedure (`bench/metrics.sh` defaults):
- **Load:** vegeta at 1000 rps for 60 s, cycling over 100 fixed `X-Session-Id` keys.
- **Disruption:** `docker kill backend3` at t=25 s, `docker compose start backend3` at t=40 s. This makes the transition, failover, retry and gauge metrics move.
- **Queries:** 15 s after the load ends, the script queries Prometheus with an explicit `time=` and saves every raw API response.
- **Verdict:** `bench/promstat` reads the cumulative bucket counts and reports the smallest bucket holding ≥ 99% of observations. It fails unless that bucket's upper bound is < 1 ms.

### Results

| | Value |
|---|---|
| Routing decision p99, steady state (before the kill) | **falls in the ≤ 2.5 µs bucket** (resolution: (1 µs, 2.5 µs]); 99.4801% of observations ≤ 2.5 µs, 95.7608% ≤ 1 µs |
| Routing decision p99, full run (including kill and restart) | **falls in the ≤ 2.5 µs bucket** (resolution: (1 µs, 2.5 µs]); 99.4320% ≤ 2.5 µs, 95.3403% ≤ 1 µs |
| Routing decision p99, exact, from the LB's own histogram (all 60000 requests) | **falls in the ≤ 2.5 µs bucket**: 59648 of 60000 (99.4133%) ≤ 2.5 µs, 57043 (95.0717%) ≤ 1 µs, all 60000 ≤ 100 µs |
| Your exact query, `histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[1m])) by (le))` at load end | `0.0000023416202346041052`. This is Prometheus' linear interpolation inside the (1 µs, 2.5 µs] bucket, **not** a measured 2.342 µs |
| SPEC M5 target "p99 < 1 ms" | met: the p99 bucket's upper bound (2.5 µs) is < 1 ms |
| Client requests (vegeta) | 60000, 100.00% success, all 200 |
| `sum(lb_requests_total)` / `lb_routing_decision_seconds_count` | 60000 / 60000 |
| Upstream attempts (`sum(lb_upstream_duration_seconds_count)`) | 60003 = 60000 requests + 3 retries (b3: 7802 attempts, 7799 responses) |
| `lb_retries_total` / `lb_failovers_total` | 3 / 2998 |
| `lb_backend_state_transitions_total{backend="b3"}` | UP→SUSPECT 1, SUSPECT→DOWN 1, DOWN→RECOVERING 1, RECOVERING→UP 1 |
| `lb_passive_reports_dropped_total` | 0 |

How to read these numbers:

- **Bucket, not value.** The histogram can only say that p99 is somewhere in (1 µs, 2.5 µs]. Quote it as "p99 routing decision ≤ 2.5 µs (histogram bucket)". Don't quote 2.3 µs: that figure comes from `histogram_quantile` interpolating linearly inside the bucket.
- **What is timed.** Only `Selector.Select`: ring lookup plus the clockwise walk. Session-key extraction, the snapshot load, the retry selection and all upstream time are outside the two clock reads (ARCHITECTURE.md, "Metrics (M5)"). This is not end-to-end latency. vegeta's client-side end-to-end p99 for the same run was 2.946 ms, on one shared host.
- **The windows Prometheus actually had.** `make down` also restarted Prometheus, and its first scrape of this LB landed at t0+9.32 s. That was after the load had started, and the counter already read 8555 (samples below). So:
  - the "steady" `[19s]` window ending at t=24 s contains samples at 9.32, 14.32 and 19.32 s. It measures [9.3 s, 19.3 s] (all backends UP, before the kill), extrapolated by Prometheus to 18998 observations;
  - the "full" `[60s]` window contains samples from 9.32 to 59.32 s. It measures [9.3 s, 59.3 s], extrapolated to 53179;
  - your `[1m]` query uses the same samples.
  Both verdicts are ratios over the samples present, so they are valid for those intervals. The exact whole-run figure is the LB's own histogram in `/metrics`, a fresh process that served only this load (60000 = vegeta's count), and it lands in the same bucket. `bench/metrics.sh` should wait for a first scrape before starting load (open item in CLAUDE.md).
- **Scope.** One machine, all containers on Docker Desktop, 5 backends (N=5), GETs only. Routing cost grows slowly with N (M3 benchmarks: about 57 ns at N=5 vs 73 ns at N=50 for the lookup alone).
- **Resume wording should match what was measured.** For example: "routing decision p99 ≤ 2.5 µs (Prometheus histogram bucket) at 1000 rps over 5 backends, including a backend kill and recovery". Don't give it as an exact microsecond value or as end-to-end latency.

### Allocation check: `BenchmarkHandler`, before and after M5

`BenchmarkHandler` (`internal/proxy/bench_test.go`) measures the full request path in-process: session key, Select, ReverseProxy, a stub RoundTripper with a canned response, and response copy into an `httptest.ResponseRecorder`. "Before" is `b90524a` (the M4 tree) with the same file, changed only for the pre-M5 signatures: `Select` had 2 results, `NewHandler` had 4 parameters. "After" is `d7d3c8e`. Before and after were run alternately, twice each, with `-count=5`:

```
go test -run='^$' -bench=BenchmarkHandler -benchmem -count=5 ./internal/proxy
GOGC=400 go test -run='^$' -bench=BenchmarkHandler/owner-up -benchmem -count=5 ./internal/proxy
go test -run='^$' -bench=BenchmarkRequestPath -benchmem -count=5 ./internal/metrics
```

| Mode | allocs/op before → after | B/op before → after | ns/op median before → after (10 runs each) |
|---|---|---|---|
| owner-up | 32 → **32** | 35953 → 35954 | 5056.0 → 6136.0 (+1080.0) |
| owner-down (failover walk) | 32 → **32** | 35953 → 35954 | 5174.0 → 6003.0 (+829.0) |
| retry (dial error, second attempt) | 49 → **49** | 37577 → 37578 | 6354.5 → 7412.0 (+1057.5) |
| owner-up, `GOGC=400` (5 runs each) | 32 → **32** | 35939 → 35939 | 3090.0 → 3511.0 (+421.0) |
| Metric work alone (`BenchmarkRequestPath`: 4 clock reads, 2 histogram observations, 1 counter add) | 0 | 0 | 188.6–196.9 ns/op |

How to read these numbers:

- **Zero new allocations.** allocs/op is identical in every mode. B/op rose by 1 byte per request with no new allocation. This is most likely the pooled `attemptWriter` gaining a pointer field: it is reallocated only when the `sync.Pool` is cleared at GC, so its cost averages out to under 1 byte per request.
- **The time cost is not explained.** The added work costs about 190 ns per request when measured alone. The full-path benchmark is 829–1080 ns slower (median) at default GC and 421 ns slower at `GOGC=400`. A gap that shrinks when GC runs less often suggests a GC effect of this benchmark's very small heap, but that is **unproven** (open item in CLAUDE.md, to profile in M8).
- These ns/op figures come from an in-process microbenchmark with a stub upstream. They are not LB latency and must not be quoted as such.

### Raw output: `make metrics-test`

`bench/out/metrics-20261125T223727Z/env.txt`:

```
date_utc=2026-11-25T22:37:37Z
commit=d7d3c8e01a2dd4b80e060cca22826530d3abdd30 dirty=no
rate=1000 duration=60s keys=100 kill=backend3@25s restart@40s steady=[5s,24s] vegeta=v12.12.0
go=go version go1.25.5 darwin/arm64
docker=Docker version 29.9.3, build 5457199
prometheus=prom/prometheus:v3.5.0
machine=Apple M1 Pro cpus=10
t0=1795646257 end=1795646317 kill_at=1795646282 restart_at=1795646297
```

`bench/out/metrics-20261125T223727Z/vegeta-report.txt`:

```
Requests      [total, rate, throughput]         60000, 1000.02, 1000.01
Duration      [total, attack, wait]             59.999s, 59.999s, 488.375µs
Latencies     [min, mean, 50, 90, 95, 99, max]  289.375µs, 644.858µs, 536.259µs, 753.1µs, 976.279µs, 2.946ms, 34.088ms
Bytes In      [total, mean]                     1980000, 33.00
Bytes Out     [total, mean]                     0, 0.00
Success       [ratio]                           100.00%
Status Codes  [code:count]                      200:60000  
Error Set:
```

`bench/out/metrics-20261125T223727Z/queries.txt` (file name, evaluation `time=`, PromQL):

```
p99-full-1m.json @ 1795646317
  histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[1m])) by (le))
buckets-full.json @ 1795646317
  sum(increase(lb_routing_decision_seconds_bucket[60s])) by (le)
p99-steady.json @ 1795646281
  histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[19s])) by (le))
buckets-steady.json @ 1795646281
  sum(increase(lb_routing_decision_seconds_bucket[19s])) by (le)
```

`bench/out/metrics-20261125T223727Z/verdict.txt`:

```
## steady state: t=[5s, 24s] before the kill, all backends UP
[steady] p99 falls in the ≤ 2.5µs bucket (bucket resolution: (1µs, 2.5µs]); 18899 of 18998 observations (99.4801%) are ≤ 2.5µs
[steady] cumulative buckets:
[steady]   le=1µs             18193  (95.7608%)
[steady]   le=2.5µs           18899  (99.4801%)
[steady]   le=5µs             18977  (99.8900%)
[steady]   le=10µs            18987  (99.9400%)
[steady]   le=25µs            18996  (99.9900%)
[steady]   le=50µs            18996  (99.9900%)
[steady]   le=100µs           18998  (100.0000%)
[steady]   le=250µs           18998  (100.0000%)
[steady]   le=500µs           18998  (100.0000%)
[steady]   le=1ms             18998  (100.0000%)
[steady]   le=2.5ms           18998  (100.0000%)
[steady]   le=5ms             18998  (100.0000%)
[steady]   le=+Inf            18998  (100.0000%)
[steady] histogram_quantile returned 0.000002306370967741936 (= 2.306µs). This is Prometheus' linear interpolation inside a bucket, not an exact value.

## full run: t=[0s, 60s], includes kill of backend3 at 25s and restart at 40s
[full] p99 falls in the ≤ 2.5µs bucket (bucket resolution: (1µs, 2.5µs]); 52877 of 53179 observations (99.4320%) are ≤ 2.5µs
[full] cumulative buckets:
[full]   le=1µs             50701  (95.3403%)
[full]   le=2.5µs           52877  (99.4320%)
[full]   le=5µs             53121  (99.8900%)
[full]   le=10µs            53141  (99.9280%)
[full]   le=25µs            53167  (99.9780%)
[full]   le=50µs            53174  (99.9900%)
[full]   le=100µs           53179  (100.0000%)
[full]   le=250µs           53179  (100.0000%)
[full]   le=500µs           53179  (100.0000%)
[full]   le=1ms             53179  (100.0000%)
[full]   le=2.5ms           53179  (100.0000%)
[full]   le=5ms             53179  (100.0000%)
[full]   le=+Inf            53179  (100.0000%)
[full, rate[1m] at load end] histogram_quantile returned 0.0000023416202346041052 (= 2.342µs). This is Prometheus' linear interpolation inside a bucket, not an exact value.
```

Raw Prometheus API responses:

`p99-steady.json`
```json
{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1795646281,"0.000002306370967741936"]}]}}
```

`p99-full-1m.json`
```json
{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1795646317,"0.0000023416202346041052"]}]}}
```

`buckets-steady.json`
```json
{"status":"success","data":{"resultType":"vector","result":[{"metric":{"le":"1e-06"},"value":[1795646281,"18192.742177346794"]},{"metric":{"le":"2.5e-06"},"value":[1795646281,"18899.33020093972"]},{"metric":{"le":"5e-06"},"value":[1795646281,"18977.206837948615"]},{"metric":{"le":"1e-05"},"value":[1795646281,"18986.703988803358"]},{"metric":{"le":"2.5e-05"},"value":[1795646281,"18996.201139658104"]},{"metric":{"le":"5e-05"},"value":[1795646281,"18996.201139658104"]},{"metric":{"le":"0.0001"},"value":[1795646281,"18998.10056982905"]},{"metric":{"le":"0.00025"},"value":[1795646281,"18998.10056982905"]},{"metric":{"le":"0.0005"},"value":[1795646281,"18998.10056982905"]},{"metric":{"le":"0.001"},"value":[1795646281,"18998.10056982905"]},{"metric":{"le":"0.0025"},"value":[1795646281,"18998.10056982905"]},{"metric":{"le":"0.005"},"value":[1795646281,"18998.10056982905"]},{"metric":{"le":"+Inf"},"value":[1795646281,"18998.10056982905"]}]}}
```

`buckets-full.json`
```json
{"status":"success","data":{"resultType":"vector","result":[{"metric":{"le":"1e-06"},"value":[1795646317,"50701.137401007916"]},{"metric":{"le":"2.5e-06"},"value":[1795646317,"52877.09710823134"]},{"metric":{"le":"5e-06"},"value":[1795646317,"53120.64294056475"]},{"metric":{"le":"1e-05"},"value":[1795646317,"53140.849800015996"]},{"metric":{"le":"2.5e-05"},"value":[1795646317,"53167.43777297816"]},{"metric":{"le":"5e-05"},"value":[1795646317,"53173.818886489076"]},{"metric":{"le":"0.0001"},"value":[1795646317,"53179.136481081514"]},{"metric":{"le":"0.00025"},"value":[1795646317,"53179.136481081514"]},{"metric":{"le":"0.0005"},"value":[1795646317,"53179.136481081514"]},{"metric":{"le":"0.001"},"value":[1795646317,"53179.136481081514"]},{"metric":{"le":"0.0025"},"value":[1795646317,"53179.136481081514"]},{"metric":{"le":"0.005"},"value":[1795646317,"53179.136481081514"]},{"metric":{"le":"+Inf"},"value":[1795646317,"53179.136481081514"]}]}}
```

Prometheus' stored samples of the routing counter, showing the first scrape at t0+9.32 s (t0 = 1795646257). Queried afterwards with `curl -G localhost:9090/api/v1/query --data-urlencode 'query=lb_routing_decision_seconds_count[60s]' --data-urlencode time=1795646317`:

```json
{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"__name__":"lb_routing_decision_seconds_count","instance":"lb:9100","job":"lb"},"values":[[1795646266.320,"8555"],[1795646271.324,"13558"],[1795646276.323,"18557"],[1795646281.324,"23558"],[1795646286.324,"28558"],[1795646291.324,"33558"],[1795646296.324,"38557"],[1795646301.324,"43558"],[1795646306.323,"48557"],[1795646311.324,"53558"],[1795646316.324,"58558"]]}]}}
```

`bench/out/metrics-20261125T223727Z/metrics-lb.txt`: the `lb_` lines of `/metrics`, scraped 15 s after load end. To keep this short, two groups of lines are left out: the 81 zero-valued `lb_requests_total` series (17 pre-created codes × 5 backends, minus the 5 non-zero `200` series, plus `{backend="none",code="503"}` at 0), and the upstream bucket lines of every backend except b3. The full file is in `bench/out/` (gitignored).

```
# HELP lb_backend_state Health state: 0=UP 1=SUSPECT 2=DOWN 3=RECOVERING.
# TYPE lb_backend_state gauge
lb_backend_state{backend="b1"} 0
lb_backend_state{backend="b2"} 0
lb_backend_state{backend="b3"} 0
lb_backend_state{backend="b4"} 0
lb_backend_state{backend="b5"} 0
# HELP lb_backend_state_transitions_total Health state changes.
# TYPE lb_backend_state_transitions_total counter
lb_backend_state_transitions_total{backend="b3",from="DOWN",to="RECOVERING"} 1
lb_backend_state_transitions_total{backend="b3",from="RECOVERING",to="UP"} 1
lb_backend_state_transitions_total{backend="b3",from="SUSPECT",to="DOWN"} 1
lb_backend_state_transitions_total{backend="b3",from="UP",to="SUSPECT"} 1
# HELP lb_backend_up 1 if the backend is routable (UP or SUSPECT), else 0.
# TYPE lb_backend_up gauge
lb_backend_up{backend="b1"} 1
lb_backend_up{backend="b2"} 1
lb_backend_up{backend="b3"} 1
lb_backend_up{backend="b4"} 1
lb_backend_up{backend="b5"} 1
# HELP lb_failovers_total Requests whose selection skipped the key's owner because it was not routable (DOWN or RECOVERING).
# TYPE lb_failovers_total counter
lb_failovers_total 2998
# HELP lb_passive_reports_dropped_total Passive failure reports dropped because the health checker's channel was full.
# TYPE lb_passive_reports_dropped_total counter
lb_passive_reports_dropped_total 0
# HELP lb_requests_total Client requests, by the backend that produced the response (none: no backend available) and the status code sent to the client. One per request; a retried request counts once, under the second backend.
# TYPE lb_requests_total counter
lb_requests_total{backend="b1",code="200"} 15833
lb_requests_total{backend="b2",code="200"} 12501
lb_requests_total{backend="b3",code="200"} 7799
lb_requests_total{backend="b4",code="200"} 12666
lb_requests_total{backend="b5",code="200"} 11201
# HELP lb_retries_total Second attempts dispatched after a dial-phase error on the first attempt.
# TYPE lb_retries_total counter
lb_retries_total 3
# HELP lb_routing_decision_seconds Duration of the initial backend selection (ring lookup + walk) only; excludes session-key extraction and upstream time.
# TYPE lb_routing_decision_seconds histogram
lb_routing_decision_seconds_bucket{le="1e-06"} 57043
lb_routing_decision_seconds_bucket{le="2.5e-06"} 59648
lb_routing_decision_seconds_bucket{le="5e-06"} 59936
lb_routing_decision_seconds_bucket{le="1e-05"} 59958
lb_routing_decision_seconds_bucket{le="2.5e-05"} 59988
lb_routing_decision_seconds_bucket{le="5e-05"} 59995
lb_routing_decision_seconds_bucket{le="0.0001"} 60000
lb_routing_decision_seconds_bucket{le="0.00025"} 60000
lb_routing_decision_seconds_bucket{le="0.0005"} 60000
lb_routing_decision_seconds_bucket{le="0.001"} 60000
lb_routing_decision_seconds_bucket{le="0.0025"} 60000
lb_routing_decision_seconds_bucket{le="0.005"} 60000
lb_routing_decision_seconds_bucket{le="+Inf"} 60000
lb_routing_decision_seconds_sum 0.03255539100000093
lb_routing_decision_seconds_count 60000
# HELP lb_upstream_duration_seconds Per upstream attempt: time from RoundTrip start (including dial) to response headers or error. Excludes body streaming.
# TYPE lb_upstream_duration_seconds histogram
lb_upstream_duration_seconds_sum{backend="b1"} 2.500325288999991
lb_upstream_duration_seconds_count{backend="b1"} 15833
lb_upstream_duration_seconds_sum{backend="b2"} 2.021785956999998
lb_upstream_duration_seconds_count{backend="b2"} 12501
lb_upstream_duration_seconds_bucket{backend="b3",le="0.0001"} 475
lb_upstream_duration_seconds_bucket{backend="b3",le="0.00025"} 7435
lb_upstream_duration_seconds_bucket{backend="b3",le="0.0005"} 7693
lb_upstream_duration_seconds_bucket{backend="b3",le="0.001"} 7762
lb_upstream_duration_seconds_bucket{backend="b3",le="0.0025"} 7796
lb_upstream_duration_seconds_bucket{backend="b3",le="0.005"} 7799
lb_upstream_duration_seconds_bucket{backend="b3",le="0.01"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="0.025"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="0.05"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="0.1"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="0.25"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="0.5"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="1"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="2.5"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="5"} 7802
lb_upstream_duration_seconds_bucket{backend="b3",le="+Inf"} 7802
lb_upstream_duration_seconds_sum{backend="b3"} 1.2643261369999999
lb_upstream_duration_seconds_count{backend="b3"} 7802
lb_upstream_duration_seconds_sum{backend="b4"} 2.0348484579999924
lb_upstream_duration_seconds_count{backend="b4"} 12666
lb_upstream_duration_seconds_sum{backend="b5"} 1.8347236519999996
lb_upstream_duration_seconds_count{backend="b5"} 11201
```

`bench/out/metrics-20261125T223727Z/backends.json`:

```
[{"id":"b1","state":"UP"},{"id":"b2","state":"UP"},{"id":"b3","state":"UP"},{"id":"b4","state":"UP"},{"id":"b5","state":"UP"}]
```

### Raw output: benchmarks

Before (`b90524a` + adapted `bench_test.go`), pass 1:

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkHandler/owner-up-10         	  252466	      5149 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  209923	      4964 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  236206	      5077 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  239131	      4928 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  240646	      5162 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  238766	      5148 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  247650	      5056 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  239184	      5200 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  227480	      5254 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  196113	      5333 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/retry-10            	  176961	      6412 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  189254	      6354 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  191602	      6299 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  163250	      6687 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  190063	      6450 ns/op	   37577 B/op	      49 allocs/op
```

After (`d7d3c8e`), pass 1:

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkHandler/owner-up-10         	  203230	      5895 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  211068	      6170 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  190173	      6139 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  212926	      5866 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  209229	      6344 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  193876	      6021 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  209590	      6135 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  196628	      5855 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  211279	      5898 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  204573	      6028 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/retry-10            	  158070	      7687 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  167737	      7318 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  161474	      7410 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  151156	      7414 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  160666	      7734 ns/op	   37578 B/op	      49 allocs/op
```

Before, pass 2:

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkHandler/owner-up-10         	  200432	      5068 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  239776	      5044 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  241735	      5005 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  244729	      5015 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  223077	      5367 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  248314	      4969 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  241383	      5221 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  219651	      5325 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  251170	      5018 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  236940	      5103 ns/op	   35953 B/op	      32 allocs/op
BenchmarkHandler/retry-10            	  187731	      6256 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  196654	      6145 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  188749	      6386 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  194426	      6201 ns/op	   37577 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  194881	      6355 ns/op	   37577 B/op	      49 allocs/op
```

After, pass 2:

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkHandler/owner-up-10         	  164809	      6395 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  202845	      6099 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  209254	      6133 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  191648	      6157 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  204607	      5767 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  181820	      5884 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  202624	      6015 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  207118	      5844 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  205832	      6100 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/owner-down-10       	  202383	      5991 ns/op	   35954 B/op	      32 allocs/op
BenchmarkHandler/retry-10            	  166874	      7461 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  167251	      7898 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  152628	      7410 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  165360	      7312 ns/op	   37578 B/op	      49 allocs/op
BenchmarkHandler/retry-10            	  157767	      7345 ns/op	   37578 B/op	      49 allocs/op
```

`GOGC=400`, before:

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkHandler/owner-up-10         	  395314	      3084 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  419512	      2985 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  400677	      3090 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  375996	      3278 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  395737	      3119 ns/op	   35939 B/op	      32 allocs/op
```

`GOGC=400`, after:

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/proxy
cpu: Apple M1 Pro
BenchmarkHandler/owner-up-10         	  314721	      5061 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  363760	      3405 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  349576	      3542 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  366759	      3397 ns/op	   35939 B/op	      32 allocs/op
BenchmarkHandler/owner-up-10         	  342715	      3511 ns/op	   35939 B/op	      32 allocs/op
```

`BenchmarkRequestPath` (`d7d3c8e`):

```
goos: darwin
goarch: arm64
pkg: github.com/zhengyicoding/load_balancer/internal/metrics
cpu: Apple M1 Pro
BenchmarkRequestPath-10    	 6107317	       196.9 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestPath-10    	 6103156	       195.2 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestPath-10    	 6225208	       190.9 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestPath-10    	 6379622	       188.6 ns/op	       0 B/op	       0 allocs/op
BenchmarkRequestPath-10    	 6404494	       189.6 ns/op	       0 B/op	       0 allocs/op
```

## M6: discovery

### Environment (M6 runs)

| | |
|---|---|
| Commit | `00b0cceb4f612f3a706159550e6b6080e7d80a86` ("M6: discovery (static hot-reload + EC2 provider)"), clean tree (the script records `dirty=no`) |
| Machine | Apple M1 Pro, 10 CPUs, 17179869184 bytes RAM (16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Go | go1.25.5 darwin/arm64 |
| Docker | Docker version 29.9.3, build 5457199 (Docker Desktop): LB + backend1–6, Prometheus running but unused by this test |
| Load generator | vegeta v12.12.0 (installed to a temp dir, not in go.mod), same host as Docker |
| Date | 2026-11-25, load started 23:21:31 UTC |

Command, from the repo root:

```
make discovery-test    # bench/discovery.sh with defaults
```

Procedure (`bench/discovery.sh` defaults):
- **Config.** The LB runs on a scratch copy of `deploy/docker/lb/` (`LB_CONFIG_DIR`), mounted as a directory at `/etc/lb`. `lb.yaml` lists b1–b5. `backend6` (`b6`) runs in compose but is not in the file. The script checks the LB banner (`discovery=static/2s`) and that the container sees the scratch file.
- **Load.** Each of 10 runs is vegeta at 500 rps for 36 s, cycling over 1000 fixed `X-Session-Id` keys (18000 requests per run).
- **Writes.** Every write replaces `lb.yaml` by rename (a new inode, as an editor does):
  - at 5 s, plus a random 0–2000 ms: a copy that adds `b6`;
  - at 17 s, plus a random 0–2000 ms: the original (b6 removed);
  - at 24 s: a truncated file that ends mid-mapping and doesn't parse, held 6 s;
  - then the original again, held 3 s.
  The random delay spreads the writes across the LB's 2 s poll cycle. Without it, every write lands at the same point in the cycle (see "How to read these numbers").
- **Measurement.** `bench/discoverystat` polls `/debug/backends` every 10 ms after each write and analyzes vegeta's per-request results. All times use one host clock.

### Definitions

- **(a) In the ring:** write → first `/debug/backends` response that lists `b6`, in any state (normally RECOVERING). This is when `b6` is in the stored snapshot's ring.
- **(a′) Routable:** write → first `/debug/backends` response that shows `b6` UP.
- **(b) First request:** write → vegeta send time of the first request `b6` answered.
- **Removal:** write → first `/debug/backends` response without `b6`, and write → send time of the last request `b6` answered.
- **Failed request:** a transport error or a non-2xx status, counted by phase (before the add, during the add, while b6 is in, during the removal, after the removal including the invalid write).
- **Moved keys:** each key's backend before the add, compared with its backend while `b6` was UP. "Unnecessary" means a key moved between two of b1–b5. After the removal, each key must be back on its pre-add backend.
- Poll-based times are upper bounds: the change happened at most one 10 ms poll interval plus one round trip earlier.

### Results

| | Value |
|---|---|
| Failed requests, all phases, 10 runs | **0 of 180000** (vegeta: 180000 × 200, 0 errors) |
| **(a)** add write → b6 in the ring (`/debug/backends`) | **median 1359.9 ms, max 1985.5 ms** |
| (a′) add write → b6 UP | median 2324.3 ms, max 2991.8 ms |
| (b) add write → first request b6 answered | median 2322.1 ms, max 2991.0 ms |
| remove write → b6 gone from `/debug/backends` | median 1191.8 ms, max 1966.0 ms |
| remove write → last request b6 answered (send time) | median 1177.2 ms, max 1961.2 ms |
| Keys moved on add (N=5 → 6) | 179 of 1000 (17.90%) in every run, all to b6; theory 1/(N+1) = 16.67% |
| Unnecessary moves (between b1–b5) | 0 in every run |
| Keys back on their original backend after removal | 1000 of 1000 in every run |
| Invalid write: `/debug/backends` unchanged for the 6 s hold | yes, in all 10 runs (514–525 polls per run) |
| Invalid write: `lb_discovery_errors_total{provider="static",reason="parse"}` | +3 per run (one per 2 s poll during the hold), 30 at the end |
| Restore of the valid file: `/debug/backends` unchanged for 3 s | yes, in all 10 runs |
| `lb_discovery_membership_changes_total` at the end | 20 (10 adds + 10 removals; restores were no-ops) |
| SPEC M6 target "added to the ring within 3 s without dropping requests" | met: (a) max 1985.5 ms, 0 failed requests |

How to read these numbers:

- **Which number backs "within 3 s".** The SPEC says "adds it to the ring within 3 s", which is (a), and (a) is bounded by the 2 s poll plus build time. (b) is a different, larger number: after the backend is in the ring it is RECOVERING and must pass 3 probes (the first immediately, then two at 500 ms ± 10%) before it gets traffic. So (a′) − (a) was 940.6–1084.9 ms across the runs. (b)'s max here, 2991.0 ms, is under 3 s by only 9 ms. Its worst case is about 2 s + 1.1 s, so it can exceed 3 s. Don't present (b) as a 3 s guarantee.
- **(b) is sometimes slightly below (a′).** (a′) is a poll observation, an upper bound on when b6 became UP, while (b) is a send time. Runs 3, 4, 6, 7, 8 and 10 show (b) a few ms earlier than (a′).
- **Removal drops nothing.** b6 kept answering requests until the removal took effect (up to 1961.2 ms after the write), and no request failed in the removal phase. Requests already in flight on b6 finish on the old snapshot's handler (also covered by `TestRemovedBackendFinishesInFlight`).
- **Moved keys are one measurement, repeated.** Every run uses the same 1000 keys on the same ring, so 179/1000 is identical in all 10 runs. That isn't ten independent samples. At N=5, 1/(N+1) is 16.67%. This is **not** the < 5% redistribution claim, which needs N ≥ 20 (M3, `cmd/rebalance-sim`).
- **Why the writes are randomized.** In uncommitted trial runs, writes at whole seconds after the load started hit only one or two points in the 2 s poll cycle, and (a) came out at about 1.06 s or about 0.05 s. That understates the worst case. Those trials aren't reported here. This run uses `PHASE_JITTER_MS=2000`, and (a) spans 252.9–1985.5 ms.
- **Scope.** One machine, Docker Desktop, 5 → 6 backends, GETs only, static provider. The EC2 provider is covered only by unit tests against a mocked `DescribeInstances` (M9 runs it on AWS).
- **Resume wording should match what was measured.** For example: "hot-added backends join the hash ring within 2 s of a config write (max 1985.5 ms over 10 runs, 500 rps) and removals complete with 0 failed requests of 180000; invalid config writes are rejected with no effect". Don't say "serves traffic within 3 s" unless you cite (b) and its 2991.0 ms max.

### Raw output: `make discovery-test`

`bench/out/discovery-20261125T232123Z/env.txt`:

```
date_utc=2026-11-25T23:21:31Z
commit=00b0cceb4f612f3a706159550e6b6080e7d80a86 dirty=no
lb_config=deploy/docker/lb/lb.yaml (scratch copy in bench/out/discovery-20261125T232123Z/conf, directory-mounted)
runs=10 rate=500 duration=36s keys=1000 phase_jitter_ms=2000 add_at=5s remove_at=17s invalid_at=24s hold=6s restore_hold=3s poll_interval=10ms vegeta=v12.12.0
go=go version go1.25.5 darwin/arm64
docker=Docker version 29.9.3, build 5457199
machine=Apple M1 Pro cpus=10
```

`bench/out/discovery-20261125T232123Z/summary.txt`:

```
run  appear_ms     up_ms  first_ms   gone_ms   last_ms  failed    moved/keys  unnec  post!= invalid  restore
1       1678.4    2743.3    2754.6     160.5     124.5       0    179/1000        0       0    true     true
2        397.9    1397.2    1398.8    1705.5    1680.8       0    179/1000        0       0    true     true
3       1985.5    2991.8    2991.0     206.2     200.8       0    179/1000        0       0    true     true
4       1049.5    2037.7    2030.0     255.0     245.5       0    179/1000        0       0    true     true
5       1670.3    2610.9    2614.1    1006.0    1000.8       0    179/1000        0       0    true     true
6        252.9    1225.6    1224.4    1377.5    1353.6       0    179/1000        0       0    true     true
7       1801.6    2791.1    2780.3    1897.6    1876.5       0    179/1000        0       0    true     true
8       1777.3    2745.2    2740.4    1966.0    1961.2       0    179/1000        0       0    true     true
9        663.0    1747.5    1748.1     835.1     814.5       0    179/1000        0       0    true     true
10       501.8    1469.6    1465.0    1675.7    1655.1       0    179/1000        0       0    true     true

runs=10 requests=180000 failed=0
(a)  add write -> listed in /debug/backends (in ring)   median   1359.9 ms  max   1985.5 ms
(a') add write -> UP (routable)                         median   2324.3 ms  max   2991.8 ms
(b)  add write -> first request served (send time)      median   2322.1 ms  max   2991.0 ms
     remove write -> gone from /debug/backends          median   1191.8 ms  max   1966.0 ms
     remove write -> last request served (send time)    median   1177.2 ms  max   1961.2 ms
keys moved on add, per run: 17.90%..17.90% of keys seen (theory 1/(N+1) = 16.67%); summed over runs: 1790 moved, 1790 to the new backend, 0 unnecessary
keys back on their original owner after removal: 10000/10000 (mismatches 0)
PASS: 0 failed requests; every add listed within 3s; no unnecessary moves; invalid write ignored
```

Discovery series from `bench/out/discovery-20261125T232123Z/metrics.txt` (scraped after the last run):

```
lb_discovery_backends 5
lb_discovery_errors_total{provider="static",reason="parse"} 30
lb_discovery_last_ok{provider="static"} 1
lb_discovery_last_success_timestamp_seconds{provider="static"} 1.7956492537722638e+09
lb_discovery_membership_changes_total 20
```

First run's discovery lines from `bench/out/discovery-20261125T232123Z/lb.log` (runs 2–10 repeat the same pattern):

```
2026/11/25 23:21:27 lb listening on [::]:8080 (metrics on [::]:9100) with 5 backends (selector=hashring vnodes=150 debug=false probe=500ms/300ms retry=true discovery=static/2s)
2026/11/25 23:21:37 discovery: membership changed: added=[b6] removed=[] readdressed=[] (6 backends)
2026/11/25 23:21:49 discovery: membership changed: added=[] removed=[b6] readdressed=[] (5 backends)
2026/11/25 23:21:55 discovery: static: keeping last good membership: /etc/lb/lb.yaml: decode config: yaml: line 28: did not find expected ',' or '}'
2026/11/25 23:22:01 discovery: static: /etc/lb/lb.yaml is valid again
```

## M7: TLA+ model checking

### Environment (M7 run)

| | |
|---|---|
| Commit | `7aa6451e2e185d45eccb32fb37570249eba74a85` ("M7: TLA+ verification"), clean tree (`git status --porcelain` empty before the run) |
| Machine | Apple M1 Pro, 10 CPUs, 17179869184 bytes RAM (16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Java | OpenJDK 23.0.2 (Homebrew, arm64; `os.arch = aarch64`) |
| TLC | `tla2tools.jar` v1.7.4, "TLC2 Version 2.19 of 08 August 2024 (rev: 5a47802)", SHA-256 `936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88` (pinned in `tla/tlc.sh`) |
| TLC settings | `-workers auto` (10 workers) for the two correct-model runs and the liveness mutation, `-workers 1` for retry-off, the safety mutations and the witnesses; 3641 MB heap (JVM default); `-lncheck final` for the liveness run only |
| Date | 2026-11-29, run 21:44:22 → 22:14:02 UTC (TLC's own log timestamps are local time, UTC−8) |

Command, from the repo root:

```
make tla    # tla/tlc.sh with defaults
```

Environment commands: `git rev-parse HEAD`, `git status --porcelain`, `sysctl -n machdep.cpu.brand_string hw.ncpu hw.memsize`, `sw_vers`, `java -version`, `java -XshowSettings:properties -version`, `date -u`. Full TLC logs were in `tla/states/log/` (gitignored); the script's output is copied below.

### Results

Models and properties are defined in ARCHITECTURE.md "TLA+ model (M7)". All runs are exhaustive breadth-first searches (no simulation, no state bound).

| Run | Model | Expected | Result | Distinct states | Depth | Wall |
|---|---|---|---|---|---|---|
| `LoadBalancer.cfg`: 4 safety properties + `TypeOK` | 3 × 3 | no error | no error | 10311616 (127909984 generated) | 36 | 3m41s |
| `LoadBalancerLiveness.cfg`: `CrashDetected`, `RequestsAnswered` + `TypeOK` | 3 × 1 | no error | no error | 3703744 (45615424 generated; 14814976 nodes in the liveness graph) | 36 | 25m35s |
| `LoadBalancerBuggy.cfg`: retry off | 3 × 3 | `RetryCoversDialFailure` violated by a first-attempt, retryable dial error answered 502 | as expected | 842 | 3 | 0m01s |
| `Bug=anytarget` | 3 × 3 | `AffinityHolds` violated | as expected | 73 | 2 | 0m01s |
| `Bug=routedown` | 3 × 3 | `NeverRouteToDown` violated | as expected | 921 | 3 | 0m01s |
| `Bug=brokenok` | 3 × 3 | `NeverCompleteOnDead` violated | as expected | 21437 | 5 | 0m01s |
| `SpecNoProbeFairness` | 3 × 1 | `CrashDetected` violated | as expected (TLC: "Temporal properties were violated") | 84941 | n/a | 0m04s |
| Witnesses W1–W12 | 3 × 3 | each violated (situation reachable) | all 12 as expected; traces of 2–7 states | — | — | 0m01s–0m03s each |
| **Total `make tla`** | | | all checks passed | | | **29m39s** |

The liveness run's 25m35s splits into the state search (16m47s, 13:48:04 → 14:04:51 local) and the final liveness check over 4 branches of the 14814976-node graph ("Finished checking temporal properties in 08min 46s").

TLC's fingerprint-collision estimates (probability that some reachable state was not checked):
- `LoadBalancer.cfg`: calculated (optimistic) 6.6E-5, based on the actual fingerprints 1.0E-6.
- `LoadBalancerLiveness.cfg`: calculated (optimistic) 8.4E-6, based on the actual fingerprints 3.8E-5.

How to read these numbers:

- **What is proven.** On the model, for every behaviour of 3 backends and 3 sessions with one request slot: the LB only dispatches to a backend whose view is UP or SUSPECT (`NeverRouteToDown`), and no request succeeds on a dead backend or a crash-severed connection (`NeverCompleteOnDead`). "Never routes to a failed server" must be stated as these two invariants. The LB cannot detect a crash instantly; witness W1 shows TLC reaching a dead backend still viewed as SUSPECT.
- **Scope.** The guarantees are about the model, not the Go code. The model's correspondence to the code is argued in ARCHITECTURE.md (action → Go table), not checked mechanically. The model has 3 backends, 3 sessions (1 for liveness) and `MaxInflight = 1`. Liveness on 3 × 1 is justified in ARCHITECTURE.md "Why liveness runs on one session".
- **Mutation and witness runs stop at the first counterexample**, so their state counts measure how quickly TLC finds the bug, not the model's size. The liveness mutation runs with 10 workers and periodic liveness checking, so its state count depends on when the check fires and varies between runs. That `make tla` passes depends only on the violation being reported, not on the count.
- **`make tla` does not check that each mutation violates *only* its target.** `make tla-full` adds those four full 3 × 3 searches; it was not run here.
- **Wall times** are for this machine and JVM. About 86% of the total is the liveness run.

### Raw output: `make tla`

```
tla/tlc.sh
== LoadBalancer.cfg (correct model, safety; 3 backends x 3 sessions)
   OK: no error. distinct states 10311616, depth 36, TLC 03min, wall 3m41s
== LoadBalancerLiveness.cfg (correct model, liveness; 3 backends x 1 session)
   OK: no error. distinct states 3703744, depth 36, TLC 25min, wall 25m35s
== LoadBalancerBuggy.cfg (retry off)
   OK: RetryCoversDialFailure violated by a first-attempt dial error -> 502. distinct states 842, depth 3, TLC 00s, wall 0m01s
      before: inflight = <<[s |-> s1, b |-> b1, att |-> 1, rt |-> TRUE, ph |-> "dial"]>>
      after:  inflight = <<None>>, rsp = "502"
== mutations
   OK: Bug=anytarget violates AffinityHolds (distinct states 73, depth 2, TLC 00s, wall 0m01s)
   OK: Bug=routedown violates NeverRouteToDown (distinct states 921, depth 3, TLC 00s, wall 0m01s)
   OK: Bug=brokenok violates NeverCompleteOnDead (distinct states 21437, depth 5, TLC 00s, wall 0m01s)
   OK: no Probe fairness violates CrashDetected (distinct states 84941, depth n/a, TLC 03s, wall 0m04s)
== witnesses (each must be violated)
   OK: W1_DeadButSuspectState reachable in 2 states, wall 0m01s
   OK: W2_StaleProbeOK reachable in 4 states, wall 0m01s
   OK: W3_RetryDispatched reachable in 4 states, wall 0m01s
   OK: W4_RetrySucceeded reachable in 6 states, wall 0m01s
   OK: W5_CrashMidFlight reachable in 5 states, wall 0m01s
   OK: W6_DialAfterDownState reachable in 4 states, wall 0m01s
   OK: W7_PassiveDown reachable in 6 states, wall 0m02s
   OK: W8_StragglerState reachable in 5 states, wall 0m01s
   OK: W9_FailedOverState reachable in 2 states, wall 0m01s
   OK: W10_Failback reachable in 7 states, wall 0m03s
   OK: W11_NoBackendState reachable in 4 states, wall 0m01s
   OK: W12_SecondDialError reachable in 5 states, wall 0m01s
== wall time per run
   correct                      3m41s
   liveness                     25m35s
   buggy                        0m01s
   mut-anytarget                0m01s
   mut-routedown                0m01s
   mut-brokenok                 0m01s
   mut-noprobefair              0m04s
   W1_DeadButSuspectState       0m01s
   W2_StaleProbeOK              0m01s
   W3_RetryDispatched           0m01s
   W4_RetrySucceeded            0m01s
   W5_CrashMidFlight            0m01s
   W6_DialAfterDownState        0m01s
   W7_PassiveDown               0m02s
   W8_StragglerState            0m01s
   W9_FailedOverState           0m01s
   W10_Failback                 0m03s
   W11_NoBackendState           0m01s
   W12_SecondDialError          0m01s
   total (make tla)             29m39s
make tla: all checks passed (logs in tla/states/log/)
```
