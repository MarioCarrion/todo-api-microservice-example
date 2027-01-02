//go:build kafka

package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/confluentinc/confluent-kafka-go/v2/kafka"

	cmdinternal "github.com/MarioCarrion/todo-api-microservice-example/cmd/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
	internalkafka "github.com/MarioCarrion/todo-api-microservice-example/internal/kafka"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/service"
)

// flushTimeout is how long Close waits for messages still in flight to be delivered. It's short so the whole
// shutdown fits in the time a container is given to stop.
const flushTimeout = 3 * time.Second

// KafkaMessageBroker represents Kafka as a Message Broker.
type KafkaMessageBroker struct {
	producer  *cmdinternal.KafkaProducer
	publisher service.TaskMessageBrokerPublisher
}

// NewMessageBrokerPublisher initializes a new Kafka Broker. It starts a goroutine reading the producer's events,
// which exits when Close closes the producer.
func NewMessageBrokerPublisher( //nolint: ireturn
	ctx context.Context,
	conf *envvar.Configuration,
	logger *slog.Logger,
) (MessageBrokerPublisher, error) {
	producer, err := cmdinternal.NewKafkaProducer(ctx, conf)
	if err != nil {
		return nil, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "internal.NewKafkaProducer")
	}

	// The events are logged while the producer runs, after ctx, which is only for starting, is canceled.
	logCtx := context.WithoutCancel(ctx)

	// Messages are published without waiting for the broker, so delivery reports and client errors are sent to
	// this channel. It must be read so it doesn't fill up, and failed deliveries are logged.
	go func() {
		for e := range producer.Producer.Events() {
			switch evt := e.(type) {
			case *kafka.Message:
				if err := evt.TopicPartition.Error; err != nil {
					logger.ErrorContext(logCtx, "kafka message not delivered", slog.Any("error", err))
				}
			case kafka.Error:
				logger.ErrorContext(logCtx, "kafka producer", slog.Any("error", evt))
			}
		}
	}()

	return &KafkaMessageBroker{
		producer:  producer,
		publisher: internalkafka.NewTask(producer.Producer, producer.Topic),
	}, nil
}

// Publisher returns the Kafka broker.
func (m *KafkaMessageBroker) Publisher() service.TaskMessageBrokerPublisher { //nolint: ireturn
	return m.publisher
}

// Close delivers the messages still in flight and closes the broker. Messages not delivered within flushTimeout
// are dropped, otherwise closing would wait for them until "message.timeout.ms" expires.
func (m *KafkaMessageBroker) Close() error {
	remaining := m.producer.Producer.Flush(int(flushTimeout.Milliseconds()))
	if remaining > 0 {
		_ = m.producer.Producer.Purge(kafka.PurgeQueue | kafka.PurgeInFlight)
	}

	m.producer.Producer.Close()

	if remaining > 0 {
		return internal.NewErrorf(internal.ErrorCodeUnknown, "%d messages not delivered", remaining)
	}

	return nil
}
