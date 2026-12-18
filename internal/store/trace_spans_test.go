package store

import (
	"context"
	"testing"
	"time"

	"workmesh/internal/domain"
)

func TestTraceSpansCRUDAndCascade(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	rm := &domain.Room{Title: "Trace Room", PlaybookID: "lead-team-supervisor"}
	if err := st.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		ID:          "run_trace_1",
		RoomID:      rm.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunRunning,
	}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC()
	root := &domain.TraceSpan{
		ID:         run.ID,
		TraceID:    run.ID,
		RunID:      run.ID,
		RoomID:     rm.ID,
		SpanKind:   domain.SpanKindRun,
		Name:       "run.lead-team-supervisor",
		Status:     domain.SpanStatusOK,
		StartedAt:  t0.Format(time.RFC3339Nano),
		EndedAt:    t0.Add(1500 * time.Millisecond).Format(time.RFC3339Nano),
		DurationMs: 1500,
		Attributes: map[string]any{"playbook": "lead-team-supervisor"},
	}
	if err := st.InsertTraceSpan(ctx, root); err != nil {
		t.Fatalf("insert root span: %v", err)
	}

	child := &domain.TraceSpan{
		RunID:             run.ID,
		RoomID:            rm.ID,
		ParentSpanID:      root.ID,
		SpanKind:          domain.SpanKindLeadRound,
		Name:              "lead.round.1",
		RoleID:            "lead",
		ProfileID:         "deepseek_api",
		ExecutorType:      "native_lead",
		ModelName:         "deepseek-chat",
		StartedAt:         t0.Add(10 * time.Millisecond).Format(time.RFC3339Nano),
		EndedAt:           t0.Add(400 * time.Millisecond).Format(time.RFC3339Nano),
		DurationMs:        390,
		TTFTMs:            115,
		InputTokens:       2400,
		CachedInputTokens: 1800,
		OutputTokens:      120,
		ReasoningTokens:   30,
		CostUSD:           0.0012,
		PayloadRef:        "run_trace_1#spn_test",
	}
	if err := st.InsertTraceSpan(ctx, child); err != nil {
		t.Fatalf("insert child span: %v", err)
	}

	list, err := st.ListTraceSpansByRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("ListTraceSpansByRun: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 spans, got %d", len(list))
	}
	if list[1].CachedInputTokens != 1800 || list[1].TTFTMs != 115 || list[1].PayloadRef != "run_trace_1#spn_test" {
		t.Fatalf("unexpected child span metrics: %+v", list[1])
	}

	got, err := st.GetTraceSpan(ctx, child.ID)
	if err != nil || got.ParentSpanID != root.ID {
		t.Fatalf("GetTraceSpan failed: %v %+v", err, got)
	}

	latest, err := st.GetLatestRunByRoom(ctx, rm.ID)
	if err != nil || latest.ID != run.ID {
		t.Fatalf("GetLatestRunByRoom failed: %v %+v", err, latest)
	}

	// Verify room delete cascades trace spans cleanly.
	if err := st.DeleteRoom(ctx, rm.ID); err != nil {
		t.Fatal(err)
	}
	afterDel, err := st.ListTraceSpansByRoom(ctx, rm.ID, 100)
	if err != nil || len(afterDel) != 0 {
		t.Fatalf("expected cascade delete of spans, got %d err=%v", len(afterDel), err)
	}
}
