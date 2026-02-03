package store

import (
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
	"sync"

	_ "github.com/mattn/go-sqlite3"
	"github.com/viktorprogger/php-lsp-go/pkg/analysis"
)

//go:embed schema.sql
var schemaSQL string

type Storage struct {
	db *sql.DB
	mu sync.Mutex // serialize writes to avoid "database is locked"
}

// DB returns the underlying database connection
func (s *Storage) DB() *sql.DB {
	return s.db
}

type SymbolInfo struct {
	ID         int
	Name       string
	Kind       string
	FilePath   string
	Line       int
	Col        int
	EndLine    int
	EndCol     int
	ParentName string
}

type InheritanceInfo struct {
	ChildName  string
	ParentName string
}

type ImplementationInfo struct {
	ClassName     string
	InterfaceName string
}

type UsageInfo struct {
	SymbolName string
	FilePath   string
	Line       int
	Col        int
	EndLine    int
	EndCol     int
}

func NewStorage(dbPath string) (*Storage, error) {
	db, err := sql.Open("sqlite3", dbPath+"?cache=shared&mode=rwc")
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	storage := &Storage{db: db}
	if err := storage.initSchema(); err != nil {
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}

	return storage, nil
}

func (s *Storage) initSchema() error {
	statements := strings.Split(schemaSQL, ";")
	for _, stmt := range statements {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to execute schema statement: %w", err)
		}
	}

	return nil
}

const sqliteInsertBatchSize = 1000

func valuesPlaceholders(rows int, cols int) string {
	if rows <= 0 || cols <= 0 {
		return ""
	}

	var b strings.Builder
	for r := 0; r < rows; r++ {
		if r > 0 {
			b.WriteString(",")
		}
		b.WriteString("(")
		for c := 0; c < cols; c++ {
			if c > 0 {
				b.WriteString(",")
			}
			b.WriteString("?")
		}
		b.WriteString(")")
	}
	return b.String()
}

func execBatchedInsert(tx *sql.Tx, prefix string, cols int, args []any) error {
	if len(args) == 0 {
		return nil
	}
	if len(args)%cols != 0 {
		return fmt.Errorf("invalid batched insert args length: %d (cols=%d)", len(args), cols)
	}

	const sqliteMaxVariables = 999
	maxRows := sqliteMaxVariables / cols
	if maxRows <= 0 {
		return fmt.Errorf("invalid batched insert cols: %d", cols)
	}

	rows := len(args) / cols
	for startRow := 0; startRow < rows; {
		chunkRows := rows - startRow
		if chunkRows > maxRows {
			chunkRows = maxRows
		}

		start := startRow * cols
		end := (startRow + chunkRows) * cols
		query := prefix + valuesPlaceholders(chunkRows, cols)
		if _, err := tx.Exec(query, args[start:end]...); err != nil {
			return err
		}
		startRow += chunkRows
	}

	return nil
}

func indexSymbolsTx(tx *sql.Tx, symbols []analysis.Symbol) error {
	const (
		symbolCols      = 8
		usageCols       = 6
		inheritanceCols = 2
		implCols        = 2
	)

	symbolInsertPrefix := "INSERT OR REPLACE INTO symbols (name, kind, file_path, line, col, end_line, end_col, parent_name) VALUES "
	usageInsertPrefix := "INSERT OR REPLACE INTO usages (symbol_name, file_path, line, col, end_line, end_col) VALUES "
	inheritanceInsertPrefix := "INSERT OR REPLACE INTO inheritance (child_name, parent_name) VALUES "
	implementationInsertPrefix := "INSERT OR REPLACE INTO implementations (class_name, interface_name) VALUES "

	var symbolArgs []any
	var usageArgs []any
	var inheritanceArgs []any
	var implementationArgs []any

	flush := func() error {
		if err := execBatchedInsert(tx, symbolInsertPrefix, symbolCols, symbolArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, usageInsertPrefix, usageCols, usageArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, inheritanceInsertPrefix, inheritanceCols, inheritanceArgs); err != nil {
			return err
		}
		if err := execBatchedInsert(tx, implementationInsertPrefix, implCols, implementationArgs); err != nil {
			return err
		}

		symbolArgs = symbolArgs[:0]
		usageArgs = usageArgs[:0]
		inheritanceArgs = inheritanceArgs[:0]
		implementationArgs = implementationArgs[:0]
		return nil
	}

	for _, symbol := range symbols {
		switch symbol.Kind {
		case analysis.SymbolKindClass, analysis.SymbolKindInterface, analysis.SymbolKindTrait, analysis.SymbolKindEnum, analysis.SymbolKindFunction, analysis.SymbolKindMethod, analysis.SymbolKindProperty:
			symbolArgs = append(symbolArgs,
				symbol.Name,
				string(symbol.Kind),
				symbol.FilePath,
				symbol.Range.StartPoint.Row+1,
				symbol.Range.StartPoint.Column,
				symbol.Range.EndPoint.Row+1,
				symbol.Range.EndPoint.Column,
				symbol.ParentName,
			)

			if symbol.Kind == analysis.SymbolKindClass || symbol.Kind == analysis.SymbolKindInterface {
				if symbol.ParentName != "" {
					inheritanceArgs = append(inheritanceArgs, symbol.Name, symbol.ParentName)
				}
				for _, iface := range symbol.Interfaces {
					implementationArgs = append(implementationArgs, symbol.Name, iface)
				}
			}

		case analysis.SymbolKindUsage:
			usageArgs = append(usageArgs,
				symbol.Name,
				symbol.FilePath,
				symbol.Range.StartPoint.Row+1,
				symbol.Range.StartPoint.Column,
				symbol.Range.EndPoint.Row+1,
				symbol.Range.EndPoint.Column,
			)
		}

		if len(symbolArgs)/symbolCols >= sqliteInsertBatchSize ||
			len(usageArgs)/usageCols >= sqliteInsertBatchSize ||
			len(inheritanceArgs)/inheritanceCols >= sqliteInsertBatchSize ||
			len(implementationArgs)/implCols >= sqliteInsertBatchSize {
			if err := flush(); err != nil {
				return err
			}
		}
	}

	return flush()
}

func (s *Storage) IndexSymbols(symbols []analysis.Symbol) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	if err := indexSymbolsTx(tx, symbols); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Storage) indexSymbol(tx *sql.Tx, symbol analysis.Symbol) error {
	switch symbol.Kind {
	case analysis.SymbolKindClass, analysis.SymbolKindInterface:
		if err := s.insertSymbol(tx, symbol); err != nil {
			return err
		}
		if symbol.ParentName != "" {
			if err := s.insertInheritance(tx, symbol.Name, symbol.ParentName); err != nil {
				return err
			}
		}
		for _, iface := range symbol.Interfaces {
			if err := s.insertImplementation(tx, symbol.Name, iface); err != nil {
				return err
			}
		}

	case analysis.SymbolKindFunction, analysis.SymbolKindMethod, analysis.SymbolKindProperty:
		if err := s.insertSymbol(tx, symbol); err != nil {
			return err
		}

	case analysis.SymbolKindUsage:
		if err := s.insertUsage(tx, symbol); err != nil {
			return err
		}
	}

	return nil
}

func (s *Storage) insertSymbol(tx *sql.Tx, symbol analysis.Symbol) error {
	query := `
		INSERT OR REPLACE INTO symbols 
		(name, kind, file_path, line, col, end_line, end_col, parent_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`
	_, err := tx.Exec(query,
		symbol.Name,
		string(symbol.Kind),
		symbol.FilePath,
		symbol.Range.StartPoint.Row+1,
		symbol.Range.StartPoint.Column,
		symbol.Range.EndPoint.Row+1,
		symbol.Range.EndPoint.Column,
		symbol.ParentName,
	)
	return err
}

func (s *Storage) insertInheritance(tx *sql.Tx, childName, parentName string) error {
	query := `INSERT OR REPLACE INTO inheritance (child_name, parent_name) VALUES (?, ?)`
	_, err := tx.Exec(query, childName, parentName)
	return err
}

func (s *Storage) insertImplementation(tx *sql.Tx, className, interfaceName string) error {
	query := `INSERT OR REPLACE INTO implementations (class_name, interface_name) VALUES (?, ?)`
	_, err := tx.Exec(query, className, interfaceName)
	return err
}

func (s *Storage) insertUsage(tx *sql.Tx, symbol analysis.Symbol) error {
	query := `
		INSERT OR REPLACE INTO usages 
		(symbol_name, file_path, line, col, end_line, end_col)
		VALUES (?, ?, ?, ?, ?, ?)
	`
	_, err := tx.Exec(query,
		symbol.Name,
		symbol.FilePath,
		symbol.Range.StartPoint.Row+1,
		symbol.Range.StartPoint.Column,
		symbol.Range.EndPoint.Row+1,
		symbol.Range.EndPoint.Column,
	)
	return err
}

func (s *Storage) FindDefinition(symbolName string) (*SymbolInfo, error) {
	query := `
		SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
		FROM symbols 
		WHERE name = ? AND kind IN ('class', 'interface', 'trait', 'enum')
		LIMIT 1
	`

	var info SymbolInfo
	err := s.db.QueryRow(query, symbolName).Scan(
		&info.ID, &info.Name, &info.Kind, &info.FilePath,
		&info.Line, &info.Col, &info.EndLine, &info.EndCol, &info.ParentName,
	)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("definition not found for %s", symbolName)
		}
		return nil, err
	}

	return &info, nil
}

func (s *Storage) FindReferences(symbolName string) ([]UsageInfo, error) {
	query := `
		SELECT symbol_name, file_path, line, col, end_line, end_col
		FROM usages 
		WHERE symbol_name = ?
		ORDER BY file_path, line
	`

	rows, err := s.db.Query(query, symbolName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var references []UsageInfo
	for rows.Next() {
		var info UsageInfo
		err := rows.Scan(&info.SymbolName, &info.FilePath, &info.Line, &info.Col, &info.EndLine, &info.EndCol)
		if err != nil {
			return nil, err
		}
		references = append(references, info)
	}

	return references, nil
}

func (s *Storage) FindImplementations(interfaceName string) ([]SymbolInfo, error) {
	query := `
		SELECT s.id, s.name, s.kind, s.file_path, s.line, s.col, s.end_line, s.end_col, s.parent_name
		FROM symbols s
		JOIN implementations i ON s.name = i.class_name
		WHERE i.interface_name = ? AND s.kind = 'class'
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, interfaceName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var implementations []SymbolInfo
	for rows.Next() {
		var info SymbolInfo
		err := rows.Scan(&info.ID, &info.Name, &info.Kind, &info.FilePath,
			&info.Line, &info.Col, &info.EndLine, &info.EndCol, &info.ParentName)
		if err != nil {
			return nil, err
		}
		implementations = append(implementations, info)
	}

	return implementations, nil
}

func (s *Storage) FindChildren(parentName string) ([]SymbolInfo, error) {
	query := `
		SELECT s.id, s.name, s.kind, s.file_path, s.line, s.col, s.end_line, s.end_col, s.parent_name
		FROM symbols s
		JOIN inheritance i ON s.name = i.child_name
		WHERE i.parent_name = ? AND s.kind = 'class'
		ORDER BY s.name
	`

	rows, err := s.db.Query(query, parentName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var children []SymbolInfo
	for rows.Next() {
		var info SymbolInfo
		err := rows.Scan(&info.ID, &info.Name, &info.Kind, &info.FilePath,
			&info.Line, &info.Col, &info.EndLine, &info.EndCol, &info.ParentName)
		if err != nil {
			return nil, err
		}
		children = append(children, info)
	}

	return children, nil
}

func (s *Storage) IsFileUpToDate(filePath string, mtimeNs int64, size int64) (bool, error) {
	const query = `SELECT mtime_ns, size FROM file_state WHERE file_path = ? LIMIT 1`

	var storedMtimeNs int64
	var storedSize int64
	err := s.db.QueryRow(query, filePath).Scan(&storedMtimeNs, &storedSize)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}

	return storedMtimeNs == mtimeNs && storedSize == size, nil
}

func (s *Storage) ReindexFileSymbols(filePath string, mtimeNs int64, size int64, symbols []analysis.Symbol) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM symbols WHERE file_path = ?", filePath); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM usages WHERE file_path = ?", filePath); err != nil {
		return err
	}

	if err := indexSymbolsTx(tx, symbols); err != nil {
		return err
	}

	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO file_state (file_path, mtime_ns, size) VALUES (?, ?, ?)`,
		filePath,
		mtimeNs,
		size,
	); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Storage) ClearFile(filePath string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	queries := []string{
		"DELETE FROM symbols WHERE file_path = ?",
		"DELETE FROM usages WHERE file_path = ?",
		"DELETE FROM file_state WHERE file_path = ?",
	}

	for _, query := range queries {
		if _, err := tx.Exec(query, filePath); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Storage) ClearAll() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	queries := []string{
		"DELETE FROM symbols",
		"DELETE FROM usages",
		"DELETE FROM inheritance",
		"DELETE FROM implementations",
		"DELETE FROM file_state",
	}

	for _, query := range queries {
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Storage) Close() error {
	return s.db.Close()
}

func (s *Storage) GetAllSymbols() ([]SymbolInfo, error) {
	query := `
		SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
		FROM symbols
		ORDER BY file_path, line
	`

	rows, err := s.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to query all symbols: %w", err)
	}
	defer rows.Close()

	var symbols []SymbolInfo
	for rows.Next() {
		var symbol SymbolInfo
		err := rows.Scan(
			&symbol.ID,
			&symbol.Name,
			&symbol.Kind,
			&symbol.FilePath,
			&symbol.Line,
			&symbol.Col,
			&symbol.EndLine,
			&symbol.EndCol,
			&symbol.ParentName,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan symbol: %w", err)
		}
		symbols = append(symbols, symbol)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating symbols: %w", err)
	}

	return symbols, nil
}
