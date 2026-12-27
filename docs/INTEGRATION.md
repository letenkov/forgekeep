# Проверка интеграции с GitHub на одном репозитории

## Автономный прогон

Из корня проекта выполните `go test -count=1 -race -run '^TestSelectedRepositoryRecovery$' -v ./cmd/forgekeep`. Тест не требует аккаунта. Он подменяет HTTP-ответы GitHub и адрес удалённого Git-репозитория, использует системный Git и временный каталог.

Тест проверяет doctor и plan, выбор одного приватного проекта из двух, отсутствие тестового секрета в сводках и плане, повторную проверку личности и ID, создание снимка через vault.Execute, verify и restore без токена. Сравниваются HEAD, ветка, тег и байты файла. Доступ через HTTPS и реальные разрешения проверяются отдельно.

## Условия сетевого испытания

Сетевой этап требует отдельного согласования аккаунта и проекта. Выполняйте его только после разрешения. Используйте выделенный аккаунт без членства в организациях и без рабочих данных. Фильтр include применяется после обнаружения доступных репозиториев и не ограничивает запросы к API.

Подготовьте один небольшой приватный репозиторий с синтетическим файлом sample.txt в main и тегом v1. Для первого прогона выберите проект без wiki, LFS, подмодулей и дополнительных веток. Заранее запишите его числовой ID, SHA коммита main и SHA объекта тега из доверенного источника. Сохраните исходный sample.txt отдельно. Во время проверки не меняйте проект.

Потребуются Git, Go, POSIX-оболочка и jq для проверки JSON. Ограничьте доступ чтением Metadata и Contents выбранного проекта по [матрице прав](PERMISSIONS.md). Передайте токен через переменную окружения FORGEKEEP_INTEGRATION_TOKEN из менеджера секретов. Не отправляйте его в чат и не включайте трассировку команд.

## Порядок проверки после согласования

Запускайте команды в отдельной оболочке из корня проекта. Задайте WORK как абсолютный путь к новому каталогу на закрытом диске вне репозитория. Задайте LOGIN, REPO (в формате owner/name), REPO_ID, MAIN_SHA, TAG_SHA и SAMPLE (абсолютный путь к эталонному файлу). Храните результаты команд только в этом закрытом каталоге.

```sh
set -eu
umask 077
: "${WORK:?}" "${LOGIN:?}" "${REPO:?}" "${REPO_ID:?}" "${MAIN_SHA:?}" "${TAG_SHA:?}" "${SAMPLE:?}"
: "${FORGEKEEP_INTEGRATION_TOKEN:?}"
mkdir "$WORK"
go build -o "$WORK/forgekeep" ./cmd/forgekeep
cd "$WORK" || exit 1
jq -n --arg login "$LOGIN" --arg repo "$REPO" \
  '{profiles:[{login:$login,mode:"auth",token_env:"FORGEKEEP_INTEGRATION_TOKEN",include:[$repo]}]}' > profiles.json
./forgekeep doctor --config profiles.json > doctor.json
./forgekeep plan --config profiles.json --out plan.json > summary.json
jq -e '.partial == false and .unique == 1 and .private == 1' doctor.json >/dev/null
jq -e --arg login "$LOGIN" --arg repo "$REPO" --arg id "$REPO_ID" '
  .plan_version == 1 and .partial == false and .unique == 1 and
  (.repositories | length) == 1 and
  (.repositories[0] | (.id | tostring) == $id and .full_name == $repo and
   .private == true and .sources.git == [$login] and .sources.api == [$login])
' plan.json >/dev/null
```

При любой ошибке остановитесь. Проверьте локально сводку и список пропусков. Если область доступа соответствует согласованной, продолжите в той же оболочке.

```sh
run=$(./forgekeep backup --plan plan.json --vault "$WORK/vault" --workers 1)
unset FORGEKEEP_INTEGRATION_TOKEN
test -f "$run/COMPLETE"
./forgekeep verify "$run" > verify.log
./forgekeep restore "$run" --repo "$REPO" --to "$WORK/restored"
repo="$WORK/restored/repository"
git -C "$repo" fsck --full
test "$(git -C "$repo" symbolic-ref HEAD)" = refs/heads/main
test "$(git -C "$repo" rev-parse refs/heads/main)" = "$MAIN_SHA"
test "$(git -C "$repo" rev-parse refs/tags/v1)" = "$TAG_SHA"
cmp "$SAMPLE" "$repo/sample.txt"
```

## Результат

Успех требует нулевых кодов всех команд, совпадения ID, refs и файла. При расхождении сохраните материалы локально для диагностики. В [журнале](STATUS.md) укажите только ревизию Forgekeep, ОС, версии инструментов, количество выбранных проектов, результаты проверок и ограничения. Не публикуйте конфигурацию, имена, ID, хеши частного проекта, содержимое архива или исходные логи. Проверка на отдельной машине без сети описана в [руководстве по восстановлению](RESTORE.md).
