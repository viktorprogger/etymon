# Проблема: Хрупкие тестовые утверждения

**Файл:** `pkg/analysis/extractor_test.go`

## Описание

Некоторые тесты содержат утверждения, которые могут быть хрупкими относительно реального поведения PHP или изменений в tree-sitter грамматике.

## Проблемы

### 1. Ожидание импортов локальных функций

**Тест:** `TestExtractUnqualifiedNamesWithKind`, случай "function calls with various contexts"

```go
expected: []UnqualifiedName{
    {Name: "external_func", Kind: UseKindFunction},
    {Name: "global_func", Kind: UseKindFunction},
    {Name: "internal_func", Kind: UseKindFunction}, // Проблема
}
```

**Проблема:** `internal_func` объявлен в том же файле и не должен быть кандидатом на импорт.

### 2. echo_statement как константа

**Тест:** `TestExtractUnqualifiedNamesWithKind`, случай "class usage"

```go
echo BAZ; // Ожидается UseKindConstant
```

**Проблема:** `echo` может использоваться с выражениями разных типов, не только константами.

### 3. Порядок в FindUseDeclarations

**Тест:** `TestFindUseDeclarations`

```go
// Ожидается определённый порядок Members
Members: []UseMember{
    {FullName: "Some\\Ns\\Foo", Alias: "Foo"},
    {FullName: "Some\\Ns\\Bar", Alias: "Baz"},
    // ...
}
```

**Проблема:** Порядок обхода AST не гарантирован и может измениться.

### 4. Нормализация диапазонов

**Тест:** `TestFindUseDeclarations`

```go
// Normalize ranges for comparison
for i := range result {
    for j := range result[i].Members {
        result[i].Members[j].Range = [2]int{}
    }
    result[i].Range = [2]int{}
}
```

**Проблема:** Это скрывает потенциальные проблемы с вычислением диапазонов.

## Решения

### 1. Уточнить ожидания для функций

```go
expected: []UnqualifiedName{
    {Name: "external_func", Kind: UseKindFunction},
    {Name: "global_func", Kind: UseKindFunction},
    // Убрать internal_func - он не должен импортироваться
}
```

### 2. Более точные тесты для echo

```go
{
    name: "echo with constants only",
    content: `<?php
    echo FOO;
    echo BAR;
    `,
    expected: []UnqualifiedName{
        {Name: "FOO", Kind: UseKindConstant},
        {Name: "BAR", Kind: UseKindConstant},
    },
},
{
    name: "echo with variables",
    content: `<?php
    echo $var;
    echo "string";
    `,
    expected: []UnqualifiedName{}, // Ничего не должно быть извлечено
}
```

### 3. Стабильный порядок для тестов

```go
// Сортировать результаты перед сравнением
sort.Slice(result, func(i, j int) bool {
    if result[i].FullName != result[j].FullName {
        return result[i].FullName < result[j].FullName
    }
    return result[i].Alias < result[j].Alias
})
```

### 4. Тестировать диапазоны отдельно

```go
func TestUseDeclarationRanges(t *testing.T) {
    content := `<?php use Some\Foo;`
    result := FindUseDeclarations([]byte(content))
    
    if len(result) != 1 {
        t.Fatalf("Expected 1 declaration, got %d", len(result))
    }
    
    decl := result[0]
    if decl.Range[0] >= decl.Range[1] {
        t.Errorf("Invalid range: %v", decl.Range)
    }
    
    expectedText := "use Some\\Foo;"
    // Проверить, что диапазон соответствует тексту
}
```

### 5. Добавить тесты на edge cases

```go
func TestExtractUnqualifiedNamesEdgeCases(t *testing.T) {
    tests := []struct {
        name     string
        content  string
        expected []UnqualifiedName
    }{
        {
            name: "attributes should not be extracted",
            content: `<?php
            #[Some\Attribute]
            class Test {}
            `,
            expected: []UnqualifiedName{}, // Атрибуты не должны импортироваться
        },
        {
            name: "phpdoc types should not be extracted",
            content: `<?php
            /** @var Some\Type $var */
            $var = null;
            `,
            expected: []UnqualifiedName{}, // PHPDoc не в AST
        },
    }
    // ...
}
```

## Приоритет
**Средний** — тесты могут падать при изменениях грамматики, но не влияют на продакшн.
