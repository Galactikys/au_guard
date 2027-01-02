# Проверки доступа и подтверждений

| Сценарий | Результат | Проверка |
| --- | --- | --- |
| Нет Authorization | 401 | TestProtectedAPI |
| Повторный или неверный Authorization | 401 | TestProtectedAPI |
| Reader вызывает hash_artifact | 403 | TestProtectedAPI |
| Роль в теле запроса | 400 | TestProtectedAPI |
| Вызов без approval_id | 403 | TestProtectedAPI |
| Повторное исполнение | 409 | TestProtectedAPI |
| Другой оператор | 403 | TestProtectedAPI |
| Изменён resolution_code | 403 | TestProtectedAPI |
| Подтверждение собственным actor ID | 403 | TestApprovalBindings, TestProtectedAPI |
| Истечение двух минут | 410 | TestApprovalBindings, TestExpiredResponse |
| Два одновременных запроса | 200 и 409, одна запись | TestConcurrentConsume, локальный сервер |
| Исполнение после отмены | 409 | TestApprovalBindings, локальный сервер |

[Цикл подтверждения](cycle.txt) · [Тесты](tests.txt) · [Полная проверка](check.txt)
