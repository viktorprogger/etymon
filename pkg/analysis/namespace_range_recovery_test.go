package analysis

import "testing"

func TestNamespaceRangeRecovery_UseStatementsByNamespace_ExcludesFunctionAndConstImports(t *testing.T) {
	src := []byte("<?php\nnamespace App\\X;\n\n" +
		"use function App\\Old\\{foo as f};\n" +
		"use const App\\Old\\{A as B};\n" +
		"use App\\Old\\{C};\n" +
		"use function App\\Old\\foo;\n" +
		"use const App\\Old\\A;\n")

	ranges := FindUseStatementsByNamespace(src, "App\\Old")
	if len(ranges) != 1 {
		got := make([]string, 0, len(ranges))
		for _, r := range ranges {
			got = append(got, string(src[r[0]:r[1]]))
		}
		t.Fatalf("expected only the class group import, got %d ranges: %q", len(ranges), got)
	}
	if got := string(src[ranges[0][0]:ranges[0][1]]); got != "use App\\Old\\{C};" {
		t.Fatalf("unexpected matched import: %q", got)
	}
}

func TestNamespaceRangeRecovery_RelativeGroupUseClauseNotTreatedAsAbsoluteBase(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		oldBase  string
		wantText []string
	}{
		{
			name:    "commented relative group clause",
			src:     "<?php\nuse App\\{Foo /* c */ \\Bar};\n",
			oldBase: "Foo",
		},
		{
			name:    "plain relative group clause",
			src:     "<?php\nuse App\\{Foo\\Bar};\n",
			oldBase: "Foo",
		},
		{
			name:     "absolute namespace declaration",
			src:      "<?php\nnamespace Foo;\n",
			oldBase:  "Foo",
			wantText: []string{"Foo"},
		},
		{
			name:     "absolute use declaration",
			src:      "<?php\nuse Foo\\Bar;\n",
			oldBase:  "Foo",
			wantText: []string{"Foo"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			ranges := FindNamespaceBaseReplacements(src, tc.oldBase)
			if len(ranges) != len(tc.wantText) {
				got := make([]string, 0, len(ranges))
				for _, r := range ranges {
					got = append(got, string(src[r[0]:r[1]]))
				}
				t.Fatalf("expected %d range(s) %q, got %d: %q", len(tc.wantText), tc.wantText, len(ranges), got)
			}
			for i, want := range tc.wantText {
				if got := string(src[ranges[i][0]:ranges[i][1]]); got != want {
					t.Fatalf("range %d: expected %q, got %q", i, want, got)
				}
			}
		})
	}
}
