# Архитектура

[← Документация](README.md) · [Решения и компромиссы](decisions/0001-desktop-isolation.md)

## Компоненты

| Компонент | Ответственность |
| --- | --- |
| `cmd/relay` | Серверные API/CONNECT endpoints, lifecycle и healthcheck. |
| `internal/gateway` | Фиксированный Anthropic upstream, замена ключа, JSON/SSE streaming. |
| `internal/tunnel` | CONNECT, аутентификация, DNS/public-IP policy и закреплённый dial. |
| `cmd/relay-desktop` | Процесс мастера, единственный владелец data-dir, private file IPC и открытие UI. |
| `internal/desktop/ui`, `web` | Локальная HTTP-защита, операции, noVNC proxy и интерфейс. |
| `internal/desktop/controller` | SSH, checkpoint, подключение worker и восстановление. |
| `internal/desktop/profile` | Настройки отдельно от native vault или памяти. |
| `internal/desktop/runtime` | Проверенные Docker create/inspect/exec и запуск сессии. |
| `internal/desktop/bridge`, `cmd/relay-worker` | Мультиплексированный stdio-канал и внутренние proxy. |

## Сетевой путь Desktop

```mermaid
sequenceDiagram
    participant C as Claude / браузер worker
    participant W as Worker proxy
    participant R as Relay Desktop
    participant S as VPS
    participant A as Служба назначения
    C->>W: HTTP / CONNECT на loopback
    W->>R: Поток через docker exec stdio
    R->>S: SSH direct-tcpip
    S->>S: Проверка назначения и публичных DNS-ответов
    S->>A: HTTPS
    A-->>C: Ответ через тот же канал
```

Worker не имеет обычной Docker bridge-сети: только loopback и stdio. Запуск
непривилегированный, capabilities сброшены, действуют seccomp и
no-new-privileges. Нет host namespaces, Docker socket и опубликованных портов
worker. Подключается выбранная папка проекта и отдельный постоянный home volume.

При потере Relay или SSH внешний маршрут не появляется. Переменные proxy
настраивают клиент, а запрет прямого выхода обеспечивает сетевая граница.
Остальные программы основной ОС используют свою обычную сеть.

## Два режима авторизации

**API:** worker обращается к своему локальному API endpoint; сервер подставляет
Anthropic API-ключ. Ключ провайдера не требуется передавать клиентам шлюза.
JSON и SSE передаются без преобразования протокола; запросы не повторяются.

**Подписка:** официальный Claude Code выполняет собственный вход и refresh.
CONNECT пересылает TLS-трафик; сервер не расшифровывает OAuth-сессию. Relay
не извлекает credentials из хранилища официального клиента.

В Desktop API-профиль также разворачивает CONNECT для защищённой установки
клиента и браузерного входа. Серверные порты доступны только на loopback VPS,
куда Desktop обращается через SSH. Домен и Caddy мастеру не нужны.

## Политики CONNECT

| Policy | Назначения | Применение |
| --- | --- | --- |
| Обычная | Точные разрешённые домены на443 | Ручная серверная установка. |
| `public-https` | Публичные DNS-имена на443 | Управляемый Desktop deployment через SSH. |

Обе политики проверяют **все** DNS-ответы и соединяются с уже проверенным IP.
Локальные/специальные адреса, IP literals и другие порты не разрешены.
`public-https` нужна для установщика и редиректов входа; endpoint не следует
публиковать наружу. Ручной серверный профиль сам по себе не изолирует сеть клиента.

## Профили, секреты и восстановление

Настройки включают идентичность сервера, проект, session ID и стадию установки.
`pending` записывается до Provision; `remote-ready` — до локального Create/Attach.
Локальная ошибка не теряет серверную идентичность и не создаёт новый deployment.
Если удалённый commit прошёл до сохранения стадии, Recover проверяет тот же ID.
Нездоровый или отсутствующий deployment автоматически не переустанавливается.

SSH-данные по умолчанию находятся в памяти. Согласие на native vault задаётся
отдельно. Переход обратно удаляет сохранённую запись; ошибка удаления не
трактуется как успешное забывание. Временная ошибка чтения vault не меняет
ранее выбранную политику.

Для memory-only восстановления пользователь повторно вводит SSH-доступ.
Проверенный root-owned файл на VPS возвращает только служебные gateway/tunnel
токены; API-ключ не возвращается. Файл читается как данные, не исполняется.

## Локальный интерфейс

- Случайный loopback-порт, точные Host/Origin и CSRF для изменений.
- Одноразовый bootstrap fragment через приватный временный файл, HttpOnly/SameSite cookie.
- noVNC HTTP и WebSocket используют ту же проверку сеанса; credentials UI не передаются в worker.
- OS file lock определяет единственный backend на canonical data-dir.
- Повторный запуск получает новый bootstrap через owner-only файловый IPC; текущие session/CSRF и worker сохраняются.
- У разных backend разные имена cookie. Устаревшие PID/локальные порты не считаются доказательством владельца.

## Известный компромисс браузера

В проверенном OrbStack Chromium запускается с `--no-sandbox`: user namespaces
недоступны, а no-new-privileges не допускает setuid-повышение. Внутренняя renderer
sandbox отсутствует; границей остаётся контейнер. Его ограничения не ослаблены.
Это существенное ограничение беты, а не подтверждение абсолютной защиты.

Подтверждённые проверки и внешние условия выпуска — в [матрице приёмки](desktop-verification.md).
