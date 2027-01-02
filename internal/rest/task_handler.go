package rest

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

//go:generate counterfeiter -generate

//counterfeiter:generate -o resttesting/task_service.gen.go . TaskService

// defaultSearchSize is the number of tasks a search returns when the request doesn't say, the default documented by
// the API. An omitted size decodes to 0, the same as an explicit 0, which would return no tasks.
const defaultSearchSize = 10

// TaskService ...
type TaskService interface {
	By(ctx context.Context, args internal.SearchParams) (internal.SearchResults, error)
	Create(ctx context.Context, params internal.CreateParams) (internal.Task, error)
	Delete(ctx context.Context, id string) error
	ByID(ctx context.Context, id string) (internal.Task, error)
	Update(ctx context.Context, id string, args internal.UpdateParams) error
}

// TaskHandler implements the REST API for Tasks.
type TaskHandler struct {
	svc    TaskService
	logger *slog.Logger
}

// NewTaskHandler instantiates the REST API for Tasks, logger is used for errors not returned to clients.
func NewTaskHandler(svc TaskService, logger *slog.Logger) *TaskHandler {
	return &TaskHandler{
		svc:    svc,
		logger: logger,
	}
}

func (t *TaskHandler) CreateTask(ctx context.Context, req CreateTaskRequestObject) (CreateTaskResponseObject, error) {
	var priority *internal.Priority
	if req.Body.Priority != nil {
		priority = req.Body.Priority.ToDomain()
	}

	var dates *internal.Dates
	if req.Body.Dates != nil {
		dates = new(req.Body.Dates.ToDomain())
	}

	task, err := t.svc.Create(ctx, internal.CreateParams{
		Description: req.Body.Description,
		Priority:    priority,
		Dates:       dates,
	})
	if err != nil {
		if errorCode(err) == internal.ErrorCodeInvalidArgument {
			return CreateTask400JSONResponse{ErrorResponseJSONResponse{Error: t.badRequest(ctx, "CreateTask", err)}}, nil
		}

		return CreateTask500JSONResponse{Error: t.internalError(ctx, "CreateTask", err)}, nil
	}

	id, err := uuid.Parse(task.ID)
	if err != nil {
		return CreateTask500JSONResponse{Error: t.internalError(ctx, "CreateTask: uuid.Parse", err)}, nil
	}

	resp := CreateTask201JSONResponse{
		Task: Task{
			ID:          id,
			Description: task.Description,
		},
	}

	if task.Dates != nil {
		resp.Task.Dates = new(newDates(*task.Dates))
	}

	if task.Priority != nil {
		resp.Task.Priority = new(NewPriority(*task.Priority))
	}

	return resp, nil
}

func (t *TaskHandler) DeleteTask(ctx context.Context, request DeleteTaskRequestObject) (DeleteTaskResponseObject, error) {
	if err := t.svc.Delete(ctx, request.Id.String()); err != nil {
		if errorCode(err) == internal.ErrorCodeNotFound {
			return DeleteTask404Response{}, nil
		}

		return DeleteTask500JSONResponse{Error: t.internalError(ctx, "DeleteTask", err)}, nil
	}

	return DeleteTask200Response{}, nil
}

func (t *TaskHandler) ReadTask(ctx context.Context, request ReadTaskRequestObject) (ReadTaskResponseObject, error) {
	task, err := t.svc.ByID(ctx, request.Id.String())
	if err != nil {
		if errorCode(err) == internal.ErrorCodeNotFound {
			return ReadTask404Response{}, nil
		}

		return ReadTask500JSONResponse{Error: t.internalError(ctx, "ReadTask", err)}, nil
	}

	id, err := uuid.Parse(task.ID)
	if err != nil {
		return ReadTask500JSONResponse{Error: t.internalError(ctx, "ReadTask: uuid.Parse", err)}, nil
	}

	resp := ReadTask200JSONResponse{ReadTasksResponseJSONResponse{
		Task: &Task{
			ID:          id,
			Description: task.Description,
			IsDone:      &task.IsDone,
		},
	}}

	if task.Dates != nil {
		resp.Task.Dates = new(newDates(*task.Dates))
	}

	if task.Priority != nil {
		resp.Task.Priority = new(NewPriority(*task.Priority))
	}

	return resp, nil
}

func (t *TaskHandler) UpdateTask(ctx context.Context, req UpdateTaskRequestObject) (UpdateTaskResponseObject, error) {
	var priority *internal.Priority
	if req.Body.Priority != nil {
		priority = req.Body.Priority.ToDomain()
	}

	var dates *internal.Dates
	if req.Body.Dates != nil {
		dates = new(req.Body.Dates.ToDomain())
	}

	if err := t.svc.Update(ctx, req.Id.String(), internal.UpdateParams{
		Description: req.Body.Description,
		Priority:    priority,
		Dates:       dates,
		IsDone:      req.Body.IsDone,
	}); err != nil {
		code := errorCode(err)
		if code == internal.ErrorCodeInvalidArgument {
			return UpdateTask400JSONResponse{ErrorResponseJSONResponse{Error: t.badRequest(ctx, "UpdateTask", err)}}, nil
		}

		if code == internal.ErrorCodeNotFound {
			return UpdateTask404Response{}, nil
		}

		return UpdateTask500JSONResponse{Error: t.internalError(ctx, "UpdateTask", err)}, nil
	}

	return UpdateTask200Response{}, nil
}

func (t *TaskHandler) SearchTask(ctx context.Context, req SearchTaskRequestObject) (SearchTaskResponseObject, error) {
	var priority *internal.Priority

	if req.Body.Priority != nil {
		priority = req.Body.Priority.ToDomain()
	}

	size := req.Body.Size
	if size == 0 {
		size = defaultSearchSize
	}

	res, err := t.svc.By(ctx, internal.SearchParams{
		Description: req.Body.Description,
		Priority:    priority,
		IsDone:      req.Body.IsDone,
		From:        req.Body.From,
		Size:        size,
	})
	if err != nil {
		if errorCode(err) == internal.ErrorCodeInvalidArgument {
			return SearchTask400JSONResponse{ErrorResponseJSONResponse{Error: t.badRequest(ctx, "SearchTask", err)}}, nil
		}

		return SearchTask500JSONResponse{Error: t.internalError(ctx, "SearchTask", err)}, nil
	}

	tasks := make([]Task, len(res.Tasks))

	for i, task := range res.Tasks { //nolint: varnamelen
		id, err := uuid.Parse(task.ID)
		if err != nil {
			return SearchTask500JSONResponse{Error: t.internalError(ctx, "SearchTask: uuid.Parse", err)}, nil
		}

		tasks[i].ID = id
		tasks[i].Description = task.Description

		if task.Priority != nil {
			tasks[i].Priority = new(NewPriority(*task.Priority))
		}

		if task.Dates != nil {
			tasks[i].Dates = new(newDates(*task.Dates))
		}

		tasks[i].IsDone = &task.IsDone
	}

	resp := SearchTask200JSONResponse{
		Tasks: &tasks,
	}

	return resp, nil
}

// errorCode returns the code of the internal.Error in err, or internal.ErrorCodeUnknown.
func errorCode(err error) internal.ErrorCode {
	if ierr, ok := errors.AsType[*internal.Error](err); ok {
		return ierr.Code()
	}

	return internal.ErrorCodeUnknown
}

// badRequest logs err and returns the message sent to clients, only the validation errors are exposed.
func (t *TaskHandler) badRequest(ctx context.Context, operation string, err error) string {
	t.logger.InfoContext(ctx, operation, slog.Any("error", err))

	return badRequestMessage(err)
}

// internalError logs err and returns the message sent to clients, internal details are not exposed.
func (t *TaskHandler) internalError(ctx context.Context, operation string, err error) string {
	t.logger.ErrorContext(ctx, operation, slog.Any("error", err))

	return http.StatusText(http.StatusInternalServerError)
}
