package server

import (
	"os"
	"sync"

	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/viktorprogger/php-lsp-go/internal/util"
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
	dm.docs[string(uri)] = content
}

func (dm *DocumentManager) Get(uri protocol.DocumentUri) ([]byte, bool) {
	dm.mu.RLock()
	defer dm.mu.RUnlock()
	content, ok := dm.docs[string(uri)]
	return content, ok
}

func (dm *DocumentManager) Delete(uri protocol.DocumentUri) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	delete(dm.docs, string(uri))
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

	uriStr := string(uri)
	content, ok := dm.docs[uriStr]
	if !ok {
		return nil
	}

	for _, change := range changes {
		evt, ok := change.(protocol.TextDocumentContentChangeEvent)
		if !ok {
			continue
		}

		if evt.Range == nil {
			content = []byte(evt.Text)
			continue
		}

		start := util.PointToOffset(content, int(evt.Range.Start.Line), int(evt.Range.Start.Character))
		end := util.PointToOffset(content, int(evt.Range.End.Line), int(evt.Range.End.Character))
		if start < 0 || end < 0 || start > end || end > len(content) {
			continue
		}

		updated := make([]byte, 0, len(content)-(end-start)+len(evt.Text))
		updated = append(updated, content[:start]...)
		updated = append(updated, []byte(evt.Text)...)
		updated = append(updated, content[end:]...)
		content = updated
	}

	dm.docs[uriStr] = content
	return content
}
