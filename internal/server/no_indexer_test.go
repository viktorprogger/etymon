package server

import (
	"testing"

	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestHandlersWithoutIndexer(t *testing.T) {
	ts := NewTestServer(t)
	// Не инициализируем indexer - проверяем поведение без него

	uri := protocol.DocumentUri("file:///test.php")
	content := "<?php\nclass Test {}\n"
	ts.OpenDocument(uri, content)

	t.Run("HandleCodeLens without indexer", func(t *testing.T) {
		params := &protocol.CodeLensParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: uri},
		}
		_, err := ts.Server.HandleCodeLens(nil, params)
		if err == nil {
			t.Error("expected error when indexer is not initialized")
		}
		if err.Error() != "indexer not initialized" {
			t.Errorf("expected 'indexer not initialized' error, got: %v", err)
		}
	})

	t.Run("HandleDefinition without indexer", func(t *testing.T) {
		params := &protocol.DefinitionParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 0},
			},
		}
		_, err := ts.Server.HandleDefinition(nil, params)
		if err == nil {
			t.Error("expected error when indexer is not initialized")
		}
		if err.Error() != "indexer not initialized" {
			t.Errorf("expected 'indexer not initialized' error, got: %v", err)
		}
	})

	t.Run("HandleReferences without indexer", func(t *testing.T) {
		params := &protocol.ReferenceParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 0},
			},
		}
		_, err := ts.Server.HandleReferences(nil, params)
		if err == nil {
			t.Error("expected error when indexer is not initialized")
		}
		if err.Error() != "indexer not initialized" {
			t.Errorf("expected 'indexer not initialized' error, got: %v", err)
		}
	})

	t.Run("HandleImplementation without indexer", func(t *testing.T) {
		params := &protocol.ImplementationParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 0},
			},
		}
		_, err := ts.Server.HandleImplementation(nil, params)
		if err == nil {
			t.Error("expected error when indexer is not initialized")
		}
		if err.Error() != "indexer not initialized" {
			t.Errorf("expected 'indexer not initialized' error, got: %v", err)
		}
	})

	t.Run("HandleRename without indexer", func(t *testing.T) {
		params := &protocol.RenameParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 1, Character: 0},
			},
			NewName: "NewName",
		}
		_, err := ts.Server.HandleRename(nil, params)
		if err == nil {
			t.Error("expected error when indexer is not initialized")
		}
		if err.Error() != "indexer not initialized" {
			t.Errorf("expected 'indexer not initialized' error, got: %v", err)
		}
	})
}

func TestGetIndexerForFileLogging(t *testing.T) {
	ts := NewTestServer(t)
	// Не инициализируем indexer

	filePath := "/test/path.php"
	idx := ts.Server.GetIndexerForFile(filePath)

	if idx != nil {
		t.Error("expected nil indexer when not initialized")
	}
	// Логирование проверяется визуально в тестовом выводе или через mock logger
	// В реальном проекте можно добавить mock logger для проверки
}
