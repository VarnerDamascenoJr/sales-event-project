//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/rabbitmq/amqp091-go"
	"github.com/varner/sales-event-project/internal/correlation"
	"github.com/varner/sales-event-project/internal/messaging"
	"github.com/varner/sales-event-project/internal/observability"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRabbitMQPreservesTraceAndCorrelationContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previousProvider, previousPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	defer func() {
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown tracer: %v", err)
		}
	}()

	broker, err := messaging.ConnectWithRetry(ctx, rabbitMQURL(), "sales.exchange", nil, 3, time.Second)
	if err != nil {
		t.Fatalf("connect publisher: %v", err)
	}
	defer func() {
		if err := broker.Close(); err != nil {
			t.Errorf("close publisher: %v", err)
		}
	}()
	conn, err := amqp091.Dial(rabbitMQURL())
	if err != nil {
		t.Fatalf("connect consumer: %v", err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close consumer connection: %v", err)
		}
	}()
	channel, err := conn.Channel()
	if err != nil {
		t.Fatalf("open consumer channel: %v", err)
	}
	defer func() {
		if err := channel.Close(); err != nil {
			t.Errorf("close consumer channel: %v", err)
		}
	}()
	queue, err := channel.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("declare isolated queue: %v", err)
	}
	if err := channel.QueueBind(queue.Name, queue.Name, "sales.exchange", false, nil); err != nil {
		t.Fatalf("bind queue: %v", err)
	}
	deliveries, err := channel.Consume(queue.Name, "", false, true, false, false, nil)
	if err != nil {
		t.Fatalf("consume queue: %v", err)
	}

	member, err := baggage.NewMember("tenant", "demo")
	if err != nil {
		t.Fatalf("create baggage member: %v", err)
	}
	bag, err := baggage.New(member)
	if err != nil {
		t.Fatalf("create baggage: %v", err)
	}
	metadata := correlation.Metadata{RequestID: "req-test", CorrelationID: "corr-test", TransactionID: "txn-test"}
	ctx = baggage.ContextWithBaggage(ctx, bag)
	ctx = correlation.ContextWithMetadata(ctx, metadata)
	ctx, parent := otel.Tracer("integration-test").Start(ctx, "request")
	defer parent.End()
	if err := broker.PublishJSON(ctx, queue.Name, map[string]string{"event": "test"}); err != nil {
		t.Fatalf("publish message: %v", err)
	}
	published := recorder.Ended()
	if len(published) != 1 || published[0].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("expected one publish span with request parent, got %v", published)
	}

	select {
	case delivery, ok := <-deliveries:
		if !ok {
			t.Fatal("consumer channel closed before delivery")
		}
		messageCtx, span := observability.StartMessageSpan(context.Background(), delivery, "consume test")
		span.End()
		ended := recorder.Ended()
		if len(ended) != 2 {
			t.Fatalf("expected publish and consumer spans, got %d", len(ended))
		}
		consumer := ended[1]
		if consumer.Parent().SpanID() != published[0].SpanContext().SpanID() || consumer.SpanContext().TraceID() != parent.SpanContext().TraceID() {
			t.Fatal("consumer did not continue the published trace")
		}
		if baggage.FromContext(messageCtx).Member("tenant").Value() != "demo" {
			t.Fatal("baggage did not reach consumer")
		}
		if got := correlation.FromAMQPHeaders(delivery.Headers); got != metadata {
			t.Fatalf("correlation metadata changed: got %+v", got)
		}
		if err := delivery.Ack(false); err != nil {
			t.Fatalf("acknowledge delivery: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("waiting for delivery: %v", ctx.Err())
	}
}
