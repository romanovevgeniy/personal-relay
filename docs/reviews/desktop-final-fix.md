# Финальная интеграционная волна — исходная база 44870dd

Дата: 14 ноября 2026. Локальная неподписанная бета. Реальные Anthropic
installer/login/model calls не запускались. Зарезервированные root VM и
anna-shedrina-postgres не менялись; docs/desktop-handoff.md не тронут.

## Согласованный дизайн и изменения

1. **Стабильный checkpoint установки.** UI вызывает
   `Controller.ConfigureCheckpoint(store, explicitMemoryPolicy)` до Provision.
   Настройки содержат ID, закреплённый SSH fingerprint, режим, порты, проект,
   session UUID и non-secret `stage=pending`. Пароли/токены/API-key попадают
   только в явно выбранный native vault либо process memory; JSON их не содержит.
   Info для pending заранее содержит стабильные порты. Settings временный файл
   синхронизируется перед атомарным rename.

   После успешного Provision controller сохраняет Info и `stage=remote-ready`
   **до Verify/Create/Attach**. После durable identity UI использует существующий
   профиль, в том числе при local Create/Attach failure. Install при известной
   confirmed stage и Reconnect используют Recover, а не новый Provision. Recover
   получает только служебные токены прежнего ID через закреплённый SSH, сохраняет
   их по прежней политике до local worker side effect и использует прежние порты.
   Код remote recovery не менялся: его allowlist по-прежнему исключает API-key.

   Ошибка первого save останавливает установку до remote side effect. Ошибка
   confirmed save не подтверждает готовность и оставляет durable pending identity;
   повторный запрос восстанавливает удалённые токены вместо перепровизионирования.
   Даже process crash в промежутке между remote commit и confirmed save оставляет
   identity, пригодную для Recover. Ошибки сохранения отображаются стадией saving.
   Checkpoint не означает, что незавершённый/нездоровый remote Provision можно
   молча переустановить: Recover в таком случае возвращает ошибку и ничего не
   захватывает. Автоматической смены ID/портов или takeover нет.

2. **Один backend на canonical data-dir.** Main канонизирует родитель profiles
   через EvalSymlinks и удерживает отдельный OS file lock на весь срок работы.
   Unix использует flock и O_NOFOLLOW/O_CLOEXEC; Windows — LockFileEx и атомарный
   OPEN_ALWAYS с protected owner DACL и share-read/write, без share-delete.
   Это устраняет Windows creation→reopen sharing race. Lock inode никогда не
   удаляется; смерть процесса освобождает lock средствами ОС. PID/port metadata
   не считаются доказательством живого владельца.

   Повторный запуск общается только через owner-private `.desktop-owner`
   (Unix0700 / protected current-user DACL). Request names — 128 random bits,
   JSON strict и ≤8KiB, пути окон абсолютные, ответ не содержит секретов.
   Владелец создаёт новый private bootstrap HTML и возвращает только OK.
   Никакой bootstrap/пароль/токен не отправляется на непроверенный localhost port.
   Bootstrap grant одноразовый, TTL2min, bounded64 pending grants; session и CSRF
   уже открытого окна не меняются. Имя HttpOnly cookie уникально для экземпляра,
   поэтому разные data-dir не перезаписывают cookies друг друга.

   `--no-open --bootstrap-file` работают и при reopen: второй процесс получает
   от владельца созданный приватный файл и завершается, не создавая App/worker.
   O_EXCL проверяется до регистрации cleanup, существующий пользовательский файл
   не перезаписывается/не удаляется. Файл удаляется при обмене bootstrap; просроченные
   grants очищаются при следующей выдаче либо при shutdown. Shutdown сначала
   останавливает IPC goroutine, затем очищает pending файлы и освобождает lock.
   Если владелец умер во время reopen, после bounded12s ожидания main повторяет
   OS-lock election; stale response filenames не могут аутентифицировать новый
   запрос. Живой, но зависший backend не захватывается вторым процессом.

3. **Политика vault независима от временной ошибки Get.** App reconstruction
   вынесена в restoreProfile; needsCredentials больше не определяет memoryOnly.
   И app, и NewRestored получают memoryOnly из сохранённого storagePolicy;
   отсутствующая legacy policy означает vault. SSH re-entry и Recover обновляют
   native credentials по прежнему согласию, не вызывая Delete. Явный /api/save
   переход в memory и отказ перехода при Delete error сохранены без изменений.

4. README теперь начинает с прямого запуска Relay.app / .exe / ./relay-desktop;
   серверный CLI вынесен в следующий раздел. Linux README в архиве допускает
   запуск из распакованной папки, PATH/.desktop — необязательный запуск из меню.
   Worker network/capability/seccomp/nonroot/mount controls не изменялись.

## RED → GREEN и верификация

Использованы:

```sh
export GOCACHE=/private/tmp/personal-relay-go-cache
export GOPATH=/private/tmp/personal-relay-go-path
```

- RED: новые checkpoint/reopen/owner regressions не компилировались на базе
  (отсутствовали Stage/ConfigureCheckpoint/IssueBootstrap/owner APIs).
- Дополнительный поведенческий RED: original `memoryOnly=needs` с новым
  TestVaultReadFailureDoesNotChangeReconnectPolicy дал
  `temporary read failure changed explicit vault policy`; после исправления PASS.
- Focused GREEN: checkpoint до Provision, confirmed stage до local failure,
  restart с NewRestored и теми же tokens/ID без API-key, failed initial save,
  failed confirmed save и recovery retry без второго Provision; Get failure →
  re-entered SSH → Recover сохраняет vault policy и Delete=0.
- Owner GREEN: один владелец при 12 конкурентных contenders, reopen IPC,
  освобождение lock после Close при stale response, bounded/malformed input,
  private Unix mode, отказ symlink directory/lock. Server GREEN: новый bootstrap
  не меняет первую cookie/session, replay403, expired403 с удалением private launch file, разные cookie names.
- Существующие profile tests явного memory перехода/Delete failure и прочие
  security/worker regressions прошли в полном наборе.

Финальные команды и вывод:

```text
go test -race -count=1 ./...
ok cmd/relay
ok cmd/relay-desktop
ok internal/config
ok internal/desktop/{bridge,controller,profile,remote,runtime,ui}
ok internal/{gateway,tunnel}
[cmd/relay-worker и internal/desktop/web: no test files]
exit 0

go vet ./...
exit 0 (без вывода)

GOOS=windows GOARCH=amd64 go test -c \
  -o /private/tmp/relay-desktop-windows-tests.exe ./cmd/relay-desktop
exit 0

RELAY_TEST_PACKAGED=1 bash scripts/build-desktop.sh
=== RUN TestPackagedWorkerRuntimeIntegration
--- PASS: TestPackagedWorkerRuntimeIntegration (2.58s)
PASS; exit 0
Все шесть macOS/Windows/Linux × amd64/arm64 архивов пересобраны.

python3 scripts/check-desktop-artifacts.py
PASS 6 desktop archives
PASS server-only source bundle
PASS SHA256SUMS generated
exit 0

git diff --check
exit 0
```

Полный race suite запускался с разрешёнными локальными сокетами. Один ранний
sandbox-запуск старого SSH-теста был остановлен bind operation-not-permitted;
повторный полный запуск с разрешением PASS. Cross-compilation Windows tests
проверяет существование API/типов, но **не заменяет** native DACL/lock execution.
Packaged test использует отдельные тестовые Docker image/container/volume,
поднимает настоящий worker/browser bridge и не устанавливает/не запускает Claude.

## Что проверяет root отдельно / внешние ограничения

Root получил готовые финальные dist artifacts для actual packaged macOS UI →
VPS Provision → local fault → quit/restart → same-profile SSH Recover, а также
live reopen/first session/no second worker и dead-owner сценариев. Этот отчёт
не утверждает их успешность заранее; результаты добавляет root после прогона.

Native Windows/Linux GUI, vault/terminal/picker, полноценный Finder flow,
реальный Anthropic installer/login/SSO/resume, OS sleep/wake/Wi-Fi/packet-capture
матрица и signing/notarization/public release остаются внешними gates.
Потеря внутренней Chromium sandbox остаётся задокументированной; контейнерные
ограничения не ослаблялись. Это локальная бета, не сертифицированный релиз.
