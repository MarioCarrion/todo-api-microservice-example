package memcached

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/bradfitz/gomemcache/memcache"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

//go:generate counterfeiter -generate

// SearchableTask ...
type SearchableTask struct {
	client *memcache.Client
	orig   SearchableTaskStore
}

//counterfeiter:generate -o memcachedtesting/searchable_task_store.gen.go . SearchableTaskStore

type SearchableTaskStore interface {
	Delete(ctx context.Context, id string) error
	Index(ctx context.Context, task internal.Task) error
	Search(ctx context.Context, args internal.SearchParams) (internal.SearchResults, error)
}

// NewSearchableTask instantiates the Task repository.
func NewSearchableTask(client *memcache.Client, orig SearchableTaskStore) *SearchableTask {
	return &SearchableTask{
		client: client,
		orig:   orig,
	}
}

// Index ...
func (t *SearchableTask) Index(ctx context.Context, task internal.Task) error {
	if err := t.orig.Index(ctx, task); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Index")
	}

	return nil
}

// Delete ...
func (t *SearchableTask) Delete(ctx context.Context, id string) error {
	if err := t.orig.Delete(ctx, id); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Delete")
	}

	return nil
}

// Search ...
func (t *SearchableTask) Search(ctx context.Context, args internal.SearchParams) (internal.SearchResults, error) {
	key := newSearchableKey(args)

	var res internal.SearchResults

	// Any cache failure (miss, unavailable server, undecodable value) falls back to the original store,
	// the cache must never make a search fail.
	if err := getTask(ctx, t.client, key, &res); err == nil {
		return res, nil
	}

	res, err := t.orig.Search(ctx, args)
	if err != nil {
		return internal.SearchResults{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "orig.Search")
	}

	setTask(ctx, t.client, key, &res, 25*time.Second)

	return res, nil
}

func newSearchableKey(args internal.SearchParams) string {
	// Memcached keys are limited to 250 bytes and can't contain whitespace or control characters, and
	// descriptions are user input, so the key is a hash of all the search arguments. Unset arguments are
	// encoded differently than their zero values because they produce different queries.
	key := fmt.Appendf(nil, "%s_%s_%s_%d_%d",
		keyPart(args.Description, "%q"),
		keyPart(args.Priority, "%d"),
		keyPart(args.IsDone, "%t"),
		args.From,
		args.Size,
	)

	sum := sha256.Sum256(key)

	return "search_" + hex.EncodeToString(sum[:])
}

func keyPart[T any](v *T, format string) string {
	if v == nil {
		return "-"
	}

	return fmt.Sprintf(format, *v)
}
