// Command topics creates all Kafka topics and one dead letter queue per
// consumer group. It is safe to run again: existing topics are left unchanged.
package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/IBM/sarama"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
)

const (
	topicRetention = 7 * 24 * time.Hour
	dlqRetention   = 14 * 24 * time.Hour
)

// The lists mirror docs/pre-coding/05-api-contract.md, section 3.1.
var (
	topics = []string{
		"user.registered",
		"event.published",
		"payment.succeeded",
		"booking.confirmed",
		"booking.expired",
		"booking.payment_rejected",
		"payment.refunded",
	}
	consumerGroups = []string{
		"user-service.user.registered",
		"booking-service.event.published",
		"booking-service.payment.succeeded",
		"notification-service.booking.confirmed",
		"payment-service.booking.confirmed",
		"notification-service.booking.expired",
		"payment-service.booking.payment_rejected",
		"notification-service.payment.refunded",
	}
)

type topicsConfig struct {
	config.Base
	Kafka       kafkax.Config
	Partitions  int32 `env:"KAFKA_TOPIC_PARTITIONS" envDefault:"3"`
	Replication int16 `env:"KAFKA_TOPIC_REPLICATION" envDefault:"3"`
}

func (c topicsConfig) Validate() error {
	errs := []error{c.Base.Validate(), c.Kafka.Validate(c.Env)}
	if c.Partitions < 1 || c.Replication < 1 {
		errs = append(errs, errors.New("KAFKA_TOPIC_PARTITIONS and KAFKA_TOPIC_REPLICATION must be at least 1"))
	}
	return errors.Join(errs...)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "topics:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	cfg, err := config.Load[topicsConfig]()
	if err != nil {
		return err
	}
	client, err := kafkax.NewClient(cfg.Kafka, "topics-tool")
	if err != nil {
		return err
	}
	admin, err := sarama.NewClusterAdminFromClient(client)
	if err != nil {
		return errors.Join(fmt.Errorf("connect to kafka: %w", err), client.Close())
	}
	// Closing the admin also closes the client.
	defer func() { err = errors.Join(err, admin.Close()) }()

	created := 0
	create := func(name string, partitions int32, retention time.Duration) error {
		retentionMS := strconv.FormatInt(retention.Milliseconds(), 10)
		err := admin.CreateTopic(name, &sarama.TopicDetail{
			NumPartitions:     partitions,
			ReplicationFactor: cfg.Replication,
			ConfigEntries:     map[string]*string{"retention.ms": &retentionMS},
		}, false)
		if errors.Is(err, sarama.ErrTopicAlreadyExists) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("create %s: %w", name, err)
		}
		created++
		return nil
	}

	for _, name := range topics {
		if err := create(name, cfg.Partitions, topicRetention); err != nil {
			return err
		}
	}
	for _, group := range consumerGroups {
		if err := create(group+".dlq", 1, dlqRetention); err != nil {
			return err
		}
	}
	fmt.Printf("%d topics ready, %d created\n", len(topics)+len(consumerGroups), created)
	return nil
}
