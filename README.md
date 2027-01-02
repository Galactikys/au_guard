# au_guard — лабораторные работы по СЯТП

Липухин Михаил Сергеевич, группа КЕ-23-02.

## Лабораторные работы по Go

| ЛР | Тема | Материалы | Код |
| --- | --- | --- | --- |
| 1 | Воспроизводимое окружение Go в ОС Альт | [Данные стенда](https://github.com/Galactikys/go_lab1_sytp/tree/9d42229357be4a341201bf14d6fe84861c29e7df/evidence) | [ЛР1](https://github.com/Galactikys/go_lab1_sytp/tree/9d42229357be4a341201bf14d6fe84861c29e7df) |
| 2 | Модульная архитектура, интерфейсы и обработка ошибок | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab02/evidence/lab02) | [lab02](https://github.com/Galactikys/au_guard/tree/lab02) |
| 3 | Потоковый CLI для событий JSONL | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab03/evidence/lab03) | [lab03](https://github.com/Galactikys/au_guard/tree/lab03) |
| 4 | Ограниченный конкурентный конвейер | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab04/evidence/lab04) | [lab04](https://github.com/Galactikys/au_guard/tree/lab04) |
| 5 | Гонки, зависания и штатная остановка | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab05/evidence/lab05) | [lab05](https://github.com/Galactikys/au_guard/tree/lab05) |
| 6 | Безопасное чтение и атомарная запись файлов | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab06/evidence/lab06) | [lab06](https://github.com/Galactikys/au_guard/tree/lab06) |
| 7 | Безопасный запуск внешнего процесса | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab07/evidence/lab07) | [lab07](https://github.com/Galactikys/au_guard/tree/lab07) |
| 8 | Защищённый HTTP API для приёма событий | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab08/evidence/lab08) | [lab08](https://github.com/Galactikys/au_guard/tree/lab08) |
| 9 | Аутентификация, роли и подтверждение опасных действий | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab09/evidence/lab09) | [lab09](https://github.com/Galactikys/au_guard/tree/lab09) |
| 10 | SQLite, транзакции и долговременный аудит | [Результаты проверки](https://github.com/Galactikys/au_guard/tree/lab10/evidence/lab10) | [lab10](https://github.com/Galactikys/au_guard/tree/lab10) |

## Проверка проекта

Из корня проекта запустите `bash scripts/check.sh`.

## Локальный запуск ЛР10

Для сборки нужны CGO и GCC. При первой настройке загрузите зависимость командой `go mod download` и создайте токены один раз через `go run ./cmd/au-guard token init --out-dir "$HOME/.config/au_guard"`.

```bash
mkdir -p -m 700 var
mkdir -p var/artifacts
go run ./cmd/au-guard migrate --dry-run --db ./var/state.db
go run ./cmd/au-guard serve --addr 127.0.0.1:8080 --artifact-root ./var/artifacts --db ./var/state.db --tokens-file "$HOME/.config/au_guard/tokens.json"
```

Перед отметкой проверки отправьте событие в `/v1/events`. Для повтора `mark_reviewed` передавайте тот же заголовок `Idempotency-Key` от того же оператора с теми же аргументами. Сервер вернёт сохранённый ответ с `Idempotency-Replayed: true`.

Автоматическое удаление событий отключено. Аудит сохраняется, а записи проверки связаны с событиями внешними ключами.
