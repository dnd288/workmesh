package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"workmesh/internal/domain"
	"workmesh/internal/telemetry"
)

func (s *Server) traceFileStore() *telemetry.TraceFileStore {
	dir := strings.TrimSpace(s.opts.TracesDir)
	if dir == "" {
		var secrets []string
		if s.opts.GetConfig != nil {
			if cfg := s.opts.GetConfig(); cfg != nil {
				if strings.TrimSpace(cfg.DataDir) != "" {
					dir = filepath.Join(cfg.DataDir, "traces")
				}
				secrets = cfg.CollectSecrets()
			}
		}
		if dir == "" {
			dir = filepath.Join("data", "traces")
		}
		return telemetry.NewTraceFileStore(dir, telemetry.NewRedactor(secrets...))
	}
	var secrets []string
	if s.opts.GetConfig != nil {
		if cfg := s.opts.GetConfig(); cfg != nil {
			secrets = cfg.CollectSecrets()
		}
	}
	return telemetry.NewTraceFileStore(dir, telemetry.NewRedactor(secrets...))
}

func (s *Server) traceToolSpecs() []toolSpec {
	return []toolSpec{
		{
			Name:        "workmesh_get_run_trace",
			Description: "Inspect the hierarchical trace span waterfall and KPIs for a run (by runId or latest run in roomId), optionally returning debug payloads for spanId or error spans.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"runId":               map[string]any{"type": "string", "description": "Explicit run ID. If omitted, resolves latest run for roomId."},
					"roomId":              map[string]any{"type": "string", "description": "Room ID (used when runId is omitted to resolve the latest run)."},
					"spanId":              map[string]any{"type": "string", "description": "Optional span ID whose full redacted debug payload should be included."},
					"includeErrorPayloads": map[string]any{"type": "boolean", "description": "Set true to attach payloads for ERROR/FALLBACK spans automatically."},
				},
			},
		},
		{
			Name:        "workmesh_analyze_run",
			Description: "Run the 0-token deterministic Bottleneck Analyzer over a run trace (TTFT, CLI cold-start %, prompt cache hit %, token spikes, retry/fallback waste, System 0/1 savings, concrete optimization suggestions).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"runId":  map[string]any{"type": "string"},
					"roomId": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_compare_runs",
			Description: "Compare two runs (runA baseline vs runB candidate) across wall time, TTFT, cold-start, cache hit %, tokens, cost, and errors to verify playbook/model optimizations.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"runA", "runB"},
				"properties": map[string]any{
					"runA": map[string]any{"type": "string", "description": "Baseline run ID."},
					"runB": map[string]any{"type": "string", "description": "Candidate run ID."},
				},
			},
		},
	}
}

func (s *Server) isTraceTool(name string) bool {
	switch name {
	case "workmesh_get_run_trace", "workmesh_analyze_run", "workmesh_compare_runs":
		return true
	default:
		return false
	}
}

func (s *Server) resolveRunAndRoom(ctx context.Context, runID, roomID string) (domain.Run, domain.Room, error) {
	if s.store == nil {
		return domain.Run{}, domain.Room{}, fmt.Errorf("Workmesh store is not initialized")
	}
	rid := strings.TrimSpace(runID)
	rmID := strings.TrimSpace(roomID)
	var run domain.Run
	var err error
	if rid != "" && !strings.EqualFold(rid, "latest") {
		run, err = s.store.GetRun(ctx, rid)
		if err != nil {
			return domain.Run{}, domain.Room{}, fmt.Errorf("run %s: %w", rid, err)
		}
	} else if rmID != "" {
		run, err = s.store.GetLatestRunByRoom(ctx, rmID)
		if err != nil {
			return domain.Run{}, domain.Room{}, err
		}
	} else {
		return domain.Run{}, domain.Room{}, fmt.Errorf("either runId or roomId is required")
	}
	room, _ := s.store.GetRoom(ctx, run.RoomID)
	return run, room, nil
}

func (s *Server) dispatchTraceTool(ctx context.Context, name string, rawArgs json.RawMessage) (toolCallResult, *rpcError) {
	switch name {
	case "workmesh_get_run_trace":
		var args struct {
			RunID                string `json:"runId"`
			RoomID               string `json:"roomId"`
			SpanID               string `json:"spanId"`
			IncludeErrorPayloads bool   `json:"includeErrorPayloads"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		run, room, err := s.resolveRunAndRoom(ctx, args.RunID, args.RoomID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		spans, err := s.store.ListTraceSpansByRun(ctx, run.ID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		analysis := telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)

		var payloads []domain.TracePayload
		tfs := s.traceFileStore()
		targetSpan := strings.TrimSpace(args.SpanID)
		if targetSpan != "" {
			for _, sp := range spans {
				if sp.ID == targetSpan && sp.PayloadRef != "" {
					if p, perr := tfs.ReadPayload(sp.PayloadRef); perr == nil {
						payloads = append(payloads, p)
					}
					break
				}
			}
			if len(payloads) == 0 {
				if p, perr := tfs.ReadPayload(run.ID + "#" + targetSpan); perr == nil {
					payloads = append(payloads, p)
				}
			}
		}
		if args.IncludeErrorPayloads {
			seen := make(map[string]bool)
			for _, p := range payloads {
				seen[p.SpanID] = true
			}
			for _, sp := range spans {
				if (sp.Status == domain.SpanStatusError || sp.Status == domain.SpanStatusFallback) && sp.PayloadRef != "" && !seen[sp.ID] {
					if p, perr := tfs.ReadPayload(sp.PayloadRef); perr == nil {
						payloads = append(payloads, p)
						seen[sp.ID] = true
						if len(payloads) >= 8 {
							break
						}
					}
				}
			}
		}

		out := map[string]any{
			"run":         run,
			"playbookId":  room.PlaybookID,
			"kpis":        analysis.KPIs,
			"bottlenecks": analysis.Bottlenecks,
			"spans":       spans,
		}
		if len(payloads) > 0 {
			out["payloads"] = payloads
		}
		return toolJSON(out), nil

	case "workmesh_analyze_run":
		var args struct {
			RunID  string `json:"runId"`
			RoomID string `json:"roomId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		run, room, err := s.resolveRunAndRoom(ctx, args.RunID, args.RoomID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		spans, err := s.store.ListTraceSpansByRun(ctx, run.ID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)), nil

	case "workmesh_compare_runs":
		var args struct {
			RunA string `json:"runA"`
			RunB string `json:"runB"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.RunA) == "" || strings.TrimSpace(args.RunB) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "runA and runB are required"}
		}
		runA, roomA, err := s.resolveRunAndRoom(ctx, args.RunA, "")
		if err != nil {
			return toolErr(err.Error()), nil
		}
		spansA, err := s.store.ListTraceSpansByRun(ctx, runA.ID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		runB, roomB, err := s.resolveRunAndRoom(ctx, args.RunB, "")
		if err != nil {
			return toolErr(err.Error()), nil
		}
		spansB, err := s.store.ListTraceSpansByRun(ctx, runB.ID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		cmp := telemetry.CompareRunTraces(
			telemetry.AnalyzeRunTrace(runA, roomA.PlaybookID, spansA),
			telemetry.AnalyzeRunTrace(runB, roomB.PlaybookID, spansB),
		)
		return toolJSON(cmp), nil

	default:
		return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown trace tool: %s", name)}
	}
}
