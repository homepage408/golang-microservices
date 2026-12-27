package kafkax

import (
	"github.com/IBM/sarama"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Headers of every event.
const (
	HeaderEventType    = "event_type"
	HeaderEventVersion = "event_version"
	HeaderRequestID    = "request_id"
)

// Headers that are added when a message moves to a dead letter queue. The
// origin stays the same when a replayed message fails again.
const (
	HeaderOriginTopic     = "dlq_origin_topic"
	HeaderOriginPartition = "dlq_origin_partition"
	HeaderOriginOffset    = "dlq_origin_offset"
	HeaderReason          = "dlq_reason"
	HeaderFailedAt        = "dlq_failed_at"
)

// Message is a Kafka message. Partition and Offset are only set on messages
// that were received.
type Message struct {
	Topic     string
	Key       string
	Value     []byte
	Headers   map[string]string
	Partition int32
	Offset    int64
}

// Decode reads the payload of an event. Unknown fields are skipped, so that a
// producer can add fields before its consumers know them.
func Decode(m Message, event proto.Message) error {
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(m.Value, event); err != nil {
		// The cause can quote the payload, so it is left out.
		return Permanent("payload is not a valid " + string(event.ProtoReflect().Descriptor().Name()))
	}
	return nil
}

func received(m *sarama.ConsumerMessage) Message {
	headers := make(map[string]string, len(m.Headers))
	for _, h := range m.Headers {
		headers[string(h.Key)] = string(h.Value)
	}
	return Message{
		Topic: m.Topic, Key: string(m.Key), Value: m.Value, Headers: headers,
		Partition: m.Partition, Offset: m.Offset,
	}
}

func outgoing(m Message) *sarama.ProducerMessage {
	headers := make([]sarama.RecordHeader, 0, len(m.Headers))
	for key, value := range m.Headers {
		headers = append(headers, sarama.RecordHeader{Key: []byte(key), Value: []byte(value)})
	}
	return &sarama.ProducerMessage{
		Topic: m.Topic, Key: sarama.StringEncoder(m.Key), Value: sarama.ByteEncoder(m.Value), Headers: headers,
	}
}
