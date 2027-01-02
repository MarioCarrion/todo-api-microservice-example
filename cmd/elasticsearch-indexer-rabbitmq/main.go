package main

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MarioCarrion/todo-api-microservice-example/cmd/internal"
	internaldomain "github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/elasticsearch"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/rabbitmq"
)

const (
	rabbitMQConsumerName = "elasticsearch-indexer"

	// handleTimeout is the longest a message waits for Elasticsearch. The client has no response timeout, without
	// one a request that never gets a response blocks the consumer.
	handleTimeout = 10 * time.Second

	// consumerStopTimeout is the longest shutdown waits for the consuming goroutine to stop, and
	// connectionCloseTimeout for the connection to close afterwards. Together they must be shorter than the time
	// the process is given to stop ("stop_grace_period" in compose.common.yml), so a hang is logged as a timeout
	// instead of the process being killed.
	consumerStopTimeout    = 4 * time.Second
	connectionCloseTimeout = 5 * time.Second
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

	rmq, err := internal.NewRabbitMQ(startCtx, conf)
	if err != nil {
		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "internal.newRabbitMQ")
	}

	//-

	srv := &Server{
		logger: logger,
		rmq:    rmq,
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
		<-ctx.Done()

		logger.Info("Shutdown signal received")

		ctxTimeout, cancel := context.WithTimeout(context.Background(), consumerStopTimeout)

		// The error is sent to errC only after cleaning up, main exits as soon as it receives one.
		err := srv.Shutdown(ctxTimeout) //nolint: contextcheck

		// Buffered, so the close can still finish after timing out.
		closeErrC := make(chan error, 1)

		closeErr := internaldomain.NewErrorf(internaldomain.ErrorCodeUnknown, "rmq.Close: timed out after %s",
			connectionCloseTimeout)
		if internal.WaitTimeout(func() { closeErrC <- rmq.Close() }, connectionCloseTimeout) {
			closeErr = <-closeErrC
		}

		err = errors.Join(err, closeErr)
		if err == nil {
			logger.Info("Shutdown completed")
		}

		if err != nil {
			errC <- err
		}

		stop()
		cancel()
		close(errC)
	}()

	go func() {
		logger.Info("Listening and serving")

		if err := srv.ListenAndServe(); err != nil {
			errC <- err
		}
	}()

	return errC, nil
}

type Server struct {
	logger *slog.Logger
	rmq    *internal.RabbitMQ
	task   *elasticsearch.Task
	doneC  chan struct{} // closed by the consuming goroutine when it exits
	closeC chan struct{} // closed by Shutdown when its deadline expires, it cancels the work still running
}

// ListenAndServe ...
// XXX: Dead Letter Exchange will be implemented in future episodes.
func (s *Server) ListenAndServe() error {
	// Not exclusive: an exclusive queue is deleted when the connection closes, which loses the messages waiting
	// in it every time the indexer restarts.
	queue, err := s.rmq.Channel.QueueDeclare(
		rabbitmq.ExchangeName, // name
		true,                  // durable
		false,                 // delete when unused
		false,                 // exclusive
		false,                 // no-wait
		nil,                   // arguments
	)
	if err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "channel.QueueDeclare")
	}

	err = s.rmq.Channel.QueueBind(
		queue.Name,                  // queue name
		rabbitmq.RoutingKeyWildcard, // routing key
		rabbitmq.ExchangeName,       // exchange
		false,
		nil,
	)
	if err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "channel.QueueBind")
	}

	msgs, err := s.rmq.Channel.Consume(
		queue.Name,           // queue
		rabbitMQConsumerName, // consumer
		false,                // auto-ack
		false,                // exclusive
		false,                // no-local
		false,                // no-wait
		nil,                  // args
	)
	if err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "channel.Consume")
	}

	go func() {
		defer close(s.doneC)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		go func() {
			select {
			case <-s.closeC:
				cancel()
			case <-ctx.Done():
			}
		}()

		for msg := range msgs {
			s.logger.InfoContext(ctx, "Received message: "+msg.RoutingKey)

			// XXX: Instrumentation to be added in a future episode

			switch err := s.handle(ctx, msg.RoutingKey, msg.Body); {
			case err == nil:
				s.logger.InfoContext(ctx, "Acking :)")

				_ = msg.Ack(false)
			case isPermanent(err):
				// Requeuing a message that can never be processed would redeliver it forever.
				s.logger.InfoContext(ctx, "Discarding message", slog.Any("error", err))

				_ = msg.Nack(false, false)
			default:
				s.logger.InfoContext(ctx, "NAcking :(", slog.Any("error", err))

				_ = msg.Nack(false, true)
			}
		}

		s.logger.InfoContext(ctx, "No more messages to consume. Exiting.")
	}()

	return nil
}

// Shutdown ...
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.InfoContext(ctx, "Shutting down server")

	// Canceling waits for the broker to acknowledge it, it runs in the background so a broker that stops
	// answering doesn't keep shutdown from timing out. Closing the connection afterwards stops it.
	go func() {
		_ = s.rmq.Channel.Cancel(rabbitMQConsumerName, false)
	}()

	// Messages already received are still handled, the consumer stops once they are. The work still running is
	// canceled only when the deadline expires.
	select {
	case <-ctx.Done():
		close(s.closeC)

		return internaldomain.WrapErrorf(ctx.Err(), internaldomain.ErrorCodeUnknown, "consumer did not stop in time")
	case <-s.doneC:
		return nil
	}
}

// handle processes a message, errors with code ErrorCodeInvalidArgument indicate the message will fail every
// time it is processed and must not be requeued.
func (s *Server) handle(ctx context.Context, routingKey string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()

	// XXX: We will revisit defining these topics in a better way in future episodes
	switch routingKey {
	case rabbitmq.TaskCreatedMessageType, rabbitmq.TaskUpdatedMessageType:
		task, err := decodeTask(body)
		if err != nil {
			return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeInvalidArgument, "decodeTask")
		}

		if err := s.task.Index(ctx, task); err != nil {
			return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "task.Index")
		}
	case rabbitmq.TaskDeletedMessageType:
		id, err := decodeID(body)
		if err != nil {
			return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeInvalidArgument, "decodeID")
		}

		if err := s.task.Delete(ctx, id); err != nil {
			return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "task.Delete")
		}
	default:
		return internaldomain.NewErrorf(internaldomain.ErrorCodeInvalidArgument, "unknown routing key %q", routingKey)
	}

	return nil
}

func isPermanent(err error) bool {
	ierr, ok := errors.AsType[*internaldomain.Error](err)

	return ok && ierr.Code() == internaldomain.ErrorCodeInvalidArgument
}

func decodeTask(b []byte) (internaldomain.Task, error) {
	var res internaldomain.Task

	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&res); err != nil {
		return internaldomain.Task{}, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "gob.Decode")
	}

	return res, nil
}

func decodeID(b []byte) (string, error) {
	var res string

	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&res); err != nil {
		return "", internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "gob.Decode")
	}

	return res, nil
}
