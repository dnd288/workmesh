package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"workmesh/internal/domain"
)

func mustJSON(v any, emptyFallback string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return emptyFallback
	}
	return string(b)
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Actors ---

func (s *Store) UpsertActor(ctx context.Context, a domain.Actor) error {
	if a.CreatedAt == "" {
		a.CreatedAt = domain.NowRFC3339()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO actors (id, kind, slug, display_name, runtime_profile_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET
			kind = excluded.kind,
			display_name = excluded.display_name,
			runtime_profile_id = excluded.runtime_profile_id`,
		a.ID, a.Kind, a.Slug, a.DisplayName, nullStr(a.RuntimeProfileID), a.CreatedAt)
	return err
}

func (s *Store) GetActorBySlug(ctx context.Context, slug string) (domain.Actor, error) {
	var a domain.Actor
	var prof sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, kind, slug, display_name, runtime_profile_id, created_at FROM actors WHERE slug = ?`, slug).
		Scan(&a.ID, &a.Kind, &a.Slug, &a.DisplayName, &prof, &a.CreatedAt)
	a.RuntimeProfileID = prof.String
	return a, err
}

func (s *Store) ListActors(ctx context.Context) ([]domain.Actor, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, slug, display_name, runtime_profile_id, created_at FROM actors ORDER BY kind, slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Actor{}
	for rows.Next() {
		var a domain.Actor
		var prof sql.NullString
		if err := rows.Scan(&a.ID, &a.Kind, &a.Slug, &a.DisplayName, &prof, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.RuntimeProfileID = prof.String
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Rooms ---

func (s *Store) CreateRoom(ctx context.Context, r *domain.Room) error {
	now := domain.NowRFC3339()
	if r.ID == "" {
		r.ID = domain.NewID("rm")
	}
	if r.Status == "" {
		r.Status = domain.RoomIntake
	}
	if r.WorkspaceMode == "" {
		r.WorkspaceMode = domain.WorkspaceScratchRO
	}
	if r.BaseBranch == "" {
		r.BaseBranch = "main"
	}
	if r.ContextMeta == nil {
		r.ContextMeta = map[string]any{}
	}
	r.ContextMetaJSON = mustJSON(r.ContextMeta, "{}")
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO rooms (
			id, parent_room_id, batch_order, playbook_id, title, status, workspace_mode,
			repo_path, base_branch, branch_name, worktree_path, isolated_git_meta,
			external_ref_type, external_ref_id, mezon_channel_id, mework_job_id,
			context_meta_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, nullStr(r.ParentRoomID), r.BatchOrder, r.PlaybookID, r.Title, r.Status, r.WorkspaceMode,
		nullStr(r.RepoPath), nullStr(r.BaseBranch), nullStr(r.BranchName), nullStr(r.WorktreePath), boolToInt(r.IsolatedGitMeta),
		nullStr(r.ExternalRefType), nullStr(r.ExternalRefID), nullStr(r.MezonChannelID), nullStr(r.MeworkJobID),
		r.ContextMetaJSON, r.CreatedAt, r.UpdatedAt)
	return err
}

func scanRoom(scan func(dest ...any) error) (domain.Room, error) {
	var r domain.Room
	var parentID, repoPath, baseBranch, branchName, worktreePath, extType, extID, mezonCh, meworkJob sql.NullString
	var isoInt int
	err := scan(
		&r.ID, &parentID, &r.BatchOrder, &r.PlaybookID, &r.Title, &r.Status, &r.WorkspaceMode,
		&repoPath, &baseBranch, &branchName, &worktreePath, &isoInt,
		&extType, &extID, &mezonCh, &meworkJob, &r.ContextMetaJSON, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return r, err
	}
	r.ParentRoomID = parentID.String
	r.RepoPath = repoPath.String
	r.BaseBranch = baseBranch.String
	r.BranchName = branchName.String
	r.WorktreePath = worktreePath.String
	r.IsolatedGitMeta = isoInt == 1
	r.ExternalRefType = extType.String
	r.ExternalRefID = extID.String
	r.MezonChannelID = mezonCh.String
	r.MeworkJobID = meworkJob.String
	r.ContextMeta = map[string]any{}
	if r.ContextMetaJSON != "" {
		_ = json.Unmarshal([]byte(r.ContextMetaJSON), &r.ContextMeta)
	}
	return r, nil
}

const roomCols = `id, parent_room_id, batch_order, playbook_id, title, status, workspace_mode,
	repo_path, base_branch, branch_name, worktree_path, isolated_git_meta,
	external_ref_type, external_ref_id, mezon_channel_id, mework_job_id,
	context_meta_json, created_at, updated_at`

func (s *Store) GetRoom(ctx context.Context, id string) (domain.Room, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+roomCols+` FROM rooms WHERE id = ?`, id)
	return scanRoom(row.Scan)
}

func (s *Store) ListRooms(ctx context.Context, status, playbookID, parentRoomID string) ([]domain.Room, error) {
	var conds []string
	var args []any
	if status != "" {
		conds = append(conds, "status = ?")
		args = append(args, status)
	}
	if playbookID != "" {
		conds = append(conds, "playbook_id = ?")
		args = append(args, playbookID)
	}
	if parentRoomID != "" {
		conds = append(conds, "parent_room_id = ?")
		args = append(args, parentRoomID)
	}
	q := `SELECT ` + roomCols + ` FROM rooms`
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, " AND ")
	}
	if parentRoomID != "" {
		q += ` ORDER BY batch_order ASC, created_at ASC`
	} else {
		q += ` ORDER BY updated_at DESC, created_at DESC`
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Room{}
	for rows.Next() {
		r, err := scanRoom(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListChildRooms(ctx context.Context, parentID string) ([]domain.Room, error) {
	return s.ListRooms(ctx, "", "", parentID)
}

func (s *Store) UpdateRoomStatus(ctx context.Context, id, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE rooms SET status = ?, updated_at = ? WHERE id = ?`, status, domain.NowRFC3339(), id)
	return err
}

func (s *Store) UpdateRoomWorktree(ctx context.Context, id, branchName, worktreePath string, isolated bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE rooms SET branch_name = ?, worktree_path = ?, isolated_git_meta = ?, updated_at = ? WHERE id = ?`,
		nullStr(branchName), nullStr(worktreePath), boolToInt(isolated), domain.NowRFC3339(), id)
	return err
}

func (s *Store) DeleteRoom(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM rooms WHERE id = ?`, id)
	return err
}

// --- Evidence ---

func (s *Store) UpsertEvidence(ctx context.Context, ev *domain.EvidenceItem) error {
	if ev.ID == "" {
		ev.ID = domain.NewID("ev")
	}
	if ev.SHA256 == "" {
		ev.SHA256 = domain.SHA256Hex(ev.ContentText)
	}
	if ev.Metadata == nil {
		ev.Metadata = map[string]any{}
	}
	ev.MetadataJSON = mustJSON(ev.Metadata, "{}")
	if ev.CreatedAt == "" {
		ev.CreatedAt = domain.NowRFC3339()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO evidence_items (id, room_id, ev_key, source_kind, title, source_url, content_text, sha256, metadata_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(room_id, ev_key) DO UPDATE SET
			source_kind = excluded.source_kind,
			title = excluded.title,
			source_url = excluded.source_url,
			content_text = excluded.content_text,
			sha256 = excluded.sha256,
			metadata_json = excluded.metadata_json`,
		ev.ID, ev.RoomID, ev.EvKey, ev.SourceKind, ev.Title, nullStr(ev.SourceURL), ev.ContentText, ev.SHA256, ev.MetadataJSON, ev.CreatedAt)
	return err
}

func (s *Store) ListEvidence(ctx context.Context, roomID string) ([]domain.EvidenceItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, room_id, ev_key, source_kind, title, source_url, content_text, sha256, metadata_json, created_at
		FROM evidence_items WHERE room_id = ? ORDER BY created_at ASC, ev_key ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.EvidenceItem{}
	for rows.Next() {
		var ev domain.EvidenceItem
		var srcURL sql.NullString
		if err := rows.Scan(&ev.ID, &ev.RoomID, &ev.EvKey, &ev.SourceKind, &ev.Title, &srcURL, &ev.ContentText, &ev.SHA256, &ev.MetadataJSON, &ev.CreatedAt); err != nil {
			return nil, err
		}
		ev.SourceURL = srcURL.String
		ev.Metadata = map[string]any{}
		if ev.MetadataJSON != "" {
			_ = json.Unmarshal([]byte(ev.MetadataJSON), &ev.Metadata)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// --- Runs ---

func (s *Store) CreateRun(ctx context.Context, r *domain.Run) error {
	if r.ID == "" {
		r.ID = domain.NewID("run")
	}
	if r.StartedAt == "" {
		r.StartedAt = domain.NowRFC3339()
	}
	r.ResumeCursorJSON = mustJSON(r.ResumeCursor, "{}")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (id, room_id, trigger_kind, trigger_prompt, status, current_stage_id, resume_cursor_json, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.RoomID, r.TriggerKind, nullStr(r.TriggerPrompt), r.Status, nullStr(r.CurrentStageID), r.ResumeCursorJSON, r.StartedAt, nullStr(r.FinishedAt))
	return err
}

func (s *Store) GetRun(ctx context.Context, id string) (domain.Run, error) {
	var r domain.Run
	var prompt, curStage, finished sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, room_id, trigger_kind, trigger_prompt, status, current_stage_id, resume_cursor_json, started_at, finished_at
		FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.RoomID, &r.TriggerKind, &prompt, &r.Status, &curStage, &r.ResumeCursorJSON, &r.StartedAt, &finished)
	if err != nil {
		return r, err
	}
	r.TriggerPrompt = prompt.String
	r.CurrentStageID = curStage.String
	r.FinishedAt = finished.String
	if r.ResumeCursorJSON != "" {
		_ = json.Unmarshal([]byte(r.ResumeCursorJSON), &r.ResumeCursor)
	}
	return r, nil
}

func (s *Store) UpdateRunState(ctx context.Context, id, status, currentStageID string, cursor domain.ResumeCursor, finished bool) error {
	curJSON := mustJSON(cursor, "{}")
	var fin sql.NullString
	if finished {
		fin = nullStr(domain.NowRFC3339())
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = ?, current_stage_id = ?, resume_cursor_json = ?, finished_at = COALESCE(?, finished_at)
		WHERE id = ?`, status, nullStr(currentStageID), curJSON, fin, id)
	return err
}

func (s *Store) ListRuns(ctx context.Context, roomID string) ([]domain.Run, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, room_id, trigger_kind, trigger_prompt, status, current_stage_id, resume_cursor_json, started_at, finished_at
		FROM runs WHERE room_id = ? ORDER BY started_at ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Run{}
	for rows.Next() {
		var r domain.Run
		var prompt, curStage, finished sql.NullString
		if err := rows.Scan(&r.ID, &r.RoomID, &r.TriggerKind, &prompt, &r.Status, &curStage, &r.ResumeCursorJSON, &r.StartedAt, &finished); err != nil {
			return nil, err
		}
		r.TriggerPrompt = prompt.String
		r.CurrentStageID = curStage.String
		r.FinishedAt = finished.String
		if r.ResumeCursorJSON != "" {
			_ = json.Unmarshal([]byte(r.ResumeCursorJSON), &r.ResumeCursor)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkStaleRunsInterrupted marks runs left RUNNING during a server crash as INTERRUPTED for safe resume.
func (s *Store) MarkStaleRunsInterrupted(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE runs SET status = ? WHERE status IN (?, ?)`,
		domain.RunInterrupted, domain.RunRunning, domain.RunFinishingEarly)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// --- Stage Executions ---

func (s *Store) CreateStageExecution(ctx context.Context, se *domain.StageExecution) error {
	if se.ID == "" {
		se.ID = domain.NewID("stx")
	}
	if se.StartedAt == "" {
		se.StartedAt = domain.NowRFC3339()
	}
	if se.Citations == nil {
		se.Citations = []string{}
	}
	if se.MissingCites == nil {
		se.MissingCites = []string{}
	}
	se.CitationsJSON = mustJSON(se.Citations, "[]")
	se.MissingCitesJSON = mustJSON(se.MissingCites, "[]")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO stage_executions (
			id, run_id, room_id, stage_id, stage_kind, outer_loop_index, inner_loop_index,
			parent_stage_exec_id, task_summary,
			role_id, actor_id, status, gate_verdict_json, citations_json, missing_cites_json,
			started_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		se.ID, se.RunID, se.RoomID, se.StageID, se.StageKind, se.OuterLoopIndex, se.InnerLoopIndex,
		nullStr(se.ParentStageExecID), nullStr(se.TaskSummary),
		nullStr(se.RoleID), nullStr(se.ActorID), se.Status, nullStr(se.GateVerdictJSON),
		se.CitationsJSON, se.MissingCitesJSON, se.StartedAt, nullStr(se.FinishedAt))
	return err
}

func (s *Store) FinishStageExecution(ctx context.Context, id, status, gateVerdictJSON string, citations, missing []string) error {
	if citations == nil {
		citations = []string{}
	}
	if missing == nil {
		missing = []string{}
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE stage_executions
		SET status = ?, gate_verdict_json = COALESCE(NULLIF(?, ''), gate_verdict_json),
			citations_json = ?, missing_cites_json = ?, finished_at = ?
		WHERE id = ?`,
		status, gateVerdictJSON, mustJSON(citations, "[]"), mustJSON(missing, "[]"), domain.NowRFC3339(), id)
	return err
}

func (s *Store) ListStageExecutions(ctx context.Context, roomID string) ([]domain.StageExecution, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, run_id, room_id, stage_id, stage_kind, outer_loop_index, inner_loop_index,
			parent_stage_exec_id, task_summary,
			role_id, actor_id, status, gate_verdict_json, citations_json, missing_cites_json,
			started_at, finished_at
		FROM stage_executions WHERE room_id = ? ORDER BY started_at ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.StageExecution{}
	for rows.Next() {
		var se domain.StageExecution
		var parentID, taskSum, roleID, actorID, gateJSON, fin sql.NullString
		if err := rows.Scan(&se.ID, &se.RunID, &se.RoomID, &se.StageID, &se.StageKind,
			&se.OuterLoopIndex, &se.InnerLoopIndex, &parentID, &taskSum,
			&roleID, &actorID, &se.Status, &gateJSON,
			&se.CitationsJSON, &se.MissingCitesJSON, &se.StartedAt, &fin); err != nil {
			return nil, err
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
		out = append(out, se)
	}
	return out, rows.Err()
}

// --- Execution Attempts ---

func (s *Store) CreateAttempt(ctx context.Context, ea *domain.ExecutionAttempt) error {
	if ea.ID == "" {
		ea.ID = domain.NewID("att")
	}
	if ea.WorkerID == "" {
		ea.WorkerID = "local"
	}
	if ea.StartedAt == "" {
		ea.StartedAt = domain.NowRFC3339()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO execution_attempts (
			id, stage_exec_id, run_id, room_id, attempt_number, profile_id, executor_type,
			model_name, worker_id, fallback_reason, attempt_token_hash, exit_code, status,
			raw_output_text, structured_json, duration_ms, input_tokens, output_tokens, cost_usd,
			error_message, started_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ea.ID, ea.StageExecID, ea.RunID, ea.RoomID, ea.AttemptNumber, ea.ProfileID, ea.ExecutorType,
		nullStr(ea.ModelName), ea.WorkerID, nullStr(ea.FallbackReason), nullStr(ea.AttemptTokenHash),
		ea.ExitCode, ea.Status, nullStr(ea.RawOutputText), nullStr(ea.StructuredJSON),
		ea.DurationMs, ea.InputTokens, ea.OutputTokens, ea.CostUSD, nullStr(ea.ErrorMessage),
		ea.StartedAt, nullStr(ea.FinishedAt))
	return err
}

func (s *Store) FinishAttempt(ctx context.Context, ea *domain.ExecutionAttempt) error {
	if ea.FinishedAt == "" {
		ea.FinishedAt = domain.NowRFC3339()
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE execution_attempts
		SET model_name = COALESCE(NULLIF(?, ''), model_name),
			worker_id = ?, fallback_reason = COALESCE(NULLIF(?, ''), fallback_reason),
			exit_code = ?, status = ?, raw_output_text = ?, structured_json = ?,
			duration_ms = ?, input_tokens = ?, output_tokens = ?, cost_usd = ?,
			error_message = ?, finished_at = ?
		WHERE id = ?`,
		ea.ModelName, ea.WorkerID, ea.FallbackReason, ea.ExitCode, ea.Status,
		nullStr(ea.RawOutputText), nullStr(ea.StructuredJSON),
		ea.DurationMs, ea.InputTokens, ea.OutputTokens, ea.CostUSD,
		nullStr(ea.ErrorMessage), ea.FinishedAt, ea.ID)
	return err
}

func (s *Store) ListAttempts(ctx context.Context, roomID string) ([]domain.ExecutionAttempt, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, stage_exec_id, run_id, room_id, attempt_number, profile_id, executor_type,
			model_name, worker_id, fallback_reason, attempt_token_hash, exit_code, status,
			raw_output_text, structured_json, duration_ms, input_tokens, output_tokens, cost_usd,
			error_message, started_at, finished_at
		FROM execution_attempts WHERE room_id = ? ORDER BY started_at ASC, attempt_number ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ExecutionAttempt{}
	for rows.Next() {
		var ea domain.ExecutionAttempt
		var model, fb, tokHash, rawOut, strJSON, errMsg, fin sql.NullString
		var exitCode sql.NullInt64
		if err := rows.Scan(&ea.ID, &ea.StageExecID, &ea.RunID, &ea.RoomID, &ea.AttemptNumber,
			&ea.ProfileID, &ea.ExecutorType, &model, &ea.WorkerID, &fb, &tokHash, &exitCode,
			&ea.Status, &rawOut, &strJSON, &ea.DurationMs, &ea.InputTokens, &ea.OutputTokens,
			&ea.CostUSD, &errMsg, &ea.StartedAt, &fin); err != nil {
			return nil, err
		}
		ea.ModelName = model.String
		ea.FallbackReason = fb.String
		ea.AttemptTokenHash = tokHash.String
		if exitCode.Valid {
			v := int(exitCode.Int64)
			ea.ExitCode = &v
		}
		ea.RawOutputText = rawOut.String
		ea.StructuredJSON = strJSON.String
		ea.ErrorMessage = errMsg.String
		ea.FinishedAt = fin.String
		out = append(out, ea)
	}
	return out, rows.Err()
}

// VerifyAttemptToken confirms the raw bearer token matches an active RUNNING attempt for roomID.
func (s *Store) VerifyAttemptToken(ctx context.Context, roomID, rawToken string) (domain.ExecutionAttempt, domain.StageExecution, error) {
	var ea domain.ExecutionAttempt
	var se domain.StageExecution
	if rawToken == "" {
		return ea, se, fmt.Errorf("missing attempt token")
	}
	hash := domain.SHA256Hex(rawToken)
	var model, fb, rawOut, strJSON, errMsg, fin sql.NullString
	var exitCode sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT id, stage_exec_id, run_id, room_id, attempt_number, profile_id, executor_type,
			model_name, worker_id, fallback_reason, exit_code, status,
			raw_output_text, structured_json, duration_ms, input_tokens, output_tokens, cost_usd,
			error_message, started_at, finished_at
		FROM execution_attempts
		WHERE room_id = ? AND attempt_token_hash = ? AND status = ?`,
		roomID, hash, domain.AttemptRunning).
		Scan(&ea.ID, &ea.StageExecID, &ea.RunID, &ea.RoomID, &ea.AttemptNumber,
			&ea.ProfileID, &ea.ExecutorType, &model, &ea.WorkerID, &fb, &exitCode, &ea.Status,
			&rawOut, &strJSON, &ea.DurationMs, &ea.InputTokens, &ea.OutputTokens, &ea.CostUSD,
			&errMsg, &ea.StartedAt, &fin)
	if err != nil {
		return ea, se, fmt.Errorf("invalid or expired attempt token: %w", err)
	}
	ea.ModelName = model.String
	ea.FallbackReason = fb.String
	var parentID, taskSum, roleID, actorID, gateJSON, seFin sql.NullString
	err = s.db.QueryRowContext(ctx, `
		SELECT id, run_id, room_id, stage_id, stage_kind, outer_loop_index, inner_loop_index,
			parent_stage_exec_id, task_summary,
			role_id, actor_id, status, gate_verdict_json, citations_json, missing_cites_json,
			started_at, finished_at
		FROM stage_executions WHERE id = ?`, ea.StageExecID).
		Scan(&se.ID, &se.RunID, &se.RoomID, &se.StageID, &se.StageKind,
			&se.OuterLoopIndex, &se.InnerLoopIndex, &parentID, &taskSum,
			&roleID, &actorID, &se.Status, &gateJSON,
			&se.CitationsJSON, &se.MissingCitesJSON, &se.StartedAt, &seFin)
	se.ParentStageExecID = parentID.String
	se.TaskSummary = taskSum.String
	se.RoleID = roleID.String
	se.ActorID = actorID.String
	return ea, se, err
}

// --- Decision Gate Logs ---

func (s *Store) InsertDecisionGateLog(ctx context.Context, l *domain.DecisionGateLog) error {
	if l.ID == "" {
		l.ID = domain.NewID("dgl")
	}
	if l.CreatedAt == "" {
		l.CreatedAt = domain.NowRFC3339()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO decision_gate_logs (
			id, stage_exec_id, room_id, provider, state_hash, state_tokens_est, long_context_used,
			questions_json, answers_json, chosen_route, min_confidence, latency_ms, input_tokens, cost_usd, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.StageExecID, l.RoomID, l.Provider, l.StateHash, l.StateTokensEst, boolToInt(l.LongContextUsed),
		l.QuestionsJSON, l.AnswersJSON, l.ChosenRoute, l.MinConfidence, l.LatencyMs, l.InputTokens, l.CostUSD, l.CreatedAt)
	return err
}

func (s *Store) ListDecisionGateLogs(ctx context.Context, roomID string) ([]domain.DecisionGateLog, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, stage_exec_id, room_id, provider, state_hash, state_tokens_est, long_context_used,
			questions_json, answers_json, chosen_route, min_confidence, latency_ms, input_tokens, cost_usd, created_at
		FROM decision_gate_logs WHERE room_id = ? ORDER BY created_at ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DecisionGateLog{}
	for rows.Next() {
		var l domain.DecisionGateLog
		var lc int
		if err := rows.Scan(&l.ID, &l.StageExecID, &l.RoomID, &l.Provider, &l.StateHash, &l.StateTokensEst, &lc,
			&l.QuestionsJSON, &l.AnswersJSON, &l.ChosenRoute, &l.MinConfidence, &l.LatencyMs,
			&l.InputTokens, &l.CostUSD, &l.CreatedAt); err != nil {
			return nil, err
		}
		l.LongContextUsed = lc == 1
		out = append(out, l)
	}
	return out, rows.Err()
}

// --- Room Messages ---

func (s *Store) AddMessage(ctx context.Context, m *domain.RoomMessage) error {
	if m.CreatedAt == "" {
		m.CreatedAt = domain.NowRFC3339()
	}
	if m.CreatedVia == "" {
		m.CreatedVia = "runtime"
	}
	if m.Mentions == nil {
		m.Mentions = []string{}
	}
	m.MentionsJSON = mustJSON(m.Mentions, "[]")
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO room_messages (room_id, run_id, stage_exec_id, parent_stage_exec_id, message_kind, actor_id, author_badge, summary_md, mentions_json, created_via, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.RoomID, nullStr(m.RunID), nullStr(m.StageExecID), nullStr(m.ParentStageExecID), m.MessageKind, m.ActorID, nullStr(m.AuthorBadge),
		m.SummaryMD, m.MentionsJSON, m.CreatedVia, m.CreatedAt)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	m.ID = id
	return nil
}

func (s *Store) ListMessages(ctx context.Context, roomID string) ([]domain.RoomMessage, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, m.room_id, m.run_id, m.stage_exec_id, m.parent_stage_exec_id, m.message_kind, m.actor_id,
			COALESCE(a.slug, ''), COALESCE(a.display_name, ''), COALESCE(a.kind, ''),
			m.author_badge, m.summary_md, m.mentions_json, m.created_via, m.created_at
		FROM room_messages m
		LEFT JOIN actors a ON a.id = m.actor_id
		WHERE m.room_id = ? ORDER BY m.id ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.RoomMessage{}
	for rows.Next() {
		var m domain.RoomMessage
		var runID, seID, parentSEID, msgKind, badge sql.NullString
		if err := rows.Scan(&m.ID, &m.RoomID, &runID, &seID, &parentSEID, &msgKind, &m.ActorID,
			&m.ActorSlug, &m.ActorName, &m.ActorKind,
			&badge, &m.SummaryMD, &m.MentionsJSON, &m.CreatedVia, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.RunID = runID.String
		m.StageExecID = seID.String
		m.ParentStageExecID = parentSEID.String
		m.MessageKind = msgKind.String
		m.AuthorBadge = badge.String
		m.Mentions = []string{}
		_ = json.Unmarshal([]byte(m.MentionsJSON), &m.Mentions)
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- Artifacts ---

func (s *Store) SaveArtifactNextVersion(ctx context.Context, a *domain.Artifact) error {
	if a.ID == "" {
		a.ID = domain.NewID("art")
	}
	if a.Format == "" {
		a.Format = "markdown"
	}
	if a.CreatedAt == "" {
		a.CreatedAt = domain.NowRFC3339()
	}
	var maxVer int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM artifacts WHERE room_id = ? AND artifact_key = ?`,
		a.RoomID, a.ArtifactKey).Scan(&maxVer)
	a.Version = maxVer + 1
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO artifacts (
			id, room_id, run_id, artifact_key, version, title, format, content_md,
			base_ev_key, git_sha, produced_by_actor, change_note, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.RoomID, a.RunID, a.ArtifactKey, a.Version, a.Title, a.Format, a.ContentMD,
		nullStr(a.BaseEvKey), nullStr(a.GitSHA), a.ProducedByActor, nullStr(a.ChangeNote), a.CreatedAt)
	return err
}

func (s *Store) ListArtifacts(ctx context.Context, roomID string) ([]domain.Artifact, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, room_id, run_id, artifact_key, version, title, format, content_md,
			base_ev_key, git_sha, produced_by_actor, change_note, created_at
		FROM artifacts WHERE room_id = ? ORDER BY artifact_key ASC, version ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Artifact{}
	for rows.Next() {
		var a domain.Artifact
		var baseEv, sha, note sql.NullString
		if err := rows.Scan(&a.ID, &a.RoomID, &a.RunID, &a.ArtifactKey, &a.Version, &a.Title, &a.Format,
			&a.ContentMD, &baseEv, &sha, &a.ProducedByActor, &note, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.BaseEvKey = baseEv.String
		a.GitSHA = sha.String
		a.ChangeNote = note.String
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetLatestArtifact(ctx context.Context, roomID, artifactKey string) (domain.Artifact, error) {
	var a domain.Artifact
	var baseEv, sha, note sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, room_id, run_id, artifact_key, version, title, format, content_md,
			base_ev_key, git_sha, produced_by_actor, change_note, created_at
		FROM artifacts WHERE room_id = ? AND artifact_key = ?
		ORDER BY version DESC LIMIT 1`, roomID, artifactKey).
		Scan(&a.ID, &a.RoomID, &a.RunID, &a.ArtifactKey, &a.Version, &a.Title, &a.Format,
			&a.ContentMD, &baseEv, &sha, &a.ProducedByActor, &note, &a.CreatedAt)
	a.BaseEvKey = baseEv.String
	a.GitSHA = sha.String
	a.ChangeNote = note.String
	return a, err
}

func (s *Store) GetArtifactVersion(ctx context.Context, roomID, artifactKey string, version int) (domain.Artifact, error) {
	var a domain.Artifact
	var baseEv, sha, note sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, room_id, run_id, artifact_key, version, title, format, content_md,
			base_ev_key, git_sha, produced_by_actor, change_note, created_at
		FROM artifacts WHERE room_id = ? AND artifact_key = ? AND version = ?`,
		roomID, artifactKey, version).
		Scan(&a.ID, &a.RoomID, &a.RunID, &a.ArtifactKey, &a.Version, &a.Title, &a.Format,
			&a.ContentMD, &baseEv, &sha, &a.ProducedByActor, &note, &a.CreatedAt)
	a.BaseEvKey = baseEv.String
	a.GitSHA = sha.String
	a.ChangeNote = note.String
	return a, err
}

// --- Debate Findings ---

func (s *Store) AddFinding(ctx context.Context, f *domain.DebateFinding) error {
	now := domain.NowRFC3339()
	if f.ID == "" {
		f.ID = domain.NewID("fnd")
	}
	if f.Status == "" {
		f.Status = domain.FindingOpen
	}
	if f.EvidenceKeys == nil {
		f.EvidenceKeys = []string{}
	}
	f.EvidenceKeysJSON = mustJSON(f.EvidenceKeys, "[]")
	if f.CreatedAt == "" {
		f.CreatedAt = now
	}
	f.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO debate_findings (
			id, room_id, run_id, artifact_key, artifact_version, raised_by_role, raised_by_model,
			target_role, target_model, severity, title, critique_md, evidence_keys_json,
			option_a_label, option_b_label, status, human_verdict, resolution_note, resolved_in_ver,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.RoomID, f.RunID, f.ArtifactKey, f.ArtifactVersion, f.RaisedByRole, nullStr(f.RaisedByModel),
		f.TargetRole, nullStr(f.TargetModel), f.Severity, f.Title, f.CritiqueMD, f.EvidenceKeysJSON,
		nullStr(f.OptionALabel), nullStr(f.OptionBLabel), f.Status, nullStr(f.HumanVerdict),
		nullStr(f.ResolutionNote), f.ResolvedInVer, f.CreatedAt, f.UpdatedAt)
	return err
}

func (s *Store) ResolveFinding(ctx context.Context, id, status string, resolvedInVer *int, note string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE debate_findings
		SET status = ?, resolved_in_ver = COALESCE(?, resolved_in_ver),
			resolution_note = COALESCE(NULLIF(?, ''), resolution_note), updated_at = ?
		WHERE id = ?`, status, resolvedInVer, note, domain.NowRFC3339(), id)
	return err
}

func (s *Store) SetFindingHumanVerdict(ctx context.Context, id, verdict, chosenOption, note string) error {
	newStatus := ""
	if chosenOption != "" || verdict == domain.VerdictAccepted {
		newStatus = domain.FindingResolvedByHITL
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE debate_findings
		SET human_verdict = ?,
			status = CASE WHEN ? != '' THEN ? ELSE status END,
			resolution_note = COALESCE(NULLIF(?, ''), resolution_note),
			updated_at = ?
		WHERE id = ?`, nullStr(verdict), newStatus, newStatus, note, domain.NowRFC3339(), id)
	return err
}

func (s *Store) ListFindings(ctx context.Context, roomID string) ([]domain.DebateFinding, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, room_id, run_id, artifact_key, artifact_version, raised_by_role, raised_by_model,
			target_role, target_model, severity, title, critique_md, evidence_keys_json,
			option_a_label, option_b_label, status, human_verdict, resolution_note, resolved_in_ver,
			created_at, updated_at
		FROM debate_findings WHERE room_id = ? ORDER BY created_at ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DebateFinding{}
	for rows.Next() {
		var f domain.DebateFinding
		var raisedModel, targetModel, optA, optB, verdict, resNote sql.NullString
		var resVer sql.NullInt64
		if err := rows.Scan(&f.ID, &f.RoomID, &f.RunID, &f.ArtifactKey, &f.ArtifactVersion,
			&f.RaisedByRole, &raisedModel, &f.TargetRole, &targetModel, &f.Severity, &f.Title,
			&f.CritiqueMD, &f.EvidenceKeysJSON, &optA, &optB, &f.Status, &verdict, &resNote, &resVer,
			&f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.RaisedByModel = raisedModel.String
		f.TargetModel = targetModel.String
		f.OptionALabel = optA.String
		f.OptionBLabel = optB.String
		f.HumanVerdict = verdict.String
		f.ResolutionNote = resNote.String
		if resVer.Valid {
			v := int(resVer.Int64)
			f.ResolvedInVer = &v
		}
		f.EvidenceKeys = []string{}
		_ = json.Unmarshal([]byte(f.EvidenceKeysJSON), &f.EvidenceKeys)
		out = append(out, f)
	}
	return out, rows.Err()
}

// --- HITL Decisions ---

func (s *Store) AddHitlDecision(ctx context.Context, d *domain.HitlDecision) error {
	if d.CreatedAt == "" {
		d.CreatedAt = domain.NowRFC3339()
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO hitl_decisions (room_id, decision_kind, finding_id, chosen_option, note, sync_result_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		d.RoomID, d.DecisionKind, nullStr(d.FindingID), nullStr(d.ChosenOption), nullStr(d.Note), nullStr(d.SyncResultJSON), d.CreatedAt)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	d.ID = id
	return nil
}

func (s *Store) HasApproveSync(ctx context.Context, roomID string) (bool, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hitl_decisions WHERE room_id = ? AND decision_kind = 'APPROVE_SYNC'`, roomID).Scan(&cnt)
	return cnt > 0, err
}

func (s *Store) ListHitlDecisions(ctx context.Context, roomID string) ([]domain.HitlDecision, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, room_id, decision_kind, finding_id, chosen_option, note, sync_result_json, created_at
		FROM hitl_decisions WHERE room_id = ? ORDER BY id ASC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.HitlDecision{}
	for rows.Next() {
		var d domain.HitlDecision
		var fid, opt, note, syncRes sql.NullString
		if err := rows.Scan(&d.ID, &d.RoomID, &d.DecisionKind, &fid, &opt, &note, &syncRes, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.FindingID = fid.String
		d.ChosenOption = opt.String
		d.Note = note.String
		d.SyncResultJSON = syncRes.String
		out = append(out, d)
	}
	return out, rows.Err()
}

// --- Workers ---

func (s *Store) UpsertWorker(ctx context.Context, w domain.Worker) error {
	if w.LastHeartbeatAt == "" {
		w.LastHeartbeatAt = domain.NowRFC3339()
	}
	if w.Capabilities == nil {
		w.Capabilities = []string{}
	}
	w.CapabilitiesJSON = mustJSON(w.Capabilities, "[]")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO workers (id, display_name, endpoint_url, capabilities_json, status, last_heartbeat_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			display_name = excluded.display_name,
			endpoint_url = excluded.endpoint_url,
			capabilities_json = excluded.capabilities_json,
			status = excluded.status,
			last_heartbeat_at = excluded.last_heartbeat_at`,
		w.ID, w.DisplayName, nullStr(w.EndpointURL), w.CapabilitiesJSON, w.Status, w.LastHeartbeatAt)
	return err
}

func (s *Store) ListWorkers(ctx context.Context) ([]domain.Worker, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, display_name, endpoint_url, capabilities_json, status, last_heartbeat_at FROM workers ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Worker{}
	for rows.Next() {
		var w domain.Worker
		var ep sql.NullString
		if err := rows.Scan(&w.ID, &w.DisplayName, &ep, &w.CapabilitiesJSON, &w.Status, &w.LastHeartbeatAt); err != nil {
			return nil, err
		}
		w.EndpointURL = ep.String
		w.Capabilities = []string{}
		_ = json.Unmarshal([]byte(w.CapabilitiesJSON), &w.Capabilities)
		out = append(out, w)
	}
	return out, rows.Err()
}

// --- Aggregated Views ---

func (s *Store) GetRoomDetail(ctx context.Context, roomID string) (domain.RoomDetail, error) {
	var rd domain.RoomDetail
	r, err := s.GetRoom(ctx, roomID)
	if err != nil {
		return rd, err
	}
	rd.Room = r
	if rd.ChildRooms, err = s.ListChildRooms(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.Actors, err = s.ListActors(ctx); err != nil {
		return rd, err
	}
	if rd.Evidence, err = s.ListEvidence(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.Runs, err = s.ListRuns(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.Executions, err = s.ListStageExecutions(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.Attempts, err = s.ListAttempts(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.DecisionGateLogs, err = s.ListDecisionGateLogs(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.Messages, err = s.ListMessages(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.Artifacts, err = s.ListArtifacts(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.DebateFindings, err = s.ListFindings(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.HitlDecisions, err = s.ListHitlDecisions(ctx, roomID); err != nil {
		return rd, err
	}
	if rd.SharedContextHistory, err = s.ListSharedContextHistory(ctx, roomID, 25); err != nil {
		return rd, err
	}
	if len(rd.SharedContextHistory) > 0 {
		latest := rd.SharedContextHistory[0]
		rd.SharedContext = &latest
	}
	return rd, nil
}

func (s *Store) QueryModelROI(ctx context.Context, playbookID string) ([]domain.ModelROIRow, error) {
	var q string
	var args []any
	if playbookID == "" {
		q = `SELECT reviewer_model, author_model, total_findings, accepted_critical_count, friction_rejected_count, friction_rate, reviewer_cost_usd, accepted_critical_per_usd FROM v_model_friction_roi ORDER BY accepted_critical_per_usd DESC, total_findings DESC`
	} else {
		q = `
		WITH room_pair_findings AS (
		  SELECT
		    df.room_id,
		    COALESCE(NULLIF(df.raised_by_model, ''), 'unknown') AS reviewer_model,
		    COALESCE(NULLIF(df.target_model, ''), 'unknown')    AS author_model,
		    COUNT(*)                                            AS total_findings,
		    SUM(CASE WHEN df.severity IN ('HALLUCINATION','MUST_FIX')
		              AND COALESCE(df.human_verdict, df.status) IN ('ACCEPTED','FIXED','RESOLVED_BY_HITL')
		             THEN 1 ELSE 0 END)                         AS accepted_critical_count,
		    SUM(CASE WHEN df.status = 'REJECTED_WITH_REASON' OR df.human_verdict = 'DISMISSED'
		             THEN 1 ELSE 0 END)                         AS friction_rejected_count
		  FROM debate_findings df
		  JOIN rooms r ON r.id = df.room_id
		  WHERE r.playbook_id = ?
		  GROUP BY df.room_id, reviewer_model, author_model
		),
		reviewer_spend AS (
		  SELECT
		    se.room_id,
		    COALESCE(NULLIF(ea.model_name, ''), ea.executor_type) AS model_key,
		    SUM(ea.cost_usd)                                      AS total_cost_usd
		  FROM execution_attempts ea
		  JOIN stage_executions se ON se.id = ea.stage_exec_id
		  GROUP BY se.room_id, model_key
		)
		SELECT
		  rpf.reviewer_model,
		  rpf.author_model,
		  SUM(rpf.total_findings) AS total_findings,
		  SUM(rpf.accepted_critical_count) AS accepted_critical_count,
		  SUM(rpf.friction_rejected_count) AS friction_rejected_count,
		  ROUND(1.0 * SUM(rpf.friction_rejected_count) / MAX(SUM(rpf.total_findings), 1), 3) AS friction_rate,
		  ROUND(COALESCE(SUM(rs.total_cost_usd), 0), 4) AS reviewer_cost_usd,
		  ROUND(
		    CASE WHEN COALESCE(SUM(rs.total_cost_usd), 0) > 0
		         THEN 1.0 * SUM(rpf.accepted_critical_count) / SUM(rs.total_cost_usd)
		         ELSE 0 END, 2
		  ) AS accepted_critical_per_usd
		FROM room_pair_findings rpf
		LEFT JOIN reviewer_spend rs ON rs.room_id = rpf.room_id AND rs.model_key = rpf.reviewer_model
		GROUP BY rpf.reviewer_model, rpf.author_model
		ORDER BY accepted_critical_per_usd DESC, total_findings DESC`
		args = append(args, playbookID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ModelROIRow{}
	for rows.Next() {
		var r domain.ModelROIRow
		if err := rows.Scan(&r.ReviewerModel, &r.AuthorModel, &r.TotalFindings, &r.AcceptedCriticalCount,
			&r.FrictionRejectedCount, &r.FrictionRate, &r.ReviewerCostUSD, &r.AcceptedCriticalPerUSD); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- Shared Contexts (PM Orchestrator) ---

func normalizeSharedContextData(d *domain.SharedContextData) {
	if d.AgreedDecisions == nil {
		d.AgreedDecisions = []string{}
	}
	if d.ProgressTimeline == nil {
		d.ProgressTimeline = []string{}
	}
	if d.KeyFindings == nil {
		d.KeyFindings = []string{}
	}
	if d.NotesFromUsers == nil {
		d.NotesFromUsers = []string{}
	}
}

func (s *Store) SaveSharedContextNextVersion(ctx context.Context, sc *domain.SharedContextSnapshot) error {
	if sc.ID == "" {
		sc.ID = domain.NewID("sctx")
	}
	if sc.UpdatedBy == "" {
		sc.UpdatedBy = "pm"
	}
	if sc.CreatedAt == "" {
		sc.CreatedAt = domain.NowRFC3339()
	}
	normalizeSharedContextData(&sc.Data)
	dataJSON := mustJSON(sc.Data, "{}")
	var maxVer int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM room_shared_contexts WHERE room_id = ?`, sc.RoomID).Scan(&maxVer)
	sc.Version = maxVer + 1
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO room_shared_contexts (
			id, room_id, run_id, version, updated_by, trigger_stage,
			summary, data_json, rendered_md, neutral_md, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sc.ID, sc.RoomID, nullStr(sc.RunID), sc.Version, sc.UpdatedBy, nullStr(sc.TriggerStage),
		sc.Summary, dataJSON, sc.RenderedMD, sc.NeutralMD, sc.CreatedAt)
	return err
}

func scanSharedContextRow(scanner interface {
	Scan(dest ...any) error
}) (domain.SharedContextSnapshot, error) {
	var sc domain.SharedContextSnapshot
	var runID, stage, dataJSON sql.NullString
	err := scanner.Scan(&sc.ID, &sc.RoomID, &runID, &sc.Version, &sc.UpdatedBy, &stage,
		&sc.Summary, &dataJSON, &sc.RenderedMD, &sc.NeutralMD, &sc.CreatedAt)
	if err != nil {
		return sc, err
	}
	sc.RunID = runID.String
	sc.TriggerStage = stage.String
	if dataJSON.String != "" {
		_ = json.Unmarshal([]byte(dataJSON.String), &sc.Data)
	}
	normalizeSharedContextData(&sc.Data)
	return sc, nil
}

func (s *Store) GetLatestSharedContext(ctx context.Context, roomID string) (*domain.SharedContextSnapshot, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, room_id, run_id, version, updated_by, trigger_stage,
			summary, data_json, rendered_md, neutral_md, created_at
		FROM room_shared_contexts WHERE room_id = ? ORDER BY version DESC LIMIT 1`, roomID)
	sc, err := scanSharedContextRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sc, nil
}

func (s *Store) ListSharedContextHistory(ctx context.Context, roomID string, limit int) ([]domain.SharedContextSnapshot, error) {
	q := `
		SELECT id, room_id, run_id, version, updated_by, trigger_stage,
			summary, data_json, rendered_md, neutral_md, created_at
		FROM room_shared_contexts WHERE room_id = ? ORDER BY version DESC`
	var args []any
	args = append(args, roomID)
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SharedContextSnapshot{}
	for rows.Next() {
		sc, err := scanSharedContextRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}
