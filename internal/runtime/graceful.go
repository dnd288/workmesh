package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"workmesh/internal/domain"
)

type activeRunState struct {
	runID     string
	roomID    string
	cancel    context.CancelFunc
	done      chan struct{}
	finishing atomic.Bool
	cancelled atomic.Bool

	mu       sync.Mutex
	workDirs map[string]bool
}

func newActiveRunState(runID, roomID string, cancel context.CancelFunc) *activeRunState {
	return &activeRunState{
		runID:    runID,
		roomID:   roomID,
		cancel:   cancel,
		done:     make(chan struct{}),
		workDirs: make(map[string]bool),
	}
}

func (s *activeRunState) addWorkDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	s.mu.Lock()
	s.workDirs[dir] = true
	s.mu.Unlock()
}

func (s *activeRunState) listWorkDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.workDirs))
	for d := range s.workDirs {
		out = append(out, d)
	}
	return out
}

func (e *Engine) registerActiveRun(state *activeRunState) {
	e.mu.Lock()
	e.activeRuns[state.runID] = state
	e.mu.Unlock()
}

func (e *Engine) unregisterActiveRun(runID string) {
	e.mu.Lock()
	state, ok := e.activeRuns[runID]
	if ok {
		delete(e.activeRuns, runID)
	}
	e.mu.Unlock()
	if ok {
		close(state.done)
	}
}

func (e *Engine) getActiveRun(runID string) (*activeRunState, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.activeRuns[runID]
	return st, ok
}

func (e *Engine) findActiveRunForRoom(roomID string) (*activeRunState, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, st := range e.activeRuns {
		if st.roomID == roomID {
			return st, true
		}
	}
	return nil, false
}

// CancelRun immediately cancels an active run's context (terminating child PGIDs)
// and marks the run CANCELLED in SQLite.
func (e *Engine) CancelRun(ctx context.Context, runID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("runID is required")
	}

	state, active := e.getActiveRun(runID)
	if active {
		state.cancelled.Store(true)
	}

	if e.store != nil {
		if run, err := e.store.GetRun(ctx, runID); err == nil {
			_ = e.store.UpdateRunState(ctx, runID, domain.RunCancelled, run.CurrentStageID, run.ResumeCursor, true)
			e.emitEvent(domain.SSEEvent{
				Type:   "run.cancelled",
				RoomID: run.RoomID,
				Payload: map[string]any{
					"runId": runID,
				},
			})
		}
	}

	if active {
		state.cancel()
		select {
		case <-state.done:
		case <-time.After(3 * time.Second):
		case <-ctx.Done():
		}
	}
	return nil
}

// RequestFinish triggers GracefulFinish for an active run:
//  1. Writes `.workmesh/FINISH_REQUESTED` into all active attempt workspaces/worktrees,
//  2. Marks the run FINISHING_EARLY in SQLite,
//  3. Waits up to FinishGracePeriod (default 15s) for the agent to flush via `workmesh step`
//     before cancelling the context to reap child PGIDs cleanly.
func (e *Engine) RequestFinish(ctx context.Context, roomID, runID string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	var state *activeRunState
	var ok bool
	if strings.TrimSpace(runID) != "" {
		state, ok = e.getActiveRun(runID)
	} else if strings.TrimSpace(roomID) != "" {
		state, ok = e.findActiveRunForRoom(roomID)
		if ok {
			runID = state.runID
		}
	}

	if !ok && strings.TrimSpace(runID) == "" {
		return fmt.Errorf("no active run found for room %q", roomID)
	}

	var run domain.Run
	if e.store != nil && runID != "" {
		var err error
		run, err = e.store.GetRun(ctx, runID)
		if err != nil {
			return fmt.Errorf("load run %s: %w", runID, err)
		}
		if roomID == "" {
			roomID = run.RoomID
		}
	}

	if state != nil {
		state.finishing.Store(true)
	}

	dirs := e.collectRunWorkDirs(ctx, roomID, runID, state)
	for _, dir := range dirs {
		if e.wsMgr != nil {
			_ = e.wsMgr.WriteFinishRequested(dir)
		} else {
			_ = writeFinishMarkerFallback(dir)
		}
	}

	if e.store != nil && runID != "" {
		_ = e.store.UpdateRunState(ctx, runID, domain.RunFinishingEarly, run.CurrentStageID, run.ResumeCursor, false)
	}

	e.emitEvent(domain.SSEEvent{
		Type:   "run.finishing_early",
		RoomID: roomID,
		Payload: map[string]any{
			"runId":  runID,
			"roomId": roomID,
		},
	})

	if state != nil {
		grace := e.FinishGracePeriod
		if grace <= 0 {
			grace = 15 * time.Second
		}
		go func() {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-state.done:
			case <-timer.C:
				state.cancel()
			}
		}()
	}

	return nil
}

func (e *Engine) collectRunWorkDirs(ctx context.Context, roomID, runID string, state *activeRunState) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			return
		}
		seen[d] = true
		out = append(out, d)
	}

	if state != nil {
		for _, d := range state.listWorkDirs() {
			add(d)
		}
	}

	if e.store != nil && roomID != "" {
		if room, err := e.store.GetRoom(ctx, roomID); err == nil && room.WorktreePath != "" {
			add(room.WorktreePath)
		}
		if attempts, err := e.store.ListAttempts(ctx, roomID); err == nil {
			dataDir := e.dataDir()
			roomSeg := safeWorkspaceSeg(roomID, "room")
			for _, att := range attempts {
				if runID != "" && att.RunID != runID {
					continue
				}
				if att.Status != domain.AttemptRunning {
					continue
				}
				attSeg := safeWorkspaceSeg(att.ID, "")
				if attSeg == "" {
					continue
				}
				wsDir := filepath.Join(dataDir, "workspaces", roomSeg, attSeg)
				if info, err := os.Stat(wsDir); err == nil && info.IsDir() {
					add(wsDir)
				}
			}
		}
	}

	return out
}

func writeFinishMarkerFallback(workDir string) error {
	dir := filepath.Join(workDir, ".workmesh")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	content := fmt.Sprintf("requested_at=%s\n", time.Now().UTC().Format(time.RFC3339Nano))
	return os.WriteFile(filepath.Join(dir, "FINISH_REQUESTED"), []byte(content), 0o644)
}

func safeWorkspaceSeg(s, fallback string) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	clean := strings.Trim(sb.String(), ".-")
	if clean == "" {
		return fallback
	}
	return clean
}
