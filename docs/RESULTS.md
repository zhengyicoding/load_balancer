# Results

Every number here is recorded with the exact command, commit hash, machine, and date. Values are copied from the raw output below, without rounding or estimates.

## Environment (M3 runs)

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
