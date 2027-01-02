// Package memcached implements the memcached repository to cache tasks.
package memcached

import (
	"context"
	"log/slog"
	"time"

	"github.com/bradfitz/gomemcache/memcache"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

//counterfeiter:generate -o memcachedtesting/task_store.gen.go . TaskStore

type Task struct {
	client     *memcache.Client
	orig       TaskStore
	expiration time.Duration
	logger     *slog.Logger
}

type TaskStore interface {
	Create(ctx context.Context, params internal.CreateParams) (internal.Task, error)
	Delete(ctx context.Context, id string) error
	Find(ctx context.Context, id string) (internal.Task, error)
	Update(ctx context.Context, id string, params internal.UpdateParams) error
}

func NewTask(client *memcache.Client, orig TaskStore, logger *slog.Logger) *Task {
	return &Task{
		client:     client,
		orig:       orig,
		expiration: 10 * time.Minute,
		logger:     logger,
	}
}

func (t *Task) Create(ctx context.Context, params internal.CreateParams) (internal.Task, error) {
	task, err := t.orig.Create(ctx, params)
	if err != nil {
		return internal.Task{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Create")
	}

	// Write-Through Caching

	t.logger.InfoContext(ctx, "Create: setting value")

	setTask(ctx, t.client, task.ID, &task, t.expiration)

	return task, nil
}

func (t *Task) Delete(ctx context.Context, id string) error {
	if err := t.orig.Delete(ctx, id); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Delete")
	}

	deleteTask(ctx, t.client, id)

	return nil
}

func (t *Task) Find(ctx context.Context, id string) (internal.Task, error) {
	var res internal.Task

	t.logger.InfoContext(ctx, "Find: get value")

	if err := getTask(ctx, t.client, id, &res); err == nil {
		return res, nil
	}

	t.logger.InfoContext(ctx, "Find: not found, let's cache it")

	// Cache-Aside Caching

	res, err := t.orig.Find(ctx, id)
	if err != nil {
		return res, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Find")
	}

	setTask(ctx, t.client, res.ID, &res, t.expiration)

	return res, nil
}

func (t *Task) Update(ctx context.Context, id string, params internal.UpdateParams) error {
	if err := t.orig.Update(ctx, id, params); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Update")
	}

	// Write-Through Caching

	t.logger.InfoContext(ctx, "Update: setting value")

	// Update cache

	// XXX:
	// What if any of the following instructions fail? We may end up with stale
	// values

	deleteTask(ctx, t.client, id) // XXX

	task, err := t.orig.Find(ctx, id)
	if err != nil {
		return nil //nolint: nilerr
	}

	setTask(ctx, t.client, task.ID, &task, t.expiration) // XXX

	return nil
}
