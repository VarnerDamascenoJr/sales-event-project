package worker

import "testing"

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
