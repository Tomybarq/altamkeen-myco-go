// Package bonds serves the OLTP bond pages: list (keyset), lookup by number,
// show, issue and pay. It talks only to contracts.BondRepository (Postgres,
// RLS per association) and contracts.LabelDirectory; it never touches
// analytics, so a slow dashboard can never slow a payment.
package bonds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

// Handlers serves the bond pages.
type Handlers struct {
	Bonds  contracts.BondRepository
	Labels contracts.LabelDirectory // optional: cause names
	View   Renderer
	Log    *slog.Logger
	// Param returns a URL parameter (chi.URLParam in production).
	Param func(r *http.Request, name string) string
	// NewRef returns the provider reference for a manual payment.
	NewRef func() string
}

const pageSize = 25

// riyadh is UTC+3 all year (no DST); fixed so Windows needs no tzdata.
var riyadh = time.FixedZone("AST", 3*3600)

var (
	statusNames = map[string]string{"issued": "صادر", "paid": "مدفوع", "cancelled": "ملغى", "refunded": "مسترد"}
	channels    = []views.Option{{Value: "web", Label: "الموقع"}, {Value: "mobile", Label: "التطبيق"}, {Value: "pos", Label: "نقطة بيع"},
		{Value: "field", Label: "ميداني"}, {Value: "bank_transfer", Label: "تحويل بنكي"}, {Value: "api", Label: "API"}}
	currencies = []string{"SAR", "YER", "USD", "AED", "KWD", "EUR"}
	methods    = []views.Option{{Value: "mada", Label: "مدى"}, {Value: "card", Label: "بطاقة"}, {Value: "apple_pay", Label: "Apple Pay"},
		{Value: "stc_pay", Label: "STC Pay"}, {Value: "sadad", Label: "سداد"}, {Value: "bank_transfer", Label: "تحويل بنكي"},
		{Value: "cash", Label: "نقداً"}, {Value: "wallet", Label: "محفظة"}}
)

func (h *Handlers) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

func (h *Handlers) assoc(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(h.Param(r, "association"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

func base(assoc int64) string { return fmt.Sprintf("/associations/%d/bonds", assoc) }

// List handles GET /associations/{association}/bonds[?after=...][?number=...].
func (h *Handlers) List(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	assoc, ok := h.assoc(w, r)
	if !ok {
		return
	}
	p := views.BondListPage{
		AssociationID: toUint64(assoc), NewHref: base(assoc) + "/new",
		DashHref: fmt.Sprintf("/associations/%d/dashboard", assoc),
	}
	if n := strings.TrimSpace(r.URL.Query().Get("number")); n != "" {
		p.Search = n
		b, err := h.Bonds.FindByNumber(r.Context(), assoc, n)
		switch {
		case err == nil:
			http.Redirect(w, r, fmt.Sprintf("%s/%d", base(assoc), b.ID), http.StatusSeeOther)
			return
		case errors.Is(err, contracts.ErrBondNotFound):
			p.Error = "لا يوجد سند بهذا الرقم."
		default:
			h.View.Error(w, r, err)
			return
		}
	}
	var after *contracts.BondCursor
	if a := r.URL.Query().Get("after"); a != "" {
		c, err := decodeCursor(a)
		if err != nil {
			http.Error(w, "bad cursor", http.StatusBadRequest)
			return
		}
		after = &c
		p.FirstHref = base(assoc)
	}
	page, err := h.Bonds.List(r.Context(), assoc, after, pageSize)
	if err != nil {
		h.View.Error(w, r, err)
		return
	}
	causes := h.causeNames(r.Context(), assoc, page.Items)
	for _, b := range page.Items {
		p.Rows = append(p.Rows, row(assoc, b, causes))
	}
	if page.Next != nil {
		p.NextHref = base(assoc) + "?after=" + url.QueryEscape(encodeCursor(*page.Next))
	}
	p.GeneratedIn = fmt.Sprintf("حُسبت في %d ms", time.Since(start).Milliseconds())
	h.render(w, r, http.StatusOK, views.BondListView(p))
}

// Show handles GET /associations/{association}/bonds/{bond}.
func (h *Handlers) Show(w http.ResponseWriter, r *http.Request) {
	assoc, ok := h.assoc(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(h.Param(r, "bond"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	b, err := h.Bonds.Find(r.Context(), assoc, id)
	if errors.Is(err, contracts.ErrBondNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.View.Error(w, r, err)
		return
	}
	flash := ""
	switch r.URL.Query().Get("done") {
	case "issued":
		flash = "تم إصدار السند."
	case "paid":
		flash = "تم تسجيل الدفع."
	}
	h.render(w, r, http.StatusOK, views.BondShowView(h.showPage(r.Context(), assoc, b, flash, "")))
}

func (h *Handlers) showPage(ctx context.Context, assoc int64, b contracts.Bond, flash, errMsg string) views.BondShowPage {
	return views.BondShowPage{
		AssociationID: toUint64(assoc), Bond: row(assoc, b, h.causeNames(ctx, assoc, []contracts.Bond{b})),
		BackHref: base(assoc), PayAction: fmt.Sprintf("%s/%d/pay", base(assoc), b.ID),
		CanPay: b.Status == "issued", Methods: methods, Flash: flash, Error: errMsg,
	}
}

// New handles GET /associations/{association}/bonds/new.
func (h *Handlers) New(w http.ResponseWriter, r *http.Request) {
	assoc, ok := h.assoc(w, r)
	if !ok {
		return
	}
	h.render(w, r, http.StatusOK, views.BondFormView(formPage(assoc, url.Values{}, "")))
}

// Issue handles POST /associations/{association}/bonds.
func (h *Handlers) Issue(w http.ResponseWriter, r *http.Request) {
	assoc, ok := h.assoc(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	in, msg := parseIssue(r.PostForm)
	if msg != "" {
		h.render(w, r, http.StatusUnprocessableEntity, views.BondFormView(formPage(assoc, r.PostForm, msg)))
		return
	}
	b, err := h.Bonds.Issue(r.Context(), assoc, in)
	if errors.Is(err, contracts.ErrInvalidBond) {
		h.render(w, r, http.StatusUnprocessableEntity, views.BondFormView(formPage(assoc, r.PostForm, "تعذّر إصدار السند: تحقّق من المتبرع والمشروع والمبلغ.")))
		return
	}
	if err != nil {
		h.log().ErrorContext(r.Context(), "issue bond failed", slog.Int64("association", assoc), slog.String("error", err.Error()))
		h.render(w, r, http.StatusUnprocessableEntity, views.BondFormView(formPage(assoc, r.PostForm, "تعذّر إصدار السند. تحقّق من أن المتبرع والمشروع يتبعان هذه الجمعية.")))
		return
	}
	http.Redirect(w, r, fmt.Sprintf("%s/%d?done=issued", base(assoc), b.ID), http.StatusSeeOther)
}

// Pay handles POST /associations/{association}/bonds/{bond}/pay.
func (h *Handlers) Pay(w http.ResponseWriter, r *http.Request) {
	assoc, ok := h.assoc(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(h.Param(r, "bond"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	method := r.PostForm.Get("method")
	if !validMethod(method) {
		http.Error(w, "unknown payment method", http.StatusUnprocessableEntity)
		return
	}
	ref := fmt.Sprintf("manual-%d-%d", id, time.Now().UnixNano())
	if h.NewRef != nil {
		ref = h.NewRef()
	}
	_, err = h.Bonds.Pay(r.Context(), assoc, id, contracts.Charge{Method: method, Provider: "manual", ProviderRef: ref})
	switch {
	case err == nil:
		http.Redirect(w, r, fmt.Sprintf("%s/%d?done=paid", base(assoc), id), http.StatusSeeOther)
	case errors.Is(err, contracts.ErrBondNotFound):
		http.NotFound(w, r)
	case errors.Is(err, contracts.ErrBondState):
		b, ferr := h.Bonds.Find(r.Context(), assoc, id)
		if ferr != nil {
			h.View.Error(w, r, ferr)
			return
		}
		h.render(w, r, http.StatusConflict, views.BondShowView(h.showPage(r.Context(), assoc, b, "", "لا يمكن دفع هذا السند في حالته الحالية.")))
	default:
		h.View.Error(w, r, err)
	}
}

func (h *Handlers) render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	if err := h.View.Render(w, r, status, c); err != nil {
		h.View.Error(w, r, err)
	}
}

func (h *Handlers) causeNames(ctx context.Context, assoc int64, bs []contracts.Bond) map[int64]string {
	if h.Labels == nil {
		return nil
	}
	seen := map[int64]bool{}
	var ids []int64
	for _, b := range bs {
		if b.CauseID != nil && !seen[*b.CauseID] {
			seen[*b.CauseID] = true
			ids = append(ids, *b.CauseID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	lctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	names, err := h.Labels.CauseNames(lctx, assoc, ids)
	if err != nil {
		h.log().WarnContext(ctx, "cause names unavailable", slog.String("error", err.Error()))
		return nil
	}
	return names
}

func row(assoc int64, b contracts.Bond, causes map[int64]string) views.BondRow {
	st := statusNames[b.Status]
	if st == "" {
		st = b.Status
	}
	ch := b.Channel
	for _, o := range channels {
		if o.Value == b.Channel {
			ch = o.Label
		}
	}
	cause := "تبرع عام"
	if b.CauseID != nil {
		cause = causes[*b.CauseID]
		if cause == "" {
			cause = fmt.Sprintf("مشروع #%d", *b.CauseID)
		}
	}
	paid := "—"
	if b.PaidAt != nil {
		paid = b.PaidAt.In(riyadh).Format("2006-01-02 15:04")
	}
	return views.BondRow{
		Number: b.BondNumber, Amount: formatAmount(b.AmountMinor, b.Currency), Status: st, StatusKey: b.Status,
		Channel: ch, Issued: b.IssuedAt.In(riyadh).Format("2006-01-02 15:04"), Paid: paid, Cause: cause,
		Donor: fmt.Sprintf("متبرع #%d", b.DonorID), Href: fmt.Sprintf("%s/%d", base(assoc), b.ID),
	}
}

func formatAmount(minor int64, ccy string) string {
	return views.FormatInt(minor/100) + "." + fmt.Sprintf("%02d", abs(minor%100)) + " " + ccy
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func validMethod(m string) bool {
	for _, o := range methods {
		if o.Value == m {
			return true
		}
	}
	return false
}

func formPage(assoc int64, v url.Values, msg string) views.BondFormPage {
	ch := v.Get("channel")
	if ch == "" {
		ch = "web"
	}
	ccy := v.Get("currency")
	if ccy == "" {
		ccy = "SAR"
	}
	p := views.BondFormPage{
		AssociationID: toUint64(assoc), Action: base(assoc), BackHref: base(assoc),
		DonorID: v.Get("donor_id"), CauseID: v.Get("cause_id"), MarketerID: v.Get("marketer_id"), Amount: v.Get("amount"),
		Error: msg,
	}
	for _, o := range channels {
		o.Selected = o.Value == ch
		p.Channels = append(p.Channels, o)
	}
	for _, c := range currencies {
		p.Currencies = append(p.Currencies, views.Option{Value: c, Label: c, Selected: c == ccy})
	}
	return p
}

// parseIssue validates the form; it returns an Arabic message on bad input.
func parseIssue(v url.Values) (contracts.IssueBond, string) {
	var in contracts.IssueBond
	donor, err := strconv.ParseInt(strings.TrimSpace(v.Get("donor_id")), 10, 64)
	if err != nil || donor <= 0 {
		return in, "رقم المتبرع غير صالح."
	}
	in.DonorID = donor
	optID := func(key string) (*int64, bool) {
		s := strings.TrimSpace(v.Get(key))
		if s == "" {
			return nil, true
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return nil, false
		}
		return &n, true
	}
	var ok bool
	if in.CauseID, ok = optID("cause_id"); !ok {
		return in, "رقم المشروع غير صالح."
	}
	if in.MarketerID, ok = optID("marketer_id"); !ok {
		return in, "رقم المسوّق غير صالح."
	}
	amt, err := ParseMinor(v.Get("amount"))
	if err != nil {
		return in, "المبلغ غير صالح (مثال: 150.00)."
	}
	in.AmountMinor = amt
	in.Channel = v.Get("channel")
	valid := false
	for _, o := range channels {
		valid = valid || o.Value == in.Channel
	}
	if !valid {
		return in, "القناة غير معروفة."
	}
	in.Currency = v.Get("currency")
	valid = false
	for _, c := range currencies {
		valid = valid || c == in.Currency
	}
	if !valid {
		return in, "العملة غير مدعومة."
	}
	return in, ""
}

// ParseMinor turns "150", "150.5" or "1,500.25" into minor units (2 decimals).
// Arabic-Indic digits are accepted. It rejects zero, negatives and >2 decimals.
func ParseMinor(s string) (int64, error) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r >= '٠' && r <= '٩':
			return '0' + (r - '٠')
		case r == '٫':
			return '.'
		case r == ',' || r == '٬' || r == ' ':
			return -1
		}
		return r
	}, s))
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 2 {
		return 0, errors.New("bad amount")
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w < 0 || w > 1_000_000_000 {
		return 0, errors.New("bad amount")
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil || f < 0 {
		return 0, errors.New("bad amount")
	}
	v := w*100 + f
	if v <= 0 {
		return 0, errors.New("bad amount")
	}
	return v, nil
}

func encodeCursor(c contracts.BondCursor) string {
	return strconv.FormatInt(c.IssuedAt.UnixNano(), 10) + "_" + strconv.FormatInt(c.ID, 10)
}

func decodeCursor(s string) (contracts.BondCursor, error) {
	ts, id, ok := strings.Cut(s, "_")
	if !ok {
		return contracts.BondCursor{}, errors.New("bad cursor")
	}
	n, err1 := strconv.ParseInt(ts, 10, 64)
	i, err2 := strconv.ParseInt(id, 10, 64)
	if err1 != nil || err2 != nil || i <= 0 {
		return contracts.BondCursor{}, errors.New("bad cursor")
	}
	return contracts.BondCursor{IssuedAt: time.Unix(0, n).UTC(), ID: i}, nil
}
