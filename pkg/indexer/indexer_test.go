package indexer

import "testing"

func TestParseMaxFileSizeBytes(t *testing.T) {
	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "")
	if got := parseMaxFileSizeBytes(); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}

	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "300000")
	if got := parseMaxFileSizeBytes(); got != 300000 {
		t.Fatalf("expected 300000, got %d", got)
	}

	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "-1")
	if got := parseMaxFileSizeBytes(); got != 0 {
		t.Fatalf("expected 0 for negative, got %d", got)
	}

	t.Setenv("PHP_LSP_MAX_FILE_SIZE", "not-a-number")
	if got := parseMaxFileSizeBytes(); got != 0 {
		t.Fatalf("expected 0 for invalid, got %d", got)
	}
}

func TestParseSkipPathSubstrings(t *testing.T) {
	t.Setenv("PHP_LSP_SKIP_PATH_SUBSTRINGS", "")
	if got := parseSkipPathSubstrings(); got != nil {
		t.Fatalf("expected nil, got %#v", got)
	}

	t.Setenv("PHP_LSP_SKIP_PATH_SUBSTRINGS", " tcpdf/fonts ,  custom_data , ")
	got := parseSkipPathSubstrings()
	if len(got) != 2 {
		t.Fatalf("expected 2 entries, got %#v", got)
	}
	if got[0] != "tcpdf/fonts" || got[1] != "custom_data" {
		t.Fatalf("unexpected parsed values: %#v", got)
	}
}

func TestShouldIgnoreFilePath(t *testing.T) {
	t.Setenv("PHP_LSP_SKIP_PATH_SUBSTRINGS", "tcpdf/fonts,custom_data")
	if !shouldIgnoreFilePath("/a/b/TCPDF/FONTS/cid0cs.php") {
		t.Fatalf("expected path to be ignored")
	}
	if !shouldIgnoreFilePath("/x/custom_data/dev/file.php") {
		t.Fatalf("expected path to be ignored")
	}
	if shouldIgnoreFilePath("/x/app/src/Controller.php") {
		t.Fatalf("expected path to not be ignored")
	}
}
