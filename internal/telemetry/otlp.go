package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const serviceName = "workmesh"

// Span represents a single trace span emitted to Blazo over OTLP/HTTP JSON.
type Span struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	Name         string
	Kind         int
	StartTime    time.Time
	EndTime      time.Time
	Attributes   map[string]any
	Err          error
}

// OTLP/HTTP JSON wire structures consumed by Blazo Collector.
type otlpAnyValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
	IntValue    *int64   `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type otlpEvent struct {
	TimeUnixNano string         `json:"timeUnixNano"`
	Name         string         `json:"name"`
	Attributes   []otlpKeyValue `json:"attributes,omitempty"`
}

type otlpSpan struct {
	TraceID           string         `json:"traceId"`
	SpanID            string         `json:"spanId"`
	ParentSpanID      string         `json:"parentSpanId,omitempty"`
	Name              string         `json:"name"`
	Kind              int            `json:"kind,omitempty"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	EndTimeUnixNano   string         `json:"endTimeUnixNano,omitempty"`
	Attributes        []otlpKeyValue `json:"attributes,omitempty"`
	Events            []otlpEvent    `json:"events,omitempty"`
	Status            *otlpStatus    `json:"status,omitempty"`
}

type otlpScopeSpans struct {
	Scope map[string]string `json:"scope,omitempty"`
	Spans []otlpSpan        `json:"spans"`
}

type otlpResource struct {
	Attributes []otlpKeyValue `json:"attributes,omitempty"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type exportTraceServiceRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

// Client exports trace spans via OTLP/HTTP JSON (/v1/traces) to Blazo.
// When endpoint is empty, Client operates as a zero-overhead no-op.
type Client struct {
	tracesURL  string
	enabled    bool
	httpClient *http.Client

	mu     sync.RWMutex
	closed bool
	ch     chan otlpSpan
	done   chan struct{}
}

// NewClient creates a Blazo OTLP/HTTP JSON trace exporter.
// If endpoint is empty or whitespace, it returns a no-op client.
func NewClient(endpoint string) *Client {
	clean := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if clean == "" {
		return &Client{enabled: false}
	}
	tracesURL := clean
	if !strings.HasSuffix(clean, "/v1/traces") {
		tracesURL = clean + "/v1/traces"
	}

	c := &Client{
		tracesURL: tracesURL,
		enabled:   true,
		httpClient: &http.Client{
			Timeout: 3 * time.Second,
		},
		ch:   make(chan otlpSpan, 256),
		done: make(chan struct{}),
	}
	go c.runWorker()
	return c
}

// IsEnabled reports whether telemetry export is active.
func (c *Client) IsEnabled() bool {
	return c != nil && c.enabled
}

// EmitSpan enqueues a span for asynchronous OTLP/HTTP JSON delivery.
func (c *Client) EmitSpan(_ context.Context, s Span) {
	if c == nil || !c.enabled {
		return
	}

	now := time.Now().UTC()
	start := s.StartTime
	if start.IsZero() {
		start = now
	}
	end := s.EndTime
	if end.IsZero() || end.Before(start) {
		end = start
	}

	traceID := strings.TrimSpace(s.TraceID)
	if traceID == "" {
		traceID = newRandomHex(16)
	}
	spanID := strings.TrimSpace(s.SpanID)
	if spanID == "" {
		spanID = newRandomHex(8)
	}
	kind := s.Kind
	if kind == 0 {
		kind = 1
	}

	status := &otlpStatus{Code: 1}
	var events []otlpEvent
	if s.Err != nil {
		status = &otlpStatus{
			Code:    2,
			Message: s.Err.Error(),
		}
		errType := "Error"
		if s.Attributes != nil {
			if t, ok := s.Attributes["error.type"].(string); ok && t != "" {
				errType = t
			}
		}
		events = append(events, otlpEvent{
			TimeUnixNano: formatNano(end),
			Name:         "exception",
			Attributes: toOtlpAttributes(map[string]any{
				"exception.type":    errType,
				"exception.message": s.Err.Error(),
			}),
		})
	}

	span := otlpSpan{
		TraceID:           traceID,
		SpanID:            spanID,
		ParentSpanID:      strings.TrimSpace(s.ParentSpanID),
		Name:              s.Name,
		Kind:              kind,
		StartTimeUnixNano: formatNano(start),
		EndTimeUnixNano:   formatNano(end),
		Attributes:        toOtlpAttributes(s.Attributes),
		Events:            events,
		Status:            status,
	}

	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return
	}
	select {
	case c.ch <- span:
	default:
		// Drop span rather than blocking caller if collector queue is full.
	}
}

// Shutdown flushes all pending spans and stops the background exporter worker.
func (c *Client) Shutdown(ctx context.Context) error {
	if c == nil || !c.enabled {
		return nil
	}

	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.ch)
	}
	c.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) runWorker() {
	defer close(c.done)
	for first := range c.ch {
		batch := make([]otlpSpan, 1, 32)
		batch[0] = first
	drain:
		for len(batch) < 32 {
			select {
			case next, ok := <-c.ch:
				if !ok {
					break drain
				}
				batch = append(batch, next)
			default:
				break drain
			}
		}
		c.sendBatch(batch)
	}
}

func (c *Client) sendBatch(spans []otlpSpan) {
	reqPayload := exportTraceServiceRequest{
		ResourceSpans: []otlpResourceSpans{
			{
				Resource: otlpResource{
					Attributes: toOtlpAttributes(map[string]any{
						"service.name": serviceName,
					}),
				},
				ScopeSpans: []otlpScopeSpans{
					{
						Scope: map[string]string{
							"name":    serviceName,
							"version": "1.0.0",
						},
						Spans: spans,
					},
				},
			},
		},
	}

	body, err := json.Marshal(reqPayload)
	if err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tracesURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

func formatNano(t time.Time) string {
	return fmt.Sprintf("%d", t.UnixNano())
}

func newRandomHex(byteLen int) string {
	b := make([]byte, byteLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func toOtlpAttributes(attrs map[string]any) []otlpKeyValue {
	if len(attrs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(attrs))
	for k, v := range attrs {
		if v != nil {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)

	res := make([]otlpKeyValue, 0, len(keys))
	for _, k := range keys {
		v := attrs[k]
		switch val := v.(type) {
		case string:
			s := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &s}})
		case bool:
			b := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{BoolValue: &b}})
		case int:
			i := int64(val)
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{IntValue: &i}})
		case int64:
			i := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{IntValue: &i}})
		case float64:
			d := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{DoubleValue: &d}})
		default:
			if b, err := json.Marshal(val); err == nil {
				s := string(b)
				res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &s}})
			} else {
				s := fmt.Sprintf("%v", val)
				res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &s}})
			}
		}
	}
	return res
}
