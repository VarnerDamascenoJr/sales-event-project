package worker

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/skip2/go-qrcode"
	"github.com/varner/sales-event-project/internal/events"
	"github.com/varner/sales-event-project/internal/notification"
	"github.com/varner/sales-event-project/internal/observability"
	"go.opentelemetry.io/otel/attribute"
)

type postgresTicketDeliveryStore struct {
	db *pgxpool.Pool
}

func (p *postgresTicketDeliveryStore) prepareTicketEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error) {
	ctx, span := observability.StartBusinessSpan(ctx, "ticket.email.prepare", attribute.String("sale.id", saleID))
	var spanErr error
	defer func() {
		observability.EndSpan(span, spanErr)
	}()

	tx, err := p.db.Begin(ctx)
	if err != nil {
		spanErr = err
		return nil, err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	sale, err := p.getCompletedSale(ctx, tx, saleID)
	if err != nil {
		spanErr = err
		return nil, err
	}
	if sale.Status != events.SaleCompletedStatus {
		span.SetAttributes(attribute.String("ticket.delivery.status", "skipped"), attribute.String("sale.status", sale.Status))
		if err := tx.Commit(ctx); err != nil {
			spanErr = err
			return nil, err
		}
		return nil, nil
	}
	alreadySent, err := p.ticketEmailAlreadySent(ctx, tx, sale.ID)
	if err != nil {
		spanErr = err
		return nil, err
	}
	if alreadySent {
		span.SetAttributes(attribute.String("ticket.delivery.status", "already_sent"))
		if err := tx.Commit(ctx); err != nil {
			spanErr = err
			return nil, err
		}
		return nil, nil
	}

	issuedTickets, err := p.issueTickets(ctx, tx, sale)
	if err != nil {
		spanErr = err
		return nil, err
	}
	span.SetAttributes(attribute.Int("ticket.issued.count", len(issuedTickets)))

	if _, err := tx.Exec(ctx, `
		INSERT INTO email_notifications (sale_id, recipient_email, status, created_at, updated_at)
		VALUES ($1, $2, 'PENDING', NOW(), NOW())
		ON CONFLICT (sale_id) DO UPDATE
		SET recipient_email = EXCLUDED.recipient_email,
		    status = CASE
		        WHEN email_notifications.status = 'SENT' THEN email_notifications.status
		        ELSE 'PENDING'
		    END,
		    next_retry_at = NOW(),
		    error_message = NULL,
		    updated_at = NOW()
	`, sale.ID, sale.CustomerEmail); err != nil {
		spanErr = err
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		spanErr = err
		return nil, err
	}

	return &notification.TicketEmail{
		To:             sale.CustomerEmail,
		CustomerName:   sale.CustomerName,
		SalesEventName: sale.SalesEventName,
		StartsAt:       sale.StartsAt,
		Tickets:        issuedTickets,
	}, nil
}

func (p *postgresTicketDeliveryStore) ticketEmailAlreadySent(ctx context.Context, tx pgx.Tx, saleID string) (bool, error) {
	var status string
	if err := tx.QueryRow(ctx, `
		SELECT status
		FROM email_notifications
		WHERE sale_id = $1
	`, saleID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return status == emailStatusSent, nil
}

func (p *postgresTicketDeliveryStore) getCompletedSale(ctx context.Context, tx pgx.Tx, saleID string) (completedSale, error) {
	var sale completedSale
	if err := tx.QueryRow(ctx, `
		SELECT s.id, se.name, se.starts_at, s.customer_id, c.name, c.email, s.status
		FROM sales s
		JOIN sales_events se ON se.id = s.sales_event_id
		JOIN customers c ON c.id = s.customer_id
		WHERE s.id = $1
		FOR UPDATE
	`, saleID).Scan(
		&sale.ID,
		&sale.SalesEventName,
		&sale.StartsAt,
		&sale.CustomerID,
		&sale.CustomerName,
		&sale.CustomerEmail,
		&sale.Status,
	); err != nil {
		return completedSale{}, err
	}
	return sale, nil
}

func (p *postgresTicketDeliveryStore) issueTickets(ctx context.Context, tx pgx.Tx, sale completedSale) ([]notification.IssuedTicket, error) {
	ctx, span := observability.StartBusinessSpan(ctx, "ticket.issue", attribute.String("sale.id", sale.ID))
	var spanErr error
	defer func() {
		observability.EndSpan(span, spanErr)
	}()

	rows, err := tx.Query(ctx, `
		SELECT si.ticket_id, t.name, si.quantity
		FROM sale_items si
		JOIN tickets t ON t.id = si.ticket_id
		WHERE si.sale_id = $1
		ORDER BY si.created_at ASC
	`, sale.ID)
	if err != nil {
		spanErr = err
		return nil, err
	}
	defer rows.Close()

	items := make([]completedSaleItem, 0)
	for rows.Next() {
		var item completedSaleItem
		if err := rows.Scan(&item.TicketID, &item.TicketName, &item.Quantity); err != nil {
			spanErr = err
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		spanErr = err
		return nil, err
	}

	issuedTickets := make([]notification.IssuedTicket, 0)
	for _, item := range items {
		for sequence := 1; sequence <= item.Quantity; sequence++ {
			issuedTicketID := deterministicIssuedTicketID(sale.ID, item.TicketID, sequence)
			qrPayload := fmt.Sprintf("issued_ticket:%s", issuedTicketID)
			qrCodePNG, err := qrcode.Encode(qrPayload, qrcode.Medium, 256)
			if err != nil {
				spanErr = err
				return nil, err
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO issued_tickets (id, sale_id, ticket_id, customer_id, sequence, qr_code_payload)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (sale_id, ticket_id, sequence) DO NOTHING
			`, issuedTicketID, sale.ID, item.TicketID, sale.CustomerID, sequence, qrPayload); err != nil {
				spanErr = err
				return nil, err
			}

			issuedTickets = append(issuedTickets, notification.IssuedTicket{
				ID:         issuedTicketID,
				TicketName: item.TicketName,
				QRCodePNG:  qrCodePNG,
				QRPayload:  qrPayload,
			})
		}
	}

	span.SetAttributes(attribute.Int("ticket.issued.count", len(issuedTickets)))
	return issuedTickets, nil
}

func deterministicIssuedTicketID(saleID string, ticketID string, sequence int) string {
	name := fmt.Sprintf("issued-ticket:%s:%s:%d", saleID, ticketID, sequence)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(name)).String()
}
