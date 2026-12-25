package internal

import (
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

// CreateParams defines the arguments used for creating Task records.
type CreateParams struct {
	Description string
	Priority    *Priority
	Dates       *Dates
}

// Validate indicates whether the fields are valid or not.
func (c CreateParams) Validate() error {
	task := Task{
		Description: c.Description,
		Priority:    c.Priority,
		Dates:       c.Dates,
	}

	if err := validation.Validate(&task); err != nil {
		return WrapErrorf(err, ErrorCodeInvalidArgument, "validation.Validate")
	}

	return nil
}

//-

// SearchParams defines the arguments used for searching Task records.
type SearchParams struct {
	Description *string
	Priority    *Priority
	IsDone      *bool
	From        int64
	Size        int64
}

// Validate indicates whether the pagination values are valid or not.
func (a SearchParams) Validate() error {
	if err := validation.ValidateStruct(&a,
		validation.Field(&a.From, validation.Min(0)),
		validation.Field(&a.Size, validation.Min(0)),
	); err != nil {
		return WrapErrorf(err, ErrorCodeInvalidArgument, "validation.Validate")
	}

	return nil
}

// IsZero determines whether the search arguments have values or not.
func (a SearchParams) IsZero() bool {
	return a.Description == nil &&
		a.Priority == nil &&
		a.IsDone == nil
}

// SearchResults defines the collection of tasks that were found.
type SearchResults struct {
	Tasks []Task
	Total int64
}

// UpdateParams defines the arguments used to update a Task record.
type UpdateParams struct {
	Description *string
	Priority    *Priority
	Dates       *Dates
	IsDone      *bool
}

// Validate indicates whether the received fields are valid or not, fields not received are not validated.
func (u UpdateParams) Validate() error {
	if err := validation.ValidateStruct(&u,
		validation.Field(&u.Description, validation.NilOrNotEmpty),
		validation.Field(&u.Priority),
		validation.Field(&u.Dates),
	); err != nil {
		return WrapErrorf(err, ErrorCodeInvalidArgument, "validation.Validate")
	}

	return nil
}
