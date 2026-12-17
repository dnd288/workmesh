package server

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"workmesh/internal/debate"
	"workmesh/internal/domain"
	"workmesh/internal/runtime"
)

var stepMentionRe = regexp.MustCompile(`(?:^|[\s(,])@([a-zA-Z0-9_-]+)`)

func (s *Server) verifyStepAuth(w http.ResponseWriter, r *http.Request) (string, domain.ExecutionAttempt, domain.StageExecution, bool) {
	roomID := r.PathValue("id")
	if roomID == "" {
		writeError(w, http.StatusBadRequest, "room id is required")
		return "", domain.ExecutionAttempt{}, domain.StageExecution{}, false
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 8 || !strings.EqualFold(auth[:7], "Bearer ") {
		writeError(w, http.StatusUnauthorized, "missing Authorization: Bearer <attempt_token>")
		return "", domain.ExecutionAttempt{}, domain.StageExecution{}, false
	}
	rawToken := strings.TrimSpace(auth[7:])
	if rawToken == "" {
		writeError(w, http.StatusUnauthorized, "empty Bearer attempt token")
		return "", domain.ExecutionAttempt{}, domain.StageExecution{}, false
	}
	ea, se, err := s.store.VerifyAttemptToken(r.Context(), roomID, rawToken)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return "", domain.ExecutionAttempt{}, domain.StageExecution{}, false
	}
	return roomID, ea, se, true
}

func (s *Server) roomValidEvKeys(ctx context.Context, roomID string) map[string]bool {
	items, err := s.store.ListEvidence(ctx, roomID)
	if err != nil {
		return map[string]bool{}
	}
	valid := make(map[string]bool, len(items))
	for _, it := range items {
		valid[it.EvKey] = true
	}
	return valid
}

func (s *Server) resolveStepActorID(ctx context.Context, se domain.StageExecution, preferredSlug string) string {
	if se.ActorID != "" {
		return se.ActorID
	}
	if slug := strings.TrimPrefix(strings.TrimSpace(preferredSlug), "@"); slug != "" {
		if a, err := s.store.GetActorBySlug(ctx, slug); err == nil && a.ID != "" {
			return a.ID
		}
	}
	if a, err := s.store.GetActorBySlug(ctx, "workmesh"); err == nil && a.ID != "" {
		return a.ID
	}
	return "act_sys_workmesh"
}

func (s *Server) handleStepMessage(w http.ResponseWriter, r *http.Request) {
	roomID, ea, se, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}

	var body struct {
		Summary          string   `json:"summary"`
		SummaryMD        string   `json:"summaryMd"`
		SummaryMDSnake   string   `json:"summary_md"`
		Mentions         []string `json:"mentions"`
		AuthorBadge      string   `json:"authorBadge"`
		AuthorBadgeSnake string   `json:"author_badge"`
		ActorSlug        string   `json:"actorSlug"`
		ActorSlugSnake   string   `json:"actor_slug"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	summary := firstNonEmpty(body.SummaryMD, body.SummaryMDSnake, body.Summary)
	if summary == "" {
		writeError(w, http.StatusBadRequest, "summary is required")
		return
	}

	mentions := normalizeMentionsSlice(body.Mentions, summary)
	validEv := s.roomValidEvKeys(r.Context(), roomID)
	validCites, missingCites := debate.ExtractAndValidateCitations(summary, validEv)

	actorID := s.resolveStepActorID(r.Context(), se, firstNonEmpty(body.ActorSlug, body.ActorSlugSnake))
	badge := firstNonEmpty(body.AuthorBadge, body.AuthorBadgeSnake, ea.ExecutorType, ea.ProfileID, "step")

	msgKind := domain.MsgKindWorkerReport
	switch se.StageKind {
	case "supervisor":
		msgKind = domain.MsgKindLead
	case "command_gate", "decision_gate", "supervisor_gate":
		msgKind = domain.MsgKindGateResult
	}

	msg := domain.RoomMessage{
		RoomID:            roomID,
		RunID:             ea.RunID,
		StageExecID:       ea.StageExecID,
		ParentStageExecID: se.ParentStageExecID,
		MessageKind:       msgKind,
		ActorID:           actorID,
		AuthorBadge:       badge,
		SummaryMD:         summary,
		Mentions:          mentions,
		CreatedVia:        "step",
	}
	if err := s.store.AddMessage(r.Context(), &msg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.hub.Publish(domain.SSEEvent{Type: "message.created", RoomID: roomID, Payload: msg})

	writeJSON(w, http.StatusCreated, map[string]any{
		"message":          msg,
		"validCitations":   validCites,
		"missingCitations": missingCites,
	})
}

func (s *Server) handleStepFinding(w http.ResponseWriter, r *http.Request) {
	roomID, ea, se, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}

	var body struct {
		Severity          string   `json:"severity"`
		ArtifactKey       string   `json:"artifactKey"`
		ArtifactKeySnake  string   `json:"artifact_key"`
		Artifact          string   `json:"artifact"`
		ArtifactVersion   int      `json:"artifactVersion"`
		ArtifactVerSnake  int      `json:"artifact_version"`
		EvidenceKeys      []string `json:"evidenceKeys"`
		EvidenceKeysSnake []string `json:"evidence_keys"`
		Evidence          []string `json:"evidence"`
		Title             string   `json:"title"`
		CritiqueMD        string   `json:"critiqueMd"`
		CritiqueMDSnake   string   `json:"critique_md"`
		Critique          string   `json:"critique"`
		OptionALabel      string   `json:"optionALabel"`
		OptionALabelSnake string   `json:"option_a_label"`
		OptionA           string   `json:"optionA"`
		OptionASnake      string   `json:"option_a"`
		OptionBLabel      string   `json:"optionBLabel"`
		OptionBLabelSnake string   `json:"option_b_label"`
		OptionB           string   `json:"optionB"`
		OptionBSnake      string   `json:"option_b"`
		RaisedByRole      string   `json:"raisedByRole"`
		RaisedByRoleSnake string   `json:"raised_by_role"`
		TargetRole        string   `json:"targetRole"`
		TargetRoleSnake   string   `json:"target_role"`
		TargetModel       string   `json:"targetModel"`
		TargetModelSnake  string   `json:"target_model"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	sev := strings.ToUpper(strings.TrimSpace(body.Severity))
	switch sev {
	case domain.SeverityHallucination, domain.SeverityMustFix, domain.SeverityRisk, domain.SeverityJudgmentCall:
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid severity %q", body.Severity))
		return
	}

	artKey := firstNonEmpty(body.ArtifactKey, body.ArtifactKeySnake, body.Artifact)
	if artKey == "" {
		writeError(w, http.StatusBadRequest, "artifactKey is required")
		return
	}
	title := strings.TrimSpace(body.Title)
	critique := firstNonEmpty(body.CritiqueMD, body.CritiqueMDSnake, body.Critique, title)
	if title == "" {
		title = critique
	}
	if title == "" {
		writeError(w, http.StatusBadRequest, "title or critique is required")
		return
	}

	artVer := body.ArtifactVersion
	if artVer <= 0 {
		artVer = body.ArtifactVerSnake
	}
	if artVer <= 0 {
		if art, err := s.store.GetLatestArtifact(r.Context(), roomID, artKey); err == nil {
			artVer = art.Version
		} else {
			artVer = 1
		}
	}

	rawEvKeys := body.EvidenceKeys
	if len(rawEvKeys) == 0 {
		rawEvKeys = body.EvidenceKeysSnake
	}
	if len(rawEvKeys) == 0 {
		rawEvKeys = body.Evidence
	}
	evKeys := normalizeEvKeysSlice(rawEvKeys, title+" "+critique)
	validEv := s.roomValidEvKeys(r.Context(), roomID)
	validCites, missingCites := validateKeyList(evKeys, validEv)

	raisedByRole := firstNonEmpty(body.RaisedByRole, body.RaisedByRoleSnake, se.RoleID, "reviewer")
	raisedByModel := firstNonEmpty(ea.ModelName, ea.ExecutorType, ea.ProfileID)
	targetRole := firstNonEmpty(body.TargetRole, body.TargetRoleSnake)
	if targetRole == "" {
		targetRole = inferTargetRoleForArtifact(s, r, roomID, artKey)
	}
	targetModel := firstNonEmpty(body.TargetModel, body.TargetModelSnake)

	f := domain.DebateFinding{
		RoomID:          roomID,
		RunID:           ea.RunID,
		ArtifactKey:     artKey,
		ArtifactVersion: artVer,
		RaisedByRole:    raisedByRole,
		RaisedByModel:   raisedByModel,
		TargetRole:      targetRole,
		TargetModel:     targetModel,
		Severity:        sev,
		Title:           title,
		CritiqueMD:      critique,
		EvidenceKeys:    evKeys,
		OptionALabel:    firstNonEmpty(body.OptionALabel, body.OptionALabelSnake, body.OptionA, body.OptionASnake),
		OptionBLabel:    firstNonEmpty(body.OptionBLabel, body.OptionBLabelSnake, body.OptionB, body.OptionBSnake),
		Status:          domain.FindingOpen,
	}
	if err := s.store.AddFinding(r.Context(), &f); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.hub.Publish(domain.SSEEvent{
		Type:   "debate.updated",
		RoomID: roomID,
		Payload: map[string]any{
			"runId":     ea.RunID,
			"stageId":   se.StageID,
			"findingId": f.ID,
		},
	})

	writeJSON(w, http.StatusCreated, map[string]any{
		"finding":          f,
		"validCitations":   validCites,
		"missingCitations": missingCites,
	})
}

func (s *Server) handleStepArtifact(w http.ResponseWriter, r *http.Request) {
	roomID, ea, se, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}

	var body struct {
		Key             string `json:"key"`
		ArtifactKey     string `json:"artifactKey"`
		ArtifactKeySnk  string `json:"artifact_key"`
		Title           string `json:"title"`
		Format          string `json:"format"`
		ContentMD       string `json:"contentMd"`
		ContentMDSnake  string `json:"content_md"`
		Content         string `json:"content"`
		BaseEvKey       string `json:"baseEvKey"`
		BaseEvKeySnake  string `json:"base_ev_key"`
		GitSHA          string `json:"gitSha"`
		GitSHASnake     string `json:"git_sha"`
		Note            string `json:"note"`
		ChangeNote      string `json:"changeNote"`
		ChangeNoteSnake string `json:"change_note"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	artKey := firstNonEmpty(body.Key, body.ArtifactKey, body.ArtifactKeySnk)
	content := firstNonEmpty(body.ContentMD, body.ContentMDSnake, body.Content)
	if artKey == "" || content == "" {
		writeError(w, http.StatusBadRequest, "artifact key and contentMd are required")
		return
	}

	validEv := s.roomValidEvKeys(r.Context(), roomID)
	validCites, missingCites := debate.ExtractAndValidateCitations(content, validEv)
	actorID := s.resolveStepActorID(r.Context(), se, "")

	art := domain.Artifact{
		RoomID:          roomID,
		RunID:           ea.RunID,
		ArtifactKey:     artKey,
		Title:           firstNonEmpty(body.Title, artKey),
		Format:          firstNonEmpty(body.Format, "markdown"),
		ContentMD:       content,
		BaseEvKey:       firstNonEmpty(body.BaseEvKey, body.BaseEvKeySnake),
		GitSHA:          firstNonEmpty(body.GitSHA, body.GitSHASnake),
		ProducedByActor: actorID,
		ChangeNote:      firstNonEmpty(body.ChangeNote, body.ChangeNoteSnake, body.Note),
	}
	if err := s.store.SaveArtifactNextVersion(r.Context(), &art); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.hub.Publish(domain.SSEEvent{Type: "artifact.created", RoomID: roomID, Payload: art})

	writeJSON(w, http.StatusCreated, map[string]any{
		"artifact":         art,
		"validCitations":   validCites,
		"missingCitations": missingCites,
	})
}

func (s *Server) handleStepResolve(w http.ResponseWriter, r *http.Request) {
	roomID, ea, _, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}

	var body struct {
		ID                 string `json:"id"`
		FindingID          string `json:"findingId"`
		FindingIDSnake     string `json:"finding_id"`
		Status             string `json:"status"`
		ResolvedInVer      *int   `json:"resolvedInVer"`
		ResolvedInVerSnake *int   `json:"resolved_in_ver"`
		InVersion          *int   `json:"inVersion"`
		InVersionSnake     *int   `json:"in_version"`
		Note               string `json:"note"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	findingID := firstNonEmpty(body.ID, body.FindingID, body.FindingIDSnake)
	status := strings.ToUpper(strings.TrimSpace(body.Status))
	if findingID == "" || status == "" {
		writeError(w, http.StatusBadRequest, "finding id and status are required")
		return
	}
	switch status {
	case domain.FindingOpen, domain.FindingFixed, domain.FindingRejectedWithReason, domain.FindingNeedsHITL, domain.FindingResolvedByHITL:
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid finding status %q", body.Status))
		return
	}

	findings, err := s.store.ListFindings(r.Context(), roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	exists := false
	for _, f := range findings {
		if f.ID == findingID {
			exists = true
			break
		}
	}
	if !exists {
		writeError(w, http.StatusNotFound, fmt.Sprintf("finding %q not found in room %s", findingID, roomID))
		return
	}

	resVer := body.ResolvedInVer
	if resVer == nil {
		resVer = body.ResolvedInVerSnake
	}
	if resVer == nil {
		resVer = body.InVersion
	}
	if resVer == nil {
		resVer = body.InVersionSnake
	}

	if err := s.store.ResolveFinding(r.Context(), findingID, status, resVer, strings.TrimSpace(body.Note)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var updated domain.DebateFinding
	if list, lerr := s.store.ListFindings(r.Context(), roomID); lerr == nil {
		for _, f := range list {
			if f.ID == findingID {
				updated = f
				break
			}
		}
	}

	s.hub.Publish(domain.SSEEvent{
		Type:   "debate.updated",
		RoomID: roomID,
		Payload: map[string]any{
			"runId":     ea.RunID,
			"findingId": findingID,
			"status":    status,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{"finding": updated})
}

func (s *Server) handleStepEvidence(w http.ResponseWriter, r *http.Request) {
	roomID, _, _, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListEvidence(r.Context(), roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"evidence": items})
}

func (s *Server) handleStepDelegate(w http.ResponseWriter, r *http.Request) {
	_, _, se, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}
	if se.StageKind != "supervisor" {
		writeError(w, http.StatusForbidden, fmt.Sprintf("delegate requires stageKind=supervisor (got %q)", se.StageKind))
		return
	}
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "runtime engine is unavailable")
		return
	}

	var req runtime.SupervisorDelegateRequest
	if err := decodeJSONBody(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	res, err := s.engine.ExecuteSupervisorDelegate(r.Context(), se, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStepRunGate(w http.ResponseWriter, r *http.Request) {
	_, _, se, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}
	if se.StageKind != "supervisor" {
		writeError(w, http.StatusForbidden, fmt.Sprintf("run-gate requires stageKind=supervisor (got %q)", se.StageKind))
		return
	}
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "runtime engine is unavailable")
		return
	}

	var req runtime.SupervisorGateRequest
	if err := decodeJSONBody(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	res, err := s.engine.ExecuteSupervisorGate(r.Context(), se, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStepSynthesize(w http.ResponseWriter, r *http.Request) {
	_, _, se, ok := s.verifyStepAuth(w, r)
	if !ok {
		return
	}
	if se.StageKind != "supervisor" {
		writeError(w, http.StatusForbidden, fmt.Sprintf("synthesize requires stageKind=supervisor (got %q)", se.StageKind))
		return
	}
	if s.engine == nil {
		writeError(w, http.StatusServiceUnavailable, "runtime engine is unavailable")
		return
	}

	var req runtime.SupervisorSynthesizeRequest
	if err := decodeJSONBody(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	res, err := s.engine.ExecuteSupervisorSynthesize(r.Context(), se, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func normalizeMentionsSlice(explicit []string, text string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" {
			return
		}
		if !strings.HasPrefix(m, "@") {
			m = "@" + m
		}
		low := strings.ToLower(m)
		if !seen[low] {
			seen[low] = true
			out = append(out, m)
		}
	}
	for _, m := range explicit {
		for _, part := range strings.Split(m, ",") {
			add(part)
		}
	}
	for _, m := range stepMentionRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 2 {
			add("@" + m[1])
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func normalizeEvKeysSlice(explicit []string, text string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(k string) {
		k = strings.TrimSpace(k)
		k = strings.TrimPrefix(k, "[")
		k = strings.TrimSuffix(k, "]")
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	for _, k := range explicit {
		for _, part := range strings.Split(k, ",") {
			add(part)
		}
	}
	for _, k := range debate.ExtractCitations(text) {
		add(k)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func validateKeyList(keys []string, validKeys map[string]bool) (valid, missing []string) {
	valid = make([]string, 0, len(keys))
	missing = make([]string, 0)
	for _, k := range keys {
		if validKeys != nil && validKeys[k] {
			valid = append(valid, k)
		} else {
			missing = append(missing, k)
		}
	}
	return valid, missing
}

func inferTargetRoleForArtifact(s *Server, r *http.Request, roomID, artKey string) string {
	room, err := s.store.GetRoom(r.Context(), roomID)
	if err == nil {
		if pb, ok := s.getPlaybook(room.PlaybookID); ok {
			for roleID, role := range pb.Roles {
				for _, ak := range role.CanWriteArtifacts {
					if ak == artKey {
						return roleID
					}
				}
			}
		}
	}
	return "author"
}
