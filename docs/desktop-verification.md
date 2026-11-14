# Проверка Desktop Relay

Дата: 14 ноября 2026. Локальная неподписанная бета, не публичный релиз.
Проверки используют локальные фикстуры и одноразовую Ubuntu, без реальных
учётных данных Anthropic и без модельных запросов.

## Подтверждено

- Полный Go race suite для stdio-моста; реальные yamux-потоки, отмена,
  общий deadline handshake, лимит 32 потоков, сохранение бинарных/SSE-байтов.
- Linux arm64 worker в OrbStack/Docker: network=none, cap-drop ALL,
  no-new-privileges, UID1000. Только loopback; прямые IPv4/IPv6/UDP-DNS
  заблокированы. Контролируемый HTTP-запрос проходит по stdio через Relay.
  После закрытия канала внешний выход заблокирован, локальные данные сохранены,
  обычная сеть хоста продолжает работать.
- Итоговый Debian arm64 worker: Chromium остаётся запущенным, noVNC HTTP и
  WebSocket101 проходят через мост, изоляция и persistent home проверены.
  Флаги session-id/resume и запрет дубля проверены заменяющим локальным CLI,
  без запуска настоящей установки Claude. Повторные прогоны прошли.
- Полный worker → stdio bridge → закреплённый SSH → VPS CONNECT → публичный
  HTTPS example.com отвечает200. После закрытия моста HTTPS из worker недоступен.
- Восстановление служебных токенов через закреплённый SSH проверено на Ubuntu
  для обоих режимов. API-ключ не возвращается на компьютер.
- Ubuntu Server24.04 arm64 в отдельной изолированной OrbStack VM:
  SSH неизвестный/закреплённый ключ; установка Docker из официального apt
  репозитория на чистой машине; сборка/установка Relay; API и subscription
  режимы; повторная установка с неизменными токенами.
- Реальные конфликты портов отклонены без повреждения прежней установки.
  Заведомо неработающее обновление отклонено, прежний здоровый контейнер
  восстановлен. Два независимых SSH-клиента одного профиля успешно
  сериализуют установку через remote flock.
- VPS-порты28081/28280/28281 недоступны через внешний интерфейс.
  Файл секретов root0600, каталог root0700.
- SSH unit/race: доверие ключу, password/private key, отмена handshake/channel
  open, освобождение API upstream, поколения deadline, CONNECT buffered bytes,
  commit/abort установки, секретный stdout/stderr не возвращается интерфейсу.
- Собранное macOS arm64 приложение проверено в изолированном Chrome с
  минимальным GUI PATH: проверка OrbStack, закрепление SSH-ключа, установка
  на тестовую Ubuntu, запуск worker, noVNC и WebSocket101 в мастере,
  закрытие приложения и восстановление того же worker после повторного ввода
  SSH. Повторной установки сервера не было. Настоящий Claude не запускался.
- Клавиатурные Enter/Tab, перенос фокуса между шагами, экран320px,
  двукратное CSS-масштабирование, тёмная тема и reduced-motion проверены
  в Chrome. Необработанных ошибок JavaScript нет. Это не полная WCAG-сертификация.
- Регрессии финальной интеграции: non-secret identity/stage сохраняются до
  серверной установки, подтверждённая стадия — до локального запуска. Фикстуры
  проверяют local failure → recovery тем же ID/токенами и перезапуск с SSH,
  ошибку сохранения после remote commit, отсутствие API-ключа в recovery и
  отсутствие plaintext-секретов в JSON. Временная ошибка чтения vault не меняет
  политику и не удаляет секрет после повторного ввода SSH.
- Один backend на папку данных: OS file lock, owner-only файловый IPC,
  конкурентный старт, повторное открытие, захват после закрытия старого owner,
  отказ от symlink, Unix0700/0600, одноразовые bootstrap с двухминутным сроком.
  Новый bootstrap сохраняет cookie/CSRF первого окна; разные backend используют
  разные cookie-name. Windows тест protected current-user DACL скомпилирован,
  но его живое выполнение на Windows ещё требуется. Это тесты кода, не
  подтверждение полного packaged UI/VPS fault/reopen сценария на каждой ОС.
- Полный `go test -race -count=1 ./...` и `go vet ./...` прошли.
  Caddy/SSE/cancellation/privacy, установщик и реальные Docker API/subscription/both
  режимы прошли прежние интеграционные проверки.
- Шесть архивов macOS/Windows/Linux amd64/arm64 собраны. Проверены заголовки
  Mach-O/PE/ELF, архитектуры, GUI subsystem Windows, исполняемые права,
  состав server-only архива. SHA256SUMS лежит рядом с архивами в dist.
- Итоговая интеграционная проверка коммита `a9cede6`: после реального Provision
  намеренно созданный несовместимый локальный контейнер вызвал отказ worker.
  Профиль `remote-ready` сохранился; перезапуск и SSH Recover использовали тот же
  ID и неизменившийся серверный container ID, без переустановки и конфликта портов.
- Повторное исполнение binary открыло интерфейс живого backend на том же origin
  с прежним CSRF. Закрытие вкладки и новое открытие сохранили рабочее соединение;
  noVNC canvas и WebSocket101 прошли. После SIGKILL backend новый процесс получил
  освобождённый OS lock и восстановил тот же профиль/VPS/worker. Ошибок JS нет.
- Общее независимое ревью и одно направленное повторное ревью закрыли три
  интеграционных замечания: checkpoint установки, единственный backend/reopen
  и сохранение выбранной vault policy при временной ошибке чтения.
  Финальный полный race suite и проверка SHA256SUMS прошли.
  Подробности исправлений и команд — в [отчёте](reviews/desktop-final-fix.md).

## Повторение проверок разработчиком

```sh
go test -race -count=1 ./...
go vet ./...
RELAY_TEST_PACKAGED=1 bash scripts/build-desktop.sh
python3 scripts/check-desktop-artifacts.py
bash scripts/check-deploy.sh
bash scripts/test-install.sh
bash scripts/test-caddy.sh
docker build -t personal-relay:local .
bash scripts/test-runtime.sh
```

`scripts/test-isolation.sh` требует заранее собранного образа
`relay-desktop-worker:test` либо `RELAY_WORKER_IMAGE`. Встроенная проверка
`RELAY_TEST_PACKAGED=1` проверяет также приватный дистрибутивный контекст;
она обнаружила и закрыла ошибку прав COPY исполняемых файлов.

## Ещё требуется перед заявлением о готовности

- Живой запуск Windows и native Linux desktop, системное хранилище,
  terminal/picker adapters на всех ОС. macOS GUI PATH проверен, но весь путь
  Finder/LaunchServices и системных диалогов не сертифицирован.
- Обычный и SSO вход реальной учётной записью, resume реальной Claude-сессии.
- Сетевой приёмочный набор: потеря SSH/интернета, kill Relay, сон/пробуждение,
  смена Wi-Fi, IPv4/IPv6/DNS, дочерние процессы на каждой поддержанной ОС.
- Подпись/notarization, публикация официальных release assets.

Cross-compilation не считается живой проверкой ОС. До завершения сетевой
матрицы продукт не должен обещать абсолютное «Anthropic никогда не увидит IP».
Защищаемая область — Claude и окно входа, запущенные внутри worker Relay.
Обычный браузер и клиенты вне Relay используют обычную сеть компьютера.

## Песочница Chromium

В тестовом OrbStack внутренний Chromium sandbox недоступен: user namespaces
запрещены, а no-new-privileges исключает setuid-повышение. Chromium запускается
с --no-sandbox, теряя внутреннюю изоляцию renderer. Границей остаётся
непривилегированный контейнер network=none, cap-drop ALL, default seccomp,
no-new-privileges. Эти ограничения не ослаблялись. Это существенный компромисс,
который нужно учитывать при оценке безопасности браузера.
