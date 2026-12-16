package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/metrics"
	"github.com/varner/sales-event-project/internal/notification"
	"github.com/varner/sales-event-project/internal/observability"
	"go.opentelemetry.io/otel/attribute"
)

type pendingEmailRetry struct {
	SaleID   string
	Attempts int
	Metadata correlation.Metadata
}

type emailRetryBatch interface {
	pending(ctx context.Context, batchSize int) ([]pendingEmailRetry, error)
	loadEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error)
	markFailed(ctx context.Context, retry pendingEmailRetry, reason string) error
	markSent(ctx context.Context, saleID string) error
}

type EmailRetryProcessor struct {
	db     *pgxpool.Pool
	sender notification.Sender
}

func NewEmailRetryProcessor(db *pgxpool.Pool, sender notification.Sender) *EmailRetryProcessor {
	if sender == nil {
		sender = notification.LogSender{}
	}
	return &EmailRetryProcessor{db: db, sender: sender}
}

func (p *EmailRetryProcessor) RunEmailRetries(ctx context.Context, interval time.Duration, batchSize int) {
	if interval <= 0 {
		slog.Warn("email retry worker disabled because interval is not positive", "interval", interval)
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for ctx.Err() == nil {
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

func (p *EmailRetryProcessor) RetryFailedEmails(ctx context.Context, batchSize int) error {
	// Hold the row locks until all results in this batch have been recorded.
	return pgx.BeginFunc(ctx, p.db, func(tx pgx.Tx) error {
		return p.processBatch(ctx, postgresEmailRetryBatch{tx: tx}, batchSize)
	})
}

func (p *EmailRetryProcessor) processBatch(ctx context.Context, batch emailRetryBatch, batchSize int) error {
	pending, err := batch.pending(ctx, batchSize)
	if err != nil {
		return err
	}
	for _, retry := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.retryEmail(ctx, batch, retry); err != nil {
			return err
		}
	}
	return nil
}

func (p *EmailRetryProcessor) retryEmail(ctx context.Context, batch emailRetryBatch, retry pendingEmailRetry) error {
	if retry.Metadata != (correlation.Metadata{}) {
		ctx = correlation.ContextWithMetadata(ctx, retry.Metadata)
	}
	ctx, span := observability.StartBusinessSpan(ctx, "email.retry",
		attribute.String("sale.id", retry.SaleID),
		attribute.Int("email.retry.attempts", retry.Attempts+1),
	)
	email, err := batch.loadEmail(ctx, retry.SaleID)
	if err == nil {
		emailCtx, emailSpan := observability.StartBusinessSpan(ctx, "email.send.retry",
			attribute.String("sale.id", retry.SaleID),
			attribute.Int("ticket.issued.count", len(email.Tickets)),
		)
		err = p.sender.SendTickets(emailCtx, *email)
		observability.EndSpan(emailSpan, err)
		if err != nil {
			slog.ErrorContext(ctx, "retry ticket email failed", "sale_id", retry.SaleID, "recipient", email.To, "attempts", retry.Attempts+1, "error", err)
		}
	}

	// Continue after a recorded failure, even when this was the final attempt.
	if err != nil {
		if markErr := batch.markFailed(ctx, retry, err.Error()); markErr != nil {
			observability.EndSpan(span, markErr)
			return markErr
		}
		metrics.TicketDeliveryTotal.WithLabelValues("retry_failed").Inc()
		observability.EndSpan(span, err)
		return nil
	}

	if err := batch.markSent(ctx, retry.SaleID); err != nil {
		observability.EndSpan(span, err)
		return err
	}
	metrics.TicketDeliveryTotal.WithLabelValues("retry_sent").Inc()
	slog.InfoContext(ctx, "retry ticket email delivered", "sale_id", retry.SaleID, "recipient", email.To)
	observability.EndSpan(span, nil)
	return nil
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
