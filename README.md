# load_balancer

An HTTP layer-7 load balancer in Go. It pins sessions to backends with a consistent hash ring. It detects dead backends with active probes and passive error counting, retries requests that never reached a backend, and falls back to Envoy-style panic routing when most of the pool looks unhealthy at once. Backends are discovered from a hot-reloaded YAML file or from EC2 tags. Prometheus metrics are exported on `:9100`. The routing and health logic is model-checked with TLA+ (TLC). The whole stack runs in Docker Compose and was deployed on AWS with Terraform, as an LB instance in front of an auto-scaling backend group.

Built milestone by milestone from [SPEC.md](SPEC.md). The design is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), every measured number is in [docs/RESULTS.md](docs/RESULTS.md), and a 2-minute walkthrough is in [docs/DEMO.md](docs/DEMO.md).

## Headline results

Every number below comes from [docs/RESULTS.md](docs/RESULTS.md), with the command, commit, machine and date there. Unless a row says AWS, it was measured on one Apple M1 Pro laptop under Docker Desktop, with the load generator, the LB and the backends sharing the machine.

| Result | Caveats | Details |
|---|---|---|
| **0 failed requests across 10 backend kills** (`docker kill`) at 500 rps, retry on. Negative control with retry off: 3–5 failed requests per kill and at most 112 ms of client-visible errors. The dead backend was marked DOWN within 125 ms of `docker kill` (upper bound). | Laptop, 5 backends, GETs only (idempotent, no body, so retryable). The measured downtime was 0; requests with a body are never retried and would see the control's failures. | [M4](docs/RESULTS.md#m4-failover) |
| **Sustained 10,000 rps with 0 errors** through the LB on 3 vCPUs, 5 backends. The LB added about 0.10–0.18 ms at p50 over 1k–10k rps. End-to-end p99 was 0.735 ms at 1k and 0.910 ms at 5k. At 10k the median p99 was 10.6 ms (6.1–26.7 ms over 3 reps), and the cause of that tail was not established. Routing decision p99 ≤ 2.5 µs (histogram bucket). At 15,000 rps it failed: the LB was CPU-saturated, marked healthy backends DOWN and answered 503. | Docker VM vCPUs on a laptop, scheduled by macOS across P- and E-cores, not dedicated cores. Keep-alive connections on both hops, so per-connection setup cost is not measured. The routing figure covers ring lookup and selection only, not end-to-end latency. | [M8](docs/RESULTS.md#how-to-quote-m8) |
| **Panic mode fixed the 15k cascade.** Under a 15k rps overload that saturated the LB's 3 vCPUs, errors fell from a median 19.5% (all 503, every healthy backend marked DOWN) to 0.1% (0–1.1% over 3 runs). The cost was a higher p99 (median 3.8 s vs 1.1 s). The LB stayed CPU-saturated and used up to 1.37 GiB. | n = 3 per arm, laptop, keep-alive. The arms did not get the same load: with panic on, the generator achieved a median 12.8k rps vs 14.7k. No load shedding (see Limitations). | [M8.5](docs/RESULTS.md#15k-overload-panic-off-vs-on) |
| **Model-checked (TLC) on 3 backends × 3 sessions.** Outside panic mode the LB only dispatches to a backend whose view is UP or SUSPECT, and in panic mode only to an admitted backend (`NeverRouteToDown`, `NeverRouteToUnadmitted`). No request succeeds on a dead backend or on a crash-severed connection (`NeverCompleteOnDead`). No violation in 20,807,680 distinct states. Retry-off and all 8 mutations were each caught. | A guarantee about the model, not proven for the Go code. The model-to-code mapping is argued in ARCHITECTURE.md, not checked mechanically. One request slot. Liveness runs on smaller models, with a soundness argument. The LB can't see a crash instantly, which is why "never routes to a failed server" is stated as two invariants. | [M8.5 TLA+](docs/RESULTS.md#tla-make-tla) |
| **Self-healing on AWS.** When a backend instance was terminated, the LB stopped routing to it within about 2 s and dropped it from membership within 5 s. The ASG launched a replacement about 112 s later, and the replacement was serving 240 s after the terminate. 0 of 365 client requests failed, and panic mode was not entered. | One run. Laptop, LB and AWS clocks are NTP-synced but their skew was not measured. The 240 s is not LB failover time: about 112 s of it is the ASG's own detection and about 2 min is the backend's build at boot. | [M9](docs/RESULTS.md#how-to-quote-m9) |

**[Full results](docs/RESULTS.md):** hash-ring redistribution (≤ 2.4037% of keys moved when any one of 50 backends was removed), hot reload, the routing-decision histogram, a 30-minute soak test at 5k rps, AWS boot timings, and every raw output.

## Quickstart

**Prerequisites**
- Go 1.25+ (`make failover-test` builds the pinned vegeta load generator with `go install` into a temp directory)
- Docker with Compose v2 (`docker compose version`), `make`, `curl`
- Ports 8080, 9090 and 9100 free on the host
- Optional: Java 11+ for the TLA+ checks (`make tla-demo`, `make tla`). The pinned `tla2tools.jar` is downloaded and SHA-256-checked on first use.
- Optional, M9 only: Terraform ≥ 1.14 and an AWS account. See `deploy/terraform/terraform.tfvars.example` and the M9 section of [SPEC.md](SPEC.md). `make tf-plan` is read-only, and `make tf-apply` creates billable resources (it requires `CONFIRM=yes`).

**Run it**

```sh
git clone https://github.com/zhengyicoding/load_balancer.git
cd load_balancer
make up      # builds the images, starts the LB (:8080), 5 backends and Prometheus (:9090); waits until healthy
```

The first `make up` builds two Go images and takes a few minutes.

**See routing.** Each backend echoes its ID and the session key it was routed by. The same key always lands on the same backend, and different keys spread over the ring:

```sh
for i in 1 2 3; do curl -s -H 'X-Session-ID: alice' localhost:8080/; done
for u in bob carol dave; do curl -s -H "X-Session-ID: $u" localhost:8080/; done
```

```
{"id":"b2","session_key":"alice"}
{"id":"b2","session_key":"alice"}
{"id":"b2","session_key":"alice"}
{"id":"b2","session_key":"bob"}
{"id":"b3","session_key":"carol"}
{"id":"b1","session_key":"dave"}
```

Without a session header, the LB issues an `LB_SESSION` cookie, and a client that sends it back stays on one backend:

```sh
curl -s -c jar.txt -b jar.txt localhost:8080/; curl -s -c jar.txt -b jar.txt localhost:8080/; rm jar.txt
curl -s localhost:9100/debug/backends      # the LB's health view of each backend
```

**Kill backends under load.** This runs 10 rounds of 500 rps for 12 s each, with one `docker kill` per round. It reports failed requests, downtime and detection time, and checks that sessions on the killed backend move to one survivor. It takes a few minutes and prints `PASS` at the end:

```sh
make failover-test
RETRY=off make failover-test   # optional negative control: retry disabled, must report failures
```

**Stop it**

```sh
make down
```

Other targets: `make test` (`go test -race ./...`), `make lint`, `make tla-demo` (TLC catches the retry-off bug in about a second), `make tla` (the full model-checking suite, about 36 min), `make metrics-test`, `make discovery-test`, `make load-test`, `make soak-test`. Each one is described in [docs/RESULTS.md](docs/RESULTS.md) next to its numbers.

## Design decisions

- **Consistent hash ring** (xxhash, 150 virtual nodes per backend, sorted slice + binary search). It gives session affinity, and a membership change moves only about 1/N of keys, all to or from the changed backend.
- **Session key: cookie → `X-Session-ID` → new cookie.** It never comes from `X-Forwarded-For`, because the client controls that header. Client IP is used only if cookies are turned off.
- **Immutable snapshots behind an `atomic.Pointer`.** The request path takes no locks. Health and discovery build a new snapshot and swap it in.
- **One writer.** `health.Checker` is the only goroutine that stores snapshots: probes, passive reports and discovery all go through it. A membership change can't race a health transition.
- **UP and SUSPECT are both routable.** A single failed probe doesn't move sessions. The retry covers requests during the confirmation window.
- **Passive failures alongside probes.** 3 connection errors or 502/503/504 within 5 s mark a backend DOWN without waiting for probes, which is why detection takes tens of ms instead of being bound by the probe interval.
- **Retry once, on dial errors only, only for idempotent bodyless requests.** A dial error means nothing was sent, so replaying is safe. A reset after the request was written is a 502, because the backend may have acted on it.
- **Panic threshold over admitted backends.** When fewer than 50% of the *admitted* backends (those UP at least once since they were added) are routable, the LB routes over all of them and ignores health, because at that point the health view is more likely wrong than the pool (the M8 overload cascade). Never-UP backends are excluded, so a cold start or a booting instance never gets traffic.
- **Discovered backends start RECOVERING** and need 3 good probes before they get traffic.
- **The static config is reloaded by SHA-256 of its content**, not mtime. An invalid file keeps the last good list.
- **TLA+ states the safety claim as two invariants** (never dispatch to DOWN outside panic mode; never succeed on a dead backend), because no LB can know about a crash instantly.
- **AWS:** public subnets with a security group that admits only the LB, so there's no NAT Gateway cost. SSM instead of SSH (no port 22, no key pair). The metrics port is open to one /32.

## Limitations and future work

- **No load shedding.** Nothing limits in-flight requests. Past CPU saturation, panic mode keeps serving but p99 reaches seconds, and LB container memory peaked at 1.18–1.37 GiB at 15k rps. On a 2 GiB t3.small that is a risk of running out of memory. A max-in-flight limit with a fast 503, sized for memory as well as latency, is the next step.
- **The LB image is built at boot.** On the t3.small, compiling `cmd/lb` (it links the AWS SDK) took 19 min 35 s, swapping heavily, so replacing the LB instance takes about 22 min. The binary or image should be built off the instance (registry or release artifact).
- **The 10k rps p99 tail is unexplained.** Stop-the-world GC pauses were ruled out as the main cause, and GC tuning and process age are implicated (n = 1 diagnostics). Measuring on Linux/EC2 is the next step.
- **Idle RSS growth is an open question.** After a 15k overload in Docker Desktop, the idle LB's RSS grew while Go reported memory released. A 100 rps run on EC2 showed no growth, but it didn't recreate those conditions, so the question is still open.
- **No hot-key protection.** One very busy session key stays on one backend. Consistent hashing with bounded loads would cap per-backend load at the cost of some affinity.
- **A single LB, no HA** (multi-LB HA is a non-goal in SPEC.md). Also no TLS termination and no HTTP/2 to backends.
- **Laptop-scale numbers.** Every latency and throughput figure is from Docker Desktop on one machine with keep-alive connections. There was no load test on AWS.

## Repository layout

```
cmd/lb, cmd/backend, cmd/rebalance-sim   LB binary, test backend, redistribution simulator
internal/{config,hashring,pool,health,proxy,discovery,metrics}
tla/                                      TLA+ model, TLC configs, tlc.sh
deploy/docker/, deploy/terraform/, deploy/aws/
bench/                                    failover, metrics, discovery, load, soak and AWS scripts + analyzers
docs/ARCHITECTURE.md, docs/RESULTS.md, docs/DEMO.md
```

License: [MIT](LICENSE).
