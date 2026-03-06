// Package errors provides typed error handling for the PHP LSP server.
//
// It defines common error types and provides utilities for error wrapping
// with operation context. This allows for better error tracking and debugging.
//
// Common error types:
//   - ErrNotFound: Resource not found
//   - ErrInvalidInput: Invalid input parameters
//   - ErrInternal: Internal server error
//   - ErrPSR4Violation: PSR-4 autoloading violation
//   - ErrIndexerNotReady: Indexer not initialized
//
// Example usage:
//
//	if err := doSomething(); err != nil {
//	    return errors.Wrap("operation_name", err)
//	}
//
//	if errors.Is(err, errors.ErrNotFound) {
//	    // Handle not found case
//	}
package errors

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrInvalidInput    = errors.New("invalid input")
	ErrInternal        = errors.New("internal error")
	ErrPSR4Violation   = errors.New("PSR-4 violation")
	ErrIndexerNotReady = errors.New("indexer not initialized")
	ErrInvalidURI      = errors.New("invalid URI")
	ErrFileRead        = errors.New("failed to read file")
	ErrFileWrite       = errors.New("failed to write file")
)

type Error struct {
	Op  string
	Err error
}

func (e *Error) Error() string {
	if e.Op == "" {
		return e.Err.Error()
	}
	return fmt.Sprintf("%s: %v", e.Op, e.Err)
}

func (e *Error) Unwrap() error {
	return e.Err
}

func New(op string, err error) error {
	return &Error{
		Op:  op,
		Err: err,
	}
}

func Wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{
		Op:  op,
		Err: err,
	}
}
