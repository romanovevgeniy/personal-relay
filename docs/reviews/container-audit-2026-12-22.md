# Проверка контейнеров Relay за 22 декабря 2026 года

**После обновления в сервере осталось 0 находок по пакетам ОС, в worker — 466, включая одну Critical.** Ниже приведены исходные данные и результаты повторной проверки. Достижимость уязвимостей из Relay в этой проверке не устанавливалась.

## Исходные образы и границы проверки

Проверен [запуск Relay CI № 51022867777](https://github.com/romanovevgeniy/personal-relay/actions/runs/51022867777) для `3a9a176`. SHA-256 [архива docker-reports](https://github.com/romanovevgeniy/personal-relay/actions/runs/51022867777/artifacts/17532591243) совпал со значением GitHub API. Идентификаторы в отчётах Trivy совпали с `images.txt`.

| Образ Linux amd64 | ОС | ID образа SHA-256 |
|---|---|---|
| personal-relay:local | Alpine 3.23.8 | `0129b454eee28cd51e3b090b826fcf64d6d4a52aecf30862aa57c0a96b0674f9` |
| relay-desktop-worker:test | Debian 12.15 | `3be3d233914f6660cf6edb7e96ce2a32411a49d4a9ef9f0f215315417a1ab397` |

Trivy проверял пакеты ОС. Повторяющиеся идентификаторы в разных бинарных пакетах одного образа учтены один раз. Уровни серьёзности взяты из отчётов Trivy. Они не показывают вероятность эксплуатации в конфигурации Relay.

| Образ | Строк | Уникальных ID | Critical | High | Medium | Low | Unknown |
|---|---:|---:|---:|---:|---:|---:|---:|
| Сервер | 43 | 19 | 0 | 5 | 8 | 6 | 0 |
| Worker | 1 309 | 713 | 15 | 158 | 273 | 218 | 49 |

## Сервер

Для всех 43 строк версии исправлений совпали с [Alpine SecDB](https://secdb.alpinelinux.org/v3.23/main.json). В индексах main для [x86_64](https://dl-cdn.alpinelinux.org/alpine/v3.23/main/x86_64/) и [aarch64](https://dl-cdn.alpinelinux.org/alpine/v3.23/main/aarch64/) доступны следующие версии.

| Пакеты | Установлено | Доступно | Уникальных ID |
|---|---|---|---:|
| busybox, busybox-binsh, ssl_client | 1.37.0-r30 | 1.37.0-r34 | 6 |
| libcrypto3, libssl3 | 3.5.9-r0 | 3.5.10-r0 | 12 |
| zlib | 1.3.2-r1 | 1.4-r0 | 1 |

У BusyBox уровень High получили CVE-2026-124747, CVE-2026-140044 и CVE-2026-38754, у OpenSSL — CVE-2026-107494 и CVE-2026-124709.

В [Dockerfile](../../Dockerfile) финальный слой устанавливает ca-certificates без общего обновления базовых пакетов. Рекомендация — добавить `apk upgrade --no-cache` перед установкой сертификатов, пересобрать с `--pull --no-cache`, повторить Trivy и `bash scripts/test-runtime.sh`. Критерий проверки — отсутствие этих 19 ID и успешный запуск во всех трёх режимах.

## Worker

В отчёте нет ни одной заполненной версии исправления. Из 15 Critical девять имеют статус `affected`, пять — `fix_deferred`, одна — `will_not_fix`. Ни один статус сам по себе не доказывает применимость к Relay.

| Пакет | Версия | Статус Trivy | Debian Security Tracker |
|---|---|---|---|
| libglib2.0-0 | 2.74.6-2+deb12u9 | `fix_deferred` | [CVE-2026-58016](https://security-tracker.debian.org/tracker/CVE-2026-58016) |
| libsqlite3-0 | 3.40.1-2+deb12u2 | `affected` | [CVE-2025-7458](https://security-tracker.debian.org/tracker/CVE-2025-7458) |
| libxml2 | 2.9.14+dfsg-1.3~deb12u6 | `fix_deferred` | [CVE-2026-6653](https://security-tracker.debian.org/tracker/CVE-2026-6653) |
| node-undici | 5.15.0+dfsg1+~cs20.10.9.3-1+deb12u4 | `affected` | [CVE-2026-109383](https://security-tracker.debian.org/tracker/CVE-2026-109383) |
| node-undici | 5.15.0+dfsg1+~cs20.10.9.3-1+deb12u4 | `affected` | [CVE-2026-109829](https://security-tracker.debian.org/tracker/CVE-2026-109829) |
| node-undici | 5.15.0+dfsg1+~cs20.10.9.3-1+deb12u4 | `fix_deferred` | [CVE-2026-13697](https://security-tracker.debian.org/tracker/CVE-2026-13697) |
| node-undici | 5.15.0+dfsg1+~cs20.10.9.3-1+deb12u4 | `fix_deferred` | [CVE-2026-84961](https://security-tracker.debian.org/tracker/CVE-2026-84961) |
| python3-pil | 9.4.0-1.1+deb12u1 | `affected` | [CVE-2026-112393](https://security-tracker.debian.org/tracker/CVE-2026-112393) |
| python3-pil | 9.4.0-1.1+deb12u1 | `affected` | [CVE-2026-112398](https://security-tracker.debian.org/tracker/CVE-2026-112398) |
| python3-pil | 9.4.0-1.1+deb12u1 | `affected` | [CVE-2026-112403](https://security-tracker.debian.org/tracker/CVE-2026-112403) |
| python3-pil | 9.4.0-1.1+deb12u1 | `affected` | [CVE-2026-112900](https://security-tracker.debian.org/tracker/CVE-2026-112900) |
| python3-pil | 9.4.0-1.1+deb12u1 | `affected` | [CVE-2026-112902](https://security-tracker.debian.org/tracker/CVE-2026-112902) |
| python3-pil | 9.4.0-1.1+deb12u1 | `fix_deferred` | [CVE-2026-54058](https://security-tracker.debian.org/tracker/CVE-2026-54058) |
| python3-pil | 9.4.0-1.1+deb12u1 | `affected` | [CVE-2026-96639](https://security-tracker.debian.org/tracker/CVE-2026-96639) |
| zlib1g | 1:1.2.13.dfsg-1+deb12u1 | `will_not_fix` | [CVE-2023-45853](https://security-tracker.debian.org/tracker/CVE-2023-45853) |

Сверка с [Debian Security Tracker](https://security-tracker.debian.org/tracker/data/json) от 22 декабря 2026 года по паре «исходный пакет и ID» показала статус `open` для всех 713 записей в bookworm. Для [CVE-2023-45853](https://security-tracker.debian.org/tracker/CVE-2023-45853) Debian указывает, что затронутый компонент contrib/minizip не собирается из этого исходного пакета. Учитывать это отдельно при оценке zlib1g.

Для тех же пар в trixie 138 записей имеют статус `resolved`, 545 остаются открытыми, для 30 нет записи по этой ветке. Из 15 Critical статус `resolved` имеют только три записи (glib2.0, sqlite3 и zlib). Это сравнение статусов исходных пакетов. Новый образ может включать другие пакеты и потребует собственного сканирования.

### Приоритеты проверки

1. Проверить вариант поставки только статических ресурсов noVNC с сохранением websockify. По графу зависимостей Trivy пакет novnc тянет python3-novnc → python3-pil и nodejs → libnode108 → node-undici. На Pillow и Undici приходится 11 из 15 Critical и 61 High. [Сценарий запуска](../../deploy/worker/start.sh) раздаёт файлы из /usr/share/novnc через websockify. До замены проверить комплектность ресурсов, лицензии, обновляемость и работу браузера. Выигрыш подтвердить сканированием собранного образа.
2. Проверить остальные четыре Critical по исходным пакетам glib2.0, sqlite3, libxml2 и zlib. Сравнить с отдельно собранным worker на Debian 13 (trixie). Успешная сборка и отсутствие критических регрессий изоляции и браузера обязательны для смены базы.
3. Повторить сравнение по уникальным ID и версиям пакетов. Отдельно проверить High в krb5, nodejs и xorg-server. Не исключать все записи без исправления из отчёта.

## Интеграционные проверки

На Ubuntu 24.04 с Docker Engine 28.0.4 (Linux amd64) прошли TestRecoveryOwnershipIntegration, TestIsolationIntegration и TestPackagedWorkerRuntimeIntegration. Файл skips.txt пуст. Проверка изоляции включает повторное открытие с другим проектом, отключение моста, перезапуск контейнера с сохранением состояния и отказ при лишнем монтировании. Также прошли сценарии сервера, установщика и Caddy. Тест упакованного worker собирает отдельный временный образ. Результаты сканирования относятся к двум идентификаторам из таблицы.

## Повторная проверка после обновления

Локально на Linux amd64 под WSL2 с Docker Desktop проверены два образа. Trivy 0.77.0 использовал базу от 22 декабря 2026 года, 07:12 UTC, с параметрами `--scanners vuln --pkg-types os`.

| Образ | Пакетов | Уникальных ID | Critical | High | Medium | Low | Unknown |
|---|---:|---:|---:|---:|---:|---:|---:|
| Сервер Alpine 3.23.8 | 17 | 0 | 0 | 0 | 0 | 0 | 0 |
| Worker Debian 13.8 | 322 | 466 | 1 | 64 | 186 | 174 | 41 |

- Сервер `sha256:16f74b2594e685cec0055d7493b37f4d6c720935f25ccc4ddc3bf6a0ea08dfd8`. Обновлены все шесть пакетов до версий из таблицы Alpine. Прошёл test-runtime.sh с отдельным тегом в тестовой копии.
- Worker `sha256:fa1f8f9a3392c15119a223239af54b2c6e9663e6ea83e623ad8e752fbf84b2b3`. Относительно исходного отчёта исчезли 320 ID, появились 73 других. Из пакета novnc 1:1.6.0-2 скопированы статические ресурсы и лицензия. Node.js, Undici и Pillow в образе отсутствуют. Сканирование ОС не охватывает скопированные файлы noVNC.
- Единственная Critical по оценке NVD — [CVE-2026-6653](https://security-tracker.debian.org/tracker/CVE-2026-6653) в libxml2 2.12.7+dfsg+really2.9.14-2.1+deb13u3. Для trixie Debian отмечает открытый статус и низкий приоритет. В отчёте worker нет записей с указанной версией исправления. Проверить применимость и повторить сканирование при обновлении пакетов.
- Все три Docker-теста прошли повторно, включая проверку ресурсов noVNC и лицензии. В отдельном контейнере без внешней сети Chromium открыл диалог подключения без HTTP 404. Сборку Desktop с тестом упакованного worker выполняли во временном каталоге. Образы arm64 не запускались.
