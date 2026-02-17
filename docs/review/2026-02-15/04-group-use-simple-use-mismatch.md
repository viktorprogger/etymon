# Проблема: Несоответствие логики групповых и простых импортов

**Файлы:** `main.go`, `pkg/analysis/extractor.go`

## Описание

Функции `ExtractNamespaceAndAliases` и `FindSimpleUseDeclarations` обрабатывают импорты по-разному:
- `ExtractNamespaceAndAliases` включает псевдонимы из групповых импортов
- `FindSimpleUseDeclarations` полностью игнорирует групповые импорты

## Проблема

В `organizeUsesForMovedFile`:
1. `aliasMap` получается из `ExtractNamespaceAndAliases` (включает групповые)
2. `existingUses` получается из `FindSimpleUseDeclarations` (только простые)
3. При удалении неиспользуемых импортов проверяется только `existingUses`

### Последствия
- Псевдоним из группового импорта может быть отмечен как «используемый»
- Простой импорт с тем же псевдонимом будет удалён
- Форматирование кода становится непоследовательным
- Возможны конфликты с настройками стиля кода

## Пример

```php
<?php
namespace App;

use Some\Ns\{Foo as Bar}; // Групповой импорт
use Another\Bar;           // Простой импорт (будет удалён)

class Test {
    public function method(): Bar {
        return new Bar();
    }
}
```

## Решения

### Вариант 1: Учитывать все импорты
Изменить `FindSimpleUseDeclarations` для возврата всех импортов:
```go
type UseDeclaration struct {
    Kind       UseKind
    IsGroup    bool
    BasePrefix string
    Members    []UseMember
    Range      [2]int
}
```

### Вариант 2: Раздельная обработка
Не удалять простые импорты при наличии групповых с теми же псевдонимами:
```go
hasGroupWithAlias := func(alias string) bool {
    for _, decl := range analysis.FindUseDeclarations(content) {
        if decl.IsGroup {
            for _, m := range decl.Members {
                if m.Alias == alias {
                    return true
                }
            }
        }
    }
    return false
}
```

### Вариант 3: Консервативный подход
Не удалять импорты автоматически при наличии групповых импортов в файле.

## Приоритет
**Средний** — влияет на форматирование, но не ломает функциональность.
