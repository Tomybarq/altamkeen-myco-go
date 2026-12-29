package bonds

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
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

type fakeBonds struct {
	bonds  map[int64]contracts.Bond
	issued []contracts.IssueBond
	paid   []contracts.Charge
	after  *contracts.BondCursor
}

var t0 = time.Date(2026, 12, 28, 9, 30, 0, 0, time.UTC)

func newFake() *fakeBonds {
	cause := int64(1)
	return &fakeBonds{bonds: map[int64]contracts.Bond{
		10: {ID: 10, AssociationID: 1, DonorID: 5, CauseID: &cause, BondNumber: "B-000010", Channel: "web", AmountMinor: 15050, Currency: "SAR", Status: "issued", IssuedAt: t0},
		11: {ID: 11, AssociationID: 1, DonorID: 6, BondNumber: "B-000011", Channel: "pos", AmountMinor: 2000, Currency: "SAR", Status: "paid", IssuedAt: t0},
	}}
}

func (f *fakeBonds) Find(_ context.Context, a, id int64) (contracts.Bond, error) {
	b, ok := f.bonds[id]
	if !ok || b.AssociationID != a {
		return contracts.Bond{}, contracts.ErrBondNotFound
	}
	return b, nil
}
func (f *fakeBonds) FindByNumber(_ context.Context, a int64, n string) (contracts.Bond, error) {
	for _, b := range f.bonds {
		if b.BondNumber == n && b.AssociationID == a {
			return b, nil
		}
	}
	return contracts.Bond{}, contracts.ErrBondNotFound
}
func (f *fakeBonds) List(_ context.Context, _ int64, after *contracts.BondCursor, _ int) (contracts.BondPage, error) {
	f.after = after
	return contracts.BondPage{Items: []contracts.Bond{f.bonds[10], f.bonds[11]}, Next: &contracts.BondCursor{IssuedAt: t0, ID: 11}}, nil
}
func (f *fakeBonds) ForDonor(context.Context, int64, int64, int) ([]contracts.Bond, error) {
	return nil, nil
}
func (f *fakeBonds) Issue(_ context.Context, a int64, in contracts.IssueBond) (contracts.Bond, error) {
	f.issued = append(f.issued, in)
	b := contracts.Bond{ID: 12, AssociationID: a, DonorID: in.DonorID, BondNumber: "B-000012", Channel: in.Channel,
		AmountMinor: in.AmountMinor, Currency: in.Currency, Status: "issued", IssuedAt: t0}
	f.bonds[12] = b
	return b, nil
}
func (f *fakeBonds) Pay(_ context.Context, a, id int64, c contracts.Charge) (contracts.Bond, error) {
	b, ok := f.bonds[id]
	if !ok || b.AssociationID != a {
		return contracts.Bond{}, contracts.ErrBondNotFound
	}
	if b.Status != "issued" {
		return contracts.Bond{}, contracts.ErrBondState
	}
	f.paid = append(f.paid, c)
	b.Status = "paid"
	f.bonds[id] = b
	return b, nil
}

type labels struct{}

func (labels) MarketerNames(context.Context, int64, []int64) (map[int64]string, error) {
	return nil, nil
}
func (labels) CauseNames(context.Context, int64, []int64) (map[int64]string, error) {
	return map[int64]string{1: "كفالة يتيم"}, nil
}

func handlers(f *fakeBonds, params map[string]string) *Handlers {
	return &Handlers{Bonds: f, Labels: labels{}, View: renderer{},
		Param:  func(_ *http.Request, n string) string { return params[n] },
		NewRef: func() string { return "ref-1" }}
}

func do(h http.HandlerFunc, method, target string, form url.Values) *httptest.ResponseRecorder {
	body := strings.NewReader("")
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestListRendersRowsAndNextPage(t *testing.T) {
	f := newFake()
	rec := do(handlers(f, map[string]string{"association": "1"}).List, http.MethodGet, "/associations/1/bonds", nil)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	next := "?after=" + url.QueryEscape(encodeCursor(contracts.BondCursor{IssuedAt: t0, ID: 11}))
	for _, want := range []string{"B-000010", "150.50 SAR", "كفالة يتيم", "تبرع عام", "صادر", "مدفوع", "2026-12-28 12:30", next} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	do(handlers(f, map[string]string{"association": "1"}).List, http.MethodGet, "/associations/1/bonds"+next, nil)
	if f.after == nil || f.after.ID != 11 || !f.after.IssuedAt.Equal(t0) {
		t.Fatalf("cursor not passed: %+v", f.after)
	}
}

func TestSearchByNumberRedirects(t *testing.T) {
	rec := do(handlers(newFake(), map[string]string{"association": "1"}).List, http.MethodGet, "/associations/1/bonds?number=B-000011", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/associations/1/bonds/11" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestOtherTenantBondIs404(t *testing.T) {
	rec := do(handlers(newFake(), map[string]string{"association": "2", "bond": "10"}).Show, http.MethodGet, "/x", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestIssueValidatesAndRedirects(t *testing.T) {
	f := newFake()
	h := handlers(f, map[string]string{"association": "1"})
	bad := do(h.Issue, http.MethodPost, "/associations/1/bonds", url.Values{"donor_id": {"5"}, "amount": {"0"}, "channel": {"web"}, "currency": {"SAR"}})
	if bad.Code != http.StatusUnprocessableEntity || len(f.issued) != 0 {
		t.Fatalf("zero amount must be rejected, got %d", bad.Code)
	}
	ok := do(h.Issue, http.MethodPost, "/associations/1/bonds", url.Values{"donor_id": {"5"}, "cause_id": {"1"}, "amount": {"١٥٠٫٥"}, "channel": {"web"}, "currency": {"SAR"}})
	if ok.Code != http.StatusSeeOther || ok.Header().Get("Location") != "/associations/1/bonds/12?done=issued" {
		t.Fatalf("got %d %q", ok.Code, ok.Header().Get("Location"))
	}
	if in := f.issued[0]; in.AmountMinor != 15050 || in.CauseID == nil || *in.CauseID != 1 {
		t.Fatalf("issued %+v", in)
	}
}

func TestPayOnceThenConflict(t *testing.T) {
	f := newFake()
	h := handlers(f, map[string]string{"association": "1", "bond": "10"})
	first := do(h.Pay, http.MethodPost, "/associations/1/bonds/10/pay", url.Values{"method": {"mada"}})
	if first.Code != http.StatusSeeOther || len(f.paid) != 1 || f.paid[0].Method != "mada" {
		t.Fatalf("first pay: %d %+v", first.Code, f.paid)
	}
	second := do(h.Pay, http.MethodPost, "/associations/1/bonds/10/pay", url.Values{"method": {"mada"}})
	if second.Code != http.StatusConflict || len(f.paid) != 1 {
		t.Fatalf("second pay must conflict, got %d", second.Code)
	}
	if bad := do(h.Pay, http.MethodPost, "/x", url.Values{"method": {"bitcoin"}}); bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown method: %d", bad.Code)
	}
}

func TestParseMinor(t *testing.T) {
	cases := map[string]int64{"150": 15000, "150.5": 15050, "1,500.25": 150025, "١٥٠٫٧٥": 15075, "0.01": 1}
	for in, want := range cases {
		if got, err := ParseMinor(in); err != nil || got != want {
			t.Errorf("ParseMinor(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-5", "1.234", "abc", ".5"} {
		if _, err := ParseMinor(in); err == nil {
			t.Errorf("ParseMinor(%q) should fail", in)
		}
	}
}
