package worker

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/skip2/go-qrcode"
	"github.com/varner/sales-event-project/internal/notification"
	"github.com/varner/sales-event-project/internal/observability"
	"go.opentelemetry.io/otel/attribute"
)

type ticketIssuanceStore interface {
	saleItems(ctx context.Context, saleID string) ([]completedSaleItem, error)
	insertIssuedTicket(ctx context.Context, ticket issuedTicketRecord) error
}

type issuedTicketRecord struct {
	ID         string
	SaleID     string
	TicketID   string
	CustomerID string
	Sequence   int
	QRPayload  string
}

func issueTickets(ctx context.Context, store ticketIssuanceStore, saleID, customerID string) (tickets []notification.IssuedTicket, err error) {
	ctx, span := observability.StartBusinessSpan(ctx, "ticket.issue", attribute.String("sale.id", saleID))
	defer func() {
		observability.EndSpan(span, err)
	}()

	items, err := store.saleItems(ctx, saleID)
	if err != nil {
		return nil, err
	}

	tickets = make([]notification.IssuedTicket, 0)
	for _, item := range items {
		for sequence := 1; sequence <= item.Quantity; sequence++ {
			id := deterministicIssuedTicketID(saleID, item.TicketID, sequence)
			payload := "issued_ticket:" + id
			png, err := qrcode.Encode(payload, qrcode.Medium, 256)
			if err != nil {
				return nil, err
			}

			if err := store.insertIssuedTicket(ctx, issuedTicketRecord{
				ID:         id,
				SaleID:     saleID,
				TicketID:   item.TicketID,
				CustomerID: customerID,
				Sequence:   sequence,
				QRPayload:  payload,
			}); err != nil {
				return nil, err
			}

			tickets = append(tickets, notification.IssuedTicket{
				ID:         id,
				TicketName: item.TicketName,
				QRCodePNG:  png,
				QRPayload:  payload,
			})
		}
	}

	span.SetAttributes(attribute.Int("ticket.issued.count", len(tickets)))
	return tickets, nil
}

func deterministicIssuedTicketID(saleID string, ticketID string, sequence int) string {
	name := fmt.Sprintf("issued-ticket:%s:%s:%d", saleID, ticketID, sequence)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(name)).String()
}
