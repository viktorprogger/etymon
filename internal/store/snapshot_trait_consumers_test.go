package store

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

// TestSnapshotTraitConsumersParity pins PJ-009: the immutable SnapshotLookup
// must return exactly the same transitive trait-consumer set as the SQL-backed
// Lookup oracle for the same store contents. Coverage: transitive composition,
// root exclusion, case-insensitive query variants, missing/empty queries,
// case-insensitive dedupe, deterministic ordering, and cyclic trait graphs.
func TestSnapshotTraitConsumersParity(t *testing.T) {
	snapshotTraitConsumersStorage := func(t *testing.T) *Storage {
		t.Helper()
		storage, err := NewStorage(filepath.Join(t.TempDir(), "trait-consumers.db"))
		if err != nil {
			t.Fatalf("NewStorage failed: %v", err)
		}
		t.Cleanup(func() { _ = storage.Close() })
		return storage
	}
	snapshotTraitConsumersSymbol := func(name string, kind analysis.SymbolKind, parent string, line int) analysis.Symbol {
		return analysis.Symbol{
			Name:       name,
			Kind:       kind,
			ParentName: parent,
			FilePath:   "/fixture.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: line, Column: 0},
				EndPoint:   analysis.Point{Row: line, Column: 5},
			},
		}
	}
	traitUse := func(user, trait string, line int) analysis.Symbol {
		return snapshotTraitConsumersSymbol(user, analysis.SymbolKindTraitUse, trait, line)
	}
	index := func(t *testing.T, storage *Storage, symbols []analysis.Symbol) {
		t.Helper()
		if err := storage.IndexSymbols(symbols); err != nil {
			t.Fatalf("IndexSymbols failed: %v", err)
		}
	}
	snapshot := func(t *testing.T, storage *Storage) *SnapshotLookup {
		t.Helper()
		snap, err := NewSnapshotLookup(storage)
		if err != nil {
			t.Fatalf("NewSnapshotLookup failed: %v", err)
		}
		return snap
	}
	// checkTraitConsumers asserts the snapshot and the SQL oracle agree
	// exactly (same order, same names), both report the lookup as found, and
	// the result equals want when want is non-nil. nil and empty slices are
	// both accepted as "no consumers" because the two implementations
	// materialize the empty set differently.
	checkTraitConsumers := func(t *testing.T, label string, snap *SnapshotLookup, oracle *Lookup, trait string, want []string) []string {
		t.Helper()
		got, gotOK := snap.TraitConsumers(trait)
		oracleGot, oracleOK := oracle.TraitConsumers(trait)
		if gotOK != oracleOK {
			t.Errorf("%s: TraitConsumers(%q) ok = %v, SQL oracle ok = %v", label, trait, gotOK, oracleOK)
		}
		if !gotOK {
			t.Errorf("%s: TraitConsumers(%q) must report found, got ok = false", label, trait)
		}
		if len(got) != len(oracleGot) || (len(got) > 0 && !reflect.DeepEqual(got, oracleGot)) {
			t.Errorf("%s: TraitConsumers(%q) snapshot = %v, SQL oracle = %v", label, trait, got, oracleGot)
		}
		if want != nil {
			if len(got) != len(want) || (len(got) > 0 && !reflect.DeepEqual(got, want)) {
				t.Errorf("%s: TraitConsumers(%q) = %v, want %v", label, trait, got, want)
			}
		}
		for _, name := range got {
			if name == trait {
				t.Errorf("%s: TraitConsumers(%q) must exclude the root trait, got %v", label, trait, got)
			}
		}
		return got
	}

	t.Run("transitive_chain", func(t *testing.T) {
		storage := snapshotTraitConsumersStorage(t)
		index(t, storage, []analysis.Symbol{
			snapshotTraitConsumersSymbol("App\\T3", analysis.SymbolKindTrait, "", 0),
			snapshotTraitConsumersSymbol("App\\T2", analysis.SymbolKindTrait, "", 1),
			snapshotTraitConsumersSymbol("App\\T1", analysis.SymbolKindTrait, "", 2),
			snapshotTraitConsumersSymbol("App\\C", analysis.SymbolKindClass, "", 3),
			snapshotTraitConsumersSymbol("App\\D", analysis.SymbolKindClass, "", 4),
			traitUse("App\\T2", "App\\T3", 10),
			traitUse("App\\T1", "App\\T2", 11),
			traitUse("App\\C", "App\\T1", 12),
			traitUse("App\\D", "App\\T3", 13),
		})

		snap := snapshot(t, storage)
		oracle := NewLookup(storage)

		wantT3 := []string{"App\\C", "App\\D", "App\\T1", "App\\T2"}
		gotT3 := checkTraitConsumers(t, "transitive", snap, oracle, "App\\T3", wantT3)
		// Deterministic: repeated lookups return the same ordered slice.
		again, _ := snap.TraitConsumers("App\\T3")
		if !reflect.DeepEqual(again, gotT3) {
			t.Errorf("transitive: repeated TraitConsumers(App\\T3) = %v, want %v", again, gotT3)
		}
		// Case-insensitive query variants agree with the canonical query.
		for _, variant := range []string{"app\\t3", "APP\\T3", "aPp\\T3"} {
			gotVariant := checkTraitConsumers(t, "transitive", snap, oracle, variant, wantT3)
			if !reflect.DeepEqual(gotVariant, gotT3) {
				t.Errorf("transitive: TraitConsumers(%q) = %v, want canonical %v", variant, gotVariant, gotT3)
			}
		}

		checkTraitConsumers(t, "transitive", snap, oracle, "App\\T2", []string{"App\\C", "App\\T1"})
		checkTraitConsumers(t, "transitive", snap, oracle, "app\\t2", []string{"App\\C", "App\\T1"})
		checkTraitConsumers(t, "transitive", snap, oracle, "App\\T1", []string{"App\\C"})
	})

	t.Run("missing_and_empty", func(t *testing.T) {
		storage := snapshotTraitConsumersStorage(t)
		index(t, storage, []analysis.Symbol{
			snapshotTraitConsumersSymbol("App\\T1", analysis.SymbolKindTrait, "", 0),
			snapshotTraitConsumersSymbol("App\\C", analysis.SymbolKindClass, "", 1),
			traitUse("App\\C", "App\\T1", 10),
		})

		snap := snapshot(t, storage)
		oracle := NewLookup(storage)

		empty := []string{}
		checkTraitConsumers(t, "missing", snap, oracle, "App\\Missing", empty)
		checkTraitConsumers(t, "missing", snap, oracle, "app\\missing", empty)
		checkTraitConsumers(t, "empty", snap, oracle, "", empty)
		checkTraitConsumers(t, "empty", snap, oracle, "   ", empty)
	})

	t.Run("dedupe_and_determinism", func(t *testing.T) {
		storage := snapshotTraitConsumersStorage(t)
		index(t, storage, []analysis.Symbol{
			snapshotTraitConsumersSymbol("App\\T3", analysis.SymbolKindTrait, "", 0),
			snapshotTraitConsumersSymbol("App\\T2", analysis.SymbolKindTrait, "", 1),
			snapshotTraitConsumersSymbol("App\\T1", analysis.SymbolKindTrait, "", 2),
			snapshotTraitConsumersSymbol("App\\E", analysis.SymbolKindClass, "", 3),
			traitUse("App\\T2", "App\\T3", 10),
			traitUse("App\\T1", "App\\T2", 11),
			// E reaches T3 directly and through both nested traits; the
			// consumer set must list App\E exactly once.
			traitUse("App\\E", "App\\T3", 12),
			traitUse("App\\E", "App\\T2", 13),
			traitUse("App\\E", "App\\T1", 14),
		})

		snap := snapshot(t, storage)
		oracle := NewLookup(storage)

		want := []string{"App\\E", "App\\T1", "App\\T2"}
		first := checkTraitConsumers(t, "dedupe", snap, oracle, "App\\T3", want)
		second := checkTraitConsumers(t, "dedupe", snap, oracle, "App\\T3", want)
		if !reflect.DeepEqual(first, second) {
			t.Errorf("dedupe: TraitConsumers(App\\T3) is not deterministic: %v then %v", first, second)
		}
	})

	t.Run("cycles", func(t *testing.T) {
		storage := snapshotTraitConsumersStorage(t)
		index(t, storage, []analysis.Symbol{
			snapshotTraitConsumersSymbol("App\\TC", analysis.SymbolKindTrait, "", 0),
			snapshotTraitConsumersSymbol("App\\CC", analysis.SymbolKindClass, "", 1),
			snapshotTraitConsumersSymbol("App\\TA", analysis.SymbolKindTrait, "", 2),
			snapshotTraitConsumersSymbol("App\\TB", analysis.SymbolKindTrait, "", 3),
			// Self-cycle on TC; CC consumes TC.
			traitUse("App\\TC", "App\\TC", 10),
			traitUse("App\\CC", "App\\TC", 11),
			// Mutual cycle between TA and TB.
			traitUse("App\\TA", "App\\TB", 12),
			traitUse("App\\TB", "App\\TA", 13),
		})

		snap := snapshot(t, storage)
		oracle := NewLookup(storage)

		checkTraitConsumers(t, "cycles", snap, oracle, "App\\TC", []string{"App\\CC"})
		checkTraitConsumers(t, "cycles", snap, oracle, "App\\TA", []string{"App\\TB"})
		checkTraitConsumers(t, "cycles", snap, oracle, "App\\TB", []string{"App\\TA"})
	})
}

// TestSnapshotTraitConsumersCaseVariantTieBreak pins PJ-011: trait_uses rows
// whose consumer names differ only by case must collapse to the same canonical
// consumer in both implementations. The SQL oracle already orders by
// lower(name), name and keeps the uppercase spelling; the snapshot must agree
// instead of keeping whichever row it happened to read first.
func TestSnapshotTraitConsumersCaseVariantTieBreak(t *testing.T) {
	snapshotTraitConsumersCaseSymbol := func(name string, kind analysis.SymbolKind, parent string, line int) analysis.Symbol {
		return analysis.Symbol{
			Name:       name,
			Kind:       kind,
			ParentName: parent,
			FilePath:   "/fixture.php",
			Range: analysis.Range{
				StartPoint: analysis.Point{Row: line, Column: 0},
				EndPoint:   analysis.Point{Row: line, Column: 5},
			},
		}
	}

	storage, err := NewStorage(filepath.Join(t.TempDir(), "trait-consumers-case.db"))
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })

	// Both consumers point at the same trait and differ only by case. The
	// lowercase row is inserted first so a first-row-wins snapshot picks the
	// wrong spelling.
	symbols := []analysis.Symbol{
		snapshotTraitConsumersCaseSymbol("App\\T", analysis.SymbolKindTrait, "", 0),
		snapshotTraitConsumersCaseSymbol("app\\m", analysis.SymbolKindClass, "", 1),
		snapshotTraitConsumersCaseSymbol("App\\M", analysis.SymbolKindClass, "", 2),
		snapshotTraitConsumersCaseSymbol("app\\m", analysis.SymbolKindTraitUse, "App\\T", 10),
		snapshotTraitConsumersCaseSymbol("App\\M", analysis.SymbolKindTraitUse, "App\\T", 11),
	}
	if err := storage.IndexSymbols(symbols); err != nil {
		t.Fatalf("IndexSymbols failed: %v", err)
	}

	snap, err := NewSnapshotLookup(storage)
	if err != nil {
		t.Fatalf("NewSnapshotLookup failed: %v", err)
	}
	oracle := NewLookup(storage)

	want := []string{"App\\M"}
	for _, query := range []string{"App\\T", "app\\t"} {
		oracleGot, oracleOK := oracle.TraitConsumers(query)
		if !oracleOK {
			t.Errorf("TraitConsumers(%q): SQL oracle reported not found", query)
		}
		if !reflect.DeepEqual(oracleGot, want) {
			t.Errorf("TraitConsumers(%q): SQL oracle = %v, want %v", query, oracleGot, want)
		}

		got, gotOK := snap.TraitConsumers(query)
		if !gotOK {
			t.Errorf("TraitConsumers(%q): snapshot reported not found", query)
		}
		if !reflect.DeepEqual(got, oracleGot) {
			t.Errorf("TraitConsumers(%q): snapshot = %v, SQL oracle = %v", query, got, oracleGot)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("TraitConsumers(%q) = %v, want canonical %v", query, got, want)
		}
	}
}
