package model

import (
	"slices"
	"strings"
)

// UserError carries an error code and its unmodified arguments to the client.
// Plain errors from other subsystems carry only Text.
type UserError struct {
	Code     string     `json:"code,omitempty"`
	Args     []string   `json:"args,omitempty"`
	Text     string     `json:"text,omitempty"`
	Cause    *UserError `json:"cause,omitempty"`
	original error
}

// Equal compares the published diagnostics, including separately allocated
// instances of the same recurring connection failure.
func (e *UserError) Equal(other *UserError) bool {
	return e == other || e != nil && other != nil && e.Code == other.Code &&
		e.Text == other.Text && slices.Equal(e.Args, other.Args) && e.Cause.Equal(other.Cause)
}

// WrapProblem preserves both messages across IPC. The last placeholder in
// the outer translation receives the translated cause.
func WrapProblem(code string, err error, args ...string) *UserError {
	return &UserError{Code: code, Args: args, Cause: UserMessage(err), original: err}
}

func (e *UserError) Unwrap() error {
	if e.original != nil {
		return e.original
	}
	if e.Cause == nil {
		return nil
	}
	return e.Cause
}

func Problem(code string, args ...string) *UserError {
	return &UserError{Code: code, Args: args}
}

func (e *UserError) Error() string {
	if e.Code == "" {
		return e.Text
	}
	parts := append([]string{e.Code}, e.Args...)
	if e.Cause != nil {
		parts = append(parts, e.Cause.Error())
	}
	return strings.Join(parts, " · ")
}

func UserMessage(err error) *UserError {
	if err == nil {
		return nil
	}
	if e, ok := err.(*UserError); ok {
		return e
	}
	return &UserError{Text: err.Error()}
}
