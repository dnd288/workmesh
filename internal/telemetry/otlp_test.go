package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestOTLPClientNoOpWhenEndpointEmpty(t *testing.T) {
	c := NewClient("")
	if c.IsEnabled() {
		t.Fatalf("expected no-op client when endpoint is empty")
	}
	c.EmitSpan(context.Background(), Span{Name: "ignored"})
	if err := c.Shutdown(context.Background()); err != nil {
		t.Fatalf("unexpected shutdown error: %v", err)
	}
}

func TestOTLPClientDeliversBlazoWireFormat(t *testing.T) {
	var (
		mu          sync.Mutex
		requests    []exportTraceServiceRequest
		paths       []string
		contentType string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req exportTraceServiceRequest
		if err := json.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, req)
		paths = append(paths, r.URL.Path)
		contentType = r.Header.Get("Content-Type")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	if !c.IsEnabled() {
		t.Fatalf("expected enabled client")
	}

	now := time.Now().UTC()
	c.EmitSpan(context.Background(), Span{
		TraceID:      "run_123",
		SpanID:       "att_1",
		ParentSpanID: "stx_1",
		Name:         "executor.muse_coder",
		StartTime:    now.Add(-200 * time.Millisecond),
		EndTime:      now,
		Attributes: map[string]any{
			"profile.id":          "muse_coder",
			"usage.input_tokens":  int64(420),
			"usage.cost_usd":      0.012,
			"attempt.is_fallback": false,
		},
	})

	c.EmitSpan(context.Background(), Span{
		TraceID:   "run_123",
		SpanID:    "att_err",
		Name:      "executor.failed",
		StartTime: now,
		EndTime:   now.Add(10 * time.Millisecond),
		Attributes: map[string]any{
			"error.type": "RateLimitError",
		},
		Err: errors.New("429 too many requests"),
	})

	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Shutdown(shutCtx); err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}

	// Emitting after shutdown must remain safe no-op.
	c.EmitSpan(context.Background(), Span{Name: "after_shutdown"})

	mu.Lock()
	defer mu.Unlock()

	if contentType != "application/json" {
		t.Fatalf("expected application/json content-type, got %q", contentType)
	}
	if len(requests) == 0 {
		t.Fatalf("expected at least 1 OTLP request")
	}
	for _, p := range paths {
		if p != "/v1/traces" {
			t.Fatalf("expected /v1/traces path, got %q", p)
		}
	}

	var allSpans []otlpSpan
	for _, req := range requests {
		if len(req.ResourceSpans) != 1 {
			t.Fatalf("expected 1 resourceSpans, got %d", len(req.ResourceSpans))
		}
		rs := req.ResourceSpans[0]
		foundSvc := false
		for _, kv := range rs.Resource.Attributes {
			if kv.Key == "service.name" && kv.Value.StringValue != nil && *kv.Value.StringValue == "workmesh" {
				foundSvc = true
			}
		}
		if !foundSvc {
			t.Fatalf("missing resource attribute service.name=workmesh: %+v", rs.Resource.Attributes)
		}
		if len(rs.ScopeSpans) != 1 {
			t.Fatalf("expected 1 scopeSpans, got %d", len(rs.ScopeSpans))
		}
		allSpans = append(allSpans, rs.ScopeSpans[0].Spans...)
	}

	if len(allSpans) != 2 {
		t.Fatalf("expected 2 spans delivered, got %d", len(allSpans))
	}

	sp0 := allSpans[0]
	if sp0.TraceID != "run_123" || sp0.SpanID != "att_1" || sp0.ParentSpanID != "stx_1" {
		t.Fatalf("unexpected span ids: %+v", sp0)
	}
	if sp0.Status == nil || sp0.Status.Code != 1 {
		t.Fatalf("expected OK status code 1, got %+v", sp0.Status)
	}

	sp1 := allSpans[1]
	if sp1.Status == nil || sp1.Status.Code != 2 || sp1.Status.Message != "429 too many requests" {
		t.Fatalf("expected ERROR status on second span, got %+v", sp1.Status)
	}
	if len(sp1.Events) != 1 || sp1.Events[0].Name != "exception" {
		t.Fatalf("expected exception event on error span, got %+v", sp1.Events)
	}
}
