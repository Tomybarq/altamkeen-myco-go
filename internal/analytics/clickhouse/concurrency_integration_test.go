//go:build integration

package clickhouse

import (
	"context"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/altamkeen/myco/app/contracts"
)

func openBench(t *testing.T) *Repository {
	t.Helper()
	addr := os.Getenv("CH_ADDR")
	if addr == "" {
		t.Skip("CH_ADDR not set")
	}
	conn, err := Open(context.Background(), addr, "altamkeen", os.Getenv("CH_USER"), os.Getenv("CH_PASSWORD"), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	repo := New(conn)
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

// The bench generator gives every donor a first payment in early 2024, so a
// 12-month cohort window is legitimately empty. A wide window must not be.
func TestDonorRetentionWideWindow(t *testing.T) {
	repo := openBench(t)
	rows, err := repo.DonorRetention(context.Background(), 1, 36)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("Q7 over 36 months returned no cohorts")
	}
	for _, r := range rows {
		if r.MonthOffset < 0 || r.Donors > r.CohortSize || r.RetentionPct > 100 {
			t.Fatalf("inconsistent cohort row %+v", r)
		}
	}
	t.Logf("Q7 36 months: %d rows, first %+v", len(rows), rows[0])
}

// Warm latency at concurrency 8 (Gate D target: p95 <= 50 ms per association
// query). Opt-in: $env:CH_BENCH = "1".
func TestCatalogConcurrency(t *testing.T) {
	if os.Getenv("CH_BENCH") != "1" {
		t.Skip("set CH_BENCH=1")
	}
	repo := openBench(t)
	const workers, perWorker = 8, 30
	to := time.Now().UTC().Truncate(time.Minute)
	rq := func(i int) contracts.RangeQuery {
		return contracts.RangeQuery{AssociationID: uint64(1 + i%20), From: to.AddDate(0, -3, 0), To: to}
	}
	cases := []struct {
		name string
		run  func(ctx context.Context, i int) error
	}{
		{"Q1 daily", func(c context.Context, i int) error { _, e := repo.DailyDonations(c, rq(i)); return e }},
		{"Q1 monthly", func(c context.Context, i int) error { _, e := repo.MonthlyDonations(c, uint64(1+i%20), 12); return e }},
		{"Q2 causes", func(c context.Context, i int) error { _, e := repo.CauseProgress(c, rq(i), 10); return e }},
		{"Q3 funnel", func(c context.Context, i int) error { _, e := repo.BondFunnel(c, rq(i)); return e }},
		{"Q4 stats", func(c context.Context, i int) error { _, e := repo.DonationStats(c, rq(i)); return e }},
		{"Q5 payment health", func(c context.Context, i int) error { _, e := repo.PaymentHealth(c, rq(i)); return e }},
		{"Q6 refunds", func(c context.Context, i int) error { _, e := repo.RefundRate(c, rq(i)); return e }},
		{"Q7 retention 36m", func(c context.Context, i int) error { _, e := repo.DonorRetention(c, uint64(1+i%20), 36); return e }},
		{"Q8 active donors", func(c context.Context, i int) error { _, e := repo.ActiveDonors(c, rq(i)); return e }},
		{"Q9 marketers", func(c context.Context, i int) error { _, e := repo.MarketerPerformance(c, rq(i)); return e }},
		{"Q10 audit", func(c context.Context, i int) error { _, e := repo.AuditActivity(c, rq(i)); return e }},
		{"Q10 operator (platform)", func(c context.Context, i int) error {
			_, e := repo.OperatorAccess(c, to.AddDate(0, -3, 0), to, 50)
			return e
		}},
	}
	ctx := context.Background()
	for _, tc := range cases {
		_ = tc.run(ctx, 0) // warm-up
		var (
			mu   sync.Mutex
			lat  []time.Duration
			errs int
			wg   sync.WaitGroup
		)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for k := 0; k < perWorker; k++ {
					start := time.Now()
					err := tc.run(ctx, w*perWorker+k)
					d := time.Since(start)
					mu.Lock()
					lat = append(lat, d)
					if err != nil {
						errs++
					}
					mu.Unlock()
				}
			}(w)
		}
		wg.Wait()
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		p := func(q float64) float64 { return float64(lat[int(q*float64(len(lat)-1))].Microseconds()) / 1000 }
		t.Logf("%-24s c=%d n=%d p50=%6.1f p95=%6.1f p99=%6.1f ms errors=%d", tc.name, workers, len(lat), p(0.50), p(0.95), p(0.99), errs)
		if errs > 0 {
			t.Errorf("%s: %d errors", tc.name, errs)
		}
	}
}
