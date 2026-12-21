package server

import (
	"errors"
	"testing"
	"time"

	"github.com/viktorprogger/php-etymon/internal/store"
)

func TestSymbolOwner(t *testing.T) {
	cases := []struct {
		sym  store.SymbolInfo
		want string
	}{
		{store.SymbolInfo{Name: "App\\Foo", Kind: "class", ParentName: "App\\Base"}, "App\\Foo"},
		{store.SymbolInfo{Name: "App\\Foo::bar", Kind: "method", ParentName: "App\\Foo"}, "App\\Foo"},
		{store.SymbolInfo{Name: "App\\Foo::$prop", Kind: "property", ParentName: "App\\Foo"}, "App\\Foo"},
		{store.SymbolInfo{Name: "App\\fn", Kind: "function"}, "App\\fn"},
		{store.SymbolInfo{Name: "App\\Iface", Kind: "interface"}, "App\\Iface"},
		{store.SymbolInfo{Name: "bare", Kind: "usage"}, ""},
	}
	for _, tc := range cases {
		if got := symbolOwner(tc.sym); got != tc.want {
			t.Errorf("symbolOwner(%+v) = %q, want %q", tc.sym, got, tc.want)
		}
	}
}

func TestChangedOwnerClasses(t *testing.T) {
	method := func(name, returnType, declaredType string) store.SymbolInfo {
		return store.SymbolInfo{Name: name, Kind: "method", ParentName: "App\\Foo", ReturnType: returnType, DeclaredType: declaredType}
	}
	class := func(name, parent string) store.SymbolInfo {
		return store.SymbolInfo{Name: name, Kind: "class", ParentName: parent}
	}

	oldSyms := []store.SymbolInfo{
		class("App\\Foo", "App\\Base"),
		method("App\\Foo::kept", "int", ""),
		method("App\\Foo::changed", "int", ""),
		method("App\\Foo::removed", "string", ""),
	}
	newSyms := []store.SymbolInfo{
		class("App\\Foo", "App\\Base"),
		method("App\\Foo::kept", "int", ""),
		method("App\\Foo::changed", "string", ""),
		method("App\\Foo::added", "bool", ""),
	}

	got := changedOwnerClasses(oldSyms, newSyms)
	if len(got) != 1 || got[0] != "App\\Foo" {
		t.Fatalf("changedOwnerClasses = %v, want [App\\Foo]", got)
	}

	bodyOnly := changedOwnerClasses(newSyms, append([]store.SymbolInfo(nil), newSyms...))
	if len(bodyOnly) != 0 {
		t.Fatalf("unchanged signatures must not invalidate: %v", bodyOnly)
	}

	templateChanged := append([]store.SymbolInfo(nil), newSyms...)
	templateChanged[1].TemplateParams = "T"
	if got := changedOwnerClasses(newSyms, templateChanged); len(got) != 1 || got[0] != "App\\Foo" {
		t.Fatalf("template param change must invalidate the owner: %v", got)
	}

	removedFile := changedOwnerClasses(oldSyms, nil)
	if len(removedFile) != 1 || removedFile[0] != "App\\Foo" {
		t.Fatalf("deleted file must invalidate every owner: %v", removedFile)
	}
}

// failingInvalidationReader fails one read method while the others succeed.
type failingInvalidationReader struct {
	symbolsErr     error
	fingerprintErr error
	dependentsErr  error
	symbols        []store.SymbolInfo
}

func (f *failingInvalidationReader) FindSymbolsByFile(string) ([]store.SymbolInfo, error) {
	if f.symbolsErr != nil {
		return nil, f.symbolsErr
	}
	return f.symbols, nil
}

func (f *failingInvalidationReader) FileRelationFingerprint(string) (string, error) {
	if f.fingerprintErr != nil {
		return "", f.fingerprintErr
	}
	return "fingerprint", nil
}

func (f *failingInvalidationReader) FilesDependingOnAny([]string) ([]string, error) {
	if f.dependentsErr != nil {
		return nil, f.dependentsErr
	}
	return nil, nil
}

func TestInvalidatorAbortsOnReadError(t *testing.T) {
	boom := errors.New("storage unavailable")
	owner := []store.SymbolInfo{{Name: "App\\Foo", Kind: "class"}}

	cases := []struct {
		name   string
		reader *failingInvalidationReader
	}{
		{"old symbols", &failingInvalidationReader{symbolsErr: boom}},
		{"old relation fingerprint", &failingInvalidationReader{fingerprintErr: boom, symbols: owner}},
		{"dependents before reindex", &failingInvalidationReader{dependentsErr: boom, symbols: owner}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			queue := newReindexQueue()
			inv := newInvalidator(&Server{reindexQueue: queue})
			inv.enabled = true
			inv.readerFor = func(string) invalidationReader { return tc.reader }

			reconciled := false
			inv.reconcile = func(string) { reconciled = true }
			inv.generation["/a.php"] = 1

			inv.run("/a.php")

			if reconciled {
				t.Fatal("a failed read must abort before reconciliation")
			}
			queue.mu.Lock()
			inflight := len(queue.inflight)
			queue.mu.Unlock()
			if inflight != 0 {
				t.Fatalf("a failed read must schedule nothing, got %d queued paths", inflight)
			}
		})
	}
}

func TestInvalidatorPrioritized(t *testing.T) {
	inv := newInvalidator(&Server{reindexQueue: newReindexQueue()})
	inv.Prioritize("/b.php", "/c.php")

	got := inv.Prioritized([]string{"/a.php", "/b.php", "/c.php", "/d.php"})
	want := []string{"/b.php", "/c.php", "/a.php", "/d.php"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Prioritized = %v, want %v", got, want)
		}
	}
}

func TestReindexQueueWaitFor(t *testing.T) {
	q := newReindexQueue()

	started := make(chan struct{})
	release := make(chan struct{})
	q.Submit("/a.php", func() {
		close(started)
		<-release
	})
	<-started

	idle := make(chan struct{})
	go func() {
		q.WaitFor([]string{"/b.php"})
		close(idle)
	}()
	select {
	case <-idle:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitFor on an idle path blocked")
	}

	waited := make(chan struct{})
	go func() {
		q.WaitFor([]string{"/a.php"})
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("WaitFor returned before the path finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitFor did not wake on completion")
	}
	q.Wait()
}
