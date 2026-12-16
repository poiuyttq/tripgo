# TripGo

Сервис поездок для лабораторной работы по Go и PostgreSQL. Сервис хранит поездки и координаты, запрещает две активные поездки на одного водителя, умеет создавать, получать и завершать поездки, отдаёт историю маршрута и health/ready статусы.

## Быстрый запуск

1. Поднять локальное окружение:

```bash
tripgoctl environment start
```

`tripgoctl environment start` создаёт `.env` с адресами текущего окружения. Не заменяйте этот файл копией `.env.example`: значения localhost из примера могут не совпасть с адресами сервисов, выданными `tripgoctl`. `make` загружает `.env.example` как набор значений по умолчанию, затем применяет `.env` поверх него, поэтому сгенерированные адреса сохраняются, а недостающие параметры получают безопасные значения. При запуске без `tripgoctl` укажите в `.env` адреса доступных зависимостей.

2. Накатить миграции:

```bash
make migrate
```

3. Запустить сервис:

```bash
make run
```

По умолчанию HTTP-сервер слушает `:8080`, а gRPC-сервер — `:9091`. Kafka-брокер используется для событий и команд поездок.

## Команды

```bash
make migrate      # apply goose migrations
make migrate_down # rollback migrations
make run          # start service locally
make generate     # generate OpenAPI, protobuf, and gomock code
make lint         # run golangci-lint via go tool
make test         # unit tests with race detector and coverage summary
make test-integration # PostgreSQL and Kafka integration tests
```

`make test-integration` uses the PostgreSQL URL from `.env` and applies migrations first. Start the work environment with `tripgoctl environment start` before running it.

Также можно проверить сборку напрямую:

```bash
go build ./...
```

## Переменные окружения

Основные переменные перечислены в [.env.example](.env.example). Важные обязательные значения:

```bash
HTTP_ADDR=:8080
DATABASE_URL=postgres://tripgo:tripgo@localhost:5432/tripgo?sslmode=disable
SHUTDOWN_TIMEOUT=10s
READ_TIMEOUT=5s
READ_HEADER_TIMEOUT=5s
WRITE_TIMEOUT=5s
IDLE_TIMEOUT=30s

DATABASE_MAX_CONNS=10
DATABASE_MIN_CONNS=2
DATABASE_MAX_CONN_LIFETIME=30m
DATABASE_CONNECT_TIMEOUT=5s
DATABASE_QUERY_TIMEOUT=3s

POSITION_CHECK_INTERVAL=30s
POSITION_STALE_AFTER=60s
POSITION_WORKERS=4
POSITION_QUEUE_SIZE=100
PUSH_REQUEST_TIMEOUT=1s

GRPC_ADDR=:9091
PUSH_GRPC_ADDR=localhost:9095
BROKER_BROKERS=localhost:19092
BROKER_REQUEST_TIMEOUT=5s
TRIP_EVENTS_TOPIC=trip.events.v1
TRIP_COMMANDS_TOPIC=trip.commands.v1
TRIP_COMMANDS_DLQ_TOPIC=trip.commands.v1.dlq
CONSUMER_GROUP=trip-service
```

`PUSH_GRPC_ADDR` используется вместо HTTP-клиента Push Service. Приложение также поднимает gRPC API и подключает Kafka producer/consumer. Все перечисленные обязательные переменные валидируются при старте; при ошибке сервис завершается с понятным сообщением.

Сканер проверяет устаревшие активные поездки с заданным интервалом. Для запросов координат используется ограниченная очередь и фиксированное число workers; при переполнении очередь не блокирует сканер, а пропущенная поездка проверяется на следующем тике. `PUSH_REQUEST_TIMEOUT` ограничивает один вызов Push Service.

## API

Сервис реализует HTTP API по OpenAPI контракту:

- `GET /health` — базовый статус сервиса
- `GET /ready` — readiness, проверяет доступность PostgreSQL
- `POST /api/v1/trips` — создать поездку
- `GET /api/v1/trips/{tripId}` — получить поездку
- `POST /api/v1/trips/{tripId}/finish` — завершить поездку
- `POST /api/v1/trips/{tripId}/positions` — сохранить координату активной поездки
- `GET /api/v1/trips/{tripId}/positions` — получить координаты маршрута в порядке `recorded_at`, затем `id`

Ошибки возвращаются в формате `application/problem+json` с кодами:

- `invalid_request` — 400
- `trip_not_found` — 404
- `driver_busy` — 409
- `trip_completed` — 409
- `internal_error` — 500

Также доступен gRPC-сервис `tripgo.trip.v1.TripService` на `GRPC_ADDR`:

- `CreateTrip`, `GetTrip`, `FinishTrip`
- `AddPosition`, `ListPositions`

Контракт находится в `contracts/proto/trip/v1/trip_service.proto`. Ошибки usecase преобразуются в gRPC status codes: валидация — `InvalidArgument`, отсутствующая поездка — `NotFound`, завершённая поездка — `FailedPrecondition`, занятый водитель — `AlreadyExists`; внутренние ошибки возвращаются без деталей реализации.

| Ошибка | gRPC status |
|---|---|
| Ошибка валидации поездки или координат | `INVALID_ARGUMENT` |
| Поездка не найдена | `NOT_FOUND` |
| Поездка уже завершена | `FAILED_PRECONDITION` |
| У водителя уже есть активная поездка | `ALREADY_EXISTS` |
| Внутренняя ошибка | `INTERNAL` |

## Архитектура

Зависимости направлены внутрь: HTTP-адаптеры и PostgreSQL-репозиторий зависят от usecase/model/domain, usecase — от model/domain и собственных интерфейсов, домен зависит только от стандартной библиотеки Go.

- `cmd/trip-service` — загрузка конфигурации, запуск HTTP-сервера и обработка сигналов
- `internal/container` — единственное место создания пула, репозиториев, менеджера транзакций, usecase и HTTP-обработчиков
- `internal/config` — чтение env и проверка обязательных параметров
- `internal/domain/trip` — статусы, переход состояния поездки и доменные ошибки
- `internal/domain/position` — проверка координат, UUID поездки и времени записи
- `internal/model` — структуры данных, передаваемые между слоями и адаптерами
- `internal/usecase/trip/{create,get,finish,positions}` — сценарии приложения; интерфейсы зависимостей объявлены в `contract.go` соответствующего usecase
- `internal/repository` — PostgreSQL-реализации доступа к поездкам, позициям и истории статусов
- `internal/worker/positions` — периодическое сканирование и ограниченный worker pool запросов координат
- `internal/gateway/push` — gRPC-клиент Push Service
- `internal/infra/postgres` — пул PostgreSQL и контекстный менеджер транзакций
- `internal/infra/kafka` — Kafka producer и настройки reader/writer
- `internal/consumer/tripcommands` — обработка команд из Kafka и отправка ошибочных сообщений в DLQ
- `internal/grpc/trip` — gRPC-адаптер TripService, interceptors, health и reflection
- `internal/http/trip/{create,get,finish,positions}` — HTTP-адаптеры по одному пакету на операцию; их интерфейсы находятся рядом в `contract.go`
- `internal/http/domainerror` и `internal/http/response` — преобразование доменных ошибок и запись HTTP-ответов
- `internal/httpserver` — только регистрация маршрутов
- `internal/generated` — типы и серверный контракт, сгенерированные из OpenAPI и protobuf

`main` не создаёт репозитории и не знает конкретных реализаций usecase: он получает собранное приложение через `container.New` и управляет жизненным циклом сервера. Интерфейсы объявлены у потребителей: usecase формулирует нужные ему репозитории и транзакционный менеджер, HTTP-адаптеры — необходимые операции usecase.

Отклонение от примера раскладки: репозитории поездки и истории статусов находятся в общем пакете `internal/repository`, поскольку оба обслуживают один агрегат и используют один контекст транзакции. Usecase при этом зависит от отдельных узких интерфейсов для каждого сценария.

## Observability

Сервис экспортирует HTTP-, gRPC-, PostgreSQL- и Kafka-трейсы и метрики через OTLP/HTTP в Collector. Входящий запрос получает span вида `POST /api/v1/trips` или gRPC span с полным именем RPC; SQL-инструментирование подключено к pgx pool и не записывает SQL или параметры запросов. W3C TraceContext передаётся между сервисами и в Kafka headers. Логи — JSON `slog` в stdout; middleware добавляет `service`, `trace_id` и `span_id`, а также method, route template, статус и длительность.

Настройки OTel берутся из стандартных `OTEL_*` переменных в `.env`, созданном `tripgoctl`. После запуска отправь запрос на создание поездки и найди его в Jaeger; метрики `http.server.request.duration`, `db.client.operation.duration`, `tripgo.trips.created`, `tripgo.trips.completed` и `tripgo.trips.active` доступны в Grafana через Prometheus datasource. Для ЛР3 также экспортируются `tripgo.positions.saved`, `tripgo.stale_checks`, `tripgo.position_requests.queue.size`, `tripgo.position_requests.workers.active`, `tripgo.position_requests` и `tripgo.position_requests.duration`. Для ЛР4 добавлены `rpc.server.duration`, `rpc.client.duration`, `messaging.publish.duration`, `tripgo.events.published`, `tripgo.commands.consumed` и `tripgo.consumer.lag`. Worker span связан ссылкой со span сканирования, вызов Push Service имеет отдельный gRPC client span, а Kafka producer/consumer передают W3C TraceContext в headers. Для локальной проверки exporter настраивается `OTEL_EXPORTER_OTLP_ENDPOINT` и `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`.

## События и команды Kafka

После успешной транзакции завершения поездки сервис публикует событие `trip.completed` в `TRIP_EVENTS_TOPIC`. Kafka key — ID поездки; headers включают `event_type`, `event_id`, `content-type` и TraceContext. Тело — JSON с `event_id`, `event_type`, ID поездки, пользователя и водителя, ценой, временем начала/завершения и `occurred_at`.

Публикация выполняется после commit и ограничена `BROKER_REQUEST_TIMEOUT`. Ошибка брокера логируется и измеряется, но не отменяет уже успешно завершённое завершение поездки. В обязательной реализации нет transactional outbox: при недоступности брокера событие может быть потеряно.

Consumer читает JSON-команды создания поездки из `TRIP_COMMANDS_TOPIC` с группой `CONSUMER_GROUP`. Kafka key команды — `driver_id`, header — `content-type: application/json`. Сообщение содержит `command_id`, `user_id`, `driver_id`, `start_point` и `end_point` (у каждой точки — `latitude` и `longitude`), `price` и `issued_at`; все поля обязательны, неизвестные поля игнорируются для совместимости версий. Создание поездки и запись `command_id` в таблицу `processed_commands` выполняются в одной транзакции, поэтому повторная доставка не создаёт дубликат. Успешные и повторные команды подтверждаются offset commit. Ошибочная команда публикуется в `TRIP_COMMANDS_DLQ_TOPIC` без изменения key/body, с заголовками `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset` и `dlq.occurred_at`; исходный offset подтверждается после успешной публикации в DLQ. Если отправить сообщение в DLQ или подтвердить offset не удалось, consumer не подтверждает сообщение, закрывает текущие Kafka-ресурсы и после `BROKER_REQUEST_TIMEOUT` пытается пересоздать их. Ошибки создания ресурсов логируются как временная деградация; consumer повторяет попытку через `BROKER_REQUEST_TIMEOUT`, пока приложение не будет остановлено или Kafka снова не станет доступна. Kafka повторно доставит неподтверждённое сообщение; обработка команды, завершившаяся ошибкой, сразу направляется в DLQ без прикладных повторов.

## Решения

### 1. Менеджер транзакций

Для создания поездки используется один `Do(ctx, fn)` вызов. Транзакция открывается в `internal/infra/postgres/transaction` и передаётся через контекст в репозитории. Если `fn` возвращает ошибку или происходит паника, выполняется `ROLLBACK`. Если всё прошло успешно — `COMMIT`.

Выбран уровень изоляции: `ReadCommitted`.

Почему именно он:
- достаточно для задачи;
- даёт корректную видимость данных на уровне строки/записи;
- не усложняет логику и подходит для сценария “одна активная поездка на одного водителя”.

### 2. Запрет двух активных поездок

Запрет реализован в двух слоях:

1. На уровне БД — частичный уникальный индекс по `driver_id` для `status = 'active'`:

```sql
CREATE UNIQUE INDEX trips_one_active_per_driver_idx ON trips (driver_id) WHERE status = 'active';
```

2. На уровне приложения — usecase проверяет, есть ли активная поездка у водителя; нарушение уникального индекса при гонке переводится репозиторием в доменную ошибку `trip.ErrDriverBusy`.

Так обеспечивается корректное поведение при конкурентных запросах: только одна поездка может быть активной на одного водителя.

### 3. Атомарность создания поездки

При создании поездки выполняется один блок внутри транзакции:

- `INSERT` в `trips`
- `INSERT` в `trip_status_history`

Если вторая вставка падает, транзакция откатывается целиком, и в `trips` не остаётся “висящей” записи.

### 4. Сохранение маршрута

`POST /api/v1/trips/{tripId}/positions` принимает координаты и `recorded_at`. Валидация выполняется на границе HTTP и в домене; запись точки и обновление `trips.last_position_at` происходят в одной транзакции. `last_position_at` обновляется только вперёд, поэтому запоздавшая координата не делает поездку искусственно свежее. Для маршрута используется стабильная сортировка по `recorded_at ASC, id ASC`.

### 5. Поиск устаревших поездок и Push Service

Поток обработки:

```text
PostgreSQL → scanner/ticker → bounded FIFO queue → fixed worker pool → Push Service
```

Сканер выбирает только активные поездки, для которых давно не было координаты; если координат ещё нет, порог сравнивается с `started_at`. В памяти есть набор queued/in-flight поездок для дедупликации. Новая координата удаляет поездку из этого набора; если её задача уже физически лежит в channel, worker пропустит её перед HTTP-вызовом. Ошибка Push или переполнение очереди не останавливают пул; для Push выполняется одна попытка без retry и rate limit (эти возможности относятся к следующим лабораторным).

Для ускорения выборки добавлены два частичных покрывающих индекса: по `started_at, id` для активных поездок без координат и по `last_position_at, id` для активных поездок с координатами. Запрос разделяет эти случаи на `UNION ALL`, сохраняя сравнение времени и сортировку в SQL; так PostgreSQL может оценивать диапазоны по статистике обычных timestamp-колонок и использовать подходящий индекс без принудительного отключения seq scan. Интеграционный тест анализирует 10 000 строк и проверяет `EXPLAIN (ANALYZE, BUFFERS)` при настройках планировщика по умолчанию.

## Проверка работы

### Health / Ready

```bash
curl -i http://localhost:8080/health
curl -i http://localhost:8080/ready
```

Ожидания:
- `GET /health` → `200 OK`
- `GET /ready` → `200 OK`, если БД доступна; `503`, если PostgreSQL недоступен

### Создание поездки

```bash
curl -sS -X POST http://localhost:8080/api/v1/trips \
  -H 'Content-Type: application/json' \
  -d '{
    "user_id":"5cb72c04-7650-45c9-a79b-bcdba0631e0c",
    "driver_id":"8860b315-ec86-42eb-a17c-7c163d721ff5",
    "start_point":{"latitude":59.9398,"longitude":30.3146},
    "end_point":{"latitude":59.9290,"longitude":30.3626},
    "price":1450
  }'
```

### Повторный create для того же водителя

Ожидается `409 Conflict` с кодом `driver_busy`.

### Получение и завершение поездки

```bash
curl -sS http://localhost:8080/api/v1/trips/<trip_id>
curl -sS -X POST http://localhost:8080/api/v1/trips/<trip_id>/finish -i
```

После завершения повторный `finish` должен вернуть `409 trip_completed`.

### Запись и получение координат

```bash
curl -i -X POST http://localhost:8080/api/v1/trips/<trip_id>/positions \
  -H 'Content-Type: application/json' \
  -d '{
    "coordinates":{"latitude":59.9398,"longitude":30.3146},
    "recorded_at":"2026-11-29T12:00:00Z"
  }'

curl -i http://localhost:8080/api/v1/trips/<trip_id>/positions
```

Для успешной записи ожидается `201 Created`; GET возвращает точки по времени записи и ID.

### Конкурентное создание

```bash
seq 20 | xargs -P20 -I{} curl -s -o /dev/null -w '%{http_code}\n' \
  -X POST http://localhost:8080/api/v1/trips \
  -H 'Content-Type: application/json' \
  -d '{
    "user_id":"5cb72c04-7650-45c9-a79b-bcdba0631e0c",
    "driver_id":"8860b315-ec86-42eb-a17c-7c163d721ff5",
    "start_point":{"latitude":59.9398,"longitude":30.3146},
    "end_point":{"latitude":59.9290,"longitude":30.3626},
    "price":1450
  }' | sort | uniq -c
```

Ожидаемый результат: один `201`, остальные `409`.

### Graceful shutdown

```bash
kill -TERM $(lsof -ti :8080 | head -n 1)
```

Ожидание:
- сервер перестаёт принимать новые запросы;
- активный запрос успевает завершиться;
- сканер останавливается и завершается, затем очередь закрывается и workers дренируют оставшиеся задачи;
- Push-клиент, PostgreSQL и telemetry закрываются в пределах `SHUTDOWN_TIMEOUT`.

## Примечание

README покрывает требования лабораторной работы по запуску, конфигурации, архитектуре и принятым решениям. Он должен остаться актуальным при изменениях в контракте и миграциях.
