# LSP сервер для PHP на Go

-----

### Архитектура верхнего уровня

В LSP сервере у нас будет три главных компонента:

1.  **LSP Handler:** Отвечает за общение с редактором (JSON-RPC).
2.  **Indexer (The Brain):** Сканирует файлы, парсит их через Tree-sitter и складывает метаданные в БД.
3.  **Storage (SQLite):** Хранит граф символов всего проекта. Tree-sitter дает структуру **одного** файла, но чтобы найти "кто наследует этот класс", нам нужен индекс всего проекта.

-----

### Шаг 1: Инициализация и зависимости

В Go 1.25 (как и в 1.24+) работа с CGO стала еще прозрачнее, но для Tree-sitter нужен C-компилятор (gcc/clang).

```bash
mkdir php-lsp-go && cd php-lsp-go
go mod init github.com/yourname/php-lsp-go

# Главная библиотека для биндингов (самая стабильная)
go get github.com/smacker/go-tree-sitter
# Грамматика PHP
go get github.com/tree-sitter/tree-sitter-php
# SDK для создания LSP (чтобы не писать JSON-RPC вручную)
go get github.com/tliron/glsp
# SQLite драйвер
go get github.com/mattn/go-sqlite3
```

### Шаг 2: Настройка парсера (Core)

Создай пакет `parser`. Нам нужно научиться превращать байты в дерево и, что важнее, извлекать данные с помощью **S-expressions (Queries)**.

Tree-sitter позволяет не бегать по дереву циклами, а писать декларативные запросы (похоже на CSS-селекторы или XPath).

**Файл `pkg/analysis/parser.go`:**

```go
package analysis

import (
	"context"
	sitter "github.com/smacker/go-tree-sitter"
	"github.com/tree-sitter/tree-sitter-php/php"
)

type Document struct {
	Path    string
	Content []byte
	Tree    *sitter.Tree
}

func Parse(ctx context.Context, content []byte, path string) (*Document, error) {
	parser := sitter.NewParser()
	parser.SetLanguage(php.GetLanguage())

	tree, err := parser.ParseCtx(ctx, nil, content)
	if err != nil {
		return nil, err
	}

	return &Document{
		Path:    path,
		Content: content,
		Tree:    tree,
	}, nil
}
```

### Шаг 3: Извлечение символов (Queries)

Это самая важная часть. Чтобы построить граф наследования и ссылок, нам нужно "вынуть" из кода определения классов и их родителей.

Создай файл с запросами `queries/definitions.scm`. Это синтаксис Tree-sitter Query:

```scm
; Находим объявления классов и интерфейсов
(class_declaration
  name: (name) @class_name
  base_clause: (base_clause (qualified_name) @parent_name)?
  interfaces: (class_interface_clause (qualified_name) @interface_name)*
) @class_def

; Находим методы внутри классов
(method_declaration
  name: (name) @method_name
) @method_def
```

Теперь напишем код на Go, который выполняет этот запрос и возвращает структуру данных.

**Файл `pkg/analysis/extractor.go`:**

```go
package analysis

import (
	sitter "github.com/smacker/go-tree-sitter"
    // ...
)

type Symbol struct {
	Name       string
	Kind       string // "class", "method", "interface"
	ParentName string // От кого наследуется (для классов)
    Range      sitter.Range
}

func ExtractSymbols(doc *Document) ([]Symbol, error) {
	// В реальном проекте query нужно парсить один раз при старте (Init), а не каждый раз
	q, _ := sitter.NewQuery([]byte(`
        (class_declaration name: (name) @class_name) @full_class
    `), php.GetLanguage())
	
	qc := sitter.NewQueryCursor()
	qc.Exec(q, doc.Tree.RootNode())

	var symbols []Symbol

	for {
		m, ok := qc.NextMatch()
		if !ok {
			break
		}
        
        // Фильтрация капчи (captures)
		for _, c := range m.Captures {
			if q.CaptureNameForId(c.Index) == "class_name" {
				symbols = append(symbols, Symbol{
					Name:  c.Node.Content(doc.Content),
					Kind:  "class",
					Range: c.Node.Range(),
				})
			}
            // Здесь добавь логику для извлечения base_clause (родителя)
		}
	}
	return symbols, nil
}
```

### Шаг 4: Хранилище знаний (SQLite Index)

LSP должен отвечать мгновенно. Мы не можем парсить все файлы при каждом запросе "Find Implementation". Нам нужен индекс.

**Схема БД (`pkg/store/schema.sql`):**

```sql
CREATE TABLE symbols (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,       -- Например: "User" или "App\Models\User"
    kind TEXT NOT NULL,       -- "class", "method"
    file_path TEXT NOT NULL,
    line INTEGER,
    col INTEGER
);

-- Таблица наследования (критична для Inheritance/Implementation)
CREATE TABLE inheritance (
    child_name TEXT NOT NULL, -- Кто наследует (FQCN)
    parent_name TEXT NOT NULL -- Кого наследует (FQCN)
);
CREATE INDEX idx_parent ON inheritance(parent_name);
```

**Логика работы индексатора:**

1.  При старте (`initialize`) запускаем воркеры (Go routines).
2.  Обходим все `.php` файлы в проекте.
3.  Парсим -\> ExtractSymbols -\> `INSERT OR REPLACE` в SQLite.
4.  При изменении файла (`textDocument/didChange`) -\> перепаршиваем только этот файл и обновляем записи в БД.

### Шаг 5: Реализация фич (Business Logic)

Теперь, когда у нас есть БД, реализация фич становится простыми SQL-запросами.

#### A. References (Где используется класс X?)

1.  Получаем позицию курсора от пользователя.
2.  Парсим текущий файл (или берем из кэша), находим узел под курсором (Tree-sitter: `root.NamedDescendantForPointRange`).
3.  Берем имя символа (например, `User`).
4.  Ищем в БД все вхождения, где этот символ используется.
      * *Нюанс:* Для точного поиска references нужен еще один Query: `(qualified_name) @usage`. Вы должны индексировать не только объявления, но и использования.

#### B. Implementation (Кто реализует интерфейс I?)

1.  Юзер кликает на `interface Cache`.
2.  SQL: `SELECT child_name FROM inheritance WHERE parent_name = 'App\Cache'`.
3.  Возвращаем список локаций классов-наследников.

#### C. Inheritance (Построение дерева классов)

Это рекурсивный запрос.

1.  SQL: Найти всех детей `X`.
2.  Для каждого ребенка найти его детей.
3.  Go отлично справляется с рекурсией или просто циклом, пока список не пуст.

### Шаг 6: Сборка в LSP сервер

Используй `glsp` для связки всего воедино.

```go
package main

import (
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/tliron/glsp/server"
    // ...
)

func main() {
	handler := protocol.Handler{
		Initialize: func(context *glsp.Context, params *protocol.InitializeParams) (any, error) {
            // Запуск индексации в фоне
			go indexer.Start(params.RootURI) 
			return nil, nil
		},
		TextDocumentDefinition: func(context *glsp.Context, params *protocol.DefinitionParams) (any, error) {
            // 1. Найти слово под курсором
            // 2. Сделать SELECT из БД
            // 3. Вернуть Location
			return indexer.FindDefinition(params)
		},
        // Реализуй References и Implementation аналогично
	}

	server := server.NewServer(&handler, "my-php-lsp", false)
	server.RunStdio()
}
```

### Советы для Middle-разработчика

1.  **Full Qualified Names (FQCN):** В PHP `use App\Models\User;` и просто `User` в коде — это одно и то же. Ваш экстрактор должен уметь резолвить `use` импорты, чтобы в БД писать всегда полное имя `App\Models\User`. Без этого кросс-файловая навигация не заработает.
      * *Подсказка:* В Tree-sitter найди узел `namespace_definition` и все `namespace_use_declaration` в начале файла, создай мапу алиасов.
2.  **Stub-файлы:** Для стандартных функций PHP (типа `json_encode`, `PDO`) у вас нет исходников в проекте. Вам нужно скачать "php stubs" (например, от PHPStorm или Psalm) и проиндексировать их тоже, иначе `Go to definition` на стандартных функциях не сработает.
3.  **Concurrency:** Индексация проекта Symfony/Laravel (тысячи файлов) в один поток — это долго. Запускай пул воркеров (по числу CPU) для первичного сканирования. SQLite в режиме WAL (Write-Ahead Logging) отлично держит конкурентную запись.

Это база. Начни с парсинга **одного** файла и вывода списка классов в консоль. Когда это заработает, подключай SQLite.