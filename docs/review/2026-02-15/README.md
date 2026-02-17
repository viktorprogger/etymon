# Code Review — 2026-02-15

Обзор изменений в PHP LSP, связанных с организацией импортов при перемещении классов.

## Найденные проблемы

### Высокий приоритет
1. **[01-unsafe-import-deletion.md](./01-unsafe-import-deletion.md)** — Небезопасное удаление импортов в `organizeUsesForMovedFile`
2. **[02-insertion-offset-group-use.md](./02-insertion-offset-group-use.md)** — Неправильная точка вставки при наличии только групповых импортов
3. **[03-treesitter-node-kind-mismatch.md](./03-treesitter-node-kind-mismatch.md)** — Несоответствие имён узлов tree-sitter в `ExtractUnqualifiedNamesWithKind`
4. **[05-extractunqualifiednames-overbroad.md](./05-extractunqualifiednames-overbroad.md)** — Слишком широкий экстрактор `ExtractUnqualifiedNames`

### Средний приоритет
5. **[04-group-use-simple-use-mismatch.md](./04-group-use-simple-use-mismatch.md)** — Несоответствие логики групповых и простых импортов
6. **[06-use-kind-substring-detection.md](./06-use-kind-substring-detection.md)** — Определение вида use-декларации через подстроку
7. **[08-test-assertions-brittle.md](./08-test-assertions-brittle.md)** — Хрупкие тестовые утверждения

### Низкий приоритет
8. **[07-storage-like-query.md](./07-storage-like-query.md)** — Запрос LIKE в `FindClassLikeSymbolsByShortName`

## Рекомендации по исправлению

### Немедленно (критично для функциональности)
- Отключить автоматическое удаление импортов в `organizeUsesForMovedFile`
- Исправить `FindUseInsertionOffset` для учёта групповых импортов
- Проверить и исправить имена узлов tree-sitter

### В ближайшее время
- Унифицировать обработку групповых и простых импортов
- Улучшить определение контекста использования имён
- Исправить тесты для большей стабильности

## Общие замечания

- Код в целом хорошо структурирован
- Тесты покрывают основные сценарии, но нуждаются в уточнении
- Рекомендуется добавить интеграционные тесты для move-case операции

## Процесс проверки

Перед слиянием изменений рекомендуется:
1. Запустить все тесты с последней версией tree-sitter-php
2. Проверить работу move-class на реальных проектах
3. Убедиться, что не удаляются нужные импорты
