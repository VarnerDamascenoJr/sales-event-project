package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rabbitmq/amqp091-go"
	"github.com/varner/sales-event-project/internal/events"
	"github.com/varner/sales-event-project/internal/metrics"
	"github.com/varner/sales-event-project/internal/notification"
	"github.com/varner/sales-event-project/internal/observability"
	"go.opentelemetry.io/otel/attribute"
)

type ticketDeliveryStore interface {
	// A nil email without an error means the sale needs no delivery.
	prepareTicketEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error)
	markTicketEmailSent(ctx context.Context, saleID string) error
	markTicketEmailFailed(ctx context.Context, saleID string, sendErr error) error
}

type TicketDeliveryProcessor struct {
	store   ticketDeliveryStore
	sender  notification.Sender
	retryDB *pgxpool.Pool
}

func NewTicketDeliveryProcessor(db *pgxpool.Pool, sender notification.Sender) *TicketDeliveryProcessor {
	if sender == nil {
		sender = notification.LogSender{}
	}
	return &TicketDeliveryProcessor{
		store:   &postgresTicketDeliveryStore{db: db},
		sender:  sender,
		retryDB: db,
	}
}

func (p *TicketDeliveryProcessor) Handle(ctx context.Context, delivery amqp091.Delivery) error {
	var event events.SaleCompleted
	if err := json.Unmarshal(delivery.Body, &event); err != nil {
		metrics.TicketDeliveryTotal.WithLabelValues("invalid_message").Inc()
		return err
	}
	return p.deliver(contextWithEventMetadata(ctx, event.Metadata), event)
}

func (p *TicketDeliveryProcessor) deliver(ctx context.Context, event events.SaleCompleted) (err error) {
	ctx, span := observability.StartBusinessSpan(ctx, "ticket.delivery",
		attribute.String("sale.id", event.SaleID),
		attribute.String("sales_event.id", event.SalesEventID),
	)
	defer func() {
		observability.EndSpan(span, err)
	}()

	start := time.Now()
	ticketEmail, err := p.store.prepareTicketEmail(ctx, event.SaleID)
	if err != nil {
		metrics.TicketDeliveryTotal.WithLabelValues("failed").Inc()
		return err
	}
	if ticketEmail == nil {
		span.SetAttributes(attribute.String("ticket.delivery.status", "skipped"))
		metrics.TicketDeliveryTotal.WithLabelValues("skipped").Inc()
		slog.InfoContext(ctx, "ticket delivery skipped", "sale_id", event.SaleID)
		return nil
	}
	span.SetAttributes(attribute.Int("ticket.issued.count", len(ticketEmail.Tickets)))

	emailCtx, emailSpan := observability.StartBusinessSpan(ctx, "email.send",
		attribute.String("sale.id", event.SaleID),
		attribute.Int("ticket.issued.count", len(ticketEmail.Tickets)),
	)
	err = p.sender.SendTickets(emailCtx, *ticketEmail)
	observability.EndSpan(emailSpan, err)
	if err != nil {
		metrics.TicketDeliveryTotal.WithLabelValues("failed").Inc()
		slog.ErrorContext(ctx, "send ticket email failed", "sale_id", event.SaleID, "recipient", ticketEmail.To, "error", err)
		if markErr := p.store.markTicketEmailFailed(ctx, event.SaleID, err); markErr != nil {
			slog.ErrorContext(ctx, "mark ticket email failed", "sale_id", event.SaleID, "error", markErr)
		}
		return err
	}

	if err := p.store.markTicketEmailSent(ctx, event.SaleID); err != nil {
		metrics.TicketDeliveryTotal.WithLabelValues("failed").Inc()
		return err
	}
	span.SetAttributes(attribute.String("ticket.delivery.status", "sent"))

	metrics.TicketDeliveryTotal.WithLabelValues("sent").Inc()
	metrics.IssuedTicketsTotal.Add(float64(len(ticketEmail.Tickets)))
	slog.InfoContext(ctx, "ticket email delivered",
		"sale_id", event.SaleID,
		"sales_event_id", event.SalesEventID,
		"recipient", ticketEmail.To,
		"tickets", len(ticketEmail.Tickets),
		"duration_ms", time.Since(start).Milliseconds(),
	)
	return nil
}
