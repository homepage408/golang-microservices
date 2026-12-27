// Package consumer handles the events that booking-service listens to.
package consumer

import (
	"context"

	"github.com/google/uuid"

	eventsv1 "github.com/homepage408/golang-microservices/gen/events/v1"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
)

// Inventory stores what can be sold. Doing it twice must be harmless.
type Inventory interface {
	AddStock(ctx context.Context, eventID, eventTitle string, stock []domain.Stock) error
}

// EventPublished puts the tickets of a new event on sale.
func EventPublished(inventory Inventory) kafkax.Handler {
	return func(ctx context.Context, m kafkax.Message) error {
		var e eventsv1.EventPublished
		if err := kafkax.Decode(m, &e); err != nil {
			return err
		}
		switch {
		case uuid.Validate(e.GetSubjectEventId()) != nil:
			return kafkax.Permanent("subject_event_id is not a UUID")
		case e.GetTitle() == "":
			return kafkax.Permanent("title is missing")
		case len(e.GetTicketTypes()) == 0:
			return kafkax.Permanent("ticket_types is empty")
		}
		stock := make([]domain.Stock, len(e.GetTicketTypes()))
		for i, t := range e.GetTicketTypes() {
			switch {
			case uuid.Validate(t.GetTicketTypeId()) != nil:
				return kafkax.Permanent("ticket_type_id is not a UUID")
			case t.GetName() == "" || t.GetPriceAmount() < 1 || t.GetQuota() < 1:
				return kafkax.Permanent("name, price_amount or quota is not valid")
			case t.GetCurrency() != "IDR":
				return kafkax.Permanent("currency is not supported")
			case t.GetSalesStartAt() == nil || !t.GetSalesStartAt().IsValid() || t.GetSalesEndAt() == nil || !t.GetSalesEndAt().IsValid():
				return kafkax.Permanent("the sales period is not valid")
			}
			stock[i] = domain.Stock{
				TicketTypeID: t.GetTicketTypeId(), Name: t.GetName(), PriceAmount: t.GetPriceAmount(), Currency: t.GetCurrency(),
				Total: t.GetQuota(), SalesStartAt: t.GetSalesStartAt().AsTime(), SalesEndAt: t.GetSalesEndAt().AsTime(),
			}
		}
		return inventory.AddStock(ctx, e.GetSubjectEventId(), e.GetTitle(), stock)
	}
}
