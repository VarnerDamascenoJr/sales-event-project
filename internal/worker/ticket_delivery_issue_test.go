package worker

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"reflect"
	"testing"
)

func TestDeterministicIssuedTicketIDIsStable(t *testing.T) {
	const want = "4813be3f-d31b-5df7-9cc1-d27ae7ddc41d"

	got := deterministicIssuedTicketID("sale-123", "ticket-456", 1)
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestDeterministicIssuedTicketIDChangesBySequence(t *testing.T) {
	first := deterministicIssuedTicketID("sale-123", "ticket-456", 1)
	second := deterministicIssuedTicketID("sale-123", "ticket-456", 2)

	if first == second {
		t.Fatal("expected different ticket IDs for different sequences")
	}
}

type issuanceStoreStub struct {
	items     []completedSaleItem
	loadedID  string
	loadErr   error
	insertErr error
	failAt    int
	records   []issuedTicketRecord
}

func (s *issuanceStoreStub) saleItems(_ context.Context, saleID string) ([]completedSaleItem, error) {
	s.loadedID = saleID
	return s.items, s.loadErr
}

func (s *issuanceStoreStub) insertIssuedTicket(_ context.Context, ticket issuedTicketRecord) error {
	s.records = append(s.records, ticket)
	if len(s.records) == s.failAt {
		return s.insertErr
	}
	return nil
}

func TestIssueTicketsPerTypeAndQuantity(t *testing.T) {
	store := &issuanceStoreStub{items: []completedSaleItem{
		{TicketID: "general", TicketName: "General", Quantity: 2},
		{TicketID: "vip", TicketName: "VIP", Quantity: 1},
	}}
	ctx := context.Background()
	tickets, err := issueTickets(ctx, store, "sale-1", "customer-1")
	if err != nil {
		t.Fatal(err)
	}
	if store.loadedID != "sale-1" || len(tickets) != 3 || len(store.records) != 3 {
		t.Fatalf("sale %q: got %d tickets and %d inserts", store.loadedID, len(tickets), len(store.records))
	}
	for i, want := range []struct {
		ticketID string
		name     string
		sequence int
	}{
		{"general", "General", 1},
		{"general", "General", 2},
		{"vip", "VIP", 1},
	} {
		id := deterministicIssuedTicketID("sale-1", want.ticketID, want.sequence)
		record := issuedTicketRecord{
			ID: id, SaleID: "sale-1", CustomerID: "customer-1",
			TicketID: want.ticketID, Sequence: want.sequence, QRPayload: "issued_ticket:" + id,
		}
		if got := store.records[i]; got != record {
			t.Errorf("insert %d: got %+v, want %+v", i, got, record)
		}
		ticket := tickets[i]
		if ticket.ID != id || ticket.TicketName != want.name || ticket.QRPayload != record.QRPayload {
			t.Errorf("ticket %d does not match its sale item and stored payload", i)
		}
		config, err := png.DecodeConfig(bytes.NewReader(ticket.QRCodePNG))
		if err != nil || config.Width != 256 || config.Height != 256 {
			t.Errorf("ticket %d: expected 256x256 QR PNG, got %+v, err=%v", i, config, err)
		}
	}

	replay, err := issueTickets(ctx, store, "sale-1", "customer-1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replay, tickets) {
		t.Fatal("replaying the same sale changed the issued tickets")
	}
}

func TestIssueTicketsStopsOnStoreError(t *testing.T) {
	failure := errors.New("store unavailable")
	for _, tt := range []struct {
		name        string
		store       issuanceStoreStub
		wantInserts int
	}{
		{name: "load", store: issuanceStoreStub{loadErr: failure}},
		{
			name: "second insert",
			store: issuanceStoreStub{
				items:  []completedSaleItem{{TicketID: "general", Quantity: 3}},
				failAt: 2, insertErr: failure,
			},
			wantInserts: 2,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tickets, err := issueTickets(context.Background(), &tt.store, "sale-1", "customer-1")
			if !errors.Is(err, failure) || tickets != nil || len(tt.store.records) != tt.wantInserts {
				t.Fatalf("got %d tickets, %d insert attempts and error %v", len(tickets), len(tt.store.records), err)
			}
		})
	}
}
