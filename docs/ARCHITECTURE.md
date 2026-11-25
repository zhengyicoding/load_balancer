# Architecture

The full write-up (request flow, health state machine, AWS topology, TLA+ framing) comes in M10.

## Consistent hashing and session affinity (M3)

**Ring (`internal/hashring`).** Each backend gets `routing.vnodes` points (default 150). A point is `xxhash(id + "\x00" + decimal(i))`. The points are stored in a sorted `[]uint64`, alongside parallel `owners` and `next` slices. A lookup is a binary search for the first point at or after `xxhash(key)`, wrapping to the start past the largest point. Points depend only on backend IDs, so the same membership always produces the same ring, regardless of config order. If two points have the same hash, the point of the lexicographically smallest ID is kept. `Next(p)` gives the next position clockwise with a different owner in O(1). M4 will use it to skip unhealthy backends and to retry.

**Where the ring lives.** `pool.Snapshot` has a `Ring` field typed as a small interface declared in `pool` (`Lookup`, `Owner`, `Next`). That keeps `pool` stdlib-only. `proxy.NewSnapshot` builds the ring together with the per-backend handlers before the snapshot is stored. The request path only reads it. A health-only snapshot swap (M4) reuses the same ring. A membership change (M6) builds a new one.

**Session key (`internal/proxy/session.go`), in priority order:**

1. The `LB_SESSION` cookie.
2. The `X-Session-ID` header. No cookie is set, so the header stays in charge.
3. If `session.set_cookie` (the default): a new random 128-bit `LB_SESSION`. This request is routed by the new value. The value is sent back as `Set-Cookie: LB_SESSION=…; Path=/; HttpOnly; SameSite=Lax` (`; Secure` only when the request arrived over TLS) and is added to the upstream request, so the first request and later ones go to the same backend.
4. Otherwise, the client IP from `RemoteAddr`. `X-Forwarded-For` is never used, because the client controls it.

Cookie scanning, the header lookup, IP extraction and the ring lookup don't allocate. Only issuing a new cookie allocates, once per session.

**Selectors.** `routing.selector: hashring` (default) uses `proxy.HashRing`. `roundrobin` keeps `proxy.RoundRobin`. `Selector.Select` stays a separate call from proxying, so M5 can time it for `lb_routing_decision_seconds`.

**Redistribution.** `go run ./cmd/rebalance-sim` reports, for N = 5/10/20/50, adding one backend and removing each of the N backends in turn (mean and max over the N runs): the share of keys moved, the "unnecessary" moves (keys that moved between two backends that were both unchanged), the theoretical value (1/(N+1) for add, 1/N for remove) and the keys-per-backend spread. Measured numbers live only in `docs/RESULTS.md`.
