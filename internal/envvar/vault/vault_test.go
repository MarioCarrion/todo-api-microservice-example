package vault_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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

			actualRes, actualErr := provider.Get(tt.input)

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
				res, err := provider.Get(key)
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

	// Accepts requests and never responds, until the client gives up.
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	provider, err := vault.New("token", srv.URL, "/secret")
	if err != nil {
		t.Fatalf("expected no error, got %s", err)
	}

	start := time.Now()

	if _, err := provider.Get("/hangs:one"); err == nil {
		t.Fatal("expected an error, got nil")
	}

	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("expected Get to give up within 10s, took %s", elapsed)
	}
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
