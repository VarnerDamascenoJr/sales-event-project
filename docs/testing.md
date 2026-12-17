# Testing

## Estratégia de testes identificada

- `Fato confirmado`: o projeto usa testes unitários com o pacote padrão `testing`.
- `Fato confirmado`: existe um teste de integração com build tag `integration`.
- `Fato confirmado`: não há framework externo de testes além do padrão da linguagem.

## Organização

- `internal/analyticsdb/*_test.go`
  - cobre filtros, limites, mapeamento de valores nulos, UTC e composição do documento;
  - valida propagação de erros e fechamento das linhas usando doubles de `Queryer` e `pgx.Rows`, sem PostgreSQL externo.
- `internal/httpapi/router_test.go`
  - valida handlers, autenticação, rate limit, webhooks e payloads.
- `internal/outbox/publisher_test.go`
  - cobre backoff, trim de erro e roteamento de tipos de evento.
- `internal/retention/cleaner_test.go`
  - cobre retenção com fake DB.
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
  - cobre parsing básico do runner de migrations.
- `internal/observability/*_test.go`
  - cobre logging, redação, correlação HTTP/AMQP, métricas e configuração de telemetria;
  - usa `httptest` como coletor OTLP local para validar exportação de traces, métricas e logs;
  - restaura os globals do logger e do OpenTelemetry ao terminar cada teste.
- `tests/integration/sales_flow_test.go`
  - cobre fluxo ponta a ponta com serviços reais.

## Cobertura comportamental observável

### Bem coberto

- validações HTTP centrais;
- autenticação por API key;
- proteção de webhooks;
- rate limit público;
- check-in duplicado;
- backoff de outbox;
- backoff de email retry;
- parsing do runner de migration;
- fluxo de integração aprovado e falho.

### Lacunas aparentes

- `Fato confirmado`: não há testes unitários dedicados para:
  - `internal/worker/sales_processor.go`;
  - `internal/httpapi/sales_store.go` em nível de store/SQL;
  - `internal/notification/mailer.go`.
- `Inferência`: boa parte das regras transacionais está concentrada no store PostgreSQL e depende principalmente do teste de integração para cobertura real.

## Mocks e doubles

- `Fato confirmado`: `router_test.go` usa `fakeSalesStore`, `fakePublisher` e `fakeAuthStore`.
- `Fato confirmado`: `cleaner_test.go` usa `fakeDB`.
- `Fato confirmado`: os testes de retry/backoff são puros, sem infraestrutura externa.

## Comandos disponíveis

- Testes unitários:
  - `make test`
- Cobertura:
  - `make test-cover`
- Integração:
  - `make test-integration`
- Testes diretos em pacote específico:
  - `docker run --rm -v "$(pwd)":/app -w /app golang:1.22-alpine go test ./internal/httpapi`
  - ajuste o pacote conforme necessário.

Para verificar tambem os traces da jornada, use a rede de observabilidade
prevista pelo Compose e execute:

```bash
COMPOSE_FILE=docker-compose.yml:tests/integration/telemetry.compose.yml \
OTEL_ENABLED=true INTEGRATION_TEMPO_URL=http://localhost:3200 \
make test-integration
```

O overlay inicia um Collector e um Tempo de teste sem sampling. O teste procura
os spans de venda e reserva no mesmo trace e os de pagamento, outbox, emissao de
ticket e envio de email em outro trace, correlacionados pelos IDs da venda. O
pagamento e uma nova requisicao HTTP e nao precisa compartilhar o trace inicial.
Com o SMTP padrao de teste, o envio de email usa o `LogSender`; nao confirma
entrega a um provedor real. O CI executa essa verificacao automaticamente.

## Typecheck e lint

- `Fato confirmado`: não existe comando separado de `typecheck`; em Go isso vem embutido em `go test`/`go build`.
- `Fato confirmado`: lint usa `golangci-lint` via contêiner (`make lint`).
- `Fato confirmado`: formatação usa `gofmt` via contêiner (`make fmt`).

## Validação executada nesta análise

- `Fato confirmado`: `make test` executou com sucesso.
- `Fato confirmado`: `docker compose build api worker migrate` executou com sucesso.
- `Fato confirmado`: `go test ./...` e `go build ./...` não rodaram no host porque `go` não está instalado.
- `Fato confirmado`: os testes de integração não foram executados nesta análise.

## Padrões recomendados para novos testes

- Preferir testes unitários próximos ao pacote quando a regra for local.
- Usar doubles simples quando o alvo for o roteador HTTP.
- Usar integração quando a regra depender de transação, locking, outbox ou consistência com PostgreSQL/RabbitMQ.
- Em mudanças de pagamento, cobrir sempre:
  - venda aprovada;
  - venda falha;
  - idempotência de webhook;
  - emissão/duplicação de tickets;
  - restauração de estoque.
