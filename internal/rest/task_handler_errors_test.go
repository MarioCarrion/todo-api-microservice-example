package rest_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/rest"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/rest/resttesting"
)

const secret = "pq: connection refused to 10.0.0.1"

func TestTaskHandler_ErrorResponses(t *testing.T) {
	t.Parallel()

	// Errors are wrapped with ErrorCodeUnknown, like the service layer does, to verify the original code is used.
	wrap := func(code internal.ErrorCode, msg string) error {
		return internal.WrapErrorf(internal.NewErrorf(code, "%s", msg), internal.ErrorCodeUnknown, "service")
	}

	var (
		notFound   = wrap(internal.ErrorCodeNotFound, "task not found")
		invalidArg = wrap(internal.ErrorCodeInvalidArgument, "description: cannot be blank")
		unknown    = internal.WrapErrorf(errors.New(secret), internal.ErrorCodeUnknown, "repo")
	)

	type call func(t *testing.T, h *rest.TaskHandler, rec *httptest.ResponseRecorder)

	create := func(t *testing.T, h *rest.TaskHandler, rec *httptest.ResponseRecorder) {
		t.Helper()

		resp, err := h.CreateTask(t.Context(), rest.CreateTaskRequestObject{Body: &rest.CreateTaskJSONRequestBody{}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		_ = resp.VisitCreateTaskResponse(rec)
	}

	read := func(t *testing.T, h *rest.TaskHandler, rec *httptest.ResponseRecorder) {
		t.Helper()

		resp, err := h.ReadTask(t.Context(), rest.ReadTaskRequestObject{Id: uuid.New()})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		_ = resp.VisitReadTaskResponse(rec)
	}

	del := func(t *testing.T, h *rest.TaskHandler, rec *httptest.ResponseRecorder) {
		t.Helper()

		resp, err := h.DeleteTask(t.Context(), rest.DeleteTaskRequestObject{Id: uuid.New()})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		_ = resp.VisitDeleteTaskResponse(rec)
	}

	update := func(t *testing.T, h *rest.TaskHandler, rec *httptest.ResponseRecorder) {
		t.Helper()

		resp, err := h.UpdateTask(t.Context(), rest.UpdateTaskRequestObject{Id: uuid.New(), Body: &rest.UpdateTaskJSONRequestBody{}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		_ = resp.VisitUpdateTaskResponse(rec)
	}

	search := func(t *testing.T, h *rest.TaskHandler, rec *httptest.ResponseRecorder) {
		t.Helper()

		resp, err := h.SearchTask(t.Context(), rest.SearchTaskRequestObject{Body: &rest.SearchTaskJSONRequestBody{}})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		_ = resp.VisitSearchTaskResponse(rec)
	}

	tests := []struct {
		name   string
		err    error
		call   call
		status int
	}{
		{"CreateTask: invalid argument", invalidArg, create, http.StatusBadRequest},
		{"CreateTask: unknown", unknown, create, http.StatusInternalServerError},
		{"ReadTask: not found", notFound, read, http.StatusNotFound},
		{"ReadTask: unknown", unknown, read, http.StatusInternalServerError},
		{"DeleteTask: not found", notFound, del, http.StatusNotFound},
		{"DeleteTask: unknown", unknown, del, http.StatusInternalServerError},
		{"UpdateTask: invalid argument", invalidArg, update, http.StatusBadRequest},
		{"UpdateTask: not found", notFound, update, http.StatusNotFound},
		{"UpdateTask: unknown", unknown, update, http.StatusInternalServerError},
		{"SearchTask: invalid argument", invalidArg, search, http.StatusBadRequest},
		{"SearchTask: unknown", unknown, search, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			svc := &resttesting.FakeTaskService{}
			svc.CreateReturns(internal.Task{}, tt.err)
			svc.ByIDReturns(internal.Task{}, tt.err)
			svc.DeleteReturns(tt.err)
			svc.UpdateReturns(tt.err)
			svc.ByReturns(internal.SearchResults{}, tt.err)

			rec := httptest.NewRecorder()

			tt.call(t, rest.NewTaskHandler(svc, slog.New(slog.DiscardHandler)), rec)

			if rec.Code != tt.status {
				t.Fatalf("expected status %d, got %d", tt.status, rec.Code)
			}

			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("response exposes internal error details: %s", rec.Body.String())
			}
		})
	}
}

func TestTaskHandler_ReadTask_IsDone(t *testing.T) {
	t.Parallel()

	id := uuid.New()

	svc := &resttesting.FakeTaskService{}
	svc.ByIDReturns(internal.Task{ID: id.String(), Description: "done", IsDone: true}, nil)

	resp, err := rest.NewTaskHandler(svc, slog.New(slog.DiscardHandler)).ReadTask(t.Context(), rest.ReadTaskRequestObject{Id: id})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	r, ok := resp.(rest.ReadTask200JSONResponse)
	if !ok {
		t.Fatalf("expected ReadTask200JSONResponse, got %T", resp)
	}

	if r.Task.IsDone == nil || !*r.Task.IsDone {
		t.Fatalf("expected IsDone to be true, got %v", r.Task.IsDone)
	}
}
