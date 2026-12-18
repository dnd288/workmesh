package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"workmesh/internal/domain"
)

func (s *Store) InsertTraceSpan(ctx context.Context, sp *domain.TraceSpan) error {
	if sp == nil {
		return nil
	}
	now := domain.NowRFC3339()
	if strings.TrimSpace(sp.ID) == "" {
		sp.ID = domain.NewID("spn")
	}
	if strings.TrimSpace(sp.TraceID) == "" {
		sp.TraceID = sp.RunID
	}
	if strings.TrimSpace(sp.Status) == "" {
		if strings.TrimSpace(sp.ErrorMessage) != "" {
			sp.Status = domain.SpanStatusError
		} else {
			sp.Status = domain.SpanStatusOK
		}
	}
	if strings.TrimSpace(sp.StartedAt) == "" {
		sp.StartedAt = now
	}
	if strings.TrimSpace(sp.EndedAt) == "" {
		sp.EndedAt = sp.StartedAt
	}
	if sp.Attributes == nil {
		sp.Attributes = map[string]any{}
	}
	sp.AttributesJSON = mustJSON(sp.Attributes, "{}")

	_, err := s.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO trace_spans (
			id, trace_id, run_id, room_id, parent_span_id, stage_exec_id, attempt_id,
			span_kind, name, role_id, profile_id, executor_type, model_name, status,
			started_at, ended_at, duration_ms, ttft_ms, cold_start_ms,
			input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, cost_usd,
			attributes_json, payload_ref, error_message
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sp.ID, sp.TraceID, sp.RunID, sp.RoomID, nullStr(sp.ParentSpanID), nullStr(sp.StageExecID), nullStr(sp.AttemptID),
		sp.SpanKind, sp.Name, nullStr(sp.RoleID), nullStr(sp.ProfileID), nullStr(sp.ExecutorType), nullStr(sp.ModelName), sp.Status,
		sp.StartedAt, sp.EndedAt, sp.DurationMs, sp.TTFTMs, sp.ColdStartMs,
		sp.InputTokens, sp.CachedInputTokens, sp.OutputTokens, sp.ReasoningTokens, sp.CostUSD,
		sp.AttributesJSON, nullStr(sp.PayloadRef), nullStr(sp.ErrorMessage),
	)
	return err
}

func scanTraceSpan(scan func(dest ...any) error) (domain.TraceSpan, error) {
	var sp domain.TraceSpan
	var parentID, stageExecID, attemptID, roleID, profID, execType, modelName, payloadRef, errMsg sql.NullString
	err := scan(
		&sp.ID, &sp.TraceID, &sp.RunID, &sp.RoomID, &parentID, &stageExecID, &attemptID,
		&sp.SpanKind, &sp.Name, &roleID, &profID, &execType, &modelName, &sp.Status,
		&sp.StartedAt, &sp.EndedAt, &sp.DurationMs, &sp.TTFTMs, &sp.ColdStartMs,
		&sp.InputTokens, &sp.CachedInputTokens, &sp.OutputTokens, &sp.ReasoningTokens, &sp.CostUSD,
		&sp.AttributesJSON, &payloadRef, &errMsg,
	)
	if err != nil {
		return sp, err
	}
	sp.ParentSpanID = parentID.String
	sp.StageExecID = stageExecID.String
	sp.AttemptID = attemptID.String
	sp.RoleID = roleID.String
	sp.ProfileID = profID.String
	sp.ExecutorType = execType.String
	sp.ModelName = modelName.String
	sp.PayloadRef = payloadRef.String
	sp.ErrorMessage = errMsg.String
	sp.Attributes = map[string]any{}
	if strings.TrimSpace(sp.AttributesJSON) != "" {
		_ = json.Unmarshal([]byte(sp.AttributesJSON), &sp.Attributes)
	}
	return sp, nil
}

func (s *Store) GetTraceSpan(ctx context.Context, spanID string) (domain.TraceSpan, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, trace_id, run_id, room_id, parent_span_id, stage_exec_id, attempt_id,
			span_kind, name, role_id, profile_id, executor_type, model_name, status,
			started_at, ended_at, duration_ms, ttft_ms, cold_start_ms,
			input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, cost_usd,
			attributes_json, payload_ref, error_message
		FROM trace_spans WHERE id = ?`, spanID)
	return scanTraceSpan(row.Scan)
}

func (s *Store) ListTraceSpansByRun(ctx context.Context, runID string) ([]domain.TraceSpan, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, trace_id, run_id, room_id, parent_span_id, stage_exec_id, attempt_id,
			span_kind, name, role_id, profile_id, executor_type, model_name, status,
			started_at, ended_at, duration_ms, ttft_ms, cold_start_ms,
			input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, cost_usd,
			attributes_json, payload_ref, error_message
		FROM trace_spans WHERE run_id = ? ORDER BY started_at ASC, id ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.TraceSpan{}
	for rows.Next() {
		sp, err := scanTraceSpan(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (s *Store) ListTraceSpansByRoom(ctx context.Context, roomID string, limit int) ([]domain.TraceSpan, error) {
	if limit <= 0 {
		limit = 2000
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, trace_id, run_id, room_id, parent_span_id, stage_exec_id, attempt_id,
			span_kind, name, role_id, profile_id, executor_type, model_name, status,
			started_at, ended_at, duration_ms, ttft_ms, cold_start_ms,
			input_tokens, cached_input_tokens, output_tokens, reasoning_tokens, cost_usd,
			attributes_json, payload_ref, error_message
		FROM trace_spans WHERE room_id = ? ORDER BY started_at ASC, id ASC LIMIT ?`, roomID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.TraceSpan{}
	for rows.Next() {
		sp, err := scanTraceSpan(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (s *Store) GetLatestRunByRoom(ctx context.Context, roomID string) (domain.Run, error) {
	runs, err := s.ListRuns(ctx, roomID)
	if err != nil {
		return domain.Run{}, err
	}
	if len(runs) == 0 {
		return domain.Run{}, fmt.Errorf("no runs recorded for room %s", roomID)
	}
	return runs[len(runs)-1], nil
}

func (s *Store) GetStageExecution(ctx context.Context, id string) (domain.StageExecution, error) {
	var se domain.StageExecution
	var parentID, taskSum, roleID, actorID, gateJSON, fin sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, room_id, stage_id, stage_kind, outer_loop_index, inner_loop_index,
			parent_stage_exec_id, task_summary,
			role_id, actor_id, status, gate_verdict_json, citations_json, missing_cites_json,
			started_at, finished_at
		FROM stage_executions WHERE id = ?`, id).Scan(
		&se.ID, &se.RunID, &se.RoomID, &se.StageID, &se.StageKind,
		&se.OuterLoopIndex, &se.InnerLoopIndex, &parentID, &taskSum,
		&roleID, &actorID, &se.Status, &gateJSON,
		&se.CitationsJSON, &se.MissingCitesJSON, &se.StartedAt, &fin)
	if err != nil {
		return se, err
	}
	se.ParentStageExecID = parentID.String
	se.TaskSummary = taskSum.String
	se.RoleID = roleID.String
	se.ActorID = actorID.String
	se.GateVerdictJSON = gateJSON.String
	se.FinishedAt = fin.String
	se.Citations = []string{}
	se.MissingCites = []string{}
	_ = json.Unmarshal([]byte(se.CitationsJSON), &se.Citations)
	_ = json.Unmarshal([]byte(se.MissingCitesJSON), &se.MissingCites)
	return se, nil
}
