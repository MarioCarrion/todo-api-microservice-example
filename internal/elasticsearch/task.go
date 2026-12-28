// Package elasticsearch implements the Elasticsearch repository.
package elasticsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	esv7 "github.com/elastic/go-elasticsearch/v7"
	esv7api "github.com/elastic/go-elasticsearch/v7/esapi"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

const match = "match"

// Task represents the repository used for interacting with Task records.
type Task struct {
	client *esv7.Client
	index  string
}

//nolint:tagliatelle
type indexedTask struct {
	// XXX: `SubTasks` and `Categories` will be added in future episodes
	ID          string             `json:"id"`
	Description string             `json:"description"`
	Priority    *internal.Priority `json:"priority"`
	IsDone      bool               `json:"is_done"`
	DateStart   int64              `json:"date_start"`
	DateDue     int64              `json:"date_due"`
}

// NewTask instantiates the Task repository.
func NewTask(client *esv7.Client) *Task {
	return &Task{
		client: client,
		index:  "tasks",
	}
}

// Index creates or updates a task in an index.
func (t *Task) Index(ctx context.Context, task internal.Task) error {
	// Without an ID Elasticsearch generates one, the document then can't be updated or deleted.
	if task.ID == "" {
		return internal.NewErrorf(internal.ErrorCodeInvalidArgument, "task id is required")
	}

	body := indexedTask{
		ID:          task.ID,
		Description: task.Description,
		Priority:    task.Priority,
		IsDone:      task.IsDone,
	}

	if task.Dates != nil {
		if task.Dates.Start != nil {
			body.DateStart = task.Dates.Start.UnixNano()
		}

		if task.Dates.Due != nil {
			body.DateDue = task.Dates.Due.UnixNano()
		}
	}

	var buf bytes.Buffer

	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "json.NewEncoder.Encode")
	}

	req := esv7api.IndexRequest{
		Index:      t.index,
		Body:       &buf,
		DocumentID: task.ID,
		Refresh:    "true",
	}

	resp, err := req.Do(ctx, t.client)
	if err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "IndexRequest.Do")
	}
	defer resp.Body.Close()

	if resp.IsError() {
		return responseError("IndexRequest.Do", resp.StatusCode, errorType(resp.Body))
	}

	io.Copy(io.Discard, resp.Body) //nolint: errcheck

	return nil
}

// Delete removes a task from the index.
func (t *Task) Delete(ctx context.Context, id string) error {
	// Without an ID the request is sent to the index type path, which Elasticsearch rejects with a 405.
	if id == "" {
		return internal.NewErrorf(internal.ErrorCodeInvalidArgument, "task id is required")
	}

	req := esv7api.DeleteRequest{
		Index:      t.index,
		DocumentID: id,
	}

	resp, err := req.Do(ctx, t.client)
	if err != nil {
		return internal.WrapErrorf(err, internal.ErrorCodeUnknown, "DeleteRequest.Do")
	}
	defer resp.Body.Close()

	// The task is already gone, deleting it again (for example a replayed message) is not an error.
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}

	if resp.IsError() {
		return responseError("DeleteRequest.Do", resp.StatusCode, errorType(resp.Body))
	}

	io.Copy(io.Discard, resp.Body) //nolint: errcheck

	return nil
}

// Search returns tasks matching a query.
//
//nolint:funlen,cyclop
func (t *Task) Search(ctx context.Context, args internal.SearchParams) (internal.SearchResults, error) {
	if args.IsZero() {
		return internal.SearchResults{}, nil
	}

	should := make([]any, 0, 3)

	if args.Description != nil {
		should = append(should, map[string]any{
			match: map[string]any{
				"description": *args.Description,
			},
		})
	}

	if args.Priority != nil {
		should = append(should, map[string]any{
			match: map[string]any{
				"priority": *args.Priority,
			},
		})
	}

	if args.IsDone != nil {
		should = append(should, map[string]any{
			match: map[string]any{
				"is_done": *args.IsDone,
			},
		})
	}

	var query map[string]any

	if len(should) > 1 {
		query = map[string]any{
			"query": map[string]any{
				"bool": map[string]any{
					"should": should,
				},
			},
		}
	} else {
		query = map[string]any{
			"query": should[0],
		}
	}

	query["sort"] = []any{
		"_score",
		map[string]any{"id": "asc"},
	}

	query["from"] = args.From
	query["size"] = args.Size

	var buf bytes.Buffer

	if err := json.NewEncoder(&buf).Encode(query); err != nil {
		return internal.SearchResults{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "json.NewEncoder.Encode")
	}

	req := esv7api.SearchRequest{
		Index: []string{t.index},
		Body:  &buf,
	}

	resp, err := req.Do(ctx, t.client)
	if err != nil {
		return internal.SearchResults{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "SearchRequest.Do")
	}
	defer resp.Body.Close()

	if resp.IsError() {
		return internal.SearchResults{}, internal.NewErrorf(internal.ErrorCodeUnknown, "SearchRequest.Do %d", resp.StatusCode)
	}

	//nolint: tagliatelle
	var hits struct {
		Hits struct {
			Total struct {
				Value int64 `json:"value"`
			} `json:"total"`
			Hits []struct {
				Source indexedTask `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&hits); err != nil {
		return internal.SearchResults{}, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "json.NewDecoder.Decode")
	}

	res := make([]internal.Task, len(hits.Hits.Hits))

	for index, hit := range hits.Hits.Hits {
		res[index].ID = hit.Source.ID
		res[index].Description = hit.Source.Description
		res[index].Priority = hit.Source.Priority
		res[index].IsDone = hit.Source.IsDone

		if hit.Source.DateStart != 0 || hit.Source.DateDue != 0 {
			dates := internal.Dates{}

			if hit.Source.DateStart != 0 {
				dates.Start = new(time.Unix(0, hit.Source.DateStart).UTC())
			}

			if hit.Source.DateDue != 0 {
				dates.Due = new(time.Unix(0, hit.Source.DateDue).UTC())
			}

			res[index].Dates = &dates
		}
	}

	return internal.SearchResults{
		Tasks: res,
		Total: hits.Hits.Total.Value,
	}, nil
}

// indexClosedErrorType is the error type of the 400 Elasticsearch returns when the index is closed.
const indexClosedErrorType = "index_closed_exception"

// responseError returns the error for a failed response. Only responses meaning the request itself is wrong use
// ErrorCodeInvalidArgument, because sending it again fails every time: 400 (for example a rejected document) and
// 413 (a document too large). The exception is a 400 for a closed index, which succeeds once the index is reopened.
// Every other status may succeed later and uses ErrorCodeUnknown, for example 403 for a write block on the index,
// 401 for credentials or 429 for rate limiting.
func responseError(operation string, status int, errType string) error {
	code := internal.ErrorCodeUnknown

	switch {
	case status == http.StatusBadRequest && errType != indexClosedErrorType,
		status == http.StatusRequestEntityTooLarge:
		code = internal.ErrorCodeInvalidArgument
	}

	if errType != "" {
		return internal.NewErrorf(code, "%s %d %s", operation, status, errType)
	}

	return internal.NewErrorf(code, "%s %d", operation, status)
}

// errorType returns the type of the error in an Elasticsearch error response, or an empty string when the body
// doesn't have one.
func errorType(body io.Reader) string {
	var resp struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}

	if err := json.NewDecoder(body).Decode(&resp); err != nil {
		return ""
	}

	return resp.Error.Type
}
