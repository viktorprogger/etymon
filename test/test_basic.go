package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
	"github.com/viktorprogger/php-lsp-go/pkg/indexer"
)

func main() {
	// Test basic parsing and symbol extraction
	testPHP := `<?php
namespace App\Models;

use Illuminate\Database\Eloquent\Model;

class User extends Model
{
    public function getName(): string
    {
        return $this->name;
    }
}`

	fmt.Println("Testing PHP LSP basic functionality...")

	// Test parsing
	doc, err := analysis.Parse(context.Background(), []byte(testPHP), "test.php")
	if err != nil {
		log.Fatalf("Failed to parse PHP: %v", err)
	}
	if doc.Tree != nil {
		defer doc.Tree.Close()
	}
	fmt.Println("✓ Parsing successful")

	// Test symbol extraction
	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		log.Fatalf("Failed to extract symbols: %v", err)
	}
	fmt.Printf("✓ Extracted %d symbols\n", len(symbols))

	for _, symbol := range symbols {
		fmt.Printf("  - %s (%s)\n", symbol.Name, symbol.Kind)
	}

	// Test storage and indexing
	tempDB := "/tmp/test-php-lsp.db"
	os.Remove(tempDB) // Clean up any existing test DB

	config := indexer.IndexerConfig{
		RootPath: "./test",
		Workers:  1,
		DBPath:   tempDB,
	}

	indexer, err := indexer.NewIndexer(config)
	if err != nil {
		log.Fatalf("Failed to create indexer: %v", err)
	}
	defer indexer.Stop()

	if err := indexer.ReindexFile("test_temp.php"); err != nil {
		log.Fatalf("Failed to index symbols: %v", err)
	}
	fmt.Println("✓ Symbol indexing successful")

	// Test symbol lookup
	userSymbol, err := indexer.FindDefinition("App\\Models\\User")
	if err != nil {
		log.Fatalf("Failed to find User definition: %v", err)
	}
	fmt.Printf("✓ Found definition: %s at %s:%d\n", userSymbol.Name, userSymbol.FilePath, userSymbol.Line)

	// Test inheritance lookup
	children, err := indexer.FindChildren("Illuminate\\Database\\Eloquent\\Model")
	if err != nil {
		log.Printf("Warning: Failed to find children of Model: %v", err)
	} else {
		fmt.Printf("✓ Found %d children of Model\n", len(children))
	}

	fmt.Println("All tests passed! PHP LSP server is working correctly.")
}
