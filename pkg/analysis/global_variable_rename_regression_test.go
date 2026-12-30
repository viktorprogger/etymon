package analysis

import "testing"

func globalVariableRenameExpected(t *testing.T, src, newName string, occurrences ...int) []RangeEdit {
	t.Helper()
	expected := make([]RangeEdit, 0, len(occurrences))
	for _, occurrence := range occurrences {
		start := offsetOf(t, src, "$name", occurrence)
		expected = append(expected, RangeEdit{
			Start: start,
			End:   start + len("$name"),
			Text:  "$" + newName,
		})
	}
	return expected
}

func assertGlobalVariableRenameEdits(t *testing.T, got, want []RangeEdit) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d edits, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("edit %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestGlobalVariableRenameTopLevelBinding(t *testing.T) {
	src := `<?php
$name = 'top';

function first(): void {
    global $name;
    echo $name;
}

function second(): void {
    global $name;
    $name = 'changed';
    echo $name;
}

function local(): void {
    $name = 'local';
    echo $name;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$name", 1), "renamed")
	if err != nil {
		t.Fatalf("top-level global rename failed: %v", err)
	}
	// Top-level binding, both explicit global declarations, and all their uses;
	// the assignment and use in local() are deliberately excluded.
	assertGlobalVariableRenameEdits(t, edits,
		globalVariableRenameExpected(t, src, "renamed", 1, 2, 3, 4, 5, 6),
	)
}

func TestGlobalVariableRenameExplicitAliasUsesSameBinding(t *testing.T) {
	src := `<?php
$name = 'top';

function first(): void {
    global $name;
    echo $name;
}

function second(): void {
    global $name;
    $name = 'changed';
    echo $name;
}

function local(): void {
    $name = 'local';
    echo $name;
}
`
	doc := parseVariablesDoc(t, src)
	// The first explicit global declaration is occurrence 2.
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$name", 2), "renamed")
	if err != nil {
		t.Fatalf("explicit global alias rename failed: %v", err)
	}
	assertGlobalVariableRenameEdits(t, edits,
		globalVariableRenameExpected(t, src, "renamed", 1, 2, 3, 4, 5, 6),
	)
}

func TestGlobalVariableRenameLocalDoesNotPullGlobalAlias(t *testing.T) {
	src := `<?php
$name = 'top';

function local(): void {
    $name = 'local';
    echo $name;
    $closure = function (): void {
        global $name;
        echo $name;
    };
}
`
	doc := parseVariablesDoc(t, src)
	// Occurrences 2 and 3 are local(); occurrences 4 and 5 are an unrelated
	// global alias in a nested closure and must remain untouched.
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$name", 2), "renamed")
	if err != nil {
		t.Fatalf("local variable rename failed: %v", err)
	}
	assertGlobalVariableRenameEdits(t, edits,
		globalVariableRenameExpected(t, src, "renamed", 2, 3),
	)

	edits, err = CollectVariableRenameEdits(doc, offsetOf(t, src, "$name", 1), "renamed")
	if err != nil {
		t.Fatalf("top-level global rename through nested closure failed: %v", err)
	}
	// The document-level binding and the nested closure's explicit global alias
	// are renamed; the unrelated local pair remains untouched.
	assertGlobalVariableRenameEdits(t, edits,
		globalVariableRenameExpected(t, src, "renamed", 1, 4, 5),
	)
}

func TestGlobalVariableRenameExternalGlobalStaysFunctionLocal(t *testing.T) {
	src := `<?php
function first(): void {
    global $external;
    echo $external;
}

function second(): void {
    global $external;
    echo $external;
}
`
	doc := parseVariablesDoc(t, src)
	edits, err := CollectVariableRenameEdits(doc, offsetOf(t, src, "$external", 1), "renamed")
	if err != nil {
		t.Fatalf("external global rename failed: %v", err)
	}
	// Without a document-level binding, do not infer that same-spelled globals
	// in separate functions are aliases of one another.
	want := []RangeEdit{
		{Start: offsetOf(t, src, "$external", 1), End: offsetOf(t, src, "$external", 1) + len("$external"), Text: "$renamed"},
		{Start: offsetOf(t, src, "$external", 2), End: offsetOf(t, src, "$external", 2) + len("$external"), Text: "$renamed"},
	}
	assertGlobalVariableRenameEdits(t, edits, want)
}
