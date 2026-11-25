// Command rebalance-sim measures how many keys move on a consistent-hash ring
// when one backend is added or removed (SPEC.md §4.2).
//
// For each N it uses the same hashring package as the LB:
//   - add: compares ring(N) against ring(N + one new backend);
//   - remove: compares ring(N) against ring(N - b_i) for every i in 0..N-1 and
//     reports the mean and max over all N choices.
//
// Output is markdown.
//
//	go run ./cmd/rebalance-sim -keys 1000000 -vnodes 150 -seed 1
package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strings"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
)

func main() {
	keys := flag.Int("keys", 1_000_000, "number of random session keys")
	vnodes := flag.Int("vnodes", 150, "virtual nodes per backend")
	seed := flag.Uint64("seed", 1, "PRNG seed for key generation")
	ns := flag.String("n", "5,10,20,50", "comma-separated backend counts")
	flag.Parse()

	var sizes []int
	for _, f := range strings.Split(*ns, ",") {
		var n int
		if _, err := fmt.Sscan(strings.TrimSpace(f), &n); err != nil || n < 2 {
			fmt.Fprintf(os.Stderr, "rebalance-sim: bad -n entry %q (need integers >= 2)\n", f)
			os.Exit(2)
		}
		sizes = append(sizes, n)
	}
	if *keys < 1 || *vnodes < 1 {
		fmt.Fprintln(os.Stderr, "rebalance-sim: -keys and -vnodes must be >= 1")
		os.Exit(2)
	}
	if err := run(os.Stdout, *keys, *vnodes, *seed, sizes); err != nil {
		fmt.Fprintln(os.Stderr, "rebalance-sim:", err)
		os.Exit(1)
	}
}

// change is the outcome of one membership change.
type change struct {
	changed     string // id of the backend added or removed
	keys        int
	moved       int
	unnecessary int
	spread      spread // keys per backend on the ring after the change
}

type spread struct {
	min, max   int
	mean, sdev float64
}

// removeAll aggregates removing each of the N backends in turn.
type removeAll struct {
	runs         []change // one per removed backend, in id order
	meanMovedPct float64
	maxMoved     change // run with the most moved keys (first on ties)
	meanUnnecPct float64
	maxUnnec     change // run with the most unnecessary moves (first on ties)
}

func run(w io.Writer, nKeys, vnodes int, seed uint64, sizes []int) error {
	hashes := keyHashes(nKeys, seed)
	fmt.Fprintf(w, "keys=%d vnodes=%d seed=%d\n\n", nKeys, vnodes, seed)

	fmt.Fprintln(w, "### Add one backend")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| N | added | moved | moved % | unnecessary | unnecessary % | theory % | min keys | max keys | mean keys | stddev keys |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|---|---|")
	for _, n := range sizes {
		c, err := simulateAdd(hashes, n, vnodes)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "| %d | %s | %d | %.4f | %d | %.4f | %.4f | %d | %d | %.2f | %.2f |\n",
			n, c.changed, c.moved, pct(c.moved, c.keys), c.unnecessary, pct(c.unnecessary, c.keys),
			100/float64(n+1), c.spread.min, c.spread.max, c.spread.mean, c.spread.sdev)
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "### Remove one backend (every choice of removed backend)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| N | runs | mean moved % | max moved % | max moved (count, removed) | mean unnecessary % | max unnecessary % | max unnecessary (count, removed) | theory % |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|---|")
	for _, n := range sizes {
		ra, err := simulateRemoveAll(hashes, n, vnodes)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "| %d | %d | %.4f | %.4f | %d, %s | %.4f | %.4f | %d, %s | %.4f |\n",
			n, len(ra.runs), ra.meanMovedPct, pct(ra.maxMoved.moved, ra.maxMoved.keys),
			ra.maxMoved.moved, ra.maxMoved.changed,
			ra.meanUnnecPct, pct(ra.maxUnnec.unnecessary, ra.maxUnnec.keys),
			ra.maxUnnec.unnecessary, ra.maxUnnec.changed, 100/float64(n))
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "moved: keys whose backend changed. unnecessary: moved keys whose old and new backend were both unchanged members.")
	fmt.Fprintln(w, "theory: add one to N = 1/(N+1); remove one from N = 1/N (the removed backend's expected share).")
	fmt.Fprintln(w, "add: min/max/mean/stddev are keys per backend on the ring after the change.")
	fmt.Fprintln(w, "remove: means are over the N runs (removing b0..b{N-1} in turn); max is the worst single run.")
	return nil
}

// keyHashes generates LB_SESSION-shaped keys (32 hex chars) and hashes each once.
func keyHashes(n int, seed uint64) []uint64 {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	out := make([]uint64, n)
	for i := range out {
		out[i] = hashring.Hash(fmt.Sprintf("%016x%016x", rng.Uint64(), rng.Uint64()))
	}
	return out
}

func ids(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("b%d", i)
	}
	return out
}

// owners returns the owning backend id of every hash on ring r.
func owners(r *hashring.Ring, hashes []uint64) []string {
	out := make([]string, len(hashes))
	for i, h := range hashes {
		out[i] = r.ID(r.Owner(r.Lookup(h)))
	}
	return out
}

// compare counts moves between the base owners and ring after, where changed
// is the id that was added or removed.
func compare(base []string, after *hashring.Ring, hashes []uint64, changed string) change {
	c := change{changed: changed, keys: len(hashes)}
	counts := make([]int, after.Backends())
	for i, h := range hashes {
		ni := after.Owner(after.Lookup(h))
		counts[ni]++
		oldID, newID := base[i], after.ID(ni)
		if oldID == newID {
			continue
		}
		c.moved++
		if oldID != changed && newID != changed {
			c.unnecessary++
		}
	}
	c.spread = spreadOf(counts)
	return c
}

func simulateAdd(hashes []uint64, n, vnodes int) (change, error) {
	before, err := hashring.New(ids(n), vnodes)
	if err != nil {
		return change{}, err
	}
	added := fmt.Sprintf("b%d", n)
	after, err := hashring.New(append(ids(n), added), vnodes)
	if err != nil {
		return change{}, err
	}
	return compare(owners(before, hashes), after, hashes, added), nil
}

func simulateRemoveAll(hashes []uint64, n, vnodes int) (removeAll, error) {
	all := ids(n)
	before, err := hashring.New(all, vnodes)
	if err != nil {
		return removeAll{}, err
	}
	base := owners(before, hashes)
	var ra removeAll
	var sumMoved, sumUnnec float64
	for x := range all {
		after, err := hashring.New(slices.Delete(slices.Clone(all), x, x+1), vnodes)
		if err != nil {
			return removeAll{}, err
		}
		c := compare(base, after, hashes, all[x])
		ra.runs = append(ra.runs, c)
		sumMoved += pct(c.moved, c.keys)
		sumUnnec += pct(c.unnecessary, c.keys)
		if x == 0 || c.moved > ra.maxMoved.moved {
			ra.maxMoved = c
		}
		if x == 0 || c.unnecessary > ra.maxUnnec.unnecessary {
			ra.maxUnnec = c
		}
	}
	ra.meanMovedPct = sumMoved / float64(n)
	ra.meanUnnecPct = sumUnnec / float64(n)
	return ra, nil
}

func spreadOf(counts []int) spread {
	s := spread{min: math.MaxInt, max: math.MinInt}
	total := 0
	for _, c := range counts {
		s.min = min(s.min, c)
		s.max = max(s.max, c)
		total += c
	}
	s.mean = float64(total) / float64(len(counts))
	var sq float64
	for _, c := range counts {
		d := float64(c) - s.mean
		sq += d * d
	}
	s.sdev = math.Sqrt(sq / float64(len(counts))) // population stddev
	return s
}

func pct(a, b int) float64 { return 100 * float64(a) / float64(b) }
