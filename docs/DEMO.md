# Demo (about 2 minutes)

A walkthrough to run live or record. Every command is copy-paste, run from the repo root. The output blocks are excerpts from a real run on the author's laptop (2026-11-30). Backend IDs, cookie values, timings and counter values will differ on your machine. The demo's numbers are illustrations, not results; measured results are in [RESULTS.md](RESULTS.md).

## Before you start (not on camera)

```sh
RUNS=1 make failover-test      # warm-up: builds the images, vegeta and the analyzer, so step 2 doesn't compile on camera
make down && make up           # fresh LB, so the step 3 counters show only the demo
```

You need Go 1.25+, Docker with Compose v2, and, for step 4 only, Java 11+. Use two terminals: one for commands, one free for `curl`.

## 1. Sticky sessions (about 25 s)

The test backend echoes its ID and the session key the LB routed by.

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

**Say:** the same key always hashes to the same backend on the ring, and different keys spread out. A browser with no session header gets a cookie instead:

```sh
curl -si -c jar.txt -b jar.txt localhost:8080/ | grep -iE 'set-cookie|^\{'
curl -s  -c jar.txt -b jar.txt localhost:8080/; rm jar.txt
```

```
Set-Cookie: LB_SESSION=216395373ef63b545a3cb5fff71c84aa; Path=/; HttpOnly; SameSite=Lax
{"id":"b3","session_key":"216395373ef63b545a3cb5fff71c84aa"}
{"id":"b3","session_key":"216395373ef63b545a3cb5fff71c84aa"}
```

**Optional, 15 s: watch alice fail over and come back.** Kill alice's backend (here b2; use the ID step 1 printed):

```sh
docker kill lb-backend2-1; sleep 1
curl -s -H 'X-Session-ID: alice' localhost:8080/; curl -s localhost:9100/debug/backends; echo
docker start lb-backend2-1; sleep 4
curl -s -H 'X-Session-ID: alice' localhost:8080/
```

```
{"id":"b4","session_key":"alice"}
[{"id":"b1","state":"UP"},{"id":"b2","state":"DOWN"},{"id":"b3","state":"UP"},{"id":"b4","state":"UP"},{"id":"b5","state":"UP"}]
{"id":"b2","session_key":"alice"}
```

alice moves to the next backend clockwise while b2 is DOWN, and goes back once b2 has passed 3 probes.

## 2. Kill a backend under load, with no failed requests (about 25 s)

```sh
RUNS=1 make failover-test
```

This sends 500 rps for 12 s over 100 session keys, runs `docker kill` on one backend 4 s in, and analyzes every request. The script first runs `docker compose up --wait` (a no-op if the stack is already up) and restarts the killed backend at the end. The lines to point at:

```
==> run 1/1: kill backend1 (b1)
lb_panic_entries_total: 0 before the first kill, 0 after the last run
run  killed  requests  failed   downtime_ms last_fail_done_ms  detection_ms keys_moved  session
1    b1          6000       0         0.000             0.000        70.968         25       OK
PASS
```

**Say:**
- **failed 0.** The requests that hit the dead backend failed to dial, so nothing had been sent, and each was retried once on the next backend clockwise.
- **detection_ms.** The time from `docker kill` until `/debug/backends` showed it DOWN. Passive connection errors mark it DOWN before the probes would.
- **session OK.** The 25 keys that were on b1 each moved to exactly one survivor and stayed there. No other key moved.
- **Panic not entered.** 4 of 5 routable is above the 50% threshold.

The full acceptance run is `make failover-test` (10 kills). `RETRY=off make failover-test` is the negative control: it must report failed requests, which shows the measurement can see them.

## 3. Metrics (about 25 s)

```sh
curl -s localhost:9100/metrics | grep -E '^lb_(retries_total|failovers_total|panic_mode|backend_state_transitions_total\{backend="b1")'
```

```
lb_backend_state_transitions_total{backend="b1",from="DOWN",to="RECOVERING"} 1
lb_backend_state_transitions_total{backend="b1",from="RECOVERING",to="UP"} 1
lb_backend_state_transitions_total{backend="b1",from="SUSPECT",to="DOWN"} 1
lb_backend_state_transitions_total{backend="b1",from="UP",to="SUSPECT"} 1
lb_failovers_total 1000
lb_panic_mode 0
lb_retries_total 4
```

**Say:**
- b1 went around the whole state machine: UP → SUSPECT → DOWN → RECOVERING → UP.
- `lb_retries_total` counts second attempts dispatched after a dial error on the first.
- `lb_failovers_total` counts requests routed past a non-routable ring owner.
- Prometheus at <http://localhost:9090> scrapes the same endpoint. Try `rate(lb_requests_total[1m])` or `histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[1m])) by (le))`. That second query times only ring lookup and selection, and it is Prometheus' interpolation inside a bucket.

## 4. Optional: TLA+ catches the retry-off bug (about 20 s, needs Java 11+)

```sh
make tla-demo
```

This runs TLC on `tla/LoadBalancerBuggy.cfg` only (retry disabled; about a second after the one-time jar download) and prints the counterexample:

```
== LoadBalancerBuggy.cfg (retry off)
   OK: RetryCoversDialFailure violated by a first-attempt dial error -> 502. distinct states 849, depth 3, TLC 00s, wall 0m01s
== TLC's counterexample (tla/states/log/buggy.log)
Error: Action property RetryCoversDialFailure is violated.
State 1: <Initial predicate>
/\ alive = (b1 :> FALSE @@ b2 :> FALSE @@ b3 :> FALSE)
/\ view = (b1 :> "UP" @@ b2 :> "UP" @@ b3 :> "UP")
State 2: <Route line 260, col 5 to line 268, col 64 of module LoadBalancer>
/\ inflight = <<[s |-> s1, b |-> b1, att |-> 1, rt |-> TRUE, ph |-> "dial"]>>
State 3: <Dial line 275, col 5 to line 284, col 64 of module LoadBalancer>
/\ rsp = "502"
make tla-demo: retry off is caught by TLC (RetryCoversDialFailure)
```

(The output above is trimmed to the variables that matter.)

**Say:**
- In the first state every backend is dead (`alive` FALSE), but the LB's view still says UP. No LB can see a crash instantly.
- A retryable request is routed to b1, the dial fails, and with retry off the client gets a 502 even though the view had other routable backends. That is the property retry exists for, and TLC finds the violation in 3 states.
- With retry on, `make tla` checks this property and the safety invariants over 20.8M states with no violation (on the model, 3 backends × 3 sessions; see [RESULTS.md](RESULTS.md#tla-make-tla)).

## Afterwards

```sh
make down
```
