# Architecture

How the load balancer is built, milestone by milestone. The three overview diagrams are [request flow](#request-flow) (below), [health state machine and panic mode](#health-checking-and-failover-m4) (M4, M8.5) and [AWS topology](#aws-deployment-m9) (M9). The "never routes to a failed server" framing is in [TLA+ model (M7)](#tla-model-m7). Measured numbers live only in [RESULTS.md](RESULTS.md).

## Request flow

```
client ──► LB (:8080) ──► hash ring lookup ──► backend_i (:9000)
              ├── health checker (active probes + passive errors)
              ├── discovery (static YAML hot-reload / EC2 tags)
              └── /metrics, /debug/backends (:9100) ──► Prometheus
```

The request path reads one immutable `pool.Snapshot` (backends, per-backend handlers, ring, health, panic flag) through an `atomic.Pointer` and takes no locks. Only `health.Checker` builds and stores snapshots.

```mermaid
flowchart TD
    C([client request]) --> K["sessionKey: LB_SESSION cookie, else X-Session-ID,<br/>else new LB_SESSION cookie (client IP if set_cookie: false)"]
    K --> L["snap := pool.Load()"]
    L --> S{"Selector.Select(snap, key)<br/>timed by lb_routing_decision_seconds"}
    S -- "nothing selectable" --> E503["503 no backend available"]
    S -- "ring owner, or next selectable owner clockwise" --> A1["attempt 1: that backend's ReverseProxy<br/>(one shared http.Transport)"]
    A1 -- "response" --> OK["ModifyResponse: response to the client<br/>(a 502/503/504 also counts as a passive failure)"]
    A1 -- "error on an established connection<br/>(reset, EOF, header timeout)" --> E502a["502, passive failure, never retried"]
    A1 -- "dial error<br/>(refused, dial timeout, DNS)" --> R{"retryable? retry.enabled,<br/>method in retry.methods,<br/>ContentLength == 0"}
    R -- "no" --> E502b["502, passive failure"]
    R -- "yes (passive failure reported)" --> RL["snap = pool.Load() again<br/>Selector.Retry(snap, key, failed)"]
    RL -- "next routable owner clockwise, not the failed one<br/>(panic with none routable: next admitted)" --> A2["attempt 2, never retried"]
    RL -- "none" --> E502c["502"]
    A2 --> OUT["response, or 502 on error"]
    OK -.-> HC
    E502a -.-> HC
    E502b -.-> HC
    RL -.-> HC
    HC["health.Checker (single writer):<br/>probes, passive reports, discovery"] -- "Store(new snapshot)" --> P[("pool snapshot<br/>atomic.Pointer")]
    P -.-> L
```

- **Selectable** is decided per snapshot: routable (UP or SUSPECT), or in panic mode every admitted backend ([Panic mode (M8.5)](#panic-mode-m85)).
- **Passive failures** go to the checker through a non-blocking send (`ReportFailure`), so a slow checker never blocks a request. A client that hangs up is not a failure (`499`).
- `lb_requests_total` is recorded exactly once per request, at the step that wrote the response ([Metrics (M5)](#metrics-m5)).
- The retry is driven by the `attemptWriter` the handler passes to the ReverseProxy, not by a context value ([Retry](#health-checking-and-failover-m4)).

## Consistent hashing and session affinity (M3)

**Ring (`internal/hashring`).** Each backend gets `routing.vnodes` points (default 150). A point is `xxhash(id + "\x00" + decimal(i))`. The points are stored in a sorted `[]uint64`, alongside parallel `owners` and `next` slices. A lookup is a binary search for the first point at or after `xxhash(key)`, wrapping to the start past the largest point. Points depend only on backend IDs, so the same membership always produces the same ring, regardless of config order. If two points have the same hash, the point of the lexicographically smallest ID is kept. `Next(p)` gives the next position clockwise with a different owner in O(1). Selection uses it to skip unusable backends, and retry uses it to find the next backend (M4).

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

**States (`pool.State`, transitions in `internal/health/state.go`).** Each backend is UP, SUSPECT, DOWN or RECOVERING. **UP and SUSPECT are routable. DOWN and RECOVERING are not.** SUSPECT means "unconfirmed", so it keeps serving. That avoids moving sessions on a single blip, and the dial-error retry covers idempotent requests during the confirmation window. The TLA+ model (M7) uses the same states, and its `NeverRouteToDown` invariant says a request is only dispatched to a backend whose view is UP or SUSPECT, **outside panic mode** (M8.5: in panic, only to an admitted backend).

The diagram is `health.Step`, edge for edge, plus admission (M8.5). A backend's tracker starts in UP (static backends) or RECOVERING (added by discovery, or the same ID with a new address, which gets a new tracker). **Admitted** is set the first time the tracker reaches UP and kept through DOWN, so a static backend starts admitted and a discovered one is admitted on its first UP.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> UP: static backend, admitted
    [*] --> RECOVERING: added or re-addressed, not admitted
    UP --> SUSPECT: probe fail, or passive fail
    SUSPECT --> UP: probe OK
    SUSPECT --> DOWN: 2nd consecutive probe fail, or 3rd passive fail within 5 s
    UP --> DOWN: 3rd passive fail within 5 s
    DOWN --> RECOVERING: probe OK
    RECOVERING --> UP: 3rd consecutive probe OK, sets admitted
    RECOVERING --> DOWN: probe fail
    note right of UP
        routable: UP and SUSPECT
        not routable: DOWN and RECOVERING
        passive fails are ignored in DOWN and RECOVERING
        entering DOWN clears every counter, keeps admitted
    end note
```

**Panic mode on top of the states (M8.5).** Panic is a property of the whole snapshot, not a per-backend state. The checker computes it every time it publishes health (`Snapshot.WithHealthAdmitted`, `pool.PanicMode`), and the request path only reads the result:

```mermaid
flowchart LR
    H["checker publishes states + admitted flags"] --> Q{"admitted > 0 and<br/>routable × 10000 < threshold_bp × admitted?"}
    Q -- "no" --> N["normal: selectable = routable (UP, SUSPECT)"]
    Q -- "yes" --> PM["panic: selectable = every admitted backend, any state<br/>retry: next routable, else next admitted"]
    N -- "none routable (e.g. cold start, nothing admitted)" --> E["fast 503"]
    PM -. "log line + lb_panic_mode, on each edge" .-> M["metrics"]
```

Exactly at the threshold is not panic (default 0.5, so 1 of 2 routable is normal). Zero routable with at least one admitted backend is panic. A backend that has never been UP is never selected, panic included. Details are in [Panic mode (M8.5)](#panic-mode-m85).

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
- When a state changes, the writer stores `cur.WithHealthAdmitted(states, admitted)` (M8.5; M4 had `WithHealth`). That is a new snapshot sharing the same `Backends` slice (and so the same per-backend handlers) and the same `Ring` pointer. A change only to counters doesn't swap anything. `/debug/backends` on the metrics listener serves the published states as JSON.

**Selection.**
- `HashRing.Select` starts at the key's point and walks `Ring.Next` (next distinct owner clockwise) until it finds a *selectable* owner: routable, or in panic mode (M8.5, below) any admitted backend. The walk is bounded by `Ring.Len()`, and if `NumSelectable() == 0` it returns 503 immediately.
- A key whose owner is routable never moves.
- A key whose owner is DOWN or RECOVERING goes to the next routable backend clockwise, and goes back when the owner returns to UP.

**Retry (once, dial-phase errors only).**
- `Handler.ServeHTTP` passes the backend's `ReverseProxy` a pooled `attemptWriter`, a ResponseWriter wrapper with `Unwrap()` so `http.ResponseController` still works.
- When the error is a dial error and the request is retryable, the per-backend `ErrorHandler` sets a flag on that wrapper instead of writing a 502.
- `ServeHTTP` then reloads the snapshot and calls `Selector.Retry(snap, key, failedID)`, which returns the next routable backend clockwise other than the failed one. That is the same backend the key moves to once the failed one is DOWN. In panic mode with no other routable backend, it falls back to the next admitted one (M8.5). The second attempt is never retryable.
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
- **Negative control.** `RETRY=off make failover-test` runs the same procedure with the LB on `deploy/docker/lb/lb.retry-off.yaml`, selected through the `LB_CONFIG` compose variable. That file is identical to `lb.yaml` except for `retry.enabled: false`, and a config test enforces this. With retry off, failures during failover reach the client, so every run must report failed requests and non-zero downtime. Zero means the measurement is broken. The script also checks the running LB's startup banner for the expected `retry=` value.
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
| `lb_panic_mode` | gauge | (M8.5) `1` while the published snapshot is in panic mode, else `0`. Set by `Checker.OnPanic` after the store. |
| `lb_panic_entries_total` | counter | (M8.5) Times the LB entered panic mode. |
| `lb_panic_seconds_total` | counter | (M8.5) Time in panic mode: closed episodes plus the open one up to the scrape (a `CounterFunc`), so a `/metrics` diff gives the exact time in panic over a window, which a 5 s scrape of the flapping gauge can't. |
| `lb_failovers_total` | counter | Requests whose initial Select skipped the key's ring owner (or, for round robin, the rotation's slot) because it was **not routable**. This is a routing-level event driven by the health view, before any attempt is made. |
| `lb_retries_total` | counter | Second attempts actually **dispatched** after a dial-phase error on the first attempt. This is a request-level event driven by a real failure. A retry that finds no second backend is not counted (it is the `{<first>,502}` case above). One request can count in both counters. |
| `lb_passive_reports_dropped_total` | counter | `Checker.Dropped()`: passive reports dropped because the 1024-slot channel was full. |
| `lb_discovery_errors_total` | counter `{provider,reason}` | (M6) Rejected discovery polls; the last good membership stays in effect. `reason`: `read` (static file unreadable, e.g. missing), `parse` (static YAML decode or validation error), `api` (EC2 call failed, timed out, or returned an unusable list), `empty` (EC2 call succeeded but matched no usable instance), `build` (the checker could not build the snapshot). Counted on every rejected poll, so a file left broken keeps counting every 2 s. |
| `lb_discovery_last_ok` | gauge `{provider}` | (M6) `1` if the latest poll gave a usable list, else `0`. |
| `lb_discovery_last_success_timestamp_seconds` | gauge `{provider}` | (M6) Unix time of the latest usable poll. `time() - this` is the age of the membership. |
| `lb_discovery_membership_changes_total` | counter | (M6) Membership changes the checker applied (each one a new ring). A poll with an unchanged list adds nothing. |
| `lb_discovery_backends` | gauge | (M6) Backends in the current membership, in any health state. |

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

## Discovery (M6)

**Providers produce lists; the checker writes snapshots.** `internal/discovery` has two providers. Both only produce a *desired membership*, a `[]config.Backend`, and hand it to a `discovery.Sink`. In the LB the sink is `health.Checker.SetMembership`, a blocking send on a channel that the checker's `Run` loop selects on together with probe results and passive reports. The checker is still the only goroutine that calls `pool.Store`, so a membership change can never race a health transition.

```mermaid
flowchart LR
    S[static: lb.yaml every 2 s] -- "[]config.Backend" --> C
    E[ec2: DescribeInstances every 10 s] -- "[]config.Backend" --> C
    C[health.Checker.Run<br/>single writer] -- Build = proxy.NewSnapshot --> N[new ring + handlers]
    C -- "WithHealthAdmitted(h, adm), then Store" --> P[(pool snapshot)]
    C -- after Store --> M[metrics: ForgetBackend / SetState]
    C -- start / stop --> PR[per-backend probers]
```

**Applying a membership (`Checker.applyMembership`).**
1. `discovery.Diff(current, desired)` compares by ID and ignores order. It returns added, removed and changed (same ID, different addr). If all three are empty, nothing happens. No build and no store, so the snapshot pointer is unchanged.
2. `Build(desired)` (`proxy.NewSnapshot`) makes the new ring and per-backend handlers. If it fails, the current snapshot stays, the error is logged and counted (`reason="build"`).
3. Health is set **before** the store. Unchanged backends keep their whole tracker (state, probe counters, passive window), so a SUSPECT backend with one failed probe still goes DOWN on the next failure. Added backends start RECOVERING. `NewSnapshot`'s all-UP health is never published, so a new backend is never routable before it passes 3 probes.
4. One `Store(built.WithHealthAdmitted(h, adm))`.
5. Probers: removed and changed backends' probers are cancelled. Added and changed backends get a new prober with a new generation number, and **its first probe runs immediately** instead of after a jittered interval. Probe results carry the generation, and the writer drops results from an old generation, so an in-flight probe of an old address can never count toward the new one.
6. After the store: `OnRemove` → `metrics.ForgetBackend` for removed IDs (the M5 contract), `OnAdd` → `SetState(RECOVERING)` for added and changed IDs, `OnMembership` → the change counter and backend gauge.

**Ring reuse.** Health-only swaps (`Checker.publish`) use `WithHealthAdmitted`, which keeps the same `Backends` slice and `Ring` pointer. Only `applyMembership` builds a ring. Tests check both.

**Same ID, new address: a new backend for health, the same series for metrics.** The old health belief describes a different host, so carrying UP over could route traffic to an address nobody has probed. The backend therefore restarts as RECOVERING with a new prober, like an add. Its metric series are **not** forgotten: `ForBackend(id)` returns handles to the same series, and the new handler already holds them. Calling `ForgetBackend` after the store would delete exactly the series the new handler writes to, and its counts would stop being exported. Only the state gauges are reset. No transition is counted, because UP → RECOVERING is not an edge of the state machine.

**Removed backends and in-flight requests.** A request already dispatched holds the old snapshot's `Backend.Handler`, which still proxies to the removed address, so it completes normally (`TestRemovedBackendFinishesInFlight`). Its passive reports name an ID the checker no longer knows, and they are ignored. Its metric increments hit deleted handles and are lost, which is harmless. Idle keep-alive connections to the removed host close through the transport's `IdleConnTimeout` (90 s). `CloseIdleConnections` is not called, because it would drop the pools to every host.

**Static provider.** `discovery.Static` re-reads the file the LB started with every `discovery.interval` (default 2 s).
- **Content hash, not mtime.** Each poll reads the whole file and takes its SHA-256. A change is a different hash. mtime is not used: it can have one-second granularity, copy tools can preserve it, and a replacement file can carry an older one. The file is a few hundred bytes, so reading it every 2 s costs nothing.
- **Invalid file keeps the last good membership.** A read error (including a missing file mid-rename) counts `reason="read"`. A YAML or validation error (`config.Parse`: unknown fields, duplicate IDs, an empty backends list, ...) counts `reason="parse"`. Both set `lb_discovery_last_ok` to 0 and send nothing. **A failed read is never treated as zero backends**, and validation rejects an empty list anyway. Errors are logged once per distinct error, not every poll.
- **Only backends hot-reload.** If any other top-level field differs from the startup config (`Config.RestartFields`), the provider logs `<fields> changed; only backends hot-reload, restart the LB to apply the rest` and applies the backends alone. The ring's vnodes, health thresholds and retry settings stay at their startup values.

**Why compose mounts the config directory, not the file.** A single-file bind mount (`./lb.yaml:/etc/lb/lb.yaml`) binds the file's *inode* at container start. Editors (vim, VS Code), `sed -i` and every atomic writer save by writing a temp file and `rename`-ing it over the old name, which creates a new inode. The container keeps the old inode, so the LB would read stale content forever, and hot reload would silently do nothing. A directory mount (`${LB_CONFIG_DIR:-./lb}:/etc/lb:ro`) binds the directory instead, so every `open` resolves the name again and sees the new file. The tracked configs therefore live in `deploy/docker/lb/`. `LB_CONFIG` picks the file in that directory, and `bench/discovery.sh` points `LB_CONFIG_DIR` at a scratch copy so tracked files are never edited.

**EC2 provider.** `discovery.EC2` calls `DescribeInstances` every 10 s, through a one-method interface (`DescribeInstancesAPI`; `*ec2.Client` satisfies it, tests use a mock).
- Filters: `tag:lb-pool=<pool>` and `instance-state-name=running`, with the state re-checked on the client. All pages are read through the SDK paginator. Backend ID = instance ID, addr = private IP + `discovery.ec2.port`. Instances without a private IP are skipped and logged. The list is sorted by ID.
- A sweep has a deadline (`discovery.ec2.timeout`, default 5 s, must be less than the interval). **An API error or timeout keeps the last good membership** (`reason="api"`, logged as a warning).
- **A successful but empty result also keeps the last good membership** (`reason="empty"`, logged as a warning on every occurrence). With an ASG minimum above zero, an empty answer is almost always a wrong tag, region or IAM policy, or API eventual consistency, and applying it would drop every healthy backend at once. If the instances really are all gone, the health checker marks the stale backends DOWN within about a second, and the LB answers 503 either way.
- At startup there is no last good membership. The LB starts with an empty snapshot (nil ring, every request gets the LB's own 503) until the first non-empty sweep. Then every instance enters as RECOVERING and serves after 3 good probes.
- Config: `discovery: {provider: ec2, interval: 10s, ec2: {region, pool, port, timeout}}`. `backends` must be empty with ec2.
- Modules: `aws-sdk-go-v2`, `/config`, `/service/ec2`, their `aws-sdk-go-v2/*` internals, and `github.com/aws/smithy-go` (AWS-owned, required by the SDK). Nothing else.

**Acceptance run.** `make discovery-test` runs `bench/discovery.sh`. `backend6` (`b6`) runs in compose but is not in `lb/lb.yaml`. Under 500 rps over 1000 session keys, each run replaces the config by rename: add b6 at 5 s, remove it at 17 s, write a truncated (unparseable) file at 24 s, then restore. `bench/discoverystat` measures, on one host clock:
- **(a)** write → b6 listed in `/debug/backends` (in the ring, RECOVERING). **This is the number behind "added to the ring within 3 s".** Bound: one 2 s poll plus build time plus one 10 ms status poll.
- **(a′)** write → b6 UP, and **(b)** write → the first request b6 answered (vegeta send time). (b) adds the 3 probes RECOVERING needs (the first immediate, then two at 500 ms ± 10%) on top of (a). It is reported separately and is not the 3 s claim.
- Removal: write → b6 gone, and write → the last request b6 answered.
- Failed requests per phase (all must be 0). Keys moved on the add (expected ≈ 1/(N+1)), all to b6, with 0 "unnecessary" moves between old backends. Every key back on its original owner after the removal.
- The invalid write and the restore: `/debug/backends` unchanged for the hold period, and `lb_discovery_errors_total{reason="parse"}` increased.

Measured numbers live only in `docs/RESULTS.md`.

## TLA+ model (M7)

`tla/LoadBalancer.tla` models the routing, health and retry logic. `tla/MCLoadBalancer.tla` sets up the TLC models: safety, mutations and witnesses run on **3 backends × 3 sessions**, and liveness on smaller models: `CrashDetected` on **1 backend with no requests**, `RequestsAnswered` on **2 backends × 1 session** (see "Why liveness runs on small models" below). `make tla` (`tla/tlc.sh`) downloads a pinned, SHA-256-checked `tla2tools.jar` to `bin/` (gitignored, never committed) and runs every check below. Any unexpected outcome fails the target.

**What "never routes to a failed server" means.** The LB cannot know about a crash instantly. Between a `docker kill` and the second failed probe, the backend is dead but its view is UP or SUSPECT, and requests are still dispatched to it. (Witness `W1_DeadButSuspectState` shows TLC reaching that state.) So the claim is proven as two invariants, and docs and resume text must use this framing:
- **`NeverRouteToDown`**: a request is only dispatched (by `Select` or `Retry`) to a backend whose view is UP or SUSPECT, from the snapshot it read, **unless panic mode (M8.5) held in that snapshot**, and then only to an admitted backend. Panic mode deliberately routes to DOWN backends, so the claim always carries this exception.
- **`NeverCompleteOnDead`**: no request completes successfully on a dead backend, or on a connection a crash severed, even if the backend has restarted since. It fails instead, and a dial failure is retried.

**Actions and the Go code they model.**

| Action | Go |
|---|---|
| `Crash(b)` / `Recover(b)` | `docker kill` / restart. A crash severs every request already sent to `b` (phase `broken`). |
| `ProbeSample(b)` | `probeLoop` got a 2xx. The result is delivered later and may be stale (`W2_StaleProbeOK`). At most one outstanding per backend (one prober, unbuffered channel). |
| `Probe(b)` | `Checker.handleProbe` → `health.Step(ProbeOK \| ProbeFail)` → `publish` (`Snapshot.WithHealthAdmitted`). Reaching UP sets `adm` (`Tracker.Admitted`); nothing else clears it. A failed probe can arrive at any time, also from a live backend (timeout, non-2xx). |
| `PassiveFail(b)` | `Checker.ReportFailure` → `Step(PassiveFail)`. Enabled at any time for any backend: late, dropped and 5xx-from-live reports are all covered. |
| `Expire(b)` | The oldest passive failure ages out of the 5 s window. |
| `Readdress(b)` | (M8.5) `Checker.applyMembership` for same ID + new addr: new tracker (RECOVERING, counters cleared, `adm` and the ghost `upSinceAddr` FALSE), new prober generation (`probeOK` cleared), the new host up or not. |
| `Route(s, i)` | `Handler.ServeHTTP`: `pool.Load` + `HashRing.Select`. Selectable = `SelSet(view, adm)`: routable, or every admitted backend when `Panic(view, adm)` (`pool.PanicMode`, `Snapshot.Selectable`). `rt` = method in `retry.methods` and `ContentLength == 0`. |
| `Dial(i)` | Transport dial. Dead backend → `isDialError`; `ErrorHandler` sets `aw.retry` if the attempt is retryable, else 502. |
| `Retry(i)` | The `aw.retry` branch: reload the snapshot, `HashRing.Retry` (next routable owner, skipping the failed one; in panic with none, the next admitted one). The second attempt is never retryable. |
| `Complete(i)` | `ModifyResponse` (200), or `ErrorHandler` for an error on an established connection: 502, never retried. |

`health.Step` is transcribed row by row (`StepProbeOK`, `StepProbeFail`, `StepPassive`) with the thresholds from `internal/health/state.go` (2 failed probes, 3 good probes, 3 passive failures). `Routable == {"UP", "SUSPECT"}` is `pool.State.Routable`. Initial view is UP (static backends, even if dead, admitted) or RECOVERING (added by discovery, not admitted). `PanicPct` is `health.panic_threshold` in percent (50 in every model; the "panic off" run uses 0).

**Abstractions.**
- **The ring is a fixed preference order per session** (`Pref[s]`: the owners `walk` visits clockwise from the key). s1 and s2 share an owner but fail over to different backends, as keys on different vnodes of one owner do. Ring construction and hashing are tested in Go (`internal/hashring`), not here.
- **`assignment` is the operator `Target(s)`**, not a variable. The Go selector keeps no per-session state: a session's backend is a pure function of the health snapshot. A variable would model state the LB doesn't have.
- **No time.** Probes, passive reports and window expiry can happen in any order. That over-approximates every timing the real system can produce.
- **One request slot** (`MaxInflight = 1`) in the checked model. Requests don't interact with each other except through passive reports, and `PassiveFail` is already enabled for any backend at any time, so a second slot adds no new health behaviour, only states.
- Membership changes (M6) are modelled only as re-addressing (`Readdress`, M8.5). Adds and removes go through the same single writer and start backends RECOVERING, which `Init` covers.
- **`Readdress` severs** a request already sent to the old host (phase `sent` → `broken`, like `Crash`). In Go that request finishes on the old host. The model over-approximates: it can only produce more 502s, never a success Go can't. A request still in `dial` dials the new host.

**Properties.** All safety properties are action properties (`[][A]_vars`): they look at one step, so the model needs no history variable.
- `NeverRouteToDown`, `NeverCompleteOnDead` (above).
- `AffinityHolds`: (1) a first attempt goes to `Target(s)`; (2) a session's assignment changes only if its assigned backend became unroutable, or a backend earlier in `Pref[s]` became routable again (failback to the ring owner). In particular, if the assigned backend stays UP, the session keeps routing to it.
- `RetryCoversDialFailure`: a retryable request whose first attempt failed to dial reaches the client as an error only if no other backend was routable in the view the retry read. This is what retry buys, and what `LoadBalancerBuggy.cfg` breaks.
- (M8.5) `NeverRouteToUnadmitted`: no dispatch ever goes to a backend that has not been UP since it was added or re-addressed (SPEC §4.4), panic mode included.
- (M8.5) `PanicRoutesToOwner`: while panic holds, a first attempt goes to the session's first admitted backend in `Pref[s]`, whatever its health.
- (M8.5) Invariants `RoutableAdmitted` (every routable backend is admitted) and `AdmittedImpliesUp` (`adm[b] ⇒ upSinceAddr[b]`). `upSinceAddr` is a ghost with the same meaning as `adm` but its own update lines. `NeverRouteToUnadmitted` is stated over `adm`, so a model that forgot to clear `adm` on `Readdress` would still satisfy it; the ghost is what catches that (`keepadm`). In the correct model the ghost always equals `adm`, so it adds no states.
- Liveness, under weak fairness for the probers and the request phases (ticker loops with timeouts; `dial_timeout` / `response_header_timeout`), none for the environment: `CrashDetected` (a crashed backend is eventually DOWN, unless it comes back first) and `RequestsAnswered`.

#### Why liveness runs on small models (M8.5)

Liveness on the full 3 × 3 model did not finish in M7: TLC's first periodic liveness check of the 30.8M-node behaviour graph (states × property tableau) ran for over 40 minutes without a result. M7 ran it on 3 backends × 1 session instead (25m35s), and M8.5's extra variables would have made that longer. Each liveness property now runs on the smallest model that is sound for it, with `-lncheck final` (one check on the complete graph):
- **`CrashDetected` on 1 backend with no requests** (`LoadBalancerLivenessCrash.cfg`: `MCBackends1`, no sessions, `MaxInflight = 0`).
- **`RequestsAnswered` on 2 backends × 1 session** (`LoadBalancerLivenessRequests.cfg`).

That is sound for three reasons:
1. **Requests never write health state.** `Route`, `Dial`, `Retry` and `Complete` leave `alive`, `view`, `cnt`, `adm`, `upSinceAddr` and `probeOK` unchanged, and the health and environment actions' enabledness and their effects on those variables don't read `inflight` (`Crash` and `Readdress` change `inflight`, but not depending on it). `PassiveFail` is already enabled for every backend at all times, whether or not a request failed. So a model with any number of sessions or request slots, including none, has the same behaviours projected onto the health variables.
2. **Backends' health never reads another backend's health.** Every health and environment action for `b` (`Crash`, `Recover`, `ProbeSample`, `Probe`, `PassiveFail`, `Expire`, `Readdress`) is enabled by, reads and writes only `b`'s components of the health variables (in Go: one tracker per backend, `health.Step` on that tracker only). Panic mode reads every backend's view, but only selection uses it, which is request behaviour (reason 1). Projected onto `b`'s components, any other backend's step is a stutter. The fairness conditions are per backend (`WF_vars(ProbeSample(b))`, `WF_vars(Probe(b))`). For a dead backend that is not DOWN, every `Probe(b)` step changes `view[b]` (a failed probe from UP/SUSPECT/RECOVERING always moves it), so the fair `Probe(b)` steps that `CrashDetected` relies on are the same in the 1-backend model as in the 3-backend one. `CrashDetected` is a conjunction over backends of a property of that backend's `alive` and `view` alone, so it holds for N backends iff it holds for one. The liveness mutation (`SpecNoProbeFairness`) runs on the same 1-backend model.
3. **Requests don't interact, and their progress doesn't depend on health.** A request's next step is always enabled whatever its session or the health state (`Dial` in phase `dial`, `Retry` in `retry`, `Complete` in `sent`/`broken`), and each request reaches an answer in at most four of its own steps (dial, retry, dial, complete). Sessions and backends only decide *which* backend is targeted, never *whether* the request can move. With weak fairness on those three actions, `RequestsAnswered` holds for any session and backend count. Two backends (not one) keep every request path reachable, including a retry dispatched to a second backend and that second dial failing. One session covers them all. (With `MaxInflight = 1` there is no second request in either model; the "One request slot" abstraction above explains why a second slot adds no behaviour.)
The session count matters only for `AffinityHolds`, `RetryCoversDialFailure` and the failover/failback witnesses, which all run on 3 × 3.

**Proving the checks check something.** `make tla` runs four groups. Every mutation and witness cfg checks only its target property, so TLC stops at the first counterexample:
1. `LoadBalancer.cfg` (3 × 3): every safety property holds. `LoadBalancerLivenessCrash.cfg` (1 backend, no requests): `CrashDetected` holds. `LoadBalancerLivenessRequests.cfg` (2 × 1): `RequestsAnswered` holds.
2. `LoadBalancerBuggy.cfg` (retry disabled, 3 × 3): TLC must report `RetryCoversDialFailure` violated, and the script checks the counterexample ends with a first-attempt, retryable dial error answered 502.
3. Mutations. Safety (`Bug` constant, 3 × 3): `anytarget` (route to any selectable backend), `routedown` (selection treats DOWN as routable), `brokenok` (200 on a severed connection), and from M8.5 `panicabove` (panic with one more routable backend than the threshold allows), `panicall` (panic over unadmitted backends too), `nopanic` (selection ignores panic), `keepadm` (`Readdress` keeps `adm`). Each must make TLC report its target property violated (`AffinityHolds`, `NeverRouteToDown`, `NeverCompleteOnDead`, `NeverRouteToDown`, `NeverRouteToUnadmitted`, `PanicRoutesToOwner`, `AdmittedImpliesUp`). Liveness (1 backend, no requests): `SpecNoProbeFairness` drops weak fairness on `Probe`, so a prober may stop delivering results, and TLC must report `CrashDetected` violated. This shows the liveness properties have teeth too. TLC doesn't name the liveness property it found violated, so that run checks `CrashDetected` alone.
4. Witnesses (3 × 3) `W1`–`W15`: each says an interesting situation never happens (dead but SUSPECT, stale probe, retry succeeded, crash mid-flight, straggler, failover, failback, no backend at all, second dial error, and from M8.5 a dispatch to a DOWN backend in panic, a dispatch to a DOWN backend that is alive (the cascade case), an admission reset), and TLC must find a trace for each. This shows the model reaches the corners the invariants are about. `W14` is stated as a dispatch, not as "200 while DOWN": a straggler dispatched while UP can complete after its backend went DOWN without any panic.

Also in group 1 (M8.5): the correct safety model with `PanicPct = 0`, where `Panic` is never true and the properties reduce to the M7 ones.

`make tla-full` (slow) additionally checks that retry-off and each safety mutation violate *nothing but* their target: a full 3 × 3 safety search per mutation with the other safety properties, each of which must report no error.

`make tla` prints each run's wall time and the total. State counts and run times live only in `docs/RESULTS.md`.

## Load testing and profiling (M8)

**Operator endpoints.** The metrics listener (`metrics_listen`, `:9100`) serves `/metrics`, `/debug/backends` and, only when `pprof: true`, `net/http/pprof` under `/debug/pprof/`. `cmd/lb/metricsmux.go` mounts the handlers explicitly. Importing `net/http/pprof` also registers them on `http.DefaultServeMux`, but nothing serves that mux. pprof is never on the proxy listener. Inside the container this listener can't be loopback-only, because Prometheus scrapes `lb:9100` over the compose network. It is the operator port instead: compose publishes it on host `127.0.0.1` only, and in AWS (M9) its security group admits only the operator's IP. `pprof` defaults to false. It is on in the compose configs (`deploy/docker/lb/lb.yaml` and the retry-off control, which must match it), where idle handlers cost nothing.

**GOMAXPROCS.** The startup banner logs `gomaxprocs=N`. Go derives it from the CPU affinity mask, so a container pinned with `cpuset` gets the cpuset's size. `bench/load.sh` fails unless the two match.

**`bench/load.sh` (`make load-test`).** It is set up so that a laptop measurement is attributable:
- **Generator inside the VM.** vegeta runs in a container (`bench/vegeta/Dockerfile`, version pinned by `VEGETA_VERSION`) on the compose network and targets `lb:8080` directly. From the macOS host, `localhost:8080` goes through Docker Desktop's userspace port forwarder into the VM and then through NAT. That path's latency and CPU are not LB work, and it would be counted in every request. One host-side run (`HOST_COMPARE`) is kept, labelled, so the forwarding cost stays visible.
- **Pinned CPUs.** `deploy/docker/docker-compose.load.yml` (bench-only override) pins vegeta to vCPUs 0-2, the LB to 3-5, the backends to 6-8 (shared) and Prometheus to 9. A role whose CPU reaches 90% of its cpuset is saturated. These are Docker VM vCPUs: macOS schedules them across physical P-cores and E-cores, and `dockerd` and the VM's own processes are not pinned.
- **Baselines without the LB.** The same 10,000 `X-Session-Id` keys go to `lb`, to `direct-rr` (key i → backend (i mod 5)+1, round-robin from vegeta) and to `direct-single` (all → backend1). LB-added latency is median(lb) − median(direct-rr) for each percentile and rate. That is a difference of percentiles, not a percentile of per-request differences.
- **One window for everything.** Each run is one continuous attack of warmup + duration. The measured window starts at the host time of the first LB `/metrics` snapshot. The vegeta results, the `docker stats` samples and the exact `/metrics` diff (routing-decision buckets, per-backend `lb_requests_total`) all use that boundary. The Prometheus bucket is queried at end + 5 s over `[duration]`, so its first sample falls after the warmup.
- **Flags (`bench/loadstat`).** `GENERATOR-LIMITED`: achieved send rate (requests in window / window length) < 99% of the target, or vegeta's max CPU ≥ 90% of its cpuset. `NOT-SUSTAINED`: any error, or throughput < 99% of the target; the evidence lists every role at ≥ 90% of its cpuset and the VM total. Flagged runs are excluded from LB results, and rates are never lowered silently.
- **Persistent connections only.** vegeta (keep-alive on by default) and the LB→backend `http.Transport` (keep-alives, `max_idle_conns_per_host` 100) both reuse connections. The numbers describe a persistent-connection workload. Per-connection setup cost (a new TCP connection per request) is not measured.

Measured numbers live only in `docs/RESULTS.md`.

## Panic mode (M8.5)

**Why.** At 15k rps in M8, the CPU-saturated LB's probes missed their 300 ms timeout. Every healthy backend went DOWN, and the LB answered 503 with no backend routable while all five backends were fine. When most of the pool looks unhealthy at once, the health view is more likely wrong than the pool. Envoy's answer is a panic threshold: route as if every host were healthy.

**Rule.**
- A backend is **admitted** once it has been UP since it was added. Static backends start UP, so they start admitted. A backend added or re-addressed by discovery starts RECOVERING and unadmitted, and is admitted on its first UP (`Tracker.Admitted`, set by `health.Step`; a new address gets a new tracker). Entering DOWN keeps it.
- The snapshot is in **panic** when `routable × 10000 < threshold_bp × admitted` and `admitted > 0` (`pool.PanicMode`, integers, so exactly at the threshold is not panic). The threshold is `health.panic_threshold`, default 0.5; 0 disables panic.
- In panic, **selection uses every admitted backend, ignoring health**: a key goes to its ring owner whatever its state. A backend that has never been UP is never used, so a cold start (nothing admitted) still answers the fast 503 and SPEC §4.4 holds. The denominator is the admitted count, so adding unadmitted backends never triggers panic.
- **Zero routable is panic too.** That *was* the M8 cascade. The cost is that when every backend really is dead, the client gets a 502 after a dial error and a retry (up to 2 × `dial_timeout`; refused and DNS errors are fast) instead of an immediate 503.
- **Retry in panic prefers a routable backend** (next routable clockwise, else next admitted). The first attempt just failed to dial, so the health view is the best evidence available. In a genuine majority outage this sends the retry to a live survivor instead of another dead backend.
- No hysteresis (as in Envoy). Flapping shows in `lb_panic_entries_total` and the log.

**Where it lives.** Panic is a property of the snapshot, computed when the checker builds it (`WithHealthAdmitted`), together with a precomputed `sel` slice (admitted if panic, else routable). The request path reads `Snapshot.Selectable(i)` instead of `Routable(i)`, which is the same cost; `Select` still allocates nothing. The checker compares the previous and new snapshot's `Panic()` after each store and, on an edge, logs one line (`health: entering panic mode: 2 of 5 admitted backends routable (< 50%); ...` / `leaving panic mode`) and calls `OnPanic` (metrics).

**Load shedding (not implemented, decided in M8.5).** A max in-flight limit with a fast 503 would keep LB CPU below saturation, so probes would stop timing out and latency would stay bounded. It also rejects requests that panic mode alone might serve, needs a limit tuned to the machine (the laptop's would not carry to the t3.small), and adding both at once would make the 15k before/after unattributable. It is a design note for M9/M10. The M8.5 15k runs add a memory argument: the saturated LB's container memory peaked at 1.18–1.37 GiB with panic off and on alike (99–169 MiB at 10k), because nothing bounds in-flight requests. On the M9 t3.small (2 GiB total) that is a risk of running out of memory, not only of high latency, so a limit should be sized for memory as well (numbers in RESULTS.md).

**Acceptance runs.** `bench/load.sh` takes `LB_CONFIG`. `deploy/docker/lb/lb.panic-off.yaml` is `lb.yaml` with `panic_threshold: 0` (a config test enforces that nothing else differs), so the before/after runs the same binary and isolates the feature. The banner prints `panic=`, and load.sh checks it against the config. Each LB run also saves the LB log of its window (`lb.log`), and `bench/loadstat` reports the LB-side counts over the window: `lb_requests_total` by code and the `none` 503s, time in panic and entries, retries, failovers, dropped passive reports, and state transitions per backend. `bench/failover.sh` fails if `lb_panic_entries_total` changes during the single-kill series (4 of 5 routable is above 50%).

## Soak test (M8.5)

`bench/soak.sh` (`make soak-test`) runs 5000 rps for 30 min (`SOAK_DURATION`) through the LB on the M8 pinned setup, with fresh containers, to decide whether the heap and RSS growth seen across M8 reps is a leak.
- Every 30 s (`SAMPLE_EVERY`), the raw `/metrics` is saved. The last sample is 1 s before the end, so every sample is under load.
- Heap profiles (`?gc=1`, in-use after a GC) and goroutine profiles are taken 60 s in and 10 s before the end, and diffed with `go tool pprof -diff_base` (`inuse_space`, `inuse_objects`, goroutines).
- vegeta's results are streamed as CSV into `bench/soakstat`, never written as CSV (about 9M requests).

**Verdict (`bench/soakstat`, fixed before the first soak).** The samples are split into halves, `[0, D/2]` and `[D/2, D]`. Each series gets an OLS slope per half with a 95% CI (Student t, n−2), the ratio slope2/slope1, and r2 = slope2 × D/2 / median of the second half.
- A series is **growing** if slope2's CI lower bound is > 0 and r2 > 5%.
- **INCONCLUSIVE** if the run was not sustained (any error, or throughput < 99% of the rate) or the LB entered panic.
- **LEAK** if heap in use or goroutines are growing. The leak is then identified from the heap and goroutine diffs, fixed, and the soak rerun before/after.
- **INCONCLUSIVE** if only RSS and/or open fds grow: those can be the scavenger, fragmentation or connections, which these series can't attribute.
- **PLATEAU** otherwise: settling, not a leak.
- Growth below 5% of the level per half run can't be flagged; the verdict states that limit. It is stated "at 5k rps": a plateau there does not rule out growth at higher concurrency (at 10k the goroutine and fd counts were far higher).

Measured numbers live only in `docs/RESULTS.md`.

## AWS deployment (M9)

`deploy/terraform` deploys one LB instance and an auto-scaling backend pool in us-east-2. Decisions and spec deviations are listed in SPEC.md M9.

```mermaid
flowchart LR
    U[internet clients] -- ":80" --> LB
    OP[operator IP /32] -- ":9100 /metrics, /debug/backends" --> LB
    OP -. "SSM Session Manager / Run Command (no SSH, no key pair)" .-> LB
    subgraph VPC["VPC 10.20.0.0/16, us-east-2, internet gateway, no NAT"]
      subgraph A["public subnet 10.20.0.0/24, AZ a"]
        LB["LB t3.small<br/>container lb: 80→8080, 9100, memory 1536m<br/>role: ec2:DescribeInstances + SSM core"]
        B1["backend t3.micro :9000<br/>role: SSM core only"]
      end
      subgraph B["public subnet 10.20.1.0/24, AZ b"]
        B2["backend t3.micro :9000"]
      end
      ASG["ASG lb-m9-backend, both subnets<br/>min 2 / max 6, target tracking CPU 60%<br/>warmup 360 s, tag lb-pool=main"] -.-> B1
      ASG -.-> B2
    end
    LB -- ":9000 (backend SG: from the LB SG only)" --> B1
    LB -- ":9000" --> B2
    LB -- "DescribeInstances every 10 s<br/>tag:lb-pool=main, state running" --> EC2API[(EC2 API)]
    BUD["AWS Budget alarm, $10/month"]
```

**Security groups.**

| SG | Inbound | Outbound |
|---|---|---|
| LB | 80 from 0.0.0.0/0; 9100 from `my_ip_cidr` | all |
| backend | 9000 from the LB SG | all (boot downloads, SSM) |
| loadgen (only with `enable_loadgen`) | none | all |

No SG opens 22 or 443. Backends have public IPs but accept nothing from the internet.

**Boot flow (user-data, every step logged with a UTC ms timestamp to `/var/log/{lb,backend}-boot.log`).** Install docker and git; turn on a temporary 2 GiB swapfile; fetch the repo at `git_commit` (shallow fetch by hash, verified with `git rev-parse`); `docker build -f deploy/docker/Dockerfile --build-arg CMD=lb|backend`; remove the swapfile; `docker run --restart unless-stopped`. The LB mounts `deploy/aws/` from that commit at `/etc/lb` and runs with a 1536 MiB container memory limit. The backend gets `BACKEND_ID` = its instance ID from IMDSv2, the same ID EC2 discovery uses, and `BACKEND_ADMIN=false`. Instances require IMDSv2. The LB's hop limit is 2 because its container sits one network hop behind the host, and the SDK reads the role's credentials from IMDS.

**Booting backends and panic mode.** An ASG instance is `running` and tagged long before its container is up. EC2 discovery adds it within one 10 s sweep as RECOVERING, and its probes are refused until the build finishes. It is never admitted until 3 probes pass, so routing never uses it, panic mode included. It does not count in the panic denominator (admitted only), so a pool that is mostly booting cannot trigger panic. The ASG uses EC2 status checks only (application health is the LB's job), and `default_instance_warmup` (360 s) keeps the build's CPU spike out of target tracking.

**Replacing a terminated backend.** The LB marks the instance DOWN within the usual probe and passive-failure window. The next discovery sweep that no longer lists it (state ≠ running) removes it. The ASG sees the instance terminated, drops below desired capacity and launches a replacement, which follows the boot flow above. `bench/aws/replace.sh` records each step on one clock (the laptop's) from `/debug/backends`, next to the ASG activity times and the LB log.

**Load shedding** is still not implemented (see "Panic mode (M8.5)"). On the t3.small the LB container's memory limit bounds the damage of an overload (an OOM restarts the LB instead of exhausting the host), and runs stay below CPU saturation.

Measured numbers live only in `docs/RESULTS.md`.
