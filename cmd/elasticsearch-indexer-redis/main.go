package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/MarioCarrion/todo-api-microservice-example/cmd/internal"
	internaldomain "github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/elasticsearch"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
	redistask "github.com/MarioCarrion/todo-api-microservice-example/internal/redis"
)

const (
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

	rdb, err := internal.NewRedis(startCtx, conf)
	if err != nil {
		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "newRedis")
	}

	//-

	srv := &Server{
		logger: logger,
		rdb:    rdb,
		task:   elasticsearch.NewTask(esClient),
		doneC:  make(chan struct{}),
		closeC: make(chan struct{}),
	}

	// Subscribing before handling signals guarantees "srv.pubsub" is set when "Shutdown" runs.
	logger.Info("Listening and serving")

	if err := srv.ListenAndServe(startCtx); err != nil {
		_ = rdb.Close()

		return nil, internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "srv.ListenAndServe")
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

		closeErr := internaldomain.NewErrorf(internaldomain.ErrorCodeUnknown, "rdb.Close: timed out after %s",
			connectionCloseTimeout)
		if internal.WaitTimeout(func() { closeErrC <- closeRedis(rdb) }, connectionCloseTimeout) {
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

	return errC, nil
}

type Server struct {
	logger *slog.Logger
	rdb    *redis.Client
	pubsub *redis.PubSub
	task   *elasticsearch.Task
	doneC  chan struct{} // closed by the consuming goroutine when it exits
	closeC chan struct{} // closed by Shutdown when its deadline expires, it cancels the work still running
}

// ListenAndServe subscribes to the task channels and starts consuming messages in a new goroutine, it returns
// once the subscription is confirmed, ctx is used for subscribing. The goroutine exits after Shutdown closes the
// subscription.
func (s *Server) ListenAndServe(ctx context.Context) error {
	pubsub := s.rdb.PSubscribe(ctx, redistask.ChannelsWildcard)

	_, err := pubsub.Receive(ctx)
	if err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "pubsub.Receive")
	}

	s.pubsub = pubsub

	msgs := pubsub.Channel()

	go func() {
		defer close(s.doneC)

		// Not canceled with ctx, which is only for subscribing: the caller cancels it once started. The messages are
		// handled until Shutdown.
		handleCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()

		go func() {
			select {
			case <-s.closeC:
				cancel()
			case <-handleCtx.Done():
			}
		}()

		for msg := range msgs {
			s.logger.InfoContext(handleCtx, "Received message: "+msg.Channel)

			// XXX: Instrumentation to be added in a future episode

			// XXX: We will revisit defining these topics in a better way in future episodes
			switch msg.Channel {
			case redistask.TaskCreatedChannel, redistask.TaskUpdatedChannel:
				var task internaldomain.Task

				if err := json.NewDecoder(strings.NewReader(msg.Payload)).Decode(&task); err != nil {
					s.logger.InfoContext(handleCtx, "Ignoring message, invalid", slog.Any("error", err))

					continue
				}

				if err := s.index(handleCtx, task); err != nil {
					s.logger.InfoContext(handleCtx, "Couldn't index task", slog.Any("error", err))

					continue
				}

				s.logger.InfoContext(handleCtx, "Record saved")
			case redistask.TaskDeletedChannel:
				var id string

				if err := json.NewDecoder(strings.NewReader(msg.Payload)).Decode(&id); err != nil {
					s.logger.InfoContext(handleCtx, "Ignoring message, invalid", slog.Any("error", err))

					continue
				}

				if err := s.delete(handleCtx, id); err != nil {
					s.logger.InfoContext(handleCtx, "Couldn't delete task", slog.Any("error", err))

					continue
				}

				s.logger.InfoContext(handleCtx, "Record deleted")
			}
		}

		s.logger.InfoContext(handleCtx, "No more messages to consume. Exiting.")
	}()

	return nil
}

// Shutdown ...
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.InfoContext(ctx, "Shutting down server")

	// Closing waits for a reconnection in progress, it runs in the background so it doesn't keep shutdown from
	// timing out. Closing the client afterwards stops it.
	go func() {
		_ = s.pubsub.Close()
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

// index indexes the task, waiting at most handleTimeout for Elasticsearch.
func (s *Server) index(ctx context.Context, task internaldomain.Task) error {
	ctx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()

	return s.task.Index(ctx, task)
}

// delete deletes the task, waiting at most handleTimeout for Elasticsearch.
func (s *Server) delete(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()

	return s.task.Delete(ctx, id)
}

// closeRedis closes the client, keeping the cause when it fails.
func closeRedis(rdb *redis.Client) error {
	if err := rdb.Close(); err != nil {
		return internaldomain.WrapErrorf(err, internaldomain.ErrorCodeUnknown, "rdb.Close")
	}

	return nil
}
