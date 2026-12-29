package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/altamkeen/myco/app/contracts"
)

type memStore struct {
	mu   sync.Mutex
	m    map[string][]byte
	fail bool
}

func (s *memStore) Get(_ context.Context, k string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return nil, false, errors.New("redis down")
	}
	v, ok := s.m[k]
	return v, ok, nil
}

func (s *memStore) Set(_ context.Context, k string, v []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("redis down")
	}
	s.m[k] = v
	return nil
}

// fakeRepo implements only what the tests call; other methods panic (nil embed).
type fakeRepo struct {
	contracts.AnalyticsRepository
	calls atomic.Int64
}

func (f *fakeRepo) BondFunnel(_ context.Context, q contracts.RangeQuery) (contracts.BondFunnel, error) {
	f.calls.Add(1)
	return contracts.BondFunnel{Issued: q.AssociationID * 10, Paid: 7}, nil
}

func (f *fakeRepo) DailyDonations(_ context.Context, q contracts.RangeQuery) ([]contracts.DonationPoint, error) {
	f.calls.Add(1)
	return []contracts.DonationPoint{{Day: q.From, Currency: "SAR", Channel: "web", Bonds: 3, AmountMinor: 900}}, nil
}

func setup() (*Repo, *fakeRepo, *memStore) {
	f := &fakeRepo{}
	s := &memStore{m: map[string][]byte{}}
	return New(f, s), f, s
}

func rq(assoc uint64, to time.Time) contracts.RangeQuery {
	return contracts.RangeQuery{AssociationID: assoc, From: to.AddDate(0, -1, 0), To: to}
}

func TestReadThroughAndMinuteBuckets(t *testing.T) {
	r, f, _ := setup()
	ctx := context.Background()
	base := time.Date(2026, 12, 29, 1, 40, 5, 0, time.UTC)
	a, err := r.BondFunnel(ctx, rq(1, base))
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.BondFunnel(ctx, rq(1, base.Add(40*time.Second))) // same minute
	if err != nil {
		t.Fatal(err)
	}
	if f.calls.Load() != 1 || a != b || a.Issued != 10 {
		t.Fatalf("want 1 store call and equal results, got %d calls, %+v vs %+v", f.calls.Load(), a, b)
	}
	pts, err := r.DailyDonations(ctx, rq(1, base))
	if err != nil || len(pts) != 1 || pts[0].AmountMinor != 900 {
		t.Fatalf("slice round trip: %+v %v", pts, err)
	}
	pts2, _ := r.DailyDonations(ctx, rq(1, base))
	if !pts2[0].Day.Equal(pts[0].Day) {
		t.Fatalf("time round trip changed: %v vs %v", pts2[0].Day, pts[0].Day)
	}
	if h, m, _ := r.Stats(); h != 2 || m != 2 {
		t.Fatalf("stats hits=%d misses=%d", h, m)
	}
}

func TestTenantIsolation(t *testing.T) {
	r, f, _ := setup()
	ctx := context.Background()
	now := time.Now()
	a1, _ := r.BondFunnel(ctx, rq(1, now))
	a2, _ := r.BondFunnel(ctx, rq(2, now))
	if f.calls.Load() != 2 || a1.Issued == a2.Issued {
		t.Fatalf("associations must not share entries: %+v %+v", a1, a2)
	}
}

func TestValidationBeforeCache(t *testing.T) {
	r, f, s := setup()
	ctx := context.Background()
	if _, err := r.BondFunnel(ctx, rq(0, time.Now())); !errors.Is(err, contracts.ErrAssociationRequired) {
		t.Fatalf("want ErrAssociationRequired, got %v", err)
	}
	t0 := time.Date(2026, 1, 1, 10, 0, 10, 0, time.UTC)
	q := contracts.RangeQuery{AssociationID: 1, From: t0, To: t0.Add(20 * time.Second)}
	if _, err := r.BondFunnel(ctx, q); !errors.Is(err, contracts.ErrInvalidRange) {
		t.Fatalf("sub-minute range must be rejected, got %v", err)
	}
	if f.calls.Load() != 0 || len(s.m) != 0 {
		t.Fatal("invalid requests must not reach the store or create keys")
	}
}

func TestFailOpen(t *testing.T) {
	r, f, s := setup()
	s.fail = true
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.BondFunnel(ctx, rq(1, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, e := r.Stats(); f.calls.Load() != 3 || e == 0 {
		t.Fatalf("Redis down must fall through to the store: calls=%d storeErrors=%d", f.calls.Load(), e)
	}
}

func TestSingleflight(t *testing.T) {
	f := &slowRepo{}
	r := New(f, &memStore{m: map[string][]byte{}})
	ctx := context.Background()
	q := rq(1, time.Now())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = r.BondFunnel(ctx, q) }()
	}
	wg.Wait()
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("8 concurrent misses must reach the store once, got %d", n)
	}
}

type slowRepo struct {
	contracts.AnalyticsRepository
	calls atomic.Int64
}

func (s *slowRepo) BondFunnel(context.Context, contracts.RangeQuery) (contracts.BondFunnel, error) {
	s.calls.Add(1)
	time.Sleep(50 * time.Millisecond)
	return contracts.BondFunnel{Issued: 1}, nil
}
