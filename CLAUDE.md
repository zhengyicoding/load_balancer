# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Always follow SPEC.md. Work one milestone at a time.

## Project state

This is a Go (1.22+) HTTP layer-7 load balancer built milestone by milestone (M0–M10) per `SPEC.md`. `SPEC.md` is the source of truth for requirements, repo layout, and acceptance checks. Read the relevant milestone section before planning or implementing it. Use plan mode for M3, M5, and M7.

## Progress

- M0 complete (staticcheck v0.7.0, Go 1.25.x in CI). CI green on `main`.
- M1 complete (config, pool, round-robin proxy, `cmd/backend`, `cmd/lb`), committed.
- M2 complete, committed: `deploy/docker/` (one parameterized `Dockerfile` with `ARG CMD=lb|backend`, `docker-compose.yml`, `lb.yaml` (moved to `deploy/docker/lb/` in M6), `prometheus.yml`), `make up`/`down`, and a minimal `/metrics` listener (`metrics_listen`, default `:9100`, default registry only; LB collectors are M5). Compose publishes 8080, 9090, and `127.0.0.1:9100`; backends are unpublished.
- M3 complete, committed (`6b44dae`): `internal/hashring` (sorted points + parallel owners/next, NUL-separated vnode keys, smallest-id wins collisions, `Next` = next distinct owner clockwise for M4), `pool.Ring` interface on `Snapshot` (built only in `proxy.NewSnapshot`; health-only swaps must reuse it), `proxy.HashRing` selector (default; RoundRobin kept), session key in `internal/proxy/session.go`, `cmd/rebalance-sim` (remove = every choice of removed backend, mean + max). Config: `routing.{selector,vnodes}`, `session.set_cookie`. Session rule decided by the user: cookie → X-Session-ID (no cookie set) → new cookie (route by it) → client IP only when `set_cookie: false`. Header-name constants must be in canonical MIME form (`X-Request-Id`), or `Header.Get` allocates per request. RESULTS.md has M3 numbers at `6b44dae`. "< 5% moved" holds for remove only at N=50 (max 2.4037%); at N=20, max remove is 5.5616%. Resume claims must cite N=50. Don't tune vnodes/seed to hit a target.
- M4 complete, committed (`282bc6c`): `internal/health` (pure `Step` state machine + `Checker`, the single writer), health-aware `HashRing`/`RoundRobin` with `Retry`, dial-error retry in `proxy`, `/debug/backends` on the metrics listener, `bench/failover.sh` + `bench/failoverstat`, `make failover-test` plus the `RETRY=off` negative control. RESULTS.md has M4 numbers at `282bc6c` (results not yet committed). Retry on: 0 of 60000 requests failed over 10 kills at 500 rps (downtime 0 ms), detection median 69.108 / max 117.086 ms. Retry off: 39 failed (3–5 per kill), downtime median 65.070 / max 112.125 ms, detection median 74.982 / max 124.980 ms. Detection is an upper bound (10 ms polls, includes `docker kill` latency). Resume claims must say downtime was measured as 0 with retry on and cite the control. Don't claim "< 3 s" alone.
- **M4 decisions (user-approved):**
  - **Routable = {UP, SUSPECT}.** DOWN and RECOVERING get no traffic. Why: SUSPECT means unconfirmed, so it keeps serving; this avoids session churn on single blips; retry covers idempotent requests during the confirmation window. SPEC.md M7 `NeverRouteToDown` was changed to "dispatched to a backend whose view is UP or SUSPECT". `pool.State.Routable()` is the one place this lives; the TLA+ model must match.
  - **LB retry only on dial-phase errors** (`*net.OpError` with `Op == "dial"`: refused, dial timeout, DNS, unreachable), once, on the next routable backend clockwise, only for `retry.methods` (default GET/HEAD/PUT/DELETE/OPTIONS) and `ContentLength == 0`. A reset after the request was written is not retried (502 + passive failure). Go's Transport has its own retry on reused connections below `RoundTrip`; that is one LB attempt.
  - Passive failures are ignored in DOWN and RECOVERING (stragglers from before DOWN). The passive window survives SUSPECT → UP and is cleared on entering DOWN. SUSPECT + probe OK → UP immediately. Any probe failure in RECOVERING → DOWN.
  - Static backends start UP; discovery-added ones (M6) must start RECOVERING (`health.NewTracker(pool.Recovering)`).
  - `health.Checker` is the only goroutine that calls `pool.Store`. M6 discovery must send membership changes through it, not store snapshots itself. Health-only swaps use `Snapshot.WithHealth`, which keeps the same `Backends` slice and `Ring` pointer.
  - Retry is plumbed through a pooled `attemptWriter` (ResponseWriter wrapper with `Unwrap`) that the per-backend `ErrorHandler` type-asserts, so there is no `context.WithValue` on the hot path.
- M5 complete, committed (`d7d3c8e`): `internal/metrics` (all §4.5 metrics + `lb_backend_state`, `lb_passive_reports_dropped_total`; definitions in ARCHITECTURE.md "Metrics (M5)"), `Selector.Select` returns a `failover` flag, per-backend metric handles resolved in `NewSnapshot`, `metrics.ForgetBackend` hook for M6, `bench/metrics.sh` + `bench/promstat`, `make metrics-test`. `lb_requests_total` is recorded once per request; `ModifyResponse` must always return nil. Tests read metrics via `internal/metrics/metricstest`, not `prometheus/testutil` (that would add `kylelemons/godebug` to go.mod). Grafana skipped. RESULTS.md has M5 numbers at `d7d3c8e` (results not yet committed). The routing-decision p99 falls in the ≤ 2.5 µs bucket (resolution (1 µs, 2.5 µs]) in the steady window, in the full run, and exactly over all 60000 requests of the LB's own histogram (1000 rps, N=5, one kill + restart). Resume claims must say "≤ 2.5 µs (histogram bucket)", never the interpolated 2.3 µs, and must not present it as end-to-end latency. `BenchmarkHandler` allocs/op are unchanged (32/32/49).
- M6 complete, committed (`00b0cce`): `internal/discovery` (`Diff`, `Sink`, `Static`, `EC2`), membership path in `health.Checker` (`SetMembership` → `applyMembership`; `Build` = `proxy.NewSnapshot`; hooks `OnAdd`/`OnRemove`/`OnMembership`/`OnRejected` run after the store), `discovery` config block, `lb_discovery_*` metrics, compose `backend6` + directory mount (`deploy/docker/lb/`, `LB_CONFIG_DIR`), `bench/discovery.sh` + `bench/discoverystat`, `make discovery-test`. RESULTS.md has M6 numbers at `00b0cce` (results not yet committed). 10 runs at 500 rps, N=5 → 6: (a) write → in the ring, median 1359.9 / max 1985.5 ms; (b) write → first request served, median 2322.1 / max 2991.0 ms; removal → gone, median 1191.8 / max 1966.0 ms; 0 of 180000 failed; 179/1000 keys moved (17.90%, theory 16.67%), 0 unnecessary; invalid write changed nothing. Resume claims must cite (a) for "joins the ring within 2 s/3 s". (b) is only 9 ms under 3 s and its worst case can exceed 3 s, so never claim "serves traffic within 3 s" without citing (b). The 17.90% is at N=5 and is not the < 5% claim.
- **M6 decisions (user-approved):**
  - Providers only send desired lists to the Checker; it is still the only `pool.Store` caller. Unchanged backends keep their whole tracker. Added backends start RECOVERING, and their first probe is immediate. Probe results carry a prober generation, and stale generations are dropped.
  - Same ID with a new addr = new backend for health (RECOVERING, new prober), but `ForgetBackend` is NOT called for it: the new handler already holds the same series.
  - Static: SHA-256 of the file every 2 s (never mtime). Read/parse/validation errors keep the last good list and are counted (`lb_discovery_errors_total{reason=read|parse}`). Non-backend changes log "restart required".
  - EC2: API error/timeout and successful-but-empty both keep the last good list, with a WARNING log on every occurrence. It starts with an empty snapshot (503) until the first non-empty sweep.
  - Deps: `aws-sdk-go-v2` v1.48.0, `/config` v1.33.21, `/service/ec2` v1.350.0 + their `aws-sdk-go-v2/*` internals + `github.com/aws/smithy-go`. All AWS-owned (approved). Ask before any third-party module.
  - "Added to the ring within 3 s" refers to (a), write → listed in `/debug/backends`. (b), write → first request served, includes 3 probes and is reported separately. `bench/discovery.sh` randomizes the write phase (0–2 s) against the 2 s poll. Without that, runs only sample 1–2 points of the cycle.
  - Moved keys are identical every run (same 1000 keys, same ring). Report one value per run, not a pooled percentage over runs.
- M7 complete, committed (`7aa6451`): `tla/LoadBalancer.tla` + `MCLoadBalancer.tla`, `LoadBalancer.cfg` (safety, 3 backends × 3 sessions), `LoadBalancerLiveness.cfg` (liveness, 3 × 1, `-lncheck final`), `LoadBalancerBuggy.cfg` (retry off, checks only `RetryCoversDialFailure`), `tla/tlc.sh`, `make tla` / `make tla-full`. ARCHITECTURE.md "TLA+ model (M7)" has the action → Go table, abstractions and the soundness argument for the liveness split. RESULTS.md has M7 numbers at `7aa6451` (results not yet committed): safety no violation over 10311616 distinct states (3m41s), liveness no violation over 3703744 (25m35s), retry-off + 4 mutations each caught, W1–W12 all reached, `make tla` 29m39s total. Resume claims must use the two-invariant framing and say "model-checked (TLC) on 3 backends × 3 sessions", not "proven for the code". `make tla-full` has not been run.
- **M7 decisions (user-approved):**
  - Liveness runs on 3 backends × 1 session. On 3 × 3, TLC's first periodic liveness check (30.8M-node graph) ran for over 40 minutes without finishing. Sound because requests never write health state and don't interact (argument in ARCHITECTURE.md and SPEC.md M7).
  - Each mutation/witness cfg checks only its target property and must report it violated (TLC stops at the first counterexample). The "violates nothing else" runs (retry-off + 3 safety mutations, each a full 3 × 3 search) are only in `make tla-full` (`TLA_FULL=1`), documented as slow.
  - Liveness mutation: `SpecNoProbeFairness` (no WF on `Probe`) must violate `CrashDetected`. TLC doesn't name violated liveness properties, so that run checks `CrashDetected` alone.
  - `assignment` is the operator `Target(s)`, not a variable: the Go selector keeps no per-session state.
- M8 scripts committed (`b4e9aea`): `bench/load.sh` (`make load-test`), `bench/loadstat`, `bench/vegeta/Dockerfile`, `deploy/docker/docker-compose.load.yml` (cpusets), the `pprof` config flag (metrics listener only), and `gomaxprocs`/`pprof` in the LB banner. Uncommitted: the `LABEL`/`LB_GOGC` knobs used by the two diagnostics, and the RESULTS.md M8 section (numbers at `b4e9aea`).
  - **Main series** (3 × 60 s per cell, all unflagged, 0 errors): p50/p99 through the LB were 1k 0.253 / 0.735 ms, 5k 0.260 / 0.910 ms, 10k 0.313 / 10.608 [6.074, 26.685] ms. LB-added p50 is +0.104 / +0.134 / +0.184 ms. Routing p99 falls in the ≤ 2.5 µs bucket at 1k and ≤ 1 µs at 5k and 10k.
  - **Knee:** at 15k the LB was CPU-saturated, with 6.99% 503s.
  - **Quoting:** M8 claims need the vCPU caveat (cpusets are Docker VM vCPUs, scheduled by macOS across P- and E-cores) and the keep-alive caveat (both hops reuse connections; per-connection setup cost is not measured). Never quote the best 10k rep, the diagnostics, or the host-compare, t3-preview or profile runs as results. RESULTS.md "How to quote M8" has the wording.
- M8.5 implemented, not committed (panic threshold + soak test). Phase A done on the dirty tree (sanity only, not results): lint, `go test -race -count=1`, `make failover-test` PASS (panic entries 0 → 0), TLC safety 3 × 3 no error, the new liveness models and mutations checked, one 15k panic-on rep. Committed as `935a9a1`. Phase B results in RESULTS.md (not yet committed): `make tla` all checks passed (36m04s; safety 20807680 states); 15k panic off vs on, 3 reps each: errors median 19.54% → 0.098% (no 503s with panic on), p99 median 1.05 s → 3.77 s, LB container memory 1.18–1.37 GiB in both arms (design note added to SPEC M9 / ARCHITECTURE). Soak: run 1 invalid (laptop clamshell sleep ~565 s in, backlog replay, vegeta OOM-killed); run 2 (`caffeinate -s -i`, AC, no sleep, samples ≤ 36 ms late) **PLATEAU at 5k rps**: 9M requests, 0 errors, no verdict series growing in the second half; heap diff = per-connection buffers. RSS moves in steps after connection bursts and stays. Resume claims: "no leak at 5k rps over 30 min", never at higher rates. Unexplained: LB RSS grew 106 → 436 MiB while idle with Go reporting 870 MiB released.
- **M8.5 decisions (user-approved):**
  - **Panic over admitted backends only.** Admitted = UP since added/re-addressed (`Tracker.Admitted`; static start = admitted; a new address gets a new tracker, so it resets). Panic ⇔ `admitted > 0 && routable*10000 < bp*admitted` (`pool.PanicMode`; exactly at the threshold is not panic; default 0.5; 0 = off). Cold start (nothing admitted) is still the fast 503, so SPEC §4.4 holds.
  - **Zero routable is panic too** (the M8 cascade was exactly that). Cost: all-dead gives 502 after dial + retry instead of an instant 503.
  - **Retry in panic prefers routable**, else next admitted.
  - Panic lives on the snapshot (`WithHealthAdmitted` precomputes `sel`); the hot path reads `Selectable(i)`. The checker logs edges and calls `OnPanic` after the store. `lb_panic_seconds_total` (CounterFunc) is an addition beyond the request, for exact time in panic from a `/metrics` diff.
  - **No load shedding** in M8.5 (design note for M9/M10).
  - TLA+: `adm`, ghost `upSinceAddr` (same meaning, own update lines; `AdmittedImpliesUp` catches `keepadm`; kept; the no-ghost comparison was dropped by the user, so only the count with the ghost is reported), `Readdress(b)` (severs `sent` requests: over-approximation), `PanicPct` constant. `NeverRouteToDown` now has the panic exception: resume text must say "outside panic mode".
  - **Liveness split (replaces the M7 3 × 1 run):** `CrashDetected` on 1 backend with no requests, `RequestsAnswered` on 2 × 1 (sound: requests never write health; a backend's health actions touch only its own health; request progress never depends on health or session). Safety, mutations and witnesses stay on 3 × 3.
  - 15k before/after uses the same binary: `LB_CONFIG=lb.panic-off.yaml` (config test: differs only in `panic_threshold`) vs `lb.yaml`.
  - Soak verdict rule is in `bench/soakstat` (package comment) and ARCHITECTURE.md; state it "at 5k rps", with the 5%-per-half detection limit.
  - `bench/failover.sh`'s banner check matched `retry=X)`, which hasn't matched since M6 added `discovery=` after it; fixed to `retry=X `. It now also fails if `lb_panic_entries_total` changes.
- **Minimum Go version is 1.25.0** (`go.mod` was 1.22). `client_golang` v1.24.0 requires it; v1.25.0 needs Go 1.26 and was not used because local and CI are on 1.25.x. Don't bump `client_golang` past v1.24.x until CI's Go is raised.

## Open items

- **BenchmarkHandler slowdown after M5: narrowed in M8, not closed.** Re-measured on 2026-11-30 (`b90524a` → `d7d3c8e`, median ns/op): owner-up +737.5, owner-down +1030.0, retry +1041.5, with allocs/op identical.
  - **Evidence:** `GOGC=off` shrinks the owner-up gap to +233.5 ns (noisy), about the cost of the metric work alone (~190 ns). GC cycles per 1M ops rose 11886 → 12772 (+7.5%) on a 4 MB-goal heap. The macOS CPU-profile diff puts the extra time in runtime GC worker scheduling and `madvise`, not LB code, but darwin profiles misattribute samples (`Handler.ServeHTTP` gets only 5–6% of samples).
  - **Not established:** why M5 causes more GC cycles at identical allocs.
  - **Next step if ever needed:** Linux profiles of the benchmark (e.g. in a container).
  - **Separate, uninvestigated:** HEAD `b4e9aea` is a further +430.5 ns (owner-up) slower than M5.
  - **Quoting:** never quote these ns/op as LB latency.
- **10k rps LB p99 tail (M8 finding, cause not established).** Main series p99 at 10k: 6.074 / 10.608 / 26.685 ms (median 10.608), while direct-rr was 0.423–0.919 ms.
  - **Ruled out:** stop-the-world GC pauses as the primary cause (mean 143–166 µs).
  - **GC implicated:** one diagnostic rep in a fresh LB at `GOGC=400` had p99 0.906 ms, against 4.652 ms in a fresh default-GOGC control (n=1 each).
  - **Process age implicated:** in the long-lived LB process, end-of-run RSS grew 63.1 → 71.4 → 99.8 MiB and GCs per window fell, yet p99 rose.
  - **Contributing:** direct-rr also shows smaller stall bursts (laptop VM).
  - **Quoting:** median with the full range, never the best rep. Not to be investigated further in M8. Candidates for later: GC tuning (`GOGC`/`GOMEMLIMIT`), long-lived-process effects, measuring on Linux/EC2 (M9).
- **No load shedding.** At 15k rps the CPU-saturated LB marked all 5 healthy backends DOWN twice in 60 s and answered 503 (6.99% errors), and at 20k 54.43% errors. A design note for M9 and M10, not an M8 fix.

- **`bench/metrics.sh` first-scrape wait: fixed in M8 (`b4e9aea`).** It now waits for a Prometheus sample of `lb_routing_decision_seconds_count` newer than the LB container's start before starting load, and records it in `env.txt`. A sanity run (30 s, steady [2,14]) had the scrape 0.15 s before t0 and passed. The M5 numbers in RESULTS.md predate the fix. Rerun at defaults if the M5 numbers are ever re-quoted. It also now rejects steady windows < 10 s (`increase()` needs 2 scrapes).

## Commands

These are the planned `Makefile` targets from SPEC.md. Check that a target exists before relying on it.

- `make build`, `make test`, `make bench`
- `make lint`: `go vet` + `staticcheck`
- `make up` / `make down`: Docker Compose env (LB + 5 backends + Prometheus)
- `make tla`: `tla/tlc.sh`. Runs TLC via a downloaded, SHA-256-pinned `tla2tools.jar` in `bin/` (never commit the jar; needs Java 11+). Correct safety (3 × 3) with panic on and off, liveness (`CrashDetected` on 1 backend with no requests, `RequestsAnswered` on 2 × 1), retry-off, 8 mutations (incl. the liveness one), 15 witnesses. Prints each run's wall time and the total (M8.5 safety 3 × 3 alone ≈ 18 min). Logs in `tla/states/log/` (gitignored).
- `make tla-full`: `make tla` plus the slow "violates nothing else" runs for retry-off and the 3 safety mutations.
- `make failover-test`: `bench/failover.sh`. `RETRY=off make failover-test` is the negative control (`deploy/docker/lb/lb.retry-off.yaml` via `LB_CONFIG`; must report failures). Both modes report detection time (kill → `/debug/backends` shows DOWN, 10 ms polls). Needs Docker; vegeta pinned via `VEGETA_VERSION`, installed to a temp dir, never in go.mod; raw output in `bench/out/` (gitignored).
- `make metrics-test`: `bench/metrics.sh` (M5 acceptance). 1000 rps × 60 s, kills/restarts backend3 at 25/40 s, saves raw Prometheus responses + `/metrics` in `bench/out/metrics-*`, and reports the p99 routing bucket for the steady window [5,24] s and the full run. Report as "p99 falls in the ≤ X bucket", never the interpolated value as exact.
- `make discovery-test`: `bench/discovery.sh` (M6 acceptance). 10 runs × 36 s at 500 rps over 1000 keys against compose on a scratch copy of `deploy/docker/lb/` (`LB_CONFIG_DIR`). Each run: add `b6`, remove it, invalid write, restore. Reports (a)/(a′)/(b), removal times, failures per phase, moved keys, and invalid-write checks. Raw output in `bench/out/discovery-*`. Afterwards the LB stays on the scratch config until `make up`.
- `make soak-test`: `bench/soak.sh` (M8.5). 5k rps × `SOAK_DURATION` (1800 s) on the pinned setup, `/metrics` every 30 s, heap/goroutine profiles at 60 s and end−10 s, diffed; `bench/soakstat` prints the series, per-bin latency, slopes per half and the verdict. `SOAK_DURATION=180` is a sanity run only. Raw output in `bench/out/soak-*` (attack.bin ≈ 230 B/request).
- `make load-test`: `bench/load.sh` (M8). `LB_CONFIG=lb.panic-off.yaml` selects the M8.5 panic-off control (banner `panic=` is checked). Fresh compose with the bench-only `docker-compose.load.yml` (cpusets: vegeta 0-2, lb 3-5, backends 6-8, prometheus 9; fails unless LB gomaxprocs = cpuset size). vegeta runs in a container on the compose network. RATES (1k/5k/10k) × REPS 3 × targets lb / direct-rr / direct-single, each run WARMUP 10 s + DURATION 60 s, COOLDOWN ≥ 11 s. Then a host-side comparison, a 5k CPU profile and an optional `T3_PREVIEW=1` (LB on 2 vCPUs). `bench/loadstat` flags GENERATOR-LIMITED / NOT-SUSTAINED. Raw output in `bench/out/load-*`. Afterwards the containers stay pinned until `make up`.
- `make tf-plan`: Terraform plan for `deploy/terraform`
- Before finishing any milestone, run `go test -race ./...`
- Single test: `go test -race -run TestName ./internal/<pkg>`
- Hashring benchmark: `go test -bench=. ./internal/hashring`

## Hard rules

- A milestone is not done until every one of its acceptance checks passes locally.
- **Never invent benchmark numbers.** Every number goes in `docs/RESULTS.md` with the exact command, commit hash, machine, and date. Resume-style claims (redistribution %, N, failover time) must match what was actually measured.
- Use the standard library first. Allowed deps: `github.com/prometheus/client_golang`, `github.com/cespare/xxhash/v2`, `gopkg.in/yaml.v3`, `github.com/aws/aws-sdk-go-v2/*`. **Ask before adding any other dependency.**
- Every package gets table-driven unit tests.
- **Never run `terraform apply` (or `destroy`) without asking first.**

## Architecture (big picture)

```
client ──► LB (:8080) ──► hash ring lookup ──► backend_i (:9000)
              ├── health checker (active probes + passive errors)
              ├── discovery (static YAML hot-reload / EC2 tags)
              └── /metrics (:9100) ──► Prometheus
```

- **Immutable snapshots on the hot path.** The pool (backends + health state) and the hash ring are immutable and swapped through `atomic.Pointer`. Health and discovery never mutate in place. They build a new snapshot and swap it in. The request path takes no locks and allocates nothing beyond what `net/http` needs.
- **Per-backend handlers live on the snapshot.** Each `pool.Backend` carries its own `http.Handler` (a `httputil.ReverseProxy` with `Rewrite` fixed to that backend), all sharing one `http.Transport`. `proxy.Handler` does `Load` → `Select` → `b.Handler.ServeHTTP`, with no `context.WithValue` on the hot path. Discovery/health rebuild handlers together with the snapshot. `Selector.Select` stays a separate call so M5 can time it.
- **Forwarded headers:** the LB *overwrites* (never appends) `X-Forwarded-For`/`-Proto`/`-Host` (`ReverseProxy.SetXForwarded`), so clients can't spoof them. In M3 the LB's client-IP session key must come from `RemoteAddr`, never from XFF. `cmd/backend` is the opposite: behind the LB it uses the first XFF entry, since its `RemoteAddr` is the LB.
- **Routing:** consistent hashing (xxhash, 150 vnodes/backend by default, sorted slice + binary search). Session key priority: `LB_SESSION` cookie → `X-Session-ID` header → client IP. The LB sets `LB_SESSION` when the cookie is missing. Unhealthy backends are skipped by walking clockwise to the next healthy point.
- **Health state machine:** `UP → SUSPECT → DOWN → RECOVERING → UP`, driven by active `/healthz` probes and passive failures (conn errors, 502/503/504). UP and SUSPECT are routable; DOWN and RECOVERING are not. Backends added by discovery enter as RECOVERING. The TLA+ model in `tla/` must use the same states and routable set. Change the Go code and the spec together.
- **Retry:** retry once, on the next routable ring backend, only for dial-phase errors (nothing was sent), only for idempotent methods without a body.
- **Metrics:** `lb_routing_decision_seconds` measures only ring lookup + selection, not upstream time. Keep it that way, because it backs the p99 < 1 ms claim.
- **TLA+ wording:** the LB cannot detect a crash instantly. So "never routes to a failed server" is stated as two invariants: `NeverRouteToDown` and `NeverCompleteOnDead`. Docs and resume text must use this framing. `LoadBalancerBuggy.cfg` (retry disabled) must be caught by TLC.
- `cmd/backend` is a test backend. It echoes its ID and session key and has `/admin/{fail,slow,recover}` fault toggles that integration and failover tests use. The `X-Backend-ID` response header is only sent in debug mode.
