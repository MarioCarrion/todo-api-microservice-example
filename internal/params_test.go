package internal_test

import (
	"errors"
	"testing"
	"time"

	validation "github.com/go-ozzo/ozzo-validation/v4"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

func TestCreateParams_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   internal.CreateParams
		withErr bool
	}{
		{
			"OK",
			internal.CreateParams{
				Description: "Description",
				Priority:    new(internal.PriorityLow),
			},
			false,
		},
		{
			"ERR",
			internal.CreateParams{},
			true,
		},
		{
			"ERR",
			internal.CreateParams{},
			true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			actualErr := tt.input.Validate()
			if (actualErr != nil) != tt.withErr {
				t.Fatalf("expected error %t, got %s", tt.withErr, actualErr)
			}

			var ierr validation.Errors
			if tt.withErr && !errors.As(actualErr, &ierr) {
				t.Fatalf("expected %T error, got %T", ierr, actualErr)
			}
		})
	}
}

func TestSearchParams_IsZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  internal.SearchParams
		output bool
	}{
		{
			"OK",
			internal.SearchParams{
				Description: new("description"),
				Priority:    new(internal.PriorityHigh),
				IsDone:      new(false),
			},
			false,
		},
		{
			"OK: Description",
			internal.SearchParams{
				Priority: new(internal.PriorityHigh),
				IsDone:   new(false),
			},
			false,
		},
		{
			"OK: Priority",
			internal.SearchParams{
				Description: new("description"),
				IsDone:      new(false),
			},
			false,
		},
		{
			"OK: IsDone",
			internal.SearchParams{
				Description: new("description"),
				Priority:    new(internal.PriorityHigh),
			},
			false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if actual := tt.input.IsZero(); actual != tt.output {
				t.Fatalf("expected %t, got %t", tt.output, actual)
			}
		})
	}
}

func TestUpdateParams_Validate(t *testing.T) {
	t.Parallel()

	now := time.Now()
	before := now.Add(-time.Hour)

	tests := []struct {
		name    string
		input   internal.UpdateParams
		withErr bool
	}{
		{
			"OK: nothing received",
			internal.UpdateParams{},
			false,
		},
		{
			"OK: all values",
			internal.UpdateParams{
				Description: new("Description"),
				Priority:    new(internal.PriorityLow),
				Dates:       &internal.Dates{Start: &before, Due: &now},
				IsDone:      new(true),
			},
			false,
		},
		{
			"ERR: empty description",
			internal.UpdateParams{Description: new("")},
			true,
		},
		{
			"ERR: unknown priority",
			internal.UpdateParams{Priority: new(internal.Priority(-1))},
			true,
		},
		{
			"ERR: start after due",
			internal.UpdateParams{Dates: &internal.Dates{Start: &now, Due: &before}},
			true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			actualErr := tt.input.Validate()
			if (actualErr != nil) != tt.withErr {
				t.Fatalf("expected error %t, got %v", tt.withErr, actualErr)
			}

			var ierr *internal.Error
			if tt.withErr && (!errors.As(actualErr, &ierr) || ierr.Code() != internal.ErrorCodeInvalidArgument) {
				t.Fatalf("expected %T error with invalid argument code, got %T", ierr, actualErr)
			}
		})
	}
}

func TestSearchParams_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   internal.SearchParams
		withErr bool
	}{
		{"OK: zero values", internal.SearchParams{}, false},
		{"OK: positive values", internal.SearchParams{From: 10, Size: 20}, false},
		{"ERR: negative from", internal.SearchParams{From: -1, Size: 10}, true},
		{"ERR: negative size", internal.SearchParams{Size: -1}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			actualErr := tt.input.Validate()
			if (actualErr != nil) != tt.withErr {
				t.Fatalf("expected error %t, got %v", tt.withErr, actualErr)
			}

			var ierr *internal.Error
			if tt.withErr && (!errors.As(actualErr, &ierr) || ierr.Code() != internal.ErrorCodeInvalidArgument) {
				t.Fatalf("expected %T error with invalid argument code, got %T", ierr, actualErr)
			}
		})
	}
}
