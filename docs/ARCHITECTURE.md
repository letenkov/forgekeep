# Архитектура Forgekeep

## Текущее состояние

В cmd/forgekeep находятся CLI, адаптер инвентаризации schema 1 и создание независимых зеркал. Клиент REST вынесен в internal/github, сбор данных и профили в internal/discovery, агрегация и оценка объёма в internal/plan. Формат плана описан в [PLAN.md](PLAN.md). Код запускает системный Git. Список хранит ID, full_name, флаги private, fork, archived и источники seen_by. У организаций без видимых репозиториев остаётся запись в accounts[].organizations. Один ID занимает одно место в списке. Данные разных пользователей могут иметь разную полноту.

`internal/gitstore` обновляет зеркала и создаёт Git bundle, internal/vault управляет запусками и проверяет целостность. [Формат хранилища](VAULT.md) хранит индекс LFS внутри refs.json.

`internal/export` получает данные через REST и GraphQL. Индекс файлов релизов находится в metadata/assets.jsonl. Формат и правила полной сверки описаны в [METADATA.md](METADATA.md).

При экспорте данных аккаунтов и организаций `internal/export` обходит каждый профиль отдельно после сохранения репозиториев. Для сравнения прав данные аккаунтов и организаций объединены в records.jsonl с указанием профиля и области доступа. В coverage.json хранится [отчёт об охвате](ACCOUNTS.md). Оба файла и связанные объекты проверяются локально.

## Структура исходного кода

| Каталог | Обязанности |
|---|---|
| cmd/forgekeep | Аргументы, сигналы, коды завершения |
| internal/github | REST, GraphQL, страницы, лимиты, проверка личности |
| internal/discovery | Профили, проверка личности, получение репозиториев и организаций |
| internal/plan | Фильтры, объединение по ID, оценка объёма и выбор источников |
| internal/gitstore | Зеркала, наборы Git bundle, LFS, wiki |
| internal/export | Экспорт ресурсов GitHub по типам |
| internal/vault | Манифесты, блокировки, контрольные суммы, журнал |
| internal/restore | Проверки и локальное восстановление |
| examples | Примеры конфигурации и расписаний |

## Хранилище вне репозитория

```text
vault/
  format.json
  cache/github.com/<repo-id>/mirror.git/
  objects/sha256/<prefix>/<digest>
  runs/<utc>-<suffix>/
    plan.json
    plan.sha256
    journal.jsonl
    records.jsonl
    coverage.json
    repos/<repo-id>/
      repo.json
      refs.json
      git.bundle
      wiki.bundle
      metadata/
        summary.json
        <kind>.jsonl
    manifest.json
    checksums.sha256
    COMPLETE
```

Схема показывает запуск со всеми видами экспорта. Git bundle создаётся для непустого зеркала. Состояние пустого репозитория, символический HEAD и индекс LFS записываются в refs.json. Файлы records.jsonl и coverage.json появляются только при выборе дополнительных экспортов. Каталог metadata создаётся при выгрузке данных репозитория.

Кеш можно пересоздать. Удаление ветки на GitHub меняет следующий снимок, предыдущий остаётся восстанавливаемым. Объекты LFS и бинарные вложения хранятся по SHA-256 и могут использоваться несколькими запусками. При переносе копируйте весь каталог objects вместе с format.json и выбранным запуском. Подробнее в [описании хранилища](VAULT.md).

Состояния ресурса — saved, empty, unavailable, failed, excluded, unsupported. Обязательные ресурсы со статусами unavailable, failed или unsupported исключают COMPLETE. Для необязательных потерь выводить предупреждение и счётчики. 404 может означать отсутствие прав. Записывать время начала и конца каждого экспорта. Git и API читаются в разные моменты. Глобальная транзакционная согласованность не гарантируется.

## Границы восстановления

| Данные | Цель |
|---|---|
| Git, wiki, LFS | Проверяемое локальное восстановление истории и файлов |
| Issues, PR, обсуждения, доски, команды, правила | Читаемый архив со связями, без гарантии повторного создания исходных ID, авторства и дат |
| Релизы, файлы, доступные артефакты | Выгрузка с размером и хешем, явные пропуски для недоступных файлов |
| Секреты, закрытые ключи, истёкшие артефакты, удалённые до первого запуска данные | Значения не обещать и не пытаться обходить ограничения доступа |

## Документация GitHub

- [Git, Git LFS, wiki и ограничения архивов](https://docs.github.com/en/repositories/archiving-a-github-repository/backing-up-a-repository)
- [Репозитории пользователя](https://docs.github.com/en/rest/repos/repos#list-repositories-for-the-authenticated-user)
- [Организации](https://docs.github.com/en/rest/orgs/orgs#list-organizations-for-the-authenticated-user)
- [Projects API](https://docs.github.com/en/issues/planning-and-tracking-with-projects/automating-your-project/using-the-api-to-manage-projects)
- [Actions secrets](https://docs.github.com/en/rest/actions/secrets#get-a-repository-secret)

## Чтение архива

internal/restore открывает каталог запуска через автономную проверку internal/vault. Для выбора проекта используется имя из плана, для пути на диске только числовой ID. internal/gitstore импортирует bundle в новый Git-репозиторий и проверяет ссылки и HEAD. Файлы записываются через git cat-file без применения фильтров checkout. Индекс HTML экранирует текст. [Формат результата и сравнения](RESTORE.md).
