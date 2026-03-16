package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/viktorprogger/php-etymon/pkg/analysis"
)

func debugSymbolsMain() {
	content, err := os.ReadFile("test_debug.php")
	if err != nil {
		log.Fatal(err)
	}

	doc, err := analysis.Parse(context.TODO(), content, "test_debug.php")
	if err != nil {
		log.Fatal(err)
	}
	defer doc.Tree.Close()

	symbols, err := analysis.ExtractSymbols(doc)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("Found %d symbols:\n", len(symbols))
	for _, sym := range symbols {
		fmt.Printf("- %s: %s at %d:%d\n", sym.Kind, sym.Name, sym.Range.StartPoint.Row, sym.Range.StartPoint.Column)
	}
}
