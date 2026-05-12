// Package logger provides structured logging capabilities for the PHP LSP server.
//
// It uses Go's standard log/slog package to provide leveled logging with
// contextual fields. Log output can be configured via environment variables:
//
//   - PHP_LSP_LOG_LEVEL: Set log level (debug, info, warn, error). Default: info
//   - PHP_LSP_LOG_FORMAT: Set output format (json, text). Default: text
//
// Example usage:
//
//	logger.Init()
//	logger.Info("server started", "port", 8080)
//	logger.Error("operation failed", "error", err, "file", path)
package logger

import (
	"log/slog"
	"os"
	"strings"
	"sync"
)

var (
	Logger   *slog.Logger
	loggerMu sync.RWMutex
)

func ensureLogger() *slog.Logger {
	loggerMu.RLock()
	l := Logger
	loggerMu.RUnlock()
	if l != nil {
		return l
	}

	loggerMu.Lock()
	defer loggerMu.Unlock()
	if Logger != nil {
		return Logger
	}

	opts := &slog.HandlerOptions{
		Level:     parseLogLevel(),
		AddSource: true,
	}

	var handler slog.Handler
	if parseFormatFromEnv() == "json" {
		handler = slog.NewJSONHandler(os.Stderr, opts)
	} else {
		handler = slog.NewTextHandler(os.Stderr, opts)
	}

	Logger = slog.New(handler)
	slog.SetDefault(Logger)
	return Logger
}

// Init initializes the global logger with configuration from environment variables.
// It should be called once at application startup before any logging occurs.
//
// Configuration is read from:
//   - PHP_LSP_LOG_LEVEL: Sets the minimum log level (debug, info, warn, error)
//   - PHP_LSP_LOG_FORMAT: Sets the output format (json, text)
//
// If environment variables are not set, defaults to INFO level with text format.
func Init() {
	level := parseLogLevel()
	format := parseFormatFromEnv()

	opts := &slog.HandlerOptions{
		Level:     level,
		AddSource: true,
	}

	var handler slog.Handler
	if format == "json" {
		handler = slog.NewJSONHandler(os.Stderr, opts)
	} else {
		handler = slog.NewTextHandler(os.Stderr, opts)
	}

	l := slog.New(handler)

	loggerMu.Lock()
	Logger = l
	loggerMu.Unlock()

	slog.SetDefault(l)
}

// parseLogLevel converts a string log level to slog.Level.
// Supported values: "debug", "info", "warn", "error" (case-insensitive).
// Returns slog.LevelInfo if the level string is not recognized.
func parseLogLevel() slog.Level {
	levelStr := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_LOG_LEVEL")))
	switch levelStr {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func parseFormatFromEnv() string {
	format := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_LOG_FORMAT")))
	if format == "json" {
		return "json"
	}
	return "text"
}

// Debug logs a debug-level message with optional key-value pairs.
// Debug messages are only logged when log level is set to DEBUG.
//
// Example:
//
//	logger.Debug("processing file", "path", filePath, "size", fileSize)
func Debug(msg string, args ...any) {
	ensureLogger().Debug(msg, args...)
}

// Info logs an info-level message with optional key-value pairs.
// Info is the default log level and should be used for important events.
//
// Example:
//
//	logger.Info("server started", "port", 8080, "version", version)
func Info(msg string, args ...any) {
	ensureLogger().Info(msg, args...)
}

// Warn logs a warning-level message with optional key-value pairs.
// Use for recoverable issues that should be investigated.
//
// Example:
//
//	logger.Warn("file not found, using default", "path", configPath)
func Warn(msg string, args ...any) {
	ensureLogger().Warn(msg, args...)
}

// Error logs an error-level message with optional key-value pairs.
// Use for errors that prevent normal operation.
//
// Example:
//
//	logger.Error("failed to index file", "path", filePath, "error", err)
func Error(msg string, args ...any) {
	ensureLogger().Error(msg, args...)
}

func With(args ...any) *slog.Logger {
	return ensureLogger().With(args...)
}
