package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/altamkeen/myco/internal/orm"
)

// EventNamespace is the UUIDv5 namespace for deterministic outbox event ids
// (docs/04-ingest-pipeline, ADR-0003). The backfill tool must use the same
// value, or live and backfilled events will not de-duplicate. Never change it.
var EventNamespace = uuid.MustParse("3b6f2a51-7c1e-4d8a-9f40-5e2c8b1a6d73")

// eventID returns UUIDv5(ns, "{aggregate}:{id}:{discriminator}").
func eventID(aggregate string, id int64, discriminator string) uuid.UUID {
	return uuid.NewSHA1(EventNamespace, fmt.Appendf(nil, "%s:%d:%s", aggregate, id, discriminator))
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

type allocationJSON struct {
	CauseID     int64 `json:"cause_id"`
	AmountMinor int64 `json:"amount_minor"`
}

// bondEvent is the flat bond.v1 payload (contracts/events/bond.v1.schema.json).
type bondEvent struct {
	SchemaVersion int              `json:"schema_version"`
	EventID       string           `json:"event_id"`
	EventType     string           `json:"event_type"`
	EventAt       string           `json:"event_at"`
	AssociationID int64            `json:"association_id"`
	BondID        int64            `json:"bond_id"`
	IssuedAt      string           `json:"issued_at"`
	DonorID       int64            `json:"donor_id"`
	CauseID       *int64           `json:"cause_id"`
	MarketerID    *int64           `json:"marketer_id"`
	Channel       string           `json:"channel"`
	Currency      string           `json:"currency"`
	AmountMinor   int64            `json:"amount_minor"`
	Allocations   []allocationJSON `json:"allocations"`
}

// paymentEvent is the flat payment.v1 payload.
type paymentEvent struct {
	SchemaVersion int    `json:"schema_version"`
	EventID       string `json:"event_id"`
	EventType     string `json:"event_type"`
	EventAt       string `json:"event_at"`
	AssociationID int64  `json:"association_id"`
	PaymentID     int64  `json:"payment_id"`
	BondID        int64  `json:"bond_id"`
	Kind          string `json:"kind"`
	Method        string `json:"method"`
	Provider      string `json:"provider"`
	Status        string `json:"status"`
	Currency      string `json:"currency"`
	AmountMinor   int64  `json:"amount_minor"`
}

const insertOutbox = `INSERT INTO outbox_events
  (event_id, association_id, aggregate_type, aggregate_id, event_type, payload)
VALUES ($1, $2, $3, $4, $5, $6::jsonb)`

func writeOutbox(ctx context.Context, tx *orm.Tx, id uuid.UUID, assoc int64,
	aggregate string, aggregateID int64, eventType string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("outbox: encode %s: %w", eventType, err)
	}
	if _, err := tx.ExecContext(ctx, insertOutbox, id.String(), assoc, aggregate,
		aggregateID, eventType, string(body)); err != nil {
		return fmt.Errorf("outbox: insert %s: %w", eventType, err)
	}
	return nil
}
