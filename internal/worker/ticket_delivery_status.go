package worker

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	emailStatusPending    = "PENDING"
	emailStatusSent       = "SENT"
	emailStatusFailed     = "FAILED"
	emailStatusDeadLetter = "DEAD_LETTER"
	maxEmailRetryAttempts = 5
)

// Both the initial delivery pool and the locked retry transaction execute these updates.
type emailStatusExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (p *postgresTicketDeliveryStore) markTicketEmailSent(ctx context.Context, saleID string) error {
	return recordEmailSent(ctx, p.db, saleID)
}

func (p *postgresTicketDeliveryStore) markTicketEmailFailed(ctx context.Context, saleID string, sendErr error) error {
	return recordEmailFailure(ctx, p.db, saleID, 1, sendErr.Error())
}

func recordEmailSent(ctx context.Context, db emailStatusExecer, saleID string) error {
	_, err := db.Exec(ctx, `
		UPDATE email_notifications
		SET status = $2,
		    error_message = NULL,
		    sent_at = NOW(),
		    next_retry_at = NOW(),
		    updated_at = NOW()
		WHERE sale_id = $1
	`, saleID, emailStatusSent)
	if err != nil {
		return err
	}

	_, err = db.Exec(ctx, `
		UPDATE issued_tickets
		SET emailed_at = NOW()
		WHERE sale_id = $1
	`, saleID)
	return err
}

func recordEmailFailure(ctx context.Context, db emailStatusExecer, saleID string, attempt int, reason string) error {
	nextAttempts, status, nextRetryAt := emailRetryState(attempt)

	_, err := db.Exec(ctx, `
		UPDATE email_notifications
		SET status = $2,
		    attempts = attempts + 1,
		    error_message = $3,
		    next_retry_at = $4,
		    updated_at = NOW()
		WHERE sale_id = $1
	`, saleID, status, trimEmailError(reason), nextRetryAt)
	if err == nil && status == emailStatusDeadLetter {
		slog.WarnContext(ctx, "email notification moved to dead letter", "sale_id", saleID, "attempts", nextAttempts)
	}
	return err
}
