package rest_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/rest"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/rest/resttesting"
)

// TestErrorMessages sends requests through the router, the way clients do, and verifies the error responses
// say what is wrong without exposing internal function or type names.
func TestErrorMessages(t *testing.T) {
	t.Parallel()

	// Wrapped the way the service layer does.
	validationErr := func(params interface{ Validate() error }) error {
		return internal.WrapErrorf(params.Validate(), internal.ErrorCodeInvalidArgument, "params.Validate")
	}

	start, due := mustParseTime(t, "2026-02-01T00:00:00Z"), mustParseTime(t, "2026-01-01T00:00:00Z")

	tests := []struct {
		name    string
		method  string
		target  string
		body    string
		svcErr  error
		status  int
		message string
	}{
		{
			name:    "create: blank description",
			method:  http.MethodPost,
			target:  "/tasks",
			body:    `{"description":""}`,
			svcErr:  validationErr(internal.CreateParams{}),
			status:  http.StatusBadRequest,
			message: "Description: cannot be blank.",
		},
		{
			name:   "create: start after due",
			method: http.MethodPost,
			target: "/tasks",
			body:   `{"description":"x"}`,
			svcErr: validationErr(internal.CreateParams{
				Description: "x",
				Dates:       &internal.Dates{Start: &start, Due: &due},
			}),
			status:  http.StatusBadRequest,
			message: "Dates: start dates should be before end date.",
		},
		{
			name:    "create: invalid argument without validation errors",
			method:  http.MethodPost,
			target:  "/tasks",
			body:    `{"description":"x"}`,
			svcErr:  internal.WrapErrorf(errors.New("secret"), internal.ErrorCodeInvalidArgument, "repo.Create"),
			status:  http.StatusBadRequest,
			message: http.StatusText(http.StatusBadRequest),
		},
		{
			name:    "update: blank description",
			method:  http.MethodPut,
			target:  "/tasks/" + testID,
			body:    `{"description":""}`,
			svcErr:  validationErr(internal.UpdateParams{Description: new("")}),
			status:  http.StatusBadRequest,
			message: "Description: cannot be blank.",
		},
		{
			name:    "search: negative from",
			method:  http.MethodPost,
			target:  "/tasks/search",
			body:    `{"from":-1}`,
			svcErr:  validationErr(internal.SearchParams{From: -1}),
			status:  http.StatusBadRequest,
			message: "From: must be no less than 0.",
		},
		{
			name:    "body: malformed JSON",
			method:  http.MethodPost,
			target:  "/tasks",
			body:    `{bad`,
			status:  http.StatusBadRequest,
			message: "invalid JSON",
		},
		{
			name:    "body: wrong type",
			method:  http.MethodPost,
			target:  "/tasks",
			body:    `{"description":5}`,
			status:  http.StatusBadRequest,
			message: `invalid type for field "description"`,
		},
		{
			name:    "body: unknown priority",
			method:  http.MethodPost,
			target:  "/tasks",
			body:    `{"description":"x","priority":"urgent"}`,
			status:  http.StatusBadRequest,
			message: "unknown priority value",
		},
		{
			name:    "body: priority of the wrong type",
			method:  http.MethodPost,
			target:  "/tasks",
			body:    `{"description":"x","priority":5}`,
			status:  http.StatusBadRequest,
			message: "invalid request body",
		},
		{
			name:    "path: malformed id on read",
			method:  http.MethodGet,
			target:  "/tasks/abc",
			status:  http.StatusBadRequest,
			message: `invalid format for parameter "id"`,
		},
		{
			name:    "path: malformed id on delete",
			method:  http.MethodDelete,
			target:  "/tasks/abc",
			status:  http.StatusBadRequest,
			message: `invalid format for parameter "id"`,
		},
		{
			name:    "path: malformed id on update",
			method:  http.MethodPut,
			target:  "/tasks/abc",
			body:    `{}`,
			status:  http.StatusBadRequest,
			message: `invalid format for parameter "id"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			svc := &resttesting.FakeTaskService{}
			svc.CreateReturns(internal.Task{}, tt.svcErr)
			svc.UpdateReturns(tt.svcErr)
			svc.ByReturns(internal.SearchResults{}, tt.svcErr)

			var logs bytes.Buffer

			logger := slog.New(slog.NewJSONHandler(&logs, nil))

			handler := rest.HandlerWithOptions(
				rest.NewStrictHandlerWithOptions(rest.NewTaskHandler(svc, logger), nil, rest.StrictHTTPServerOptions{
					RequestErrorHandlerFunc:  rest.RequestErrorHandler(logger),
					ResponseErrorHandlerFunc: rest.ErrorHandler(logger),
				}),
				rest.StdHTTPServerOptions{ErrorHandlerFunc: rest.ErrorHandler(logger)}, //nolint: exhaustruct
			)

			req := httptest.NewRequestWithContext(t.Context(), tt.method, tt.target, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")

			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != tt.status {
				t.Fatalf("expected status %d, got %d: %s", tt.status, rec.Code, rec.Body.String())
			}

			var got rest.ErrorResponse

			if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
				t.Fatalf("expected an ErrorResponse body: %v", err)
			}

			if got.Error != tt.message {
				t.Fatalf("expected message %q, got %q", tt.message, got.Error)
			}

			// The full error is logged, since the response leaves the details out.
			var entry struct {
				Error string `json:"error"`
			}

			if lines := strings.Split(strings.TrimSpace(logs.String()), "\n"); len(lines) != 1 ||
				json.Unmarshal([]byte(lines[0]), &entry) != nil || entry.Error == "" {
				t.Fatalf("expected the error to be logged once, got %q", logs.String())
			}
		})
	}
}

const testID = "0b8e3c4e-6f1a-4e0a-9d2c-6c1f2b3a4d5e"

func mustParseTime(t *testing.T, value string) time.Time {
	t.Helper()

	res, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("time.Parse: %v", err)
	}

	return res
}
