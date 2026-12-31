# Проверки HTTP API

| Запрос | Статус | Ответ |
| --- | --- | --- |
| POST /v1/events с полем `role` | 400 | `bad_json` |
| POST /v1/events с двумя JSON-объектами | 400 | `one_value_required` |
| POST /v1/events с `severity=11` | 422 | `invalid_event` |
| POST /v1/events с телом 1 048 577 байт | 413 | `body_too_large` |
| GET /v1/events | 405 | `method_not_allowed` |
| GET /readyz при ошибке Ping | 503 | `not_ready` |

Первые пять запросов выполнены через curl на 127.0.0.1:8080. Отказ Ping проверен в TestReadinessFailure с тестовой зависимостью.

[HTTP-ответы](http.txt) · [Результаты go test](tests.txt) · [Полная проверка](check.txt)
