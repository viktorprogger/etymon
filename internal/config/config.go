// Package config provides centralized configuration management for the PHP LSP server.
//
// Configuration is loaded from environment variables with sensible defaults.
// The Config struct holds all server configuration including paths, indexer
// settings, and logging preferences.
//
// Environment variables:
//   - PHP_LSP_WORKERS: Number of indexer workers (default: 4)
//   - PHP_LSP_BATCH_SIZE: Batch size for indexing (default: 100)
//   - PHP_LSP_MAX_FILE_SIZE: Max file size to index in bytes (default: unlimited)
//   - PHP_LSP_SKIP_PATH_SUBSTRINGS: Comma-separated paths to skip
//   - PHP_LSP_PROFILE: Enable profiling (default: false)
//   - PHP_LSP_INDEX_LOG: Enable per-file index logging (default: false)
//
// Example usage:
//
//	cfg, err := config.New(rootPath, initOptions)
//	if err != nil {
//	    return err
//	}
//	server := server.New(cfg)
package config

import (
	"crypto/sha1" //nolint:gosec // sha1 used for path hashing not security
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	ServerName    string
	ServerVersion string

	RootPath       string
	WorkspaceRoots []string
	DBPath         string
	MultiRootMode  string

	IndexerWorkers     int
	IndexerBatchSize   int
	IndexerMaxFileSize int64
	IndexerSkipPaths   []string
	// StubPaths are read-only roots indexed with stub origin (stdlib,
	// extensions, installed packages). Empty disables external types.
	StubPaths []string

	LogLevel  string
	LogFormat string

	EnableProfiling    bool
	EnableIndexLogging bool
}

// New creates a new Config instance with the given root path and initialization options.
// It parses environment variables and applies defaults for any missing configuration.
//
// The rootPath parameter specifies the workspace root directory.
// The initOptions map can contain LSP initialization options, including:
//   - "dbPath": Custom path for the SQLite database
//
// Returns an error if the configuration is invalid or required values are missing.
func New(rootPath string, initOptions map[string]any) (*Config, error) {
	workspaceRoots := []string{rootPath}
	multiRootMode := "perFolder"

	if initOptions != nil {
		if roots, ok := initOptions["workspaceRoots"].([]interface{}); ok {
			workspaceRoots = make([]string, 0, len(roots))
			for _, r := range roots {
				if s, ok := r.(string); ok && s != "" {
					workspaceRoots = append(workspaceRoots, s)
				}
			}
			if len(workspaceRoots) == 0 {
				workspaceRoots = []string{rootPath}
			}
		}

		if mode, ok := initOptions["multiRootMode"].(string); ok && mode != "" {
			multiRootMode = mode
		}
	}

	cfg := &Config{
		ServerName:     "php-etymon",
		ServerVersion:  "1.0.0",
		RootPath:       rootPath,
		WorkspaceRoots: workspaceRoots,
		MultiRootMode:  multiRootMode,

		IndexerWorkers:     parseWorkers(),
		IndexerBatchSize:   parseBatchSize(),
		IndexerMaxFileSize: parseMaxFileSize(),
		IndexerSkipPaths:   parseSkipPaths(),
		StubPaths:          parseStubPaths(rootPath, initOptions),

		LogLevel:  parseLogLevel(),
		LogFormat: parseLogFormat(),

		EnableProfiling:    parseProfileEnabled(),
		EnableIndexLogging: parseIndexLogEnabled(),
	}

	dbPath := ""
	if initOptions != nil {
		if v, ok := initOptions["dbPath"].(string); ok {
			dbPath = v
		}
	}

	if dbPath == "" {
		dbPath = getDefaultDBPath(rootPath)
	}
	cfg.DBPath = dbPath

	return cfg, nil
}

func getDefaultDBPath(rootPath string) string {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}

	h := sha1.Sum([]byte(rootPath)) //nolint:gosec // sha1 used for path hashing not security
	projectID := hex.EncodeToString(h[:])
	return filepath.Join(cacheDir, "php-etymon", projectID, "php-etymon.db")
}

func parseWorkers() int {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_WORKERS"))
	if v == "" {
		return 4
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 4
	}
	return n
}

func parseBatchSize() int {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_BATCH_SIZE"))
	if v == "" {
		return 100
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 100
	}
	return n
}

// parseStubPaths reads stubPaths initialization options first, then
// PHP_LSP_STUB_PATHS. Relative entries resolve against rootPath.
func parseStubPaths(rootPath string, initOptions map[string]any) []string {
	var raw []string
	fromInit := false
	if initOptions != nil {
		switch value := initOptions["stubPaths"].(type) {
		case []interface{}:
			fromInit = true
			for _, item := range value {
				if str, ok := item.(string); ok {
					raw = append(raw, str)
				}
			}
		case []string:
			fromInit = true
			raw = append(raw, value...)
		}
	}
	if !fromInit {
		for _, item := range strings.Split(os.Getenv("PHP_LSP_STUB_PATHS"), ",") {
			raw = append(raw, item)
		}
	}

	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if !filepath.IsAbs(item) {
			item = filepath.Join(rootPath, item)
		}
		item = filepath.Clean(item)
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func parseMaxFileSize() int64 {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_MAX_FILE_SIZE"))
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func parseSkipPaths() []string {
	v := strings.TrimSpace(os.Getenv("PHP_LSP_SKIP_PATH_SUBSTRINGS"))
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseLogLevel() string {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_LOG_LEVEL")))
	if v == "" {
		return "info"
	}
	return v
}

func parseLogFormat() string {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_LOG_FORMAT")))
	if v == "json" {
		return "json"
	}
	return "text"
}

func parseProfileEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_PROFILE")))
	return v == "1" || v == "true" || v == "yes"
}

func parseIndexLogEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PHP_LSP_INDEX_LOG")))
	return v == "1" || v == "true" || v == "yes"
}
