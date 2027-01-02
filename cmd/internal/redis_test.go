package internal_test

import (
	"errors"
	"testing"

	cmdinternal "github.com/MarioCarrion/todo-api-microservice-example/cmd/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar/envvartesting"
)

// TestNewRedis_InvalidDB isn't parallel because t.Setenv can't be used in parallel tests.
func TestNewRedis_InvalidDB(t *testing.T) {
	t.Setenv("REDIS_HOST", "localhost:6379")
	t.Setenv("REDIS_DB", "todo")

	_, err := cmdinternal.NewRedis(t.Context(), envvar.New(&envvartesting.FakeProvider{}))

	var ierr *internal.Error
	if !errors.As(err, &ierr) || ierr.Code() != internal.ErrorCodeInvalidArgument {
		t.Fatalf("expected error with code %d, got %v", internal.ErrorCodeInvalidArgument, err)
	}
}
