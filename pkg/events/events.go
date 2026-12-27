// Package events names the Kafka topics and consumer groups of the platform. It
// mirrors docs/pre-coding/05-api-contract.md, section 3.1.
package events

// Topics.
const (
	UserRegistered         = "user.registered"
	EventPublished         = "event.published"
	PaymentSucceeded       = "payment.succeeded"
	BookingConfirmed       = "booking.confirmed"
	BookingExpired         = "booking.expired"
	BookingPaymentRejected = "booking.payment_rejected"
	PaymentRefunded        = "payment.refunded"
)

// Topics returns every topic that services publish to.
func Topics() []string {
	return []string{
		UserRegistered, EventPublished, PaymentSucceeded, BookingConfirmed,
		BookingExpired, BookingPaymentRejected, PaymentRefunded,
	}
}

// Groups returns every consumer group.
func Groups() []string {
	return []string{
		Group("user-service", UserRegistered),
		Group("booking-service", EventPublished),
		Group("booking-service", PaymentSucceeded),
		Group("notification-service", BookingConfirmed),
		Group("payment-service", BookingConfirmed),
		Group("notification-service", BookingExpired),
		Group("payment-service", BookingPaymentRejected),
		Group("notification-service", PaymentRefunded),
	}
}

// Group returns the consumer group of a service for one topic.
func Group(service, topic string) string { return service + "." + topic }

// DeadLetterTopic holds the messages that a group could not handle.
func DeadLetterTopic(group string) string { return group + ".dlq" }

// RetryTopic is read by one group only. Dead letters are replayed through it,
// so that other consumers of the original topic do not see them again.
func RetryTopic(group string) string { return group + ".retry" }
