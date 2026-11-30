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

Makefile targets: `build`, `test`, `bench`, `lint` (`go vet` + `staticcheck`), `up` / `down` (compose), `tla`, `failover-test`, `tf-plan` (M9 adds `tf-init`, `tf-fmt`, `tf-validate`, `tf-apply`, `tf-destroy`, `aws-spread`, `aws-replace`, `aws-rss`).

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
- **Panic threshold (M8.5):** `health.panic_threshold` (default 0.5, 0 disables). A backend is *admitted* once it has been UP since it was added (static backends start admitted; a discovered or re-addressed backend earns it on its first UP). When fewer than the threshold's share of the admitted backends are routable, including zero, the LB routes by the ring over every admitted backend, ignoring health, as Envoy's panic mode does; a retry in panic prefers a routable backend. With no admitted backend (a cold start) the LB answers 503. Entering and leaving panic are logged.

### 4.4 Discovery
- `static`: YAML list of backends, hot-reloaded on file change. Every 2 s the provider reads the whole file and compares its SHA-256 with the last one (M6 decision, replacing the original "poll mtime": mtime can have 1 s granularity, copy tools preserve it, and a replacement file can carry an older one). A file that fails to read, parse or validate keeps the last good list and is counted in `lb_discovery_errors_total`.
- `ec2`: every 10 s, `DescribeInstances` filtered by tag `lb-pool=<name>` and state `running`; private IP + configured port. New instances enter as RECOVERING and must pass health checks before receiving traffic. This holds in panic mode too: panic only uses admitted backends.

### 4.5 Metrics (Prometheus, `:9100/metrics`)
- `lb_requests_total{backend,code}` counter
- `lb_routing_decision_seconds` histogram (buckets from 1 µs to 5 ms) — measures only ring lookup + selection, not upstream time
- `lb_upstream_duration_seconds{backend}` histogram
- `lb_backend_up{backend}` gauge
- `lb_backend_state_transitions_total{backend,from,to}` counter
- `lb_retries_total`, `lb_failovers_total`
- `lb_panic_mode` gauge, `lb_panic_entries_total` counter, `lb_panic_seconds_total` counter (M8.5)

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
- Constants: `Backends`, `Sessions` (TLC models: safety properties, mutations and witnesses on 3 backends × 3 sessions; liveness on smaller models, see below).
- Variables: `alive` (ground truth), `view` (LB's health belief, using the §4.3 states), `assignment` (session → backend), `inflight`.
- Actions: `Crash(b)`, `Recover(b)`, `Probe(b)` (updates `view` from `alive`), `PassiveFail(b)`, `Route(s)`, `Complete(req)`, `Retry(req)`.
- Invariants:
  - `NeverRouteToDown`: a request is only dispatched to a backend whose view is UP or SUSPECT, unless panic mode (M8.5) held in the view it read at dispatch time, and then only to an admitted backend.
  - `NeverRouteToUnadmitted` (M8.5): no request is ever dispatched to a backend that has not been UP since it was added or re-addressed, panic mode included.
  - `PanicRoutesToOwner` (M8.5): in panic mode, a first attempt goes to the session's first admitted backend in ring order, whatever its health.
  - `NeverCompleteOnDead`: no request completes successfully on a backend where `alive` is FALSE (it fails and is retried instead).
  - `AffinityHolds`: if a session's assigned backend stays UP in `view`, the session keeps routing to it.
- Liveness (with fairness): if a backend crashes, `view` eventually marks it DOWN.
- Liveness is checked on small models, because on 3 × 3 it did not finish in reasonable time: `CrashDetected` on 1 backend with no requests (`LoadBalancerLivenessCrash.cfg`), `RequestsAnswered` on 2 backends × 1 session (`LoadBalancerLivenessRequests.cfg`) (M8.5; M7 used 3 × 1 for both). That is sound: requests never write health state; each backend's health actions read and write only that backend's health (one tracker per backend), so `CrashDetected`, a per-backend property, holds for N backends iff for one; and a request's next step is always enabled whatever the health or its session, so its progress doesn't depend on either. ARCHITECTURE.md "TLA+ model (M7)" has the full argument.
- Liveness mutation: the spec without weak fairness on `Probe` (on the 1-backend model) must make TLC report `CrashDetected` violated, so the liveness property is shown to check something.
- Note in ARCHITECTURE.md: the LB cannot know about a crash instantly, so "never routes to a failed server" is proven as the two invariants above (never dispatch to a DOWN backend outside panic mode; never *succeed* on a dead one). The resume wording should match this, including the panic exception.
- `make tla` runs TLC via `tla2tools.jar` (download in a script, don't commit the jar).
**Accept:** TLC reports no violations; also add a deliberately broken variant (`LoadBalancerBuggy.cfg`, retry disabled) that TLC catches — proves the invariants actually check something. `make tla` reports the wall time of every run and the total.

### M8 — Load testing
`bench/load.sh` using `vegeta` against compose: 1k, 5k, 10k rps for 60 s each.
**Accept:** RESULTS.md has throughput, p50/p99 end-to-end latency, p99 routing decision latency, and error rate per run, plus machine specs.

### M8.5 — Overload resilience and soak test
**Part 1: panic threshold** (fixes the M8 15k cascade, where the CPU-saturated LB's probes timed out, every healthy backend was marked DOWN and the LB answered 503 with no backend routable).
- `health.panic_threshold` as in §4.3, `lb_panic_mode`, `lb_panic_entries_total`, `lb_panic_seconds_total`, a log line on entering and leaving.
- **Zero routable routes in panic too** (over the admitted backends). The M8 cascade was exactly the zero-routable case, so keeping the fast 503 there would keep that outage. Cost: when every backend is really dead, the client gets a 502 after the dial and the retry (up to 2 × `dial_timeout`) instead of an immediate 503. `panic_threshold: 0` keeps the M8 behaviour.
- **Never-UP backends are excluded** (admitted only), so §4.4 holds; the panic fraction is routable / admitted. A re-addressed backend is a new host and loses admission.
- **Load shedding is not part of M8.5** (decided): a max in-flight limit with a fast 503 would keep LB CPU below saturation, but rejects requests panic mode might serve, needs a limit tuned per machine, and would confound the before/after. It is a design note for M9/M10.
- TLA+: the M7 model gains admission (`adm`), a ghost `upSinceAddr`, `Readdress(b)`, the panic-aware selection and the properties above, plus `RoutableAdmitted` and `AdmittedImpliesUp`. New mutations, each caught: `panicabove` (panic one routable backend early → `NeverRouteToDown`), `panicall` (panic over unadmitted backends → `NeverRouteToUnadmitted`), `nopanic` (→ `PanicRoutesToOwner`), `keepadm` (re-addressing keeps admission → `AdmittedImpliesUp`). Every M7 property, mutation and witness still passes. `make tla` also checks the model with panic off.
- Unit tests for the threshold edges (exactly at it, one above, one below, zero routable, cold start) and for admission (static start, re-address reset).
**Accept:**
- `make failover-test` unaffected and asserts no panic entry (1 of 5 down is 80% routable).
- The 15k knee rerun before/after on the same script and pins (`LB_CONFIG=lb.panic-off.yaml` vs `lb.yaml`, 3 reps each, alternated, fresh containers): errors by status code, time in panic, entries, state transitions, LB CPU, reported as measured.

**Part 2: soak test** (decides whether the M8 heap/RSS growth is a leak).
- `bench/soak.sh` (`make soak-test`): 5k rps for 30 min on the pinned setup, fresh containers; `/metrics` every 30 s (goroutines, heap in use, open fds, RSS); heap and goroutine profiles at 60 s and 10 s before the end, diffed.
- Verdict (`bench/soakstat`): slopes over the first and second halves. LEAK if heap in use or goroutines keep growing in the second half; PLATEAU (settling) if nothing grows; INCONCLUSIVE otherwise. A leak is identified from the heap diff, fixed, and the soak rerun before/after.
- The verdict is stated "at 5k rps": a plateau there does not rule out growth at higher concurrency.
**Accept:** RESULTS.md has the before/after table, the soak series and the verdict with its detection limit.

### M9 — AWS deployment (Terraform)
`deploy/terraform`:
- VPC with 2 public subnets (LB) and 2 private subnets (backends) across 2 AZs. To avoid NAT Gateway cost, backends may pull images through VPC endpoints or use public subnets with SGs that only allow traffic from the LB SG — choose one and document it.
- Security groups: LB allows 80/443 from the internet and 22 from my IP only; backends allow 9000 only from LB SG; metrics port only from my IP.
- LB EC2 instance (t3.small) with user-data that installs Docker and runs the LB image with `discovery: ec2`.
- Backend Launch Template + Auto Scaling Group (min 2, max 6), target-tracking on CPU 60%, tagged `lb-pool=main`.
- IAM role for the LB allowing `ec2:DescribeInstances` only.
- Outputs: LB public DNS.
- AWS Budget alarm at $10.
- Design note (from M8.5): no load shedding yet. Revisit a max in-flight limit (fast 503) with the limit sized for the t3.small. Two M8.5 findings make the case (RESULTS.md "15k overload"): with panic on, the saturated LB served instead of refusing but its p99 rose to seconds; and in both arms its container memory peaked at 1.18–1.37 GiB (99–169 MiB at 10k), unbounded because nothing limits in-flight requests. The t3.small has 2 GiB in total, so a similar overload could exhaust it. A limit should bound memory as well as latency.
**Accept:** `make tf-plan` is clean; after I approve `apply`, curl the LB DNS, terminate one backend instance, ASG replaces it, LB picks it up automatically. Document results, then `terraform destroy`.
**Decisions and deviations (M9, user-approved):**
- **Account constraints.** AWS free plan; region **us-east-2 only** (an organization SCP denies the others; the provider's `region` variable is validated to it). Credentials only from the AWS CLI profile `lb-project` (`AWS_PROFILE`, exported by the Makefile). Never create Organizations or Control Tower resources. Terraform is the only write path; `apply`/`destroy` only after asking (`make tf-apply`/`tf-destroy` also require `CONFIRM=yes`).
- **Subnets: no private subnets, no NAT.** Two public subnets (2 AZs) hold both the LB and the backends. Backends have public IPs for outbound only (dnf, GitHub, Docker Hub, Go proxy at boot); their SG allows only :9000 from the LB SG. VPC endpoints were not chosen because they cannot reach GitHub or Docker Hub.
- **Deviation: SSM instead of SSH.** No port 22 anywhere and no key pair. Operator access is SSM Session Manager / Run Command; every instance role has `AmazonSSMManagedInstanceCore` for that. The LB's *application* permission is still only `ec2:DescribeInstances`.
- **Deviation: no 443.** TLS is a non-goal (§6); the LB SG opens 80 to the internet.
- **Metrics port** (9100: `/metrics`, `/debug/backends`, pprof) only from `my_ip_cidr` (a /32 variable). If the operator's IP changes, update the variable; never widen the rule.
- **Images are built at boot.** User-data fetches the public repo at a pinned commit (`git_commit`, which must be pushed) and runs `docker build` for `lb` or `backend`. No registry; the cost is boot time (measured in RESULTS.md). A booting backend is discovered while `/healthz` is still refused, so it stays RECOVERING and unadmitted: it gets no traffic, panic mode included (§4.3, §4.4), and doesn't count toward the panic fraction. A temporary 2 GiB swapfile is used for the build on both roles and removed after it.
- **LB config** is `deploy/aws/lb.yaml` from the same commit (a config test enforces that it equals the compose `lb.yaml` except for EC2 discovery). Added during implementation and accepted by the user: the backends run with `BACKEND_ADMIN=false` (the `/admin/` fault toggles answer 404), because the public LB would otherwise let anyone mark them failing.
- **Sizes.** LB t3.small (option A): load stays below LB CPU saturation, and the LB container has a 1536 MiB memory limit with `--restart unless-stopped`, so an overload OOM restarts the LB instead of starving the host. Load shedding stays a design note. Backends t3.micro. All t3 in `unlimited` credit mode; the credit balance is recorded around any load run. An optional vegeta instance (`enable_loadgen`, m7i-flex.large, same AZ as the LB) exists but is off; the AWS load test is skipped for now.
- **Acceptance scripts** (`bench/aws/`): `spread.sh`, `replace.sh` (terminates one instance, `CONFIRM=yes`) and `rss.sh` (the M8.5 idle-RSS question, laptop-side load labelled as such). Each records `lb_requests_total` before and after, so requests from other clients (internet scanners) are counted separately.


### M10 — Docs and demo
ARCHITECTURE.md with Mermaid diagrams (request flow, health state machine, AWS topology), README with quickstart, a 2-minute demo script.
**Accept:** a fresh clone can follow README to `make up` and run the failover demo.

---

## 6. Non-goals
TLS termination beyond a basic self-signed option, HTTP/2 to backends, WebSockets, L4 load balancing, multi-LB HA.

## 7. Definition of done
All milestones accepted, CI green, RESULTS.md filled with real measured numbers, infra destroyed after the demo.
