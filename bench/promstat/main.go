// Command promstat reads raw Prometheus HTTP API responses saved by
// bench/metrics.sh and reports what they show without interpolating.
//
//	promstat bucket -file buckets.json [-q 0.99] [-lt 0.001] [-label NAME]
//	    The file holds sum(increase(X_bucket[w])) by (le): cumulative counts per
//	    bucket upper bound. It prints the smallest bucket whose cumulative count
//	    reaches q of the total, i.e. "the q-quantile falls in the ≤ X bucket",
//	    with that bucket's range as its resolution. With -lt, it exits 1 unless
//	    that bucket's upper bound is strictly below the threshold.
//	promstat value -file p99.json [-label NAME]
//	    Prints the single sample of an instant-vector response verbatim, marked
//	    as Prometheus' interpolated estimate.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"time"
)

type apiResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]any            `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// sample is one bucket: upper bound le and cumulative count.
type sample struct {
	le    float64
	count float64
}

func parse(r io.Reader) (*apiResponse, error) {
	var resp apiResponse
	if err := json.NewDecoder(r).Decode(&resp); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if resp.Status != "success" {
		return nil, fmt.Errorf("query status %q: %s", resp.Status, resp.Error)
	}
	if resp.Data.ResultType != "vector" {
		return nil, fmt.Errorf("result type %q, want vector", resp.Data.ResultType)
	}
	return &resp, nil
}

func sampleValue(v [2]any) (float64, error) {
	s, ok := v[1].(string)
	if !ok {
		return 0, fmt.Errorf("sample value %v is not a string", v[1])
	}
	return strconv.ParseFloat(s, 64)
}

// buckets returns the vector's samples sorted by le. Every sample must have
// an le label; +Inf must be present.
func buckets(resp *apiResponse) ([]sample, error) {
	var out []sample
	for _, r := range resp.Data.Result {
		les, ok := r.Metric["le"]
		if !ok {
			return nil, errors.New("sample without le label")
		}
		le, err := strconv.ParseFloat(les, 64) // accepts "+Inf"
		if err != nil {
			return nil, fmt.Errorf("le %q: %w", les, err)
		}
		c, err := sampleValue(r.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, sample{le, c})
	}
	if len(out) == 0 {
		return nil, errors.New("empty result: no buckets (no traffic in the window, or wrong time)")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].le < out[j].le })
	if !math.IsInf(out[len(out)-1].le, 1) {
		return nil, errors.New("no +Inf bucket")
	}
	return out, nil
}

// verdict is the bucket the q-quantile falls in: (lower, upper].
type verdict struct {
	lower, upper float64
	cum, total   float64
}

// quantileBucket returns the smallest bucket whose cumulative count is at
// least q·total. Counts from increase() are extrapolated and may be slightly
// non-monotonic; that is tolerated, as histogram_quantile does.
func quantileBucket(bs []sample, q float64) (verdict, error) {
	total := bs[len(bs)-1].count
	if total <= 0 {
		return verdict{}, errors.New("total count is 0")
	}
	target := q * total
	lower := 0.0
	for _, b := range bs {
		if b.count >= target {
			return verdict{lower: lower, upper: b.le, cum: b.count, total: total}, nil
		}
		lower = b.le
	}
	// Unreachable: the +Inf bucket's count is total ≥ target.
	return verdict{}, errors.New("no bucket reached the target")
}

func fmtSeconds(s float64) string {
	if math.IsInf(s, 1) {
		return "+Inf"
	}
	if s == 0 {
		return "0"
	}
	return time.Duration(math.Round(s * 1e9)).String()
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: promstat bucket|value -file F ...")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "promstat:", err)
		os.Exit(1)
	}
}

var errThreshold = errors.New("threshold not met")

func run(cmd string, args []string, w io.Writer) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	file := fs.String("file", "", "saved Prometheus API response (JSON)")
	q := fs.Float64("q", 0.99, "quantile")
	lt := fs.Float64("lt", 0, "if > 0, fail unless the quantile's bucket upper bound is < this (seconds)")
	label := fs.String("label", "", "label printed with the result")
	if err := fs.Parse(args); err != nil {
		return err
	}
	f, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer f.Close()
	resp, err := parse(f)
	if err != nil {
		return err
	}
	prefix := ""
	if *label != "" {
		prefix = "[" + *label + "] "
	}
	switch cmd {
	case "bucket":
		bs, err := buckets(resp)
		if err != nil {
			return err
		}
		v, err := quantileBucket(bs, *q)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "%sp%g falls in the ≤ %s bucket (bucket resolution: (%s, %s]); %.0f of %.0f observations (%.4f%%) are ≤ %s\n",
			prefix, *q*100, fmtSeconds(v.upper), fmtSeconds(v.lower), fmtSeconds(v.upper), v.cum, v.total, 100*v.cum/v.total, fmtSeconds(v.upper))
		fmt.Fprintf(w, "%scumulative buckets:\n", prefix)
		for _, b := range bs {
			fmt.Fprintf(w, "%s  le=%-8s %12.0f  (%.4f%%)\n", prefix, fmtSeconds(b.le), b.count, 100*b.count/v.total)
		}
		if *lt > 0 && !(v.upper < *lt) {
			return fmt.Errorf("%w: p%g bucket upper bound %s is not < %s", errThreshold, *q*100, fmtSeconds(v.upper), fmtSeconds(*lt))
		}
		return nil
	case "value":
		if n := len(resp.Data.Result); n != 1 {
			return fmt.Errorf("want exactly 1 sample, got %d", n)
		}
		raw, _ := resp.Data.Result[0].Value[1].(string)
		val, err := sampleValue(resp.Data.Result[0].Value)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "%shistogram_quantile returned %s (= %s). This is Prometheus' linear interpolation inside a bucket, not an exact value.\n", prefix, raw, fmtSeconds(val))
		return nil
	}
	return fmt.Errorf("unknown command %q", cmd)
}
