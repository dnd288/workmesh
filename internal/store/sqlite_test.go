package store

import (
	"context"
	"testing"

	"workmesh/internal/domain"
)

func TestStoreCRUDAndAttemptTokenVerification(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	rm := &domain.Room{
		PlaybookID:    "project-deal-proposal",
		Title:         "Deal #42",
		Status:        domain.RoomRunning,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := s.CreateRoom(ctx, rm); err != nil {
		t.Fatalf("create room: %v", err)
	}

	ev := &domain.EvidenceItem{
		RoomID:      rm.ID,
		EvKey:       "ev:crm_deal",
		SourceKind:  "crm_deal",
		Title:       "Deal #42 Summary",
		ContentText: "Budget 50k USD",
	}
	if err := s.UpsertEvidence(ctx, ev); err != nil {
		t.Fatalf("upsert evidence: %v", err)
	}

	run := &domain.Run{
		RoomID:      rm.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunRunning,
	}
	if err := s.CreateRun(ctx, run); err != nil {
		t.Fatalf("create run: %v", err)
	}

	se := &domain.StageExecution{
		RunID:     run.ID,
		RoomID:    rm.ID,
		StageID:   "review_and_fix",
		StageKind: "review_loop",
		RoleID:    "reviewer",
		ActorID:   "act_sys_workmesh",
		Status:    domain.StageRunning,
	}
	if err := s.CreateStageExecution(ctx, se); err != nil {
		t.Fatalf("create stage exec: %v", err)
	}

	rawTok := domain.NewSecretToken()
	ea := &domain.ExecutionAttempt{
		StageExecID:      se.ID,
		RunID:            run.ID,
		RoomID:           rm.ID,
		AttemptNumber:    1,
		ProfileID:        "claude_reviewer",
		ExecutorType:     "claude",
		ModelName:        "sonnet",
		AttemptTokenHash: domain.SHA256Hex(rawTok),
		Status:           domain.AttemptRunning,
	}
	if err := s.CreateAttempt(ctx, ea); err != nil {
		t.Fatalf("create attempt: %v", err)
	}

	// Valid room + token passes
	gotEA, gotSE, err := s.VerifyAttemptToken(ctx, rm.ID, rawTok)
	if err != nil {
		t.Fatalf("expected valid token, got %v", err)
	}
	if gotEA.ID != ea.ID || gotSE.ID != se.ID {
		t.Fatalf("mismatch attempt/stage")
	}

	// Cross-room write rejected
	if _, _, err := s.VerifyAttemptToken(ctx, "rm_other", rawTok); err == nil {
		t.Fatalf("expected error for wrong room")
	}

	// Expired/finished attempt rejected
	ea.Status = domain.AttemptSucceeded
	if err := s.FinishAttempt(ctx, ea); err != nil {
		t.Fatalf("finish attempt: %v", err)
	}
	if _, _, err := s.VerifyAttemptToken(ctx, rm.ID, rawTok); err == nil {
		t.Fatalf("expected error after attempt finished")
	}
}

func TestModelFrictionROISumsIdenticalCostsAcrossRooms(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// Create 2 different rooms where reviewer cost in each room is identically $0.10.
	// Ensures the fixed v_model_friction_roi view sums to $0.20 (not deduplicated to $0.10).
	for i, suffix := range []string{"A", "B"} {
		rm := &domain.Room{PlaybookID: "project-deal-proposal", Title: "Deal " + suffix, Status: domain.RoomWaitingHITL}
		if err := s.CreateRoom(ctx, rm); err != nil {
			t.Fatal(err)
		}
		run := &domain.Run{RoomID: rm.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunCompleted}
		if err := s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		se := &domain.StageExecution{RunID: run.ID, RoomID: rm.ID, StageID: "rev", StageKind: "review_loop", Status: domain.StageSucceeded}
		if err := s.CreateStageExecution(ctx, se); err != nil {
			t.Fatal(err)
		}
		ea := &domain.ExecutionAttempt{
			StageExecID: se.ID, RunID: run.ID, RoomID: rm.ID, AttemptNumber: 1,
			ProfileID: "claude_reviewer", ExecutorType: "claude", ModelName: "claude-sonnet",
			Status: domain.AttemptSucceeded, CostUSD: 0.10,
		}
		if err := s.CreateAttempt(ctx, ea); err != nil {
			t.Fatal(err)
		}
		f := &domain.DebateFinding{
			RoomID: rm.ID, RunID: run.ID, ArtifactKey: "proposal", ArtifactVersion: 1,
			RaisedByRole: "reviewer", RaisedByModel: "claude-sonnet",
			TargetRole: "presales", TargetModel: "gemini-pro",
			Severity: domain.SeverityHallucination, Title: "Fake timeline " + suffix,
			CritiqueMD: "Not in evidence", Status: domain.FindingFixed,
			HumanVerdict: domain.VerdictAccepted,
		}
		if i == 1 {
			f.Severity = domain.SeverityMustFix
		}
		if err := s.AddFinding(ctx, f); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := s.QueryModelROI(ctx, "")
	if err != nil {
		t.Fatalf("query model roi: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	r := rows[0]
	if r.AcceptedCriticalCount != 2 {
		t.Fatalf("expected accepted_critical_count=2, got %d", r.AcceptedCriticalCount)
	}
	if r.ReviewerCostUSD != 0.20 {
		t.Fatalf("expected reviewer_cost_usd=0.20, got %v", r.ReviewerCostUSD)
	}
	if r.AcceptedCriticalPerUSD != 10.0 {
		t.Fatalf("expected accepted_critical_per_usd=10.0, got %v", r.AcceptedCriticalPerUSD)
	}
}

func TestSharedContextPersistenceAndHistory(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	rm := &domain.Room{Title: "SharedCtx Room", PlaybookID: "code_review"}
	if err := s.CreateRoom(ctx, rm); err != nil {
		t.Fatalf("create room: %v", err)
	}

	latestEmpty, err := s.GetLatestSharedContext(ctx, rm.ID)
	if err != nil || latestEmpty != nil {
		t.Fatalf("expected (nil, nil) for empty shared context, got (%v, %v)", latestEmpty, err)
	}

	sc1 := &domain.SharedContextSnapshot{
		RoomID:       rm.ID,
		UpdatedBy:    "seed",
		TriggerStage: "seed",
		Summary:      "Seeded v1",
		Data: domain.SharedContextData{
			GoalConventions: "Build clean Go REST API",
			AgreedDecisions: []string{"Use SQLite WAL"},
			KeyFindings:     []string{"Initial risk: race conditions"},
			NextHandoff:     "Start architect stage",
		},
		RenderedMD: "# Goal\nBuild clean Go REST API",
		NeutralMD:  "# Goal\nBuild clean Go REST API",
	}
	if err := s.SaveSharedContextNextVersion(ctx, sc1); err != nil {
		t.Fatalf("save v1: %v", err)
	}
	if sc1.Version != 1 {
		t.Fatalf("expected version 1, got %d", sc1.Version)
	}

	sc2 := &domain.SharedContextSnapshot{
		RoomID:       rm.ID,
		UpdatedBy:    "pm:deepseek_api",
		TriggerStage: "architect",
		Summary:      "Architect completed",
		Data: domain.SharedContextData{
			GoalConventions:  "Build clean Go REST API",
			AgreedDecisions:  []string{"Use SQLite WAL", "Add SSE events"},
			ProgressTimeline: []string{"[architect] Designed schema"},
			KeyFindings:      []string{"Initial risk: race conditions"},
			NextHandoff:      "Implement handlers",
			NotesFromUsers:   []string{"Keep tests fast"},
		},
		RenderedMD: "# Goal\nBuild clean Go REST API\n\n## Timeline\n- [architect]",
		NeutralMD:  "# Goal\nBuild clean Go REST API",
	}
	if err := s.SaveSharedContextNextVersion(ctx, sc2); err != nil {
		t.Fatalf("save v2: %v", err)
	}
	if sc2.Version != 2 {
		t.Fatalf("expected version 2, got %d", sc2.Version)
	}

	latest, err := s.GetLatestSharedContext(ctx, rm.ID)
	if err != nil || latest == nil {
		t.Fatalf("get latest: %v, %v", latest, err)
	}
	if latest.Version != 2 || len(latest.Data.AgreedDecisions) != 2 || len(latest.Data.NotesFromUsers) != 1 {
		t.Fatalf("unexpected latest snapshot: %+v", latest)
	}

	detail, err := s.GetRoomDetail(ctx, rm.ID)
	if err != nil {
		t.Fatalf("get room detail: %v", err)
	}
	if detail.SharedContext == nil || detail.SharedContext.Version != 2 {
		t.Fatalf("expected RoomDetail SharedContext v2, got %+v", detail.SharedContext)
	}
	if len(detail.SharedContextHistory) != 2 || detail.SharedContextHistory[0].Version != 2 || detail.SharedContextHistory[1].Version != 1 {
		t.Fatalf("expected descending history [2,1], got %+v", detail.SharedContextHistory)
	}
}
