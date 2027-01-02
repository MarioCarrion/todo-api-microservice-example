package envvar_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar/envvartesting"
)

func TestConfiguration_Get(t *testing.T) { //nolint: paralleltest
	type output struct {
		val     string
		withErr bool
	}

	tests := []struct {
		name   string
		setup  func(t *testing.T, p *envvartesting.FakeProvider)
		input  string
		output output
		arg    string
	}{
		{
			"OK: no secret",
			func(t *testing.T, _ *envvartesting.FakeProvider) {
				t.Helper()
				t.Setenv("ENVVAR_OK", "value")
			},
			"ENVVAR_OK",
			output{
				val: "value",
			},
			"",
		},
		{
			"OK: secure",
			func(t *testing.T, p *envvartesting.FakeProvider) {
				t.Helper()
				t.Setenv("ENVVAR_OK1_SECURE", "/secret/value")

				p.GetReturns("provider value", nil)
			},
			"ENVVAR_OK1",
			output{
				val: "provider value",
			},
			"/secret/value",
		},
		{
			"ERR: provider failed",
			func(t *testing.T, p *envvartesting.FakeProvider) {
				t.Helper()
				t.Setenv("ENVVAR_ERR_SECURE", "/failed")

				p.GetReturns("", errors.New("failed"))
			},
			"ENVVAR_ERR",
			output{
				withErr: true,
			},
			"/failed",
		},
	}

	for _, tt := range tests { //nolint: paralleltest
		t.Run(tt.name, func(t *testing.T) {
			provider := envvartesting.FakeProvider{}

			tt.setup(t, &provider)

			actual, actualErr := envvar.New(&provider).Get(t.Context(), tt.input)

			if (actualErr != nil) != tt.output.withErr {
				t.Fatalf("expected error %t, got %s", tt.output.withErr, actualErr)
			}

			if !cmp.Equal(tt.output.val, actual) {
				t.Fatalf("expected result does not match: %s", cmp.Diff(tt.output.val, actual))
			}

			//- Provider Args

			if provider.GetCallCount() > 0 {
				if _, arg := provider.GetArgsForCall(0); arg != tt.arg {
					t.Fatalf("expected arg %s, got %s", arg, tt.arg)
				}
			}
		})
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()

	err := envvar.Load(filepath.Join(t.TempDir(), "missing.env"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected the error to wrap fs.ErrNotExist, got %v", err)
	}
}

func TestConfiguration_Get_Context(t *testing.T) {
	t.Setenv("ENVVAR_CTX_SECURE", "/secret:value")

	type key struct{}

	ctx := context.WithValue(t.Context(), key{}, "value")

	provider := envvartesting.FakeProvider{}

	if _, err := envvar.New(&provider).Get(ctx, "ENVVAR_CTX"); err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	if got, _ := provider.GetArgsForCall(0); got != ctx {
		t.Fatal("expected the provider to receive the caller's context")
	}
}
