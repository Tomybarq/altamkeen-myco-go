//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/app/repositories/postgres"
	"github.com/altamkeen/myco/internal/orm"
)

// Run against the bench database as app_rw (never a superuser: RLS must apply):
//
//	$env:PG_DSN = "postgres://app_rw:rw@127.0.0.1:5432/altamkeen?sslmode=disable"
//	go test -tags integration -v ./app/repositories/postgres/
//
// The test writes 2 bonds and 1 payment into association 1 (bench data only).
func openDB(t *testing.T) *orm.DB {
	t.Helper()
	dsn := os.Getenv("PG_DSN")
	if dsn == "" {
		t.Skip("PG_DSN not set")
	}
	db, err := orm.Open(context.Background(), dsn, 4, 4, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var (
		user   string
		bypass bool
		super  bool
	)
	if err := db.QueryRow(`SELECT current_user, rolbypassrls, rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&user, &bypass, &super); err != nil {
		t.Fatal(err)
	}
	if bypass || super {
		t.Fatalf("connect as app_rw, not %s (RLS would not be tested)", user)
	}
	return db
}

func TestTenantFailsClosed(t *testing.T) {
	db := openDB(t)
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM (SELECT 1 FROM donation_bonds LIMIT 10) s`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("without app.association_id RLS must return 0 rows, got %d", n)
	}
	if err := db.TenantTx(context.Background(), 0, func(*orm.Tx) error { return nil }); !errors.Is(err, orm.ErrNoTenant) {
		t.Fatalf("want ErrNoTenant, got %v", err)
	}
}

func TestBondsLifecycle(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	const assoc = int64(1)
	repo := postgres.NewBondRepo(db)

	var donorID, causeID int64
	var currency string
	err := db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM donors WHERE association_id = $1 ORDER BY id LIMIT 1`, assoc).Scan(&donorID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id FROM donation_causes WHERE association_id = $1 ORDER BY id LIMIT 1`, assoc).Scan(&causeID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT default_currency FROM associations WHERE id = $1`, assoc).Scan(&currency)
	})
	if err != nil {
		t.Fatalf("seed lookup: %v", err)
	}
	currency = strings.TrimSpace(currency)

	start := time.Now()
	b1, err := repo.Issue(ctx, assoc, contracts.IssueBond{DonorID: donorID, CauseID: &causeID,
		Channel: "web", AmountMinor: 5000, Currency: currency})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	t.Logf("issue: %s in %v", b1.BondNumber, time.Since(start))
	b2, err := repo.Issue(ctx, assoc, contracts.IssueBond{DonorID: donorID, Channel: "api",
		AmountMinor: 3000, Currency: currency,
		Items: []contracts.Allocation{{CauseID: causeID, AmountMinor: 1000}, {CauseID: causeID, AmountMinor: 2000}}})
	if err != nil {
		t.Fatalf("issue with items: %v", err)
	}
	if seq(t, b2.BondNumber) != seq(t, b1.BondNumber)+1 {
		t.Fatalf("bond numbers not gapless: %s then %s", b1.BondNumber, b2.BondNumber)
	}

	if _, err := repo.Issue(ctx, assoc, contracts.IssueBond{DonorID: donorID, Channel: "web", AmountMinor: 100, Currency: currency,
		Items: []contracts.Allocation{{CauseID: causeID, AmountMinor: 99}}}); !errors.Is(err, contracts.ErrInvalidBond) {
		t.Fatalf("items not summing to amount must fail validation, got %v", err)
	}

	start = time.Now()
	paid, err := repo.Pay(ctx, assoc, b1.ID, contracts.Charge{Method: "mada", Provider: "moyasar", ProviderRef: "it_" + b1.PublicID})
	if err != nil {
		t.Fatalf("pay: %v", err)
	}
	t.Logf("pay: %v", time.Since(start))
	if paid.Status != "paid" || paid.PaidAt == nil {
		t.Fatalf("pay: status %s", paid.Status)
	}
	if _, err := repo.Pay(ctx, assoc, b1.ID, contracts.Charge{Method: "mada", Provider: "moyasar"}); !errors.Is(err, contracts.ErrBondState) {
		t.Fatalf("paying twice must be ErrBondState, got %v", err)
	}

	got, err := repo.FindByNumber(ctx, assoc, b1.BondNumber)
	if err != nil || got.ID != b1.ID || got.Status != "paid" {
		t.Fatalf("find by number: %+v %v", got, err)
	}
	if _, err := repo.Find(ctx, assoc+1, b1.ID); !errors.Is(err, contracts.ErrBondNotFound) {
		t.Fatalf("another association must not see the bond (RLS), got %v", err)
	}

	page, err := repo.List(ctx, assoc, nil, 50)
	if err != nil || len(page.Items) == 0 || page.Items[0].ID != b2.ID || page.Next == nil {
		t.Fatalf("list first page: %d items, next=%v, err=%v", len(page.Items), page.Next, err)
	}
	page2, err := repo.List(ctx, assoc, page.Next, 50)
	if err != nil || len(page2.Items) == 0 {
		t.Fatalf("list second page: %v", err)
	}
	last := page.Items[len(page.Items)-1]
	if f := page2.Items[0]; !f.IssuedAt.Before(last.IssuedAt) && !(f.IssuedAt.Equal(last.IssuedAt) && f.ID < last.ID) {
		t.Fatalf("keyset overlap between pages")
	}

	hist, err := repo.ForDonor(ctx, assoc, donorID, 20)
	if err != nil || len(hist) == 0 {
		t.Fatalf("donor history: %d, %v", len(hist), err)
	}

	names, err := postgres.NewLabels(db).CauseNames(ctx, assoc, []int64{causeID})
	if err != nil || names[causeID] == "" {
		t.Fatalf("cause names: %v %v", names, err)
	}
}

func seq(t *testing.T, number string) int64 {
	t.Helper()
	i := strings.LastIndex(number, "-")
	n, err := strconv.ParseInt(number[i+1:], 10, 64)
	if err != nil {
		t.Fatalf("bond number %q: %v", number, err)
	}
	return n
}
