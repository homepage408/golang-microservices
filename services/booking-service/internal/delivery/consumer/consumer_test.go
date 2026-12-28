package consumer

import (
	"context"
	"strings"
	"testing"

	"github.com/homepage408/golang-microservices/pkg/kafkax"
	"github.com/homepage408/golang-microservices/services/booking-service/internal/domain"
)

type fakeInventory struct {
	event, title string
	stock        []domain.Stock
}

func (f *fakeInventory) AddStock(_ context.Context, event, title string, stock []domain.Stock) error {
	f.event, f.title, f.stock = event, title, stock
	return nil
}

func TestEventPublished(t *testing.T) {
	t.Parallel()
	const event, ticket = "01941f29-7c00-7000-8000-0000000000e1", "01941f29-7c00-7000-8000-00000000000a"
	valid := `{"eventId":"` + ticket + `","subjectEventId":"` + event + `","title":"Konser","ticketTypes":[{"ticketTypeId":"` + ticket +
		`","name":"Reguler","priceAmount":"250000","currency":"IDR","quota":100,"salesStartAt":"2027-01-01T00:00:00Z","salesEndAt":"2027-01-02T00:00:00Z"}]}`
	inventory := &fakeInventory{}
	handle := EventPublished(inventory)
	if err := handle(t.Context(), kafkax.Message{Value: []byte(valid)}); err != nil {
		t.Fatal(err)
	}
	if inventory.event != event || inventory.title != "Konser" || len(inventory.stock) != 1 ||
		inventory.stock[0].TicketTypeID != ticket || inventory.stock[0].PriceAmount != 250_000 || inventory.stock[0].Total != 100 {
		t.Errorf("stored %+v", inventory)
	}

	*inventory = fakeInventory{}
	for name, change := range map[string][2]string{
		"not JSON":        {"{", "["},
		"no event":        {event, "x"},
		"no title":        {"Konser", ""},
		"no ticket type":  {`"ticketTypeId":"` + ticket, `"ticketTypeId":"`},
		"no price":        {"250000", "0"},
		"no quota":        {`"quota":100`, `"quota":-1`},
		"other currency":  {"IDR", "USD"},
		"no sales period": {`,"salesEndAt":"2027-01-02T00:00:00Z"`, ""},
	} {
		broken := strings.Replace(valid, change[0], change[1], 1)
		if broken == valid {
			t.Fatalf("%s: nothing changed", name)
		}
		if err := handle(t.Context(), kafkax.Message{Value: []byte(broken)}); err == nil || inventory.stock != nil {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
	if err := handle(t.Context(), kafkax.Message{Value: []byte(`{"subjectEventId":"` + event + `","title":"Konser"}`)}); err == nil {
		t.Error("an event without tickets was accepted")
	}
}

type fakeConfirmer struct{ got []domain.Payment }

func (f *fakeConfirmer) Confirm(_ context.Context, p domain.Payment) error {
	f.got = append(f.got, p)
	return nil
}

func TestPaymentSucceeded(t *testing.T) {
	t.Parallel()
	const payment, booking = "01941f29-7c00-7000-8000-0000000000a1", "01941f29-7c00-7000-8000-0000000000b1"
	valid := `{"paymentId":"` + payment + `","bookingId":"` + booking + `","amount":"250000","currency":"IDR"}`
	confirmer := &fakeConfirmer{}
	handle := PaymentSucceeded(confirmer)
	if err := handle(t.Context(), kafkax.Message{Value: []byte(valid)}); err != nil {
		t.Fatal(err)
	}
	if len(confirmer.got) != 1 || confirmer.got[0] != (domain.Payment{ID: payment, BookingID: booking, Amount: 250_000, Currency: "IDR"}) {
		t.Errorf("confirmed %+v", confirmer.got)
	}
	for _, change := range [][2]string{{payment, "x"}, {booking, ""}, {"250000", "0"}, {"IDR", ""}, {"{", "["}} {
		if err := handle(t.Context(), kafkax.Message{Value: []byte(strings.Replace(valid, change[0], change[1], 1))}); err == nil || len(confirmer.got) != 1 {
			t.Errorf("%v was accepted: %v", change, err)
		}
	}
}
