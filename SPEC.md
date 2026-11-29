# SPEC.md — Distributed Load Balancer (Go)

**IDE:** Visual Studio Code + Claude Code extension
**Stack:** Go 1.22+, Docker / Docker Compose, Prometheus, TLA+ (TLC), Terraform, AWS (EC2, VPC, Security Groups, Auto Scaling)

---

## 0. How to use this spec with Claude Code

1. Create an empty repo, put this file at the root as `SPEC.md`.
2. Open the folder in VS Code, install the **Claude Code** extension, and run `claude` in the integrated terminal (it connects to the editor so diffs open in VS Code).
3. Run `/init` to generate `CLAUDE.md`, then add this line to it: `Always follow SPEC.md. Work one milestone at a time.`
4. For each milestone, prompt: *"Read SPEC.md. Plan milestone M<n>, show me the plan, then implement it and run its acceptance checks."* Use plan mode (Shift+Tab) for M3, M5, and M7.
5. Review and commit after each milestone (`git commit -m "M<n>: ..."`).

### Rules for Claude
- Do not mark a milestone done until every acceptance check in it passes locally.
- Never invent benchmark numbers. All numbers go in `docs/RESULTS.md` with the exact command, commit hash, machine, and date.
- Keep the standard library first; allowed deps: `github.com/prometheus/client_golang`, `github.com/cespare/xxhash/v2`, `gopkg.in/yaml.v3`, `github.com/aws/aws-sdk-go-v2/*`. Ask before adding others.
- Every package gets table-driven unit tests; run `go test -race ./...` before finishing a milestone.
- Never run `terraform apply` without asking me first.

---

## 1. Goal

An HTTP layer-7 load balancer that spreads traffic across many backend servers, keeps sessions pinned to the same backend, fails over fast when a backend dies, has its routing logic formally verified in TLA+, and runs on AWS with an auto-scaling backend pool.

### Target results (must be measured, not assumed)

| Claim | Target | How it is measured |
|---|---|---|
| Routing decision latency | p99 < 1 ms (expected: microseconds) | `routing_decision_seconds` histogram + `go test -bench` (M3, M8) |
| Redistribution on membership change | < 5% (see §4.2 definition) | `cmd/rebalance-sim` (M3) |
| Downtime when a backend dies | < 3 s | kill test in `bench/failover.sh` (M4) |
| Routing correctness | TLC finds no invariant violations | `make tla` (M7) |

---

## 2. Repo layout

```
.
├── cmd/
│   ├── lb/               # load balancer binary
│   ├── backend/          # tiny test backend (echoes its ID, /healthz, fault toggles)
│   └── rebalance-sim/    # hash-ring redistribution simulator
├── internal/
│   ├── config/           # YAML config + validation
│   ├── hashring/         # consistent hashing with virtual nodes
│   ├── pool/             # backend set, health state, atomic snapshots
│   ├── health/           # active + passive health checks
│   ├── proxy/            # reverse proxy, session key extraction, retry
│   ├── discovery/        # static file provider + AWS EC2 tag provider
│   └── metrics/          # Prometheus collectors
├── tla/
│   ├── LoadBalancer.tla
│   └── LoadBalancer.cfg
├── deploy/
│   ├── docker/           # Dockerfiles, docker-compose.yml, prometheus.yml
│   └── terraform/        # VPC, SGs, LB instance, backend ASG
├── bench/                # load scripts, failover script
├── docs/
│   ├── ARCHITECTURE.md   # Mermaid diagrams
│   └── RESULTS.md
├── Makefile
└── SPEC.md
```

Makefile targets: `build`, `test`, `bench`, `lint` (`go vet` + `staticcheck`), `up` / `down` (compose), `tla`, `failover-test`, `tf-plan`.

---

## 3. Architecture

```
client ──► LB (:8080) ──► hash ring lookup ──► backend_i (:9000)
              │                  ▲
              │          pool snapshot (atomic.Pointer)
              │                  ▲
              ├── health checker (active probes + passive errors)
              ├── discovery (static file / EC2 tags)
              └── /metrics (:9100) ──► Prometheus
```

Hot path rules: no locks, no allocations beyond what `net/http` needs. The pool and ring are immutable snapshots swapped with `atomic.Pointer`; health and discovery build a new snapshot and swap it.

---

## 4. Functional requirements

### 4.1 Proxy
- Reverse proxy built on `net/http/httputil.ReverseProxy` with a tuned `http.Transport` (keep-alives, `MaxIdleConnsPerHost` ≥ 100, dial timeout 500 ms, response-header timeout configurable).
- Adds `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Request-ID` (generate if missing).
- Response header `X-Backend-ID` (debug mode only) so tests can see where a request went.
- Graceful shutdown on SIGTERM: stop accepting, drain in-flight requests up to 10 s.

### 4.2 Consistent hashing and session affinity
- Ring of `uint64` points from xxhash, 150 virtual nodes per backend by default (configurable), sorted slice + binary search.
- Session key, in priority order: cookie `LB_SESSION` → header `X-Session-ID` → client IP. If no cookie, the LB sets `LB_SESSION` (random 128-bit) on the response.
- A backend that is unhealthy is skipped: walk clockwise to the next healthy backend's point.
- **Redistribution metric** (both must be reported in RESULTS.md):
  - *Total moved* — % of keys whose backend changes when one node is added/removed. Theory is ≈ 1/(N+1), so < 5% needs N ≥ 20 backends. The simulator must report this for N = 5, 10, 20, 50.
  - *Unnecessary moves* — % of keys that moved between two backends that did not change. Should be ~0%.
  - The resume claim must match whichever metric and N were actually measured.

### 4.3 Health checking and failover
- **Active:** `GET /healthz` every 500 ms, timeout 300 ms. Mark DOWN after 2 consecutive failures, UP after 3 consecutive successes. Jitter probes ±10%.
- **Passive:** a connection error or 502/503/504 from a backend counts as a failure immediately; 3 passive failures within 5 s mark it DOWN without waiting for the probe.
- **Retry:** on connection refused/reset before any bytes are sent, retry once on the next healthy backend on the ring. Only for idempotent methods (GET, HEAD, PUT, DELETE, OPTIONS) unless config allows otherwise.
- State machine per backend: `UP → SUSPECT → DOWN → RECOVERING → UP`. Document it in ARCHITECTURE.md; the TLA+ model (M7) must model the same states.

### 4.4 Discovery
- `static`: YAML list of backends, hot-reloaded on file change (poll mtime every 2 s).
- `ec2`: every 10 s, `DescribeInstances` filtered by tag `lb-pool=<name>` and state `running`; private IP + configured port. New instances enter as RECOVERING and must pass health checks before receiving traffic.

### 4.5 Metrics (Prometheus, `:9100/metrics`)
- `lb_requests_total{backend,code}` counter
- `lb_routing_decision_seconds` histogram (buckets from 1 µs to 5 ms) — measures only ring lookup + selection, not upstream time
- `lb_upstream_duration_seconds{backend}` histogram
- `lb_backend_up{backend}` gauge
- `lb_backend_state_transitions_total{backend,from,to}` counter
- `lb_retries_total`, `lb_failovers_total`

### 4.6 Test backend (`cmd/backend`)
- Returns its ID and the session key it received.
- Admin endpoints for tests: `POST /admin/fail` (healthz returns 500), `POST /admin/slow?ms=`, `POST /admin/recover`.

---

## 5. Milestones

### M0 — Scaffolding
Go module, layout above, Makefile, GitHub Actions running `lint` + `test -race`.
**Accept:** `make lint test` passes on an empty skeleton; CI green.

### M1 — Basic proxy, round robin
Static config, round-robin selection, test backend binary.
**Accept:** integration test starts 3 in-process backends and shows requests hit all three.

### M2 — Docker Compose environment
LB + 5 backends + Prometheus in compose.
**Accept:** `make up` then `curl localhost:8080` works; Prometheus shows the LB target as UP.

### M3 — Consistent hashing + affinity
`internal/hashring`, session key extraction, cookie setting, `cmd/rebalance-sim`.
**Accept:**
- Unit test: same session key → same backend across 10,000 calls.
- Property test: removing one backend only moves keys that were on that backend.
- `go test -bench=. ./internal/hashring` shows lookup well under 1 µs; record in RESULTS.md.
- Simulator output table (N = 5/10/20/50, add and remove) saved in RESULTS.md.

### M4 — Health checking + failover
Active and passive checks, state machine, retry.
**Accept:**
- Unit tests for every state transition.
- `bench/failover.sh`: run steady load (e.g. `hey` or `vegeta` at 500 rps), `docker kill` one backend, record time from kill until error rate returns to 0. Run 10 times; report median and max in RESULTS.md. Max must be < 3 s.
- Sessions on the dead backend move to one other backend and stay there.

### M5 — Metrics + observability
All metrics in §4.5, plus a Grafana dashboard JSON (optional).
**Accept:** after a load run, `lb_routing_decision_seconds` p99 query in Prometheus is < 1 ms; screenshot or query output saved in RESULTS.md.

### M6 — Discovery
Static hot-reload and EC2 tag provider (EC2 tested with a mocked client interface).
**Accept:** adding a backend to the YAML file adds it to the ring within 3 s without dropping requests.

### M7 — TLA+ verification
Model in `tla/LoadBalancer.tla`:
- Constants: `Backends`, `Sessions` (TLC models: safety properties, mutations and witnesses on 3 backends × 3 sessions; liveness on 3 backends × 1 session).
- Variables: `alive` (ground truth), `view` (LB's health belief, using the §4.3 states), `assignment` (session → backend), `inflight`.
- Actions: `Crash(b)`, `Recover(b)`, `Probe(b)` (updates `view` from `alive`), `PassiveFail(b)`, `Route(s)`, `Complete(req)`, `Retry(req)`.
- Invariants:
  - `NeverRouteToDown`: a request is only dispatched to a backend whose view is UP or SUSPECT.
  - `NeverCompleteOnDead`: no request completes successfully on a backend where `alive` is FALSE (it fails and is retried instead).
  - `AffinityHolds`: if a session's assigned backend stays UP in `view`, the session keeps routing to it.
- Liveness (with fairness): if a backend crashes, `view` eventually marks it DOWN.
- Liveness is checked on 3 backends × 1 session (`LoadBalancerLiveness.cfg`), because on 3 × 3 it did not finish in reasonable time. That is sound: requests never write health state, so the behaviours projected onto the health variables (all that `CrashDetected` mentions) are the same for any number of sessions; and requests don't interact, so a request's progress doesn't depend on its session. ARCHITECTURE.md "TLA+ model (M7)" has the full argument.
- Liveness mutation: the spec without weak fairness on `Probe` must make TLC report `CrashDetected` violated, so the liveness property is shown to check something.
- Note in ARCHITECTURE.md: the LB cannot know about a crash instantly, so "never routes to a failed server" is proven as the two invariants above (never dispatch to a DOWN backend; never *succeed* on a dead one). The resume wording should match this.
- `make tla` runs TLC via `tla2tools.jar` (download in a script, don't commit the jar).
**Accept:** TLC reports no violations; also add a deliberately broken variant (`LoadBalancerBuggy.cfg`, retry disabled) that TLC catches — proves the invariants actually check something. `make tla` reports the wall time of every run and the total.

### M8 — Load testing
`bench/load.sh` using `vegeta` against compose: 1k, 5k, 10k rps for 60 s each.
**Accept:** RESULTS.md has throughput, p50/p99 end-to-end latency, p99 routing decision latency, and error rate per run, plus machine specs.

### M9 — AWS deployment (Terraform)
`deploy/terraform`:
- VPC with 2 public subnets (LB) and 2 private subnets (backends) across 2 AZs. To avoid NAT Gateway cost, backends may pull images through VPC endpoints or use public subnets with SGs that only allow traffic from the LB SG — choose one and document it.
- Security groups: LB allows 80/443 from the internet and 22 from my IP only; backends allow 9000 only from LB SG; metrics port only from my IP.
- LB EC2 instance (t3.small) with user-data that installs Docker and runs the LB image with `discovery: ec2`.
- Backend Launch Template + Auto Scaling Group (min 2, max 6), target-tracking on CPU 60%, tagged `lb-pool=main`.
- IAM role for the LB allowing `ec2:DescribeInstances` only.
- Outputs: LB public DNS.
- AWS Budget alarm at $10.
**Accept:** `make tf-plan` is clean; after I approve `apply`, curl the LB DNS, terminate one backend instance, ASG replaces it, LB picks it up automatically. Document results, then `terraform destroy`.

### M10 — Docs and demo
ARCHITECTURE.md with Mermaid diagrams (request flow, health state machine, AWS topology), README with quickstart, a 2-minute demo script.
**Accept:** a fresh clone can follow README to `make up` and run the failover demo.

---

## 6. Non-goals
TLS termination beyond a basic self-signed option, HTTP/2 to backends, WebSockets, L4 load balancing, multi-LB HA.

## 7. Definition of done
All milestones accepted, CI green, RESULTS.md filled with real measured numbers, infra destroyed after the demo.
