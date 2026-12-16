package worker

import "time"

type completedSale struct {
	ID             string
	SalesEventName string
	StartsAt       time.Time
	CustomerID     string
	CustomerName   string
	CustomerEmail  string
	Status         string
}

type completedSaleItem struct {
	TicketID   string
	TicketName string
	Quantity   int
}
