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
)

var Logger *slog.Logger

func Init() {
	level := parseLevelFromEnv()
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

	Logger = slog.New(handler)
	slog.SetDefault(Logger)
}

func parseLevelFromEnv() slog.Level {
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

func Debug(msg string, args ...any) {
	Logger.Debug(msg, args...)
}

func Info(msg string, args ...any) {
	Logger.Info(msg, args...)
}

func Warn(msg string, args ...any) {
	Logger.Warn(msg, args...)
}

func Error(msg string, args ...any) {
	Logger.Error(msg, args...)
}

func With(args ...any) *slog.Logger {
	return Logger.With(args...)
}
