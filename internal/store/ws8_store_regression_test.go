package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mattn/go-sqlite3"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// TestStore1UnqualifiedTraitAliasResolves pins the unqualified trait adaptation
// form `use T { foo as bar; }`: the extractor stores an empty TraitName for the
// alias row, and member resolution must still follow the alias to the used
// trait's declaration instead of treating the alias target as an empty trait.
func TestStore1UnqualifiedTraitAliasResolves(t *testing.T) {
	storage := newNavigationStorage(t)

	symbols := []analysis.Symbol{
		testSymbol("App\\C", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\T", analysis.SymbolKindTrait, "", 1),
		{Name: "App\\C", Kind: analysis.SymbolKindTraitUse, ParentName: "App\\T", FilePath: "/test.php"},
		{
			Name:       "App\\T::foo",
			Kind:       analysis.SymbolKindMethod,
			ParentName: "App\\T",
			FilePath:   "/test.php",
			ReturnType: analysis.ParseCanonicalType("string"),
		},
		traitAliasSymbol("App\\C", "", "foo", "bar", "", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	typ, ok, err := storage.MethodReturnType("App\\C", "bar")
	if err != nil {
		t.Fatalf("MethodReturnType failed: %v", err)
	}
	if !ok || typ != "string" {
		t.Fatalf("alias MethodReturnType(App\\C, bar) = (%q, %v), want (string, true)", typ, ok)
	}

	has, err := storage.HasMethod("App\\C", "bar")
	if err != nil || !has {
		t.Fatalf("HasMethod(App\\C, bar) = (%v, %v), want (true, nil)", has, err)
	}
	hasUpper, err := storage.HasMethod("App\\C", "BAR")
	if err != nil || !hasUpper {
		t.Fatalf("HasMethod(App\\C, BAR) = (%v, %v), want (true, nil) case-insensitively", hasUpper, err)
	}

	def, err := storage.FindMemberDefinition("App\\C", "bar")
	if err != nil {
		t.Fatalf("FindMemberDefinition failed: %v", err)
	}
	if def == nil || def.Name != "App\\T::foo" || def.ParentName != "App\\T" {
		t.Fatalf("FindMemberDefinition(App\\C, bar) = %+v, want App\\T::foo owned by App\\T", def)
	}

	lookup := NewLookup(storage)
	owner, declared, found := lookup.MethodOwner("App\\C", "bar")
	if !found || owner != "App\\T" || declared != "foo" {
		t.Fatalf("MethodOwner(App\\C, bar) = (%q, %q, %v), want (App\\T, foo, true)", owner, declared, found)
	}
}

// TestStore3InterfaceImplementationDescendantCascade pins that
// FilesDependingOnAny traverses implementations as well as inheritance/traits:
// changing an interface must reach files that depend on its implementor.
func TestStore3FilesDependingOnAnyIncludesImplementations(t *testing.T) {
	storage := newNavigationStorage(t)

	iface := testSymbol("App\\I", analysis.SymbolKindInterface, "", 0)
	iface.FilePath = "/iface.php"
	impl := testSymbol("App\\Impl", analysis.SymbolKindClass, "", 1)
	impl.FilePath = "/impl.php"
	impl.Interfaces = []string{"App\\I"}

	// /impl.php depends on the interface it implements (Pass 1 records type
	// references as file deps); /consumer.php only ever mentions the implementor,
	// so it is reachable solely through the implementation edge.
	if err := storage.ReindexFiles([]FileSymbols{
		{FilePath: "/iface.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{iface}},
		{FilePath: "/impl.php", MtimeNs: 1, Size: 1, Symbols: []analysis.Symbol{impl}, Deps: []string{"App\\I"}},
		{FilePath: "/consumer.php", MtimeNs: 1, Size: 1, Deps: []string{"App\\Impl"}},
	}); err != nil {
		t.Fatalf("ReindexFiles failed: %v", err)
	}

	got, err := storage.FilesDependingOnAny([]string{"App\\I"})
	if err != nil {
		t.Fatalf("FilesDependingOnAny failed: %v", err)
	}
	want := []string{"/consumer.php", "/impl.php"}
	if len(got) != len(want) {
		t.Fatalf("FilesDependingOnAny(App\\I) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("FilesDependingOnAny(App\\I) = %v, want %v", got, want)
		}
	}
}

// TestFind1CaseSemantics pins PHP case-insensitivity for class-like, method,
// and function names against FindDefinition/FindSymbolByName while keeping the
// final property segment case-sensitive.
func TestFind1CaseSemantics(t *testing.T) {
	storage := newNavigationStorage(t)

	symbols := []analysis.Symbol{
		testSymbol("App\\Foo", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Foo::doWork", analysis.SymbolKindMethod, "App\\Foo", 1),
		testSymbol("App\\Foo::$value", analysis.SymbolKindProperty, "App\\Foo", 2),
		testSymbol("App\\helper", analysis.SymbolKindFunction, "", 3),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	for _, name := range []string{"App\\Foo", "app\\foo", "APP\\FOO", "\\app\\FOO"} {
		t.Run("FindDefinition/"+name, func(t *testing.T) {
			def, err := storage.FindDefinition(name)
			if err != nil {
				t.Fatalf("FindDefinition(%q) failed: %v", name, err)
			}
			if def == nil || def.Name != "App\\Foo" {
				t.Fatalf("FindDefinition(%q) = %+v, want App\\Foo", name, def)
			}
		})
	}

	for _, tc := range []struct {
		query string
		want  string
	}{
		{"app\\foo", "App\\Foo"},
		{"app\\foo::dowork", "App\\Foo::doWork"},
		{"APP\\FOO::DOWORK", "App\\Foo::doWork"},
		{"APP\\HELPER", "App\\helper"},
		{"app\\foo::$value", "App\\Foo::$value"},
		{"App\\Foo::$value", "App\\Foo::$value"},
	} {
		t.Run("FindSymbolByName/"+tc.query, func(t *testing.T) {
			sym, err := storage.FindSymbolByName(tc.query)
			if err != nil {
				t.Fatalf("FindSymbolByName(%q) failed: %v", tc.query, err)
			}
			if sym == nil || sym.Name != tc.want {
				t.Fatalf("FindSymbolByName(%q) = %+v, want %s", tc.query, sym, tc.want)
			}
		})
	}

	// Properties remain case-sensitive: the class segment may vary, the property
	// segment may not.
	if sym, err := storage.FindSymbolByName("App\\Foo::$VALUE"); err == nil {
		t.Fatalf("FindSymbolByName with wrong property case resolved: %+v", sym)
	}
}

// ws8QueryRecorder collects the SQL statements sent through a wrapped
// database/sql driver connection. Recording at the driver boundary keeps the
// capture independent of sqlite build tags and observes exactly the SQL the
// storage layer executes.
type ws8QueryRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (r *ws8QueryRecorder) record(query string) {
	if strings.TrimSpace(query) == "" {
		return
	}
	r.mu.Lock()
	r.queries = append(r.queries, query)
	r.mu.Unlock()
}

func (r *ws8QueryRecorder) reset() {
	r.mu.Lock()
	r.queries = nil
	r.mu.Unlock()
}

func (r *ws8QueryRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.queries...)
}

// ws8RecordingDriver wraps the real sqlite3 driver and records every statement
// prepared or executed on its connections.
type ws8RecordingDriver struct {
	inner    driver.Driver
	recorder *ws8QueryRecorder
}

func (d *ws8RecordingDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return &ws8RecordingConn{Conn: conn, recorder: d.recorder}, nil
}

type ws8RecordingConnector struct {
	driver   driver.Driver
	dsn      string
	recorder *ws8QueryRecorder
}

func (c *ws8RecordingConnector) Connect(context.Context) (driver.Conn, error) {
	return c.driver.Open(c.dsn)
}

func (c *ws8RecordingConnector) Driver() driver.Driver { return c.driver }

type ws8RecordingConn struct {
	driver.Conn
	recorder *ws8QueryRecorder
}

func (c *ws8RecordingConn) Prepare(query string) (driver.Stmt, error) {
	c.recorder.record(query)
	return c.Conn.Prepare(query)
}

func (c *ws8RecordingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.recorder.record(query)
	execer, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, fmt.Errorf("wrapped connection does not implement driver.ExecerContext")
	}
	return execer.ExecContext(ctx, query, args)
}

func (c *ws8RecordingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.recorder.record(query)
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, fmt.Errorf("wrapped connection does not implement driver.QueryerContext")
	}
	return queryer.QueryContext(ctx, query, args)
}

// newQueryRecordingStorage builds a storage whose database records every
// executed statement, mirroring the single-connection setup of NewStorage.
func newQueryRecordingStorage(t *testing.T) (*Storage, *ws8QueryRecorder) {
	t.Helper()

	recorder := &ws8QueryRecorder{}
	dbPath := filepath.Join(t.TempDir(), "ws8.db")
	db := sql.OpenDB(&ws8RecordingConnector{
		driver:   &ws8RecordingDriver{inner: &sqlite3.SQLiteDriver{}, recorder: recorder},
		dsn:      dbPath + "?cache=shared&mode=rwc",
		recorder: recorder,
	})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		t.Fatalf("failed to ping recording database: %v", err)
	}

	storage := &Storage{db: db}
	if err := storage.initSchema(); err != nil {
		db.Close()
		t.Fatalf("failed to initialize recording schema: %v", err)
	}
	t.Cleanup(func() { storage.Close() })

	return storage, recorder
}

func explainQueryPlan(t *testing.T, storage *Storage, query string) string {
	t.Helper()
	query = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), ";"))
	args := make([]any, strings.Count(query, "?"))
	rows, err := storage.DB().Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN failed for query:\n%s\nerror: %v", query, err)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var id, parent, aux int
		var detail string
		if err := rows.Scan(&id, &parent, &aux, &detail); err != nil {
			t.Fatalf("scan EXPLAIN QUERY PLAN: %v", err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN QUERY PLAN: %v", err)
	}
	return strings.Join(lines, "\n")
}

func findCapturedQuery(t *testing.T, queries []string, label string, match func(string) bool) string {
	t.Helper()
	for _, query := range queries {
		if match(query) {
			return query
		}
	}
	t.Fatalf("%s: no matching query captured among:\n%s", label, strings.Join(queries, "\n---\n"))
	return ""
}

// TestWS8FindSymbolByNameQueryPlans pins that FindSymbolByName resolves
// case-insensitive class/function names and case-sensitive property names
// through indexes instead of scanning the symbols table.
func TestWS8FindSymbolByNameQueryPlans(t *testing.T) {
	storage, recorder := newQueryRecordingStorage(t)

	symbols := []analysis.Symbol{
		testSymbol("App\\Foo", analysis.SymbolKindClass, "", 0),
		testSymbol("App\\Foo::doWork", analysis.SymbolKindMethod, "App\\Foo", 1),
		testSymbol("App\\Foo::$value", analysis.SymbolKindProperty, "App\\Foo", 2),
		testSymbol("App\\helper", analysis.SymbolKindFunction, "", 3),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	cases := []struct {
		name  string
		query string
	}{
		{name: "class", query: "app\\foo"},
		{name: "function", query: "APP\\HELPER"},
		{name: "property", query: "app\\foo::$value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder.reset()
			if _, err := storage.FindSymbolByName(tc.query); err != nil {
				t.Fatalf("FindSymbolByName(%q) failed: %v", tc.query, err)
			}
			query := findCapturedQuery(t, recorder.snapshot(), "FindSymbolByName("+tc.query+")", func(q string) bool {
				return strings.Contains(q, "FROM symbols") && strings.Contains(q, "LIMIT 1")
			})
			plan := explainQueryPlan(t, storage, query)
			if strings.Contains(plan, "SCAN symbols") || strings.Contains(plan, "SCAN TABLE symbols") {
				t.Fatalf("FindSymbolByName(%q) query plan scans symbols:\n%s\nquery:\n%s", tc.query, plan, query)
			}
			if !strings.Contains(plan, "SEARCH symbols") {
				t.Fatalf("FindSymbolByName(%q) query plan does not use an index to search symbols:\n%s\nquery:\n%s", tc.query, plan, query)
			}
		})
	}
}

// TestStore2HotReadPathsUseLowerIndexes pins that hot relation/member reads do
// not wrap indexed columns in CASE expressions, which would defeat the
// *_lower indexes created for leading-backslash write normalization.
func TestStore2HotReadPathsUseLowerIndexes(t *testing.T) {
	storage, recorder := newQueryRecordingStorage(t)

	symbols := []analysis.Symbol{
		testSymbol("App\\I", analysis.SymbolKindInterface, "", 0),
		{
			Name:       "App\\C",
			Kind:       analysis.SymbolKindClass,
			ParentName: "App\\Base",
			FilePath:   "/test.php",
			Range:      analysis.Range{StartPoint: analysis.Point{Row: 1}, EndPoint: analysis.Point{Row: 1, Column: 5}},
		},
		{
			Name:       "App\\C",
			Kind:       analysis.SymbolKindTraitUse,
			ParentName: "App\\T",
			FilePath:   "/test.php",
		},
		{
			Name:       "App\\T::m",
			Kind:       analysis.SymbolKindMethod,
			ParentName: "App\\T",
			FilePath:   "/test.php",
			ReturnType: analysis.ParseCanonicalType("string"),
		},
		{
			Name:       "App\\C::m",
			Kind:       analysis.SymbolKindMethod,
			ParentName: "App\\C",
			FilePath:   "/test.php",
			ReturnType: analysis.ParseCanonicalType("string"),
		},
		{
			Name:       "App\\Impl",
			Kind:       analysis.SymbolKindClass,
			ParentName: "",
			FilePath:   "/test.php",
			Range:      analysis.Range{StartPoint: analysis.Point{Row: 2}, EndPoint: analysis.Point{Row: 2, Column: 5}},
			Interfaces: []string{"App\\I"},
		},
		traitAliasSymbol("App\\C", "App\\T", "m", "aliasM", "", false),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	recorder.reset()
	if _, _, err := storage.MethodReturnType("App\\C", "m"); err != nil {
		t.Errorf("MethodReturnType failed: %v", err)
	}
	if _, err := storage.FindImplementations("App\\I"); err != nil {
		t.Errorf("FindImplementations failed: %v", err)
	}
	if _, err := storage.TraitAdaptations("App\\C"); err != nil {
		t.Errorf("TraitAdaptations failed: %v", err)
	}
	queries := recorder.snapshot()
	if len(queries) == 0 {
		t.Fatalf("no SQL statements captured for hot read paths")
	}

	t.Run("memberDeclarations", func(t *testing.T) {
		memberQuery := findCapturedQuery(t, queries, "memberDeclarations", func(q string) bool {
			return strings.Contains(q, "FROM symbols") &&
				strings.Contains(q, "parent_name") &&
				strings.Contains(q, "kind = ?")
		})
		if strings.Contains(memberQuery, "CASE WHEN substr(") {
			t.Errorf("memberDeclarations query still wraps an indexed column in a CASE expression:\n%s", memberQuery)
		}
		memberPlan := explainQueryPlan(t, storage, memberQuery)
		if !strings.Contains(memberPlan, "idx_symbols_kind_parent_lower") {
			t.Fatalf("memberDeclarations query plan does not use idx_symbols_kind_parent_lower:\n%s\nquery:\n%s", memberPlan, memberQuery)
		}
	})

	t.Run("FindImplementations", func(t *testing.T) {
		implQuery := findCapturedQuery(t, queries, "FindImplementations", func(q string) bool {
			return strings.Contains(q, "FROM symbols") && strings.Contains(q, "implementations")
		})
		if strings.Contains(implQuery, "CASE WHEN substr(") {
			t.Errorf("FindImplementations query still wraps an indexed column in a CASE expression:\n%s", implQuery)
		}
		implPlan := explainQueryPlan(t, storage, implQuery)
		if strings.Contains(implPlan, "SCAN ") {
			t.Fatalf("FindImplementations query plan scans instead of using an index:\n%s\nquery:\n%s", implPlan, implQuery)
		}
	})

	t.Run("TraitAdaptations", func(t *testing.T) {
		aliasQuery := findCapturedQuery(t, queries, "TraitAdaptations", func(q string) bool {
			return strings.Contains(q, "FROM trait_aliases")
		})
		aliasPlan := explainQueryPlan(t, storage, aliasQuery)
		if strings.Contains(aliasPlan, "SCAN trait_aliases") {
			t.Fatalf("TraitAdaptations query plan scans trait_aliases:\n%s\nquery:\n%s", aliasPlan, aliasQuery)
		}
		if !strings.Contains(aliasPlan, "idx_trait_aliases_class_lower") {
			t.Fatalf("TraitAdaptations query plan does not use idx_trait_aliases_class_lower:\n%s\nquery:\n%s", aliasPlan, aliasQuery)
		}
	})
}
