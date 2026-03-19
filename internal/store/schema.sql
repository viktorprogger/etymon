CREATE TABLE IF NOT EXISTS symbols (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,       -- Например: "User" или "App\Models\User"
    kind TEXT NOT NULL,       -- "class", "method", "interface", "property"
    file_path TEXT NOT NULL,
    line INTEGER,
    col INTEGER,
    end_line INTEGER,
    end_col INTEGER,
    parent_name TEXT,         -- Для методов и свойств
    UNIQUE(name, kind, file_path, line, col)
);

-- Таблица наследования (критична для Inheritance/Implementation)
CREATE TABLE IF NOT EXISTS inheritance (
    child_name TEXT NOT NULL, -- Кто наследует (FQCN)
    parent_name TEXT NOT NULL, -- Кого наследует (FQCN)
    PRIMARY KEY(child_name, parent_name)
);

-- Таблица реализаций интерфейсов
CREATE TABLE IF NOT EXISTS implementations (
    class_name TEXT NOT NULL,    -- Кто реализует (FQCN)
    interface_name TEXT NOT NULL, -- Какой интерфейс (FQCN)
    PRIMARY KEY(class_name, interface_name)
);

-- Таблица использований символов (для references)
CREATE TABLE IF NOT EXISTS usages (
    symbol_name TEXT NOT NULL,   -- Какой символ используется
    file_path TEXT NOT NULL,
    line INTEGER,
    col INTEGER,
    end_line INTEGER,
    end_col INTEGER
);

CREATE INDEX IF NOT EXISTS idx_symbols_name ON symbols(name);
CREATE INDEX IF NOT EXISTS idx_symbols_kind ON symbols(kind);
CREATE INDEX IF NOT EXISTS idx_symbols_file ON symbols(file_path);
CREATE INDEX IF NOT EXISTS idx_parent ON inheritance(parent_name);
CREATE INDEX IF NOT EXISTS idx_child ON inheritance(child_name);
CREATE INDEX IF NOT EXISTS idx_implementations_interface ON implementations(interface_name);
CREATE INDEX IF NOT EXISTS idx_implementations_class ON implementations(class_name);
CREATE INDEX IF NOT EXISTS idx_usages_symbol ON usages(symbol_name);
CREATE INDEX IF NOT EXISTS idx_usages_file ON usages(file_path);
CREATE INDEX IF NOT EXISTS idx_usages_file_pos ON usages(file_path, line, col, end_line, end_col);

CREATE TABLE IF NOT EXISTS file_state (
    file_path TEXT PRIMARY KEY,
    mtime_ns INTEGER NOT NULL,
    size INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_file_state_path ON file_state(file_path);
