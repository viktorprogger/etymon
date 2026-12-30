//go:build windows

package util

import "testing"

func TestWindowsDrivePathURIConversion(t *testing.T) {
	path := `C:\Program Files\project#1\query?100%.php`
	wantURI := "file:///C:/Program%20Files/project%231/query%3F100%25.php"

	if got := PathToURI(path); got != wantURI {
		t.Errorf("PathToURI(%q) = %q, want %q", path, got, wantURI)
	}
	if got, err := URIToPath(wantURI); err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v", wantURI, err)
	} else if got != path {
		t.Errorf("URIToPath(%q) = %q, want %q", wantURI, got, path)
	}
}

func TestWindowsUNCPathURIConversion(t *testing.T) {
	path := `\\server\share\project files\file#1.php`
	wantURI := "file://server/share/project%20files/file%231.php"

	if got := PathToURI(path); got != wantURI {
		t.Errorf("PathToURI(%q) = %q, want %q", path, got, wantURI)
	}
	if got, err := URIToPath(wantURI); err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v", wantURI, err)
	} else if got != path {
		t.Errorf("URIToPath(%q) = %q, want %q", wantURI, got, path)
	}
}

func TestWindowsLocalhostFileURIUsesNativeSeparators(t *testing.T) {
	uri := "file://localhost/C:/Program%20Files/project/file.php"
	want := `C:\Program Files\project\file.php`

	if got, err := URIToPath(uri); err != nil {
		t.Fatalf("URIToPath(%q) returned error: %v", uri, err)
	} else if got != want {
		t.Errorf("URIToPath(%q) = %q, want %q", uri, got, want)
	}
}
