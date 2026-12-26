package elasticsearch

import (
	"errors"
	"net/http"
	"testing"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

func TestResponseError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status int
		code   internal.ErrorCode
	}{
		// The request itself is wrong, it fails every time.
		{http.StatusBadRequest, internal.ErrorCodeInvalidArgument},
		{http.StatusRequestEntityTooLarge, internal.ErrorCodeInvalidArgument},
		// It may succeed later, for example after fixing credentials or removing a write block.
		{http.StatusUnauthorized, internal.ErrorCodeUnknown},
		{http.StatusForbidden, internal.ErrorCodeUnknown},
		{http.StatusNotFound, internal.ErrorCodeUnknown},
		{http.StatusConflict, internal.ErrorCodeUnknown},
		{http.StatusRequestTimeout, internal.ErrorCodeUnknown},
		{http.StatusTooManyRequests, internal.ErrorCodeUnknown},
		{http.StatusInternalServerError, internal.ErrorCodeUnknown},
		{http.StatusServiceUnavailable, internal.ErrorCodeUnknown},
	}

	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			t.Parallel()

			var ierr *internal.Error
			if err := responseError("op", tt.status); !errors.As(err, &ierr) || ierr.Code() != tt.code {
				t.Fatalf("status %d: expected code %d, got %v", tt.status, tt.code, err)
			}
		})
	}
}
