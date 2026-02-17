# Проблема: Определение вида use-декларации через подстроку

**Файл:** `pkg/analysis/extractor.go`, функция `parseUseDeclaration`

## Описание

Функция определяет тип импорта (class/function/constant) через поиск подстрок в полном тексте узла:
```go
declText := strings.ToLower(strings.TrimSpace(nodeText(useDecl, content)))
if strings.Contains(declText, "use function") {
    kind = UseKindFunction
} else if strings.Contains(declText, "use const") {
    kind = UseKindConstant
}
```

## Проблема

Подстроковый поиск ненадёжен и может дать ложные срабатывания.

### Примеры проблем

1. **Идентификаторы с ключевыми словами:**
```php
use functionLike\Name; // Содержит "function" в идентификаторе
```

2. **Комментарии:**
```php
use Foo\Bar; // use const in comment - может сработать
```

3. **Необычное форматирование:**
```php
use
function
Some\Ns\foo;
```

### Последствия
- Неправильная классификация импортов
- Ошибки в автоимпортах функций/констант
- Сложноотлаживаемые проблемы

## Решение

### Вариант 1: Структурный анализ AST
Проверять наличие конкретных дочерних узлов:
```go
func parseUseDeclaration(useDecl *treesitter.Node, content []byte) *UseDeclaration {
    if useDecl == nil {
        return nil
    }

    kind := UseKindClass
    
    // Проверить наличие function/const токенов
    for i := uint(0); i < useDecl.ChildCount(); i++ {
        child := useDecl.Child(i)
        if child == nil {
            continue
        }
        if child.Kind() == "function" {
            kind = UseKindFunction
            break
        }
        if child.Kind() == "const" {
            kind = UseKindConstant
            break
        }
    }
    
    // ... остальная логика
}
```

### Вариант 2: Проверка префикса
```go
func parseUseDeclaration(useDecl *treesitter.Node, content []byte) *UseDeclaration {
    if useDecl == nil {
        return nil
    }

    r := useDecl.Range()
    start := int(r.StartByte)
    end := int(r.EndByte)
    
    if start >= 0 && end <= len(content) && end > start {
        text := strings.TrimSpace(string(content[start:end]))
        if strings.HasPrefix(text, "use function ") {
            kind = UseKindFunction
        } else if strings.HasPrefix(text, "use const ") {
            kind = UseKindConstant
        }
    }
    
    // ... остальная логика
}
```

### Вариант 3: Регулярное выражение
```go
re := regexp.MustCompile(`^use\s+(function|const)\s+`)
matches := re.FindStringSubmatch(declText)
if len(matches) > 1 {
    switch matches[1] {
    case "function":
        kind = UseKindFunction
    case "const":
        kind = UseKindConstant
    }
}
```

## Приоритет
**Средний** — проблема маловероятна в реальном коде, но может привести к трудноотлаживаемым ошибкам.
