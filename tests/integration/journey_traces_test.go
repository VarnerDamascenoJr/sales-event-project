//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type tempoSearch struct {
	Traces []struct {
		TraceID string `json:"traceID"`
	} `json:"traces"`
}

type tempoTrace struct {
	ResourceSpans []struct {
		ScopeSpans []struct {
			Spans []struct {
				Name       string `json:"name"`
				Attributes []struct {
					Key   string `json:"key"`
					Value struct {
						StringValue string `json:"stringValue"`
					} `json:"value"`
				} `json:"attributes"`
			} `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"batches"`
}

// assertJourneyTraces verifies each asynchronous branch independently. Payment
// arrives as a separate HTTP request and can start a different trace from sale.
func assertJourneyTraces(t *testing.T, tempoURL, correlationID, saleID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second}
	query := url.Values{"q": {fmt.Sprintf(`{ span.correlation_id = %q }`, correlationID)}, "limit": {"50"}}
	searchURL := strings.TrimRight(tempoURL, "/") + "/api/search?" + query.Encode()
	var last string
	for {
		var search tempoSearch
		if err := readTempoJSON(ctx, client, searchURL, &search); err != nil {
			last = err.Error()
		} else {
			var saleBranch, paymentBranch bool
			var traceFailure string
			for _, trace := range search.Traces {
				var result tempoTrace
				traceURL := strings.TrimRight(tempoURL, "/") + "/api/traces/" + url.PathEscape(trace.TraceID)
				if err := readTempoJSON(ctx, client, traceURL, &result); err != nil {
					traceFailure = err.Error()
					continue
				}
				names := correlatedSpanNames(result, correlationID, saleID)
				saleBranch = saleBranch || hasSpans(names, "sale.accept", "sale.reserve")
				paymentBranch = paymentBranch || hasSpans(names, "payment.persist", "outbox.enqueue", "outbox.publish", "ticket.issue", "email.send")
			}
			if saleBranch && paymentBranch {
				return
			}
			last = fmt.Sprintf("found %d traces, sale branch=%t, payment branch=%t, trace error=%q", len(search.Traces), saleBranch, paymentBranch, traceFailure)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("correlated journey spans not observed in Tempo: %s", last)
		case <-time.After(time.Second):
		}
	}
}

func correlatedSpanNames(trace tempoTrace, correlationID, saleID string) map[string]bool {
	names := make(map[string]bool)
	for _, resource := range trace.ResourceSpans {
		for _, scope := range resource.ScopeSpans {
			for _, span := range scope.Spans {
				attrs := make(map[string]string)
				for _, attr := range span.Attributes {
					attrs[attr.Key] = attr.Value.StringValue
				}
				if attrs["correlation_id"] == correlationID && attrs["transaction_id"] == saleID {
					names[span.Name] = true
				}
			}
		}
	}
	return names
}

func hasSpans(names map[string]bool, required ...string) bool {
	for _, name := range required {
		if !names[name] {
			return false
		}
	}
	return true
}

func readTempoJSON(ctx context.Context, client *http.Client, endpoint string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Tempo returned HTTP %d", response.StatusCode)
	}
	return json.NewDecoder(response.Body).Decode(target)
}
