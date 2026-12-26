package server

import (
	"path/filepath"
	"strings"
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

// invokeCommandSafely runs a command handler and converts a panic into a
// returned value so a single failing case cannot abort the whole table.
func invokeCommandSafely(invoke func(*protocol.ExecuteCommandParams) (any, error), params *protocol.ExecuteCommandParams) (err error, panicVal any) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
		}
	}()
	_, err = invoke(params)
	return err, nil
}

// TestExecuteCommandRejectsNegativePosition verifies that the ExecuteCommand
// handlers reject negative LSP line/character arguments instead of narrowing
// them through uint32 (e.g. uint32(-1) == 4294967295), which currently lets a
// huge position reach the indexer lookup and panic on a nil closest symbol.
func TestExecuteCommandRejectsNegativePosition(t *testing.T) {
	root := t.TempDir()
	ts := newTestServerForRoot(t, root)
	writeFile(t, filepath.Join(root, "composer.json"), `{"autoload":{"psr-4":{"App\\":"src/"}}}`)

	fooPath := filepath.Join(root, "src", "Foo.php")
	writeFile(t, fooPath, "<?php\nnamespace App;\nclass Foo {}\n")

	idx := startServerIndexer(t, ts)
	indexFiles(t, idx, fooPath)

	uri := util.PathToURI(fooPath)

	handlers := []struct {
		name   string
		invoke func(*protocol.ExecuteCommandParams) (any, error)
		tail   []any // extra arguments after uri, line, character
	}{
		{
			name: "getMoveClassInfo",
			invoke: func(p *protocol.ExecuteCommandParams) (any, error) {
				return ts.executeGetMoveClassInfo(nil, p)
			},
		},
		{
			name: "moveClass",
			invoke: func(p *protocol.ExecuteCommandParams) (any, error) {
				return ts.executeMoveClass(nil, p)
			},
			tail: []any{"App2"},
		},
		{
			name: "renameNamespace",
			invoke: func(p *protocol.ExecuteCommandParams) (any, error) {
				return ts.executeRenameNamespace(nil, p)
			},
			tail: []any{"App2"},
		},
	}

	// Positive control: proves the fixture reaches real indexer lookup, so a
	// non-nil error for bad positions cannot come from a missing indexer.
	t.Run("fixture_valid_position_resolves", func(t *testing.T) {
		params := &protocol.ExecuteCommandParams{
			Command:   GetMoveClassInfoCommand,
			Arguments: []any{uri, float64(2), float64(6)},
		}
		err, panicVal := invokeCommandSafely(handlers[0].invoke, params)
		if panicVal != nil {
			t.Fatalf("valid position panicked: %v", panicVal)
		}
		if err != nil {
			t.Fatalf("valid position should resolve, got error: %v", err)
		}
	})

	positions := []struct {
		name string
		line float64
		char float64
	}{
		{name: "negative_line", line: -1, char: 6},
		{name: "negative_character", line: 2, char: -1},
		{name: "both_negative", line: -1, char: -1},
	}

	for _, h := range handlers {
		for _, pos := range positions {
			t.Run(h.name+"_"+pos.name, func(t *testing.T) {
				args := []any{uri, pos.line, pos.char}
				args = append(args, h.tail...)
				params := &protocol.ExecuteCommandParams{Arguments: args}

				err, panicVal := invokeCommandSafely(h.invoke, params)
				if panicVal != nil {
					t.Fatalf("%s panicked for line=%v character=%v: %v", h.name, pos.line, pos.char, panicVal)
				}
				if err == nil {
					t.Fatalf("%s accepted line=%v character=%v, expected an invalid position error", h.name, pos.line, pos.char)
				}
				// The intended validation message is "invalid position arguments";
				// assert only the broad wording to avoid overfitting.
				if !strings.Contains(strings.ToLower(err.Error()), "position") &&
					!strings.Contains(strings.ToLower(err.Error()), "negative") {
					t.Fatalf("%s error for line=%v character=%v should mention the position: %v", h.name, pos.line, pos.char, err)
				}
			})
		}
	}
}
