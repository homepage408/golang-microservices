package kafkax

import (
	"context"
	"errors"
	"fmt"

	"github.com/IBM/sarama"

	"github.com/homepage408/golang-microservices/pkg/events"
)

// DeadLetters gives operators access to the dead letter queues. A queue only
// holds messages that were not replayed yet.
type DeadLetters struct{ client sarama.Client }

// NewDeadLetters uses client, which stays open.
func NewDeadLetters(client sarama.Client) *DeadLetters { return &DeadLetters{client} }

// Count returns the number of messages in the queue of a group.
func (d *DeadLetters) Count(group string) (int64, error) {
	var total int64
	err := d.eachPartition(group, func(_ int32, oldest, next int64) error {
		total += next - oldest
		return nil
	})
	return total, err
}

// List calls fn for each message that is in the queue of a group now.
func (d *DeadLetters) List(ctx context.Context, group string, fn func(Message) error) error {
	return d.eachPartition(group, func(partition int32, oldest, next int64) error {
		return d.read(ctx, events.DeadLetterTopic(group), partition, oldest, next, fn)
	})
}

// Replay moves the messages that are in the queue of a group now to its retry
// topic, and returns their number. A message is removed from the queue only
// after it was published, so after an error it can be replayed twice.
func (d *DeadLetters) Replay(ctx context.Context, group string, to Publisher) (int, error) {
	admin, err := sarama.NewClusterAdminFromClient(d.client)
	if err != nil {
		return 0, fmt.Errorf("connect to kafka: %w", err)
	}
	topic, replayed := events.DeadLetterTopic(group), 0
	err = d.eachPartition(group, func(partition int32, oldest, next int64) error {
		done := oldest
		readErr := d.read(ctx, topic, partition, oldest, next, func(m Message) error {
			m.Topic = events.RetryTopic(group)
			if err := errors.Join(to.Publish(ctx, m)...); err != nil {
				return fmt.Errorf("publish to %s: %w", m.Topic, err)
			}
			done = m.Offset + 1
			replayed++
			return nil
		})
		if done == oldest {
			return readErr
		}
		if err := admin.DeleteRecords(topic, map[int32]int64{partition: done}); err != nil {
			readErr = errors.Join(readErr, fmt.Errorf("remove replayed messages from %s: %w", topic, err))
		}
		return readErr
	})
	return replayed, err
}

func (d *DeadLetters) eachPartition(group string, fn func(partition int32, oldest, next int64) error) error {
	topic := events.DeadLetterTopic(group)
	partitions, err := d.client.Partitions(topic)
	if err != nil {
		return fmt.Errorf("read partitions of %s: %w", topic, err)
	}
	for _, partition := range partitions {
		oldest, err := d.client.GetOffset(topic, partition, sarama.OffsetOldest)
		if err != nil {
			return fmt.Errorf("read offsets of %s: %w", topic, err)
		}
		next, err := d.client.GetOffset(topic, partition, sarama.OffsetNewest)
		if err != nil {
			return fmt.Errorf("read offsets of %s: %w", topic, err)
		}
		if err := fn(partition, oldest, next); err != nil {
			return err
		}
	}
	return nil
}

func (d *DeadLetters) read(ctx context.Context, topic string, partition int32, from, until int64, fn func(Message) error) (err error) {
	if from >= until {
		return nil
	}
	consumer, err := sarama.NewConsumerFromClient(d.client)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, consumer.Close()) }()
	messages, err := consumer.ConsumePartition(topic, partition, from)
	if err != nil {
		return fmt.Errorf("read %s: %w", topic, err)
	}
	defer func() { err = errors.Join(err, messages.Close()) }()

	for {
		select {
		case m, ok := <-messages.Messages():
			if !ok {
				return fmt.Errorf("read %s: stopped before the end", topic)
			}
			if err := fn(received(m)); err != nil {
				return err
			}
			if m.Offset+1 >= until {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
