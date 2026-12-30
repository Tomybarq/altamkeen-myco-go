//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/app/repositories/postgres"
	"github.com/altamkeen/myco/internal/orm"
)

// Needs PG migration 0017 applied (goisan migrate --store pg).
func TestAuthRepo(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	repo := postgres.NewAuthRepo(db, nil)

	id, err := repo.AssociationIDByCode(ctx, " as001 ")
	if err != nil || id <= 0 {
		t.Fatalf("AS001 = %d, %v", id, err)
	}
	for _, code := range []string{"NOPE9", "", "TOOLONGCODE1"} {
		if got, err := repo.AssociationIDByCode(ctx, code); err != nil || got != 0 {
			t.Fatalf("%q = %d, %v", code, got, err)
		}
	}

	reqID := "itest-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	ev := contracts.AuthEvent{Action: contracts.AuditLoginFailed, AssociationID: id, Reason: "bad_credentials",
		RequestID: reqID, IP: "203.0.113.9", UserAgent: "integration-test"}
	if err := repo.RecordAuthEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	count := func(assoc int64) int {
		var n int
		err := db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
			return tx.QueryRowContext(ctx, `
SELECT count(*) FROM audit_logs
 WHERE request_id = $1 AND action = $2 AND actor_scope = 'association'
   AND subject_type = 'user' AND changes->>'reason' = 'bad_credentials'
   AND ip = '203.0.113.9'::inet`, reqID, contracts.AuditLoginFailed).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(id); n != 1 {
		t.Fatalf("audit rows in own association = %d, want 1", n)
	}
	if n := count(id + 1); n != 0 {
		t.Fatalf("RLS leak: another association sees %d audit rows", n)
	}

	// Operator events need the app_platform pool; app_rw cannot write them.
	err = repo.RecordAuthEvent(ctx, contracts.AuthEvent{Action: contracts.AuditLogout, UserID: 1})
	if !errors.Is(err, contracts.ErrPlatformAuditUnavailable) {
		t.Fatalf("platform event without pool: %v", err)
	}
}
