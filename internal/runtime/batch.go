package runtime

import (
	"context"
	"fmt"
	"strings"
	"time"

	"workmesh/internal/domain"
	"workmesh/internal/store"
)

const defaultBatchPollInterval = 150 * time.Millisecond

// BatchRunner orchestrates sequential execution across child rooms of a Batch parent room,
// guaranteeing child `i+1` creates its worktree from `main` only after child `i` merges/completes.
type BatchRunner struct {
	engine       *Engine
	store        *store.Store
	pollInterval time.Duration
	onChildHITL  func(ctx context.Context, child domain.Room) error
}

// NewBatchRunner creates a BatchRunner backed by engine.
func NewBatchRunner(engine *Engine) *BatchRunner {
	var st *store.Store
	if engine != nil {
		st = engine.store
	}
	return &BatchRunner{
		engine:       engine,
		store:        st,
		pollInterval: defaultBatchPollInterval,
	}
}

// SetPollInterval overrides how often BatchRunner polls when waiting on a child in WAITING_HITL.
func (b *BatchRunner) SetPollInterval(d time.Duration) {
	if d > 0 {
		b.pollInterval = d
	}
}

// SetOnChildHITL installs an optional hook invoked when a child room enters WAITING_HITL
// (e.g. for automated approval/merge policies or integration tests).
func (b *BatchRunner) SetOnChildHITL(fn func(ctx context.Context, child domain.Room) error) {
	b.onChildHITL = fn
}

// StartBatch executes all child rooms of parentRoomID sequentially in batch_order order.
func (b *BatchRunner) StartBatch(ctx context.Context, parentRoomID string) error {
	return b.runBatch(ctx, parentRoomID, false)
}

// ResumeBatch resumes a batch parent room, skipping already APPROVED/MERGED children
// and resuming any interrupted child before continuing sequentially.
func (b *BatchRunner) ResumeBatch(ctx context.Context, parentRoomID string) error {
	return b.runBatch(ctx, parentRoomID, true)
}

func (b *BatchRunner) runBatch(ctx context.Context, parentRoomID string, isResume bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if b == nil || b.engine == nil || b.store == nil {
		return fmt.Errorf("batch runner requires initialized engine and store")
	}

	parent, err := b.store.GetRoom(ctx, parentRoomID)
	if err != nil {
		return fmt.Errorf("load parent room %s: %w", parentRoomID, err)
	}
	children, err := b.store.ListChildRooms(ctx, parentRoomID)
	if err != nil {
		return fmt.Errorf("list child rooms for %s: %w", parentRoomID, err)
	}
	if len(children) == 0 {
		return fmt.Errorf("parent room %s has no child rooms", parentRoomID)
	}

	parentRun := domain.Run{
		ID:          domain.NewID("run"),
		RoomID:      parent.ID,
		TriggerKind: domain.TriggerBatchChild,
		Status:      domain.RunRunning,
		ResumeCursor: domain.ResumeCursor{
			CompletedNodes: []string{},
		},
		StartedAt: domain.NowRFC3339(),
	}
	if isResume {
		if runs, rerr := b.store.ListRuns(ctx, parent.ID); rerr == nil && len(runs) > 0 {
			parentRun = runs[len(runs)-1]
			parentRun.Status = domain.RunRunning
			_ = b.store.UpdateRunState(ctx, parentRun.ID, domain.RunRunning, parentRun.CurrentStageID, parentRun.ResumeCursor, false)
		} else {
			_ = b.store.CreateRun(ctx, &parentRun)
		}
	} else {
		_ = b.store.CreateRun(ctx, &parentRun)
	}

	_ = b.store.UpdateRoomStatus(ctx, parent.ID, domain.RoomRunning)
	b.engine.emitEvent(domain.SSEEvent{
		Type:   "batch.started",
		RoomID: parent.ID,
		Payload: map[string]any{
			"parentRoomId": parent.ID,
			"childCount":   len(children),
			"resumed":      isResume,
		},
	})

	for _, child := range children {
		if err := ctx.Err(); err != nil {
			_ = b.store.UpdateRunState(context.Background(), parentRun.ID, domain.RunInterrupted, child.ID, parentRun.ResumeCursor, false)
			return err
		}

		freshChild, err := b.store.GetRoom(ctx, child.ID)
		if err != nil {
			return fmt.Errorf("reload child room %s: %w", child.ID, err)
		}
		if freshChild.Status == domain.RoomApproved || freshChild.Status == domain.RoomMerged {
			parentRun.ResumeCursor.CompletedNodes = dedupeStrings(append(parentRun.ResumeCursor.CompletedNodes, freshChild.ID))
			continue
		}

		parentRun.CurrentStageID = freshChild.ID
		parentRun.ResumeCursor.ActiveChildRoom = freshChild.ID
		_ = b.store.UpdateRunState(ctx, parentRun.ID, domain.RunRunning, freshChild.ID, parentRun.ResumeCursor, false)

		if err := b.executeOrResumeChild(ctx, freshChild, isResume); err != nil {
			_ = b.store.UpdateRunState(context.Background(), parentRun.ID, domain.RunFailed, freshChild.ID, parentRun.ResumeCursor, true)
			_ = b.store.UpdateRoomStatus(context.Background(), parent.ID, domain.RoomFailed)
			return err
		}

		if err := b.waitForChildCompletion(ctx, freshChild.ID); err != nil {
			_ = b.store.UpdateRunState(context.Background(), parentRun.ID, domain.RunFailed, freshChild.ID, parentRun.ResumeCursor, true)
			_ = b.store.UpdateRoomStatus(context.Background(), parent.ID, domain.RoomFailed)
			return err
		}

		b.engine.RollupChildToParentContext(ctx, parent.ID, freshChild.ID)
		parentRun.ResumeCursor.CompletedNodes = dedupeStrings(append(parentRun.ResumeCursor.CompletedNodes, freshChild.ID))
		_ = b.store.UpdateRunState(ctx, parentRun.ID, domain.RunRunning, freshChild.ID, parentRun.ResumeCursor, false)
	}

	parentRun.ResumeCursor.ActiveChildRoom = ""
	_ = b.store.UpdateRunState(ctx, parentRun.ID, domain.RunCompleted, "", parentRun.ResumeCursor, true)

	finalStatus := domain.RoomApproved
	if parent.WorkspaceMode == domain.WorkspaceGitWorktree {
		finalStatus = domain.RoomMerged
	}
	_ = b.store.UpdateRoomStatus(ctx, parent.ID, finalStatus)
	b.engine.emitEvent(domain.SSEEvent{
		Type:   "batch.completed",
		RoomID: parent.ID,
		Payload: map[string]any{
			"parentRoomId": parent.ID,
			"status":       finalStatus,
		},
	})
	return nil
}

func (b *BatchRunner) executeOrResumeChild(ctx context.Context, child domain.Room, allowResume bool) error {
	if allowResume && (child.Status == domain.RoomRunning || child.Status == domain.RoomWaitingHITL || child.Status == domain.RoomFailed) {
		runs, err := b.store.ListRuns(ctx, child.ID)
		if err == nil && len(runs) > 0 {
			last := runs[len(runs)-1]
			switch last.Status {
			case domain.RunInterrupted, domain.RunRunning, domain.RunFailed:
				_, err = b.engine.ResumeRun(ctx, child.ID, last.ID)
				return err
			case domain.RunWaitingHITL:
				return nil
			case domain.RunCompleted:
				return nil
			}
		}
	}
	_, err := b.engine.StartRun(ctx, child.ID, RunOpts{TriggerKind: domain.TriggerBatchChild})
	return err
}

func (b *BatchRunner) waitForChildCompletion(ctx context.Context, childID string) error {
	hookCalled := false
	for {
		child, err := b.store.GetRoom(ctx, childID)
		if err != nil {
			return fmt.Errorf("reload child room %s: %w", childID, err)
		}
		switch strings.ToUpper(child.Status) {
		case domain.RoomApproved, domain.RoomMerged:
			return nil
		case domain.RoomFailed:
			return fmt.Errorf("child room %s failed", childID)
		case domain.RoomWaitingHITL:
			if !hookCalled && b.onChildHITL != nil {
				hookCalled = true
				if err := b.onChildHITL(ctx, child); err != nil {
					return fmt.Errorf("child %s HITL hook failed: %w", childID, err)
				}
				continue
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(b.pollInterval):
		}
	}
}
