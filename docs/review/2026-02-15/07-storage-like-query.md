# Проблема: Запрос LIKE в FindClassLikeSymbolsByShortName

**Файл:** `pkg/store/storage.go`, функция `FindClassLikeSymbolsByShortName`

## Описание

Функция использует запрос с `LIKE "%\\shortName"` для поиска символов по короткому имени:
```sql
WHERE (name = ? OR name LIKE ?)
AND kind IN ('class', 'interface', 'trait', 'enum')
```

## Анализ

### Текущая реализация
```go
query := `
    SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
    FROM symbols
    WHERE (name = ? OR name LIKE ?)
    AND kind IN ('class', 'interface', 'trait', 'enum')
    ORDER BY name
`

rows, err := s.db.Query(query, shortName, "%\\"+shortName)
```

### Проблемы

1. **Не привязан к концу строки:** `LIKE "%\\A"` найдёт:
   - `App\A` (ожидаемо)
   - `App\Another` (неожиданно)
   - `Some\Path\A\Extra` (неожиданно)

2. **Специальные символы:** Если в имени символа есть `_` или `%`, они будут интерпретированы как wildcard.

### Примеры

```sql
-- Для shortName = "A"
name = "App\\A"           -- найдётся через =
name LIKE "%\\A"         -- найдёт App\A, Some\Path\A, Another и т.д.
```

## Решения

### Вариант 1: Точный поиск (рекомендуемый)
```go
query := `
    SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
    FROM symbols
    WHERE name = ?
    AND kind IN ('class', 'interface', 'trait', 'enum')
    ORDER BY name
`
```

Или если нужен поиск по последнему сегменту:
```go
query := `
    SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
    FROM symbols
    WHERE name = ? OR name LIKE ? ESCAPE '\\'
    AND kind IN ('class', 'interface', 'trait', 'enum')
    ORDER BY name
`

rows, err := s.db.Query(query, shortName, "%\\"+strings.ReplaceAll(shortName, "_", "\\_")+"\\")
```

### Вариант 2: Использовать SUBSTR
```go
query := `
    SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
    FROM symbols
    WHERE name = ? OR SUBSTR(name, -LENGTH(?)) = ?
    AND kind IN ('class', 'interface', 'trait', 'enum')
    ORDER BY name
`
```

### Вариант 3: Регулярное выражение (SQLite)
```go
query := `
    SELECT id, name, kind, file_path, line, col, end_line, end_col, parent_name
    FROM symbols
    WHERE name = ? OR name REGEXP ?
    AND kind IN ('class', 'interface', 'trait', 'enum')
    ORDER BY name
`

pattern := regexp.QuoteMeta(shortName) + "$"
rows, err := s.db.Query(query, shortName, pattern)
```

## Рекомендация

Использовать точный поиск через `name = ?`, так как:
1. Символы обычно хранятся с полным неймспейсом
2. Поиск по короткому имени нужен только для специфических случаев
3. Избегает ложных срабатываний

## Приоритет
**Низкий** — текущая реализация работает в большинстве случаев, но может давать ложные срабатывания.
