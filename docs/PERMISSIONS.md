# Матрица доступа

Выдавайте минимальный доступ на чтение к выбранным ресурсам. У каждого профиля проверяйте видимость отдельно. Ограничения организации, SSO и одобрение токена могут сужать охват. Конкретные разрешения зависят от типа токена и конечной точки. Сверяйте их с [матрицей GitHub REST](https://docs.github.com/en/rest/authentication/permissions-required-for-fine-grained-personal-access-tokens).

| Операция | Что должно быть доступно |
| --- | --- |
| inventory public | Общедоступные репозитории и видимые членства. Токен не передаётся |
| inventory auth, doctor, plan | Профиль, Metadata выбранных репозиториев и видимые организации |
| snapshot | HTTPS Git через системный credential helper |
| backup | Чтение Contents, Git, wiki и LFS выбранного репозитория. Используется профиль из плана |
| --metadata | Issues, Pull requests, Discussions, Contents для релизов. Для [обсуждений](https://docs.github.com/en/graphql/guides/using-the-graphql-api-for-discussions) и веток ревью нужен доступ GraphQL |
| --accounts | Профиль, звёзды, подписки, [Gists](https://docs.github.com/en/rest/gists/gists), Projects, доступ к спискам участников и правилам. Защита веток может требовать чтения Administration |
| --orgs | Разрешение самой организации на экспорт, видимость [команд и участников](https://docs.github.com/en/rest/teams/teams), правил и [Projects](https://docs.github.com/en/issues/planning-and-tracking-with-projects/automating-your-project/using-the-api-to-manage-projects) |
| --runs, --logs, --artifacts | Чтение [Actions](https://docs.github.com/en/rest/actions/artifacts), пока файлы доступны |
| --pages | Чтение [Pages](https://docs.github.com/en/rest/pages/pages) для источника и Actions для доступных артефактов сборки |
| --packages, --images | Чтение [Packages](https://docs.github.com/en/rest/packages/packages), разрешение загрузки в npm или [GHCR](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry) для нужных пакетов |
| resume | Те же профили и разрешения, которые требовались для незавершённых операций |
| verify, compare, restore | Только локальное чтение архива. Для restore также запись в родительский каталог нового проекта |

Права записи в GitHub для штатного резервного копирования не требуются. Не добавляйте токены в JSON, plist, cron, аргументы процесса и журналы. Успешный запуск не доказывает видимость всех ресурсов. Проверяйте coverage.json и список пропусков metadata/missing.jsonl.
