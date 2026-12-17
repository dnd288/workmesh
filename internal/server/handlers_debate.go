package server

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"workmesh/internal/adapter"
	"workmesh/internal/debate"
	"workmesh/internal/domain"
	"workmesh/internal/export"
	"workmesh/internal/runtime"
)

// DiffRowResponse matches web/src/types.ts DiffRow where empty line numbers are null.
type DiffRowResponse struct {
	Type      string `json:"type"`
	LeftLine  *int   `json:"leftLine"`
	RightLine *int   `json:"rightLine"`
	LeftText  string `json:"leftText"`
	RightText string `json:"rightText"`
}

// DiffResponse matches web/src/types.ts DiffResponse.
type DiffResponse struct {
	OldLabel     string            `json:"oldLabel"`
	NewLabel     string            `json:"newLabel"`
	OldText      string            `json:"oldText"`
	NewText      string            `json:"newText"`
	UnifiedPatch string            `json:"unifiedPatch"`
	AddedLines   int               `json:"addedLines"`
	RemovedLines int               `json:"removedLines"`
	Rows         []DiffRowResponse `json:"rows"`
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	room, err := s.store.GetRoom(r.Context(), roomID)
	if err != nil {
		writeStoreErr(w, err, "room")
		return
	}

	q := r.URL.Query()
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))
	if mode == "" {
		mode = "version"
	}
	artifactKey := strings.TrimSpace(q.Get("artifactKey"))

	switch mode {
	case "version":
		arts, err := s.store.ListArtifacts(r.Context(), roomID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if artifactKey == "" && len(arts) > 0 {
			artifactKey = arts[0].ArtifactKey
		}
		if artifactKey == "" {
			writeError(w, http.StatusNotFound, "no artifacts found in room")
			return
		}
		var versions []domain.Artifact
		for _, a := range arts {
			if a.ArtifactKey == artifactKey {
				versions = append(versions, a)
			}
		}
		if len(versions) == 0 {
			writeError(w, http.StatusNotFound, fmt.Sprintf("artifact %q not found", artifactKey))
			return
		}

		toVer := versions[len(versions)-1].Version
		if rawTo := strings.TrimSpace(q.Get("toVer")); rawTo != "" {
			v, perr := strconv.Atoi(rawTo)
			if perr != nil || v <= 0 {
				writeError(w, http.StatusBadRequest, "invalid toVer")
				return
			}
			toVer = v
		}

		newArt, err := s.store.GetArtifactVersion(r.Context(), roomID, artifactKey, toVer)
		if err != nil {
			writeStoreErr(w, err, "artifact version")
			return
		}

		fromVer := -1
		if rawFrom := strings.TrimSpace(q.Get("fromVer")); rawFrom != "" {
			v, perr := strconv.Atoi(rawFrom)
			if perr != nil || v < 0 {
				writeError(w, http.StatusBadRequest, "invalid fromVer")
				return
			}
			fromVer = v
		} else if len(versions) >= 2 {
			fromVer = versions[len(versions)-2].Version
			for i := len(versions) - 1; i >= 0; i-- {
				if versions[i].Version < toVer {
					fromVer = versions[i].Version
					break
				}
			}
		} else {
			fromVer = versions[0].Version
		}

		var oldText, oldLabel string
		if fromVer == 0 {
			oldText = ""
			oldLabel = fmt.Sprintf("%s (empty)", artifactKey)
		} else {
			oldArt, err := s.store.GetArtifactVersion(r.Context(), roomID, artifactKey, fromVer)
			if err != nil {
				writeStoreErr(w, err, "from artifact version")
				return
			}
			oldText = oldArt.ContentMD
			oldLabel = fmt.Sprintf("%s v%d", artifactKey, oldArt.Version)
		}
		newLabel := fmt.Sprintf("%s v%d", artifactKey, newArt.Version)
		diffRes := debate.ComputeDiff(oldText, newArt.ContentMD, oldLabel, newLabel)
		writeJSON(w, http.StatusOK, toDiffResponse(oldText, newArt.ContentMD, diffRes))

	case "evidence":
		arts, err := s.store.ListArtifacts(r.Context(), roomID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if artifactKey == "" && len(arts) > 0 {
			artifactKey = arts[0].ArtifactKey
		}
		if artifactKey == "" {
			writeError(w, http.StatusNotFound, "no artifacts found in room")
			return
		}

		var targetArt domain.Artifact
		if rawTo := strings.TrimSpace(q.Get("toVer")); rawTo != "" {
			v, perr := strconv.Atoi(rawTo)
			if perr != nil || v <= 0 {
				writeError(w, http.StatusBadRequest, "invalid toVer")
				return
			}
			targetArt, err = s.store.GetArtifactVersion(r.Context(), roomID, artifactKey, v)
		} else {
			targetArt, err = s.store.GetLatestArtifact(r.Context(), roomID, artifactKey)
		}
		if err != nil {
			writeStoreErr(w, err, "artifact")
			return
		}

		evList, err := s.store.ListEvidence(r.Context(), roomID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		baseEv, found := selectBaselineEvidence(targetArt, evList)
		oldText := ""
		oldLabel := "Raw Evidence (none)"
		if found {
			oldText = baseEv.ContentText
			oldLabel = fmt.Sprintf("%s (%s)", baseEv.Title, baseEv.EvKey)
		} else if len(evList) > 0 {
			var parts []string
			for _, ev := range evList {
				parts = append(parts, fmt.Sprintf("## %s (%s)\n%s", ev.Title, ev.EvKey, ev.ContentText))
			}
			oldText = strings.Join(parts, "\n\n")
			oldLabel = fmt.Sprintf("Evidence Pack (%d items)", len(evList))
		}
		newLabel := fmt.Sprintf("%s v%d", targetArt.ArtifactKey, targetArt.Version)
		diffRes := debate.ComputeDiff(oldText, targetArt.ContentMD, oldLabel, newLabel)
		writeJSON(w, http.StatusOK, toDiffResponse(oldText, targetArt.ContentMD, diffRes))

	case "git":
		if strings.TrimSpace(room.WorktreePath) == "" && strings.TrimSpace(room.RepoPath) == "" {
			writeError(w, http.StatusBadRequest, "room has no repoPath or worktreePath for git diff")
			return
		}
		patch, err := s.localRepo.DiffWorktree(r.Context(), room.RepoPath, room.WorktreePath, room.BaseBranch, room.BranchName, room.IsolatedGitMeta)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		oldLabel := firstNonEmpty(room.BaseBranch, "main")
		newLabel := firstNonEmpty(room.BranchName, "HEAD")
		writeJSON(w, http.StatusOK, parseUnifiedDiffToResponse(patch, oldLabel, newLabel))

	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported diff mode %q (expected version|evidence|git)", mode))
	}
}

func selectBaselineEvidence(art domain.Artifact, evList []domain.EvidenceItem) (domain.EvidenceItem, bool) {
	byKey := make(map[string]domain.EvidenceItem, len(evList))
	for _, ev := range evList {
		byKey[ev.EvKey] = ev
	}
	if art.BaseEvKey != "" {
		if ev, ok := byKey[art.BaseEvKey]; ok {
			return ev, true
		}
	}
	isCV := strings.Contains(strings.ToLower(art.ArtifactKey), "cv")
	cited := debate.ExtractCitations(art.ContentMD)
	if isCV {
		for _, k := range cited {
			if strings.HasPrefix(k, "ev:cv_") {
				if ev, ok := byKey[k]; ok {
					return ev, true
				}
			}
		}
		for _, ev := range evList {
			if strings.HasPrefix(ev.EvKey, "ev:cv_") {
				return ev, true
			}
		}
	}
	for _, k := range cited {
		if ev, ok := byKey[k]; ok {
			return ev, true
		}
	}
	if len(evList) == 1 {
		return evList[0], true
	}
	return domain.EvidenceItem{}, false
}

func toDiffResponse(oldText, newText string, res debate.DiffResult) DiffResponse {
	rows := make([]DiffRowResponse, 0, len(res.Rows))
	for _, row := range res.Rows {
		var leftPtr, rightPtr *int
		if row.LeftLine > 0 {
			v := row.LeftLine
			leftPtr = &v
		}
		if row.RightLine > 0 {
			v := row.RightLine
			rightPtr = &v
		}
		rows = append(rows, DiffRowResponse{
			Type:      row.Type,
			LeftLine:  leftPtr,
			RightLine: rightPtr,
			LeftText:  row.LeftText,
			RightText: row.RightText,
		})
	}
	return DiffResponse{
		OldLabel:     res.OldLabel,
		NewLabel:     res.NewLabel,
		OldText:      oldText,
		NewText:      newText,
		UnifiedPatch: res.UnifiedPatch,
		AddedLines:   res.AddedCount,
		RemovedLines: res.RemovedCount,
		Rows:         rows,
	}
}

var hunkHeaderRe = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

func parseUnifiedDiffToResponse(patch, oldLabel, newLabel string) DiffResponse {
	if strings.TrimSpace(patch) == "" {
		return DiffResponse{
			OldLabel:     oldLabel,
			NewLabel:     newLabel,
			OldText:      "",
			NewText:      "",
			UnifiedPatch: "",
			Rows:         []DiffRowResponse{},
		}
	}
	lines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	rows := make([]DiffRowResponse, 0, len(lines))
	var oldBuf, newBuf []string
	var added, removed int
	leftNum, rightNum := 0, 0
	inHunk := false

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git") || strings.HasPrefix(line, "index ") ||
			strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") ||
			strings.HasPrefix(line, "# ") {
			inHunk = false
			continue
		}
		if m := hunkHeaderRe.FindStringSubmatch(line); len(m) == 3 {
			leftNum, _ = strconv.Atoi(m[1])
			rightNum, _ = strconv.Atoi(m[2])
			inHunk = true
			continue
		}
		if !inHunk {
			if strings.HasPrefix(line, "+ ") {
				r := rightNum
				if r == 0 {
					r = len(newBuf) + 1
				}
				txt := strings.TrimPrefix(line, "+ ")
				rows = append(rows, DiffRowResponse{
					Type:      "insert",
					LeftLine:  nil,
					RightLine: &r,
					RightText: txt,
				})
				newBuf = append(newBuf, txt)
				added++
				rightNum = r + 1
			}
			continue
		}

		switch {
		case strings.HasPrefix(line, "+"):
			r := rightNum
			txt := strings.TrimPrefix(line, "+")
			rows = append(rows, DiffRowResponse{
				Type:      "insert",
				LeftLine:  nil,
				RightLine: &r,
				RightText: txt,
			})
			newBuf = append(newBuf, txt)
			added++
			rightNum++
		case strings.HasPrefix(line, "-"):
			l := leftNum
			txt := strings.TrimPrefix(line, "-")
			rows = append(rows, DiffRowResponse{
				Type:      "delete",
				LeftLine:  &l,
				RightLine: nil,
				LeftText:  txt,
			})
			oldBuf = append(oldBuf, txt)
			removed++
			leftNum++
		case strings.HasPrefix(line, " "):
			l := leftNum
			r := rightNum
			txt := strings.TrimPrefix(line, " ")
			rows = append(rows, DiffRowResponse{
				Type:      "equal",
				LeftLine:  &l,
				RightLine: &r,
				LeftText:  txt,
				RightText: txt,
			})
			oldBuf = append(oldBuf, txt)
			newBuf = append(newBuf, txt)
			leftNum++
			rightNum++
		}
	}

	return DiffResponse{
		OldLabel:     oldLabel,
		NewLabel:     newLabel,
		OldText:      strings.Join(oldBuf, "\n"),
		NewText:      strings.Join(newBuf, "\n"),
		UnifiedPatch: patch,
		AddedLines:   added,
		RemovedLines: removed,
		Rows:         rows,
	}
}

func (s *Server) handleExportArtifact(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	key := r.PathValue("key")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}

	var art domain.Artifact
	var err error
	if rawVer := strings.TrimSpace(r.URL.Query().Get("version")); rawVer != "" {
		v, perr := strconv.Atoi(rawVer)
		if perr != nil || v <= 0 {
			writeError(w, http.StatusBadRequest, "invalid version parameter")
			return
		}
		art, err = s.store.GetArtifactVersion(r.Context(), roomID, key, v)
	} else {
		art, err = s.store.GetLatestArtifact(r.Context(), roomID, key)
	}
	if err != nil {
		writeStoreErr(w, err, "artifact")
		return
	}

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "md"
	}
	safeName := slugify(art.ArtifactKey, "artifact")
	filename := fmt.Sprintf("%s-v%d.%s", safeName, art.Version, format)

	switch format {
	case "md", "markdown":
		if format == "markdown" {
			filename = fmt.Sprintf("%s-v%d.md", safeName, art.Version)
		}
		data := export.ExportMarkdown(art.Title, art.ContentMD)
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	case "docx":
		data, err := export.ExportDOCX(art.Title, art.ContentMD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	case "pdf":
		data, err := s.exporter.ExportPDF(r.Context(), art.Title, art.ContentMD)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)

	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported export format %q (expected docx|pdf|md)", format))
	}
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	room, err := s.store.GetRoom(r.Context(), roomID)
	if err != nil {
		writeStoreErr(w, err, "room")
		return
	}

	var body struct {
		Text      string `json:"text"`
		SummaryMD string `json:"summaryMd"`
		Summary   string `json:"summary"`
		Message   string `json:"message"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	text := firstNonEmpty(body.Text, body.SummaryMD, body.Summary, body.Message)
	if text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}

	humanActor, err := s.store.GetActorBySlug(r.Context(), "you")
	if err != nil || humanActor.ID == "" {
		humanActor = domain.Actor{
			ID:          "act_human_owner",
			Kind:        domain.ActorHuman,
			Slug:        "you",
			DisplayName: "Owner (@you)",
		}
		_ = s.store.UpsertActor(r.Context(), humanActor)
	}

	var mentionedRoles []string
	if pb, ok := s.getPlaybook(room.PlaybookID); ok {
		mentionedRoles = runtime.ParseMentions(pb, text)
	}
	pmMentioned := runtime.HasPMMention(text)

	steered := false
	if !pmMentioned && s.engine != nil {
		steered = s.engine.EnqueueSupervisorSteer(roomID, text)
	}

	msgKind := domain.MsgKindHuman
	badge := "HITL"
	if steered {
		msgKind = domain.MsgKindSteer
		badge = "STEER"
	}

	msg := domain.RoomMessage{
		RoomID:      roomID,
		MessageKind: msgKind,
		ActorID:     humanActor.ID,
		ActorSlug:   humanActor.Slug,
		ActorName:   humanActor.DisplayName,
		ActorKind:   humanActor.Kind,
		AuthorBadge: badge,
		SummaryMD:   text,
		Mentions:    mentionedRoles,
		CreatedVia:  "human",
	}
	if err := s.store.AddMessage(r.Context(), &msg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.hub.Publish(domain.SSEEvent{Type: "message.created", RoomID: roomID, Payload: msg})

	resp := map[string]any{"message": msg}
	if steered {
		resp["steered"] = true
		writeJSON(w, http.StatusCreated, resp)
		return
	}
	if pmMentioned && s.engine != nil {
		scSnap, pmMsg, pmErr := s.engine.HandlePMChat(r.Context(), roomID, text, "human_chat")
		if scSnap != nil {
			resp["sharedContext"] = scSnap
		}
		if pmMsg != nil {
			resp["pmReply"] = pmMsg
		}
		if pmErr != nil {
			resp["pmError"] = pmErr.Error()
		}
	}
	if len(mentionedRoles) > 0 && s.mentionPlanner != nil {
		run, rerr := s.mentionPlanner.RunMentionRevision(r.Context(), roomID, text)
		if rerr != nil && !errors.Is(rerr, runtime.ErrNoRolesMentioned) {
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"error":   rerr.Error(),
				"message": msg,
			})
			return
		}
		if rerr == nil {
			resp["run"] = run
		}
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleGetSharedContext(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	latest, err := s.store.GetLatestSharedContext(r.Context(), roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	history, err := s.store.ListSharedContextHistory(r.Context(), roomID, 25)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sharedContext": latest,
		"history":       history,
	})
}

func (s *Server) handleUpdateSharedContext(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	room, err := s.store.GetRoom(r.Context(), roomID)
	if err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	var req struct {
		UpdatedBy       string                    `json:"updatedBy"`
		Summary         string                    `json:"summary"`
		Data            *domain.SharedContextData `json:"data"`
		GoalConventions *string                   `json:"goalConventions"`
		AgreedDecisions []string                  `json:"agreedDecisions"`
		AddDecision     string                    `json:"addDecision"`
		KeyFindings     []string                  `json:"keyFindings"`
		AddFinding      string                    `json:"addFinding"`
		NotesFromUsers  []string                  `json:"notesFromUsers"`
		AddNote         string                    `json:"addNote"`
		NextHandoff     *string                   `json:"nextHandoff"`
	}
	if err := decodeJSONBody(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var data domain.SharedContextData
	if req.Data != nil {
		data = *req.Data
	} else if latest, err := s.store.GetLatestSharedContext(r.Context(), roomID); err == nil && latest != nil {
		data = latest.Data
	} else {
		data.GoalConventions = room.Title
	}
	if req.GoalConventions != nil {
		data.GoalConventions = strings.TrimSpace(*req.GoalConventions)
	}
	if req.AgreedDecisions != nil {
		data.AgreedDecisions = req.AgreedDecisions
	}
	if strings.TrimSpace(req.AddDecision) != "" {
		data.AgreedDecisions = append(data.AgreedDecisions, strings.TrimSpace(req.AddDecision))
	}
	if req.KeyFindings != nil {
		data.KeyFindings = req.KeyFindings
	}
	if strings.TrimSpace(req.AddFinding) != "" {
		data.KeyFindings = append(data.KeyFindings, strings.TrimSpace(req.AddFinding))
	}
	if req.NotesFromUsers != nil {
		data.NotesFromUsers = req.NotesFromUsers
	}
	if strings.TrimSpace(req.AddNote) != "" {
		data.NotesFromUsers = append(data.NotesFromUsers, strings.TrimSpace(req.AddNote))
	}
	if req.NextHandoff != nil {
		data.NextHandoff = strings.TrimSpace(*req.NextHandoff)
	}

	updatedBy := strings.TrimSpace(req.UpdatedBy)
	if updatedBy == "" {
		updatedBy = "user"
	}
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		summary = "Shared Context updated manually"
	}

	var snap domain.SharedContextSnapshot
	if s.engine != nil {
		snap, err = s.engine.UpdateSharedContext(r.Context(), roomID, updatedBy, summary, data)
	} else {
		snap = domain.SharedContextSnapshot{
			RoomID:       roomID,
			UpdatedBy:    updatedBy,
			TriggerStage: "manual_update",
			Summary:      summary,
			Data:         data,
			RenderedMD:   runtime.RenderSharedContextMD(data, 16*1024),
			NeutralMD:    runtime.RenderNeutralReviewerContextMD(data, 16*1024),
		}
		err = s.store.SaveSharedContextNextVersion(r.Context(), &snap)
		if err == nil {
			s.hub.Publish(domain.SSEEvent{Type: "context.updated", RoomID: roomID, Payload: snap})
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sharedContext": snap})
}

func (s *Server) handlePostDecision(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}

	var body struct {
		DecisionKind      string `json:"decisionKind"`
		DecisionKindSnake string `json:"decision_kind"`
		FindingID         string `json:"findingId"`
		FindingIDSnake    string `json:"finding_id"`
		ChosenOption      string `json:"chosenOption"`
		ChosenOptionSnake string `json:"chosen_option"`
		HumanVerdict      string `json:"humanVerdict"`
		HumanVerdictSnake string `json:"human_verdict"`
		Note              string `json:"note"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	findingID := firstNonEmpty(body.FindingID, body.FindingIDSnake)
	chosenOpt := strings.ToUpper(strings.TrimSpace(firstNonEmpty(body.ChosenOption, body.ChosenOptionSnake)))
	switch chosenOpt {
	case "OPTION A", "OPTION_A":
		chosenOpt = "A"
	case "OPTION B", "OPTION_B":
		chosenOpt = "B"
	}
	verdict := strings.ToUpper(firstNonEmpty(body.HumanVerdict, body.HumanVerdictSnake))
	kind := strings.ToUpper(firstNonEmpty(body.DecisionKind, body.DecisionKindSnake))
	if kind == "" {
		if chosenOpt != "" {
			kind = "JUDGMENT_PICK"
		} else {
			kind = "FINDING_VERDICT"
		}
	}

	if verdict != "" && verdict != domain.VerdictAccepted && verdict != domain.VerdictDismissed && verdict != domain.VerdictOverridden {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid humanVerdict %q", verdict))
		return
	}
	if chosenOpt != "" && chosenOpt != "A" && chosenOpt != "B" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid chosenOption %q (expected A or B)", chosenOpt))
		return
	}

	if findingID != "" {
		findings, err := s.store.ListFindings(r.Context(), roomID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		found := false
		for _, f := range findings {
			if f.ID == findingID {
				found = true
				break
			}
		}
		if !found {
			writeError(w, http.StatusNotFound, fmt.Sprintf("finding %q not found in room %s", findingID, roomID))
			return
		}
	}

	dec := domain.HitlDecision{
		RoomID:       roomID,
		DecisionKind: kind,
		FindingID:    findingID,
		ChosenOption: chosenOpt,
		Note:         strings.TrimSpace(body.Note),
	}
	if err := s.store.AddHitlDecision(r.Context(), &dec); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if findingID != "" {
		if err := s.store.SetFindingHumanVerdict(r.Context(), findingID, verdict, chosenOpt, strings.TrimSpace(body.Note)); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.syncSharedContextOnDecision(r.Context(), roomID, findingID, verdict, chosenOpt, strings.TrimSpace(body.Note))
	}

	s.hub.Publish(domain.SSEEvent{
		Type:   "debate.updated",
		RoomID: roomID,
		Payload: map[string]any{
			"findingId":    findingID,
			"chosenOption": chosenOpt,
			"humanVerdict": verdict,
		},
	})

	findings, err := s.store.ListFindings(r.Context(), roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"decision": dec,
		"findings": findings,
	})
}

func (s *Server) syncSharedContextOnDecision(ctx context.Context, roomID, findingID, verdict, chosenOpt, note string) {
	if s.store == nil {
		return
	}
	latest, err := s.store.GetLatestSharedContext(ctx, roomID)
	if err != nil || latest == nil {
		return
	}
	allFindings, err := s.store.ListFindings(ctx, roomID)
	if err != nil {
		return
	}

	var resolvedTitle string
	var openLines []string
	for _, f := range allFindings {
		if f.ID == findingID {
			resolvedTitle = f.Title
		}
		if (f.Status == domain.FindingOpen || f.Status == domain.FindingNeedsHITL) && strings.TrimSpace(f.HumanVerdict) == "" {
			if len(openLines) < 5 {
				openLines = append(openLines, fmt.Sprintf("[%s] %s", f.Severity, f.Title))
			}
		}
	}

	data := latest.Data
	var kept []string
	for _, existing := range data.KeyFindings {
		if runtime.HasFindingSeverityPrefix(existing) {
			continue
		}
		kept = append(kept, existing)
	}
	data.KeyFindings = append(kept, openLines...)

	label := firstNonEmpty(chosenOpt, verdict, "RESOLVED")
	if chosenOpt != "" {
		label = "Option " + chosenOpt
	}
	decLine := fmt.Sprintf("[HITL] %s: %s", firstNonEmpty(resolvedTitle, findingID), label)
	if note != "" {
		decLine += " (" + note + ")"
	}
	seen := false
	for _, existing := range data.AgreedDecisions {
		if strings.TrimSpace(existing) == decLine {
			seen = true
			break
		}
	}
	if !seen {
		data.AgreedDecisions = append(data.AgreedDecisions, decLine)
	}

	summary := "Synced HITL decision into Shared Context"
	if s.engine != nil {
		_, _ = s.engine.UpdateSharedContext(ctx, roomID, "pm:hitl-decision", summary, data)
		return
	}
	snap := domain.SharedContextSnapshot{
		RoomID:       roomID,
		UpdatedBy:    "pm:hitl-decision",
		TriggerStage: "hitl_decision",
		Summary:      summary,
		Data:         data,
		RenderedMD:   runtime.RenderSharedContextMD(data, 16*1024),
		NeutralMD:    runtime.RenderNeutralReviewerContextMD(data, 16*1024),
	}
	if err := s.store.SaveSharedContextNextVersion(ctx, &snap); err == nil {
		s.hub.Publish(domain.SSEEvent{Type: "context.updated", RoomID: roomID, Payload: snap})
	}
}

func (s *Server) handleApproveRoom(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	var body struct {
		Actions []string `json:"actions"`
		Note    string   `json:"note"`
	}
	if err := decodeJSONBody(r, &body, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	room, dec, results, code, err := s.executeApprovalAndSync(r.Context(), roomID, body.Actions, body.Note)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room":        room,
		"decision":    dec,
		"syncResults": results,
	})
}

func (s *Server) executeApprovalAndSync(
	ctx context.Context,
	roomID string,
	actions []string,
	note string,
) (domain.Room, domain.HitlDecision, []adapter.ActionResult, int, error) {
	room, err := s.store.GetRoom(ctx, roomID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Room{}, domain.HitlDecision{}, nil, http.StatusNotFound, fmt.Errorf("room not found")
		}
		return domain.Room{}, domain.HitlDecision{}, nil, http.StatusInternalServerError, err
	}

	// 1. Record APPROVE_SYNC decision FIRST so ActionAdapters pass VerifyApproval.
	dec := domain.HitlDecision{
		RoomID:       roomID,
		DecisionKind: "APPROVE_SYNC",
		Note:         strings.TrimSpace(note),
	}
	if err := s.store.AddHitlDecision(ctx, &dec); err != nil {
		return domain.Room{}, dec, nil, http.StatusInternalServerError, err
	}

	// 2. Update room status to APPROVED and complete any WAITING_HITL run.
	if err := s.store.UpdateRoomStatus(ctx, roomID, domain.RoomApproved); err != nil {
		return domain.Room{}, dec, nil, http.StatusInternalServerError, err
	}
	room.Status = domain.RoomApproved
	if runs, rerr := s.store.ListRuns(ctx, roomID); rerr == nil && len(runs) > 0 {
		last := runs[len(runs)-1]
		if last.Status == domain.RunWaitingHITL {
			_ = s.store.UpdateRunState(ctx, last.ID, domain.RunCompleted, last.CurrentStageID, last.ResumeCursor, true)
		}
	}

	// Build summary and attachment from room artifacts.
	artifacts, _ := s.store.ListArtifacts(ctx, roomID)
	var primaryArt *domain.Artifact
	if len(artifacts) > 0 {
		latest := artifacts[len(artifacts)-1]
		for i := range artifacts {
			if artifacts[i].CreatedAt >= latest.CreatedAt {
				latest = artifacts[i]
			}
		}
		primaryArt = &latest
	}

	summaryMD := strings.TrimSpace(note)
	var attachName string
	var attachBytes []byte
	if primaryArt != nil {
		if summaryMD == "" {
			summaryMD = primaryArt.ContentMD
		} else {
			summaryMD = summaryMD + "\n\n---\n\n" + primaryArt.ContentMD
		}
		attachName = primaryArt.ArtifactKey + ".md"
		attachBytes = []byte(primaryArt.ContentMD)
	}
	if summaryMD == "" {
		summaryMD = fmt.Sprintf("Approved Workmesh room %s (%s)", room.Title, room.ID)
	}

	// 3. Execute selected post-approval actions.
	results := make([]adapter.ActionResult, 0, len(actions))
	merged := false

	localAdp, ghAdp, crmAdp, _, meworkAdp, melloAdp := s.snapshotAdapters()
	for _, rawAct := range actions {
		act := strings.ToLower(strings.TrimSpace(rawAct))
		if act == "" {
			continue
		}

		switch act {
		case "local_merge":
			if s.engine != nil && strings.TrimSpace(room.WorktreePath) != "" {
				_, _ = s.engine.FinishWorktreeAttempt(ctx, room.WorktreePath, fmt.Sprintf("workmesh: approve room %s", room.ID))
			}
			res, aerr := localAdp.ExecuteAction(ctx, s.store, adapter.ActionRequest{
				Room:            room,
				ActionKind:      "local_merge",
				SummaryMD:       summaryMD,
				RequireHITLGate: true,
			})
			if aerr != nil && s.wsMgr != nil && strings.TrimSpace(room.RepoPath) != "" && strings.TrimSpace(room.BranchName) != "" {
				// Fallback to WorkspaceManager.MergeWorktree (supports bare repos).
				if verr := adapter.VerifyApproval(ctx, s.store, room.ID); verr == nil {
					if sha, merr := s.wsMgr.MergeWorktree(ctx, room.RepoPath, room.WorktreePath, room.BaseBranch, room.BranchName, room.IsolatedGitMeta); merr == nil {
						res = adapter.ActionResult{
							Adapter:    "local_repo",
							ActionKind: "local_merge",
							Success:    true,
							Summary:    fmt.Sprintf("Merged %s into %s (%s)", room.BranchName, firstNonEmpty(room.BaseBranch, "main"), sha),
							Details: map[string]any{
								"merged":      true,
								"mergeCommit": sha,
								"branchName":  room.BranchName,
								"baseBranch":  firstNonEmpty(room.BaseBranch, "main"),
							},
						}
						aerr = nil
					}
				}
			}
			results = append(results, res)
			if aerr == nil && res.Success {
				merged = true
			}

		case "github_comment", "github_close":
			res, _ := ghAdp.ExecuteAction(ctx, s.store, adapter.ActionRequest{
				Room:            room,
				ActionKind:      act,
				SummaryMD:       summaryMD,
				RequireHITLGate: true,
			})
			results = append(results, res)

		case "crm_write_back":
			res, _ := crmAdp.ExecuteAction(ctx, s.store, adapter.ActionRequest{
				Room:               room,
				ActionKind:         "crm_write_back",
				Title:              room.Title,
				SummaryMD:          summaryMD,
				AttachmentFilename: attachName,
				AttachmentData:     attachBytes,
				RequireHITLGate:    true,
			})
			results = append(results, res)

		case "mework_notify", "mezon_notify":
			if meworkAdp == nil || !meworkAdp.IsConfigured() {
				results = append(results, adapter.ActionResult{
					Adapter:    "mework",
					ActionKind: act,
					Success:    false,
					Summary:    "mework URL not configured (skipped)",
				})
				continue
			}
			res, _ := meworkAdp.ExecuteAction(ctx, s.store, adapter.ActionRequest{
				Room:            room,
				ActionKind:      "mezon_notify",
				SummaryMD:       summaryMD,
				RequireHITLGate: true,
			})
			res.ActionKind = act
			results = append(results, res)

		case "mello_sync":
			if melloAdp == nil || (melloAdp.MelloBin == "" && melloAdp.BaseURL == "") {
				results = append(results, adapter.ActionResult{
					Adapter:    "mello_sync",
					ActionKind: "mello_sync",
					Success:    false,
					Summary:    "mello-cli / MELLO_BASE_URL not configured (skipped)",
				})
				continue
			}
			res, _ := melloAdp.ExecuteAction(ctx, s.store, adapter.ActionRequest{
				Room:            room,
				ActionKind:      "mello_sync",
				Title:           room.Title,
				SummaryMD:       summaryMD,
				RequireHITLGate: true,
			})
			results = append(results, res)

		default:
			results = append(results, adapter.ActionResult{
				Adapter:    "unknown",
				ActionKind: act,
				Success:    false,
				Summary:    fmt.Sprintf("unsupported action %q", act),
			})
		}
	}

	if merged {
		_ = s.store.UpdateRoomStatus(ctx, roomID, domain.RoomMerged)
	}

	if len(results) > 0 {
		if syncBytes, merr := json.Marshal(results); merr == nil {
			dec.SyncResultJSON = string(syncBytes)
			_, _ = s.store.DB().ExecContext(ctx, `UPDATE hitl_decisions SET sync_result_json = ? WHERE id = ?`, dec.SyncResultJSON, dec.ID)
		}
	}

	freshRoom, err := s.store.GetRoom(ctx, roomID)
	if err != nil {
		freshRoom = room
	}

	if sysActor, aerr := s.store.GetActorBySlug(ctx, "workmesh"); aerr == nil {
		msgText := fmt.Sprintf("Room approved (`%s`)", freshRoom.Status)
		if len(results) > 0 {
			var lines []string
			for _, res := range results {
				mark := "OK"
				if !res.Success {
					mark = "SKIP/ERR"
				}
				lines = append(lines, fmt.Sprintf("- `%s` [%s]: %s", res.ActionKind, mark, res.Summary))
			}
			msgText += "\n" + strings.Join(lines, "\n")
		}
		msg := domain.RoomMessage{
			RoomID:      roomID,
			ActorID:     sysActor.ID,
			AuthorBadge: "approved",
			SummaryMD:   msgText,
			CreatedVia:  "runtime",
		}
		_ = s.store.AddMessage(ctx, &msg)
		s.hub.Publish(domain.SSEEvent{Type: "message.created", RoomID: roomID, Payload: msg})
	}

	s.hub.Publish(domain.SSEEvent{
		Type:   "run.completed",
		RoomID: roomID,
		Payload: map[string]any{
			"roomId": roomID,
			"status": freshRoom.Status,
		},
	})

	return freshRoom, dec, results, http.StatusOK, nil
}

func (s *Server) handleModelROI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	playbookID := strings.TrimSpace(q.Get("playbookId"))
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))

	rows, err := s.store.QueryModelROI(r.Context(), playbookID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="model-roi.csv"`)
		w.WriteHeader(http.StatusOK)

		cw := csv.NewWriter(w)
		_ = cw.Write([]string{
			"reviewer_model",
			"author_model",
			"total_findings",
			"accepted_critical_count",
			"friction_rejected_count",
			"friction_rate",
			"reviewer_cost_usd",
			"accepted_critical_per_usd",
		})
		for _, row := range rows {
			_ = cw.Write([]string{
				row.ReviewerModel,
				row.AuthorModel,
				strconv.Itoa(row.TotalFindings),
				strconv.Itoa(row.AcceptedCriticalCount),
				strconv.Itoa(row.FrictionRejectedCount),
				strconv.FormatFloat(row.FrictionRate, 'f', 3, 64),
				strconv.FormatFloat(row.ReviewerCostUSD, 'f', 4, 64),
				strconv.FormatFloat(row.AcceptedCriticalPerUSD, 'f', 2, 64),
			})
		}
		cw.Flush()
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}
