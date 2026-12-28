package elasticsearch

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

func TestResponseError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status  int
		errType string
		code    internal.ErrorCode
	}{
		// The request itself is wrong, it fails every time.
		{http.StatusBadRequest, "mapper_parsing_exception", internal.ErrorCodeInvalidArgument},
		{http.StatusBadRequest, "", internal.ErrorCodeInvalidArgument},
		{http.StatusRequestEntityTooLarge, "", internal.ErrorCodeInvalidArgument},
		// It may succeed later, for example after reopening the index, fixing credentials or removing a write block.
		{http.StatusBadRequest, "index_closed_exception", internal.ErrorCodeUnknown},
		{http.StatusUnauthorized, "", internal.ErrorCodeUnknown},
		{http.StatusForbidden, "cluster_block_exception", internal.ErrorCodeUnknown},
		{http.StatusNotFound, "", internal.ErrorCodeUnknown},
		{http.StatusConflict, "", internal.ErrorCodeUnknown},
		{http.StatusRequestTimeout, "", internal.ErrorCodeUnknown},
		{http.StatusTooManyRequests, "", internal.ErrorCodeUnknown},
		{http.StatusInternalServerError, "", internal.ErrorCodeUnknown},
		{http.StatusServiceUnavailable, "", internal.ErrorCodeUnknown},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d %s", tt.status, tt.errType), func(t *testing.T) {
			t.Parallel()

			var ierr *internal.Error
			if err := responseError("op", tt.status, tt.errType); !errors.As(err, &ierr) || ierr.Code() != tt.code {
				t.Fatalf("status %d %q: expected code %d, got %v", tt.status, tt.errType, tt.code, err)
			}
		})
	}
}

func TestErrorType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want string
	}{
		{"error object", `{"error":{"type":"index_closed_exception","reason":"closed"},"status":400}`, "index_closed_exception"},
		{"error string", `{"error":"Incorrect HTTP method","status":405}`, ""},
		{"not json", `<html></html>`, ""},
		{"empty", ``, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := errorType(strings.NewReader(tt.body)); got != tt.want {
				t.Fatalf("expected %q, got %q", tt.want, got)
			}
		})
	}
}
