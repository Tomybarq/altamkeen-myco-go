package dashboard

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/altamkeen/myco/app/contracts"
)

type renderer struct{}

func (renderer) Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	var b bytes.Buffer
	if err := c.Render(r.Context(), &b); err != nil {
		return err
	}
	w.WriteHeader(status)
	_, err := w.Write(b.Bytes())
	return err
}

func (renderer) Error(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

type fakeAnalytics struct {
	contracts.AnalyticsRepository
	failHealth bool
	gotAssoc   uint64
}

var day = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

func (f *fakeAnalytics) DailyDonations(_ context.Context, q contracts.RangeQuery) ([]contracts.DonationPoint, error) {
	f.gotAssoc = q.AssociationID
	return []contracts.DonationPoint{
		{Day: day, Currency: "SAR", Channel: "web", Bonds: 3, AmountMinor: 150000},
		{Day: day.AddDate(0, 0, 1), Currency: "SAR", Channel: "web", Bonds: 5, AmountMinor: 250000},
		{Day: day, Currency: "YER", Channel: "web", Bonds: 1, AmountMinor: 900},
	}, nil
}
func (f *fakeAnalytics) CauseProgress(context.Context, contracts.RangeQuery, int) ([]contracts.CauseProgress, error) {
	return []contracts.CauseProgress{{CauseID: 4, TitleAr: "كفالة يتيم", Currency: "SAR", TargetMinor: 1000000, HasTarget: true, RaisedMinor: 400000, ProgressPct: 40, Donations: 8}}, nil
}
func (f *fakeAnalytics) BondFunnel(context.Context, contracts.RangeQuery) (contracts.BondFunnel, error) {
	return contracts.BondFunnel{Issued: 10, Paid: 8, Cancelled: 1, PaidConversionPct: 80, P50TimeToPaySec: 600}, nil
}
func (f *fakeAnalytics) DonationStats(context.Context, contracts.RangeQuery) (contracts.DonationStats, error) {
	return contracts.DonationStats{Donations: 8, AvgMinor: 50000, P50Minor: 40000}, nil
}
func (f *fakeAnalytics) PaymentHealth(context.Context, contracts.RangeQuery) ([]contracts.PaymentHealthRow, error) {
	if f.failHealth {
		return nil, errors.New("boom")
	}
	return []contracts.PaymentHealthRow{{Method: "mada", Attempts: 10, Succeeded: 9}}, nil
}
func (f *fakeAnalytics) RefundRate(context.Context, contracts.RangeQuery) (contracts.RefundSummary, error) {
	return contracts.RefundSummary{Refunds: 1, RefundRatePct: 1.2}, nil
}
func (f *fakeAnalytics) ActiveDonors(context.Context, contracts.RangeQuery) ([]contracts.ActiveDonorPoint, error) {
	return []contracts.ActiveDonorPoint{{Day: day, ActiveDonors: 3, NewDonors: 2}}, nil
}
func (f *fakeAnalytics) MarketerPerformance(context.Context, contracts.RangeQuery) ([]contracts.MarketerPerformance, error) {
	return []contracts.MarketerPerformance{{MarketerID: 7, Bonds: 4, AccruedMinor: 1000, SettledMinor: 500}, {MarketerID: 9, Bonds: 1}}, nil
}
func (f *fakeAnalytics) OperatorAccess(context.Context, time.Time, time.Time, int) ([]contracts.OperatorAccessRow, error) {
	return []contracts.OperatorAccessRow{{AssociationID: 1, AssociationName: "جمعية البر", OperatorUserID: 3, Actions: 12, LastActionAt: day}}, nil
}

type labels struct{}

func (labels) MarketerNames(_ context.Context, assoc int64, _ []int64) (map[int64]string, error) {
	if assoc != 1 {
		return nil, errors.New("wrong tenant")
	}
	return map[int64]string{7: "سارة الأحمد"}, nil
}
func (labels) CauseNames(context.Context, int64, []int64) (map[int64]string, error) { return nil, nil }

func handlers(f *fakeAnalytics, param string) *Handlers {
	return &Handlers{
		Analytics: f, Labels: labels{}, View: renderer{}, Source: "ClickHouse",
		Now:              func() time.Time { return day.AddDate(0, 0, 5) },
		AssociationParam: func(*http.Request) string { return param },
	}
}

func get(h http.HandlerFunc, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestAssociationDashboard(t *testing.T) {
	f := &fakeAnalytics{}
	rec := get(handlers(f, "1").Association, "/associations/1/dashboard?range=90d")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"لوحة الجمعية رقم 1", "4,000.00 SAR", "+ 1 عملات أخرى", "80.0%", "كفالة يتيم",
		"سارة الأحمد", "مسوّق #9", "مدى", `class="on" href="/associations/1/dashboard?range=90d"`, "<svg",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if f.gotAssoc != 1 {
		t.Fatalf("queried association %d", f.gotAssoc)
	}
}

func TestBadAssociationIs404(t *testing.T) {
	for _, p := range []string{"0", "abc", "-1", ""} {
		if rec := get(handlers(&fakeAnalytics{}, p).Association, "/x"); rec.Code != http.StatusNotFound {
			t.Errorf("id %q: status %d", p, rec.Code)
		}
	}
}

func TestFailingBlockDoesNotFailPage(t *testing.T) {
	rec := get(handlers(&fakeAnalytics{failHealth: true}, "1").Association, "/associations/1/dashboard")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "تعذّر تحميل هذا القسم") || !strings.Contains(body, "كفالة يتيم") {
		t.Fatal("failed block must show its own error and keep the rest of the page")
	}
	if strings.Contains(body, "boom") {
		t.Fatal("internal error text must not reach the page")
	}
}

func TestPlatformDashboard(t *testing.T) {
	rec := get(handlers(&fakeAnalytics{}, "").Platform, "/platform/dashboard")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "جمعية البر") {
		t.Fatalf("status %d", rec.Code)
	}
}
