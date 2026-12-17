package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/rabbitmq/amqp091-go"
	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/notification"
)

func TestNewTicketDeliveryProcessorDefaultsToLogSender(t *testing.T) {
	processor := NewTicketDeliveryProcessor(nil, nil)
	if _, ok := processor.sender.(notification.LogSender); !ok {
		t.Fatalf("expected default sender %T, got %T", notification.LogSender{}, processor.sender)
	}
}

func TestNewTicketDeliveryProcessorKeepsCustomSender(t *testing.T) {
	sender := &ticketDeliverySpy{}
	processor := NewTicketDeliveryProcessor(nil, sender)
	if processor.sender != sender {
		t.Fatal("expected custom sender to be preserved")
	}
}

func TestTicketDeliveryHandleRejectsInvalidMessage(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
	}{
		{"empty body", ""},
		{"malformed JSON", "{"},
		{"wrong sale ID type", `{"saleId":42}`},
		{"invalid timestamp", `{"saleId":"sale-1","occurredAt":"invalid"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spy := &ticketDeliverySpy{}
			err := spy.processor().Handle(context.Background(), amqp091.Delivery{Body: []byte(tt.body)})
			if err == nil {
				t.Fatal("expected a decoding error")
			}
			if len(spy.calls) != 0 {
				t.Fatalf("unexpected delivery operations: %v", spy.calls)
			}
		})
	}
}

func TestTicketDeliveryHandle(t *testing.T) {
	message := amqp091.Delivery{Body: []byte(`{
		"saleId":"sale-1", "salesEventId":"event-1",
		"metadata":{"requestId":"req-body","correlationId":"corr-body","transactionId":"tx-body"}
	}`)}
	sendErr := errors.New("send failed")
	for _, tt := range []struct {
		name    string
		headers correlation.Metadata
		want    correlation.Metadata
		sendErr error
		status  string
	}{
		{
			name:   "payload metadata reaches the sender and store",
			want:   correlation.Metadata{RequestID: "req-body", CorrelationID: "corr-body", TransactionID: "tx-body"},
			status: "sent",
		},
		{
			name:    "header metadata takes precedence even on failure",
			headers: correlation.Metadata{RequestID: "req-header", CorrelationID: "corr-header"},
			want:    correlation.Metadata{RequestID: "req-header", CorrelationID: "corr-header", TransactionID: "tx-body"},
			sendErr: sendErr,
			status:  "failed",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.headers != (correlation.Metadata{}) {
				ctx = correlation.ContextWithMetadata(ctx, tt.headers)
			}
			spy := &ticketDeliverySpy{email: preparedTicketEmail(), sendErr: tt.sendErr}
			if err := spy.processor().Handle(ctx, message); !errors.Is(err, tt.sendErr) {
				t.Fatalf("Handle returned %v, want %v", err, tt.sendErr)
			}
			spy.assertCalls(t, tt.want, "prepare:sale-1", "send", tt.status+":sale-1")
		})
	}
}
