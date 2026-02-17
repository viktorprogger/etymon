# Проблема: Несоответствие имён узлов tree-sitter в ExtractUnqualifiedNamesWithKind

**Файл:** `pkg/analysis/extractor.go`, функция `ExtractUnqualifiedNamesWithKind`

## Описание

Функция использует конкретные имена узлов AST для определения контекста использования имён, но эти имена могут не соответствовать реальной грамматике tree-sitter-php.

## Проблема

Используемые имена узлов:
- `function_call_expression`
- `object_creation_expression`
- `class_constant_access_expression`
- `scoped_call_expression`
- `scoped_property_access_expression`
- `echo_statement`

Эти имена могут отличаться от фактических в `tree-sitter-php v0.24.2`.

### Последствия
- Неправильное определение типа использования (класс/функция/константа)
- Пропуск нужных импортов
- Добавление неверных импортов
- Тесты могут падать при обновлении грамматики

## Пример проверки

```go
func TestPrintASTNodeKinds(t *testing.T) {
    content := `<?php
    new Foo();
    foo();
    echo BAR;
    Foo::method();
    Foo::$prop;
    Foo::CONSTANT;
    `
    
    doc, err := Parse(context.Background(), []byte(content), "")
    assert.NoError(t, err)
    defer doc.Tree.Close()
    
    var walk func(n *treesitter.Node, depth int)
    walk = func(n *treesitter.Node, depth int) {
        if n != nil {
            fmt.Printf("%s%s\n", strings.Repeat("  ", depth), n.Kind())
            for i := uint(0); i < n.NamedChildCount(); i++ {
                walk(n.NamedChild(i), depth+1)
            }
        }
    }
    walk(doc.Tree.RootNode(), 0)
}
```

## Решение

1. **Валидация**: Запустить тест выше и проверить реальные имена узлов
2. **Адаптация**: Обновить имена в `switch` секции функции
3. **Fallback**: Добавить обработку неизвестных узлов с логированием

```go
switch parent.Kind() {
case "object_creation_expression": // проверить реальное имя
    add(text, UseKindClass)
case "function_call_expression": // проверить реальное имя
    add(text, UseKindFunction)
// ... другие случаи
default:
    // Логировать неизвестные узлы для отладки
    if text != "" {
        log.Printf("Unknown parent kind for name %s: %s", text, parent.Kind())
    }
}
```

## Вероятные проблемы

- `class_constant_access_expression` → может быть `scoped_call_expression` или другое
- `scoped_property_access_expression` → может не существовать
- `echo_statement` → может быть `echo_statement` или вложено в другие конструкции

## Приоритет
**Высокий** — критично влияет на корректность работы автоимпортов.
