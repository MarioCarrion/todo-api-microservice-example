package internal

import (
	"errors"
	"fmt"
)

// Error represents an error that could be wrapping another error, it includes a code for determining what
// triggered the error.
type Error struct {
	orig error
	msg  string
	code ErrorCode
}

// ErrorCode defines supported error codes.
type ErrorCode uint

const (
	ErrorCodeUnknown ErrorCode = iota
	ErrorCodeNotFound
	ErrorCodeInvalidArgument
)

// WrapErrorf returns a wrapped error. When code is ErrorCodeUnknown and orig wraps an *Error, the code of
// that error is kept, so wrapping in upper layers does not hide why the error happened.
func WrapErrorf(orig error, code ErrorCode, format string, a ...any) error {
	if code == ErrorCodeUnknown {
		if ierr, ok := errors.AsType[*Error](orig); ok {
			code = ierr.code
		}
	}

	return &Error{
		code: code,
		orig: orig,
		msg:  fmt.Sprintf(format, a...),
	}
}

// NewErrorf instantiates a new error.
func NewErrorf(code ErrorCode, format string, a ...any) error {
	return WrapErrorf(nil, code, format, a...)
}

// Error returns the message, when wrapping errors the wrapped error is returned.
func (e *Error) Error() string {
	if e.orig != nil {
		return fmt.Sprintf("%s: %v", e.msg, e.orig)
	}

	return e.msg
}

// Unwrap returns the wrapped error, if any.
func (e *Error) Unwrap() error {
	return e.orig
}

// Message returns the message of this error alone, without the wrapped error.
func (e *Error) Message() string {
	return e.msg
}

// Code returns the code representing this error.
func (e *Error) Code() ErrorCode {
	return e.code
}
