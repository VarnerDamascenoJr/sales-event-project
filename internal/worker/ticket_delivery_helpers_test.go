package worker

import (
	"context"
	"testing"

	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/notification"
)

func preparedTicketEmail() *notification.TicketEmail {
	return &notification.TicketEmail{
		To:      "buyer@example.com",
		Tickets: []notification.IssuedTicket{{ID: "ticket-1"}, {ID: "ticket-2"}},
	}
}

type ticketDeliveryCall struct {
	step     string
	metadata correlation.Metadata
}

type ticketDeliverySpy struct {
	email      *notification.TicketEmail
	prepareErr error
	sendErr    error
	statusErr  error

	calls           []ticketDeliveryCall
	sentEmail       *notification.TicketEmail
	recordedFailure error
}

func (s *ticketDeliverySpy) processor() *TicketDeliveryProcessor {
	return &TicketDeliveryProcessor{store: s, sender: s}
}

func (s *ticketDeliverySpy) record(ctx context.Context, step string) {
	metadata, _ := correlation.FromContext(ctx)
	s.calls = append(s.calls, ticketDeliveryCall{step: step, metadata: metadata})
}

func (s *ticketDeliverySpy) assertCalls(t *testing.T, metadata correlation.Metadata, steps ...string) {
	t.Helper()
	if len(s.calls) != len(steps) {
		t.Fatalf("calls = %v, want steps %v", s.calls, steps)
	}
	for i, step := range steps {
		want := ticketDeliveryCall{step: step, metadata: metadata}
		if got := s.calls[i]; got != want {
			t.Errorf("call %d = %+v, want %+v", i, got, want)
		}
	}
}

func (s *ticketDeliverySpy) prepareTicketEmail(ctx context.Context, saleID string) (*notification.TicketEmail, error) {
	s.record(ctx, "prepare:"+saleID)
	return s.email, s.prepareErr
}

func (s *ticketDeliverySpy) SendTickets(ctx context.Context, email notification.TicketEmail) error {
	s.record(ctx, "send")
	s.sentEmail = &email
	return s.sendErr
}

func (s *ticketDeliverySpy) markTicketEmailSent(ctx context.Context, saleID string) error {
	s.record(ctx, "sent:"+saleID)
	return s.statusErr
}

func (s *ticketDeliverySpy) markTicketEmailFailed(ctx context.Context, saleID string, sendErr error) error {
	s.record(ctx, "failed:"+saleID)
	s.recordedFailure = sendErr
	return s.statusErr
}
