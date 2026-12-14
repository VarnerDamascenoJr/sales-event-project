package worker

import (
	"context"
	"errors"
	"reflect"
	"slices"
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
	sender := ticketDeliveryTestSender{}
	processor := NewTicketDeliveryProcessor(nil, sender)
	if processor.sender != sender {
		t.Fatalf("expected custom sender to be preserved")
	}
}

func TestTicketDeliveryHandleRejectsInvalidMessage(t *testing.T) {
	processor := NewTicketDeliveryProcessor(nil, ticketDeliveryTestSender{})
	err := processor.Handle(context.Background(), amqp091.Delivery{Body: []byte("{")})
	if err == nil {
		t.Fatal("expected invalid JSON error")
	}
}

type ticketDeliveryTestSender struct{}

func (ticketDeliveryTestSender) SendTickets(context.Context, notification.TicketEmail) error {
	return nil
}

func TestTicketDeliveryHandle(t *testing.T) {
	email := &notification.TicketEmail{
		To:      "buyer@example.com",
		Tickets: []notification.IssuedTicket{{ID: "ticket-1"}, {ID: "ticket-2"}},
	}
	prepareErr := errors.New("prepare failed")
	sendErr := errors.New("send failed")
	statusErr := errors.New("status update failed")

	for _, tt := range []struct {
		name       string
		email      *notification.TicketEmail
		prepareErr error
		sendErr    error
		statusErr  error
		wantErr    error
		wantCalls  []string
	}{
		{
			name: "sent", email: email,
			wantCalls: []string{"prepare:sale-1", "send", "sent:sale-1"},
		},
		{
			name:      "skipped",
			wantCalls: []string{"prepare:sale-1"},
		},
		{
			name: "preparation fails", prepareErr: prepareErr, wantErr: prepareErr,
			wantCalls: []string{"prepare:sale-1"},
		},
		{
			name: "send fails", email: email, sendErr: sendErr, wantErr: sendErr,
			wantCalls: []string{"prepare:sale-1", "send", "failed:sale-1"},
		},
		{
			name:  "preserve send error if recording failure also fails",
			email: email, sendErr: sendErr, statusErr: statusErr, wantErr: sendErr,
			wantCalls: []string{"prepare:sale-1", "send", "failed:sale-1"},
		},
		{
			name: "recording success fails", email: email, statusErr: statusErr, wantErr: statusErr,
			wantCalls: []string{"prepare:sale-1", "send", "sent:sale-1"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spy := &ticketDeliverySpy{
				t: t, email: tt.email, prepareErr: tt.prepareErr, sendErr: tt.sendErr, statusErr: tt.statusErr,
			}
			processor := &TicketDeliveryProcessor{store: spy, sender: spy}
			ctx := correlation.ContextWithMetadata(context.Background(), correlation.Metadata{RequestID: "header"})
			err := processor.Handle(ctx, amqp091.Delivery{Body: []byte(`{
				"saleId":"sale-1", "salesEventId":"event-1",
				"metadata":{"requestId":"payload","transactionId":"transaction-1"}
			}`)})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Handle returned %v, want %v", err, tt.wantErr)
			}
			if !slices.Equal(spy.calls, tt.wantCalls) {
				t.Fatalf("calls = %v, want %v", spy.calls, tt.wantCalls)
			}
		})
	}
}

type ticketDeliverySpy struct {
	t          *testing.T
	calls      []string
	email      *notification.TicketEmail
	prepareErr error
	sendErr    error
	statusErr  error
}

func (s *ticketDeliverySpy) record(ctx context.Context, call string) {
	s.t.Helper()
	metadata, _ := correlation.FromContext(ctx)
	if metadata.RequestID != "header" || metadata.TransactionID != "transaction-1" {
		s.t.Errorf("%s: unexpected metadata %+v", call, metadata)
	}
	s.calls = append(s.calls, call)
}

func (s *ticketDeliverySpy) prepareTicketEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error) {
	s.record(ctx, "prepare:"+saleID)
	return s.email, s.prepareErr
}

func (s *ticketDeliverySpy) SendTickets(ctx context.Context, email notification.TicketEmail) error {
	s.record(ctx, "send")
	if !reflect.DeepEqual(&email, s.email) {
		s.t.Error("sender did not receive the prepared email")
	}
	return s.sendErr
}

func (s *ticketDeliverySpy) markTicketEmailSent(ctx context.Context, saleID string) error {
	s.record(ctx, "sent:"+saleID)
	return s.statusErr
}

func (s *ticketDeliverySpy) markTicketEmailFailed(ctx context.Context, saleID string, sendErr error) error {
	s.record(ctx, "failed:"+saleID)
	if !errors.Is(sendErr, s.sendErr) {
		s.t.Errorf("recorded error = %v, want %v", sendErr, s.sendErr)
	}
	return s.statusErr
}
