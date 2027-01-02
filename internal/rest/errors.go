package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	validation "github.com/go-ozzo/ozzo-validation/v4"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

// badRequestMessage returns the message sent to clients for an error with code ErrorCodeInvalidArgument: the
// validation errors it holds, without the wrapping that names internal functions.
func badRequestMessage(err error) string {
	if verrs, ok := errors.AsType[validation.Errors](err); ok {
		return verrs.Error()
	}

	return http.StatusText(http.StatusBadRequest)
}

// RequestErrorHandler returns the handler for request bodies that can't be decoded. The message sent to clients
// says what is wrong without naming internal types.
func RequestErrorHandler(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		logger.InfoContext(r.Context(), "invalid request body", slog.Any("error", err))

		writeError(w, http.StatusBadRequest, requestBodyMessage(err))
	}
}

// requestBodyMessage returns the message sent to clients for a request body that can't be decoded.
func requestBodyMessage(err error) string {
	if _, ok := errors.AsType[*json.SyntaxError](err); ok {
		return "invalid JSON"
	}

	if terr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && terr.Field != "" {
		return fmt.Sprintf("invalid type for field %q", terr.Field)
	}

	if ierr, ok := errors.AsType[*internal.Error](err); ok && ierr.Code() == internal.ErrorCodeInvalidArgument {
		if msg, ok := rootMessage(ierr); ok {
			return msg
		}
	}

	return "invalid request body"
}

// rootMessage returns the message of the innermost internal.Error in err when it wraps no other error, that is when
// it was created to say why the request is invalid. An internal.Error wrapping another error, for example one from
// encoding/json, names the operation that failed instead, which must not be sent to clients.
func rootMessage(err *internal.Error) (string, bool) {
	for {
		orig := err.Unwrap()
		if orig == nil {
			return err.Message(), true
		}

		next, ok := errors.AsType[*internal.Error](orig)
		if !ok {
			return "", false
		}

		err = next
	}
}

// ErrorHandler returns the handler for requests that fail before reaching TaskHandler, for example because of a
// malformed path parameter. Internal details are logged and not sent to clients.
func ErrorHandler(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		if perr, ok := errors.AsType[*InvalidParamFormatError](err); ok {
			logger.InfoContext(r.Context(), "invalid parameter", slog.Any("error", err))

			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid format for parameter %q", perr.ParamName))

			return
		}

		switch {
		case errors.Is(err, context.Canceled):
			// Client canceled the request; treat as a bad request from the client's perspective.
			writeError(w, http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
		case errors.Is(err, context.DeadlineExceeded):
			// Request timed out; indicate a gateway timeout.
			writeError(w, http.StatusGatewayTimeout, http.StatusText(http.StatusGatewayTimeout))
		default:
			logger.ErrorContext(r.Context(), "request failed", slog.Any("error", err))

			writeError(w, http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		}
	}
}

// writeError writes an ErrorResponse, the body the API documents for errors.
func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	// Encoding a string can't fail, and a write error means the client is gone: there is no one to report it to.
	_ = json.NewEncoder(w).Encode(ErrorResponse{Error: msg}) //nolint: errchkjson
}
