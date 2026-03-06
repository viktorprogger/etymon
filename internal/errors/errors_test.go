package errors

import (
	"errors"
	"testing"
)

func TestErrorTypes(t *testing.T) {
	tests := []struct {
		name string
		err  error
		msg  string
	}{
		{"ErrNotFound", ErrNotFound, "not found"},
		{"ErrInvalidInput", ErrInvalidInput, "invalid input"},
		{"ErrInternal", ErrInternal, "internal error"},
		{"ErrPSR4Violation", ErrPSR4Violation, "PSR-4 violation"},
		{"ErrIndexerNotReady", ErrIndexerNotReady, "indexer not initialized"},
		{"ErrInvalidURI", ErrInvalidURI, "invalid URI"},
		{"ErrFileRead", ErrFileRead, "failed to read file"},
		{"ErrFileWrite", ErrFileWrite, "failed to write file"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.err == nil {
				t.Error("error should not be nil")
			}
			if tt.err.Error() != tt.msg {
				t.Errorf("error message = %v, want %v", tt.err.Error(), tt.msg)
			}
		})
	}
}

func TestError_Error(t *testing.T) {
	tests := []struct {
		name     string
		err      *Error
		expected string
	}{
		{
			name:     "with operation",
			err:      &Error{Op: "test_operation", Err: ErrNotFound},
			expected: "test_operation: not found",
		},
		{
			name:     "without operation",
			err:      &Error{Op: "", Err: ErrInvalidInput},
			expected: "invalid input",
		},
		{
			name:     "nested error",
			err:      &Error{Op: "outer", Err: &Error{Op: "inner", Err: ErrInternal}},
			expected: "outer: inner: internal error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.err.Error()
			if got != tt.expected {
				t.Errorf("Error() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestError_Unwrap(t *testing.T) {
	baseErr := ErrNotFound
	wrappedErr := &Error{Op: "test", Err: baseErr}

	unwrapped := wrappedErr.Unwrap()
	if unwrapped != baseErr {
		t.Errorf("Unwrap() = %v, want %v", unwrapped, baseErr)
	}

	if !errors.Is(wrappedErr, baseErr) {
		t.Error("errors.Is() should return true for wrapped error")
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		name string
		op   string
		err  error
	}{
		{
			name: "create new error",
			op:   "operation",
			err:  ErrNotFound,
		},
		{
			name: "empty operation",
			op:   "",
			err:  ErrInvalidInput,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := New(tt.op, tt.err)
			if err == nil {
				t.Fatal("New() returned nil")
			}

			var opErr *Error
			if !errors.As(err, &opErr) {
				t.Fatal("New() did not return *Error type")
			}

			if opErr.Op != tt.op {
				t.Errorf("Op = %v, want %v", opErr.Op, tt.op)
			}

			if !errors.Is(err, tt.err) {
				t.Errorf("error does not wrap %v", tt.err)
			}
		})
	}
}

func TestWrap(t *testing.T) {
	tests := []struct {
		name     string
		op       string
		err      error
		wantNil  bool
		validate func(*testing.T, error)
	}{
		{
			name:    "wrap non-nil error",
			op:      "test_op",
			err:     ErrNotFound,
			wantNil: false,
			validate: func(t *testing.T, err error) {
				var opErr *Error
				if !errors.As(err, &opErr) {
					t.Fatal("Wrap() did not return *Error type")
				}
				if opErr.Op != "test_op" {
					t.Errorf("Op = %v, want test_op", opErr.Op)
				}
				if !errors.Is(err, ErrNotFound) {
					t.Error("wrapped error does not contain ErrNotFound")
				}
			},
		},
		{
			name:    "wrap nil error returns nil",
			op:      "test_op",
			err:     nil,
			wantNil: true,
			validate: func(t *testing.T, err error) {
				if err != nil {
					t.Errorf("Wrap(nil) = %v, want nil", err)
				}
			},
		},
		{
			name:    "wrap already wrapped error",
			op:      "outer",
			err:     &Error{Op: "inner", Err: ErrInternal},
			wantNil: false,
			validate: func(t *testing.T, err error) {
				if err.Error() != "outer: inner: internal error" {
					t.Errorf("Error() = %v, want 'outer: inner: internal error'", err.Error())
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Wrap(tt.op, tt.err)
			if (err == nil) != tt.wantNil {
				t.Errorf("Wrap() nil = %v, wantNil %v", err == nil, tt.wantNil)
				return
			}
			if tt.validate != nil {
				tt.validate(t, err)
			}
		})
	}
}

func TestErrorChaining(t *testing.T) {
	baseErr := ErrNotFound
	err1 := Wrap("level1", baseErr)
	err2 := Wrap("level2", err1)
	err3 := Wrap("level3", err2)

	if !errors.Is(err3, baseErr) {
		t.Error("deeply wrapped error does not unwrap to base error")
	}

	expected := "level3: level2: level1: not found"
	if err3.Error() != expected {
		t.Errorf("Error() = %v, want %v", err3.Error(), expected)
	}
}

func TestErrorsAs(t *testing.T) {
	wrappedErr := Wrap("operation", ErrNotFound)

	var opErr *Error
	if !errors.As(wrappedErr, &opErr) {
		t.Fatal("errors.As() failed to extract *Error")
	}

	if opErr.Op != "operation" {
		t.Errorf("Op = %v, want operation", opErr.Op)
	}
}

func TestErrorsIs(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		target error
		want   bool
	}{
		{
			name:   "direct match",
			err:    ErrNotFound,
			target: ErrNotFound,
			want:   true,
		},
		{
			name:   "wrapped match",
			err:    Wrap("op", ErrNotFound),
			target: ErrNotFound,
			want:   true,
		},
		{
			name:   "no match",
			err:    Wrap("op", ErrNotFound),
			target: ErrInvalidInput,
			want:   false,
		},
		{
			name:   "deeply wrapped match",
			err:    Wrap("op3", Wrap("op2", Wrap("op1", ErrInternal))),
			target: ErrInternal,
			want:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := errors.Is(tt.err, tt.target)
			if got != tt.want {
				t.Errorf("errors.Is() = %v, want %v", got, tt.want)
			}
		})
	}
}
