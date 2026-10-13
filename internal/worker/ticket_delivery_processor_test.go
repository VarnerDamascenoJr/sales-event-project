package worker

import (
	"context"
	"testing"

	"github.com/rabbitmq/amqp091-go"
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
