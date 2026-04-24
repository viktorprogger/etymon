# Обзор проекта PHP Etymon (php-lsp)

> Дата: 2026-03-25
> Ветка: `initial-refactoring`

---

## 1. Общее описание

**PHP Etymon** — LSP-сервер для PHP, написанный на Go. Предоставляет навигацию по коду: переход к определению, поиск ссылок, переименование символов, рефакторинг пространств имён при файловых операциях.

**Стек:**
- Go 1.26 (go.mod; версия не существует, см. проблемы)
- `github.com/tliron/glsp` — реализация LSP-протокола
- `github.com/tree-sitter/go-tree-sitter` + `tree-sitter-php` — парсинг PHP
- `github.com/mattn/go-sqlite3` — хранилище индекса
- SQLite WAL-mode для параллельных чтений

---

## 2. Архитектура

### 2.1 Слои

```
cmd/php-etymon/main.go
    └── internal/server/        ← LSP-обработчики, жизненный цикл
        ├── internal/indexer/   ← фоновая индексация (worker pool)
        │   └── internal/store/ ← SQLite (символы, ссылки, наследование)
        ├── pkg/analysis/       ← парсинг PHP через tree-sitter
        ├── internal/fileops/   ← PSR-4 рефакторинг при переименовании
        └── internal/lsp/       ← code lens (PSR-4 нарушения)
```

### 2.2 Поток данных

- **Инициализация**: `HandleInitialize` → `InitializeIndexer` → `Manager.Start()` → фоновый обход файлов
- **Запрос Definition/References**: `Server` → `Indexer` → `Storage.Find*`
- **Переименование**: `HandleRename` → `Indexer.GetSymbolAtPosition` + `FindReferences` → `analysis.FindPhpDocEditsForSymbol` → `WorkspaceEdit`
- **Переименование файла**: `HandleWillRenameFiles` → `fileops.HandleFileRename` → `WorkspaceEdit` с изменением namespace

### 2.3 Схема БД

5 таблиц: `symbols`, `usages`, `inheritance`, `implementations`, `file_state`.
Версионирование через `PRAGMA user_version` — при несоответствии БД пересоздаётся.
Индексы дропаются перед массовой загрузкой и создаются снова — правильная оптимизация.

---

## 3. Сильные стороны

### 3.1 Архитектурные решения

- **Разделение ответственности** соблюдено: Server не лезет напрямую в БД, Indexer оборачивает Storage.
- **Dependency Injection**: Server, Indexer и Manager получают зависимости явно, без глобального состояния.
- **Thread safety**: `sync.RWMutex` для документов, атомарные счётчики для прогресса, `sync.Once` для `indexingReady`.
- **Manager** поддерживает два режима multi-root: `perFolder` (отдельная БД на корень) и `shared` (одна общая БД). Прогресс-бар объединяет минимальный процент по всем корням.
- **Батчевые вставки** с учётом лимита SQLite (999 переменных) — грамотно реализовано в `execBatchedInsert`.
- **WAL-оптимизации**: drop/create indexes вокруг массовой индексации, `PRAGMA wal_checkpoint(TRUNCATE)` в правильных местах.
- **Инкрементальная индексация**: сравнение `mtime_ns + size` через `BatchCheckFilesUpToDate` — один батч-запрос на 500 файлов вместо N запросов.

### 3.2 Анализ кода

- Tree-sitter обеспечивает точный AST-парсинг PHP, включая вложенные namespace.
- PHPDoc-ссылки индексируются отдельно (`ExtractPhpDocUsageSymbols`).
- PSR-4 кэш (`PSR4Cache`) корректно инвалидируется по mtime `composer.json`.
- Code lens показывает нарушения PSR-4 с кнопкой исправления прямо в редакторе.

### 3.3 Тестирование

- Обширное покрытие операций переименования: `rename_test.go` (21KB), `rename_namespace_test.go` (26KB), `move_class_test.go` (34KB), `fileops_rename_test.go` (64KB).
- Тесты для хранилища (`storage_test.go`, 18KB), конфига, ошибок, logger, URI-утилит.
- Используются table-driven тесты и тестовые хелперы.

### 3.4 Наблюдаемость

- Встроенное профилирование через `PHP_LSP_PROFILE=true` — детальные проценты по фазам (walk/stat/read/parse/extract/db).
- `PerformanceMetrics` в fileops — хронометраж и delta памяти для code action операций.
- Прогресс-отчёты в LSP через `WorkDoneProgressBegin/Report/End`.

---

## 4. Проблемы и замечания

### 4.1 Критические / Баги

#### `GetIndexer()` возвращает только первый индексер ✅ FIXED

```go
// internal/server/server.go:104
indexers := s.indexerManager.GetAllIndexers()
return indexers[0]
```

В режиме `perFolder` при нескольких workspace-корнях все запросы (Definition, References, Rename) идут **только в первый индексер**. Для файлов из других корней результатов нет. Нужно передавать filePath в `GetIndexerForFile`.

**Статус:** Метод `GetIndexer()` полностью удалён, все handlers используют `GetIndexerForFile()`.

#### `filepath.HasPrefix` устарел и содержит известный баг ✅ FIXED

```go
// internal/indexer/manager.go:231
if filepath.HasPrefix(filePath, root) {
```

`filepath.HasPrefix` помечен как устаревший и работает некорректно на case-insensitive файловых системах (macOS, Windows). Нужно `strings.HasPrefix(filePath, root+string(os.PathSeparator)) || filePath == root`.

**Статус:** В текущем коде используется `filepath.Rel(root, filePath)` с проверкой `!strings.HasPrefix(rel, "..")`, что корректнее.

#### `getUsageAtPosition` обходит Storage API ✅ FIXED

```go
// internal/indexer/indexer.go:1046-1053
rows, err := i.storage.DB().Query(query, filePath)
```

Indexer напрямую строит SQL-запрос через `storage.DB()`. Нарушение инкапсуляции — запрос должен быть в Storage.

**Статус:** Теперь вызывает `i.storage.FindUsageAtPosition(filePath, line+1, column+1)`, использует Storage API.

### 4.2 Потенциальные проблемы производительности

#### `parseSkipPathSubstrings()`, `parseMaxFileSizeBytes()`, `parsePerFileIndexLogEnabled()` вызываются на каждый файл ✅ FIXED

```go
// internal/indexer/indexer.go:476-477
maxSize := parseMaxFileSizeBytes()
if (maxSize > 0 && size > maxSize) || shouldIgnoreFilePath(st.path) {
```

`parseSkipPathSubstrings()` внутри `shouldIgnoreFilePath()` читает env-переменную и разбивает строку при каждом вызове. При 100k файлов это заметно. Нужно кэшировать в `IndexerConfig` или поле структуры при создании.

**Статус:** Значения закэшированы в `IndexerConfig` при инициализации (skipPaths, maxFileSize, perFileIndexLog).

#### `runtime.ReadMemStats` в hot-path ✅ FIXED

```go
// internal/fileops/fileops.go:44
runtime.ReadMemStats(&memBefore)
```

`ReadMemStats` вызывает stop-the-world. Он обёрнут в `PerformanceMetrics` и используется для каждой code action операции. Следует убрать из production-пути или сделать опциональным.

**Статус:** Уже реализовано условно через `perfMetricsEnabled()` - вызывается только при `PHP_LSP_PROFILE=true`. В production без этой переменной статистика не собирается.

#### `indexedFiles` map неограниченно растёт ✅ FIXED

```go
i.indexedFiles[filePath] = true
```

Карта хранит все проиндексированные файлы и никогда не очищается (кроме `ReindexAll`). На большом проекте это лишнее потребление памяти.

### 4.3 Устаревший код

#### `ioutil.ReadFile` (deprecated с Go 1.16) ✅ FIXED

```go
// internal/indexer/indexer.go:682, 786
content, err = ioutil.ReadFile(filePath)
```

Нужно заменить на `os.ReadFile`.

**Статус:** Не найдено в коде, уже используется `os.ReadFile`.

#### Метод `worker()` помечен как deprecated, но присутствует ✅ FIXED

```go
// internal/indexer/indexer.go:509
// Deprecated legacy worker using fileQueue. Kept to avoid invasive changes.
func (i *Indexer) worker() {
```

`fileQueue` больше нигде не используется в новом flow. Мёртвый код стоит удалить.

### 4.4 Непоследовательность стиля

#### Смешение `log.Printf` и `logger.*`

В `indexer.go`, `manager.go`, `storage.go`, `codelens.go` вперемешку используются `log.Printf` (стандартная библиотека) и `logger.Info/Error` (структурированный логгер). Нужно унифицировать.

#### Комментарии в schema.sql на русском языке

```sql
-- Например: "User" или "App\Models\User"
-- Таблица наследования (критична для Inheritance/Implementation)
```

Код на английском, SQL-комментарии на русском. Нужно перевести.

#### Русские комментарии в Go-коде

```go
// internal/store/storage.go:469
// Используем map для дедупликации usage
// Очищаем set для следующего батча
```

Несколько комментариев внутри `indexSymbolsTx` на русском. Нарушает единообразие.

### 4.5 Архитектурные замечания

#### Глобальный code lens кэш

```go
// internal/lsp/codelens.go:26-28
var (
    codeLensCacheMu sync.Mutex
    codeLensCache   = map[string]*codeLensCacheEntry{}
)
```

Package-level глобальная переменная. При нескольких серверных экземплярах (тесты, будущие сценарии) кэш будет общим. Стоит перенести в структуру.

#### `fileops.go` — 72KB в одном файле

Пакет `internal/fileops` содержит всю логику PSR-4 рефакторинга, перемещения классов, переименования namespace, PSR4Cache и PerformanceMetrics в одном файле. Рефакторинг в несколько файлов улучшит читаемость.

#### Отсутствует README.md ✅ FIXED

Есть `ARCHITECTURE.md` и `CONTRIBUTING.md`, но нет общего `README.md` для пользователей (установка, конфигурация, функциональность).

**Статус:** README.md существует в проекте.

### 4.6 Мелкие замечания

- `Server.InitializeIndexer` содержит пустую ветку с комментарием `// Note: This depends on the GLSP library implementation` — недоделанная функциональность.
- `getRootPath` вручную парсит `file://` URI вместо использования `util.URIToPath`.
- `SymbolInfo` дублирует часть полей `analysis.Symbol` — можно рассмотреть общий тип или embedding.
- Третий цикл в `invalidateDependentCodeLensCache` (`codelens_cache.go:143–157`) ищет прямые подклассы через `FindReferences` + проверку `refSym.ParentName == sym.Name`. Эта логика дублирует предшествующий вызов `FindChildren`. Либо цикл избыточен, либо его назначение необходимо задокументировать комментарием.

---

## 5. Состояние текущей ветки (`initial-refactoring`)

Ветка активно развивается. Последние 5 коммитов изменили 18 файлов (+641/-204 строк):

| Изменение | Файл |
|-----------|------|
| Bugfix: показ ссылок | `indexer.go` |
| Прогресс для multi-root | `manager.go` |
| Оптимизация code action (~300ms → ~4ms) | `codeaction.go` |
| Debug-метрики | `metrics.go`, `fileops.go` |
| Расширение тестов | `storage_test.go`, `extractor_test.go` |

---

## 6. Итог

| Категория | Оценка |
|-----------|--------|
| Архитектура | ✅ Хорошо спроектирована |
| Thread safety | ✅ Корректно реализована |
| Производительность | ⚠️ Есть hot-path проблемы |
| Корректность (multi-root) | ✅ Исправлено |
| Тестирование | ✅ Хорошее покрытие |
| Код-стиль | ⚠️ Непоследовательность (log/logger, lang) |
| Документация | ✅ README добавлен |

### Приоритеты для исправления

1. **[Средний]** Убрать/сделать опциональным `runtime.ReadMemStats` в production-пути.
2. **[Средний]** Решить проблему с `indexedFiles` map неограниченным ростом.
3. **[Низкий]** Удалить устаревший `worker()` и `fileQueue`.
4. **[Низкий]** Унифицировать логирование (`log.Printf` → `logger.*`).
5. **[Низкий]** Перевести комментарии в schema.sql на английский.
6. **[Низкий]** Перевести русские комментарии в Go-коде на английский.
7. **[Низкий]** Перенести глобальный code lens кэш в структуру.
8. **[Низкий]** Разбить fileops.go на несколько файлов.
9. **[Низкий]** Реализовать пустую ветку в Server.InitializeIndexer.
10. **[Низкий]** Заменить ручной парсинг file:// URI в getRootPath на util.URIToPath.
11. **[Низкий]** Рассмотреть объединение SymbolInfo и analysis.Symbol.

# Обзор проекта PHP Etymon (php-lsp)

> Дата: 2026-03-25
> Ветка: `initial-refactoring`

---

## 1. Общее описание

**PHP Etymon** — LSP-сервер для PHP, написанный на Go. Предоставляет навигацию по коду: переход к определению, поиск ссылок, переименование символов, рефакторинг пространств имён при файловых операциях.

**Стек:**
- Go 1.26 (go.mod; версия не существует, см. проблемы)
- `github.com/tliron/glsp` — реализация LSP-протокола
- `github.com/tree-sitter/go-tree-sitter` + `tree-sitter-php` — парсинг PHP
- `github.com/mattn/go-sqlite3` — хранилище индекса
- SQLite WAL-mode для параллельных чтений

---

## 2. Архитектура

### 2.1 Слои

```
cmd/php-etymon/main.go
    └── internal/server/        ← LSP-обработчики, жизненный цикл
        ├── internal/indexer/   ← фоновая индексация (worker pool)
        │   └── internal/store/ ← SQLite (символы, ссылки, наследование)
        ├── pkg/analysis/       ← парсинг PHP через tree-sitter
        ├── internal/fileops/   ← PSR-4 рефакторинг при переименовании
        └── internal/lsp/       ← code lens (PSR-4 нарушения)
```

### 2.2 Поток данных

- **Инициализация**: `HandleInitialize` → `InitializeIndexer` → `Manager.Start()` → фоновый обход файлов
- **Запрос Definition/References**: `Server` → `Indexer` → `Storage.Find*`
- **Переименование**: `HandleRename` → `Indexer.GetSymbolAtPosition` + `FindReferences` → `analysis.FindPhpDocEditsForSymbol` → `WorkspaceEdit`
- **Переименование файла**: `HandleWillRenameFiles` → `fileops.HandleFileRename` → `WorkspaceEdit` с изменением namespace

### 2.3 Схема БД

5 таблиц: `symbols`, `usages`, `inheritance`, `implementations`, `file_state`.
Версионирование через `PRAGMA user_version` — при несоответствии БД пересоздаётся.
Индексы дропаются перед массовой загрузкой и создаются снова — правильная оптимизация.

---

## 3. Сильные стороны

### 3.1 Архитектурные решения

- **Разделение ответственности** соблюдено: Server не лезет напрямую в БД, Indexer оборачивает Storage.
- **Dependency Injection**: Server, Indexer и Manager получают зависимости явно, без глобального состояния.
- **Thread safety**: `sync.RWMutex` для документов, атомарные счётчики для прогресса, `sync.Once` для `indexingReady`.
- **Manager** поддерживает два режима multi-root: `perFolder` (отдельная БД на корень) и `shared` (одна общая БД). Прогресс-бар объединяет минимальный процент по всем корням.
- **Батчевые вставки** с учётом лимита SQLite (999 переменных) — грамотно реализовано в `execBatchedInsert`.
- **WAL-оптимизации**: drop/create indexes вокруг массовой индексации, `PRAGMA wal_checkpoint(TRUNCATE)` в правильных местах.
- **Инкрементальная индексация**: сравнение `mtime_ns + size` через `BatchCheckFilesUpToDate` — один батч-запрос на 500 файлов вместо N запросов.

### 3.2 Анализ кода

- Tree-sitter обеспечивает точный AST-парсинг PHP, включая вложенные namespace.
- PHPDoc-ссылки индексируются отдельно (`ExtractPhpDocUsageSymbols`).
- PSR-4 кэш (`PSR4Cache`) корректно инвалидируется по mtime `composer.json`.
- Code lens показывает нарушения PSR-4 с кнопкой исправления прямо в редакторе.

### 3.3 Тестирование

- Обширное покрытие операций переименования: `rename_test.go` (21KB), `rename_namespace_test.go` (26KB), `move_class_test.go` (34KB), `fileops_rename_test.go` (64KB).
- Тесты для хранилища (`storage_test.go`, 18KB), конфига, ошибок, logger, URI-утилит.
- Используются table-driven тесты и тестовые хелперы.

### 3.4 Наблюдаемость

- Встроенное профилирование через `PHP_LSP_PROFILE=true` — детальные проценты по фазам (walk/stat/read/parse/extract/db).
- `PerformanceMetrics` в fileops — хронометраж и delta памяти для code action операций.
- Прогресс-отчёты в LSP через `WorkDoneProgressBegin/Report/End`.

---

## 4. Проблемы и замечания

### 4.1 Критические / Баги

#### `GetIndexer()` возвращает только первый индексер ✅ FIXED

```go
// internal/server/server.go:104
indexers := s.indexerManager.GetAllIndexers()
return indexers[0]
```

В режиме `perFolder` при нескольких workspace-корнях все запросы (Definition, References, Rename) идут **только в первый индексер**. Для файлов из других корней результатов нет. Нужно передавать filePath в `GetIndexerForFile`.

**Статус:** Метод `GetIndexer()` полностью удалён, все handlers используют `GetIndexerForFile()`.

#### `filepath.HasPrefix` устарел и содержит известный баг ✅ FIXED

```go
// internal/indexer/manager.go:231
if filepath.HasPrefix(filePath, root) {
```

`filepath.HasPrefix` помечен как устаревший и работает некорректно на case-insensitive файловых системах (macOS, Windows). Нужно `strings.HasPrefix(filePath, root+string(os.PathSeparator)) || filePath == root`.

**Статус:** В текущем коде используется `filepath.Rel(root, filePath)` с проверкой `!strings.HasPrefix(rel, "..")`, что корректнее.

#### `getUsageAtPosition` обходит Storage API ✅ FIXED

```go
// internal/indexer/indexer.go:1046-1053
rows, err := i.storage.DB().Query(query, filePath)
```

Indexer напрямую строит SQL-запрос через `storage.DB()`. Нарушение инкапсуляции — запрос должен быть в Storage.

**Статус:** Теперь вызывает `i.storage.FindUsageAtPosition(filePath, line+1, column+1)`, использует Storage API.

### 4.2 Потенциальные проблемы производительности

#### `parseSkipPathSubstrings()`, `parseMaxFileSizeBytes()`, `parsePerFileIndexLogEnabled()` вызываются на каждый файл ✅ FIXED

```go
// internal/indexer/indexer.go:476-477
maxSize := parseMaxFileSizeBytes()
if (maxSize > 0 && size > maxSize) || shouldIgnoreFilePath(st.path) {
```

`parseSkipPathSubstrings()` внутри `shouldIgnoreFilePath()` читает env-переменную и разбивает строку при каждом вызове. При 100k файлов это заметно. Нужно кэшировать в `IndexerConfig` или поле структуры при создании.

**Статус:** Значения закэшированы в `IndexerConfig` при инициализации (skipPaths, maxFileSize, perFileIndexLog).

#### `runtime.ReadMemStats` в hot-path ✅ FIXED

```go
// internal/fileops/fileops.go:44
runtime.ReadMemStats(&memBefore)
```

`ReadMemStats` вызывает stop-the-world. Он обёрнут в `PerformanceMetrics` и используется для каждой code action операции. Следует убрать из production-пути или сделать опциональным.

**Статус:** Уже реализовано условно через `perfMetricsEnabled()` - вызывается только при `PHP_LSP_PROFILE=true`. В production без этой переменной статистика не собирается.

#### `indexedFiles` map неограниченно растёт ✅ FIXED

```go
i.indexedFiles[filePath] = true
```

Карта хранит все проиндексированные файлы и никогда не очищается (кроме `ReindexAll`). На большом проекте это лишнее потребление памяти.

### 4.3 Устаревший код

#### `ioutil.ReadFile` (deprecated с Go 1.16) ✅ FIXED

```go
// internal/indexer/indexer.go:682, 786
content, err = ioutil.ReadFile(filePath)
```

Нужно заменить на `os.ReadFile`.

**Статус:** Не найдено в коде, уже используется `os.ReadFile`.

#### Метод `worker()` помечен как deprecated, но присутствует

```go
// internal/indexer/indexer.go:509
// Deprecated legacy worker using fileQueue. Kept to avoid invasive changes.
func (i *Indexer) worker() {
```

`fileQueue` больше нигде не используется в новом flow. Мёртвый код стоит удалить.

### 4.4 Непоследовательность стиля

#### Смешение `log.Printf` и `logger.*`

В `indexer.go`, `manager.go`, `storage.go`, `codelens.go` вперемешку используются `log.Printf` (стандартная библиотека) и `logger.Info/Error` (структурированный логгер). Нужно унифицировать.

#### Комментарии в schema.sql на русском языке

```sql
-- Например: "User" или "App\Models\User"
-- Таблица наследования (критична для Inheritance/Implementation)
```

Код на английском, SQL-комментарии на русском. Нужно перевести.

#### Русские комментарии в Go-коде

```go
// internal/store/storage.go:469
// Используем map для дедупликации usage
// Очищаем set для следующего батча
```

Несколько комментариев внутри `indexSymbolsTx` на русском. Нарушает единообразие.

### 4.5 Архитектурные замечания

#### Глобальный code lens кэш

```go
// internal/lsp/codelens.go:26-28
var (
    codeLensCacheMu sync.Mutex
    codeLensCache   = map[string]*codeLensCacheEntry{}
)
```

Package-level глобальная переменная. При нескольких серверных экземплярах (тесты, будущие сценарии) кэш будет общим. Стоит перенести в структуру.

#### `fileops.go` — 72KB в одном файле

Пакет `internal/fileops` содержит всю логику PSR-4 рефакторинга, перемещения классов, переименования namespace, PSR4Cache и PerformanceMetrics в одном файле. Рефакторинг в несколько файлов улучшит читаемость.

#### Отсутствует README.md ✅ FIXED

Есть `ARCHITECTURE.md` и `CONTRIBUTING.md`, но нет общего `README.md` для пользователей (установка, конфигурация, функциональность).

**Статус:** README.md существует в проекте.

### 4.6 Мелкие замечания

- `Server.InitializeIndexer` содержит пустую ветку с комментарием `// Note: This depends on the GLSP library implementation` — недоделанная функциональность.
- `getRootPath` вручную парсит `file://` URI вместо использования `util.URIToPath`.
- `SymbolInfo` дублирует часть полей `analysis.Symbol` — можно рассмотреть общий тип или embedding.
- Третий цикл в `invalidateDependentCodeLensCache` (`codelens_cache.go:143–157`) ищет прямые подклассы через `FindReferences` + проверку `refSym.ParentName == sym.Name`. Эта логика дублирует предшествующий вызов `FindChildren`. Либо цикл избыточен, либо его назначение необходимо задокументировать комментарием.

---

## 5. Состояние текущей ветки (`initial-refactoring`)

Ветка активно развивается. Последние 5 коммитов изменили 18 файлов (+641/-204 строк):

| Изменение | Файл |
|-----------|------|
| Bugfix: показ ссылок | `indexer.go` |
| Прогресс для multi-root | `manager.go` |
| Оптимизация code action (~300ms → ~4ms) | `codeaction.go` |
| Debug-метрики | `metrics.go`, `fileops.go` |
| Расширение тестов | `storage_test.go`, `extractor_test.go` |

---

## 6. Итог

| Категория | Оценка |
|-----------|--------|
| Архитектура | ✅ Хорошо спроектирована |
| Thread safety | ✅ Корректно реализована |
| Производительность | ✅ Оптимизировано (ReadMemStats опционально) |
| Корректность (multi-root) | ✅ Исправлено |
| Тестирование | ✅ Хорошее покрытие |
| Код-стиль | ⚠️ Непоследовательность (log/logger, lang) |
| Документация | ✅ README добавлен |

### Приоритеты для исправления

1. **[Средний]** Решить проблему с `indexedFiles` map неограниченным ростом.
2. **[Низкий]** Удалить устаревший `worker()` и `fileQueue`.
3. **[Низкий]** Унифицировать логирование (`log.Printf` → `logger.*`).
4. **[Низкий]** Перевести комментарии в schema.sql на английский.
5. **[Низкий]** Перевести русские комментарии в Go-коде на английский.
6. **[Низкий]** Перенести глобальный code lens кэш в структуру.
7. **[Низкий]** Разбить fileops.go на несколько файлов.
8. **[Низкий]** Реализовать пустую ветку в Server.InitializeIndexer.
9. **[Низкий]** Заменить ручной парсинг file:// URI в getRootPath на util.URIToPath.
10. **[Низкий]** Рассмотреть объединение SymbolInfo и analysis.Symbol.
