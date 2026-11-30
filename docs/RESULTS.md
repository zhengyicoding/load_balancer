# Results

Every number here is recorded with the exact command, commit hash, machine, and date. Values are copied from the raw output below, without rounding or estimates.

## Environment (M3 runs)

M4 failover runs, M5 metrics runs, M6 discovery runs, the M7 TLC run, the M8 load tests and the M8.5 runs (TLC, 15k overload, soak) have their own environment blocks under [M4: failover](#m4-failover), [M5: metrics](#m5-metrics), [M6: discovery](#m6-discovery), [M7: TLA+ model checking](#m7-tla-model-checking), [M8: load testing](#m8-load-testing) and [M8.5: overload resilience and soak test](#m85-overload-resilience-and-soak-test).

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
| `BenchmarkHandler` ns/op median, before → after M5, default GC (owner-up) | 5056.0 → 6136.0 (+1080.0); cause unproven, see M5 section and the M8 re-measurement below | same | `b90524a` vs `d7d3c8e` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: add write → new backend in the ring (`/debug/backends`), 10 runs at 500 rps, N=5 → 6 | median 1359.9 ms, max 1985.5 ms | `make discovery-test` | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: add write → first request served by the new backend (includes 3 health probes) | median 2322.1 ms, max 2991.0 ms | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: remove write → backend gone from `/debug/backends` | median 1191.8 ms, max 1966.0 ms | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: failed requests during add, removal, invalid write and restore | 0 of 180000 | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: keys moved on add (1000 keys, same in every run) | 179 (17.90%), all to the new backend, 0 unnecessary; theory 16.67%; all 1000 back on their original backend after removal | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| Static hot-reload: invalid YAML write | membership and health unchanged in all 10 runs; parse-error counter +3 per 6 s hold | same | `00b0cce` | Apple M1 Pro | 2026-11-25 |
| *(M7, superseded by M8.5)* TLA+ safety (`NeverRouteToDown`, `NeverCompleteOnDead`, `AffinityHolds`, `RetryCoversDialFailure`), 3 backends × 3 sessions | no violation; 10311616 distinct states, depth 36, exhaustive | `make tla` | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| *(M7, superseded by M8.5)* TLA+ liveness (`CrashDetected`, `RequestsAnswered`), 3 backends × 1 session, weak fairness | no violation; 3703744 distinct states, depth 36, exhaustive | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| *(M7, superseded by M8.5)* TLA+ checks have teeth: retry off, 3 safety mutations, 1 liveness mutation | each reported its target property violated (retry off: `RetryCoversDialFailure`, by a first-attempt dial error answered 502) | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| *(M7, superseded by M8.5)* TLA+ non-vacuity witnesses W1–W12 | all 12 reached (traces of 2–7 states) | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| *(M7, superseded by M8.5)* `make tla` wall time, end to end | 29m39s (safety 3m41s, liveness 25m35s, every other run ≤ 4 s) | same | `7aa6451` | Apple M1 Pro | 2026-11-29 |
| TLA+ safety (M8.5: `NeverRouteToDown` with the panic exception, `NeverRouteToUnadmitted`, `PanicRoutesToOwner`, `NeverCompleteOnDead`, `AffinityHolds`, `RetryCoversDialFailure` + invariants `TypeOK`, `RoutableAdmitted`, `AdmittedImpliesUp`), 3 backends × 3 sessions, panic threshold 50% | no violation; 20807680 distinct states, depth 36, exhaustive (18m22s) | `make tla` | `935a9a1` | Apple M1 Pro | 2026-11-30 |
| TLA+ safety, same properties, panic off (PanicPct 0), 3 × 3 | no violation; 20807680 distinct states, depth 36 (16m59s) | same | `935a9a1` | Apple M1 Pro | 2026-11-30 |
| TLA+ liveness (M8.5 split): `CrashDetected` on 1 backend with no requests; `RequestsAnswered` on 2 backends × 1 session | no violation; 64 distinct states (depth 10) / 80896 (depth 26), exhaustive | same | `935a9a1` | Apple M1 Pro | 2026-11-30 |
| TLA+ checks have teeth (M8.5): retry off, 7 safety mutations (`anytarget`, `routedown`, `brokenok`, `panicabove`, `panicall`, `nopanic`, `keepadm`), 1 liveness mutation | each reported its target property violated (retry off: `RetryCoversDialFailure`, by a first-attempt retryable dial error answered 502) | same | `935a9a1` | Apple M1 Pro | 2026-11-30 |
| TLA+ non-vacuity witnesses W1–W15 | all 15 reached (traces of 2–7 states) | same | `935a9a1` | Apple M1 Pro | 2026-11-30 |
| `make tla` wall time, end to end (M8.5) | 36m04s (safety 18m22s, panic off 16m59s, every other run ≤ 8 s) | same | `935a9a1` | Apple M1 Pro | 2026-11-30 |
| Load: throughput and errors through the LB (3 vCPUs), 1k / 5k / 10k rps, 3 × 60 s each, N=5, keep-alive | target met in all 9 runs (≥ 9999.9 at 10k), 0 errors, no run flagged | `T3_PREVIEW=1 make load-test` | `b4e9aea` | Apple M1 Pro, Docker VM 10 vCPU / 7.75 GiB | 2026-11-29 |
| Load: end-to-end p50 / p99 through the LB, median [min, max] of 3 | 1k 0.253 / 0.735 [0.667, 1.900] ms; 5k 0.260 / 0.910 [0.778, 0.934] ms; 10k 0.313 / **10.608 [6.074, 26.685]** ms (10k tail cause not established) | same | `b4e9aea` | same | 2026-11-29 |
| Load: LB-added latency, median(lb) − median(direct-rr), p50 / p99 | 1k +0.104 / +0.246 ms; 5k +0.134 / +0.501 ms; 10k +0.184 / +10.138 ms | same | `b4e9aea` | same | 2026-11-29 |
| Load: routing decision p99 (exact `/metrics` diff; Prometheus agrees) | ≤ 2.5 µs bucket at 1k; ≤ 1 µs bucket at 5k and 10k (all reps) | same | `b4e9aea` | same | 2026-11-29 |
| Load: knee (separate run) | 15k: 6.9876% errors (503, LB CPU 290.5% of 300%, healthy backends marked DOWN); 20k: 54.4341% errors | `RATES="15000 20000" REPS=1 TARGETS=lb ... make load-test` | `b4e9aea` | same | 2026-11-30 |
| `BenchmarkHandler` gap before → M5 (re-measured; median ns/op owner-up / owner-down / retry) | +737.5 / +1030.0 / +1041.5; with `GOGC=off` +233.5 (owner-up, noisy); GC cycles +7.5%; narrowed to GC side effect + ~190 ns metric work, not proven | see M8 section | `b90524a` vs `d7d3c8e` | Apple M1 Pro | 2026-11-30 |
| 15k overload, panic off vs on: errors, median [min, max] of 3 runs each, alternated | off **19.5374%** [11.0211, 22.8696] (almost all 503, no backend routable) → on **0.0984%** [0, 1.1269] (all 502, no 503); the on arm achieved a lower send rate (median 12823.0 vs 14712.5 rps) | `LB_CONFIG=lb.panic-off.yaml` / `lb.yaml` `RATES=15000 REPS=1 TARGETS=lb ... make load-test` | `935a9a1` | Apple M1 Pro, Docker VM 10 vCPU / 7.75 GiB | 2026-11-30 |
| 15k overload, panic off vs on: end-to-end p99, median [min, max] | off 1050.088 [968.361, 1541.607] ms → on **3768.630 [2510.209, 4638.356] ms** (LB CPU-saturated in both arms) | same | `935a9a1` | same | 2026-11-30 |
| 15k overload: LB container memory max (`docker stats`), median [min, max] | off 1179.6 [1179.6, 1311.7] MiB; on 1360.9 [1280.0, 1370.1] MiB (99–169 MiB at 10k in M8) | same | `935a9a1` | same | 2026-11-30 |
| Soak, 5000 rps × 30 min (9M requests, 0 errors), run 2 | **PLATEAU at 5000 rps**: heap in use, goroutines, RSS and open fds not growing in the second half (CIs include 0); growth < 5% per 15 min not detectable; run 1 invalid (host slept) | `caffeinate -s -i make soak-test` | `935a9a1` | same | 2026-11-30 |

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
  Both verdicts are ratios over the samples present, so they are valid for those intervals. The exact whole-run figure is the LB's own histogram in `/metrics`, a fresh process that served only this load (60000 = vegeta's count), and it lands in the same bucket. `bench/metrics.sh` should wait for a first scrape before starting load. **Fixed in M8 (`b4e9aea`):** it now waits for a Prometheus sample of `lb_routing_decision_seconds_count` newer than the LB container's start before starting load, and records it in `env.txt`. The M5 numbers here predate the fix and were not rerun.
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
- **The time cost is not explained.** The added work costs about 190 ns per request when measured alone. The full-path benchmark is 829–1080 ns slower (median) at default GC and 421 ns slower at `GOGC=400`. A gap that shrinks when GC runs less often suggests a GC effect of this benchmark's very small heap, but that is **unproven** (open item in CLAUDE.md). M8 re-measured and profiled it and narrowed it without closing it: see [M8: `BenchmarkHandler` before and after M5](#benchmarkhandler-before-and-after-m5-the-m5-open-item).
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
- **Scope.** The guarantees are about the model, not the Go code. The model's correspondence to the code is argued in ARCHITECTURE.md (action → Go table), not checked mechanically. The model has 3 backends, 3 sessions (1 for liveness) and `MaxInflight = 1`. Liveness on 3 × 1 was justified in the M7 version of ARCHITECTURE.md; that section is now [ARCHITECTURE.md "Why liveness runs on small models (M8.5)"](ARCHITECTURE.md#why-liveness-runs-on-small-models-m85), which replaced the 3 × 1 run with the M8.5 split (see [M8.5 TLA+](#tla-make-tla)).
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

## M8: load testing

### Environment (M8 runs)

| | |
|---|---|
| Commit | `b4e9aeacf3ea82ae1d9f15e89200a588fd73378f` ("M8: load testing"), clean tree (`dirty=no`) for the main series and the knee run. The two 10k diagnostics ran on the same commit with an uncommitted 7-line change (`dirty=yes`) that only adds the `LABEL` and `LB_GOGC` knobs to `bench/load.sh` and `docker-compose.load.yml`. `LB_GOGC` defaults to 100 (Go's default), and `go_gc_gogc_percent` in each run's `/metrics` confirms the value used. |
| Machine | Apple M1 Pro, `hw.ncpu` 10 (8 P-cores + 2 E-cores, `hw.perflevel0/1.physicalcpu`), 17179869184 bytes RAM (16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Docker | Docker version 29.9.3, build 5457199; Docker Desktop 4.100.1 (247138); VM: 10 CPUs (`docker info .NCPU`), 8319438848 bytes (7.75 GiB, `.MemTotal`), kernel 7.0.14-linuxkit |
| CPU pinning | `deploy/docker/docker-compose.load.yml`: vegeta `0-2`, LB `3-5`, backend1–6 `6-8` (shared), Prometheus `9`, checked with `docker inspect .HostConfig.CpusetCpus`. LB banner `gomaxprocs=3` (`=2` for the t3 preview). **These are Docker VM vCPUs. macOS schedules the VM's vCPU threads across physical P-cores and E-cores, so "3 vCPUs" is not 3 dedicated physical cores.** `dockerd` and the VM's own processes are not pinned. |
| Load generator | vegeta v12.12.0, built in `bench/vegeta/Dockerfile` (image `lb-vegeta:v12.12.0`, Go 1.25.14 linux/arm64), run as a container on the compose network |
| Other | Go 1.25.5 darwin/arm64 (host tools, benchmarks), Prometheus `prom/prometheus:v3.5.0` scraping `lb:9100` every 5 s, LB config `deploy/docker/lb/lb.yaml` (N=5, vnodes 150, retry on, `pprof: true`) |
| Dates (UTC) | 2026-11-29. Main series 23:20:17 → 00:07:36 (into 2026-11-30); knee 00:07:53 → 00:13:26; GOGC=400 diagnostic 00:15:33 → 00:17:40; `BenchmarkHandler` profiling from 00:18:00 (after `make down`); control diagnostic 00:21:24 → 00:23:28 |

Commands, from the repo root, in this order:

```
T3_PREVIEW=1 make load-test                                                        # main series + host comparison + profile + t3 preview
RATES="15000 20000" REPS=1 TARGETS=lb HOST_COMPARE=0 PROFILE=0 T3_PREVIEW=0 make load-test   # knee (separate, labelled)
LABEL=diag-gogc400 LB_GOGC=400 RATES=10000 REPS=1 TARGETS=lb HOST_COMPARE=0 PROFILE=0 T3_PREVIEW=0 make load-test
make down; # then the BenchmarkHandler commands listed in that section below
LABEL=diag-control-gogc100 LB_GOGC=100 RATES=10000 REPS=1 TARGETS=lb HOST_COMPARE=0 PROFILE=0 T3_PREVIEW=0 make load-test
```

Raw output: `bench/out/load-20261129T232017Z` (main), `load-20261130T000753Z` (knee), `load-20261130T001533Z` (GOGC=400), `load-20261130T002124Z` (control). Each run directory holds `meta.json`, `attack.bin`, `results.csv`, `vegeta-report.txt`, `stats.txt`, `metrics-start.txt`/`metrics-end.txt`, `prom-buckets.json`, `prom-routing.txt`, `row.json`/`row.txt`.

### Method

Set out in ARCHITECTURE.md "Load testing and profiling (M8)". In short:
- **No port forwarding in the path.** vegeta runs inside the Docker VM and targets `lb:8080` directly.
- **Fresh containers.** Each series starts with `down` + `up`, and load waits for Prometheus' first scrape of the LB.
- **Targets.** `lb` is the LB. `direct-rr` sends key i to backend((i mod 5)+1) round-robin, with no LB; it is the baseline. `direct-single` sends every key to backend1 and is shown for context only.
- **Order.** `for rep { for rate { for target } }`, 3 reps.
- **Run shape.** Each run is one 70 s attack: 10 s warmup (dropped) + 60 s measured, followed by 15 s of cooldown.
- **Traffic.** GETs only, `X-Session-Id` over 10,000 fixed keys (`k00000`–`k09999`), the same keys for every target.
- **Latency.** p50/p99/max are exact nearest-rank values over every request in the window, as vegeta measures them (send → response).
- **Rates.** The achieved rate is requests sent in the window / 60 s.
- **Routing decision.** p99 is reported as the histogram bucket it falls in. The exact value comes from the LB `/metrics` diff over the window; the Prometheus value from `increase(...[60s])` at end + 5 s.
- **Flags.** `GENERATOR-LIMITED`: achieved rate < 99% of target, or vegeta's max CPU ≥ 90% of its cpuset. `NOT-SUSTAINED`: any error, or throughput < 99% of target. Flagged runs are excluded from LB results.

**Scope of every number in this section:**
- **Persistent connections only.** vegeta (keep-alive) and the LB→backend `http.Transport` (keep-alive, `max_idle_conns_per_host` 100) both reuse connections. The numbers describe a persistent-connection workload. Per-connection setup cost (a new TCP connection per request) is not measured.
- **Shared laptop.** One machine runs everything; the cpusets are VM vCPUs, as described above.
- **Small workload.** 5 backends; GETs with no body; tiny responses (about 33 bytes, `cmd/backend` echo).

### Results: main series (3 reps per cell, median [min, max])

All 30 runs (27 main + host comparison, profile, t3 preview) had **0 errors**, were **unflagged**, and achieved 99.99–100.00% of the target rate.

| Rate | Target | Throughput (req/s) | p50 ms | p99 ms | max ms | LB CPU max / 300% |
|---|---|---|---|---|---|---|
| 1000 | lb | 1000.0 [1000.0, 1000.0] | 0.253 [0.250, 0.302] | 0.735 [0.667, 1.900] | 45.141 [6.329, 57.159] | 25–39% |
| 1000 | direct-rr | 1000.0 | 0.149 [0.140, 0.155] | 0.489 [0.478, 0.516] | 9.492 [7.436, 21.780] | – |
| 1000 | direct-single | 1000.0 | 0.130 [0.128, 0.130] | 0.369 [0.360, 0.395] | 4.833 [3.755, 7.891] | – |
| 5000 | lb | 5000.0 [5000.0, 5000.0] | 0.260 [0.257, 0.265] | 0.910 [0.778, 0.934] | 66.629 [8.178, 96.365] | 101–112% |
| 5000 | direct-rr | 5000.0 | 0.127 [0.126, 0.133] | 0.409 [0.360, 0.450] | 10.331 [5.431, 19.547] | – |
| 5000 | direct-single | 5000.0 | 0.128 [0.127, 0.128] | 0.556 [0.389, 0.608] | 18.741 [9.980, 35.451] | – |
| 10000 | lb | 10000.0 [9999.9, 10000.0] | 0.313 [0.312, 0.315] | **10.608 [6.074, 26.685]** | 149.032 [87.507, 314.846] | 196–222% |
| 10000 | direct-rr | 10000.0 | 0.129 [0.127, 0.138] | 0.470 [0.423, 0.919] | 33.196 [15.340, 54.438] | – |
| 10000 | direct-single | 10000.0 [9999.9, 10000.0] | 0.125 [0.124, 0.128] | 0.622 [0.491, 1.342] | 34.490 [23.968, 61.558] | – |

**LB-added latency** = median(lb) − median(direct-rr). This is a difference of percentiles, not a percentile of per-request differences:

| Rate | p50 | p99 |
|---|---|---|
| 1000 | +0.104 ms (0.253 − 0.149) | +0.246 ms (0.735 − 0.489) |
| 5000 | +0.134 ms (0.260 − 0.127) | +0.501 ms (0.910 − 0.409) |
| 10000 | +0.184 ms (0.313 − 0.129) | +10.138 ms (10.608 − 0.470); the 10k LB tail, see below |

**Routing decision p99** (`lb_routing_decision_seconds`, `Select` only), exact from the `/metrics` diff of each run's window, with Prometheus agreeing on the same bucket in every run:

| Rate | Bucket (all 3 reps) | Share ≤ bucket bound, per rep |
|---|---|---|
| 1000 | **≤ 2.5 µs** (resolution (1 µs, 2.5 µs]) | 99.6669% / 99.3253% / 99.6083% |
| 5000 | **≤ 1 µs** (resolution (0, 1 µs]) | 99.4367% / 99.4760% / 99.4932% |
| 10000 | **≤ 1 µs** (resolution (0, 1 µs]) | 99.4412% / 99.4709% / 99.4070% |

The p99 bucket is lower at 5k and 10k than at 1k. That was observed; the cause was not investigated. Quote it as "routing decision p99 ≤ 2.5 µs (histogram bucket) at 1k–10k rps over 5 backends", never as end-to-end latency.

**Spread across backends** (`lb_requests_total` diff, healthy runs): 10,000 fixed keys on a fixed ring map the same way in every run. Shares were b1 20.97%, b2 18.75%, b3 17.46%, b4 22.70%, b5 20.17% (for example, 10k r1: 125808 / 112477 / 104745 / 136198 / 121000). Max/min was 1.300 in every healthy LB run, and `none` (no routable backend) was 0. This is the ring's imbalance for these 5 IDs at 150 vnodes. direct-rr was exactly 1.000.

**Container CPU** (max over the measured window, from `docker stats` about every 2 s): vegeta peaked at 157% of its 300% (10k), backends at 142% of 300%, and the VM container total at 522% of 1000%. No role reached 90% of its cpuset in any main-series run.

### Results: labelled extra runs (1 rep each; not part of the main series)

| Run | Throughput | p50 ms | p99 ms | max ms | LB CPU max | Note |
|---|---|---|---|---|---|---|
| host-compare, 5000 rps, vegeta on macOS → `localhost:8080` | 5000.0 | 0.473 | 2.394 | 23.432 | 115 / 300% | **Through Docker Desktop's port forwarding: not an LB result.** p50 is 0.213 ms above the in-network LB median (0.260) at the same rate. |
| t3-preview, 5000 rps, LB on 2 vCPUs (`3-4`, `gomaxprocs=2`) | 5000.0 | 0.256 | 1.254 | 48.558 | 85 / 200% (median 77.0%) | Preview of an M9 t3.small; **not an M9 result** (different CPU, burst credits, network) |
| profile, 5000 rps, with a 30 s CPU profile running | 5000.0 | 0.272 | 4.821 | 138.722 | 109 / 300% | Latency includes profiling overhead; used only for the profile below |

### Results: knee (separate run, LB only, 1 rep, fresh containers)

| Rate | Achieved | Throughput | Errors | p50 ms | p99 ms | LB CPU max / median | Flags |
|---|---|---|---|---|---|---|---|
| 15000 | 14765.6 | 13729.7 | **6.9876%** (61906, all 503) | 0.379 | 923.998 | 290.5 / 195.7% of 300% | GENERATOR-LIMITED, NOT-SUSTAINED |
| 20000 | 12833.1 | 5845.5 | **54.4341%** (412992 × 503, 6142 × 502) | 179.645 | 1858.613 | 302.5 / 217.1% of 300% | GENERATOR-LIMITED, NOT-SUSTAINED |

**What saturated:** the LB's CPU. It reached 290.5% and 302.5% of its 3 vCPUs, while the backends peaked at 164% and 172% of theirs.

**Cascade:** the saturated LB then marked healthy backends DOWN. In the 15k window, every backend went UP→SUSPECT→DOWN→RECOVERING→UP twice (`lb_backend_state_transitions_total` diff: 2 per transition per backend). Every 503 is `backend="none"`, meaning no backend was routable. The likely mechanism is that probes from an overloaded LB miss their 300 ms timeout; this is inferred, not measured directly. At 20k there were also 2460 retries and 1239 dropped passive reports. The LB has no load shedding or admission control, so past saturation it fails broadly rather than degrading gracefully.

**Why the generator flag:** vegeta was not CPU-bound (max 249% and 264% of 300%). It fell behind because responses slowed, its worker pool grew (memory 3.3 GB and 5.3 GB), and the send rate dropped. So the flag here follows from LB saturation rather than a weak generator.

**Knee:** on this setup the knee lies between 10k (sustained, 0 errors, but with the unstable p99 below) and 15k (not sustained). It was not narrowed further. Stated as "the LB on 3 vCPUs sustained 10,000 rps with 0 errors and failed at 15,000 rps (CPU-saturated)", it must carry the 10k p99 range.

### The 10k LB p99 (6.074 / 10.608 / 26.685 ms): investigation

**Report it as median 10.608 ms, range [6.074, 26.685] ms, over 3 reps.** Never quote the best rep.

1. **Same reps, without the LB.** direct-rr at 10k had p99 0.919 / 0.470 / 0.423 ms. Its slow requests also come in bursts, but far fewer. Requests slower than 5 ms in the 60 s window:

   | Rep (start UTC) | lb > 5 ms | seconds with any | top-3 seconds' share | direct-rr > 5 ms | seconds | top-3 share |
   |---|---|---|---|---|---|---|
   | r1 (23:29:33 / 23:31:20) | 6645 (1.107%) | 45 | 59.5% | 1835 (0.306%) | 15 | 88.1% |
   | r2 (23:43:45 / 23:45:31) | 8697 (1.450%) | 47 | 81.4% | 175 (0.029%) | 5 | 97.1% |
   | r3 (23:57:51 / 23:59:39) | 11696 (1.949%) | 47 | 73.4% | 293 (0.049%) | 10 | 91.5% |

   The LB tail is concentrated in a few seconds: the largest is 7068 requests over 5 ms in r3's second +22, about 70% of that second's traffic. The LB's tail grew with each rep, while direct-rr's did not (its r1 was the worst).
2. **CPU around the bursts** (`docker stats`, about every 2 s). There was no rise in LB or backend CPU before a burst. In the sample just after one, the LB, the backends and vegeta all spiked together (r3 +22.6 s: LB 222%, backends 142%, vegeta 157%, total 522%, against about 160 / 106 / 113 / 380% at steady state). That is queued work being caught up after a stall. At 2 s resolution these samples can't show where the stall began. Backend CPU never exceeded 142% of 300%.
3. **Stop-the-world GC pauses: ruled out as the primary cause.** Per window (`go_gc_duration_seconds` count/sum diff): r1 had 2193 GCs and 0.363 s of total pause (mean 166 µs); r2 1731 / 0.264 s (153 µs); r3 1456 / 0.208 s (143 µs). The largest pause in the last 256 GCs (`quantile="1"`, which comes from the runtime's pause ring buffer, not the process lifetime) was 6.0 ms at the end of r1 and 0.48 ms at the end of r2 and r3. A one-second burst of 7068 slow requests needs a stall of hundreds of ms; pauses of this size can't produce it.
4. **GC frequency: implicated, not established.** Two diagnostics (fresh LB process each, 1 rep each, clearly labelled, not part of the results above):

   | Run | GOGC | GCs in window | p99 ms | > 5 ms | LB CPU max |
   |---|---|---|---|---|---|
   | diag-gogc400 | 400 | 881 | **0.906** | 899 (0.150%), top-3 seconds 90.0% | 153% |
   | diag-control-gogc100 | 100 (default) | 2383 | **4.652** | 5828 (0.971%), top-3 seconds 39.7% | 169% |

   With GOGC raised and the process fresh in both arms, the tail mostly went away. This is n=1 per arm.
5. **Process age: a finding, not investigated further.** The main series used one LB process for all 27+ runs. LB process state at the start → end of each LB run, in time order:

   | Run (start UTC) | goroutines | heap in use MiB | open fds | RSS MiB | GCs in window |
   |---|---|---|---|---|---|
   | lb 1k r1 (23:20:40) | 58→61 | 4.5→3.9 | 36→31 | 20.1→21.2 | 1138 |
   | lb 5k r1 (23:25:01) | 327→351 | 6.9→10.0 | 206→176 | 25.3→36.8 | 2575 |
   | lb 10k r1 (23:29:33) | 463→1019 | 8.8→19.0 | 293→510 | 30.7→63.1 | 2193 |
   | lb 1k r2 (23:34:55) | 193→109 | 6.7→6.8 | 125→55 | 58.7→58.4 | 735 |
   | lb 5k r2 (23:39:16) | 191→310 | 7.4→13.4 | 120→155 | 56.8→57.1 | 2254 |
   | lb 10k r2 (23:43:45) | 418→741 | 11.2→33.3 | 271→371 | 59.6→71.4 | 1731 |
   | lb 1k r3 (23:49:01) | 55→49 | 5.5→6.4 | 33→25 | 26.5→58.2 | 849 |
   | lb 5k r3 (23:53:23) | 309→183 | 8.8→7.8 | 195→92 | 76.5→75.7 | 2771 |
   | lb 10k r3 (23:57:51) | 1227→809 | 23.9→35.9 | 808→405 | 80.5→99.8 | 1456 |
   | host-compare 5k (00:03:10) | 805→319 | 22.0→13.0 | 629→160 | 76.8→75.7 | 1150 |
   | profile 5k (00:04:38) | 256→639 | 12.8→20.9 | 176→320 | 65.0→91.3 | 1263 |
   | t3-preview 5k (new process, 00:06:09) | 341→342 | 6.9→10.3 | 228→171 | 25.8→31.8 | 2290 |
   | diag-gogc400 10k (fresh) | 584→335 | 28.1→21.7 | 367→168 | 50.5→56.0 | 881 |
   | diag-control 10k (fresh) | 912→771 | 11.7→19.7 | 582→386 | 38.5→55.6 | 2383 |

   Across the three 10k reps of the long-lived process, RSS at the end grew (63.1 → 71.4 → 99.8 MiB), heap in use at the end grew (19.0 → 33.3 → 35.9 MiB), and GCs per window **fell** (2193 → 1731 → 1456). Yet p99 rose (6.074 → 10.608 → 26.685 ms). GC frequency alone therefore does not explain the order of the reps. The fresh default-GOGC control (4.652 ms) was better than all three aged reps but still had the tail. The goroutine and fd counts mostly follow open client and backend connections: vegeta opens more connections when responses slow down. They are as much an effect as a cause.

**Conclusion:**
- **Ruled out:** stop-the-world GC pauses as the primary cause.
- **Implicated:** GC (GOGC=400 removed most of the tail in one fresh-process rep) and the age or state of the LB process (the tail grew across reps of the same process while GC frequency fell).
- **Contributing:** environment stalls (direct-rr has bursts too, on a laptop VM whose vCPUs macOS schedules).
- **Cause not established.** Do not attribute the 10k p99 to any single cause, and do not quote the diagnostics as results.

### LB CPU profile at 5000 rps

`profile-lb-5000-r1/cpu.pprof`: 30 s from `/debug/pprof/profile` during a 5k run, with 26.40 s of samples (88% of one CPU, out of the LB's 3 vCPUs). Shares are of total samples:

| Where | Share |
|---|---|
| `net/http.(*conn).serve` (client side, cumulative) | 37.65% |
| Syscalls: `Syscall6` flat (socket I/O; `internal/poll.(*FD).Write` 21.82% cumulative, `.Read` 6.86%) | 31.59% |
| Scheduler: `runtime.futex` flat 17.08%, `findRunnable` 16.14% cumulative | — |
| `ReverseProxy.ServeHTTP` (cumulative) | 13.41% |
| GC background mark (`gcBgMarkWorker`, cumulative) | 12.69% |
| `mallocgc` (cumulative) | 7.01% |
| `HashRing.Select` (cumulative) | **0.15%** |
| Prometheus `histogram.Observe` (cumulative) | **0.19%** |
| `metrics.(*Backend).Request` (cumulative) | 0.08% |

The LB's CPU goes to network syscalls, the Go scheduler, HTTP/1.1 parsing and proxying, and GC. Routing and metrics are well under 1%. Caveat: this profile is from the Linux container, so it is not affected by the macOS profiler caveat below.

### `BenchmarkHandler` before and after M5 (the M5 open item)

Trees: `b90524a` (before M5) with the same adapted `bench_test.go` as M5 (`Select` with 2 results, `NewHandler` with 4 parameters, nothing else changed), `d7d3c8e` (M5) and `b4e9aea` (HEAD). Test binaries were built once per tree (`go test -c ./internal/proxy`) and run on the host after `make down`, at 2026-11-30 00:18 UTC, Go 1.25.5, Apple M1 Pro. Commands (`$t` in before, m5, head; each tree is a `git archive <commit>` extract):

```
go test -c -o $t.test ./internal/proxy                       # in each tree
# 1. timing, trees alternated, 2 passes
./$t.test -test.run='^$' -test.bench=BenchmarkHandler -test.benchmem -test.count=5
# 2. CPU profiles
./$t.test -test.run='^$' -test.bench='BenchmarkHandler/owner-up' -test.benchtime=1000000x -test.cpuprofile=cpu-$t.pprof
go tool pprof -top -nodecount=50 -diff_base=cpu-before.pprof m5.test cpu-m5.pprof
# 3. GC off, 2 passes
GOGC=off ./$t.test -test.run='^$' -test.bench='BenchmarkHandler/owner-up' -test.benchtime=50000x -test.benchmem -test.count=5
# 4. GC cycles
GODEBUG=gctrace=1 ./$t.test -test.run='^$' -test.bench='BenchmarkHandler/owner-up' -test.benchtime=1000000x 2>gctrace-$t.txt; grep -c '^gc ' gctrace-$t.txt
```

**1. The gap is still there** (2 passes × `-count=5`, trees alternated, default GC, median of 10):

| Mode | before `b90524a` | M5 `d7d3c8e` | HEAD `b4e9aea` | before → M5 | M5 → HEAD |
|---|---|---|---|---|---|
| owner-up | 4981.5 | 5719.0 | 6149.5 | **+737.5** | +430.5 |
| owner-down | 4859.5 | 5889.5 | 6117.0 | **+1030.0** | +227.5 |
| retry | 6292.5 | 7334.0 | 7394.5 | **+1041.5** | +60.5 |

allocs/op were identical across all three trees (32 / 32 / 49). B/op was 35953 → 35954 → 35955 (owner-up). HEAD is slower again than M5, with no new allocations; that drift (M6/M7) was not investigated.

**2. With GC off, the gap shrinks to about the cost of the metric work** (`GOGC=off -benchtime=50000x`, owner-up, 2 × 5 runs): medians 3560.0 (range 2751–5369) vs 3793.5 (3012–6576), **+233.5 ns**. `BenchmarkRequestPath` (the M5 metric work alone) measured 188.6–196.9 ns. With GC off the runs are very noisy (every op takes fresh memory), so this is supporting evidence only.

**3. GC cycles** (`GODEBUG=gctrace=1`, owner-up, `-benchtime=1000000x`): 11886 (before) vs 12772 (M5), +886 (+7.5%). The heap is tiny in both (`3->3->0/1 MB, 4 MB goal`, the runtime's minimum goal), so there is one GC about every 80 ops.

**4. CPU profiles** (owner-up, 1M iterations): 8.86 s of samples over 5.70 s (before) vs 12.26 s over 6.51 s (M5). In `-diff_base`, the increase is almost entirely in the runtime: `usleep` +0.70 s, `pthread_cond_wait` +0.66 s, `pthread_kill` +0.57 s, `madvise` +0.39 s, `kevent` +0.27 s, `gcDrain` +0.88 s cumulative, `enlistWorker` +0.55 s cumulative. LB code (`Lookup`, `copyHeader`) is essentially unchanged. **Caveat:** these are macOS CPU profiles, and Go's SIGPROF-based profiling on macOS misattributes samples. Here `proxy.(*Handler).ServeHTTP` gets only 5–6% of the samples in a loop that does nothing but call it. Treat the runtime-heavy diff as weak evidence.

**Conclusion (narrowed, not closed):**
- About 190 ns of the gap is the metric work itself.
- Most of the rest goes away with GC off, and comes with 7.5% more GC cycles and, per the (unreliable) macOS profile, more GC worker scheduling.
- This supports "a GC side effect of the benchmark's tiny heap" but doesn't prove it. Why M5 causes more GC cycles at identical allocs/op is not established.
- Pinning it down would need Linux profiles of the benchmark (e.g. inside a container); that is not done in M8.
- None of these ns/op figures are LB latency.

### How to quote M8

- **Throughput.** "Sustained 10,000 rps with 0 errors through the LB on 3 vCPUs (Docker Desktop, M1 Pro laptop), 5 backends, keep-alive connections. Failed at 15,000 rps: the LB was CPU-saturated, marked healthy backends DOWN, and answered 503."
- **Latency.** "LB-added p50 ≈ 0.10–0.18 ms at 1k–10k rps. p99 0.735 ms at 1k and 0.910 ms at 5k. At 10k, median p99 10.6 ms (range 6.1–26.7 ms over 3 reps), with a tail whose cause was not established." Never quote the best 10k rep or a diagnostic run.
- **Routing.** "Routing decision p99 ≤ 2.5 µs (histogram bucket) at 1k–10k rps." This is not end-to-end latency.
- **Required context.** Every quote needs the vCPU and keep-alive caveats from "Scope" above.

## M8.5: overload resilience and soak test

Design and rules are in ARCHITECTURE.md "Panic mode (M8.5)", "Soak test (M8.5)" and "TLA+ model (M7)" (updated for M8.5). Phase A sanity runs on the uncommitted tree are not results and are not reported here.

### TLA+ (`make tla`)

| | |
|---|---|
| Commit | `935a9a1c00832063a3770bd7e3c01d6c794bb582` ("M8.5: panic threshold, soak test, TLA+ update"), clean tree (`git status --porcelain` empty before the run) |
| Machine | Apple M1 Pro, 10 CPUs, 17179869184 bytes RAM (16 GiB) |
| OS | macOS 26.6.2 (build 25G83) |
| Java | OpenJDK 23.0.2 (Homebrew) |
| TLC | `tla2tools.jar` v1.7.4, "TLC2 Version 2.19 of 08 August 2024 (rev: 5a47802)", SHA-256 pinned in `tla/tlc.sh` (unchanged since M7) |
| TLC settings | `-workers auto` (10 workers) for the correct-model runs and the liveness mutation, `-workers 1` for retry-off, the safety mutations and the witnesses; 3641 MB heap; `-lncheck final` for the two liveness runs |
| Date | 2026-11-30, run 01:25:57 → 02:02:01 UTC. Nothing else ran on the machine (no Docker load). |

Command, from the repo root: `make tla`.

| Run | Model | Expected | Result | Distinct states | Depth | Wall |
|---|---|---|---|---|---|---|
| `LoadBalancer.cfg`: 6 safety properties + `TypeOK`, `RoutableAdmitted`, `AdmittedImpliesUp` (PanicPct 50) | 3 × 3 | no error | no error | 20807680 (376544320 generated) | 36 | 18m22s |
| Panic off (PanicPct 0), same properties | 3 × 3 | no error | no error | 20807680 (376236304 generated) | 36 | 16m59s |
| `LoadBalancerLivenessCrash.cfg`: `CrashDetected` | 1 backend, no requests | no error | no error | 64 | 10 | 0m01s |
| `LoadBalancerLivenessRequests.cfg`: `RequestsAnswered` | 2 × 1 | no error | no error | 80896 (1004432 generated) | 26 | 0m08s |
| `LoadBalancerBuggy.cfg`: retry off | 3 × 3 | `RetryCoversDialFailure` violated by a first-attempt retryable dial error answered 502 | as expected | 849 | 3 | 0m01s |
| `Bug=anytarget` / `routedown` / `brokenok` (M7) | 3 × 3 | `AffinityHolds` / `NeverRouteToDown` / `NeverCompleteOnDead` violated | as expected | 73 / 951 / 28042 | 2 / 3 / 5 | ≤ 0m02s each |
| `Bug=panicabove` | 3 × 3 | `NeverRouteToDown` violated | as expected | 4941 | 4 | 0m01s |
| `Bug=panicall` | 3 × 3 | `NeverRouteToUnadmitted` violated | as expected | 5708 | 4 | 0m01s |
| `Bug=nopanic` | 3 × 3 | `PanicRoutesToOwner` violated | as expected | 71276 | 6 | 0m02s |
| `Bug=keepadm` | 3 × 3 | `AdmittedImpliesUp` violated | as expected | 67 | 2 | 0m01s |
| `SpecNoProbeFairness` | 1 backend, no requests | `CrashDetected` violated | as expected (TLC: "Temporal properties were violated") | 64 | n/a | 0m01s |
| Witnesses W1–W15 | 3 × 3 | each violated (situation reachable) | all 15 as expected; traces of 2–7 states | — | — | 0m00s–0m06s each |
| **Total `make tla`** | | | all checks passed | | | **36m04s** |

TLC's fingerprint-collision estimates (calculated (optimistic) / based on the actual fingerprints): safety 4.0E-4 / 2.7E-6; panic off 4.0E-4 / 8.9E-6; liveness-crash 1.0E-15 / (not printed); liveness-requests 4.1E-9 / 3.4E-10.

How to read these numbers:
- **Against M7** (`7aa6451`): safety went from 10311616 to 20807680 distinct states (the `adm` bit, `Readdress`) and from 3m41s to 18m22s. Time per distinct state rose too (about 2.5×); TLC was not profiled, so the cause is not established. The liveness runs went from 25m35s (3 × 1) to 9 s in total, on the smaller models justified in ARCHITECTURE.md "Why liveness runs on small models".
- **The ghost variable** (`upSinceAddr`) is kept. The run without it was stopped before it finished (decided), so only the count with the ghost exists. In the correct model the ghost always equals `adm`, so it cannot add distinct states.
- **Panic on and off have the same distinct-state count** (the generated counts differ). Not investigated; a plausible reason is that any combination of request and health view that a panic dispatch reaches is also reached without panic by dispatching first and changing health afterwards. Both runs found no error, which is what the check is for.
- **What is proven.** On the model (3 backends, 3 sessions, one request slot): outside panic mode, the LB only dispatches to a backend whose view is UP or SUSPECT; in panic mode, only to an admitted backend (`NeverRouteToDown`, `NeverRouteToUnadmitted`); and no request succeeds on a dead backend or a crash-severed connection (`NeverCompleteOnDead`). Resume wording must keep the two-invariant framing **with the panic exception**, and "model-checked (TLC)", not "proven for the code".
- **Mutation and witness counts** measure how fast TLC finds the bug, not the model's size. `make tla-full` (each mutation violates only its target) was not run.

#### Raw output: `make tla`

```
tla/tlc.sh
== LoadBalancer.cfg (correct model, safety; 3 backends x 3 sessions)
   OK: no error. distinct states 20807680, depth 36, TLC 18min, wall 18m22s
== panic off (PanicPct = 0, safety; 3 backends x 3 sessions)
   OK: no error. distinct states 20807680, depth 36, TLC 16min, wall 16m59s
== LoadBalancerLivenessCrash.cfg (correct model, CrashDetected; 1 backend, no requests)
   OK: no error. distinct states 64, depth 10, TLC 00s, wall 0m01s
== LoadBalancerLivenessRequests.cfg (correct model, RequestsAnswered; 2 backends x 1 session)
   OK: no error. distinct states 80896, depth 26, TLC 07s, wall 0m08s
== LoadBalancerBuggy.cfg (retry off)
   OK: RetryCoversDialFailure violated by a first-attempt dial error -> 502. distinct states 849, depth 3, TLC 00s, wall 0m01s
      before: inflight = <<[s |-> s1, b |-> b1, att |-> 1, rt |-> TRUE, ph |-> "dial"]>>
      after:  inflight = <<None>>, rsp = "502"
== mutations
   OK: Bug=anytarget violates AffinityHolds (distinct states 73, depth 2, TLC 00s, wall 0m01s)
   OK: Bug=routedown violates NeverRouteToDown (distinct states 951, depth 3, TLC 00s, wall 0m01s)
   OK: Bug=brokenok violates NeverCompleteOnDead (distinct states 28042, depth 5, TLC 01s, wall 0m02s)
   OK: Bug=panicabove violates NeverRouteToDown (distinct states 4941, depth 4, TLC 00s, wall 0m01s)
   OK: Bug=panicall violates NeverRouteToUnadmitted (distinct states 5708, depth 4, TLC 00s, wall 0m01s)
   OK: Bug=nopanic violates PanicRoutesToOwner (distinct states 71276, depth 6, TLC 01s, wall 0m02s)
   OK: Bug=keepadm violates AdmittedImpliesUp (distinct states 67, depth 2, TLC 00s, wall 0m01s)
   OK: no Probe fairness violates CrashDetected (distinct states 64, depth n/a, TLC 00s, wall 0m01s)
== witnesses (each must be violated)
   OK: W1_DeadButSuspectState reachable in 2 states, wall 0m00s
   OK: W2_StaleProbeOK reachable in 4 states, wall 0m01s
   OK: W3_RetryDispatched reachable in 4 states, wall 0m01s
   OK: W4_RetrySucceeded reachable in 6 states, wall 0m02s
   OK: W5_CrashMidFlight reachable in 5 states, wall 0m02s
   OK: W6_DialAfterDownState reachable in 3 states, wall 0m00s
   OK: W7_PassiveDown reachable in 6 states, wall 0m03s
   OK: W8_StragglerState reachable in 4 states, wall 0m01s
   OK: W9_FailedOverState reachable in 2 states, wall 0m01s
   OK: W10_Failback reachable in 7 states, wall 0m06s
   OK: W11_NoBackendState reachable in 4 states, wall 0m01s
   OK: W12_SecondDialError reachable in 5 states, wall 0m01s
   OK: W13_PanicDispatch reachable in 4 states, wall 0m01s
   OK: W14_PanicDispatchAlive reachable in 4 states, wall 0m01s
   OK: W15_AdmissionReset reachable in 2 states, wall 0m00s
== wall time per run
   correct                      18m22s
   panic-off                    16m59s
   liveness-crash               0m01s
   liveness-requests            0m08s
   buggy                        0m01s
   mut-anytarget                0m01s
   mut-routedown                0m01s
   mut-brokenok                 0m02s
   mut-panicabove               0m01s
   mut-panicall                 0m01s
   mut-nopanic                  0m02s
   mut-keepadm                  0m01s
   mut-noprobefair              0m01s
   W1_DeadButSuspectState       0m00s
   W2_StaleProbeOK              0m01s
   W3_RetryDispatched           0m01s
   W4_RetrySucceeded            0m02s
   W5_CrashMidFlight            0m02s
   W6_DialAfterDownState        0m00s
   W7_PassiveDown               0m03s
   W8_StragglerState            0m01s
   W9_FailedOverState           0m01s
   W10_Failback                 0m06s
   W11_NoBackendState           0m01s
   W12_SecondDialError          0m01s
   W13_PanicDispatch            0m01s
   W14_PanicDispatchAlive       0m01s
   W15_AdmissionReset           0m00s
   total (make tla)             36m04s
make tla: all checks passed (logs in tla/states/log/)
```

### 15k overload: panic off vs on

| | |
|---|---|
| Commit | `935a9a1c00832063a3770bd7e3c01d6c794bb582`. The first run (`knee-panic-off-r1`) had a clean tree; the other five record `dirty=yes` because `docs/RESULTS.md` was being edited (it was the only modified file; no code or config differed). |
| Machine, OS, Docker, pins, vegeta, Prometheus | Same as M8 (see "Environment (M8 runs)"): Apple M1 Pro, macOS 26.6.2, Docker 29.9.3 / Desktop 4.100.1 (VM 10 CPUs, 7.75 GiB), cpusets vegeta 0-2, LB 3-5, backends 6-8, Prometheus 9 (checked with `docker inspect` in every run), LB `gomaxprocs=3`, vegeta v12.12.0 in a container, `prom/prometheus:v3.5.0` |
| Arms | **off**: `LB_CONFIG=lb.panic-off.yaml` (`panic_threshold: 0`, the M8 behaviour; banner `panic=0`). **on**: `LB_CONFIG=lb.yaml` (`panic_threshold: 0.5`; banner `panic=0.5`). Same binary. |
| Date | 2026-11-30, 02:02:20 → 02:18:54 UTC, after `make tla` finished. Nothing else ran on the machine. |

Commands, from the repo root, in this order (off, on, off, on, off, on; each one a fresh compose via `bench/load.sh`):

```
LABEL=knee-panic-off-r$rep LB_CONFIG=lb.panic-off.yaml RATES=15000 REPS=1 TARGETS=lb HOST_COMPARE=0 PROFILE=0 T3_PREVIEW=0 make load-test
LABEL=knee-panic-on-r$rep  LB_CONFIG=lb.yaml           RATES=15000 REPS=1 TARGETS=lb HOST_COMPARE=0 PROFILE=0 T3_PREVIEW=0 make load-test
```

Raw output: `bench/out/load-20261130T020220Z` (off r1), `T020508Z` (on r1), `T020754Z` (off r2), `T021047Z` (on r2), `T021328Z` (off r3), `T021613Z` (on r3). Each run is 10 s warmup + 60 s measured, as in M8. Every number below is over the 60 s window: vegeta numbers from its per-request results, LB counts from the LB's `/metrics` diff, CPU and container memory from `docker stats` (about every 2 s), RSS / heap / goroutines from the LB's `/metrics` at the end of the window.

**Per run:**

| Run | Achieved send rate | Throughput (2xx/s) | Errors (vegeta) | By code | LB 503 "none" | p50 ms | p99 ms | max ms |
|---|---|---|---|---|---|---|---|---|
| off r1 | 14712.5 | 11793.1 | 19.5374% (172467) | 503 × 168838, 502 × 3629 | 169586 | 1.917 | 1050.088 | 1531.050 |
| on r1 | 13781.9 | 13761.7 | 0% (0) | — | 0 | 0.449 | 2510.209 | 3331.214 |
| off r2 | 14391.2 | 11099.2 | 22.8696% (197473) | 503 × 195595, 502 × 1878 | 195595 | 0.693 | 1541.607 | 2406.498 |
| on r2 | 12247.9 | 11692.5 | 1.1269% (8281) | 502 × 8281 | 0 | 1.878 | 4638.356 | 7001.979 |
| off r3 | 15000.1 | 13346.9 | 11.0211% (99191) | 503 × 99191 | 99782 | 0.421 | 968.361 | 1779.830 |
| on r3 | 12823.0 | 12704.8 | 0.0984% (757) | 502 × 757 | 0 | 0.498 | 3768.630 | 5313.199 |

| Run | Time in panic | Panic entries | State transitions (all 5 backends) | Retries | Passive reports dropped | LB CPU max / median (of 300%) | LB container memory max | LB RSS at end | LB heap in use at end | Goroutines at end |
|---|---|---|---|---|---|---|---|---|---|---|
| off r1 | 0 s | 0 | 130 | 0 | 1538 | 297.7 / 202.5% | 1179.6 MiB | 774.7 MiB | 246.7 MiB | 867 |
| on r1 | 15.721 s | 2 | 46 | 626 | 0 | 301.2 / 194.5% | 1280.0 MiB | 573.1 MiB | 237.0 MiB | 709 |
| off r2 | 0 s | 0 | 120 | 894 | 0 | 302.0 / 193.0% | 1179.6 MiB | 487.3 MiB | 182.5 MiB | 1135 |
| on r2 | 27.884 s | 2 | 62 | 33362 | 8191 | 302.2 / 199.8% | 1360.9 MiB | 736.3 MiB | 331.3 MiB | 627 |
| off r3 | 0 s | 0 | 54 | 566 | 0 | 284.3 / 198.0% | 1311.7 MiB | 753.1 MiB | 368.5 MiB | 739 |
| on r3 | 18.675 s | 2 | 48 | 18571 | 3265 | 308.8 / 192.3% | 1370.1 MiB | 666.0 MiB | 398.9 MiB | 775 |

Every run was flagged by `bench/loadstat`: NOT-SUSTAINED (all six) and GENERATOR-LIMITED (all but off r3), with the LB at ≥ 90% of its cpuset in every run; backends peaked at 156–181% of 300%. Per-backend transitions were near-identical across backends within a run (each backend cycled UP→SUSPECT→DOWN→RECOVERING→UP 2–3 times in the on runs, 2–6 times in the off runs; full breakdown in each run's `row.txt`). Each on run had exactly two panic episodes, entered at "2 of 5 admitted backends routable" and left at "3 of 5" (LB log, `lb.log`), and the log's episode lengths match `lb_panic_seconds_total`.

**Summary, median [min, max] over 3 runs per arm:**

| | panic off | panic on |
|---|---|---|
| Errors | **19.5374% [11.0211, 22.8696]**, almost all 503 with no backend routable | **0.0984% [0, 1.1269]**, all 502, no 503 |
| Throughput (2xx/s) | 11793.1 [11099.2, 13346.9] | 12704.8 [11692.5, 13761.7] |
| Achieved send rate | 14712.5 [14391.2, 15000.1] | 12823.0 [12247.9, 13781.9] |
| p50 ms | 0.693 [0.421, 1.917] | 0.498 [0.449, 1.878] |
| p99 ms | **1050.088 [968.361, 1541.607]** | **3768.630 [2510.209, 4638.356]** |
| Time in panic per 60 s | 0 | 18.675 s [15.721, 27.884] |
| State transitions | 120 [54, 130] | 48 [46, 62] |
| LB container memory max | **1179.6 MiB [1179.6, 1311.7]** | **1360.9 MiB [1280.0, 1370.1]** |
| LB RSS at end | 753.1 MiB [487.3, 774.7] | 666.0 MiB [573.1, 736.3] |

How to read this:
- **Panic mode removed the outage.** With panic off, the CPU-saturated LB marked every healthy backend DOWN, as in M8, and answered 503 with no backend routable for 11–23% of requests. With panic on, there were no 503s in any run; errors were 0 / 757 / 8281 (all 502). Panic did not stop the health flapping (the probes still time out on the saturated LB), but it stopped the flapping from turning into refusals.
- **The 502s with panic on are not explained by these data.** They come with many retries (626 / 33362 / 18571) and, in r2 and r3, dropped passive reports, so they are dial-phase errors that the single retry did not cover, or errors on established connections. Not investigated.
- **p99 is worse with panic on** (median 3.77 s vs 1.05 s). The likely reason (not measured per request) is that with panic off a large share of requests got the LB's own 503 without any upstream attempt, while with panic on they were queued behind the saturated LB and served late. The LB is still CPU-saturated in both arms. That is the cost of serving instead of refusing, and it is the case load shedding (not implemented) would address.
- **The arms did not receive the same load.** vegeta fell further behind with panic on (achieved 12.8k vs 14.7k median), because responses were slower. So "errors" are over different request counts, and the on arm saw about 13% less offered load. Throughput of successful requests is the fairer comparison: median 12704.8 vs 11793.1 per second, with overlapping ranges.
- **The off arm was worse than the M8 knee run** (6.99% errors in the single M8 run at `b4e9aea`). The 15k cascade varies a lot from run to run (11–23% here); the M8 run is one sample of it.
- **n = 3 per arm, on a laptop.** All M8 caveats apply (vCPU pinning, keep-alive only).

**LB memory under overload (finding).** At 15k the LB's container memory peaked at **1.18–1.37 GiB** in both arms, with 487–775 MiB RSS and 183–399 MiB heap in use at the end of the window. At 10k in M8 the LB container peaked at 99–169 MiB. The M8 knee run had 973.5 MiB at 15k and 1355.8 MiB at 20k. The LB has no bound on in-flight requests; the likely mechanism is that a saturated LB holds every queued request's goroutine and buffers, but that was not measured. Heap in use per goroutine at the end was 165–527 KiB, which was not investigated either. For M9: the t3.small has 2 GiB of RAM in total, so an overload of this kind could exhaust it. This is part of the load-shedding design note in SPEC.md M9 and ARCHITECTURE.md.

**How to quote:** "Under a 15k rps overload that saturated the LB's 3 vCPUs, panic mode reduced errors from a median 19.5% (all 503, every healthy backend marked DOWN) to 0.1% (0–1.1% over 3 runs), at the cost of a higher p99 (median 3.8 s vs 1.1 s); the LB stayed CPU-saturated and used up to 1.37 GiB." Always with n = 3, the laptop and keep-alive caveats, and the achieved-rate difference.

### Soak test (5k rps, 30 min)

Two runs. **Run 2 is the result: PLATEAU at 5000 rps.** Run 1 was invalidated by the laptop sleeping and is kept below as a record.

#### Run 2 (the result): PLATEAU at 5000 rps

| | |
|---|---|
| Commit | `935a9a1c00832063a3770bd7e3c01d6c794bb582`, `dirty=yes`: only documentation was modified (`CLAUDE.md`, `SPEC.md`, `docs/ARCHITECTURE.md`, `docs/RESULTS.md`, `git status --porcelain` before the run); no code or config differed |
| Command | `caffeinate -s -i make soak-test` (`bench/soak.sh` defaults: 5000 rps, 1800 s, samples every 30 s, heap/goroutine profiles at 60 s and 1790 s), on AC power |
| Machine, Docker, pins | Same as the 15k runs above; LB `lb.yaml` (panic 0.5), `gomaxprocs=3`, fresh containers |
| Date | 2026-11-30, load 03:39:51 → 04:09:51 UTC |
| Raw output | `bench/out/soak-20261130T033939Z` (`verdict.txt`, `verdict.json`, `metrics/`, `pprof/` with the diffs, `stats.txt`, `attack.bin`, `vegeta-report.txt`) |

**Validity checks (all passed):**
- **No sleep.** `pmset -g log` has no Sleep, Wake or DarkWake event between 19:38 and 20:15 local (UTC−8), which covers the run.
- **Sampler on time.** All 61 samples were taken 0.015–0.036 s after their due time.
- **Sustained.** vegeta sent 9000000 requests at 5000.00/s, 100.00% success, all 200. In `soakstat`'s window: 8999696 requests, 0 errors, throughput 4999.8/s.
- **No panic, no health changes.** `lb_panic_entries_total` stayed 0, and there were 0 state transitions.

**Verdict (`bench/soakstat`, rule in ARCHITECTURE.md "Soak test (M8.5)"):**

| Series | Slope, first half (per min) | Slope, second half (per min) | Second-half 95% CI (per min) | r2 | Growing |
|---|---|---|---|---|---|
| heap in use | +1.245e+06 B | −5.987e+04 B | −4.324e+05 .. +3.126e+05 | −3.47% | no |
| goroutines | +63.39 | +1.235 | −10.21 .. +12.68 | +1.39% | no |
| RSS | +4.092e+06 B | +9.621e+04 B | −2.273e+05 .. +4.197e+05 | +1.55% | no |
| open fds | +68.42 | +0.6278 | −5.094 .. +6.349 | +0.77% | no |

**VERDICT at 5000 rps: PLATEAU.** No verdict series grew in the second half. Every first-half slope is positive (the process warms up and opens connections), and every second-half slope's CI includes 0. Detection limit: growth below 5% of the level per 900 s cannot be flagged. Scope: this is at 5000 rps over 30 min; it does not rule out growth at higher concurrency (10k in M8 had far more goroutines and fds).

**Levels.** Second half (900–1799 s, 31 samples): heap in use 19.8–36.4 MiB, RSS 77.9–92.3 MiB, goroutines 1201–1677, open fds 1148–1387. GCs ran at a steady 757 per minute (the context table marks the GC count "growing" because it is a counter; it is not part of the verdict).

**Heap and goroutine diffs** (end − 60 s, `pprof/`): +7734.55 kB in use (pprof units), almost all per-connection buffers (`bufio.NewReaderSize` +3084.01 kB, `bufio.NewWriterSize` +2570.01 kB, `ReverseProxy.copyBuffer` +1056.33 kB, `Transport.dialConn` +1026.06 kB cumulative); the end goroutine profile is dominated by goroutines parked in `net.(*conn).Read`, which are idle keep-alive connections. Between 60 s and the end the LB went from 409 to 1486 goroutines, so the diff follows the number of open connections. Nothing in it points to a leak.

**RSS steps with connection bursts (observed, interpretation not established).** RSS moved in steps, not a slope: 33.6 → 83.0 MiB at 240 s, right after the 210 s bin had a latency spike (p99 73.020 ms, max 363.832 ms), when goroutines jumped from 439 to 2118; and 67.8 → 91.6 MiB at 780 s. It did not come back down after either step. A likely reading, not established, is that a stall makes vegeta open more connections, and the memory used for them is kept. That would fit M8's "RSS grew across reps" without a leak.

**Latency over the run** (per 30 s bin, by send time): p50 0.253–0.289 ms in every bin; p99 0.680–3.763 ms except the 210 s bin (73.020 ms); max per bin 5.430–363.832 ms. vegeta over the whole run: p50 0.264 ms, p99 1.123 ms, max 363.832 ms.

**How to quote:** "A 30-minute soak at 5000 rps (9M requests, 0 errors) showed no leak: heap in use, goroutines, RSS and open fds plateaued in the second half (slopes not distinguishable from 0; growth below 5% per 15 min would not be detected)." Always "at 5k rps", with the laptop and keep-alive caveats.

**Tool note.** `soakstat` prints "(context series below are not part of the verdict)" after both tables; the second line is misplaced (cosmetic, not fixed).

#### Run 1 (invalid, no verdict)

| | |
|---|---|
| Commit | `935a9a1c00832063a3770bd7e3c01d6c794bb582`, `dirty=yes` because `docs/RESULTS.md` was being edited (the only modified file) |
| Setup | `make soak-test` (`bench/soak.sh` defaults: 5000 rps, 1800 s, samples every 30 s, heap/goroutine profiles at 60 s and 1790 s), same machine, Docker and pins as the 15k runs above, LB `lb.yaml` (panic 0.5), fresh containers |
| Date | 2026-11-30, load started at 02:19:22 UTC (first sample) |
| Raw output | `bench/out/soak-20261130T021910Z` (samples, profiles, `stats.txt`, a truncated `attack.bin`, `lb.log` saved afterwards) |

**What happened.** The run did not finish: `make soak-test` exited with 137, and `soakstat` never ran.
1. **The host went to sleep.** macOS `pmset -g log`: "Entering Sleep state due to 'Clamshell Sleep'" at 02:28:47 UTC (lid closed, on battery; the running `caffeinate` does not prevent clamshell sleep on battery), about 565 s into the load. Then dark wakes and maintenance sleeps (02:31:25, 02:32:10, 02:33:08, 02:33:54), and a full wake on AC at 02:35:58.
2. **The sampler shows the suspensions.** Samples due at 570–720 s were all taken at 726 s (the loop woke late and caught up), and the same at 836–840 s and 1015–1020 s. `docker stats` has no samples between about 483 s and 1136 s.
3. **Each wake replayed a backlog.** vegeta attacks at a fixed rate, so after a pause it sends what it "missed". The LB then went from about 700 goroutines to 41566 (20782 open fds), entered panic mode 12 times between 02:31:30 and 02:38:00 (`lb.log`), and answered 502 to some requests (5394, 2043, 3543, ... per 30 s sample).
4. **The load generator was OOM-killed.** VM kernel log (`dmesg`): "Out of memory: Killed process 43881 (vegeta) total-vm:8973916kB, anon-rss:6825308kB", a global OOM in the 7.75 GiB VM, at about 02:37 UTC. The LB was not killed (`OOMKilled=false` on every container), but from then on it had no load.

**Verdict: none.** The run violates the rule's precondition (a sustained, uninterrupted 30 min at 5k rps), so it says nothing either way about a leak. The heap diff was taken at 1790 s, 12+ min after load stopped, so it is not a valid end-of-load profile either.

**The undisturbed part (0–480 s, 17 samples)** looked steady, as context only, not a verdict: exactly 5000 rps (149937–150048 requests per 30 s), no errors, no state transitions, heap in use 11.1–20.4 MiB, RSS 38.7–48.3 MiB, goroutines falling from 1161 to 640–841, open fds 573–834, LB CPU about 93–98% of its 300%. Eight minutes is too short to rule out a leak.

**Unexplained: RSS grew while the LB was idle.** After vegeta died (no requests, 19–23 goroutines), RSS rose from 106.2 MiB (1320 s) to 436.2 MiB (1799 s). Over the same samples Go reported heap in use flat at 33–52 MiB and 870–876 MiB of heap released to the OS (`go_memstats_heap_released_bytes`). The OS's RSS and Go's accounting disagree. One candidate is the kernel re-backing released pages (e.g. transparent huge pages), but it was not investigated. It is relevant to the M8 "RSS grew across reps" finding and should be looked at on Linux/EC2 (M9).

Run 2 above was run with `caffeinate -s -i` on AC power and checked for sleep and sampler lateness. `bench/soak.sh` itself does not check either yet.

## M9: AWS deployment (AWS results)

Everything in this section was measured on AWS (us-east-2) or from the laptop against AWS. None of it is comparable to the laptop/Docker numbers of M4–M8.5.

### Environment (M9 runs)

| | |
|---|---|
| Deployed commit | `0204d79fa3f31d8db88052a0147db6e3ffcac15a` (`git_commit`; every instance fetched and built it at boot). The first apply (`619150f`) failed (see "First apply"). |
| Scripts | Run from the laptop at `0204d79` with two uncommitted fixes, committed together with this section: `bench/aws/spread.sh` (strip the newline the backend's JSON ends with; used for spread run 2) and `bench/awsstat` `reqs` (count requests by `lb_routing_decision_seconds_count`; recomputed after the replace run, `reqs-corrected.txt`). The LB and backends were unchanged. |
| Region, network | us-east-2, VPC 10.20.0.0/16, public subnets in us-east-2a / 2b, no NAT (`deploy/terraform`) |
| LB | `i-02988b6d1f0d0d38b`, t3.small (2 vCPU, 2 GiB, `unlimited` credits), us-east-2a, banner `gomaxprocs=2 panic=0.5 discovery=ec2/10s retry=true`, container memory limit 1536m, config `deploy/aws/lb.yaml` |
| Backends | t3.micro (2 vCPU, 1 GiB), ASG `lb-m9-backend` min 2 / max 6 / desired 2, target tracking CPU 60%, warmup 360 s, `BACKEND_ADMIN=false` |
| OS, Docker, Go | Amazon Linux 2023.12.20261127 (`ami-07c7e8b60dec8165c`), kernel 6.18.62-127.181.amzn2023.x86_64, Docker 25.0.18, build image `golang:1.25-alpine` (go1.25.14 linux/amd64, `sha256:1ae0735f…b59`); THP `enabled: always [madvise] never` |
| Client | The laptop (Apple M1 Pro, macOS 26.6.2) over the internet from a campus network: curl 8.7.1, vegeta v12.12.0 (darwin/arm64, `go install`), aws-cli 2.42.5, Terraform v1.17.2, provider hashicorp/aws 6.73.0 |
| Date (UTC) | 2026-11-30. Apply 05:14:47 → 05:15:42; spread 05:38:29; replace 05:40:11 → 05:44:28; rss 05:50:47 → 06:05:11 |

Commands, from the repo root, in this order (with `deploy/terraform/terraform.tfvars` holding `my_ip_cidr` and `budget_email`):

```
make tf-plan && CONFIRM=yes make tf-apply      # second apply, git_commit = 0204d79 (TF_VAR_git_commit defaults to HEAD)
make aws-spread                                # N=30
CONFIRM=yes make aws-replace                   # terminates the first InService backend
make aws-rss                                   # idle 60 s, 100 rps x 180 s from the laptop, idle 600 s
```

Raw output: `bench/out/aws-spread-20261130T053829Z` (run 2; run 1 is `T053806Z`), `bench/out/aws-replace-20261130T054011Z`, `bench/out/aws-rss-20261130T055047Z`. Boot logs (`/var/log/{lb,backend}-boot.log`) and the LB's `docker logs -t` were read over SSM Run Command, and the relevant lines are quoted below.

### First apply (`619150f`, 05:05 UTC): two failures, both fixed

1. **ASG launches failed with "Authentication Failure".** Terraform created the ASG, and AWS created the `AWSServiceRoleForAutoScaling` service-linked role with it at 05:05:45. The ASG's first two launches ran at 05:05:52, 7 s later, and failed. Terraform's capacity wait failed, it marked the ASG tainted, and it never created the scaling policy. The ASG's own retry at 05:06:53 launched both instances. This fits IAM propagation of the brand-new role, but that was not proven. Fix: `terraform untaint` (state only), then the second apply updated the ASG in place.
2. **Every instance's boot script stopped at `mkswap -q`.** Amazon Linux 2023's `mkswap` has no `-q`. The LB log shows `mkswap: invalid option -- 'q'` at 05:07:02.7. Fix in `0204d79`, checked by running the shared boot steps in an `amazonlinux:2023` container.

The second apply replaced the LB (its user-data changed) and gave the launch template a new version. The ASG's instance refresh (`ae0507f0…`) replaced the two broken backends one at a time: InProgress at 05:15:52, `Successful` at 05:27:40, with no manual terminations.

### Boot timings

From each instance's boot log (instance clock, ms) and the EC2 LaunchTime (AWS clock, whole seconds):

| Instance | Role, AZ | LaunchTime | Script start | dnf + Docker | Clone | Image build | Swap off + `docker run` | Launch → container started |
|---|---|---|---|---|---|---|---|---|
| `i-0e1d307f004e60aa9` | backend, 2b | 05:15:09 | 05:15:21.794 | 67.557 s | 0.431 s | 41.264 s | 1.818 s | **123.9 s** |
| `i-06de4e8b8b1e7575f` | backend, 2a | 05:21:19 | 05:21:36.405 | 68.729 s | 0.406 s | 41.782 s | 1.887 s | **130.2 s** |
| `i-0339392543e2f0dbe` | backend, 2a (replace run) | 05:42:11 | 05:42:24.372 | 68.365 s | 0.448 s | 41.828 s | 2.036 s | **126.0 s** |
| `i-02988b6d1f0d0d38b` | LB, 2a | 05:15:21 | 05:15:49.226 | 129.980 s | 0.583 s | **1174.786 s (19 min 35 s)** | 8.390 s | **22 min 22 s** |

The "Clone" column includes turning on the swapfile (under 0.1 s). On the backends, the time is about 2 minutes, split between `dnf install docker git` and the Go build of `cmd/backend`. For comparison, the first apply's LB did dnf + Docker in 65.8 s (05:05:56.9 → 05:07:02.7), so that step varies by about 2× between instances.

**The LB build is the outlier: 19 min 35 s on the t3.small, because the build ran out of memory.** `cmd/lb` links the AWS SDK's `service/ec2` package. Two `free -m` snapshots taken over SSM during the build (MiB):

| Time (UTC) | Mem used | Mem free | Available | Swap used (of 2047) | Load avg (1 min) |
|---|---|---|---|---|---|
| 05:21:51 (build 4 min in) | 1675 | 131 | 109 | 1023 | 2.86 |
| 05:27:51 (build 10 min in) | 1726 | 73 | 54 | 1528 | 3.15 |
| after the build (05:37+; swap removed) | 264 | 1202 | 1503 | 0 | — |

The temporary 2 GiB swapfile was needed (without it the compile would likely have been OOM-killed), and with it the compile thrashed. The LB container started with 0 restarts and `OOMKilled=false`. **Consequence: replacing the LB instance takes about 22 minutes.** Backend replacement is not affected (`cmd/backend` doesn't import the SDK). Not fixed in M9. Options: build the LB binary off the instance (registry or release artifact), or limit compile parallelism; to be decided.

### Discovery at LB start

LB log (`docker logs -t`, LB host clock):

```
2026-11-30T05:37:42.963428385Z lb listening on [::]:8080 (metrics on [::]:9100) with 0 backends (... panic=0.5 discovery=ec2/10s pprof=true gomaxprocs=2)
2026-11-30T05:37:43.151033242Z discovery: membership changed: added=[i-06de4e8b8b1e7575f i-0e1d307f004e60aa9] removed=[] readdressed=[] (2 backends)
2026-11-30T05:37:44.112920974Z health: backend i-0e1d307f004e60aa9 RECOVERING -> UP (ProbeOK)
2026-11-30T05:37:44.204161118Z health: backend i-06de4e8b8b1e7575f RECOVERING -> UP (ProbeOK)
```

The first EC2 sweep found both backends 188 ms after the LB started (its IAM role's `ec2:DescribeInstances` worked through IMDSv2 with hop limit 2). Both were already serving, so they were UP 1.150 / 1.241 s after start (3 probes).

### Spread (`make aws-spread`, N = 30, no cookie)

Run 2 (`aws-spread-20261130T053829Z`): **30 × 200; 18 to `i-06de4e8b8b1e7575f`, 12 to `i-0e1d307f004e60aa9`.** The LB handled 30 requests (`lb_routing_decision_seconds_count` delta), so 0 came from other clients. Run 1 (`T053806Z`, same tally method, before the parsing fix) had 30 × 200 split 16 / 14; its summary mis-parsed the lines, but the raw responses are valid. Each request is a new session with a random key, so the split is a random 30-key sample of the ring, not a balance measurement.

### Backend replacement (`CONFIRM=yes make aws-replace`)

Victim `i-06de4e8b8b1e7575f` (UP); replacement `i-0339392543e2f0dbe`. t0 = the `terminate-instances` call, 2026-11-30T05:40:18.401Z (laptop clock). `/debug/backends` was polled every 1 s (253 polls, 0 failed). Poll times are upper bounds with 1 s resolution. LB log times are on the LB host's clock, and ASG and EC2 times on AWS's clock. All three are NTP-synced, but the skew between them was not measured.

| t − t0 | Event | Source |
|---|---|---|
| +1.677 s | victim UP → SUSPECT (ProbeFail) | LB log 05:40:20.078 |
| +2.184 s | victim SUSPECT → DOWN (ProbeFail) | LB log 05:40:20.585; poll +2.408 s |
| +4.720 s | victim removed from membership (EC2 sweep no longer lists it as running) | LB log 05:40:23.121; poll +5.359 s |
| **+111.842 s** | ASG activity "Terminating EC2 instance: i-06de4e8b8b1e7575f" starts | ASG 05:42:10.243 |
| +113.367 s | ASG activity "Launching a new EC2 instance: i-0339392543e2f0dbe" | ASG 05:42:11.768 |
| +124.668 s | replacement added (RECOVERING), first probe refused → DOWN | LB log 05:42:23.069; poll +125.362 s (listed as DOWN) |
| +238.648 s | replacement container started (125.3 s after the launch activity) | boot log 05:44:17.049 |
| +239.112 s | replacement DOWN → RECOVERING (ProbeOK) | LB log 05:44:17.513 |
| **+240.102 s** | replacement RECOVERING → UP (admitted, serving) | LB log 05:44:18.503; poll +240.360 s |

How to read this:
- **The LB reacted in seconds.** Not routable 2.2 s after the terminate call, removed 4.7 s after it.
- **The ASG reacted after about 112 s.** Its replacement started 111.8 s after the terminate call. This is the ASG's own detection delay (EC2 health checks), not the LB's. With the ~2-minute boot, it dominates the 240 s from terminate to the replacement serving.
- **The replacement entered the ring about 11 s after launch.** It was in the next 10 s EC2 sweep, 11.3 s after the launch activity, 2 minutes before its container was up. RECOVERING → DOWN on the first refused probe is the M4 rule (any probe failure in RECOVERING → DOWN). It had never been UP, so it was never admitted and got no traffic, panic mode included.
- **It was admitted 1.45 s after its container started.**

**Panic mode: not entered.** `lb_panic_entries_total` 0 → 0, `lb_panic_seconds_total` 0 → 0, `lb_panic_mode` 0 at both scrapes, and no panic line in the LB log. While the victim was DOWN (05:40:20.585 → 05:40:23.121), 1 of 2 admitted backends was routable: `1 × 10000 < 5000 × 2` is false, so exactly 0.5 is not panic. After removal it was 1 of 1. The booting replacement was never admitted, so it never counted.

**Client requests: none failed.** 365 curls (one every 0.5 s, each a new session) from before the terminate to after the replacement was UP: **365 × 200**. `lb_retries_total` 0 → 0. `lb_failovers_total` 0 → 97: requests whose ring owner was not routable, served by the next routable backend. Most fall in the replacement's ~115 s in the ring as DOWN; the victim was DOWN and still in the ring for 2.5 s. The LB handled 365 requests (`lb_routing_decision_seconds_count` 60 → 425), the same number the script sent, so 0 came from other clients. The script's first summary printed −40 "beyond sent". That was an artifact: discovery deleted the victim's `lb_requests_total` series (`metrics.ForgetBackend`, the M5/M6 contract), and the old `awsstat reqs` subtracted its pre-run 34. `awsstat reqs` now counts by `lb_routing_decision_seconds_count`, which the LB observes once per request and which survives backend removal. It lists deleted series separately (`reqs-corrected.txt`, and a test case with these numbers).

### LB memory on Linux: RSS vs Go's accounting (`make aws-rss`)

The M8.5 question: in Docker Desktop, the idle LB's RSS grew 106 → 436 MiB while Go reported about 870 MiB of heap released. Here: 69 samples every ~10 s of `/metrics`. Phases were idle 60 s, then **100 rps for 180 s from vegeta on the laptop over the internet** (a modest rate, labelled as such: not an AWS load test, and its latencies include the internet path), then idle 600 s. The LB's own `/proc` and cgroup data was read over SSM at 4 phase boundaries.

| Series (MiB) | idle0 (6 samples) | load (18) | idle (45) |
|---|---|---|---|
| RSS (`process_resident_memory_bytes`) | 19.8–19.9 | 19.8–21.1 | 19.9–20.6 |
| heap in use | 3.4–4.3 | 3.6–4.8 | 3.3–4.5 |
| heap released | 2.4–2.5 | 1.5–2.5 | 2.0–2.7 |
| Go sys | 13.3 | 13.3 | 13.3 |
| RSS − (Go sys − released) | 9.0 | 9.0–9.3 | 9.2–9.4 |
| goroutines | 17 | 17–77 | 15–50 |

| Host snapshot (SSM) | VmRSS | RssAnon | RssFile | AnonHugePages | cgroup anon_thp | restarts / OOM |
|---|---|---|---|---|---|---|
| 0 start | 20436 kB | 7848 kB | 12588 kB | 0 kB | 0 | 0 / false |
| 1 before load | 20328 kB | 7740 kB | 12588 kB | 0 kB | 0 | 0 / false |
| 2 after load | 21068 kB | 8352 kB | 12716 kB | 0 kB | 0 | 0 / false |
| 3 end | 20804 kB | 8088 kB | 12716 kB | 0 kB | 0 | 0 / false |

Load phase (vegeta): 18000 requests at 100.01/s, 100% success (all 200), latency p50 65.657 ms, p99 153.193 ms, max 379.459 ms (internet round trip included). The LB handled 18001, so 1 request came from another client.

**Result: no RSS growth, and the M8.5 question remains open.**
- At this load the LB's RSS stayed at about 20 MiB through load and 10 min of idle. RSS was a near-constant 9 MiB above what Go believes it holds; the RssFile of about 12.6 MiB (the mapped binary) accounts for that.
- This run did not recreate the M8.5 conditions. There, the growth followed an overload with about 41k goroutines and about 870 MiB of heap released. Here the heap never exceeded 5 MiB in use, and no more than 77 goroutines ran. So it neither confirms nor rules out the M8.5 behaviour.
- **One relevant fact for the THP hypothesis:** on this host THP is `madvise`, and the LB had 0 kB AnonHugePages in every snapshot. Docker Desktop's THP setting was not recorded in M8.5.
- Recreating the M8.5 conditions here would need a burst large enough to grow the heap to hundreds of MiB. On the t3.small that means close to saturation, which M9 avoids by decision. Not done.

**Sampling gap.** No samples between 06:01:07 and 06:03:49 UTC (161.9 s, idle phase only). The laptop went to idle sleep: `pmset -g log` shows "Entering Sleep state due to 'Idle Sleep'" at 22:01:14 PST and "Wake from Deep Idle" at 22:03:48 PST. The LB on EC2 kept running. The load phase was not affected, and the idle samples on either side agree. Future runs should use `caffeinate -s -i make aws-rss`.

### How to quote M9

- "Deployed on AWS with Terraform: an LB (t3.small) with EC2-tag discovery in front of an auto-scaling backend group (t3.micro, 2–6). When a backend was terminated, the LB stopped routing to it within about 2 s and dropped it from membership within 5 s. The ASG launched a replacement about 112 s later, and the replacement was serving 240 s after the terminate, with 0 of 365 client requests failing and panic mode not entered." One run, with the clock caveats above.
- Never quote the replacement time as the LB's failover time: about 112 s of it is the ASG's detection and about 2 minutes is the boot-time build.
- The boot times are build-at-boot numbers on these instance types: about 2 min for a backend, about 22 min for the t3.small LB (memory-bound compile).
- The rss result is "no growth at 100 rps (laptop-side, over the internet)". It does not answer the M8.5 idle-RSS question.

### Teardown

`CONFIRM=yes make tf-destroy` at 2026-11-30T06:07:55Z → 06:09:08Z: `Destroy complete! Resources: 26 destroyed.` Afterwards, read-only calls in us-east-2 at 06:09:17Z found no non-terminated instances (the 7 M9 instances all `terminated`), no EBS volumes, no network interfaces, no Elastic IPs, no launch templates, no ASGs, no budgets, no non-default security groups, only the default VPC (`172.31.0.0/16`), no `lb-m9*` IAM roles or instance profiles, and an empty Terraform state. One thing remains: the `AWSServiceRoleForAutoScaling` service-linked role, which AWS created at 05:05:45 for the first ASG. Terraform does not manage it, and it costs nothing.
