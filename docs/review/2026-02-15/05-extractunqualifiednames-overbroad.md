# Проблема: Слишком широкий экстрактор ExtractUnqualifiedNames

**Файл:** `pkg/analysis/extractor.go`, функция `ExtractUnqualifiedNames`

## Описание

Функция `ExtractUnqualifiedNames` собирает все узлы `name` не внутри use-деклараций и не в `namespace_definition`, что приводит к включению множества имён, которые не являются кандидатами на импорт.

## Проблема

Функция не фильтрует контексты должным образом:
- Включает имена из объявлений классов/интерфейсов/трейтов
- Не учитывает контекст использования (вызов, создание экземпляра и т.д.)
- Используется в `organizeUsesForMovedFile` для определения неиспользуемых импортов

### Примеры неверного захвата

```php
<?php
namespace App;

class Test { // "Test" будет включен в usedNames
    public function method() {
        $self = new self(); // "self" может быть включен
    }
}

interface InterfaceName { // "InterfaceName" будет включен
}
```

### Последствия
- Ложные срабатывания при определении используемых имён
- Неправильное удаление импортов
- Пропуск реальных неиспользуемых импортов

## Сравнение с ExtractUnqualifiedNamesWithKind

Существует более точная функция `ExtractUnqualifiedNamesWithKind`, которая:
- Учитывает контекст использования
- Различает классы, функции, константы
- Фильтрует объявления

Но в `organizeUsesForMovedFile` используется простая версия.

## Решение

### Вариант 1: Использовать точную функцию
```go
usedNames := analysis.ExtractUnqualifiedNamesWithKind(content)
// Отфильтровать только классы
var classNames []string
for _, name := range usedNames {
    if name.Kind == analysis.UseKindClass {
        classNames = append(classNames, name.Name)
    }
}
```

### Вариант 2: Улучшить фильтрацию
```go
if n.Kind() == "name" {
    parent := n.Parent()
    if parent != nil {
        // Пропускаем объявления
        if parent.Kind() == "class_declaration" ||
           parent.Kind() == "interface_declaration" ||
           parent.Kind() == "trait_declaration" ||
           parent.Kind() == "enum_declaration" {
            goto children
        }
        // Пропускаем self, parent, static
        text := nodeText(n, content)
        if text == "self" || text == "parent" || text == "static" {
            goto children
        }
    }
    add(text)
}
```

### Вариант 3: Отключить удаление импортов
Не использовать `ExtractUnqualifiedNames` для определения неиспользуемых импортов.

## Приоритет
**Высокий** — используется в критически важной логике удаления импортов.
