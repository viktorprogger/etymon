package server

import (
	"os"
	"sync"

	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/viktorprogger/php-etymon/internal/util"
)

type DocumentManager struct {
	mu   sync.RWMutex
	docs map[string][]byte
}

func NewDocumentManager() *DocumentManager {
	return &DocumentManager{
		docs: make(map[string][]byte),
	}
}

func (dm *DocumentManager) Set(uri protocol.DocumentUri, content []byte) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	dm.docs[uri] = content
}

func (dm *DocumentManager) Get(uri protocol.DocumentUri) ([]byte, bool) {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	content, ok := dm.docs[uri]
	return content, ok
}

func (dm *DocumentManager) Delete(uri protocol.DocumentUri) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	delete(dm.docs, uri)
}

func (dm *DocumentManager) GetContent(uri protocol.DocumentUri, filePath string) ([]byte, error) {
	if content, ok := dm.Get(uri); ok {
		return content, nil
	}
	return os.ReadFile(filePath)
}

func (dm *DocumentManager) ApplyChanges(uri protocol.DocumentUri, changes []any) []byte {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	uriStr := uri
	content, ok := dm.docs[uriStr]
	if !ok {
		return nil
	}

	for _, change := range changes {
		switch evt := change.(type) {
		case protocol.TextDocumentContentChangeEventWhole:
			content = []byte(evt.Text)
		case *protocol.TextDocumentContentChangeEventWhole:
			if evt != nil {
				content = []byte(evt.Text)
			}
		case protocol.TextDocumentContentChangeEvent:
			content = applyRangedChange(content, evt)
		case *protocol.TextDocumentContentChangeEvent:
			if evt != nil {
				content = applyRangedChange(content, *evt)
			}
		}
	}

	dm.docs[uriStr] = content
	return content
}

// applyRangedChange applies a single incremental change event to content. A nil range means
// the full document was replaced.
func applyRangedChange(content []byte, evt protocol.TextDocumentContentChangeEvent) []byte {
	if evt.Range == nil {
		return []byte(evt.Text)
	}

	// Client positions are UTF-16 columns; the document is byte indexed.
	start := util.LSPToOffset(content, int(evt.Range.Start.Line), int(evt.Range.Start.Character))
	end := util.LSPToOffset(content, int(evt.Range.End.Line), int(evt.Range.End.Character))
	if start < 0 || end < 0 || start > end || end > len(content) {
		return content
	}

	updated := make([]byte, 0, len(content)-(end-start)+len(evt.Text))
	updated = append(updated, content[:start]...)
	updated = append(updated, []byte(evt.Text)...)
	updated = append(updated, content[end:]...)
	return updated
}
