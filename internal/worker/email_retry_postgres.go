package worker

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/skip2/go-qrcode"
	"github.com/varner/sales-event-project/internal/events"
	"github.com/varner/sales-event-project/internal/notification"
)

type postgresEmailRetryBatch struct {
	tx pgx.Tx
}

func (b postgresEmailRetryBatch) pending(ctx context.Context, batchSize int) ([]pendingEmailRetry, error) {
	rows, err := b.tx.Query(ctx, `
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
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingEmailRetry, error) {
		var retry pendingEmailRetry
		err := row.Scan(
			&retry.SaleID,
			&retry.Attempts,
			&retry.Metadata.RequestID,
			&retry.Metadata.CorrelationID,
			&retry.Metadata.TransactionID,
		)
		return retry, err
	})
}

func (b postgresEmailRetryBatch) loadEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error) {
	var email notification.TicketEmail
	if err := b.tx.QueryRow(ctx, `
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

	rows, err := b.tx.Query(ctx, `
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

	return &email, nil
}

func (b postgresEmailRetryBatch) markFailed(ctx context.Context, retry pendingEmailRetry, reason string) error {
	return recordEmailFailure(ctx, b.tx, retry.SaleID, retry.Attempts+1, reason)
}

func (b postgresEmailRetryBatch) markSent(ctx context.Context, saleID string) error {
	return recordEmailSent(ctx, b.tx, saleID)
}
