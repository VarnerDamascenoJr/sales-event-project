package worker

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/events"
)

func TestTicketDeliveryWorkflow(t *testing.T) {
	event := events.SaleCompleted{SaleID: "sale-1", SalesEventID: "event-1"}
	metadata := correlation.Metadata{RequestID: "req-1", CorrelationID: "corr-1", TransactionID: "tx-1"}
	ctx := correlation.ContextWithMetadata(context.Background(), metadata)
	prepareErr := errors.New("prepare failed")
	sendErr := errors.New("send failed")
	statusErr := errors.New("status update failed")

	for _, tt := range []struct {
		name      string
		spy       ticketDeliverySpy
		wantErr   error
		wantCalls []string
	}{
		{
			name:      "sent",
			spy:       ticketDeliverySpy{email: preparedTicketEmail()},
			wantCalls: []string{"prepare:sale-1", "send", "sent:sale-1"},
		},
		{
			name:      "skipped",
			wantCalls: []string{"prepare:sale-1"},
		},
		{
			name:      "preparation fails",
			spy:       ticketDeliverySpy{prepareErr: prepareErr},
			wantErr:   prepareErr,
			wantCalls: []string{"prepare:sale-1"},
		},
		{
			name:      "send fails",
			spy:       ticketDeliverySpy{email: preparedTicketEmail(), sendErr: sendErr},
			wantErr:   sendErr,
			wantCalls: []string{"prepare:sale-1", "send", "failed:sale-1"},
		},
		{
			name:      "preserve send error if recording failure also fails",
			spy:       ticketDeliverySpy{email: preparedTicketEmail(), sendErr: sendErr, statusErr: statusErr},
			wantErr:   sendErr,
			wantCalls: []string{"prepare:sale-1", "send", "failed:sale-1"},
		},
		{
			name:      "recording success fails",
			spy:       ticketDeliverySpy{email: preparedTicketEmail(), statusErr: statusErr},
			wantErr:   statusErr,
			wantCalls: []string{"prepare:sale-1", "send", "sent:sale-1"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spy := &tt.spy
			if err := spy.processor().deliver(ctx, event); !errors.Is(err, tt.wantErr) {
				t.Fatalf("deliver returned %v, want %v", err, tt.wantErr)
			}
			spy.assertCalls(t, metadata, tt.wantCalls...)
			if spy.email != nil && !reflect.DeepEqual(spy.sentEmail, preparedTicketEmail()) {
				t.Error("sender did not receive the prepared email")
			}
			if !errors.Is(spy.recordedFailure, spy.sendErr) {
				t.Errorf("recorded error = %v, want %v", spy.recordedFailure, spy.sendErr)
			}
		})
	}
}
