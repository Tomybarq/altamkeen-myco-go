// Package dashboard serves the association and platform dashboards. It depends
// only on contracts.AnalyticsRepository (ClickHouse, behind the Redis cache) and
// contracts.LabelDirectory for display names; tests/boundary_test.go forbids it
// from importing any Postgres package.
package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/resources/views"
)

// Renderer is the subset of view.Renderer the handlers need.
type Renderer interface {
	Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error
	Error(w http.ResponseWriter, r *http.Request, err error)
}

// Handlers serves the dashboard pages.
type Handlers struct {
	Analytics contracts.AnalyticsRepository
	Labels    contracts.LabelDirectory // optional: nil shows "مسوّق #id"
	View      Renderer
	Log       *slog.Logger
	Now       func() time.Time
	Source    string // footer text, e.g. "ClickHouse"
	Cached    bool
	// AssociationParam extracts the association id from the request
	// (chi.URLParam in production).
	AssociationParam func(r *http.Request) string
}

// rangeSpec is one selectable period.
type rangeSpec struct {
	key, label string
	from       func(now time.Time) time.Time
}

var ranges = []rangeSpec{
	{"7d", "٧ أيام", func(n time.Time) time.Time { return n.AddDate(0, 0, -7) }},
	{"30d", "٣٠ يوماً", func(n time.Time) time.Time { return n.AddDate(0, 0, -30) }},
	{"90d", "٩٠ يوماً", func(n time.Time) time.Time { return n.AddDate(0, 0, -90) }},
	{"12m", "١٢ شهراً", func(n time.Time) time.Time { return n.AddDate(-1, 0, 0) }},
}

func pickRange(key string) rangeSpec {
	for _, r := range ranges {
		if r.key == key {
			return r
		}
	}
	return ranges[1]
}

func rangeOptions(path, active string) []views.RangeOption {
	out := make([]views.RangeOption, 0, len(ranges))
	for _, r := range ranges {
		out = append(out, views.RangeOption{Key: r.key, Label: r.label, Href: path + "?range=" + r.key, Active: r.key == active})
	}
	return out
}

func (h *Handlers) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handlers) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

// Association handles GET /associations/{association}/dashboard.
func (h *Handlers) Association(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id, err := strconv.ParseUint(h.AssociationParam(r), 10, 64)
	if err != nil || id == 0 {
		http.NotFound(w, r)
		return
	}
	spec := pickRange(r.URL.Query().Get("range"))
	now := h.now().UTC().Truncate(time.Minute)
	d := h.buildAssociation(r.Context(), id, spec, now)
	d.Ranges = rangeOptions(r.URL.Path, spec.key)
	d.GeneratedIn = fmt.Sprintf("حُسبت في %d ms", time.Since(start).Milliseconds())
	if err := h.View.Render(w, r, http.StatusOK, views.AssociationDashboardPage(d)); err != nil {
		h.View.Error(w, r, err)
	}
}

// buildAssociation runs the dashboard reads in parallel; a failing block is
// reported in its own section and never fails the page.
func (h *Handlers) buildAssociation(ctx context.Context, assoc uint64, spec rangeSpec, now time.Time) views.AssociationDashboard {
	q := contracts.RangeQuery{AssociationID: assoc, From: spec.from(now), To: now}
	var (
		daily     []contracts.DonationPoint
		causes    []contracts.CauseProgress
		funnel    contracts.BondFunnel
		stats     contracts.DonationStats
		health    []contracts.PaymentHealthRow
		refunds   contracts.RefundSummary
		active    []contracts.ActiveDonorPoint
		marketers []contracts.MarketerPerformance
		errs      [8]error
	)
	var wg sync.WaitGroup
	run := func(i int, f func() error) {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = f() }()
	}
	run(0, func() (e error) { daily, e = h.Analytics.DailyDonations(ctx, q); return })
	run(1, func() (e error) { causes, e = h.Analytics.CauseProgress(ctx, q, 6); return })
	run(2, func() (e error) { funnel, e = h.Analytics.BondFunnel(ctx, q); return })
	run(3, func() (e error) { stats, e = h.Analytics.DonationStats(ctx, q); return })
	run(4, func() (e error) { health, e = h.Analytics.PaymentHealth(ctx, q); return })
	run(5, func() (e error) { refunds, e = h.Analytics.RefundRate(ctx, q); return })
	run(6, func() (e error) { active, e = h.Analytics.ActiveDonors(ctx, q); return })
	run(7, func() (e error) { marketers, e = h.Analytics.MarketerPerformance(ctx, q); return })
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			h.log().WarnContext(ctx, "dashboard block failed", slog.Int("block", i), slog.Uint64("association", assoc), slog.String("error", e.Error()))
		}
	}

	d := views.AssociationDashboard{
		AssociationID: assoc,
		Title:         fmt.Sprintf("لوحة الجمعية رقم %d", assoc),
		PeriodLabel:   fmt.Sprintf("من %s إلى %s (توقيت الرياض)", q.From.Format("2006-01-02"), now.Format("2006-01-02")),
		Source:        h.Source,
		Cached:        h.Cached,
	}
	trend, totals, primary := donationTrend(daily)
	d.Trend, d.TrendState = trend, state(errs[0])
	d.TrendTitle = "التبرعات المدفوعة"
	if primary != "" {
		d.TrendTitle += " (" + primary + ")"
	}
	d.Causes, d.CausesState = causeBars(causes), state(errs[1])
	d.Funnel, d.FunnelNote = funnelBars(funnel)
	d.FunnelState = state(errs[2])
	d.Payments, d.PaymentsState = paymentBars(health), state(errs[4])
	d.Donors, d.DonorsState = donorChart(active), state(errs[6])
	d.Marketers, d.MarketersState = h.marketerRows(ctx, assoc, marketers), state(errs[7])
	d.KPIs = kpis(totals, primary, errs[0], funnel, errs[2], stats, errs[3], refunds, errs[5], active, errs[6])
	return d
}

func state(err error) views.Section {
	if err == nil {
		return views.Section{}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return views.Section{Err: "انتهت مهلة الاستعلام"}
	}
	return views.Section{Err: "خطأ في مصدر التحليلات"}
}

func donationTrend(points []contracts.DonationPoint) (views.Chart, map[string]int64, string) {
	totals := map[string]int64{}
	for _, p := range points {
		totals[p.Currency] += p.AmountMinor
	}
	primary := ""
	for c, v := range totals {
		if primary == "" || v > totals[primary] || (v == totals[primary] && c < primary) {
			primary = c
		}
	}
	byDay := map[time.Time]int64{}
	for _, p := range points {
		if p.Currency == primary {
			byDay[p.Day] += p.AmountMinor
		}
	}
	days := make([]time.Time, 0, len(byDay))
	for d := range byDay {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	vals, labels, tips := make([]float64, len(days)), make([]string, len(days)), make([]string, len(days))
	for i, d := range days {
		vals[i] = float64(byDay[d]) / 100
		labels[i] = views.ShortDate(d)
		tips[i] = d.Format("2006-01-02") + ": " + views.FormatMoney(byDay[d], primary)
	}
	chart := views.BuildChart(vals, labels, tips, func(m float64) string {
		return "الأعلى " + views.FormatMoney(int64(m*100), primary)
	})
	return chart, totals, primary
}

func donorChart(points []contracts.ActiveDonorPoint) views.Chart {
	vals, labels, tips := make([]float64, len(points)), make([]string, len(points)), make([]string, len(points))
	for i, p := range points {
		vals[i] = float64(p.ActiveDonors)
		labels[i] = views.ShortDate(p.Day)
		tips[i] = fmt.Sprintf("%s: %d نشط، %d جديد", p.Day.Format("2006-01-02"), p.ActiveDonors, p.NewDonors)
	}
	return views.BuildChart(vals, labels, tips, func(m float64) string { return fmt.Sprintf("الأعلى %.0f متبرع", m) })
}

func causeBars(causes []contracts.CauseProgress) []views.Bar {
	out := make([]views.Bar, 0, len(causes))
	maxRaised := int64(1)
	for _, c := range causes {
		if c.RaisedMinor > maxRaised {
			maxRaised = c.RaisedMinor
		}
	}
	for _, c := range causes {
		name := c.TitleAr
		if name == "" {
			name = fmt.Sprintf("مشروع #%d", c.CauseID)
		}
		b := views.Bar{Label: name, Value: views.FormatMoney(c.RaisedMinor, c.Currency)}
		if c.HasTarget && c.TargetMinor > 0 {
			b.Pct = c.ProgressPct
			b.Hint = fmt.Sprintf("%s من الهدف %s · %d تبرع", views.FormatPct(c.ProgressPct), views.FormatMoney(c.TargetMinor, c.Currency), c.Donations)
			if c.ProgressPct >= 100 {
				b.Tone = "good"
			}
		} else {
			b.Pct = 100 * float64(c.RaisedMinor) / float64(maxRaised)
			b.Hint = fmt.Sprintf("بلا هدف محدد · %d تبرع", c.Donations)
		}
		out = append(out, b)
	}
	return out
}

func funnelBars(f contracts.BondFunnel) ([]views.Bar, string) {
	if f.Issued == 0 {
		return nil, ""
	}
	pct := func(n uint64) float64 { return 100 * float64(n) / float64(f.Issued) }
	bars := []views.Bar{
		{Label: "صادرة", Value: views.FormatInt(toInt64(f.Issued)), Pct: 100, Hint: views.FormatMoney(f.IssuedMinor, "")},
		{Label: "مدفوعة", Value: views.FormatInt(toInt64(f.Paid)), Pct: pct(f.Paid), Tone: "good", Hint: views.FormatMoney(f.PaidMinor, "")},
		{Label: "ملغاة", Value: views.FormatInt(toInt64(f.Cancelled)), Pct: pct(f.Cancelled), Tone: "warn"},
		{Label: "مستردة", Value: views.FormatInt(toInt64(f.Refunded)), Pct: pct(f.Refunded), Tone: "bad"},
	}
	note := fmt.Sprintf("التحويل %s · الوسيط حتى الدفع %s · ٩٠٪ خلال %s",
		views.FormatPct(f.PaidConversionPct), views.FormatDuration(f.P50TimeToPaySec), views.FormatDuration(f.P90TimeToPaySec))
	return bars, note
}

var methodNames = map[string]string{
	"card": "بطاقة", "mada": "مدى", "apple_pay": "Apple Pay", "stc_pay": "STC Pay",
	"sadad": "سداد", "bank_transfer": "تحويل بنكي", "cash": "نقداً", "wallet": "محفظة",
}

func paymentBars(rows []contracts.PaymentHealthRow) []views.Bar {
	type agg struct{ attempts, ok uint64 }
	by := map[string]*agg{}
	for _, r := range rows {
		a := by[r.Method]
		if a == nil {
			a = &agg{}
			by[r.Method] = a
		}
		a.attempts += r.Attempts
		a.ok += r.Succeeded
	}
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return by[keys[i]].attempts > by[keys[j]].attempts })
	out := make([]views.Bar, 0, len(keys))
	for _, k := range keys {
		a := by[k]
		if a.attempts == 0 {
			continue
		}
		p := 100 * float64(a.ok) / float64(a.attempts)
		name := methodNames[k]
		if name == "" {
			name = k
		}
		tone := "good"
		switch {
		case p < 80:
			tone = "bad"
		case p < 95:
			tone = "warn"
		}
		out = append(out, views.Bar{Label: name, Value: views.FormatPct(p), Pct: p, Tone: tone,
			Hint: fmt.Sprintf("%s محاولة · %s فشلت", views.FormatInt(toInt64(a.attempts)), views.FormatInt(toInt64(a.attempts-a.ok)))})
	}
	return out
}

func (h *Handlers) marketerRows(ctx context.Context, assoc uint64, ms []contracts.MarketerPerformance) []views.MarketerRow {
	if len(ms) > 8 {
		ms = ms[:8]
	}
	names := map[int64]string{}
	if h.Labels != nil && len(ms) > 0 {
		ids := make([]int64, 0, len(ms))
		for _, m := range ms {
			ids = append(ids, toInt64(m.MarketerID))
		}
		lctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		if n, err := h.Labels.MarketerNames(lctx, toInt64(assoc), ids); err == nil {
			names = n
		} else {
			h.log().WarnContext(ctx, "marketer names unavailable", slog.String("error", err.Error()))
		}
	}
	out := make([]views.MarketerRow, 0, len(ms))
	for i, m := range ms {
		name := names[toInt64(m.MarketerID)]
		if name == "" {
			name = fmt.Sprintf("مسوّق #%d", m.MarketerID)
		}
		settled := 0.0
		if m.AccruedMinor > 0 {
			settled = 100 * float64(m.SettledMinor) / float64(m.AccruedMinor)
		}
		out = append(out, views.MarketerRow{
			Rank: i + 1, Name: name, Bonds: views.FormatInt(toInt64(m.Bonds)),
			Donations: views.FormatMoney(m.DonationMinor, ""), Accrued: views.FormatMoney(m.AccruedMinor, ""),
			Settled: views.FormatMoney(m.SettledMinor, ""), Outstanding: views.FormatMoney(m.OutstandingMinor, ""),
			SettledPct: settled,
		})
	}
	return out
}

func kpis(totals map[string]int64, primary string, e0 error, f contracts.BondFunnel, e2 error,
	s contracts.DonationStats, e3 error, r contracts.RefundSummary, e5 error, a []contracts.ActiveDonorPoint, e6 error) []views.KPI {
	na := "—"
	out := make([]views.KPI, 0, 5)

	raised := views.KPI{Label: "التبرعات المدفوعة", Value: na}
	if e0 == nil {
		raised.Value = views.FormatMoney(totals[primary], primary)
		if len(totals) > 1 {
			raised.Hint = fmt.Sprintf("+ %d عملات أخرى", len(totals)-1)
		} else {
			raised.Hint = "خلال الفترة"
		}
	}
	out = append(out, raised)

	conv := views.KPI{Label: "تحويل السندات إلى مدفوعة", Value: na}
	if e2 == nil && f.Issued > 0 {
		conv.Value = views.FormatPct(f.PaidConversionPct)
		conv.Hint = fmt.Sprintf("%s مدفوعة من %s", views.FormatInt(toInt64(f.Paid)), views.FormatInt(toInt64(f.Issued)))
		conv.Tone = "good"
		if f.PaidConversionPct < 60 {
			conv.Tone = "warn"
		}
	}
	out = append(out, conv)

	avg := views.KPI{Label: "متوسط التبرع", Value: na, Hint: "بالعملة الأساسية"}
	if e3 == nil && s.Donations > 0 {
		avg.Value = views.FormatMoney(int64(s.AvgMinor), "")
		avg.Hint = "الوسيط " + views.FormatMoney(int64(s.P50Minor), "") + " · " + views.FormatInt(toInt64(s.Donations)) + " تبرع"
	}
	out = append(out, avg)

	donors := views.KPI{Label: "متبرعون جدد", Value: na}
	if e6 == nil {
		var n, peak uint64
		for _, p := range a {
			n += p.NewDonors
			if p.ActiveDonors > peak {
				peak = p.ActiveDonors
			}
		}
		donors.Value = views.FormatInt(int64(n))
		donors.Hint = fmt.Sprintf("ذروة النشاط %s متبرع/يوم", views.FormatInt(int64(peak)))
	}
	out = append(out, donors)

	ref := views.KPI{Label: "نسبة الاسترداد", Value: na}
	if e5 == nil {
		ref.Value = views.FormatPct(r.RefundRatePct)
		ref.Hint = fmt.Sprintf("%d مسترد · %d معلّق", r.Refunds, r.PendingRefunds)
		ref.Tone = "good"
		switch {
		case r.RefundRatePct >= 5:
			ref.Tone = "bad"
		case r.RefundRatePct >= 2:
			ref.Tone = "warn"
		}
	}
	out = append(out, ref)
	return out
}

// Platform handles GET /platform/dashboard (operator access across
// associations, platform scope).
func (h *Handlers) Platform(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	spec := pickRange(r.URL.Query().Get("range"))
	now := h.now().UTC().Truncate(time.Minute)
	from := spec.from(now)
	rows, err := h.Analytics.OperatorAccess(r.Context(), from, now, 50)
	d := views.PlatformDashboard{
		PeriodLabel: fmt.Sprintf("من %s إلى %s", from.Format("2006-01-02"), now.Format("2006-01-02")),
		Ranges:      rangeOptions(r.URL.Path, spec.key),
		Source:      h.Source,
		State:       state(err),
	}
	if err != nil {
		h.log().WarnContext(r.Context(), "operator access failed", slog.String("error", err.Error()))
	}
	assocs, ops := map[uint64]bool{}, map[uint64]bool{}
	var actions uint64
	for _, o := range rows {
		assocs[o.AssociationID], ops[o.OperatorUserID] = true, true
		actions += o.Actions
		name := o.AssociationName
		if name == "" {
			name = fmt.Sprintf("جمعية #%d", o.AssociationID)
		}
		d.Operators = append(d.Operators, views.OperatorRow{
			Association: name, Operator: fmt.Sprintf("#%d", o.OperatorUserID),
			Actions: views.FormatInt(toInt64(o.Actions)), LastAction: o.LastActionAt.Format("2006-01-02 15:04"),
		})
	}
	d.KPIs = []views.KPI{
		{Label: "إجراءات المشغّلين", Value: views.FormatInt(int64(actions)), Hint: "داخل الجمعيات"},
		{Label: "جمعيات تم الوصول إليها", Value: views.FormatInt(int64(len(assocs)))},
		{Label: "مشغّلون نشطون", Value: views.FormatInt(int64(len(ops)))},
	}
	d.GeneratedIn = fmt.Sprintf("حُسبت في %d ms", time.Since(start).Milliseconds())
	if err := h.View.Render(w, r, http.StatusOK, views.PlatformDashboardPage(d)); err != nil {
		h.View.Error(w, r, err)
	}
}
