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
- **Minimum Go version is 1.25.0** (`go.mod` was 1.22). `client_golang` v1.24.0 requires it; v1.25.0 needs Go 1.26 and was not used because local and CI are on 1.25.x. Don't bump `client_golang` past v1.24.x until CI's Go is raised.

## Commands

These are the planned `Makefile` targets from SPEC.md. Check that a target exists before relying on it.

- `make build`, `make test`, `make bench`
- `make lint`: `go vet` + `staticcheck`
- `make up` / `make down`: Docker Compose env (LB + 5 backends + Prometheus)
- `make tla`: runs TLC via a downloaded `tla2tools.jar` (never commit the jar)
- `make failover-test`: `bench/failover.sh`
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
- **Health state machine:** `UP → SUSPECT → DOWN → RECOVERING → UP`, driven by active `/healthz` probes and passive failures (conn errors, 502/503/504). Backends added by discovery enter as RECOVERING. The TLA+ model in `tla/` must use the same states. Change the Go code and the spec together.
- **Retry:** retry once, on the next healthy ring backend, only for connection refused/reset before any bytes are sent, and only for idempotent methods.
- **Metrics:** `lb_routing_decision_seconds` measures only ring lookup + selection, not upstream time. Keep it that way, because it backs the p99 < 1 ms claim.
- **TLA+ wording:** the LB cannot detect a crash instantly. So "never routes to a failed server" is stated as two invariants: `NeverRouteToDown` and `NeverCompleteOnDead`. Docs and resume text must use this framing. `LoadBalancerBuggy.cfg` (retry disabled) must be caught by TLC.
- `cmd/backend` is a test backend. It echoes its ID and session key and has `/admin/{fail,slow,recover}` fault toggles that integration and failover tests use. The `X-Backend-ID` response header is only sent in debug mode.
