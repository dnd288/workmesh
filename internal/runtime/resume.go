package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"workmesh/internal/domain"
	"workmesh/internal/playbook"
)

// ResumeRun recovers an interrupted, failed, or paused run from its durable SQLite
// `resume_cursor_json`, skipping nodes already in CompletedNodes (SUCCEEDED).
func (e *Engine) ResumeRun(ctx context.Context, roomID, runID string) (domain.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.store == nil {
		return domain.Run{}, fmt.Errorf("engine requires store")
	}

	room, err := e.store.GetRoom(ctx, roomID)
	if err != nil {
		return domain.Run{}, fmt.Errorf("load room %s: %w", roomID, err)
	}
	pb, ok := e.GetPlaybook(room.PlaybookID)
	if !ok {
		return domain.Run{}, fmt.Errorf("unknown playbook %q for room %s", room.PlaybookID, roomID)
	}

	var run domain.Run
	if strings.TrimSpace(runID) != "" {
		run, err = e.store.GetRun(ctx, runID)
		if err != nil {
			return domain.Run{}, fmt.Errorf("load run %s: %w", runID, err)
		}
		if run.RoomID != roomID {
			return domain.Run{}, fmt.Errorf("run %s belongs to room %s, not %s", runID, run.RoomID, roomID)
		}
	} else {
		runs, err := e.store.ListRuns(ctx, roomID)
		if err != nil {
			return domain.Run{}, fmt.Errorf("list runs for room %s: %w", roomID, err)
		}
		if len(runs) == 0 {
			return domain.Run{}, fmt.Errorf("no runs exist for room %s", roomID)
		}
		run = runs[len(runs)-1]
	}

	if run.Status == domain.RunCompleted {
		return run, nil
	}
	if _, alreadyActive := e.getActiveRun(run.ID); alreadyActive {
		return run, fmt.Errorf("run %s is already active", run.ID)
	}

	// Reconcile any StageExecutions already SUCCEEDED in SQLite for this run
	// into CompletedNodes if not inside a retried loop iteration.
	if execs, err := e.store.ListStageExecutions(ctx, roomID); err == nil {
		seen := make(map[string]bool, len(run.ResumeCursor.CompletedNodes))
		for _, id := range run.ResumeCursor.CompletedNodes {
			seen[id] = true
		}
		for _, se := range execs {
			if se.RunID != run.ID {
				continue
			}
			if se.Status == domain.StageSucceeded && se.StageKind != "parallel_task" &&
				se.OuterLoopIndex == run.ResumeCursor.OuterLoop &&
				se.InnerLoopIndex == run.ResumeCursor.InnerLoop {
				if !seen[se.StageID] {
					seen[se.StageID] = true
					run.ResumeCursor.CompletedNodes = append(run.ResumeCursor.CompletedNodes, se.StageID)
				}
			}
		}
		// If all tasks of a parallel stage succeeded in this run, mark the parallel stage completed too.
		for _, stg := range flattenStages(pb.Stages) {
			if stg.Kind != "parallel" || seen[stg.ID] {
				continue
			}
			if allParallelTasksSucceeded(stg, execs, run.ID, run.ResumeCursor.OuterLoop, run.ResumeCursor.InnerLoop) {
				seen[stg.ID] = true
				run.ResumeCursor.CompletedNodes = append(run.ResumeCursor.CompletedNodes, stg.ID)
			}
		}
	}

	run.Status = domain.RunRunning
	if err := e.store.UpdateRunState(ctx, run.ID, domain.RunRunning, run.CurrentStageID, run.ResumeCursor, false); err != nil {
		return domain.Run{}, fmt.Errorf("mark run %s RUNNING: %w", run.ID, err)
	}
	_ = e.store.UpdateRoomStatus(ctx, roomID, domain.RoomRunning)

	e.emitEvent(domain.SSEEvent{
		Type:   "run.started",
		RoomID: roomID,
		Payload: map[string]any{
			"runId":       run.ID,
			"resumed":     true,
			"triggerKind": run.TriggerKind,
			"resumeStage": run.ResumeCursor.StageID,
		},
	})

	runCtx, cancel := context.WithCancel(ctx)
	active := newActiveRunState(run.ID, roomID, cancel)
	if room.WorktreePath != "" {
		active.addWorkDir(room.WorktreePath)
	}
	e.registerActiveRun(active)
	defer e.unregisterActiveRun(run.ID)

	return e.executeRun(runCtx, room, pb, run, "", true, active)
}

func (e *Engine) saveResumeCursor(ctx context.Context, runID, status, currentStageID string, cursor domain.ResumeCursor, finished bool) error {
	if e.store == nil || runID == "" {
		return nil
	}
	cursor.CompletedNodes = dedupeStrings(cursor.CompletedNodes)
	// Use Background if parent ctx was cancelled during cleanup so final status persists.
	saveCtx := ctx
	if saveCtx == nil || saveCtx.Err() != nil {
		saveCtx = context.Background()
	}
	return e.store.UpdateRunState(saveCtx, runID, status, currentStageID, cursor, finished)
}

func (e *Engine) restoreExecutionContext(ctx context.Context, st *execState) {
	if e.store == nil {
		return
	}
	if arts, err := e.store.ListArtifacts(ctx, st.room.ID); err == nil {
		for _, a := range arts {
			st.artifacts[a.ArtifactKey] = a.ContentMD
		}
	}
	execs, err := e.store.ListStageExecutions(ctx, st.room.ID)
	if err != nil {
		return
	}
	execByID := make(map[string]domain.StageExecution, len(execs))
	for _, se := range execs {
		execByID[se.ID] = se
		if se.GateVerdictJSON != "" {
			var verdict map[string]any
			if json.Unmarshal([]byte(se.GateVerdictJSON), &verdict) == nil {
				if code, ok := verdict["exitCode"]; ok {
					st.gateCtx[se.StageID+".exit_code"] = fmt.Sprint(code)
				}
				if outTail, ok := verdict["stdoutTail"].(string); ok {
					st.gateCtx[se.StageID+".stdout_tail"] = outTail
				}
				if errTail, ok := verdict["stderrTail"].(string); ok {
					st.gateCtx[se.StageID+".stderr_tail"] = errTail
					st.gateCtx[se.StageID+".stderr"] = errTail
				}
			}
		}
	}
	if msgs, err := e.store.ListMessages(ctx, st.room.ID); err == nil {
		for _, m := range msgs {
			if m.StageExecID == "" {
				continue
			}
			if se, ok := execByID[m.StageExecID]; ok && se.StageID != "" {
				st.stageOutputs[se.StageID] = m.SummaryMD
				if se.RoleID != "" {
					st.stageOutputs[se.StageID+"."+se.RoleID] = m.SummaryMD
				}
			}
		}
	}
}

func allParallelTasksSucceeded(stg playbook.Stage, execs []domain.StageExecution, runID string, outer, inner int) bool {
	if len(stg.Tasks) == 0 {
		return false
	}
	doneRoles := make(map[string]bool, len(stg.Tasks))
	for _, se := range execs {
		if se.RunID == runID && se.StageID == stg.ID && se.Status == domain.StageSucceeded &&
			se.OuterLoopIndex == outer && se.InnerLoopIndex == inner {
			doneRoles[se.RoleID] = true
		}
	}
	for _, t := range stg.Tasks {
		if !doneRoles[t.Role] {
			return false
		}
	}
	return true
}

func flattenStages(stages []playbook.Stage) []playbook.Stage {
	var out []playbook.Stage
	for _, s := range stages {
		out = append(out, s)
		if s.Kind == "loop_group" && len(s.Stages) > 0 {
			out = append(out, flattenStages(s.Stages)...)
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
