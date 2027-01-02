package vault_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/vault/api"
	"github.com/testcontainers/testcontainers-go"
	tvault "github.com/testcontainers/testcontainers-go/modules/vault"

	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar/vault"
)

type vaultClient struct {
	Token   string
	Address string
	Client  *api.Client
}

//nolint:paralleltest,tparallel
func TestProvider_Get(t *testing.T) {
	t.Parallel()

	type output struct {
		res     string
		withErr bool
	}

	tests := []struct {
		name   string
		setup  func(*vaultClient) error
		input  string
		output output
	}{
		{
			"OK",
			func(v *vaultClient) error {
				if _, err := v.Client.Logical().Write("/secret/data/ok",
					map[string]any{
						"data": map[string]any{
							"one": "1",
							"two": "2",
						},
					}); err != nil {
					return fmt.Errorf("couldn't write: %w", err)
				}

				return nil
			},
			"/ok:one",
			output{
				res: "1",
			},
		},
		{
			"OK: cached",
			func(_ *vaultClient) error { return nil },
			"/ok:two",
			output{
				res: "2",
			},
		},
		{
			"ERR: missing key value",
			func(_ *vaultClient) error { return nil },
			"/ok",
			output{
				withErr: true,
			},
		},
		{
			"ERR: more than one separator",
			func(_ *vaultClient) error { return nil },
			"/ok:one:two",
			output{
				withErr: true,
			},
		},
		{
			"ERR: empty key",
			func(_ *vaultClient) error { return nil },
			"/ok:",
			output{
				withErr: true,
			},
		},
		{
			"ERR: empty path",
			func(_ *vaultClient) error { return nil },
			":one",
			output{
				withErr: true,
			},
		},
		{
			"ERR: key not found in cached data",
			func(_ *vaultClient) error { return nil },
			"/ok:three",
			output{
				withErr: true,
			},
		},
		{
			"ERR: secret not found",
			func(_ *vaultClient) error { return nil },
			"/not:found",
			output{
				withErr: true,
			},
		},
		{
			"ERR: key not found in retrieved data",
			func(v *vaultClient) error {
				if _, err := v.Client.Logical().Write("/secret/data/err",
					map[string]any{
						"data": map[string]any{
							"hello": "world",
						},
					}); err != nil {
					return fmt.Errorf("couldn't write: %w", err)
				}

				return nil
			},
			"/err:something",
			output{
				withErr: true,
			},
		},
	}

	// Provider is not local to the subtest because we want to test the local caching logic

	client := newVault(t)

	provider, err := vault.New(client.Token, client.Address, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { //nolint: wsl
			// Not calling t.Parallel() because the cached cases depend on the secrets read by earlier ones.
			if err := tt.setup(client); err != nil {
				t.Fatalf("could not set up %s", err)
			}

			actualRes, actualErr := provider.Get(t.Context(), tt.input)

			if actualRes != tt.output.res {
				t.Fatalf("expected %s, got %s", tt.output.res, actualRes)
			}

			if (actualErr != nil) != tt.output.withErr {
				t.Fatalf("expected error %t, got %s", tt.output.withErr, actualErr)
			}
		})
	}
}

func TestProvider_Get_Concurrent(t *testing.T) {
	t.Parallel()

	client := newVault(t)

	if _, err := client.Client.Logical().Write("/secret/data/concurrent",
		map[string]any{
			"data": map[string]any{
				"one": "1",
				"two": "2",
			},
		}); err != nil {
		t.Fatalf("couldn't write: %s", err)
	}

	provider, err := vault.New(client.Token, client.Address, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	keys := map[string]string{
		"/concurrent:one": "1",
		"/concurrent:two": "2",
		"/example:one":    "two",
	}

	var wg sync.WaitGroup

	for range 10 {
		for key, expected := range keys {
			wg.Go(func() {
				res, err := provider.Get(t.Context(), key)
				if err != nil {
					t.Errorf("%s: expected no error, got %s", key, err)
				}

				if res != expected {
					t.Errorf("%s: expected %s, got %s", key, expected, res)
				}
			})
		}
	}

	wg.Wait()
}

func TestProvider_Get_Timeout(t *testing.T) {
	t.Parallel()

	// Never responds while the client waits, it gives up after 15s so a client without a timeout fails the test
	// instead of hanging.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(15 * time.Second):
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	start := time.Now()

	_, err = provider.Get(t.Context(), "/hangs:one")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("expected Get to give up within 10s, took %s", elapsed)
	}
}

func TestProvider_Get_Canceled(t *testing.T) {
	t.Parallel()

	srv := newFakeVault(t, func(_ http.ResponseWriter, _ string, _ int) {
		time.Sleep(time.Second)
	})

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	// Shorter than the client's request timeout, the read stops when the context is done.
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()

	_, err = provider.Get(ctx, "/slow:one")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}

	if elapsed := time.Since(start); elapsed > 900*time.Millisecond {
		t.Fatalf("expected Get to stop with the context, took %s", elapsed)
	}
}

func TestProvider_Get_WaitCanceled(t *testing.T) {
	t.Parallel()

	received := make(chan struct{})
	release := make(chan struct{})

	srv := newFakeVault(t, func(w http.ResponseWriter, _ string, _ int) {
		close(received)
		<-release

		writeSecret(w, map[string]string{"one": "1"})
	})

	// Registered after the server, so it runs first: closing the server waits for the blocked handler.
	releaseRead := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseRead)

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	readDone := make(chan error, 1)

	go func() {
		_, err := provider.Get(t.Context(), "/shared:one")
		readDone <- err
	}()

	select {
	case <-received:
	case err := <-readDone:
		t.Fatalf("expected the read to reach the server, it returned %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the read did not reach the server in time")
	}

	// Waits for the read in progress, and stops waiting when its own context is done.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	waitDone := make(chan error, 1)

	go func() {
		_, err := provider.Get(ctx, "/shared:one")
		waitDone <- err
	}()

	select {
	case err := <-waitDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("expected Get to stop waiting when its context is canceled")
	}

	releaseRead()

	if err := <-readDone; err != nil {
		t.Fatalf("expected no error, got %s", err)
	}
}

func TestProvider_Get_SlowRead(t *testing.T) {
	t.Parallel()

	slowReceived := make(chan struct{})
	release := make(chan struct{})

	srv := newFakeVault(t, func(w http.ResponseWriter, name string, _ int) {
		if name == "slow" {
			close(slowReceived)
			<-release
		}

		writeSecret(w, map[string]string{"one": "1"})
	})

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	// Registered after the server, so it runs first: closing the server waits for the blocked handler.
	releaseSlow := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseSlow)

	slowDone := make(chan error, 1)

	go func() {
		_, err := provider.Get(t.Context(), "/slow:one")
		slowDone <- err
	}()

	select {
	case <-slowReceived:
	case err := <-slowDone:
		t.Fatalf("expected the slow read to reach the server, it returned %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the slow read did not reach the server in time")
	}

	// The read of "slow" is in progress, other secrets are read without waiting for it.
	res, err := provider.Get(t.Context(), "/fast:one")
	if err != nil || res != "1" {
		t.Fatalf("expected 1 and no error, got %q and %v", res, err)
	}

	releaseSlow()

	if err := <-slowDone; err != nil {
		t.Fatalf("expected no error, got %s", err)
	}
}

func TestProvider_Get_SharedRead(t *testing.T) {
	t.Parallel()

	var (
		mu    sync.Mutex
		reads int
	)

	srv := newFakeVault(t, func(w http.ResponseWriter, _ string, _ int) {
		mu.Lock()
		reads++
		mu.Unlock()

		writeSecret(w, map[string]string{"one": "1", "two": "2"})
	})

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	var wg sync.WaitGroup

	for range 20 {
		wg.Go(func() {
			if _, err := provider.Get(t.Context(), "/shared:one"); err != nil {
				t.Errorf("expected no error, got %s", err)
			}
		})
	}

	wg.Wait()

	mu.Lock()
	defer mu.Unlock()

	// Calls while the secret is read share that read, later ones use the cached secret.
	if reads != 1 {
		t.Fatalf("expected the secret to be read once, got %d", reads)
	}
}

func TestProvider_Get_FailedReadIsRetried(t *testing.T) {
	t.Parallel()

	srv := newFakeVault(t, func(w http.ResponseWriter, _ string, attempt int) {
		if attempt == 1 {
			w.WriteHeader(http.StatusInternalServerError)

			return
		}

		writeSecret(w, map[string]string{"one": "1"})
	})

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	if _, err := provider.Get(t.Context(), "/flaky:one"); err == nil {
		t.Fatal("expected an error, got nil")
	}

	// The failure is not cached.
	res, err := provider.Get(t.Context(), "/flaky:one")
	if err != nil || res != "1" {
		t.Fatalf("expected 1 and no error, got %q and %v", res, err)
	}
}

// newFakeVault starts a server answering KV reads under "/secret", handle is called with the name of the secret and
// how many times it was requested, counting this request.
func newFakeVault(t *testing.T, handle func(w http.ResponseWriter, name string, attempt int)) *httptest.Server {
	t.Helper()

	var (
		mu       sync.Mutex
		attempts = map[string]int{}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/v1/secret/data/")

		mu.Lock()
		attempts[name]++
		attempt := attempts[name]
		mu.Unlock()

		handle(w, name, attempt)
	}))
	t.Cleanup(srv.Close)

	return srv
}

// writeSecret writes a KV version 2 read response.
func writeSecret(w http.ResponseWriter, values map[string]string) {
	w.Header().Set("Content-Type", "application/json")

	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": values}}) //nolint: errchkjson
}

func newVault(tb testing.TB) *vaultClient {
	tb.Helper()

	token := "myroot"

	vaultContainer, err := tvault.Run(
		tb.Context(),
		"hashicorp/vault:1.21.0",
		tvault.WithToken(token),
	)

	tb.Cleanup(func() {
		if err := testcontainers.TerminateContainer(vaultContainer); err != nil {
			tb.Logf("Failed to terminate container: %s", err)
		}
	})

	if err != nil {
		tb.Fatalf("Failed run container: %s", err)
	}

	host, err := vaultContainer.HttpHostAddress(tb.Context())
	if err != nil {
		tb.Fatalf("Failed to get host address: %s", err)
	}

	config := &api.Config{
		Address: host,
	}

	client, err := api.NewClient(config)
	if err != nil {
		tb.Fatalf("Failed to instantiate client: %s", err)
	}

	client.SetToken(token)

	_, err = client.Logical().Write("/secret/data/example",
		map[string]any{
			"data": map[string]any{
				"one": "two",
			},
		})
	if err != nil {
		tb.Fatalf("Failed to write secret: %s", err)
	}

	secret, err := client.Logical().Read("/secret/data/example")
	if err != nil {
		tb.Fatalf("Failed to read write secret: %s", err)
	}

	if secret == nil {
		tb.Fatalf("Secret was nil: %s", err)
	}

	return &vaultClient{
		Client:  client,
		Token:   token,
		Address: host,
	}
}
