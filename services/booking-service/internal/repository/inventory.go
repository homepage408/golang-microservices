package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
)

// AddStock stores the ticket types of a published event, all or none. Types that
// exist already stay as they are, because tickets may have been sold.
func (r *Bookings) AddStock(ctx context.Context, eventID, eventTitle string, stock []domain.Stock) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		for _, s := range stock {
			if _, err := tx.Exec(ctx, `
				INSERT INTO ticket_inventory (ticket_type_id, event_id, event_title, name, price_amount, currency, total, sales_start_at, sales_end_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (ticket_type_id) DO NOTHING`,
				s.TicketTypeID, eventID, eventTitle, s.Name, s.PriceAmount, s.Currency, s.Total, s.SalesStartAt, s.SalesEndAt); err != nil {
				return fmt.Errorf("add stock: %w", err)
			}
		}
		return nil
	})
}

// Availability implements usecase.Repository.
func (r *Bookings) Availability(ctx context.Context, eventID string) ([]domain.Availability, error) {
	rows, err := r.db.Query(ctx, `
		SELECT ticket_type_id, total - reserved - sold FROM ticket_inventory WHERE event_id = $1 ORDER BY ticket_type_id`, eventID)
	if err != nil {
		return nil, fmt.Errorf("query stock: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domain.Availability])
	if err != nil {
		return nil, fmt.Errorf("query stock: %w", err)
	}
	return items, nil
}

// Mismatches implements usecase.Repository.
func (r *Bookings) Mismatches(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT i.ticket_type_id
		  FROM ticket_inventory i
		  LEFT JOIN booking_items bi ON bi.ticket_type_id = i.ticket_type_id
		  LEFT JOIN bookings b       ON b.id = bi.booking_id
		 GROUP BY i.ticket_type_id, i.reserved, i.sold
		HAVING i.reserved <> COALESCE(sum(bi.quantity) FILTER (WHERE b.status = 'pending_payment'), 0)
		    OR i.sold     <> COALESCE(sum(bi.quantity) FILTER (WHERE b.status = 'confirmed'), 0)
		 LIMIT 20`)
	if err != nil {
		return nil, fmt.Errorf("check stock: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("check stock: %w", err)
	}
	return ids, nil
}
