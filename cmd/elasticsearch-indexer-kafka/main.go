package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/confluentinc/confluent-kafka-go/v2/kafka"

	"github.com/MarioCarrion/todo-api-microservice-example/cmd/internal"
	internaldomain "github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/elasticsearch"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
	internalkafka "github.com/MarioCarrion/todo-api-microservice-example/internal/kafka"
)

func main() {
	var env string

	flag.StringVar(&env, "env", "", "Environment Variables filename")
	flag.Parse()

	errC, err := run(env)
	if err != nil {
		log.Fatalf("Couldn't run: %s", err)
	}

	if err := <-errC; err != nil {
		log.Fatalf("Error while running: %s", err)
	}
}

func run(env string) (<-chan error, error) {
	logger := internal.NewLogger()

	// Canceled by a signal received while starting, so the calls waiting on a dependency return instead of delaying
	// the exit. Signals received afterwards are handled by the context created below, before this one is stopped.
	startCtx, stopStart := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT)
	defer stopStart()

	if err := envvar.Load(env); err != nil {
		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "envvar.Load")
	}

	vault, err := internal.NewVaultProvider()
	if err != nil {
		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "internal.NewVaultProvider")
	}

	conf := envvar.New(vault)

	//-

	esClient, err := internal.NewElasticSearch(startCtx, conf)
	if err != nil {
		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "internal.NewElasticSearch")
	}

	kafka, err := internal.NewKafkaConsumer(startCtx, conf, "elasticsearch-indexer")
	if err != nil {
		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "internal.NewKafkaConsumer")
	}

	//-

	srv := &Server{
		logger: logger,
		kafka:  kafka,
		task:   elasticsearch.NewTask(esClient),
		doneC:  make(chan struct{}),
		closeC: make(chan struct{}),
	}

	errC := make(chan error, 1)

	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
		syscall.SIGQUIT)

	go func() {
		// The consumer stops by itself when it can't continue, because it would skip a message or after a fatal
		// consumer error. The process then exits with an error so it can be restarted from the last committed offset.
		select {
		case <-ctx.Done():
			logger.Info("Shutdown signal received")
		case <-srv.doneC:
			logger.Error("Consumer stopped")
		}

		ctxTimeout, cancel := context.WithTimeout(context.Background(), consumerStopTimeout)

		// The error is sent to errC only after cleaning up, main exits as soon as it receives one.
		var err error

		defer func() {
			if err != nil {
				errC <- err
			}

			stop()
			cancel()
			close(errC)
		}()

		err = srv.Shutdown(ctxTimeout) //nolint: contextcheck

		// The consumer must not be closed while polling, it's only closed once the consuming goroutine exits. That
		// includes when it stopped by itself with an error, so it still leaves the consumer group cleanly.
		select {
		case <-srv.doneC:
		default:
			return
		}

		logger.Info("Closing Kafka consumer")

		if err = errors.Join(err, closeConsumer(kafka.Consumer)); err != nil {
			return
		}

		logger.Info("Shutdown completed")
	}()

	go func() {
		logger.Info("Listening and serving")

		srv.ListenAndServe()
	}()

	return errC, nil
}

const (
	// pollTimeout is how long each poll waits for a message.
	pollTimeout = 150 * time.Millisecond

	// retryBackoff is how long to wait before processing a failed message again.
	retryBackoff = time.Second

	// handleTimeout is the longest a message waits for Elasticsearch, it must be shorter than max.poll.interval.ms.
	handleTimeout = 10 * time.Second

	// consumerStopTimeout is the longest shutdown waits for the consuming goroutine to stop, and
	// consumerCloseTimeout for the consumer to close afterwards. Together they must be shorter than the time the
	// process is given to stop ("stop_grace_period" in compose.common.yml), so a hang is logged as a timeout
	// instead of the process being killed.
	consumerStopTimeout  = 4 * time.Second
	consumerCloseTimeout = 5 * time.Second
)

// Server indexes the tasks received from Kafka.
type Server struct {
	logger *slog.Logger
	kafka  *internal.KafkaConsumer
	task   *elasticsearch.Task
	doneC  chan struct{}
	closeC chan struct{}
	err    error // set by the consuming goroutine before closing doneC
}

// ListenAndServe starts consuming messages in a new goroutine. The goroutine exits after Shutdown is called, or
// by itself when consuming fails, and closes doneC when it does.
func (s *Server) ListenAndServe() {
	go func() {
		defer close(s.doneC)

		// Canceled by Shutdown, it stops a request to Elasticsearch still running.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		go func() {
			select {
			case <-s.closeC:
				cancel()
			case <-ctx.Done():
			}
		}()

		s.err = s.consume(ctx)

		s.logger.InfoContext(ctx, "No more messages to consume. Exiting.")
	}()
}

// Shutdown stops consuming messages and waits for the consuming goroutine to exit, it returns the error that
// stopped the goroutine, if any.
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.InfoContext(ctx, "Shutting down server")

	close(s.closeC)

	select {
	case <-ctx.Done():
		return internaldomain.WrapErrorf(ctx.Err(), internaldomain.ErrorCodeUnknown, "consumer did not stop in time")
	case <-s.doneC:
		if s.err != nil {
			return internaldomain.WrapErrorf(s.err, internaldomain.ErrorCodeUnknown, "consume")
		}

		return nil
	}
}

// consume processes messages until Shutdown is called. It returns an error when it can't continue: when it would
// skip a message or after a fatal consumer error.
func (s *Server) consume(ctx context.Context) error {
	for {
		select {
		case <-s.closeC:
			return nil
		default:
		}

		switch evt := s.kafka.Consumer.Poll(int(pollTimeout.Milliseconds())).(type) {
		case *kafka.Message:
			if err := s.handle(ctx, evt); err != nil {
				s.logger.ErrorContext(ctx, "Couldn't process message, retrying", slog.Any("error", err))

				if err := s.retry(evt); err != nil {
					return err
				}

				continue
			}

			if _, err := s.kafka.Consumer.CommitMessage(evt); err != nil {
				s.logger.ErrorContext(ctx, "commit failed", slog.Any("error", err))
			}
		case kafka.Error:
			// librdkafka recovers from non-fatal errors by itself, after a fatal one the consumer can't be used.
			if evt.IsFatal() {
				return internaldomain.WrapErrorf(evt, internaldomain.ErrorCodeUnknown, "fatal Kafka consumer error")
			}

			s.logger.ErrorContext(ctx, "Kafka consumer error", slog.Any("error", evt))
		}
	}
}

// handle processes a message. Messages that can never be processed, invalid ones or ones Elasticsearch rejects,
// are logged and return nil so they are committed, an error means the message must be processed again.
func (s *Server) handle(ctx context.Context, msg *kafka.Message) error {
	var evt struct {
		Type  string
		Value internaldomain.Task
	}

	if err := json.NewDecoder(bytes.NewReader(msg.Value)).Decode(&evt); err != nil {
		s.logger.InfoContext(ctx, "Ignoring message, invalid", slog.Any("error", err))

		return nil
	}

	// The Elasticsearch client has no response timeout, without one a request that never gets a response blocks
	// the consumer, which then stops polling and is removed from the consumer group.
	ctx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()

	var err error

	switch evt.Type {
	case internalkafka.TaskUpdatedMessageType, internalkafka.TaskCreatedMessageType:
		err = s.task.Index(ctx, evt.Value)
	case internalkafka.TaskDeletedMessageType:
		err = s.task.Delete(ctx, evt.Value.ID)
	default:
		s.logger.InfoContext(ctx, "Ignoring message, unknown type", slog.String("type", evt.Type))

		return nil
	}

	if ierr, ok := errors.AsType[*internaldomain.Error](err); ok && ierr.Code() == internaldomain.ErrorCodeInvalidArgument {
		s.logger.ErrorContext(ctx, "Ignoring message, rejected by Elasticsearch", slog.String("type", evt.Type), slog.Any("error", err))

		return nil
	}

	if err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "%s", evt.Type)
	}

	s.logger.InfoContext(ctx, "Consumed", slog.String("type", evt.Type))

	return nil
}

// retry rewinds the partition to msg so the next poll returns it again, committing a later message would skip
// it. It keeps polling instead of retrying in place, so the consumer is not removed from the group for exceeding
// "max.poll.interval.ms". When rewinding fails it returns an error, consuming must stop because it would skip msg.
func (s *Server) retry(msg *kafka.Message) error {
	res, err := s.kafka.Consumer.SeekPartitions([]kafka.TopicPartition{msg.TopicPartition})
	if err == nil && len(res) == 1 {
		err = res[0].Error
	}

	if err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "SeekPartitions")
	}

	select {
	case <-s.closeC:
	case <-time.After(retryBackoff):
	}

	return nil
}

// closeConsumer closes the consumer, waiting at most consumerCloseTimeout. Closing waits for the broker to
// acknowledge leaving the consumer group and it can block, the limit keeps shutdown shorter than the time a
// container is given to stop. Committed offsets are not affected when it times out.
func closeConsumer(consumer *kafka.Consumer) error {
	closeErrC := make(chan error, 1)

	go func() {
		closeErrC <- consumer.Close()
	}()

	timer := time.NewTimer(consumerCloseTimeout)
	defer timer.Stop()

	select {
	case err := <-closeErrC:
		if err != nil {
			return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "Consumer.Close")
		}

		return nil
	case <-timer.C:
		return internaldomain.NewErrorf(internaldomain.ErrorCodeUnknown, "Consumer.Close: timed out after %s",
			consumerCloseTimeout)
	}
}
