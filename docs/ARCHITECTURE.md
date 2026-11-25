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
