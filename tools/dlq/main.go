// Command dlq shows and replays messages that a consumer group gave up on. It
// never prints payloads, because they contain personal data.
//
//	dlq list                 counts the messages of every group
//	dlq list <group>         lists the messages of one group
//	dlq replay <group>       hands them to that group again
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/events"
	"github.com/homepage408/golang-microservices/pkg/kafkax"
)

const clientID = "dlq-tool"

type dlqConfig struct {
	config.Base
	Kafka kafkax.Config
}

func (c dlqConfig) Validate() error { return errors.Join(c.Base.Validate(), c.Kafka.Validate(c.Env)) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dlq:", err)
		stop()
		os.Exit(1) //nolint:gocritic // stop was called
	}
}

func run(ctx context.Context, args []string) (err error) {
	group := ""
	if len(args) == 2 {
		group = args[1]
	}
	if len(args) == 0 || len(args) > 2 || (args[0] != "list" && args[0] != "replay") || (args[0] == "replay" && group == "") {
		return errors.New("usage: dlq list [group] | dlq replay <group>")
	}
	if group != "" && !slices.Contains(events.Groups(), group) {
		return fmt.Errorf("unknown consumer group %q, known are:\n  %s", group, strings.Join(events.Groups(), "\n  "))
	}

	cfg, err := config.Load[dlqConfig]()
	if err != nil {
		return err
	}
	client, err := kafkax.NewClient(cfg.Kafka, clientID)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, client.Close()) }()
	queues := kafkax.NewDeadLetters(client)

	switch {
	case args[0] == "replay":
		return replay(ctx, cfg.Kafka, queues, group)
	case group != "":
		return list(ctx, queues, group)
	default:
		return count(queues)
	}
}

func count(queues *kafkax.DeadLetters) error {
	out := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(out, "GROUP\tMESSAGES")
	for _, group := range events.Groups() {
		n, err := queues.Count(group)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "%s\t%d\n", group, n)
	}
	return out.Flush()
}

func list(ctx context.Context, queues *kafkax.DeadLetters, group string) error {
	out := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(out, "FAILED AT\tREASON\tKEY\tORIGIN\tREQUEST ID")
	err := queues.List(ctx, group, func(m kafkax.Message) error {
		// Quoted, because the values come from outside this program.
		_, err := fmt.Fprintf(out, "%q\t%q\t%q\t%q\t%q\n",
			m.Headers[kafkax.HeaderFailedAt], m.Headers[kafkax.HeaderReason], m.Key,
			m.Headers[kafkax.HeaderOriginTopic]+"/"+m.Headers[kafkax.HeaderOriginPartition]+"/"+m.Headers[kafkax.HeaderOriginOffset],
			m.Headers[kafkax.HeaderRequestID])
		return err
	})
	return errors.Join(err, out.Flush())
}

func replay(ctx context.Context, cfg kafkax.Config, queues *kafkax.DeadLetters, group string) error {
	producer, err := kafkax.NewProducer(cfg, clientID)
	if err != nil {
		return err
	}
	n, err := queues.Replay(ctx, group, producer)
	fmt.Printf("%d messages handed to %s again\n", n, group)
	return errors.Join(err, producer.Close(context.WithoutCancel(ctx)))
}
