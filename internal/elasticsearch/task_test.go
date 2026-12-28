package elasticsearch_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elastic/go-elasticsearch/v7"
	"github.com/elastic/go-elasticsearch/v7/esapi"
	"github.com/google/go-cmp/cmp"
	"github.com/testcontainers/testcontainers-go"
	elasticsearchtest "github.com/testcontainers/testcontainers-go/modules/elasticsearch"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
	elasticsearchtask "github.com/MarioCarrion/todo-api-microservice-example/internal/elasticsearch"
)

const (
	// dockerImage must match the docker image listed in `compose.yml`.
	dockerImage = "elasticsearch:7.17.28"

	// defaultIndexTimeout is timeout to wait for indexing operations.
	defaultIndexTimeout = 15 * time.Second

	// clusterHealthStartupTimeout is how long to wait for the single-node
	// cluster to report a usable health status before giving up.
	clusterHealthStartupTimeout = 60 * time.Second
)

func TestMain(m *testing.M) {
	client := setupClient()
	if client.err != nil {
		panic(fmt.Sprintf("Failed to set up Elasticsearch client: %v", client.err))
	}

	code := m.Run()

	if err := client.Teardown(); err != nil {
		panic(fmt.Sprintf("Failed to close Elasticsearch client: %v", err))
	}

	os.Exit(code)
}

func TestTask_All(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	client := setupClient()
	if client.err != nil {
		t.Fatalf("Failed to setupClient: %v", client.err)
	}

	// Create task repository
	taskRepo := elasticsearchtask.NewTask(client.elasticsearch)

	// Test Index method
	now := time.Now()
	task := internal.Task{
		ID:          "test-123",
		Description: "Test task for elasticsearch",
		Priority:    new(internal.PriorityHigh),
		IsDone:      true,
		Dates: &internal.Dates{
			Start: &now,
			Due:   &now,
		},
	}

	//- Testing `Index` method
	if err := taskRepo.Index(ctx, task); err != nil {
		t.Fatalf("Failed to index task: %v", err)
	}

	time.Sleep(500 * time.Millisecond)

	//- Testing `Search` method
	results, err := taskRepo.Search(ctx, internal.SearchParams{
		Description: new("Test"),
		From:        0,
		Size:        10,
	})
	if err != nil {
		t.Fatalf("Failed to search: %v", err)
	}

	if len(results.Tasks) == 0 {
		t.Fatalf("Expected to find indexed task")
	}

	if diff := cmp.Diff(results.Tasks[0], task); diff != "" {
		t.Fatalf("Searched task is not the same as the indexed one: %s", diff)
	}

	//- Testing `Delete` method
	if err = taskRepo.Delete(ctx, task.ID); err != nil {
		t.Fatalf("Failed to delete task: %v", err)
	}

	time.Sleep(1 * time.Second)

	results, err = taskRepo.Search(ctx, internal.SearchParams{
		Description: new("Test"),
		From:        0,
		Size:        10,
	})
	if err != nil {
		t.Fatalf("Failed to search: %v", err)
	}

	if len(results.Tasks) != 0 {
		t.Fatalf("Expected NOT to find indexed task")
	}
}

// TestTask_ClosedIndex doesn't run in parallel: it closes the index the other tests use. Tests that aren't parallel
// finish before the parallel ones start.
func TestTask_ClosedIndex(t *testing.T) { //nolint: paralleltest
	client := setupClient()
	if client.err != nil {
		t.Fatalf("Failed to setupClient: %v", client.err)
	}

	es := client.elasticsearch
	taskRepo := elasticsearchtask.NewTask(es)

	// The index must exist to be closed.
	if err := taskRepo.Index(t.Context(), internal.Task{ID: "closed-index", Description: "before"}); err != nil {
		t.Fatalf("expected no error indexing, got %v", err)
	}

	setOpen := func(open bool) error {
		var (
			resp *esapi.Response
			err  error
		)

		if open {
			resp, err = es.Indices.Open([]string{"tasks"})
		} else {
			resp, err = es.Indices.Close([]string{"tasks"})
		}

		if err != nil {
			return err //nolint: wrapcheck
		}
		defer resp.Body.Close()

		if resp.IsError() {
			return errors.New(resp.String())
		}

		return nil
	}

	if err := setOpen(false); err != nil {
		t.Fatalf("Failed to close the index: %v", err)
	}

	t.Cleanup(func() {
		if err := setOpen(true); err != nil {
			t.Errorf("Failed to reopen the index: %v", err)
		}
	})

	// Retryable, the requests succeed once the index is reopened.
	for name, call := range map[string]func(context.Context) error{
		"Index": func(ctx context.Context) error {
			return taskRepo.Index(ctx, internal.Task{ID: "closed-index", Description: "while closed"})
		},
		"Delete": func(ctx context.Context) error {
			return taskRepo.Delete(ctx, "closed-index")
		},
	} {
		var ierr *internal.Error
		if err := call(t.Context()); !errors.As(err, &ierr) || ierr.Code() != internal.ErrorCodeUnknown {
			t.Fatalf("%s: expected error with code %d, got %v", name, internal.ErrorCodeUnknown, err)
		}
	}

	if err := setOpen(true); err != nil {
		t.Fatalf("Failed to reopen the index: %v", err)
	}

	if err := taskRepo.Index(t.Context(), internal.Task{ID: "closed-index", Description: "after"}); err != nil {
		t.Fatalf("expected no error after reopening, got %v", err)
	}
}

func TestTask_Errors(t *testing.T) {
	t.Parallel()

	client := setupClient()
	if client.err != nil {
		t.Fatalf("Failed to setupClient: %v", client.err)
	}

	taskRepo := elasticsearchtask.NewTask(client.elasticsearch)

	// Elasticsearch rejects document IDs longer than 512 bytes with a 400.
	tooLongID := strings.Repeat("x", 513)

	tests := []struct {
		name     string
		call     func(ctx context.Context) error
		wantCode *internal.ErrorCode
	}{
		{
			name: "Delete: missing task is not an error",
			call: func(ctx context.Context) error {
				return taskRepo.Delete(ctx, "does-not-exist")
			},
		},
		{
			name: "Index: rejected document is an invalid argument",
			call: func(ctx context.Context) error {
				return taskRepo.Index(ctx, internal.Task{ID: tooLongID, Description: "rejected"})
			},
			wantCode: new(internal.ErrorCodeInvalidArgument),
		},
		{
			name: "Index: missing ID is an invalid argument",
			call: func(ctx context.Context) error {
				return taskRepo.Index(ctx, internal.Task{Description: "no id"})
			},
			wantCode: new(internal.ErrorCodeInvalidArgument),
		},
		{
			name: "Delete: missing ID is an invalid argument",
			call: func(ctx context.Context) error {
				return taskRepo.Delete(ctx, "")
			},
			wantCode: new(internal.ErrorCodeInvalidArgument),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.call(t.Context())

			if tt.wantCode == nil {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}

				return
			}

			var ierr *internal.Error
			if !errors.As(err, &ierr) || ierr.Code() != *tt.wantCode {
				t.Fatalf("expected error with code %d, got %v", *tt.wantCode, err)
			}
		})
	}
}

//-

var setupClient = sync.OnceValue(func() ElasticsearchClient { //nolint: gochecknoglobals
	var res ElasticsearchClient

	ctx := context.Background()

	// The module's default wait strategy only checks that `GET /` answers
	// with 200, which can happen before the single-node cluster has
	// finished allocating its initial state. Wait for cluster health to
	// report "yellow"/"green" too, so the index creation request below
	// doesn't race a still-initializing cluster.
	container, err := elasticsearchtest.Run(ctx, dockerImage,
		testcontainers.WithAdditionalWaitStrategy(
			wait.ForHTTP("/_cluster/health").
				WithPort("9200/tcp").
				WithResponseMatcher(func(body io.Reader) bool {
					var health struct {
						Status string `json:"status"`
					}

					return json.NewDecoder(body).Decode(&health) == nil &&
						(health.Status == "yellow" || health.Status == "green")
				}).
				WithStartupTimeout(clusterHealthStartupTimeout),
		),
	)
	if err != nil {
		res.err = fmt.Errorf("failed to start elasticsearch container: %w", err)

		return res
	}

	res.container = container

	//- Create index

	hclient := http.Client{
		Timeout: defaultIndexTimeout,
	}

	u, err := url.Parse(container.Settings.Address)
	if err != nil {
		res.err = fmt.Errorf("failed to parse container address: %w", err)

		return res
	}

	u.Path = "/tasks"

	// Make sure the this payload is the same as the one used in `compose.yml`.
	body := `{"mappings":{"properties":{"id":{"type":"keyword"},"description":{"type":"text"}}}}`

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), strings.NewReader(body))
	if err != nil {
		res.err = fmt.Errorf("failed to parse container address: %w", err)

		return res
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := hclient.Do(req)
	if err != nil {
		res.err = fmt.Errorf("failed to do http request: %w", err)

		return res
	}

	bodyResp, err := io.ReadAll(resp.Body)
	if err != nil {
		res.err = fmt.Errorf("failed to do read all response: %w", err)

		return res
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		res.err = fmt.Errorf("failed to create index, status is not 200: %d - %s", resp.StatusCode, string(bodyResp))

		return res
	}

	//- end of creating index

	cfg := elasticsearch.Config{
		Addresses: []string{container.Settings.Address},
	}

	client, err := elasticsearch.NewClient(cfg)
	if err != nil {
		res.err = fmt.Errorf("failed to create elasticsearch client: %w", err)

		return res
	}

	res.elasticsearch = client

	return res
})

type ElasticsearchClient struct {
	elasticsearch *elasticsearch.Client
	container     *elasticsearchtest.ElasticsearchContainer
	err           error
}

func (r *ElasticsearchClient) Teardown() error {
	var err error

	if r.container != nil {
		if err1 := testcontainers.TerminateContainer(r.container); err1 != nil {
			err = fmt.Errorf("failed to terminate container: %w", err1)
		}
	}

	if r.err != nil {
		err = errors.Join(err, r.err)
	}

	return err
}
