package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/health"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

type result struct {
	key    string
	method string
	reqID  string
	sent   time.Time
	done   time.Time
	code   int // 0 on client error
	id     string
}

// TestFailoverIntegration kills one of three backends mid-traffic, with real
// active probes and passive reports feeding a real health.Checker.
func TestFailoverIntegration(t *testing.T) {
	const nBackends, nKeys = 3, 30

	servers := map[string]*httptest.Server{}
	var backends []config.Backend
	for i := 0; i < nBackends; i++ {
		id := fmt.Sprintf("b%d", i)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
		}))
		t.Cleanup(srv.Close)
		servers[id] = srv
		backends = append(backends, config.Backend{ID: id, Addr: addr(srv)})
	}

	cfg := config.Default()
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	rt := &countingRT{rt: tr, hosts: map[string][]string{}}
	var checker *health.Checker
	snap, err := proxy.NewSnapshot(backends, rt, proxy.Options{
		VNodes: cfg.Routing.VNodes,
		Report: func(id string) { checker.ReportFailure(id) },
	})
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(snap)
	checker = health.New(p, config.Health{Interval: 50 * time.Millisecond, Timeout: 40 * time.Millisecond, Jitter: 0.1, Path: "/healthz"})
	ctx, cancel := context.WithCancel(context.Background())
	hdone := make(chan struct{})
	go func() { checker.Run(ctx); close(hdone) }()
	t.Cleanup(func() { cancel(); <-hdone })

	lb := httptest.NewServer(proxy.NewHandler(p, proxy.HashRing{}, cfg.Session, cfg.Retry, nil))
	t.Cleanup(lb.Close)

	// Owners with everything UP, and where each key must go if its owner dies.
	owner := map[string]string{}
	keysOn := map[string][]string{}
	for k := 0; k < nKeys; k++ {
		key := fmt.Sprintf("s%02d", k)
		b, _, _ := (proxy.HashRing{}).Select(snap, key)
		owner[key] = b.ID
		keysOn[b.ID] = append(keysOn[b.ID], key)
	}
	victim := "b0"
	if len(keysOn[victim]) == 0 {
		t.Fatalf("no key on %s: %v", victim, keysOn)
	}
	victimIdx := 0

	var (
		mu      sync.Mutex
		results []result
		seq     atomic.Int64
		stop    = make(chan struct{})
		wg      sync.WaitGroup
	)
	client := &http.Client{Timeout: 10 * time.Second}
	send := func(method, key string) {
		reqID := fmt.Sprintf("r%06d", seq.Add(1))
		req, _ := http.NewRequest(method, lb.URL+"/", nil)
		req.Header.Set("X-Session-Id", key)
		req.Header.Set("X-Request-Id", reqID)
		res := result{key: key, method: method, reqID: reqID, sent: time.Now()}
		if resp, err := client.Do(req); err == nil {
			var e struct{ ID string }
			_ = json.NewDecoder(resp.Body).Decode(&e)
			resp.Body.Close()
			res.code, res.id = resp.StatusCode, e.ID
		}
		res.done = time.Now()
		mu.Lock()
		results = append(results, res)
		mu.Unlock()
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := g; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				send(http.MethodGet, fmt.Sprintf("s%02d", i%nKeys))
			}
		}(g)
	}
	wg.Add(1)
	go func() { // a POST stream on the victim's keys: never retried
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			send(http.MethodPost, keysOn[victim][i%len(keysOn[victim])])
		}
	}()

	countAfter := func(t0 time.Time) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, r := range results {
			if r.sent.After(t0) {
				n++
			}
		}
		return n
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				close(stop)
				wg.Wait()
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(time.Millisecond)
		}
	}

	start := time.Now()
	waitFor("pre-kill traffic", func() bool { return countAfter(start) >= 300 })
	killAt := time.Now()
	servers[victim].Close() // listener and connections gone: refused from now on
	waitFor("victim DOWN", func() bool { return p.Load().Health[victimIdx] == pool.Down })
	downAt := time.Now()
	waitFor("post-DOWN traffic", func() bool { return countAfter(downAt) >= 600 })
	close(stop)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	t.Logf("%d requests; kill→DOWN observed after %v", len(results), downAt.Sub(killAt))

	landed := map[string]string{} // victim key -> backend it moved to
	var failedBeforeDown, postDown int
	for _, r := range results {
		att := rt.attempts(r.reqID)
		if len(att) > 2 {
			t.Errorf("%s %s: %d attempts %v, want ≤ 2", r.method, r.reqID, len(att), att)
		}
		if r.method == http.MethodPost && len(att) != 1 {
			t.Errorf("POST %s: %d attempts %v, want exactly 1", r.reqID, len(att), att)
		}
		if r.sent.After(downAt) {
			postDown++
			if r.code != http.StatusOK {
				t.Errorf("%s %s key %s sent after DOWN: status %d", r.method, r.reqID, r.key, r.code)
			}
		} else if r.code != http.StatusOK {
			failedBeforeDown++
		}
		if r.code != http.StatusOK {
			continue
		}
		switch {
		case r.done.Before(killAt): // entirely before the kill
			if r.id != owner[r.key] {
				t.Errorf("before kill, key %s on %s, want owner %s", r.key, r.id, owner[r.key])
			}
		case owner[r.key] != victim:
			if r.id != owner[r.key] {
				t.Errorf("key %s (owner %s, alive) moved to %s", r.key, owner[r.key], r.id)
			}
		case r.id == victim:
			// Accepted only if it slipped in before the kill took effect.
		default:
			if prev, ok := landed[r.key]; ok && prev != r.id {
				t.Errorf("victim key %s landed on %s and then %s", r.key, prev, r.id)
			}
			landed[r.key] = r.id
		}
	}
	for _, key := range keysOn[victim] {
		want, _ := (proxy.HashRing{}).Retry(snap, key, victim)
		if landed[key] != want.ID {
			t.Errorf("victim key %s landed on %q, want next clockwise %s", key, landed[key], want.ID)
		}
	}
	t.Logf("failed before DOWN: %d (in-flight at kill, or POSTs); requests after DOWN: %d, all 200", failedBeforeDown, postDown)
}
