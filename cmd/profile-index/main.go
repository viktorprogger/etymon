package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"

	"github.com/viktorprogger/php-etymon/internal/indexer"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	root := flag.String("root", "", "")
	dbPath := flag.String("db", "", "")
	cpuProfile := flag.String("cpu", "", "")
	memProfile := flag.String("mem", "", "")
	flag.Parse()

	if *root == "" {
		return fmt.Errorf("--root is required")
	}

	resolvedDBPath := *dbPath
	if resolvedDBPath == "" {
		f, err := os.CreateTemp("", "php-etymon-profile-index-*.db")
		if err != nil {
			return err
		}
		resolvedDBPath = filepath.Join(os.TempDir(), filepath.Base(f.Name()))
		_ = f.Close()
	}
	_ = os.Remove(resolvedDBPath)

	if *cpuProfile != "" {
		f, err := os.Create(*cpuProfile)
		if err != nil {
			return err
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			return err
		}
		defer func() {
			pprof.StopCPUProfile()
			f.Close()
		}()
	}

	idx, err := indexer.NewIndexer(indexer.IndexerConfig{
		RootPath: *root,
		DBPath:   resolvedDBPath,
	})
	if err != nil {
		return err
	}
	defer idx.Stop()

	if err := idx.ReindexAll(nil); err != nil {
		return err
	}

	if *memProfile != "" {
		f, err := os.Create(*memProfile)
		if err != nil {
			return err
		}
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			f.Close()
			return err
		}
		f.Close()
	}

	return nil
}
