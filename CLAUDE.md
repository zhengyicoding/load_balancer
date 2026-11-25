# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Always follow SPEC.md. Work one milestone at a time.

## Project state

This is a Go (1.22+) HTTP layer-7 load balancer built milestone by milestone (M0–M10) per `SPEC.md`. `SPEC.md` is the source of truth for requirements, repo layout, and acceptance checks. Read the relevant milestone section before planning or implementing it. Use plan mode for M3, M5, and M7.

## Progress

- M0 complete (staticcheck v0.7.0, Go 1.25.x in CI). CI green on `main`.
- M1 complete (config, pool, round-robin proxy, `cmd/backend`, `cmd/lb`), committed.
- M2 complete, committed: `deploy/docker/` (one parameterized `Dockerfile` with `ARG CMD=lb|backend`, `docker-compose.yml`, `lb.yaml`, `prometheus.yml`), `make up`/`down`, and a minimal `/metrics` listener (`metrics_listen`, default `:9100`, default registry only; LB collectors are M5). Compose publishes 8080, 9090, and `127.0.0.1:9100`; backends are unpublished.
- M3 complete, committed (`6b44dae`): `internal/hashring` (sorted points + parallel owners/next, NUL-separated vnode keys, smallest-id wins collisions, `Next` = next distinct owner clockwise for M4), `pool.Ring` interface on `Snapshot` (built only in `proxy.NewSnapshot`; health-only swaps must reuse it), `proxy.HashRing` selector (default; RoundRobin kept), session key in `internal/proxy/session.go`, `cmd/rebalance-sim` (remove = every choice of removed backend, mean + max). Config: `routing.{selector,vnodes}`, `session.set_cookie`. Session rule decided by the user: cookie → X-Session-ID (no cookie set) → new cookie (route by it) → client IP only when `set_cookie: false`. Header-name constants must be in canonical MIME form (`X-Request-Id`), or `Header.Get` allocates per request. RESULTS.md has M3 numbers at `6b44dae`. "< 5% moved" holds for remove only at N=50 (max 2.4037%); at N=20, max remove is 5.5616%. Resume claims must cite N=50. Don't tune vnodes/seed to hit a target.
- M4 complete, committed (`282bc6c`): `internal/health` (pure `Step` state machine + `Checker`, the single writer), health-aware `HashRing`/`RoundRobin` with `Retry`, dial-error retry in `proxy`, `/debug/backends` on the metrics listener, `bench/failover.sh` + `bench/failoverstat`, `make failover-test` plus the `RETRY=off` negative control. RESULTS.md has M4 numbers at `282bc6c` (results not yet committed). Retry on: 0 of 60000 requests failed over 10 kills at 500 rps (downtime 0 ms), detection median 69.108 / max 117.086 ms. Retry off: 39 failed (3–5 per kill), downtime median 65.070 / max 112.125 ms, detection median 74.982 / max 124.980 ms. Detection is an upper bound (10 ms polls, includes `docker kill` latency). Resume claims must say downtime was measured as 0 with retry on and cite the control. Don't claim "< 3 s" alone.
- **M4 decisions (user-approved):**
  - **Routable = {UP, SUSPECT}.** DOWN and RECOVERING get no traffic. Why: SUSPECT means unconfirmed, so it keeps serving; this avoids session churn on single blips; retry covers idempotent requests during the confirmation window. SPEC.md M7 `NeverRouteToDown` was changed to "dispatched to a backend whose view is UP or SUSPECT". `pool.State.Routable()` is the one place this lives; the TLA+ model must match.
  - **LB retry only on dial-phase errors** (`*net.OpError` with `Op == "dial"`: refused, dial timeout, DNS, unreachable), once, on the next routable backend clockwise, only for `retry.methods` (default GET/HEAD/PUT/DELETE/OPTIONS) and `ContentLength == 0`. A reset after the request was written is not retried (502 + passive failure). Go's Transport has its own retry on reused connections below `RoundTrip`; that is one LB attempt.
  - Passive failures are ignored in DOWN and RECOVERING (stragglers from before DOWN). The passive window survives SUSPECT → UP and is cleared on entering DOWN. SUSPECT + probe OK → UP immediately. Any probe failure in RECOVERING → DOWN.
  - Static backends start UP; discovery-added ones (M6) must start RECOVERING (`health.NewTracker(pool.Recovering)`).
  - `health.Checker` is the only goroutine that calls `pool.Store`. M6 discovery must send membership changes through it, not store snapshots itself. Health-only swaps use `Snapshot.WithHealth`, which keeps the same `Backends` slice and `Ring` pointer.
  - Retry is plumbed through a pooled `attemptWriter` (ResponseWriter wrapper with `Unwrap`) that the per-backend `ErrorHandler` type-asserts, so there is no `context.WithValue` on the hot path.
- M5 implemented, not yet committed: `internal/metrics` (all §4.5 metrics + `lb_backend_state`, `lb_passive_reports_dropped_total`; definitions in ARCHITECTURE.md "Metrics (M5)"), `Selector.Select` returns a `failover` flag, per-backend metric handles resolved in `NewSnapshot`, `metrics.ForgetBackend` hook for M6, `bench/metrics.sh` + `bench/promstat`, `make metrics-test`. `lb_requests_total` is recorded once per request; `ModifyResponse` must always return nil. Tests read metrics via `internal/metrics/metricstest`, not `prometheus/testutil` (that would add `kylelemons/godebug` to go.mod). Grafana skipped.
- **Minimum Go version is 1.25.0** (`go.mod` was 1.22). `client_golang` v1.24.0 requires it; v1.25.0 needs Go 1.26 and was not used because local and CI are on 1.25.x. Don't bump `client_golang` past v1.24.x until CI's Go is raised.

## Open items

- **BenchmarkHandler slowdown after M5 (investigate in M8).** At default GC, `BenchmarkHandler` (`internal/proxy/bench_test.go`) is about 900 ns/op slower after M5, with identical allocs/op. The metric work alone (`BenchmarkRequestPath` in `internal/metrics`) is 191 ns/op with 0 allocs, and with less frequent GC (`GOGC=400`) the gap is about 250 ns. The suspected cause is a GC side effect of the benchmark's small heap, but that is **unproven**. In M8, take a CPU profile before quoting end-to-end latency, and don't attribute or quote the gap until then.

## Commands

These are the planned `Makefile` targets from SPEC.md. Check that a target exists before relying on it.

- `make build`, `make test`, `make bench`
- `make lint`: `go vet` + `staticcheck`
- `make up` / `make down`: Docker Compose env (LB + 5 backends + Prometheus)
- `make tla`: runs TLC via a downloaded `tla2tools.jar` (never commit the jar)
- `make failover-test`: `bench/failover.sh`. `RETRY=off make failover-test` is the negative control (`deploy/docker/lb.retry-off.yaml` via `LB_CONFIG`; must report failures). Both modes report detection time (kill → `/debug/backends` shows DOWN, 10 ms polls). Needs Docker; vegeta pinned via `VEGETA_VERSION`, installed to a temp dir, never in go.mod; raw output in `bench/out/` (gitignored).
- `make metrics-test`: `bench/metrics.sh` (M5 acceptance). 1000 rps × 60 s, kills/restarts backend3 at 25/40 s, saves raw Prometheus responses + `/metrics` in `bench/out/metrics-*`, and reports the p99 routing bucket for the steady window [5,24] s and the full run. Report as "p99 falls in the ≤ X bucket", never the interpolated value as exact.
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
