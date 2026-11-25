# Architecture

The full write-up (request flow, health state machine, AWS topology, TLA+ framing) comes in M10.

## Consistent hashing and session affinity (M3)

**Ring (`internal/hashring`).** Each backend gets `routing.vnodes` points (default 150). A point is `xxhash(id + "\x00" + decimal(i))`. The points are stored in a sorted `[]uint64`, alongside parallel `owners` and `next` slices. A lookup is a binary search for the first point at or after `xxhash(key)`, wrapping to the start past the largest point. Points depend only on backend IDs, so the same membership always produces the same ring, regardless of config order. If two points have the same hash, the point of the lexicographically smallest ID is kept. `Next(p)` gives the next position clockwise with a different owner in O(1). M4 will use it to skip unhealthy backends and to retry.

**Where the ring lives.** `pool.Snapshot` has a `Ring` field typed as a small interface declared in `pool` (`Lookup`, `Owner`, `Next`, `Len`). That keeps `pool` stdlib-only. `proxy.NewSnapshot` builds the ring together with the per-backend handlers before the snapshot is stored. The request path only reads it. A health-only snapshot swap (M4) reuses the same ring. A membership change (M6) builds a new one.

**Session key (`internal/proxy/session.go`), in priority order:**

1. The `LB_SESSION` cookie.
2. The `X-Session-ID` header. No cookie is set, so the header stays in charge.
3. If `session.set_cookie` (the default): a new random 128-bit `LB_SESSION`. This request is routed by the new value. The value is sent back as `Set-Cookie: LB_SESSION=…; Path=/; HttpOnly; SameSite=Lax` (`; Secure` only when the request arrived over TLS) and is added to the upstream request, so the first request and later ones go to the same backend.
4. Otherwise, the client IP from `RemoteAddr`. `X-Forwarded-For` is never used, because the client controls it.

Cookie scanning, the header lookup, IP extraction and the ring lookup don't allocate. Only issuing a new cookie allocates, once per session.

**Selectors.** `routing.selector: hashring` (default) uses `proxy.HashRing`. `roundrobin` keeps `proxy.RoundRobin`. `Selector.Select` stays a separate call from proxying, so M5 can time it for `lb_routing_decision_seconds`.

**Redistribution.** `go run ./cmd/rebalance-sim` reports, for N = 5/10/20/50, adding one backend and removing each of the N backends in turn (mean and max over the N runs): the share of keys moved, the "unnecessary" moves (keys that moved between two backends that were both unchanged), the theoretical value (1/(N+1) for add, 1/N for remove) and the keys-per-backend spread. Measured numbers live only in `docs/RESULTS.md`.

## Health checking and failover (M4)

**States (`pool.State`, transitions in `internal/health/state.go`).** Each backend is UP, SUSPECT, DOWN or RECOVERING. **UP and SUSPECT are routable. DOWN and RECOVERING are not.** SUSPECT means "unconfirmed", so it keeps serving. That avoids moving sessions on a single blip, and the dial-error retry covers idempotent requests during the confirmation window. The TLA+ model (M7) uses the same states, and its `NeverRouteToDown` invariant says a request is only dispatched to a backend whose view is UP or SUSPECT.

```mermaid
stateDiagram-v2
    [*] --> UP: static backend
    [*] --> RECOVERING: discovered backend (M6)
    UP --> SUSPECT: probe fail / passive fail
    SUSPECT --> UP: probe OK
    SUSPECT --> DOWN: 2nd consecutive probe fail / 3 passive in 5 s
    UP --> DOWN: 3 passive in 5 s
    DOWN --> RECOVERING: probe OK
    RECOVERING --> UP: 3rd consecutive probe OK
    RECOVERING --> DOWN: probe fail
```

| State | Probe OK | Probe fail | Passive fail |
|---|---|---|---|
| UP | UP | SUSPECT (1 fail) | 3 within 5 s → DOWN, else SUSPECT |
| SUSPECT | UP (fail count reset) | 2nd consecutive → DOWN, else SUSPECT | 3 within 5 s → DOWN, else SUSPECT |
| DOWN | RECOVERING (1 OK) | DOWN | ignored |
| RECOVERING | 3rd consecutive OK → UP | DOWN | ignored |

- **Ignored passive events.** Passive failures are ignored in DOWN and RECOVERING. Neither state gets traffic, so such an event comes from a request dispatched before DOWN that finished late. It could arrive up to `response_header_timeout` later.
- **The passive window.** It keeps the last 3 failure times and survives SUSPECT → UP, so 3 failures within 5 s (inclusive) still mean DOWN even when probe successes come in between. Entering DOWN clears every counter.
- **One pure function.** `health.Step(tracker, event, now)` holds the whole table. It does no I/O and reads no clock. A test exercises every (state, event) pair, plus the window edges at 4.9 s, 5.0 s and 5.1 s.

**Active probes.**
- One goroutine per backend sends `GET /healthz` every `health.interval` (500 ms) ±`health.jitter` (10%), with a `health.timeout` of 300 ms.
- The probes use their own `http.Client` and `http.Transport`, separate from the proxy's, with keep-alives off, so every probe exercises the dial path. Only 2xx counts as success.

**Passive failures.** These are reported from the proxy: any error from the upstream round trip (including dial errors) and any 502/503/504 response. A client hanging up is not counted.

**One writer.**
- `health.Checker.Run` is the only goroutine that owns trackers or calls `pool.Store`. Probe results reach it over an unbuffered channel. Probers block on the send, so no result is lost.
- Passive failures come in through `ReportFailure(id)`, a non-blocking send on a 1024-slot channel. If the channel is full, the event is dropped and counted.
- Dropping is safe for three reasons:
  1. Only the writer changes the view, so a dropped event can delay a transition but never cause routing to DOWN.
  2. Probes still drive a dead backend to DOWN.
  3. A full channel means far more than 3 failures are already queued.
- When a state changes, the writer stores `cur.WithHealth(states)`. That is a new snapshot sharing the same `Backends` slice (and so the same per-backend handlers) and the same `Ring` pointer. A change only to counters doesn't swap anything. `/debug/backends` on the metrics listener serves the published states as JSON.

**Selection.**
- `HashRing.Select` starts at the key's point and walks `Ring.Next` (next distinct owner clockwise) until it finds a routable owner. The walk is bounded by `Ring.Len()`, and if `NumRoutable() == 0` it returns 503 immediately.
- A key whose owner is routable never moves.
- A key whose owner is DOWN or RECOVERING goes to the next routable backend clockwise, and goes back when the owner returns to UP.

**Retry (once, dial-phase errors only).**
- `Handler.ServeHTTP` passes the backend's `ReverseProxy` a pooled `attemptWriter`, a ResponseWriter wrapper with `Unwrap()` so `http.ResponseController` still works.
- When the error is a dial error and the request is retryable, the per-backend `ErrorHandler` sets a flag on that wrapper instead of writing a 502.
- `ServeHTTP` then reloads the snapshot and calls `Selector.Retry(snap, key, failedID)`, which returns the next routable backend clockwise other than the failed one. That is the same backend the key moves to once the failed one is DOWN. The second attempt is never retryable.
- No `context.WithValue` is used.

Why nothing was sent:
- `isDialError` matches only `*net.OpError` with `Op == "dial"`: refused, dial timeout (`proxy.dial_timeout`), DNS failure (Docker's DNS stops resolving a killed container) or unreachable. In all of these no connection existed.
- ReverseProxy writes nothing to the client before the upstream round trip returns, so the retry starts from a clean response (headers the LB set beforehand, such as `Set-Cookie`, are kept).
- Retryable means: `retry.enabled`, a method in `retry.methods` (default GET, HEAD, PUT, DELETE, OPTIONS) and `ContentLength == 0`. With no body, ReverseProxy never hands the inbound body to the Transport, so there is nothing to replay. Requests with a body are never retried.
- Errors on an established connection (reset, EOF, response-header timeout) return 502 and are not retried, because the request may have reached the backend.
- Note: below `RoundTrip`, Go's `http.Transport` retries on its own when a *reused* keep-alive connection fails before anything was written, and for bodyless idempotent requests when the server closed the connection before responding. That happens within a single LB attempt.

**Failover test.** `make failover-test` runs `bench/failover.sh` against the compose environment:
- vegeta, pinned and never in go.mod, sends 500 rps over 100 fixed `X-Session-Id` keys.
- After 4 s it runs `docker kill` on one backend and checks that the restart policy did not restart it.
- `bench/failoverstat` computes, from vegeta's per-request results, the time from kill to the send time of the last failed request. It also checks that keys on the killed backend move to exactly one survivor and stay there, and that no other key moves.
- **Detection time.** A watcher polls `/debug/backends` every 10 ms (`POLL_INTERVAL`) from just before the kill. It records the time from the kill to the first response showing the backend DOWN. That is an upper bound: the real transition happened at most one poll interval plus one poll round trip earlier.
- **Negative control.** `RETRY=off make failover-test` runs the same procedure with the LB on `deploy/docker/lb.retry-off.yaml`, selected through the `LB_CONFIG` compose variable. That file is identical to `lb.yaml` except for `retry.enabled: false`, and a config test enforces this. With retry off, failures during failover reach the client, so every run must report failed requests and non-zero downtime. Zero means the measurement is broken. The script also checks the running LB's startup banner for the expected `retry=` value.
- Over 10 runs (backend1..5, twice) it prints median and max downtime and detection time. Measured numbers live only in `docs/RESULTS.md`.

## Metrics (M5)

All collectors live in `internal/metrics` and are served from the LB's own registry (plus the Go and process collectors) at `:9100/metrics`. Tests use a fresh `prometheus.NewRegistry()` each, never the global one.

| Metric | Type / labels | Definition |
|---|---|---|
| `lb_requests_total` | counter `{backend,code}` | **One increment per client request** that reaches `Handler.ServeHTTP`. `code` is the status the LB sent to the client. `backend` is the backend whose attempt produced that response. For a retried request that is the **second** backend; the failed first attempt adds nothing here. Special cases: no routable backend → `{backend="none",code="503"}` (`none` is a reserved backend ID); retry wanted but no second routable backend → `{backend=<first>,code="502"}`; client went away before the response → `code="499"` (nginx convention: nothing was delivered). |
| `lb_routing_decision_seconds` | histogram | Wall time of the initial `Selector.Select` call only. One observation per request, including when Select returns `ErrNoBackends`. Session-key extraction, `pool.Load`, the retry's `Selector.Retry` and everything upstream are excluded. |
| `lb_upstream_duration_seconds` | histogram `{backend}` | **Per attempt**: from the ReverseProxy calling `RoundTrip` on that backend's transport (connection acquisition and dial included) to `RoundTrip` returning (response headers parsed, or an error). Body streaming is excluded. Failed attempts are observed too, so a retried request contributes two observations, one per backend. |
| `lb_backend_up` | gauge `{backend}` | `1` when the published state is routable (UP or SUSPECT), else `0`. It comes from `pool.State.Routable()`, the same single source as routing and the TLA+ `NeverRouteToDown`. |
| `lb_backend_state` | gauge `{backend}` | The numeric `pool.State`: 0=UP, 1=SUSPECT, 2=DOWN, 3=RECOVERING. It separates SUSPECT from UP, which `lb_backend_up` deliberately does not. |
| `lb_backend_state_transitions_total` | counter `{backend,from,to}` | +1 per state change, from `Checker.OnTransition` on the writer goroutine, after the new snapshot is stored. |
| `lb_failovers_total` | counter | Requests whose initial Select skipped the key's ring owner (or, for round robin, the rotation's slot) because it was **not routable**. This is a routing-level event driven by the health view, before any attempt is made. |
| `lb_retries_total` | counter | Second attempts actually **dispatched** after a dial-phase error on the first attempt. This is a request-level event driven by a real failure. A retry that finds no second backend is not counted (it is the `{<first>,502}` case above). One request can count in both counters. |
| `lb_passive_reports_dropped_total` | counter | `Checker.Dropped()`: passive reports dropped because the 1024-slot channel was full. |

**Exactly one `lb_requests_total` increment per request.** There are three recording sites, and they are mutually exclusive:
1. `ModifyResponse`, for a request that got an upstream response. It **always returns nil**. A non-nil return would make ReverseProxy also call `ErrorHandler`, which would count a second time as a 502. `TestModifyResponseNeverErrors` pins this, and every row of `TestMetricDefinitions` asserts `sum(lb_requests_total) == 1` (the "502 passthrough" row would read 2).
2. `ErrorHandler`, when the round trip failed and no retry follows.
3. `Handler.ServeHTTP` itself, for its 503 (no backend) and the 502 when a retry finds no second backend. That 502 is labelled with the first backend, which the `attemptWriter` carries in `last`.

A retry is only possible after a dial error, which never reaches `ModifyResponse`. So the failed attempt and the retry can't both record.

**Timing `Select` and nothing else.**
```go
key := sessionKey(w, r, h.sess.SetCookie)
snap := h.pool.Load()
t0 := time.Now()                               // clock read 1
b, failover, err := h.sel.Select(snap, key)
h.routing.Observe(time.Since(t0).Seconds())    // clock read 2, before the error check
```
`Select` returns a `failover` flag. `walk` and `pick` already know whether they stepped past a non-routable owner, so the flag costs nothing extra.

**Buckets.**
- `lb_routing_decision_seconds`: 1µs, 2.5µs, 5µs, 10µs, 25µs, 50µs, 100µs, 250µs, 500µs, 1ms, 2.5ms, 5ms, +Inf. 1 ms is an exact boundary, so "< 1 ms" can be read off the bucket counts.
- `lb_upstream_duration_seconds`: 100µs, 250µs, 500µs, 1ms, 2.5ms, 5ms, 10ms, 25ms, 50ms, 100ms, 250ms, 500ms, 1s, 2.5s, 5s (the default `response_header_timeout`), +Inf.
- Quantiles are reported as "p99 falls in the ≤ X bucket", with the bucket's range as its resolution. `histogram_quantile` output is shown only as Prometheus' interpolation.

**No new allocations on the request path.**
- Each backend's handles are resolved once in `proxy.NewSnapshot` (`metrics.ForBackend`) and captured by that backend's ReverseProxy closures, like its handler. They are 17 pre-resolved `lb_requests_total` counters (200, 201, 204, 206, 301, 302, 304, 400, 401, 403, 404, 429, 499, 500, 502, 503, 504) and the upstream observer. Recording a known code is a `switch` to an array index plus an atomic add.
- An unexpected code (e.g. 418) takes a slow path, `WithLabelValues(id, strconv.Itoa(code))`. That allocates, but only for codes outside the list. Cardinality is bounded, because net/http only allows codes 100–999.
- The pre-resolved codes appear as zero-valued series, which avoids absent-series gaps in `rate()`.
- `lb_upstream_duration_seconds` comes from a per-backend `timedTransport` wrapping the one shared `http.Transport`, so connection pooling is unchanged.
- `pool` stays free of Prometheus imports.
- `BenchmarkHandler` (full path: session key, Select, ReverseProxy, stub upstream) shows identical allocs/op before and after M5.

**Series cleanup (hook for M6).** `Metrics.ForgetBackend(id)` deletes every series labelled `backend=id`, from requests, upstream, up, state and transitions. M6 contract:
- The checker, as the single writer, calls it for each removed backend after storing the snapshot without it.
- Added backends get their handles from `NewSnapshot` and their gauges set to RECOVERING.
- A request still in flight on the old snapshot may increment a deleted handle. That increment is lost, which is harmless. Only the unexpected-code slow path could re-create a series.

**Grafana.** Skipped in M5 (optional in SPEC.md). A provisioned dashboard needs a datasource, a provisioning directory and a compose service.

**Acceptance run.** `make metrics-test` runs `bench/metrics.sh`:
- vegeta (pinned) sends 1000 rps for 60 s over 100 session keys. `backend3` is killed at 25 s and restarted at 40 s, so the health, failover and retry metrics move.
- The script saves raw Prometheus API responses for two windows:
  - **Steady state**, `[5 s, 24 s]` before the kill.
  - **Full run**, `[0, 60 s]`, plus the exact `histogram_quantile(0.99, sum(rate(lb_routing_decision_seconds_bucket[1m])) by (le))` at load end.
- It also saves the raw `/metrics`.
- `bench/promstat` turns the bucket counts into the bucket verdict and fails unless the p99 bucket's upper bound is < 1 ms.
