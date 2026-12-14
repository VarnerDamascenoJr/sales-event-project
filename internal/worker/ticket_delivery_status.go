package worker

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

const (
	emailStatusPending    = "PENDING"
	emailStatusSent       = "SENT"
	emailStatusFailed     = "FAILED"
	emailStatusDeadLetter = "DEAD_LETTER"
	maxEmailRetryAttempts = 5
)

func (p *postgresTicketDeliveryStore) markTicketEmailSent(ctx context.Context, saleID string) error {
	_, err := p.db.Exec(ctx, `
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

	_, err = p.db.Exec(ctx, `
		UPDATE issued_tickets
		SET emailed_at = NOW()
		WHERE sale_id = $1
	`, saleID)
	return err
}

func (p *postgresTicketDeliveryStore) markTicketEmailFailed(ctx context.Context, saleID string, sendErr error) error {
	nextAttempts, status, nextRetryAt := emailRetryState(1)

	_, err := p.db.Exec(ctx, `
		UPDATE email_notifications
		SET status = $2,
		    attempts = attempts + 1,
		    error_message = $3,
		    next_retry_at = $4,
		    updated_at = NOW()
		WHERE sale_id = $1
	`, saleID, status, trimEmailError(sendErr.Error()), nextRetryAt)
	if err == nil && status == emailStatusDeadLetter {
		slog.Warn("email notification moved to dead letter", "sale_id", saleID, "attempts", nextAttempts)
	}
	return err
}

func markTicketEmailSentTx(ctx context.Context, tx pgx.Tx, saleID string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE email_notifications
		SET status = $2,
		    error_message = NULL,
		    sent_at = NOW(),
		    next_retry_at = NOW(),
		    updated_at = NOW()
		WHERE sale_id = $1
	`, saleID, emailStatusSent); err != nil {
		return err
	}

	_, err := tx.Exec(ctx, `
		UPDATE issued_tickets
		SET emailed_at = NOW()
		WHERE sale_id = $1
	`, saleID)
	return err
}
