package worker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/skip2/go-qrcode"
	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/events"
	"github.com/varner/sales-event-project/internal/metrics"
	"github.com/varner/sales-event-project/internal/notification"
	"github.com/varner/sales-event-project/internal/observability"
	"go.opentelemetry.io/otel/attribute"
)

func (p *TicketDeliveryProcessor) RunEmailRetries(ctx context.Context, interval time.Duration, batchSize int) {
	if interval <= 0 {
		slog.Warn("email retry worker disabled because interval is not positive", "interval", interval)
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := p.RetryFailedEmails(ctx, batchSize); err != nil {
			slog.Error("email retry batch failed", "error", err)
		}

		select {
		case <-ctx.Done():
			slog.Info("email retry worker stopped")
			return
		case <-ticker.C:
		}
	}
}

func (p *TicketDeliveryProcessor) RetryFailedEmails(ctx context.Context, batchSize int) error {
	tx, err := p.retryDB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	rows, err := tx.Query(ctx, `
		SELECT en.sale_id, en.attempts, s.request_id, s.correlation_id, s.transaction_id
		FROM email_notifications en
		JOIN sales s ON s.id = en.sale_id
		WHERE en.status = $1
		  AND en.next_retry_at <= NOW()
		  AND en.attempts < $2
		ORDER BY en.updated_at ASC
		LIMIT $3
		FOR UPDATE OF en SKIP LOCKED
	`, emailStatusFailed, maxEmailRetryAttempts, batchSize)
	if err != nil {
		return err
	}

	pending := make([]pendingEmailRetry, 0, batchSize)
	for rows.Next() {
		var retry pendingEmailRetry
		if err := rows.Scan(
			&retry.SaleID,
			&retry.Attempts,
			&retry.Metadata.RequestID,
			&retry.Metadata.CorrelationID,
			&retry.Metadata.TransactionID,
		); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, retry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, retry := range pending {
		retryCtx := ctx
		if retry.Metadata != (correlation.Metadata{}) {
			retryCtx = correlation.ContextWithMetadata(retryCtx, retry.Metadata)
		}
		retryCtx, retrySpan := observability.StartBusinessSpan(retryCtx, "email.retry",
			attribute.String("sale.id", retry.SaleID),
			attribute.Int("email.retry.attempts", retry.Attempts+1),
		)
		var retryErr error

		email, err := p.loadRetryTicketEmail(retryCtx, tx, retry.SaleID)
		if err != nil {
			retryErr = err
			if markErr := p.markRetryFailed(retryCtx, tx, retry, err.Error()); markErr != nil {
				observability.EndSpan(retrySpan, markErr)
				return markErr
			}
			metrics.TicketDeliveryTotal.WithLabelValues("retry_failed").Inc()
			observability.EndSpan(retrySpan, retryErr)
			continue
		}

		emailCtx, emailSpan := observability.StartBusinessSpan(retryCtx, "email.send.retry",
			attribute.String("sale.id", retry.SaleID),
			attribute.Int("ticket.issued.count", len(email.Tickets)),
		)
		err = p.sender.SendTickets(emailCtx, *email)
		observability.EndSpan(emailSpan, err)
		if err != nil {
			retryErr = err
			slog.ErrorContext(retryCtx, "retry ticket email failed", "sale_id", retry.SaleID, "recipient", email.To, "attempts", retry.Attempts+1, "error", err)
			if markErr := p.markRetryFailed(retryCtx, tx, retry, err.Error()); markErr != nil {
				observability.EndSpan(retrySpan, markErr)
				return markErr
			}
			metrics.TicketDeliveryTotal.WithLabelValues("retry_failed").Inc()
			observability.EndSpan(retrySpan, retryErr)
			continue
		}

		if err := markTicketEmailSentTx(retryCtx, tx, retry.SaleID); err != nil {
			observability.EndSpan(retrySpan, err)
			return err
		}
		metrics.TicketDeliveryTotal.WithLabelValues("retry_sent").Inc()
		slog.InfoContext(retryCtx, "retry ticket email delivered", "sale_id", retry.SaleID, "recipient", email.To)
		observability.EndSpan(retrySpan, nil)
	}

	return tx.Commit(ctx)
}

func (p *TicketDeliveryProcessor) loadRetryTicketEmail(ctx context.Context, tx pgx.Tx, saleID string) (*notification.TicketEmail, error) {
	var email retryTicketEmail
	if err := tx.QueryRow(ctx, `
		SELECT c.email, c.name, se.name, se.starts_at
		FROM sales s
		JOIN sales_events se ON se.id = s.sales_event_id
		JOIN customers c ON c.id = s.customer_id
		WHERE s.id = $1
		  AND s.status = $2
	`, saleID, events.SaleCompletedStatus).Scan(
		&email.To,
		&email.CustomerName,
		&email.SalesEventName,
		&email.StartsAt,
	); err != nil {
		return nil, err
	}

	rows, err := tx.Query(ctx, `
		SELECT it.id, t.name, it.qr_code_payload
		FROM issued_tickets it
		JOIN tickets t ON t.id = it.ticket_id
		WHERE it.sale_id = $1
		ORDER BY it.sequence ASC
	`, saleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	email.Tickets = make([]notification.IssuedTicket, 0)
	for rows.Next() {
		var ticket notification.IssuedTicket
		if err := rows.Scan(&ticket.ID, &ticket.TicketName, &ticket.QRPayload); err != nil {
			return nil, err
		}
		qrCodePNG, err := qrcode.Encode(ticket.QRPayload, qrcode.Medium, 256)
		if err != nil {
			return nil, err
		}
		ticket.QRCodePNG = qrCodePNG
		email.Tickets = append(email.Tickets, ticket)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(email.Tickets) == 0 {
		return nil, errors.New("sale has no issued tickets available for email retry")
	}

	return &notification.TicketEmail{
		To:             email.To,
		CustomerName:   email.CustomerName,
		SalesEventName: email.SalesEventName,
		StartsAt:       email.StartsAt,
		Tickets:        email.Tickets,
	}, nil
}

func (p *TicketDeliveryProcessor) markRetryFailed(ctx context.Context, tx pgx.Tx, retry pendingEmailRetry, reason string) error {
	nextAttempts, status, nextRetryAt := emailRetryState(retry.Attempts + 1)

	_, err := tx.Exec(ctx, `
		UPDATE email_notifications
		SET status = $2,
		    attempts = attempts + 1,
		    error_message = $3,
		    next_retry_at = $4,
		    updated_at = NOW()
		WHERE sale_id = $1
	`, retry.SaleID, status, trimEmailError(reason), nextRetryAt)
	if err == nil && status == emailStatusDeadLetter {
		slog.Warn("email notification moved to dead letter", "sale_id", retry.SaleID, "attempts", nextAttempts)
	}
	return err
}

func emailRetryState(attempts int) (int, string, time.Time) {
	status := emailStatusFailed
	if attempts >= maxEmailRetryAttempts {
		status = emailStatusDeadLetter
	}
	return attempts, status, time.Now().UTC().Add(emailRetryBackoff(attempts))
}

func emailRetryBackoff(attempts int) time.Duration {
	if attempts <= 0 {
		return time.Minute
	}

	backoff := time.Minute
	for i := 1; i < attempts; i++ {
		backoff *= 2
		if backoff >= time.Hour {
			return time.Hour
		}
	}
	return backoff
}

func trimEmailError(value string) string {
	const maxLength = 2000
	if len(value) <= maxLength {
		return value
	}
	return value[:maxLength]
}
