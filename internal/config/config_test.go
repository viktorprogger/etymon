package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNew(t *testing.T) {
	tests := []struct {
		name        string
		rootPath    string
		initOptions map[string]any
		envVars     map[string]string
		wantErr     bool
		validate    func(*testing.T, *Config)
	}{
		{
			name:        "default configuration",
			rootPath:    "/test/project",
			initOptions: nil,
			envVars:     nil,
			wantErr:     false,
			validate: func(t *testing.T, cfg *Config) {
				if cfg.ServerName != "php-etymon" {
					t.Errorf("ServerName = %v, want php-etymon", cfg.ServerName)
				}
				if cfg.ServerVersion != "0.3.1" {
					t.Errorf("ServerVersion = %v, want 0.3.1", cfg.ServerVersion)
				}
				if cfg.RootPath != "/test/project" {
					t.Errorf("RootPath = %v, want /test/project", cfg.RootPath)
				}
				if cfg.IndexerWorkers != 4 {
					t.Errorf("IndexerWorkers = %v, want 4", cfg.IndexerWorkers)
				}
				if cfg.IndexerBatchSize != 100 {
					t.Errorf("IndexerBatchSize = %v, want 100", cfg.IndexerBatchSize)
				}
				if cfg.LogLevel != "info" {
					t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
				}
				if cfg.LogFormat != "text" {
					t.Errorf("LogFormat = %v, want text", cfg.LogFormat)
				}
			},
		},
		{
			name:     "custom dbPath in initOptions",
			rootPath: "/test/project",
			initOptions: map[string]any{
				"dbPath": filepath.Join(os.TempDir(), "test-db.sqlite"),
			},
			wantErr: false,
			validate: func(t *testing.T, cfg *Config) {
				expected := filepath.Join(os.TempDir(), "test-db.sqlite")
				if cfg.DBPath != expected {
					t.Errorf("DBPath = %v, want %v", cfg.DBPath, expected)
				}
			},
		},
		{
			name:     "environment variables override defaults",
			rootPath: "/test/project",
			envVars: map[string]string{
				"PHP_LSP_WORKERS":    "8",
				"PHP_LSP_BATCH_SIZE": "200",
				"PHP_LSP_LOG_LEVEL":  "debug",
				"PHP_LSP_LOG_FORMAT": "json",
				"PHP_LSP_PROFILE":    "true",
			},
			wantErr: false,
			validate: func(t *testing.T, cfg *Config) {
				if cfg.IndexerWorkers != 8 {
					t.Errorf("IndexerWorkers = %v, want 8", cfg.IndexerWorkers)
				}
				if cfg.IndexerBatchSize != 200 {
					t.Errorf("IndexerBatchSize = %v, want 200", cfg.IndexerBatchSize)
				}
				if cfg.LogLevel != "debug" {
					t.Errorf("LogLevel = %v, want debug", cfg.LogLevel)
				}
				if cfg.LogFormat != "json" {
					t.Errorf("LogFormat = %v, want json", cfg.LogFormat)
				}
				if !cfg.EnableProfiling {
					t.Error("EnableProfiling = false, want true")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.envVars {
				os.Setenv(k, v)
				defer os.Unsetenv(k)
			}

			cfg, err := New(tt.rootPath, tt.initOptions)
			if (err != nil) != tt.wantErr {
				t.Errorf("New() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if err == nil && tt.validate != nil {
				tt.validate(t, cfg)
			}
		})
	}
}

func TestParseWorkers(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected int
	}{
		{"default", "", 4},
		{"valid value", "8", 8},
		{"invalid negative", "-1", 4},
		{"invalid zero", "0", 4},
		{"invalid string", "abc", 4},
		{"with whitespace", "  6  ", 6},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_WORKERS", tt.envValue)
			defer os.Unsetenv("PHP_LSP_WORKERS")

			got := parseWorkers()
			if got != tt.expected {
				t.Errorf("parseWorkers() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseBatchSize(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected int
	}{
		{"default", "", 100},
		{"valid value", "200", 200},
		{"invalid negative", "-1", 100},
		{"invalid zero", "0", 100},
		{"invalid string", "xyz", 100},
		{"with whitespace", "  150  ", 150},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_BATCH_SIZE", tt.envValue)
			defer os.Unsetenv("PHP_LSP_BATCH_SIZE")

			got := parseBatchSize()
			if got != tt.expected {
				t.Errorf("parseBatchSize() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseMaxFileSize(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected int64
	}{
		{"default unlimited", "", 0},
		{"valid value", "1048576", 1048576},
		{"invalid negative", "-1", 0},
		{"invalid string", "abc", 0},
		{"with whitespace", "  2048  ", 2048},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_MAX_FILE_SIZE", tt.envValue)
			defer os.Unsetenv("PHP_LSP_MAX_FILE_SIZE")

			got := parseMaxFileSize()
			if got != tt.expected {
				t.Errorf("parseMaxFileSize() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseSkipPaths(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected []string
	}{
		{"empty", "", nil},
		{"single path", "vendor", []string{"vendor"}},
		{"multiple paths", "vendor,node_modules,cache", []string{"vendor", "node_modules", "cache"}},
		{"with whitespace", " vendor , node_modules ", []string{"vendor", "node_modules"}},
		{"with empty entries", "vendor,,node_modules", []string{"vendor", "node_modules"}},
		{"uppercase converted", "VENDOR,Node_Modules", []string{"vendor", "node_modules"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_SKIP_PATH_SUBSTRINGS", tt.envValue)
			defer os.Unsetenv("PHP_LSP_SKIP_PATH_SUBSTRINGS")

			got := parseSkipPaths()
			if len(got) != len(tt.expected) {
				t.Errorf("parseSkipPaths() length = %v, want %v", len(got), len(tt.expected))
				return
			}
			for i, v := range got {
				if v != tt.expected[i] {
					t.Errorf("parseSkipPaths()[%d] = %v, want %v", i, v, tt.expected[i])
				}
			}
		})
	}
}

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected string
	}{
		{"default", "", "info"},
		{"debug", "debug", "debug"},
		{"info", "info", "info"},
		{"warn", "warn", "warn"},
		{"error", "error", "error"},
		{"uppercase", "DEBUG", "debug"},
		{"with whitespace", "  warn  ", "warn"},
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

func TestParseLogFormat(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected string
	}{
		{"default text", "", "text"},
		{"json", "json", "json"},
		{"text", "text", "text"},
		{"uppercase json", "JSON", "json"},
		{"invalid defaults to text", "xml", "text"},
		{"with whitespace", "  json  ", "json"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_LOG_FORMAT", tt.envValue)
			defer os.Unsetenv("PHP_LSP_LOG_FORMAT")

			got := parseLogFormat()
			if got != tt.expected {
				t.Errorf("parseLogFormat() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseProfileEnabled(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected bool
	}{
		{"default false", "", false},
		{"true", "true", true},
		{"1", "1", true},
		{"yes", "yes", true},
		{"uppercase TRUE", "TRUE", true},
		{"false", "false", false},
		{"0", "0", false},
		{"no", "no", false},
		{"invalid", "invalid", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_PROFILE", tt.envValue)
			defer os.Unsetenv("PHP_LSP_PROFILE")

			got := parseProfileEnabled()
			if got != tt.expected {
				t.Errorf("parseProfileEnabled() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestParseIndexLogEnabled(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected bool
	}{
		{"default false", "", false},
		{"true", "true", true},
		{"1", "1", true},
		{"yes", "yes", true},
		{"uppercase YES", "YES", true},
		{"false", "false", false},
		{"0", "0", false},
		{"no", "no", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("PHP_LSP_INDEX_LOG", tt.envValue)
			defer os.Unsetenv("PHP_LSP_INDEX_LOG")

			got := parseIndexLogEnabled()
			if got != tt.expected {
				t.Errorf("parseIndexLogEnabled() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestGenerateDBPath(t *testing.T) {
	tests := []struct {
		name     string
		rootPath string
	}{
		{"simple path", "/home/user/project"},
		{"path with spaces", "/home/user/my project"},
		{"complex path", "/var/www/html/app"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			path := getDefaultDBPath(root)
			if path == "" {
				t.Error("getDefaultDBPath() returned empty path")
			}
			if !filepath.IsAbs(path) {
				t.Errorf("getDefaultDBPath() = %v, want absolute path", path)
			}
			if filepath.Ext(path) != ".db" {
				t.Errorf("getDefaultDBPath() = %v, want .db extension", path)
			}
		})
	}
}

func TestGenerateDBPathConsistency(t *testing.T) {
	root := t.TempDir()

	path1 := getDefaultDBPath(root)
	path2 := getDefaultDBPath(root)

	if path1 != path2 {
		t.Errorf("getDefaultDBPath() not consistent: %v != %v", path1, path2)
		t.Errorf("generateDBPath() not consistent: %v != %v", path1, path2)
	}
}

func TestStubPaths(t *testing.T) {
	root := filepath.FromSlash("/root")
	pathA := filepath.FromSlash("/a")
	pathB := filepath.FromSlash("/b")
	pathInit := filepath.FromSlash("/init")

	t.Run("env only", func(t *testing.T) {
		t.Setenv("PHP_LSP_STUB_PATHS", pathA+", "+pathB+",,"+pathA)
		cfg, err := New(root, nil)
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		if len(cfg.StubPaths) != 2 || cfg.StubPaths[0] != pathA || cfg.StubPaths[1] != pathB {
			t.Fatalf("StubPaths = %v", cfg.StubPaths)
		}
	})

	t.Run("relative resolves against root", func(t *testing.T) {
		t.Setenv("PHP_LSP_STUB_PATHS", "stubs")
		cfg, err := New(root, nil)
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		if len(cfg.StubPaths) != 1 || cfg.StubPaths[0] != filepath.Join(root, "stubs") {
			t.Fatalf("StubPaths = %v", cfg.StubPaths)
		}
	})

	t.Run("init option overrides env", func(t *testing.T) {
		t.Setenv("PHP_LSP_STUB_PATHS", filepath.FromSlash("/env"))
		cfg, err := New(root, map[string]any{"stubPaths": []interface{}{pathInit, pathInit}})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		if len(cfg.StubPaths) != 1 || cfg.StubPaths[0] != pathInit {
			t.Fatalf("StubPaths = %v", cfg.StubPaths)
		}
	})

	t.Run("empty disables", func(t *testing.T) {
		t.Setenv("PHP_LSP_STUB_PATHS", "")
		cfg, err := New(root, nil)
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		if len(cfg.StubPaths) != 0 {
			t.Fatalf("StubPaths = %v, want empty", cfg.StubPaths)
		}
	})
}
