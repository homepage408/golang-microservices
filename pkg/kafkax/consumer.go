package kafkax

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/IBM/sarama"

	"github.com/homepage408/golang-microservices/pkg/backoff"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/requestid"
)

// DefaultHandlerTimeout limits one call of a Handler.
const DefaultHandlerTimeout = 10 * time.Second

var errPanic = errors.New("handler panicked")

// Handler processes one message. It can get the same message more than once,
// and is called concurrently for different partitions. Its context ends after
// ConsumerOptions.HandlerTimeout.
type Handler func(ctx context.Context, m Message) error

// Publisher sends messages and returns one result for each.
type Publisher interface {
	Publish(ctx context.Context, messages ...Message) []error
}

// ConsumerOptions configures a Consumer. Zero values select the defaults.
type ConsumerOptions struct {
	Service     string
	Topic       string
	Handler     Handler
	DeadLetters Publisher
	Log         *slog.Logger

	// MaxAttempts limits retries of errors that may be caused by the message.
	MaxAttempts int
	// HandlerTimeout must stay below the time a service has for shutting down
	// and the time Kafka allows for a rebalance, 60 seconds.
	HandlerTimeout time.Duration
	RetryMin       time.Duration
	RetryMax       time.Duration
}

// Consumer reads one topic, and the retry topic of its group. A message is
// only committed after it was handled or stored in the dead letter queue.
type Consumer struct {
	opts   ConsumerOptions
	group  string
	client sarama.Client
	log    *slog.Logger
}

// NewConsumer returns a consumer that connects when it runs.
func NewConsumer(c Config, opts ConsumerOptions) (*Consumer, error) {
	consumer := newConsumer(opts)
	client, err := newClient(c, opts.Service, func(sc *sarama.Config) {
		sc.Consumer.Offsets.Initial = sarama.OffsetOldest
		sc.Consumer.Offsets.AutoCommit.Enable = false
		sc.Consumer.Return.Errors = true
	})
	if err != nil {
		return nil, err
	}
	consumer.client = client
	return consumer, nil
}

func newConsumer(opts ConsumerOptions) *Consumer {
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = 5
	}
	if opts.HandlerTimeout == 0 {
		opts.HandlerTimeout = DefaultHandlerTimeout
	}
	if opts.RetryMin == 0 {
		opts.RetryMin = 500 * time.Millisecond
	}
	if opts.RetryMax == 0 {
		opts.RetryMax = 30 * time.Second
	}
	group := events.Group(opts.Service, opts.Topic)
	return &Consumer{opts: opts, group: group, log: opts.Log.With("group", group)}
}

// Close releases the connections. Call it after Run has returned.
func (c *Consumer) Close() error { return c.client.Close() }

// Run consumes until ctx is done. The messages in progress are finished and
// committed before it returns. It survives outages of Kafka.
func (c *Consumer) Run(ctx context.Context) error {
	group, err := sarama.NewConsumerGroupFromClient(c.group, c.client)
	if err != nil {
		return fmt.Errorf("create consumer group %s: %w", c.group, err)
	}
	logged := make(chan struct{})
	go func() {
		defer close(logged)
		for err := range group.Errors() {
			c.log.Warn("consumer error", "error", err)
		}
	}()

	topics := []string{c.opts.Topic, events.RetryTopic(c.group)}
	for failures := 0; ctx.Err() == nil; {
		// Consume returns after every rebalance and has to be called again.
		started := time.Now()
		err := group.Consume(ctx, topics, c)
		if err == nil || ctx.Err() != nil {
			failures = 0
			continue
		}
		if time.Since(started) > c.opts.RetryMax {
			failures = 0
		}
		failures++
		c.log.Warn("cannot consume, trying again", "error", err)
		backoff.Sleep(ctx, backoff.Delay(failures, c.opts.RetryMin, c.opts.RetryMax))
	}
	// Without Kafka, the consumer cannot say goodbye. Nothing is lost then: the
	// group removes it after a timeout, and offsets were already committed.
	if err := group.Close(); err != nil {
		c.log.Warn("could not leave the consumer group", "error", err)
	}
	<-logged
	return nil
}

// Setup implements sarama.ConsumerGroupHandler.
func (c *Consumer) Setup(s sarama.ConsumerGroupSession) error {
	c.log.Info("partitions assigned", "claims", s.Claims())
	return nil
}

// Cleanup implements sarama.ConsumerGroupHandler.
func (c *Consumer) Cleanup(sarama.ConsumerGroupSession) error { return nil }

// ConsumeClaim implements sarama.ConsumerGroupHandler. It handles the messages
// of one partition in order.
func (c *Consumer) ConsumeClaim(session sarama.ConsumerGroupSession, claim sarama.ConsumerGroupClaim) error {
	ctx := session.Context()
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-claim.Messages():
			// Both cases can be ready. A new message must not start then.
			if !ok || ctx.Err() != nil {
				return nil
			}
			if !c.process(ctx, received(m)) {
				return nil
			}
			session.MarkMessage(m, "")
			session.Commit()
		}
	}
}

// process returns true when the message is done and can be committed, and false
// when the session ended first. Kafka then delivers the message again.
func (c *Consumer) process(ctx context.Context, m Message) bool {
	requestID := requestid.Ensure(m.Headers[HeaderRequestID])
	log := c.log.With("request_id", requestID, "topic", m.Topic, "partition", m.Partition, "offset", m.Offset)

	counted := 0
	for try := 1; ; try++ {
		err := c.attempt(requestid.NewContext(ctx, requestID), log, m)
		if err == nil {
			log.Info("message handled", "tries", try)
			return true
		}
		kind := classify(err)
		if kind != kindUnavailable {
			counted++
		}
		if kind == kindPermanent || counted >= c.opts.MaxAttempts {
			return c.deadLetter(ctx, log, m, reason(err))
		}
		log.Warn("message failed, trying again", "tries", try, "unavailable", kind == kindUnavailable, "error", err)
		if !backoff.Sleep(ctx, backoff.Delay(try, c.opts.RetryMin, c.opts.RetryMax)) {
			return false
		}
	}
}

// attempt calls the handler once. The end of the session does not interrupt it:
// its result can still be committed, and the timeout limits the wait.
func (c *Consumer) attempt(ctx context.Context, log *slog.Logger, m Message) (err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.opts.HandlerTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			// The value can contain message data, so only its type is logged.
			log.Error("handler panicked", "type", fmt.Sprintf("%T", r), "stack", string(debug.Stack()))
			err = errPanic
		}
	}()
	return c.opts.Handler(ctx, m)
}

// deadLetter keeps trying, because committing without a copy loses the message.
func (c *Consumer) deadLetter(ctx context.Context, log *slog.Logger, m Message, reason string) bool {
	dead := Message{
		Topic: events.DeadLetterTopic(c.group), Key: m.Key, Value: m.Value,
		Headers: maps.Clone(m.Headers),
	}
	if dead.Headers == nil {
		dead.Headers = map[string]string{}
	}
	if m.Topic != events.RetryTopic(c.group) || dead.Headers[HeaderOriginTopic] == "" {
		dead.Headers[HeaderOriginTopic] = m.Topic
		dead.Headers[HeaderOriginPartition] = strconv.Itoa(int(m.Partition))
		dead.Headers[HeaderOriginOffset] = strconv.FormatInt(m.Offset, 10)
	}
	dead.Headers[HeaderReason] = reason
	dead.Headers[HeaderFailedAt] = time.Now().UTC().Format(time.RFC3339)

	for try := 1; ; try++ {
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.opts.HandlerTimeout)
		err := errors.Join(c.opts.DeadLetters.Publish(sendCtx, dead)...)
		cancel()
		if err == nil {
			log.Error("message moved to the dead letter queue", "reason", reason)
			return true
		}
		log.Error("dead letter queue not writable, holding the message", "reason", reason, "error", err)
		if !backoff.Sleep(ctx, backoff.Delay(try, c.opts.RetryMin, c.opts.RetryMax)) {
			return false
		}
	}
}
