# Sales Event Project

[![Continuous Integration](https://github.com/VarnerDamascenoJr/sales-event-project/actions/workflows/ci.yml/badge.svg)](https://github.com/VarnerDamascenoJr/sales-event-project/actions/workflows/ci.yml)

Sales Event is a Go backend for ticket sales built with Gin, RabbitMQ, PostgreSQL, Prometheus, Loki, and Grafana.

A ticket sale follows an event-driven workflow.

```text
Client -> Gin API -> RabbitMQ -> Go Worker -> PostgreSQL
                              \-> Email Retry Worker
                              \-> Prometheus -> Grafana
```

## Ask about the project

Run `python3 scripts/rag.py "Where is TicketDeliveryProcessor defined?"` to find
relevant source files and line numbers. The [project RAG guide](docs/rag.md)
covers evidence retrieval, Codex prompts and cited answers with a local model.

## Correlation conventions

The project follows the shared [cross-project correlation conventions](https://github.com/VarnerDamascenoJr/OptiFlow/blob/main/docs/observability.md#correlação)
for `X-Request-ID`, `X-Correlation-ID`, `X-Transaction-ID`, event metadata,
logs, and traces.

## Components

- `cmd/api` runs the Gin HTTP API. It validates sales, publishes `SALE_CREATED`, creates payment intents, receives signed payment webhooks, and writes events to the outbox.
- `cmd/worker` consumes RabbitMQ messages and publishes pending outbox events. It reserves tickets when it receives `SALE_CREATED`. When it receives `SALE_COMPLETED`, it issues individual tickets with unique QR codes and attempts to email them to the buyer.
- `cmd/email-retry-worker` retries email notifications with the `FAILED` status.
- `cmd/optiflow-export` exports operational history for OptiFlow scenarios.
- `cmd/analytics-export` exports events and time windows for statistical analysis.
- `migrations` contains versioned schema migrations and local seed data.
- `deployments/prometheus` configures scraping for the API, the sales worker, and the email retry worker.
- `deployments/loki` and `deployments/promtail` configure container log storage and collection.
- `deployments/grafana` provisions data sources and the dashboard.

## Run locally

```bash
docker compose up --build
```

The `migrate` service applies the database migrations before the API, sales worker, and email retry worker start.

### Local services

- API: `http://localhost:8080`
- RabbitMQ Management: `http://localhost:15672` (`guest` / `guest`)
- Prometheus: `http://localhost:9090`
- Email Retry Worker metrics: `http://localhost:9092`
- Loki: `http://localhost:3100`
- Grafana: `http://localhost:3000` (`admin` / `admin`)

For the integrated portfolio demo, use the Tempo, Loki, and Prometheus instances
from `operational-observability-platform`. Start Sales Event with OpenTelemetry
configured to send data to the shared Collector. Follow the
[observability integration guide](docs/observability-platform-integration.md).

The [end-to-end test](https://github.com/VarnerDamascenoJr/OptiFlow/blob/main/docs/portfolio-e2e.md)
covers all four projects. See the [integration diagrams](https://github.com/VarnerDamascenoJr/OptiFlow/blob/main/docs/integrations.md)
and the [open Sales Event test cases](docs/testing.md#open-e2e-issues).

- [Export sales data to OptiFlow](docs/optiflow-export.md)
- [Export analytics data for statistical studies](docs/analytics-export.md)
- [Model conversion funnel uncertainty](docs/funnel-conversion.md)
- [Analyze time to event with censored observations](docs/survival-analysis.md)

## Generate demo data for analytics

Start the local stack and run the following command to generate a sample dataset for `react-dash`.

```bash
scripts/generate-analytics-demo-data.sh --sales 50 --reset-demo-inventory
```

The script generates General and VIP ticket sales, approved and failed payments,
email events, and check-ins. It prints a JSON summary with counts for each.
By default, it uses the seeded local keys `dev-payment-provider-key` and
`dev-check-in-key`. It redacts sensitive values in the summary.

### Script options

- `--sales` sets the number of sales to create.
- `--failed-payment-rate` sets the fraction of payments that fail, from `0` to `1`.
- `--check-ins` limits how many issued tickets to check in at the event.
- `--no-email-events` disables email webhooks.
- `--reset-demo-inventory` restores the demo inventory and keeps existing sales.
- `--api-base-url` sets the local API base URL. It defaults to `http://localhost:8080`.

After generating the data, verify the analytics export.

```bash
curl -sS -H 'X-API-Key: dev-support-key' \
  'http://localhost:8080/analytics/export?salesEventId=11111111-1111-1111-1111-111111111111&limit=10000'
```

## Create a sale

The migrations seed one published event and two ticket types for local testing.

```bash
curl -X POST http://localhost:8080/sales \
  -H 'Content-Type: application/json' \
  -d '{
    "salesEventId": "11111111-1111-1111-1111-111111111111",
    "customerId": "customer-001",
    "customerName": "Ada Lovelace",
    "customerEmail": "ada@example.com",
    "items": [
      {
        "ticketId": "22222222-2222-2222-2222-222222222222",
        "quantity": 2,
        "unitPrice": 10000
      }
    ]
  }'
```

**Expected response**

```json
{
  "saleId": "generated-uuid",
  "status": "PROCESSING"
}
```

The worker then consumes `SALE_CREATED`, reserves the tickets, and saves the sale with the status `PENDING_PAYMENT`.

## Create a payment intent

Replace `generated-sale-uuid` with the `saleId` returned when you created the sale. The API creates a payment intent for the provider. The provider confirms the payment in a separate step.

```bash
curl -X POST http://localhost:8080/sales/generated-sale-uuid/payment-intents \
  -H 'Content-Type: application/json' \
  -d '{
    "amount": 20000,
    "provider": "credit_card"
  }'
```

**Expected response**

```json
{
  "id": "generated-payment-intent-uuid",
  "saleId": "generated-sale-uuid",
  "status": "PENDING",
  "provider": "credit_card",
  "amount": 20000,
  "providerReference": "pay_generated-reference",
  "clientSecret": "pi_generated-secret"
}
```

## Confirm a payment via webhook

The payment provider sends a signed webhook with the payment result. The API
verifies the signature, sets the sale status to `COMPLETED` or `FAILED`, and
writes the corresponding `SALE_COMPLETED` or `SALE_FAILED` event to the outbox
in the same transaction. The worker publishes outbox events to RabbitMQ.
When it consumes `SALE_COMPLETED`, it creates records in `issued_tickets`
and emails the QR codes to the buyer.

```bash
PAYLOAD='{
  "paymentIntentId": "generated-payment-intent-uuid",
  "saleId": "generated-sale-uuid",
  "provider": "credit_card",
  "status": "APPROVED",
  "amount": 20000,
  "occurredAt": "2026-05-30T19:00:00Z",
  "providerReference": "provider-reference-123"
}'

SIGNATURE=$(printf '%s' "$PAYLOAD" | openssl dgst -sha256 -hmac 'change-me-payment-webhook-secret' -binary | xxd -p -c 256)

curl -X POST http://localhost:8080/webhooks/payments \
  -H 'Content-Type: application/json' \
  -H "X-Webhook-Signature: $SIGNATURE" \
  -d "$PAYLOAD"
```

**Expected response**

```json
{
  "saleId": "generated-sale-uuid",
  "saleStatus": "COMPLETED",
  "payment": {
    "status": "APPROVED",
    "amount": 20000,
    "provider": "credit_card",
    "processedAt": "2026-05-22T12:00:00Z"
  }
}
```

To simulate a failed payment, send `"status": "FAILED"` in the webhook payload. The sale status changes to `FAILED`, and the reserved tickets return to inventory.

If `SMTP_HOST` is unset, the worker logs that it skipped email delivery.
To send email, configure SMTP. Review the related provider, webhook, metrics,
rate limit, and retry settings for your environment.

- `SMTP_HOST`
- `SMTP_PORT`
- `SMTP_USERNAME`
- `SMTP_PASSWORD`
- `SMTP_FROM`
- `EMAIL_PROVIDER`
- `EMAIL_WEBHOOK_SECRET`
- `PAYMENT_WEBHOOK_SECRET`
- `METRICS_PROTECTED`
- `PUBLIC_RATE_LIMIT_ENABLED`
- `PUBLIC_RATE_LIMIT_REQUESTS_PER_SECOND`
- `PUBLIC_RATE_LIMIT_BURST`
- `EMAIL_RETRY_ENABLED`
- `EMAIL_RETRY_INTERVAL`
- `EMAIL_RETRY_METRICS_HOST`
- `EMAIL_RETRY_METRICS_PORT`

## Temporary data retention

The worker periodically removes temporary operational data from the database.

- It deletes published `outbox_events` records older than `RETENTION_PUBLISHED_OUTBOX_MAX_AGE`.
- It deletes `email_notifications` records that have been in the `SENT` state longer than `RETENTION_SENT_EMAIL_MAX_AGE`.

### Default retention settings

```env
RETENTION_ENABLED=true
RETENTION_INTERVAL=24h
RETENTION_PUBLISHED_OUTBOX_MAX_AGE=720h
RETENTION_SENT_EMAIL_MAX_AGE=2160h
```

The cleanup routine keeps sales, payments, issued tickets, and check-ins as part of the event’s business history and audit trail.

## Email retries

When ticket delivery by email fails, the main worker records the error in
`email_notifications` and schedules a retry. A separate process,
`cmd/email-retry-worker`, handles retries. You can start, stop, and monitor
it independently while the main worker continues processing sales and tickets.

- `FAILED` means delivery failed and the worker will retry after `next_retry_at`.
- `DEAD_LETTER` means the notification reached the retry limit.
- `SENT` means the worker sent the email successfully.

### Retry settings

```env
EMAIL_RETRY_ENABLED=true
EMAIL_RETRY_INTERVAL=1m
EMAIL_RETRY_METRICS_HOST=0.0.0.0
EMAIL_RETRY_METRICS_PORT=9092
```

The worker uses exponential backoff with a maximum delay of one hour. After five failed attempts, it marks the notification as `DEAD_LETTER`.

## Email events

Email providers can send webhook events to track what happens after the worker sends an email.

- `DELIVERED`
- `OPENED`
- `CLICKED`
- `BOUNCED`

The following request records an email open.

```bash
curl -X POST http://localhost:8080/webhooks/email-events \
  -H 'Content-Type: application/json' \
  -H 'X-Webhook-Secret: change-me-email-webhook-secret' \
  -d '{
    "saleId": "generated-sale-uuid",
    "eventType": "OPENED",
    "occurredAt": "2026-05-30T18:30:00Z",
    "providerEventId": "provider-event-123"
  }'
```

These events update `email_notifications` to track deliveries, opens, clicks,
and bounces. Only a sending failure triggers an automatic retry. An unopened
email does not trigger a retry.

### External provider settings

```env
EMAIL_PROVIDER=generic
EMAIL_WEBHOOK_SECRET=change-me-email-webhook-secret
PAYMENT_WEBHOOK_SECRET=change-me-payment-webhook-secret
METRICS_PROTECTED=false
PUBLIC_RATE_LIMIT_ENABLED=true
PUBLIC_RATE_LIMIT_REQUESTS_PER_SECOND=5
PUBLIC_RATE_LIMIT_BURST=10
WORKER_METRICS_HOST=0.0.0.0
EMAIL_RETRY_METRICS_HOST=0.0.0.0
EMAIL_RETRY_METRICS_PORT=9092
```

### Supported provider

- `generic` uses a simple internal payload for development that you can adapt to other providers.

### Potential future adapters

- `sendgrid`
- `ses`
- `mailgun`
- `postmark`

## Local authentication

Some endpoints require an API key in the `X-API-Key` header. The migrations create the following development keys.

| Local API key | Role |
| --- | --- |
| `dev-admin-key` | `ADMIN` |
| `dev-support-key` | `SUPPORT` |
| `dev-check-in-key` | `CHECK_IN` |
| `dev-payment-provider-key` | `PAYMENT_PROVIDER` |

### Endpoint permissions

| Endpoint | Access |
| --- | --- |
| `POST /sales` | Public |
| `POST /sales/:saleId/payment-intents` | Public |
| `POST /sales/:saleId/payments` | `PAYMENT_PROVIDER` or `ADMIN` |
| `POST /webhooks/payments` | Webhook signed with `PAYMENT_WEBHOOK_SECRET` |
| `GET /sales-events/:salesEventId/sales` | `SUPPORT` or `ADMIN` |
| `GET /sales-events/:salesEventId/sales/:saleId` | `SUPPORT` or `ADMIN` |
| `POST /sales-events/:salesEventId/check-ins` | `CHECK_IN` or `ADMIN` |
| `/healthz` | Public |
| `/metrics` | Public by default in `development`. Restricted to `ADMIN` in environments with metrics protection enabled. |

Outside development, set `WORKER_METRICS_HOST=127.0.0.1` to restrict worker
metrics to the local machine or container.

## Check in a ticket

Each issued ticket has a QR code that encodes `issued_ticket:{issuedTicketId}`. Send that value as `ticketCode` when checking in at the event.

```bash
curl -X POST http://localhost:8080/sales-events/11111111-1111-1111-1111-111111111111/check-ins \
  -H 'Content-Type: application/json' \
  -H 'X-API-Key: dev-check-in-key' \
  -d '{
    "ticketCode": "issued_ticket:generated-issued-ticket-uuid"
  }'
```

**Expected response**

```json
{
  "checkInId": "generated-check-in-uuid",
  "issuedTicketId": "generated-issued-ticket-uuid",
  "salesEventId": "11111111-1111-1111-1111-111111111111",
  "saleId": "generated-sale-uuid",
  "ticketId": "22222222-2222-2222-2222-222222222222",
  "ticketName": "General Admission",
  "customerId": "customer-001",
  "customerName": "Ada Lovelace",
  "checkedInAt": "2026-05-22T12:00:00Z"
}
```

Each ticket can be checked in only once. The `ticket_check_ins` table enforces a unique constraint on `issued_ticket_id`, so scanning the same QR code again returns a conflict response.

## Query sales

List sales for an event.

```bash
curl 'http://localhost:8080/sales-events/11111111-1111-1111-1111-111111111111/sales?page=1&pageSize=20&status=COMPLETED' \
  -H 'X-API-Key: dev-support-key'
```

### Query parameters

- `page` selects the current page. The default is `1`.
- `pageSize` sets the number of results per page. The default is `20` and the maximum is `100`.
- `status` filters by `PENDING_PAYMENT`, `COMPLETED`, or `FAILED`.
- `eventName` matches part of the event name.

To retrieve a specific sale for an event, include the sale ID in the URL.

```bash
curl 'http://localhost:8080/sales-events/11111111-1111-1111-1111-111111111111/sales/generated-sale-uuid' \
  -H 'X-API-Key: dev-support-key'
```

Run the smoke test to verify the analytics export with the local support key.

```bash
scripts/smoke-analytics-export-api-key.sh
```

The script defaults to `SALES_SUPPORT_API_KEY=dev-support-key` and checks that an invalid key returns `401`.

## Observability

### Metrics endpoints

- API: `http://localhost:8080/metrics`
- Worker: `http://localhost:9091/metrics`
- Email Retry Worker: `http://localhost:9092/metrics`

### Key metrics

- `http_requests_total`
- `http_request_duration_seconds`
- `sales_created_total`
- `payments_processed_total`
- `payment_webhook_replays_total`
- `events_published_total`
- `outbox_events_processed_total`
- `worker_sales_processed_total`
- `worker_messages_processed_total`
- `worker_message_processing_duration_seconds`
- `ticket_delivery_total`
- `issued_tickets_total`
- `check_ins_created_total`

### Logs and dashboards

- The Go services write structured JSON logs.
- The services redact sensitive fields such as email addresses, recipients, and secrets.
- Promtail collects logs from Docker containers and forwards them to Loki.
- Grafana comes with Prometheus and Loki data sources.
- Open the business journey dashboard at `http://localhost:3000/d/sales-business-journey/sales-business-journey`.
- See the [dashboard walkthrough](docs/business-journey-dashboard.md).

### Grafana Explore queries

```logql
{service="api"}
{service="worker"}
{service="email-retry-worker"}
{service="worker"} |= "ticket email delivered"
{service="email-retry-worker"} |= "retry ticket email"
{service="worker"} | json | sale_id="generated-sale-uuid"
{service=~"api|worker|email-retry-worker"} | json | correlation_id="corr-generated-uuid"
{service=~"api|worker|email-retry-worker"} | json | transaction_id="sale-uuid"
```

### Prometheus queries

```promql
sum by (status, provider) (payments_processed_total)
sum by (status, provider) (payment_webhook_replays_total)
sum by (status) (ticket_delivery_total)
sum by (queue, status) (worker_messages_processed_total)
histogram_quantile(0.95, sum by (le, queue) (rate(worker_message_processing_duration_seconds_bucket[5m])))
```

## Tests

Unit tests live alongside the Go packages they cover. Run them with the following command.

```bash
make test
```

## Code quality

Format the code and apply automatic fixes.

```bash
make lint-fix
```

Run the linter without changing files.

```bash
make lint
```

Install the local pre-commit hook.

```bash
make install-hooks
```

The hook runs `make lint-fix` and `make test`. If it changes any files, it stops the commit so you can review and stage the changes.

### Run integration tests with Docker Compose

```bash
make test-integration
```

The integration test starts `postgres`, `rabbitmq`, `migrate`, `api`, and `worker`
and applies the versioned migrations. It creates a sale, waits for the worker
to reserve tickets, creates a payment intent, and confirms payment with a
signed webhook. It then waits for ticket and QR code issuance, checks in a
ticket, and verifies that a second scan of the same QR code fails. It also
checks that a failed payment restores inventory.

### Run controlled failure scenarios for an operations demo

```bash
scripts/run-failure-scenarios.sh
```

The script covers duplicate payments, delayed consumers, persistent email
failures, and outbox retries and dead-letter handling. See the
[failure scenarios guide](docs/failure-scenarios.md) for instructions on
running individual scenarios and checking the expected results.

### Apply migrations manually

```bash
make migrate
```

### Project structure

- `internal/httpapi/router_test.go` tests Gin handlers, HTTP validation, and event publishing with fakes.
- `internal/httpapi/sales_store.go` isolates SQL in a PostgreSQL store so you can test the router without a live database.
- `internal/notification` builds and sends emails with QR codes attached as PNG files.

## Core events

- The API publishes `SALE_CREATED` after validating the sale.
- When payment succeeds, the API records `SALE_COMPLETED` in the outbox and the worker publishes it to RabbitMQ.
- When a reservation or payment fails, the system records `SALE_FAILED` in the outbox.

### RabbitMQ message context

- AMQP headers
  - `x-request-id`
  - `x-correlation-id`
  - `x-transaction-id`
- Event payloads
  - `SALE_CREATED` includes `metadata.requestId`, `metadata.correlationId`, and `metadata.transactionId`.
  - `SALE_COMPLETED` includes the same `metadata` block retrieved from the sale.
  - `SALE_FAILED` includes `metadata` in the payload stored in the outbox.
- Trace context
  - When OpenTelemetry is enabled, the publisher injects W3C headers such as
    `traceparent` and `baggage`. The worker extracts them before processing the message.

The worker builds the logging context from AMQP headers and the message
payload. Incoming headers take precedence. The worker fills in missing
fields from the payload’s `metadata`.

## Outbox retries

The `outbox_events` table tracks the publication status of each event.

- `PENDING` means the event is waiting for its first publication attempt.
- `FAILED` means the last attempt failed and the worker will retry after `next_attempt_at`.
- `PUBLISHED` means publication succeeded.
- `DEAD_LETTER` means the event reached the retry limit.

The worker attempts to publish `PENDING` or `FAILED` events when
`next_attempt_at <= NOW()`. On failure, it increments `attempts`, records
`last_error`, and schedules a retry using exponential backoff capped at
one hour. After five failed attempts, the event moves to `DEAD_LETTER`.

The publisher uses RabbitMQ publisher confirms and `mandatory=true`. The
outbox marks an event as `PUBLISHED` only after the broker confirms publication
and the message clears routing without being returned. If the broker sends a
`nack`, returns an unroutable message, or fails to confirm before the context
deadline, the event remains eligible for retries until it reaches `DEAD_LETTER`.

## Next steps

- Prepare dashboards that highlight the business journey and controlled failure scenarios.
