//go:build integration

package clickhouse

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/altamkeen/myco/app/contracts"
)

// Runs every catalog query against a live ClickHouse loaded by scripts/gate-d.ps1.
//
//	$env:CH_ADDR = "127.0.0.1:19000"; $env:CH_PASSWORD = "bench_ch"
//	go test -tags integration -run TestCatalogAgainstClickHouse -v ./internal/analytics/clickhouse/
func TestCatalogAgainstClickHouse(t *testing.T) {
	addr := os.Getenv("CH_ADDR")
	if addr == "" {
		t.Skip("CH_ADDR not set")
	}
	ctx := context.Background()
	conn, err := Open(ctx, addr, "altamkeen", os.Getenv("CH_USER"), os.Getenv("CH_PASSWORD"), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	durations := map[string]time.Duration{}
	repo := New(conn, WithObserver(func(q string, d time.Duration) { durations[q] = d }))
	defer repo.Close()

	const assoc uint64 = 1
	to := time.Now().UTC()
	from := to.AddDate(-1, 0, 0)
	rq := contracts.RangeQuery{AssociationID: assoc, From: from, To: to}

	check := func(name string, n int, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		t.Logf("%-22s rows=%-5d", name, n)
	}

	r1, err := repo.DailyDonations(ctx, rq)
	check("Q1 daily", len(r1), err)
	r1m, err := repo.MonthlyDonations(ctx, assoc, 12)
	check("Q1 monthly", len(r1m), err)
	r2, err := repo.CauseProgress(ctx, rq, 10)
	check("Q2 causes", len(r2), err)
	if len(r2) > 0 {
		c, err := repo.CauseProgressByID(ctx, assoc, r2[0].CauseID)
		check("Q2 cause by id", 1, err)
		if err == nil && c.CauseID != r2[0].CauseID {
			t.Errorf("Q2 by id: got cause %d, want %d", c.CauseID, r2[0].CauseID)
		}
	}
	f, err := repo.BondFunnel(ctx, rq)
	check("Q3 funnel", 1, err)
	if err == nil && f.Paid > f.Issued {
		t.Errorf("Q3: paid %d > issued %d", f.Paid, f.Issued)
	}
	s, err := repo.DonationStats(ctx, rq)
	check("Q4 stats", 1, err)
	if err == nil && s.Donations > 0 && (s.MinMinor > s.MaxMinor || s.P50Minor > s.P99Minor) {
		t.Errorf("Q4: inconsistent distribution %+v", s)
	}
	r5, err := repo.PaymentHealth(ctx, rq)
	check("Q5 payment health", len(r5), err)
	_, err = repo.RefundRate(ctx, rq)
	check("Q6 refund rate", 1, err)
	r7, err := repo.DonorRetention(ctx, assoc, 12)
	check("Q7 retention", len(r7), err)
	r8, err := repo.ActiveDonors(ctx, rq)
	check("Q8 active donors", len(r8), err)
	r9, err := repo.MarketerPerformance(ctx, rq)
	check("Q9 marketers", len(r9), err)
	r10, err := repo.AuditActivity(ctx, rq)
	check("Q10 audit", len(r10), err)
	r10o, err := repo.OperatorAccess(ctx, from, to, 50)
	check("Q10 operator access", len(r10o), err)

	for q, d := range durations {
		t.Logf("%-26s %6.1f ms", q, float64(d.Microseconds())/1000)
	}
}
