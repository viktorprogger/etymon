# Проблема: Неправильная точка вставки при наличии только групповых импортов

**Файл:** `pkg/analysis/extractor.go`, функция `FindUseInsertionOffset`

## Описание

Функция `FindUseInsertionOffset` определяет позицию для вставки новых `use`-выражений, но учитывает только простые импорты.

## Проблема

Когда в файле есть **только групповые импорты**, функция:
1. Находит 0 простых импортов через `FindSimpleUseDeclarations`
2. Возвращает смещение после `namespace` (или 0)
3. Новые импорты вставляются **перед** существующим блоком групповых импортов

### Пример

```php
<?php
namespace App;

use Some\Ns\{Foo, Bar};
// <-- сюда вставятся новые простые use (неправильно)

class Test {}
```

## Последствия
- Нарушение порядка импортов
- Неожиданное форматирование кода
- Потенциальные конфликты с линтерами/форматтерами

## Решение

Изменить `FindUseInsertionOffset` для учёта всех `namespace_use_declaration`:

```go
func FindUseInsertionOffset(content []byte) int {
    if len(content) == 0 {
        return 0
    }

    // Найти все use-декларации (простые и групповые)
    doc, err := Parse(context.Background(), content, "")
    if err != nil || doc == nil || doc.Tree == nil {
        return 0
    }
    defer doc.Tree.Close()

    root := doc.Tree.RootNode()
    if root == nil {
        return 0
    }

    var lastEnd int
    var walk func(n *treesitter.Node)
    walk = func(n *treesitter.Node) {
        if n == nil {
            return
        }
        if n.Kind() == "namespace_use_declaration" {
            r := n.Range()
            end := int(r.EndByte)
            if end > lastEnd {
                lastEnd = end
            }
        }
        for i := uint(0); i < n.NamedChildCount(); i++ {
            walk(n.NamedChild(i))
        }
    }

    walk(root)
    
    if lastEnd > 0 {
        return lastEnd
    }

    // Fallback к текущей логике с namespace
    start, end, ok := ExtractNamespaceNameByteRange(content)
    if ok && end >= 0 && end <= len(content) {
        off := end
        for off < len(content) {
            b := content[off]
            if b == '\n' {
                off++
                break
            }
            if b == '\r' {
                off++
                continue
            }
            off++
        }
        return off
    }

    return 0
}
```

## Приоритет
**Высокий** — нарушает ожидаемое форматирование кода.
