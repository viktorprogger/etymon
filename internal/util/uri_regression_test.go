package util

import (
	"runtime"
	"testing"
)

func TestURIToPathRequiresFileAuthority(t *testing.T) {
	for _, uri := range []string{"file:", "file:relative"} {
		t.Run(uri, func(t *testing.T) {
			if got, err := URIToPath(uri); err == nil {
				t.Errorf("URIToPath(%q) = %q, want an error", uri, got)
			}
		})
	}

	if got, err := URIToPath("file://"); err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v; file:// boundary must remain accepted", "file://", err)
	} else if got != "" {
		t.Errorf("URIToPath(%q) = %q, want empty path", "file://", got)
	}
}

func TestPathToURIReservedCharactersRoundTrip(t *testing.T) {
	path := "/tmp/my file#name?100%.php"
	wantURI := "file:///tmp/my%20file%23name%3F100%25.php"

	if got := PathToURI(path); got != wantURI {
		t.Errorf("PathToURI(%q) = %q, want %q", path, got, wantURI)
	}
	if got, err := URIToPath(wantURI); err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v", wantURI, err)
	} else if got != path {
		t.Errorf("URIToPath(%q) = %q, want %q", wantURI, got, path)
	}
}

func TestFileURIHostPreserved(t *testing.T) {
	uri := "file://server/share/project/file.php"
	want := "//server/share/project/file.php"
	if runtime.GOOS == "windows" {
		want = `\\server\share\project\file.php`
	}

	got, err := URIToPath(uri)
	if err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v", uri, err)
	}
	if got != want {
		t.Errorf("URIToPath(%q) = %q, want %q", uri, got, want)
	}
}

func TestFileURILocalhostRemainsLocal(t *testing.T) {
	uri := "file://localhost/tmp/project/file.php"
	want := "/tmp/project/file.php"
	if runtime.GOOS == "windows" {
		want = `\tmp\project\file.php`
	}

	got, err := URIToPath(uri)
	if err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v", uri, err)
	}
	if got != want {
		t.Errorf("URIToPath(%q) = %q, want %q", uri, got, want)
	}
}
