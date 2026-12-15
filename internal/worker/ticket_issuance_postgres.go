package worker

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// The caller owns the transaction shared with the pending email notification.
type postgresTicketIssuance struct {
	tx pgx.Tx
}

func (s postgresTicketIssuance) saleItems(ctx context.Context, saleID string) ([]completedSaleItem, error) {
	rows, err := s.tx.Query(ctx, `
		SELECT si.ticket_id, t.name, si.quantity
		FROM sale_items si
		JOIN tickets t ON t.id = si.ticket_id
		WHERE si.sale_id = $1
		ORDER BY si.created_at ASC
	`, saleID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[completedSaleItem])
}

func (s postgresTicketIssuance) insertIssuedTicket(ctx context.Context, ticket issuedTicketRecord) error {
	_, err := s.tx.Exec(ctx, `
		INSERT INTO issued_tickets (id, sale_id, ticket_id, customer_id, sequence, qr_code_payload)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (sale_id, ticket_id, sequence) DO NOTHING
	`, ticket.ID, ticket.SaleID, ticket.TicketID, ticket.CustomerID, ticket.Sequence, ticket.QRPayload)
	return err
}
