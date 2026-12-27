package kafkax

import (
	"context"
	"errors"

	"github.com/IBM/sarama"
)

// Producer publishes messages and waits until all in-sync replicas have them.
// It is safe for concurrent use, one call at a time reaches Kafka.
type Producer struct {
	client sarama.Client
	// turn holds one token, owned by the call that may use current.
	turn    chan struct{}
	current sarama.SyncProducerContext
}

// NewProducer returns a producer that connects on first use. The caller must
// close it.
func NewProducer(c Config, clientID string) (*Producer, error) {
	client, err := newClient(c, clientID, func(sc *sarama.Config) {
		sc.Producer.RequiredAcks = sarama.WaitForAll
		sc.Producer.Idempotent = true
		sc.Net.MaxOpenRequests = 1 // required by Idempotent
		sc.Producer.Compression = sarama.CompressionSnappy
		sc.Producer.Return.Successes = true
		sc.Producer.Return.Errors = true
	})
	if err != nil {
		return nil, err
	}
	return &Producer{client: client, turn: make(chan struct{}, 1)}, nil
}

// Ping checks that a broker answers.
func (p *Producer) Ping(ctx context.Context) error { return Ping(ctx, p.client) }

// Publish sends messages and returns one result for each, in the same order. A
// message with an error may still have been delivered.
func (p *Producer) Publish(ctx context.Context, messages ...Message) []error {
	results := make([]error, len(messages))
	fail := func(err error) []error {
		for i := range results {
			results[i] = err
		}
		return results
	}

	select {
	case p.turn <- struct{}{}:
		defer func() { <-p.turn }()
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	producer, err := p.connect(ctx)
	if err != nil {
		return fail(err)
	}

	batch := make([]*sarama.ProducerMessage, len(messages))
	index := make(map[*sarama.ProducerMessage]int, len(messages))
	for i, m := range messages {
		batch[i] = outgoing(m)
		index[batch[i]] = i
	}
	err = producer.SendMessagesContext(ctx, batch)
	if err == nil {
		return results
	}

	// After a failure the sequence numbers of an idempotent producer can be out
	// of step with the broker, so the next call starts with a new one. Closing
	// waits for messages in flight, possibly for a long time.
	p.current = nil
	go func() { _ = producer.Close() }()

	var failed sarama.ProducerErrors
	if !errors.As(err, &failed) {
		return fail(err)
	}
	for _, f := range failed {
		results[index[f.Msg]] = f.Err
	}
	return results
}

// connect returns the current producer or creates one. Creating an idempotent
// producer asks a broker for an ID, which does not stop when ctx is done.
func (p *Producer) connect(ctx context.Context) (sarama.SyncProducerContext, error) {
	if p.current != nil {
		return p.current, nil
	}
	type result struct {
		producer sarama.SyncProducer
		err      error
	}
	created := make(chan result, 1)
	go func() {
		producer, err := sarama.NewSyncProducerFromClient(p.client)
		created <- result{producer, err}
	}()

	select {
	case r := <-created:
		if r.err != nil {
			return nil, r.err
		}
		producer, ok := r.producer.(sarama.SyncProducerContext)
		if !ok {
			return nil, errors.Join(errors.New("kafka producer has no context support"), r.producer.Close())
		}
		p.current = producer
		return producer, nil
	case <-ctx.Done():
		go func() {
			if r := <-created; r.err == nil {
				_ = r.producer.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// Close waits for a running Publish and releases the connections.
func (p *Producer) Close(ctx context.Context) error {
	select {
	case p.turn <- struct{}{}: // kept, so that later calls cannot continue
	case <-ctx.Done():
		return errors.Join(ctx.Err(), p.client.Close())
	}
	var err error
	if p.current != nil {
		err = p.current.Close()
	}
	return errors.Join(err, p.client.Close())
}
