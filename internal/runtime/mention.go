package runtime

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"workmesh/internal/debate"
	"workmesh/internal/domain"
	"workmesh/internal/playbook"
)

// ErrNoRolesMentioned is returned by RunMentionRevision when a message contains
// no `@role` mentions matching any role in the room's playbook.
var ErrNoRolesMentioned = errors.New("no matching @role mentions found in message")

var mentionTokenRe = regexp.MustCompile(`(?:^|[\s(,])@([a-zA-Z0-9_-]+)`)

// HasPMMention reports whether messageText addresses the default @pm / @orchestrator PM agent.
func HasPMMention(messageText string) bool {
	matches := mentionTokenRe.FindAllStringSubmatch(messageText, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.ToLower(strings.TrimSpace(m[1]))
		if tok == "pm" || tok == "orchestrator" {
			return true
		}
	}
	return false
}

// MentionPlanner executes targeted revision runs for `@role` mentions in HITL rooms.
type MentionPlanner struct {
	engine *Engine
}

// NewMentionPlanner creates a MentionPlanner backed by engine.
func NewMentionPlanner(engine *Engine) *MentionPlanner {
	return &MentionPlanner{engine: engine}
}

// ParseMentions extracts deduplicated playbook role IDs mentioned in messageText,
// ordered deterministically by first appearance in playbook.Stages.
func ParseMentions(pb playbook.Playbook, messageText string) []string {
	matches := mentionTokenRe.FindAllStringSubmatch(messageText, -1)
	if len(matches) == 0 {
		return nil
	}

	aliasToRole := make(map[string]string, len(pb.Roles)*2)
	for roleID, role := range pb.Roles {
		aliasToRole[strings.ToLower(roleID)] = roleID
		mentionSlug := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(role.Mention), "@"))
		if mentionSlug != "" {
			aliasToRole[mentionSlug] = roleID
		}
	}

	mentioned := make(map[string]bool)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.ToLower(strings.TrimSpace(m[1]))
		if roleID, ok := aliasToRole[tok]; ok {
			mentioned[roleID] = true
		}
	}
	if len(mentioned) == 0 {
		return nil
	}

	// Order by playbook stage traversal order
	var ordered []string
	added := make(map[string]bool)
	addRole := func(r string) {
		if mentioned[r] && !added[r] {
			added[r] = true
			ordered = append(ordered, r)
		}
	}

	var walkStages func(stages []playbook.Stage)
	walkStages = func(stages []playbook.Stage) {
		for _, s := range stages {
			switch s.Kind {
			case "parallel":
				for _, t := range s.Tasks {
					addRole(t.Role)
				}
			case "sequential":
				addRole(s.Role)
			case "review_loop":
				addRole(s.ReviewerRole)
				addRole(s.AuthorRole)
			case "loop_group":
				walkStages(s.Stages)
			}
		}
	}
	walkStages(pb.Stages)

	// Any remaining mentioned roles not referenced inside stages are appended sorted.
	var tail []string
	for r := range mentioned {
		if !added[r] {
			tail = append(tail, r)
		}
	}
	sort.Strings(tail)
	return append(ordered, tail...)
}

// RunMentionRevision creates a TRIGGER_MENTION_REVISION run executing ONLY the roles
// mentioned via `@role` in messageText in playbook order, bumps artifact versions,
// runs a quick diff verification if AutoVerifyDiffOnMention is configured on a hitl_gate,
// and returns the room/run to WAITING_HITL.
func (p *MentionPlanner) RunMentionRevision(ctx context.Context, roomID, messageText string) (domain.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if p == nil || p.engine == nil || p.engine.store == nil {
		return domain.Run{}, fmt.Errorf("mention planner requires initialized engine and store")
	}

	room, err := p.engine.store.GetRoom(ctx, roomID)
	if err != nil {
		return domain.Run{}, fmt.Errorf("load room %s: %w", roomID, err)
	}
	pb, ok := p.engine.GetPlaybook(room.PlaybookID)
	if !ok {
		return domain.Run{}, fmt.Errorf("unknown playbook %q", room.PlaybookID)
	}

	roleIDs := ParseMentions(pb, messageText)
	if len(roleIDs) == 0 {
		return domain.Run{}, ErrNoRolesMentioned
	}

	run := domain.Run{
		ID:            domain.NewID("run"),
		RoomID:        room.ID,
		TriggerKind:   domain.TriggerMentionRevision,
		TriggerPrompt: messageText,
		Status:        domain.RunRunning,
		ResumeCursor: domain.ResumeCursor{
			CompletedNodes: []string{},
		},
		StartedAt: domain.NowRFC3339(),
	}
	if err := p.engine.store.CreateRun(ctx, &run); err != nil {
		return domain.Run{}, fmt.Errorf("create mention revision run: %w", err)
	}
	_ = p.engine.store.UpdateRoomStatus(ctx, room.ID, domain.RoomRunning)
	room.Status = domain.RoomRunning

	p.engine.emitEvent(domain.SSEEvent{
		Type:   "run.started",
		RoomID: room.ID,
		Payload: map[string]any{
			"runId":       run.ID,
			"triggerKind": run.TriggerKind,
			"roles":       roleIDs,
		},
	})

	runCtx, cancel := context.WithCancel(ctx)
	active := newActiveRunState(run.ID, room.ID, cancel)
	if room.WorktreePath != "" {
		active.addWorkDir(room.WorktreePath)
	}
	p.engine.registerActiveRun(active)
	defer p.engine.unregisterActiveRun(run.ID)

	st := newExecState(room, pb, run, active)
	if evList, err := p.engine.store.ListEvidence(ctx, room.ID); err == nil {
		st.evidence = evList
		for _, item := range evList {
			st.validEvKeys[item.EvKey] = true
		}
	}

	priorArtifacts := make(map[string]domain.Artifact)
	if arts, err := p.engine.store.ListArtifacts(ctx, room.ID); err == nil {
		for _, a := range arts {
			st.artifacts[a.ArtifactKey] = a.ContentMD
			priorArtifacts[a.ArtifactKey] = a
		}
	}

	var updatedArtifacts []string
	var revisionSummaries []string

	for _, roleID := range roleIDs {
		if err := runCtx.Err(); err != nil {
			_ = p.engine.saveResumeCursor(context.Background(), run.ID, domain.RunCancelled, st.cursor.StageID, st.snapshotCursor(), true)
			return st.run, err
		}

		actor, role, err := p.engine.ensureRoleActor(runCtx, pb, roleID)
		if err != nil {
			_ = p.engine.saveResumeCursor(context.Background(), run.ID, domain.RunFailed, st.cursor.StageID, st.snapshotCursor(), true)
			_ = p.engine.store.UpdateRoomStatus(context.Background(), room.ID, domain.RoomFailed)
			return st.run, err
		}

		stageID := "mention_" + roleID
		producesKey := resolveRoleRevisionArtifact(pb, roleID, priorArtifacts)

		se := domain.StageExecution{
			ID:        domain.NewID("stx"),
			RunID:     run.ID,
			RoomID:    room.ID,
			StageID:   stageID,
			StageKind: "sequential",
			RoleID:    roleID,
			ActorID:   actor.ID,
			Status:    domain.StageRunning,
			StartedAt: domain.NowRFC3339(),
		}
		if err := p.engine.store.CreateStageExecution(runCtx, &se); err != nil {
			return st.run, err
		}
		p.engine.emitEvent(domain.SSEEvent{
			Type:   "stage.started",
			RoomID: room.ID,
			Payload: map[string]any{
				"stageExecId": se.ID,
				"stageId":     stageID,
				"stageKind":   se.StageKind,
				"runId":       run.ID,
				"roleId":      roleID,
			},
		})

		prompt := buildMentionRevisionPrompt(roleID, role, messageText, producesKey, st.getArtifactsCopy(), st.getOutputsCopy())
		inputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), nil)
		chainRes, extracted, execErr := p.engine.invokeRoleAttempt(runCtx, st, se, roleID, actor, role, prompt, "artifact_draft", st.evidence, inputs)
		if execErr != nil {
			_ = p.engine.store.FinishStageExecution(context.Background(), se.ID, domain.StageFailed, "", nil, nil)
			p.engine.emitStageFinished(room.ID, se.ID, stageID, domain.StageFailed)
			_ = p.engine.saveResumeCursor(context.Background(), run.ID, domain.RunFailed, stageID, st.snapshotCursor(), true)
			_ = p.engine.store.UpdateRoomStatus(context.Background(), room.ID, domain.RoomFailed)
			p.engine.emitEvent(domain.SSEEvent{
				Type:   "run.failed",
				RoomID: room.ID,
				Payload: map[string]any{
					"runId": run.ID,
					"error": execErr.Error(),
				},
			})
			return st.run, execErr
		}

		summary := p.engine.persistAttemptResults(runCtx, st, se, stageID, roleID, actor, role, producesKey, fmt.Sprintf("Targeted @mention revision: %s", strings.TrimSpace(messageText)), chainRes, extracted, domain.StageSucceeded)
		revisionSummaries = append(revisionSummaries, fmt.Sprintf("@%s: %s", actor.Slug, summary))
		if producesKey != "" {
			updatedArtifacts = append(updatedArtifacts, producesKey)
		}
		st.markNodeCompleted(stageID)
	}

	// Quick diff verification when a hitl_gate configures AutoVerifyDiffOnMention
	hitlStage, hasHitl := findHitlGateStage(pb.Stages)
	if hasHitl && hitlStage.AutoVerifyDiffOnMention && len(updatedArtifacts) > 0 {
		verifySummary := p.buildMentionDiffVerification(ctx, room.ID, priorArtifacts, updatedArtifacts, st.validEvKeys)
		if verifySummary != "" {
			if wmActor, err := p.engine.ensureSystemActor(ctx, "workmesh", "Workmesh Runtime"); err == nil {
				msg := domain.RoomMessage{
					RoomID:      room.ID,
					RunID:       run.ID,
					ActorID:     wmActor.ID,
					AuthorBadge: "diff_verify",
					SummaryMD:   verifySummary,
					CreatedVia:  "runtime",
				}
				_ = p.engine.store.AddMessage(ctx, &msg)
				p.engine.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: room.ID, Payload: msg})
			}
			revisionSummaries = append(revisionSummaries, verifySummary)
		}
	}

	hitlID := "hitl_approval"
	if hasHitl {
		hitlID = hitlStage.ID
	}
	finalSummary := strings.Join(revisionSummaries, "\n")
	st.mu.Lock()
	st.cursor.StageID = hitlID
	st.cursor.PausedAtHitlID = hitlID
	st.run.Status = domain.RunWaitingHITL
	st.run.CurrentStageID = hitlID
	st.run.ResumeCursor = st.cursor
	st.mu.Unlock()

	_ = p.engine.saveResumeCursor(ctx, run.ID, domain.RunWaitingHITL, hitlID, st.snapshotCursor(), false)
	_ = p.engine.store.UpdateRoomStatus(ctx, room.ID, domain.RoomWaitingHITL)

	if freshRoom, err := p.engine.store.GetRoom(ctx, room.ID); err == nil {
		room = freshRoom
	} else {
		room.Status = domain.RoomWaitingHITL
	}

	p.engine.emitEvent(domain.SSEEvent{
		Type:   "run.waiting_hitl",
		RoomID: room.ID,
		Payload: map[string]any{
			"runId":   run.ID,
			"stageId": hitlID,
			"summary": finalSummary,
		},
	})
	p.engine.notifyWaitingHITL(ctx, room, finalSummary)
	return st.run, nil
}

func (p *MentionPlanner) buildMentionDiffVerification(
	ctx context.Context,
	roomID string,
	prior map[string]domain.Artifact,
	updatedKeys []string,
	validEvKeys map[string]bool,
) string {
	seen := make(map[string]bool, len(updatedKeys))
	var lines []string
	for _, key := range updatedKeys {
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		latest, err := p.engine.store.GetLatestArtifact(ctx, roomID, key)
		if err != nil {
			continue
		}
		prev, hadPrev := prior[key]
		if hadPrev {
			diff := debate.ComputeDiff(prev.ContentMD, latest.ContentMD, fmt.Sprintf("%s v%d", key, prev.Version), fmt.Sprintf("%s v%d", key, latest.Version))
			_, missing := debate.ExtractAndValidateCitations(latest.ContentMD, validEvKeys)
			line := fmt.Sprintf("Verified diff `%s` v%d -> v%d (+%d / -%d lines)", key, prev.Version, latest.Version, diff.AddedCount, diff.RemovedCount)
			if len(missing) > 0 {
				line += fmt.Sprintf(" [missing citations: %s]", strings.Join(missing, ", "))
			}
			lines = append(lines, line)
		} else {
			lines = append(lines, fmt.Sprintf("Created `%s` v%d", key, latest.Version))
		}
	}
	return strings.Join(lines, "\n")
}

func resolveRoleRevisionArtifact(pb playbook.Playbook, roleID string, existing map[string]domain.Artifact) string {
	var candidates []string
	var walk func(stages []playbook.Stage)
	walk = func(stages []playbook.Stage) {
		for _, s := range stages {
			switch s.Kind {
			case "sequential":
				if s.Role == roleID && s.ProducesArtifact != "" {
					candidates = append(candidates, s.ProducesArtifact)
				}
			case "parallel":
				for _, t := range s.Tasks {
					if t.Role == roleID && t.ProducesArtifact != "" {
						candidates = append(candidates, t.ProducesArtifact)
					}
				}
			case "review_loop":
				if s.AuthorRole == roleID && s.TargetArtifact != "" {
					candidates = append(candidates, s.TargetArtifact)
				}
			case "loop_group":
				walk(s.Stages)
			}
		}
	}
	walk(pb.Stages)

	if role, ok := pb.Roles[roleID]; ok {
		for _, k := range role.CanWriteArtifacts {
			if k != "" {
				candidates = append(candidates, k)
			}
		}
	}

	// Prefer the last/highest-stage candidate that already exists in the room.
	for i := len(candidates) - 1; i >= 0; i-- {
		if _, ok := existing[candidates[i]]; ok {
			return candidates[i]
		}
	}
	if len(candidates) > 0 {
		return candidates[len(candidates)-1]
	}
	return ""
}

func buildMentionRevisionPrompt(
	roleID string,
	role playbook.Role,
	messageText string,
	producesKey string,
	artifacts map[string]string,
	outputs map[string]string,
) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Targeted HITL revision requested for %s (%s).\n", firstNonEmpty(role.Mention, "@"+roleID), role.Label)
	fmt.Fprintf(&sb, "User Request:\n%s\n", strings.TrimSpace(messageText))
	if producesKey != "" {
		fmt.Fprintf(&sb, "\nYou own updating artifact `%s` to the next version.\n", producesKey)
		if cur, ok := artifacts[producesKey]; ok && strings.TrimSpace(cur) != "" {
			fmt.Fprintf(&sb, "\n### Current `%s` Content\n%s\n", producesKey, cur)
		}
	}
	if len(outputs) > 0 {
		sb.WriteString("\n### Recent Revision Context from Prior Mentioned Roles\n")
		keys := make([]string, 0, len(outputs))
		for k := range outputs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&sb, "- %s: %s\n", k, outputs[k])
		}
	}
	sb.WriteString("\nCite sources using `[ev:...]` where applicable.\n")
	return sb.String()
}

func findHitlGateStage(stages []playbook.Stage) (playbook.Stage, bool) {
	for _, s := range stages {
		if s.Kind == "hitl_gate" {
			return s, true
		}
		if len(s.Stages) > 0 {
			if sub, ok := findHitlGateStage(s.Stages); ok {
				return sub, true
			}
		}
	}
	return playbook.Stage{}, false
}
