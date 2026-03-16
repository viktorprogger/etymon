package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"

	"github.com/viktorprogger/php-etymon/internal/indexer"
)

func main() {
	root := flag.String("root", "", "")
	dbPath := flag.String("db", "", "")
	cpuProfile := flag.String("cpu", "", "")
	memProfile := flag.String("mem", "", "")
	flag.Parse()

	if *root == "" {
		log.Fatal("--root is required")
	}

	resolvedDBPath := *dbPath
	if resolvedDBPath == "" {
		f, err := os.CreateTemp("", "php-etymon-profile-index-*.db")
		if err != nil {
			log.Fatal(err)
		}
		resolvedDBPath = filepath.Join(os.TempDir(), filepath.Base(f.Name()))
		_ = f.Close()
	}
	_ = os.Remove(resolvedDBPath)

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			log.Fatal(err)
		}
		defer pprof.StopCPUProfile()
	}

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{
		RootPath: *root,
		DBPath:   resolvedDBPath,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer idx.Stop()

	if err := idx.ReindexAll(nil); err != nil {
		log.Fatal(err)
	}

	if *memProfile != "" {
		f, err := os.Create(*memProfile)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			log.Fatal(err)
		}
	}
}
