CREATE TABLE IF NOT EXISTS symbols (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,       -- e.g. "User" or "App\Models\User"
    kind TEXT NOT NULL,       -- "class", "method", "interface", "property"
    file_path TEXT NOT NULL,
    line INTEGER,
    col INTEGER,
    end_line INTEGER,
    end_col INTEGER,
    parent_name TEXT,         -- For methods and properties
    return_type TEXT NOT NULL DEFAULT '',
    declared_type TEXT NOT NULL DEFAULT '',
    template_params TEXT NOT NULL DEFAULT '',
    template_args TEXT NOT NULL DEFAULT '',
    param_types TEXT NOT NULL DEFAULT '',
    UNIQUE(name, kind, file_path, line, col)
);

-- Inheritance table (required for Inheritance/Implementation lookups)
CREATE TABLE IF NOT EXISTS inheritance (
    child_name TEXT NOT NULL,  -- Who inherits (FQCN)
    parent_name TEXT NOT NULL, -- Who is inherited (FQCN)
    PRIMARY KEY(child_name, parent_name)
);

-- Interface implementation table
CREATE TABLE IF NOT EXISTS implementations (
    class_name TEXT NOT NULL,     -- Who implements (FQCN)
    interface_name TEXT NOT NULL, -- Which interface (FQCN)
    PRIMARY KEY(class_name, interface_name)
);

-- Symbol usages table (for references)
CREATE TABLE IF NOT EXISTS usages (
    symbol_name TEXT NOT NULL,   -- Which symbol is used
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
CREATE UNIQUE INDEX IF NOT EXISTS idx_usages_position ON usages(file_path, line, col, end_line, end_col, symbol_name);

CREATE TABLE IF NOT EXISTS file_state (
    file_path   TEXT PRIMARY KEY,
    mtime_ns    INTEGER NOT NULL,
    size        INTEGER NOT NULL,
    origin      TEXT NOT NULL DEFAULT 'workspace', -- store.OriginWorkspace | store.OriginStub
    origin_root TEXT NOT NULL DEFAULT ''            -- stub root, empty for workspace
);

CREATE INDEX IF NOT EXISTS idx_file_state_path ON file_state(file_path);
CREATE INDEX IF NOT EXISTS idx_file_state_origin ON file_state(origin, origin_root);

-- File -> FQCN dependency edges (consumed by two-pass scheduling)
CREATE TABLE IF NOT EXISTS file_deps (
    file_path TEXT NOT NULL,
    dep_fqcn  TEXT NOT NULL,
    PRIMARY KEY (file_path, dep_fqcn)
);

-- Class/trait membership created by trait use declarations
CREATE TABLE IF NOT EXISTS trait_uses (
    class_name TEXT NOT NULL,
    trait_name TEXT NOT NULL,
    PRIMARY KEY (class_name, trait_name)
);
-- Trait method adaptations (`as`, `insteadof`, visibility)
CREATE TABLE IF NOT EXISTS trait_aliases (
    class_name  TEXT NOT NULL,
    trait_name  TEXT NOT NULL,
    method_name TEXT NOT NULL,
    alias_name  TEXT NOT NULL DEFAULT '',
    visibility  TEXT NOT NULL DEFAULT '',
    excluded    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (class_name, trait_name, method_name, alias_name, visibility, excluded)
);
CREATE INDEX IF NOT EXISTS idx_file_deps_fqcn ON file_deps(dep_fqcn);
CREATE INDEX IF NOT EXISTS idx_trait_uses_trait ON trait_uses(trait_name);
CREATE INDEX IF NOT EXISTS idx_trait_aliases_method ON trait_aliases(class_name, alias_name);

-- Case-insensitive lookup indexes (PHP class-like, method, and function names are case-insensitive)
CREATE INDEX IF NOT EXISTS idx_symbols_kind_parent_lower ON symbols(kind, lower(parent_name));
CREATE INDEX IF NOT EXISTS idx_symbols_kind_name_lower ON symbols(kind, lower(name));
CREATE INDEX IF NOT EXISTS idx_symbols_name_lower ON symbols(lower(name));
CREATE INDEX IF NOT EXISTS idx_symbols_property_lookup ON symbols(lower(substr(name, 1, instr(name, '::') - 1)), substr(name, instr(name, '::') + 2));
CREATE INDEX IF NOT EXISTS idx_usages_symbol_lower ON usages(lower(symbol_name));
CREATE INDEX IF NOT EXISTS idx_inheritance_child_lower ON inheritance(lower(child_name));
CREATE INDEX IF NOT EXISTS idx_inheritance_parent_lower ON inheritance(lower(parent_name));
CREATE INDEX IF NOT EXISTS idx_implementations_class_lower ON implementations(lower(class_name));
CREATE INDEX IF NOT EXISTS idx_implementations_interface_lower ON implementations(lower(interface_name));
CREATE INDEX IF NOT EXISTS idx_trait_uses_class_lower ON trait_uses(lower(class_name));
CREATE INDEX IF NOT EXISTS idx_trait_uses_trait_lower ON trait_uses(lower(trait_name));
CREATE INDEX IF NOT EXISTS idx_trait_aliases_class_lower ON trait_aliases(lower(class_name));
CREATE INDEX IF NOT EXISTS idx_file_deps_fqcn_lower ON file_deps(lower(dep_fqcn));
