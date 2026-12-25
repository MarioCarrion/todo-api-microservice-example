package service

import (
	"context"
	"time"

	"github.com/mercari/go-circuitbreaker"
	"go.uber.org/zap"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

//go:generate counterfeiter -generate

//counterfeiter:generate -o servicetesting/task_repository.gen.go . TaskRepository

// TaskRepository defines the datastore handling persisting Task records.
type TaskRepository interface {
	Create(ctx context.Context, params internal.CreateParams) (internal.Task, error)
	Delete(ctx context.Context, id string) error
	Find(ctx context.Context, id string) (internal.Task, error)
	Update(ctx context.Context, id string, params internal.UpdateParams) error
}

//counterfeiter:generate -o servicetesting/task_search_repository.gen.go . TaskSearchRepository

// TaskSearchRepository defines the datastore handling searching Task records.
type TaskSearchRepository interface {
	Search(ctx context.Context, args internal.SearchParams) (internal.SearchResults, error)
}

//counterfeiter:generate -o servicetesting/task_message_broker_publisher.gen.go . TaskMessageBrokerPublisher

// TaskMessageBrokerPublisher defines the datastore used to publish Searchable Task records.
type TaskMessageBrokerPublisher interface {
	Created(ctx context.Context, task internal.Task) error
	Deleted(ctx context.Context, id string) error
	Updated(ctx context.Context, task internal.Task) error
}

// Task defines the application service in charge of interacting with Tasks.
type Task struct {
	repo      TaskRepository
	search    TaskSearchRepository
	msgBroker TaskMessageBrokerPublisher
	cb        *circuitbreaker.CircuitBreaker
}

// NewTask ...
func NewTask(logger *zap.Logger, repo TaskRepository, search TaskSearchRepository, msgBroker TaskMessageBrokerPublisher) *Task {
	return &Task{
		repo:      repo,
		search:    search,
		msgBroker: msgBroker,
		cb: circuitbreaker.New(
			circuitbreaker.WithOpenTimeout(time.Minute*2),
			circuitbreaker.WithTripFunc(circuitbreaker.NewTripFuncConsecutiveFailures(3)),
			circuitbreaker.WithOnStateChangeHookFn(func(oldState, newState circuitbreaker.State) {
				logger.Info("state changed",
					zap.String("old", string(oldState)),
					zap.String("new", string(newState)),
				)
			}),
		),
	}
}

// By searches Tasks matching the received values.
func (t *Task) By(ctx context.Context, args internal.SearchParams) (_ internal.SearchResults, err error) {
	// Validated before using the circuit breaker, invalid arguments are client errors and must not trip it.
	if err := args.Validate(); err != nil {
		return internal.SearchResults{}, internal.WrapErrorf(err, internal.ErrorCodeInvalidArgument, "args.Validate")
	}

	if !t.cb.Ready() {
		return internal.SearchResults{}, internal.NewErrorf(internal.ErrorCodeUnknown, "service not available")
	}

	defer func() {
		err = t.cb.Done(ctx, err)
	}()

	res, err := t.search.Search(ctx, args)
	if err != nil {
		return internal.SearchResults{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "search")
	}

	return res, nil
}

// Create stores a new record.
func (t *Task) Create(ctx context.Context, params internal.CreateParams) (internal.Task, error) {
	if err := params.Validate(); err != nil {
		return internal.Task{}, internal.WrapErrorf(err, internal.ErrorCodeInvalidArgument, "params.Validate")
	}

	task, err := t.repo.Create(ctx, params)
	if err != nil {
		return internal.Task{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "repo.Create")
	}

	// XXX: Transactions will be revisited in future episodes.
	_ = t.msgBroker.Created(ctx, task) // XXX: Ignoring errors on purpose

	return task, nil
}

// Delete removes an existing Task from the datastore.
func (t *Task) Delete(ctx context.Context, id string) error {
	// XXX: We will revisit the number of received arguments in future episodes.
	if err := t.repo.Delete(ctx, id); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "Delete")
	}

	// XXX: Transactions will be revisited in future episodes.
	_ = t.msgBroker.Deleted(ctx, id) // XXX: Ignoring errors on purpose

	return nil
}

// ByID gets an existing Task from the datastore using the ID.
func (t *Task) ByID(ctx context.Context, id string) (internal.Task, error) {
	// XXX: We will revisit the number of received arguments in future episodes.
	task, err := t.repo.Find(ctx, id)
	if err != nil {
		return internal.Task{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "Find")
	}

	return task, nil
}

// Update updates an existing Task in the datastore.
func (t *Task) Update(ctx context.Context, id string, params internal.UpdateParams) error {
	if err := params.Validate(); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeInvalidArgument, "params.Validate")
	}

	// XXX: We will revisit the number of received arguments in future episodes.
	if err := t.repo.Update(ctx, id, params); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "repo.Update")
	}

	// XXX: This will be improved when Kafka events are introduced in future episodes
	task, err := t.repo.Find(ctx, id)
	if err == nil {
		// XXX: Transactions will be revisited in future episodes.
		_ = t.msgBroker.Updated(ctx, task) // XXX: Ignoring errors on purpose
	}

	return nil
}
