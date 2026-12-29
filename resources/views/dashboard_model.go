package views

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
)

// RangeOption is one entry of the dashboard period switcher.
type RangeOption struct {
	Key, Label, Href string
	Active           bool
}

// KPI is one headline card.
type KPI struct {
	Label, Value, Hint string
	Tone               string // "", "good", "warn", "bad"
}

// Bar is one labelled horizontal bar (0..100).
type Bar struct {
	Label, Value, Hint string
	Pct                float64
	Tone               string
}

// ChartPoint is one x position on the trend chart.
type ChartPoint struct {
	X, Y       float64
	Label, Tip string
}

// Chart is a server-rendered SVG area chart (viewBox 0 0 ChartW ChartH).
type Chart struct {
	Line, Area string
	Points     []ChartPoint
	Ticks      []ChartPoint // x-axis labels
	MaxLabel   string
	Empty      bool
}

// ChartW and ChartH are the SVG viewBox size of every trend chart.
const (
	ChartW = 720.0
	ChartH = 220.0
)

// MarketerRow is one row of the marketer leaderboard.
type MarketerRow struct {
	Rank                                     int
	Name, Bonds, Donations, Accrued, Settled string
	Outstanding                              string
	SettledPct                               float64
}

// Section wraps a dashboard block that may fail on its own.
type Section struct {
	Err string // non-empty when this block could not be loaded
}

// AssociationDashboard is the full view model of /associations/{id}/dashboard.
type AssociationDashboard struct {
	AssociationID uint64
	Title         string
	PeriodLabel   string
	Ranges        []RangeOption
	KPIs          []KPI

	Trend       Chart
	TrendTitle  string
	TrendState  Section
	Donors      Chart
	DonorsState Section

	Causes      []Bar
	CausesState Section

	Funnel      []Bar
	FunnelNote  string
	FunnelState Section

	Payments      []Bar
	PaymentsState Section

	Marketers      []MarketerRow
	MarketersState Section

	GeneratedIn string
	Source      string
	Cached      bool
}

// OperatorRow is one row of the platform operator-access view.
type OperatorRow struct {
	Association, Operator, Actions, LastAction string
}

// PlatformDashboard is the view model of /platform/dashboard.
type PlatformDashboard struct {
	PeriodLabel string
	Ranges      []RangeOption
	KPIs        []KPI
	Operators   []OperatorRow
	State       Section
	GeneratedIn string
	Source      string
}

// FormatInt renders n with thousands separators.
func FormatInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
	}
	for i := pre; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// FormatMoney renders minor units (2 decimals) as a compact amount: 1,234.50,
// 12.3K, 4.56M. currency may be empty for base-currency amounts.
func FormatMoney(minor int64, currency string) string {
	v := float64(minor) / 100
	var s string
	switch a := math.Abs(v); {
	case a >= 1e6:
		s = fmt.Sprintf("%.2fM", v/1e6)
	case a >= 1e4:
		s = fmt.Sprintf("%.1fK", v/1e3)
	default:
		whole := int64(v)
		frac := int64(math.Round(math.Abs(v-float64(whole)) * 100))
		s = FormatInt(whole) + "." + fmt.Sprintf("%02d", frac)
	}
	if currency != "" {
		return s + " " + currency
	}
	return s
}

// FormatPct renders a percentage with one decimal.
func FormatPct(p float64) string { return strconv.FormatFloat(p, 'f', 1, 64) + "%" }

// FormatDuration renders seconds as a short human duration.
func FormatDuration(sec float64) string {
	switch {
	case sec <= 0:
		return "—"
	case sec < 3600:
		return fmt.Sprintf("%.0f دقيقة", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%.1f ساعة", sec/3600)
	default:
		return fmt.Sprintf("%.1f يوم", sec/86400)
	}
}

// BuildChart turns a series into SVG paths in the ChartW x ChartH box.
// labels and tips must have the same length as values.
func BuildChart(values []float64, labels, tips []string, maxLabel func(float64) string) Chart {
	c := Chart{Empty: len(values) == 0}
	if c.Empty {
		return c
	}
	const padX, padTop, padBottom = 8.0, 16.0, 24.0
	maxV := 0.0
	for _, v := range values {
		maxV = math.Max(maxV, v)
	}
	if maxV == 0 {
		maxV = 1
	}
	usableW, usableH := ChartW-2*padX, ChartH-padTop-padBottom
	step := 0.0
	if len(values) > 1 {
		step = usableW / float64(len(values)-1)
	}
	var line strings.Builder
	for i, v := range values {
		x := padX + float64(i)*step
		if len(values) == 1 {
			x = ChartW / 2
		}
		y := padTop + usableH*(1-v/maxV)
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&line, "%s%.1f %.1f ", cmd, x, y)
		c.Points = append(c.Points, ChartPoint{X: x, Y: y, Label: labels[i], Tip: tips[i]})
	}
	base := padTop + usableH
	first, last := c.Points[0], c.Points[len(c.Points)-1]
	c.Line = strings.TrimSpace(line.String())
	c.Area = fmt.Sprintf("%s L%.1f %.1f L%.1f %.1f Z", c.Line, last.X, base, first.X, base)
	n := len(c.Points)
	for _, i := range []int{0, n / 4, n / 2, 3 * n / 4, n - 1} {
		if i >= 0 && i < n && (len(c.Ticks) == 0 || c.Ticks[len(c.Ticks)-1].X != c.Points[i].X) {
			c.Ticks = append(c.Ticks, ChartPoint{X: c.Points[i].X, Y: ChartH - 6, Label: c.Points[i].Label})
		}
	}
	if maxLabel != nil {
		c.MaxLabel = maxLabel(maxV)
	}
	return c
}

// ShortDate is the axis label format (day/month).
func ShortDate(t time.Time) string { return t.Format("02/01") }

func pctStyle(p float64) templ.SafeCSS {
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return templ.SafeCSS("width:" + strconv.FormatFloat(p, 'f', 1, 64) + "%")
}

func toneClass(base, tone string) string {
	if tone == "" {
		return base
	}
	return base + " " + tone
}

func f1(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
