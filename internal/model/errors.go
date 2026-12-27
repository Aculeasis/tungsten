package model

import "strings"

// UserError carries an error code and its unmodified arguments to the client.
// Plain errors from other subsystems carry only Text.
type UserError struct {
	Code string   `json:"code,omitempty"`
	Args []string `json:"args,omitempty"`
	Text string   `json:"text,omitempty"`
}

func Problem(code string, args ...string) *UserError {
	return &UserError{Code: code, Args: args}
}

func (e *UserError) Error() string {
	if e.Code == "" {
		return e.Text
	}
	return strings.Join(append([]string{e.Code}, e.Args...), " · ")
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
