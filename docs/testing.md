# Testing

## Test strategy

The project uses Go’s standard `testing` package for unit tests and the
`integration` build tag for integration tests. It uses no external Go test framework.

## Test organization

- `internal/analyticsdb/*_test.go`
  - Covers filters, limits, null handling, UTC timestamps, and document assembly.
  - Uses `Queryer` and `pgx.Rows` test doubles to verify error propagation and row cleanup without a PostgreSQL server.
- `internal/httpapi/router_test.go`
  - Tests handlers, authentication, rate limiting, webhooks, and payloads.
- `internal/outbox/publisher_test.go`
  - Covers retry backoff, error message truncation, and routing by event type.
- `internal/retention/cleaner_test.go`
  - Tests retention rules with a fake database.
- `internal/worker/ticket_delivery_processor_test.go`
  - tests sender selection and the AMQP handler. Invalid messages must stop before preparation. Valid messages carry correlation metadata through delivery and return any delivery error.
- `internal/worker/ticket_delivery_workflow_test.go`
  - exercises delivery with a decoded `SaleCompleted` event. Checks skipped and successful deliveries, operation order, email contents, and error handling when preparation, sending or status updates fail.
- `internal/worker/ticket_delivery_helpers_test.go`
  - provides the shared email fixture and a spy that records store and sender calls without PostgreSQL, RabbitMQ or SMTP.
- `internal/worker/ticket_delivery_issue_test.go`
  - covers per-type quantities and sequences, deterministic IDs, QR payloads and PNG dimensions, replay, and failures while reading sale items or inserting tickets.
- `internal/worker/ticket_delivery_retry_test.go`
  - covers retry scheduling, the attempt limit, error truncation, per-sale correlation and batch behavior on load, send and persistence failures.
- `tests/integration/email_retry_test.go`
  - verifies that locked notifications are skipped, successful retries reuse existing tickets and the fifth failure moves a notification to `DEAD_LETTER`.
- `cmd/migrate/main_test.go`
  - Covers basic parsing in the migration runner.
- `internal/observability/*_test.go`
  - Covers logging, redaction, HTTP and AMQP correlation, metrics, and telemetry configuration.
  - Uses `httptest` as a local OTLP collector to verify trace, metric, and log exports.
  - Restores the global logger and OpenTelemetry settings after each test.
- `tests/integration/sales_flow_test.go`
  - Exercises the end-to-end sales workflow with real services.

## Behavioral coverage

### Well-tested behavior

- Core HTTP validation
- API key authentication
- Webhook protection
- Rate limiting on public endpoints
- Duplicate check-in prevention
- Outbox retry backoff
- Email retry backoff
- Migration runner parsing
- Successful and failed payments in the integration workflow

### Apparent gaps

The review found no dedicated unit tests for the following files.

- `internal/worker/sales_processor.go`
- `internal/httpapi/sales_store.go` at the store and SQL level
- `internal/notification/mailer.go`

Many transaction rules appear to reside in the PostgreSQL store, so coverage
of those rules likely depends primarily on integration tests.

<a name="pendências-e2e"></a>

### Open E2E issues

The local run on December 18, 2026 recorded these cases in `journey.log` and
`journey.xml`. To reproduce them, run `npm run test:portfolio` in OptiFlow
as described in the [integration guide](https://github.com/VarnerDamascenoJr/OptiFlow/blob/main/docs/portfolio-e2e.md).
Source line numbers refer to commit `83a1df3`.

#### E2E-01 · Sales Event · Validate the event ID when creating a sale

- [ ] Fix `reject invalid sale / event UUID`. An otherwise valid `POST /sales`
  request with `salesEventId` set to `invalid` returned HTTP 500 and exposed
  `SQLSTATE 22P02`. The value reaches the query at
  `internal/httpapi/sales_service.go:94` without UUID validation.
- **Acceptance criteria** — Return HTTP 400 and identify the field. Keep
  PostgreSQL details private, do not publish the sale, and leave reservations
  unchanged. Valid requests must still return HTTP 202.

#### E2E-02 · Sales Event · Validate each ticket ID

- [ ] Fix `reject invalid sale / ticket UUID`. A `POST /sales` request with a
  valid event and `items[0].ticketId` set to `invalid` returned HTTP 500 with
  `SQLSTATE 22P02`. The query runs at `internal/httpapi/sales_service.go:133`.
- **Acceptance criteria** — Return HTTP 400 with the item index and no SQL
  error details. Prevent partial reservations even when an invalid ticket
  follows a valid one.

#### E2E-03 · Sales Event · Require a payment decision in the webhook

- [ ] Fix `signed webhook without a decision is a client error and leaves the sale pending`.
  Create a valid payment intent and sign the `POST /webhooks/payments` body
  without `status`. The response returned HTTP 500 and exposed the
  `payments_status_allowed` constraint and `SQLSTATE 23514`. The shared
  validation logic accepts an empty value at `internal/httpapi/validation.go:48,76-85`.
- **Acceptance criteria** — Return HTTP 400 without exposing internal details.
  Keep the sale pending, preserve the reservation and payment intent, and
  emit no completion event. Continue processing `APPROVED` and `FAILED`
  decisions and handling repeated deliveries idempotently.

## Mocks and test doubles

- `router_test.go` uses `fakeSalesStore`, `fakePublisher`, and `fakeAuthStore`.
- `cleaner_test.go` uses `fakeDB`.
- Retry and backoff tests exercise pure logic without external infrastructure.

## Test commands

| Task | Command |
| --- | --- |
| Run unit tests | `make test` |
| Measure coverage | `make test-cover` |
| Run integration tests | `make test-integration` |

To test a single package, replace `./internal/httpapi` in the example as needed.

```bash
docker run --rm -v "$(pwd)":/app -w /app golang:1.22-alpine go test ./internal/httpapi
```

### Verify distributed traces

Use the observability network configured in Compose and run the following command.

```bash
COMPOSE_FILE=docker-compose.yml:tests/integration/telemetry.compose.yml \
OTEL_ENABLED=true INTEGRATION_TEMPO_URL=http://localhost:3200 \
make test-integration
```

The Compose overlay starts a test Collector and Tempo instance with sampling
disabled. The test looks for the sale and reservation spans in one trace and
the payment, outbox, ticket issuance, and email delivery spans in another.
The sale IDs connect the two traces. Payment starts a new HTTP request and
can have its own trace.

The default test SMTP configuration uses `LogSender`. This verifies the
send step without confirming delivery to a real email provider. CI runs
the trace check automatically.

## Type checking and linting

- Go checks types as part of `go test` and `go build`. There is no separate `typecheck` command.
- `make lint` runs `golangci-lint` in a container.
- `make fmt` runs `gofmt` in a container.

## Validation recorded during the original review

- `make test` passed.
- `docker compose build api worker migrate` succeeded.
- The reviewer could not run `go test ./...` or `go build ./...` on the host because `go` was unavailable.
- The review did not include an integration test run.

## Guidelines for new tests

- Keep unit tests for local rules alongside the package they cover.
- Use simple test doubles for HTTP router tests.
- Use integration tests for rules that depend on transactions, locking, the outbox, or consistency across PostgreSQL and RabbitMQ.
- For payment changes, always cover the following cases.
  - Approved sales
  - Failed sales
  - Webhook idempotency
  - Ticket issuance and duplicate prevention
  - Inventory restoration
