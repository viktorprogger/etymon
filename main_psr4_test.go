package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParsePSR4Mappings_IncludesAutoloadAndAutoloadDev(t *testing.T) {
	tmp := t.TempDir()
	composer := `{
		"autoload": {"psr-4": {"App\\": "src/"}},
		"autoload-dev": {"psr-4": {"App\\Tests\\": "tests/"}}
	}`
	if err := os.WriteFile(filepath.Join(tmp, "composer.json"), []byte(composer), 0o644); err != nil {
		t.Fatalf("write composer.json: %v", err)
	}

	mappings, err := parsePSR4Mappings(tmp)
	if err != nil {
		t.Fatalf("parsePSR4Mappings: %v", err)
	}
	if len(mappings) != 2 {
		t.Fatalf("expected 2 mappings, got %d", len(mappings))
	}
	if mappings[0].Prefix != "App\\Tests\\" {
		t.Fatalf("expected longest prefix first, got %q", mappings[0].Prefix)
	}
}

func TestParsePSR4Mappings_DoesNotOverrideAutoloadWithAutoloadDevSamePrefix(t *testing.T) {
	tmp := t.TempDir()
	composer := `{
		"autoload": {"psr-4": {"App\\": "src/"}},
		"autoload-dev": {"psr-4": {"App\\": "tests-support/"}}
	}`
	if err := os.WriteFile(filepath.Join(tmp, "composer.json"), []byte(composer), 0o644); err != nil {
		t.Fatalf("write composer.json: %v", err)
	}

	mappings, err := parsePSR4Mappings(tmp)
	if err != nil {
		t.Fatalf("parsePSR4Mappings: %v", err)
	}
	if len(mappings) != 1 {
		t.Fatalf("expected 1 mapping, got %d", len(mappings))
	}
	if len(mappings[0].Dirs) != 1 || mappings[0].Dirs[0] != "src" {
		t.Fatalf("expected autoload dir to win, got %+v", mappings[0].Dirs)
	}
}

func TestPSR4ExpectedPath_ResolvesUsingMostSpecificPrefix(t *testing.T) {
	tmp := t.TempDir()
	composer := `{
		"autoload": {"psr-4": {"App\\": "src/", "App\\Domain\\": "domain/"}}
	}`
	if err := os.WriteFile(filepath.Join(tmp, "composer.json"), []byte(composer), 0o644); err != nil {
		t.Fatalf("write composer.json: %v", err)
	}

	mappings, err := parsePSR4Mappings(tmp)
	if err != nil {
		t.Fatalf("parsePSR4Mappings: %v", err)
	}

	p, ok := psr4ExpectedPath(tmp, mappings, "App\\Domain\\Foo")
	if !ok {
		t.Fatalf("expected ok")
	}
	expected := filepath.Join(tmp, "domain", "Foo.php")
	if filepath.Clean(p) != filepath.Clean(expected) {
		t.Fatalf("expected %q, got %q", expected, p)
	}
}

func TestPSR4ExpectedPath_NoMatchingPrefix(t *testing.T) {
	tmp := t.TempDir()
	composer := `{"autoload": {"psr-4": {"App\\": "src/"}}}`
	if err := os.WriteFile(filepath.Join(tmp, "composer.json"), []byte(composer), 0o644); err != nil {
		t.Fatalf("write composer.json: %v", err)
	}

	mappings, err := parsePSR4Mappings(tmp)
	if err != nil {
		t.Fatalf("parsePSR4Mappings: %v", err)
	}

	if _, ok := psr4ExpectedPath(tmp, mappings, "Other\\Foo"); ok {
		t.Fatalf("expected !ok")
	}
}
