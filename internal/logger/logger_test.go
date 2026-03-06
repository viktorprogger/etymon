package logger

import (
	"log/slog"
	"os"
	"testing"
)

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected slog.Level
	}{
		{
			name:     "debug level",
			envValue: "debug",
			expected: slog.LevelDebug,
		},
		{
			name:     "info level",
			envValue: "info",
			expected: slog.LevelInfo,
		},
		{
			name:     "warn level",
			envValue: "warn",
			expected: slog.LevelWarn,
		},
		{
			name:     "warning level",
			envValue: "warning",
			expected: slog.LevelWarn,
		},
		{
			name:     "error level",
			envValue: "error",
			expected: slog.LevelError,
		},
		{
			name:     "uppercase",
			envValue: "DEBUG",
			expected: slog.LevelDebug,
		},
		{
			name:     "mixed case",
			envValue: "WaRn",
			expected: slog.LevelWarn,
		},
		{
			name:     "with whitespace",
			envValue: "  info  ",
			expected: slog.LevelInfo,
		},
		{
			name:     "invalid level",
			envValue: "invalid",
			expected: slog.LevelInfo,
		},
		{
			name:     "empty string",
			envValue: "",
			expected: slog.LevelInfo,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_LOG_LEVEL", tt.envValue)
			defer os.Unsetenv("PHP_LSP_LOG_LEVEL")

			got := parseLogLevel()
			if got != tt.expected {
				t.Errorf("parseLogLevel() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseFormatFromEnv(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected string
	}{
		{
			name:     "json format",
			envValue: "json",
			expected: "json",
		},
		{
			name:     "text format",
			envValue: "text",
			expected: "text",
		},
		{
			name:     "uppercase json",
			envValue: "JSON",
			expected: "json",
		},
		{
			name:     "with whitespace",
			envValue: "  json  ",
			expected: "json",
		},
		{
			name:     "invalid format defaults to text",
			envValue: "xml",
			expected: "text",
		},
		{
			name:     "empty defaults to text",
			envValue: "",
			expected: "text",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_LOG_FORMAT", tt.envValue)
			defer os.Unsetenv("PHP_LSP_LOG_FORMAT")

			got := parseFormatFromEnv()
			if got != tt.expected {
				t.Errorf("parseFormatFromEnv() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestInit(t *testing.T) {
	tests := []struct {
		name        string
		levelEnv    string
		formatEnv   string
		expectPanic bool
	}{
		{
			name:        "default initialization",
			levelEnv:    "",
			formatEnv:   "",
			expectPanic: false,
		},
		{
			name:        "json format",
			levelEnv:    "debug",
			formatEnv:   "json",
			expectPanic: false,
		},
		{
			name:        "text format",
			levelEnv:    "error",
			formatEnv:   "text",
			expectPanic: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.levelEnv != "" {
				os.Setenv("PHP_LSP_LOG_LEVEL", tt.levelEnv)
				defer os.Unsetenv("PHP_LSP_LOG_LEVEL")
			}
			if tt.formatEnv != "" {
				os.Setenv("PHP_LSP_LOG_FORMAT", tt.formatEnv)
				defer os.Unsetenv("PHP_LSP_LOG_FORMAT")
			}

			defer func() {
				if r := recover(); r != nil {
					if !tt.expectPanic {
						t.Errorf("Init() panicked unexpectedly: %v", r)
					}
				}
			}()

			Init()

			if Logger == nil {
				t.Error("Init() did not initialize Logger")
			}
		})
	}
}

func TestLoggerFunctions(t *testing.T) {
	Init()

	tests := []struct {
		name string
		fn   func()
	}{
		{
			name: "Debug",
			fn:   func() { Debug("test debug", "key", "value") },
		},
		{
			name: "Info",
			fn:   func() { Info("test info", "key", "value") },
		},
		{
			name: "Warn",
			fn:   func() { Warn("test warn", "key", "value") },
		},
		{
			name: "Error",
			fn:   func() { Error("test error", "key", "value") },
		},
		{
			name: "With",
			fn:   func() { With("context", "test").Info("test with") },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s() panicked: %v", tt.name, r)
				}
			}()
			tt.fn()
		})
	}
}
