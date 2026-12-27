// Package kafkax publishes and consumes Kafka messages.
package kafkax

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"time"

	"github.com/IBM/sarama"

	"github.com/homepage408/golang-microservices/pkg/config"
)

// Config holds the connection settings.
type Config struct {
	Brokers  []string      `env:"KAFKA_BROKERS,required,notEmpty"`
	Username string        `env:"KAFKA_USERNAME"`
	Password config.Secret `env:"KAFKA_PASSWORD"`
	TLS      bool          `env:"KAFKA_TLS" envDefault:"true"`
}

// Validate checks the settings for the given environment. Outside local, both
// encryption and credentials are mandatory.
func (c Config) Validate(env config.Environment) error {
	var errs []error
	if (c.Username == "") != (c.Password == "") {
		errs = append(errs, errors.New("KAFKA_USERNAME and KAFKA_PASSWORD must be set together"))
	}
	if !env.IsLocal() {
		if !c.TLS {
			errs = append(errs, fmt.Errorf("KAFKA_TLS must be true when ENV=%s", env))
		}
		if c.Username == "" {
			errs = append(errs, fmt.Errorf("KAFKA_USERNAME and KAFKA_PASSWORD are required when ENV=%s", env))
		}
	}
	return errors.Join(errs...)
}

// NewClient returns a client that connects on first use, because services must
// keep working while Kafka is down. The caller must close the client.
func NewClient(c Config, clientID string) (sarama.Client, error) {
	return newClient(c, clientID, func(*sarama.Config) {})
}

func newClient(c Config, clientID string, adjust func(*sarama.Config)) (sarama.Client, error) {
	sc := sarama.NewConfig()
	sc.ClientID = clientID
	// The protocol version is pinned, so that a library update cannot change it.
	sc.Version = sarama.V4_0_0_0
	sc.Net.DialTimeout = 5 * time.Second
	sc.Net.ReadTimeout = 10 * time.Second
	sc.Net.WriteTimeout = 10 * time.Second
	// Without a full metadata fetch, creating the client needs no connection.
	sc.Metadata.Full = false
	sc.Metadata.Timeout = 10 * time.Second
	sc.Metadata.AllowAutoTopicCreation = false
	if c.TLS {
		sc.Net.TLS.Enable = true
		sc.Net.TLS.Config = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if c.Username != "" {
		sc.Net.SASL.Enable = true
		sc.Net.SASL.Mechanism = sarama.SASLTypePlaintext
		sc.Net.SASL.User = c.Username
		sc.Net.SASL.Password = c.Password.Reveal()
	}

	adjust(sc)

	client, err := sarama.NewClient(c.Brokers, sc)
	if err != nil {
		return nil, fmt.Errorf("create kafka client: %w", err)
	}
	return client, nil
}

// Ping checks that a broker answers. It returns when ctx is done, even though
// the underlying request may still be running.
func Ping(ctx context.Context, client sarama.Client) error {
	done := make(chan error, 1)
	go func() {
		_, err := client.RefreshController()
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
