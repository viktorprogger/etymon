package server

import (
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

	removedFile := changedOwnerClasses(oldSyms, nil)
	if len(removedFile) != 1 || removedFile[0] != "App\\Foo" {
		t.Fatalf("deleted file must invalidate every owner: %v", removedFile)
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

func TestSymbolSignatureIncludesTemplateFields(t *testing.T) {
	base := store.SymbolInfo{Kind: "method", ReturnType: "T", ParamTypes: "$x=T"}
	changed := base
	changed.ParamTypes = "$x=U"
	if symbolSignature(base) == symbolSignature(changed) {
		t.Fatal("symbolSignature must change when parameter types change")
	}
	changed = base
	changed.TemplateParams = "T"
	if symbolSignature(base) == symbolSignature(changed) {
		t.Fatal("symbolSignature must change when template params change")
	}
	changed = base
	changed.TemplateArgs = "App\\Collection<T>"
	if symbolSignature(base) == symbolSignature(changed) {
		t.Fatal("symbolSignature must change when template args change")
	}
}
