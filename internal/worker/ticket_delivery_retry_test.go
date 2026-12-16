package worker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/notification"
)

func TestEmailRetryBackoffUsesExponentialDelayWithCap(t *testing.T) {
	tests := []struct {
		name     string
		attempts int
		want     time.Duration
	}{
		{name: "first retry", attempts: 1, want: time.Minute},
		{name: "second retry", attempts: 2, want: 2 * time.Minute},
		{name: "third retry", attempts: 3, want: 4 * time.Minute},
		{name: "capped", attempts: 10, want: time.Hour},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := emailRetryBackoff(test.attempts); got != test.want {
				t.Fatalf("expected %s, got %s", test.want, got)
			}
		})
	}
}

func TestEmailRetryStateMovesToDeadLetterAtLimit(t *testing.T) {
	attempts, status, nextRetryAt := emailRetryState(maxEmailRetryAttempts)
	if attempts != maxEmailRetryAttempts {
		t.Fatalf("expected attempts %d, got %d", maxEmailRetryAttempts, attempts)
	}
	if status != emailStatusDeadLetter {
		t.Fatalf("expected status %q, got %q", emailStatusDeadLetter, status)
	}
	if time.Until(nextRetryAt) <= 0 {
		t.Fatal("expected next retry time in the future")
	}
}

func TestTrimEmailErrorLimitsStoredMessage(t *testing.T) {
	value := strings.Repeat("x", 2500)
	got := trimEmailError(value)
	if len(got) != 2000 {
		t.Fatalf("expected trimmed error length 2000, got %d", len(got))
	}
}

func TestNewEmailRetryProcessorDefaultsToLogSender(t *testing.T) {
	p := NewEmailRetryProcessor(nil, nil)
	if _, ok := p.sender.(notification.LogSender); !ok {
		t.Fatalf("unexpected default sender %T", p.sender)
	}
}

func TestEmailRetryBatch(t *testing.T) {
	loadErr := errors.New("missing tickets")
	sendErr := errors.New("smtp unavailable")
	dbErr := errors.New("database unavailable")
	for _, tt := range []struct {
		name       string
		pendingErr error
		loadErr    error
		sendErr    error
		markErr    error
		wantErr    error
		wantCalls  []string
	}{
		{
			name: "record load failure and continue", loadErr: loadErr,
			wantCalls: []string{"load:first", "failed:first", "load:second", "send:second", "sent:second"},
		},
		{
			name: "record send failure and continue", sendErr: sendErr,
			wantCalls: []string{"load:first", "send:first", "failed:first", "load:second", "send:second", "sent:second"},
		},
		{
			name: "selection fails", pendingErr: dbErr, wantErr: dbErr,
		},
		{
			name: "cannot record failure", sendErr: sendErr, markErr: dbErr, wantErr: dbErr,
			wantCalls: []string{"load:first", "send:first", "failed:first"},
		},
		{
			name: "cannot record success", markErr: dbErr, wantErr: dbErr,
			wantCalls: []string{"load:first", "send:first", "sent:first"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			batch := &retryBatchStub{
				t: t, pendingErr: tt.pendingErr, loadErr: tt.loadErr, sendErr: tt.sendErr, markErr: tt.markErr,
				first: pendingEmailRetry{
					SaleID: "first", Attempts: 4,
					Metadata: correlation.Metadata{RequestID: "req", CorrelationID: "corr", TransactionID: "first"},
				},
			}
			p := NewEmailRetryProcessor(nil, batch)
			err := p.processBatch(context.Background(), batch, 2)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if !slices.Equal(batch.calls, tt.wantCalls) {
				t.Fatalf("calls = %v, want %v", batch.calls, tt.wantCalls)
			}
		})
	}
}

type retryBatchStub struct {
	t          *testing.T
	first      pendingEmailRetry
	calls      []string
	pendingErr error
	loadErr    error
	sendErr    error
	markErr    error
}

func (b *retryBatchStub) pending(_ context.Context, limit int) ([]pendingEmailRetry, error) {
	if limit != 2 {
		b.t.Errorf("unexpected batch size %d", limit)
	}
	return []pendingEmailRetry{b.first, {SaleID: "second"}}, b.pendingErr
}

func (b *retryBatchStub) record(ctx context.Context, action, saleID string) {
	b.t.Helper()
	var want correlation.Metadata
	if saleID == b.first.SaleID {
		want = b.first.Metadata
	}
	if got, _ := correlation.FromContext(ctx); got != want {
		b.t.Errorf("%s %s: metadata = %+v, want %+v", action, saleID, got, want)
	}
	b.calls = append(b.calls, action+":"+saleID)
}

func (b *retryBatchStub) loadEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error) {
	b.record(ctx, "load", saleID)
	if saleID == b.first.SaleID && b.loadErr != nil {
		return nil, b.loadErr
	}
	return &notification.TicketEmail{To: saleID}, nil
}

func (b *retryBatchStub) SendTickets(ctx context.Context, email notification.TicketEmail) error {
	b.record(ctx, "send", email.To)
	if email.To == b.first.SaleID {
		return b.sendErr
	}
	return nil
}

func (b *retryBatchStub) markFailed(ctx context.Context, retry pendingEmailRetry, reason string) error {
	b.record(ctx, "failed", retry.SaleID)
	want := b.loadErr
	if want == nil {
		want = b.sendErr
	}
	if retry != b.first || want == nil || reason != want.Error() {
		b.t.Errorf("unexpected retry failure: %+v, reason %q", retry, reason)
	}
	return b.markErr
}

func (b *retryBatchStub) markSent(ctx context.Context, saleID string) error {
	b.record(ctx, "sent", saleID)
	return b.markErr
}
