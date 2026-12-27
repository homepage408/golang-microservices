package testkit

import (
	"context"
	"math/rand/v2"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/IBM/sarama"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/homepage408/golang-microservices/pkg/kafkax"
)

// Keep in step with docker-compose.yml.
const kafkaImage = "apache/kafka:4.3.2"

const loopback = "127.0.0.1"

// Kafka is a broker with a fixed address, known before it starts.
type Kafka struct {
	Config    kafkax.Config
	port      uint16
	container testcontainers.Container
}

// NewKafka reserves an address. Nothing listens there until Start.
func NewKafka(t testing.TB) *Kafka {
	t.Helper()
	port := reservePort(t)
	return &Kafka{port: port, Config: kafkax.Config{Brokers: []string{net.JoinHostPort(loopback, strconv.Itoa(int(port)))}}}
}

// Start runs the broker until the test ends.
func (k *Kafka) Start(t testing.TB) {
	t.Helper()
	c, err := testcontainers.Run(t.Context(), kafkaImage,
		testcontainers.WithEnv(map[string]string{
			"KAFKA_NODE_ID":                                  "1",
			"KAFKA_PROCESS_ROLES":                            "broker,controller",
			"KAFKA_CONTROLLER_QUORUM_VOTERS":                 "1@localhost:9093",
			"KAFKA_CONTROLLER_LISTENER_NAMES":                "CONTROLLER",
			"KAFKA_LISTENERS":                                "INTERNAL://:29092,EXTERNAL://:9092,CONTROLLER://:9093",
			"KAFKA_ADVERTISED_LISTENERS":                     "INTERNAL://localhost:29092,EXTERNAL://" + k.Config.Brokers[0],
			"KAFKA_LISTENER_SECURITY_PROTOCOL_MAP":           "INTERNAL:PLAINTEXT,EXTERNAL:PLAINTEXT,CONTROLLER:PLAINTEXT",
			"KAFKA_INTER_BROKER_LISTENER_NAME":               "INTERNAL",
			"KAFKA_AUTO_CREATE_TOPICS_ENABLE":                "false",
			"KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR":         "1",
			"KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR": "1",
			"KAFKA_TRANSACTION_STATE_LOG_MIN_ISR":            "1",
			"KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS":         "0",
			"KAFKA_HEAP_OPTS":                                "-Xms256m -Xmx512m",
		}),
		withFixedPort("9092/tcp", k.port),
		testcontainers.WithWaitStrategyAndDeadline(2*time.Minute, wait.ForLog("Kafka Server started")),
	)
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		t.Fatalf("start kafka: %v", err)
	}
	k.container = c
}

// CreateTopics creates topics with three partitions.
func (k *Kafka) CreateTopics(t testing.TB, names ...string) {
	t.Helper()
	admin, err := sarama.NewClusterAdminFromClient(k.Client(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := admin.CreateTopic(name, &sarama.TopicDetail{NumPartitions: 3, ReplicationFactor: 1}, false); err != nil {
			t.Fatalf("create topic %s: %v", name, err)
		}
	}
}

// Client returns a client that is closed when the test ends.
func (k *Kafka) Client(t testing.TB) sarama.Client {
	t.Helper()
	client, err := kafkax.NewClient(k.Config, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// Producer returns a producer that is closed when the test ends.
func (k *Kafka) Producer(t testing.TB) *kafkax.Producer {
	t.Helper()
	producer, err := kafkax.NewProducer(k.Config, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = producer.Close(context.Background()) })
	return producer
}

// withFixedPort publishes a container port at a known port of this machine, so
// that the address survives a restart of the container.
func withFixedPort(containerPort string, hostPort uint16) testcontainers.CustomizeRequestOption {
	return func(req *testcontainers.GenericContainerRequest) error {
		req.ExposedPorts = append(req.ExposedPorts, containerPort)
		return testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
			hc.PortBindings = network.PortMap{network.MustParsePort(containerPort): {{
				HostIP: netip.MustParseAddr(loopback), HostPort: strconv.Itoa(int(hostPort)),
			}}}
		})(req)
	}
}

// reservePort returns a free port below the range from which the system and
// Docker pick ports for others.
func reservePort(t testing.TB) uint16 {
	t.Helper()
	for range 100 {
		port := uint16(20000 + rand.IntN(10000)) //nolint:gosec // not security related, and always fits
		lis, err := net.Listen("tcp", net.JoinHostPort(loopback, strconv.Itoa(int(port))))
		if err == nil {
			_ = lis.Close()
			return port
		}
	}
	t.Fatal("no free port found")
	return 0
}
