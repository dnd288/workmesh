package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"workmesh/internal/adapter"
	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
)

type crmDealDTO struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Kind           string  `json:"kind"`
	ClientName     string  `json:"clientName"`
	Stage          string  `json:"stage"`
	ValueUSD       float64 `json:"valueUsd"`
	Currency       string  `json:"currency"`
	MezonChannelID string  `json:"mezonChannelId"`
	Summary        string  `json:"summary"`
}

type batchItemIntake struct {
	ChangeID              string `json:"changeId"`
	ChangeIDSnake         string `json:"change_id"`
	Number                int    `json:"number"`
	Slug                  string `json:"slug"`
	Title                 string `json:"title"`
	Summary               string `json:"summary"`
	Domain                string `json:"domain"`
	NeedsResearch         bool   `json:"needsResearch"`
	NeedsResearchSnake    bool   `json:"needs_research"`
	NeedsHeavyExtract     bool   `json:"needsHeavyDataExtract"`
	NeedsHeavyExtractSnk  bool   `json:"needs_heavy_data_extract"`
	NeedsBalanceSim       bool   `json:"needsBalanceSim"`
	NeedsBalanceSimSnake  bool   `json:"needs_balance_sim"`
}

type createRoomIntake struct {
	PlaybookID           string                 `json:"playbookId"`
	PlaybookIDSnake      string                 `json:"playbook_id"`
	Title                string                 `json:"title"`
	SourceType           string                 `json:"sourceType"`
	SourceTypeSnake      string                 `json:"source_type"`
	ExternalRefType      string                 `json:"externalRefType"`
	ExternalRefTypeSnake string                 `json:"external_ref_type"`
	ExternalRefID        string                 `json:"externalRefId"`
	ExternalRefIDSnake   string                 `json:"external_ref_id"`
	DealID               string                 `json:"dealId"`
	DealIDSnake          string                 `json:"deal_id"`
	RepoPath             string                 `json:"repoPath"`
	RepoPathSnake        string                 `json:"repo_path"`
	BaseBranch           string                 `json:"baseBranch"`
	BaseBranchSnake      string                 `json:"base_branch"`
	MezonChannelID       string                 `json:"mezonChannelId"`
	MezonChannelIDSnake  string                 `json:"mezon_channel_id"`
	MeworkJobID          string                 `json:"meworkJobId"`
	MeworkJobIDSnake     string                 `json:"mework_job_id"`
	Prompt               string                 `json:"prompt"`
	Description          string                 `json:"description"`
	BriefEvKey           string                 `json:"briefEvKey"`
	BriefEvKeySnake      string                 `json:"brief_ev_key"`
	DocPaths             []string               `json:"docPaths"`
	DocPathsSnake        []string               `json:"doc_paths"`
	BatchItems           []batchItemIntake      `json:"batchItems"`
	BatchItemsSnake      []batchItemIntake      `json:"batch_items"`
	MezonMessages        []adapter.MezonMessage `json:"mezonMessages"`
	MezonMessagesSnake   []adapter.MezonMessage `json:"mezon_messages"`
	ContextMeta          map[string]any         `json:"contextMeta"`
	ContextMetaSnake     map[string]any         `json:"context_meta"`
	AutoStart            bool                   `json:"autoStart"`
	AutoStartSnake       bool                   `json:"auto_start"`
	StartImmediately     bool                   `json:"startImmediately"`
	StartImmediatelySnk  bool                   `json:"start_immediately"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dbWritable := false
	if s.store != nil && s.store.DB() != nil {
		if tx, err := s.store.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: false}); err == nil {
			if _, execErr := tx.ExecContext(r.Context(), `UPDATE actors SET display_name = display_name WHERE 1 = 0`); execErr == nil {
				dbWritable = true
			}
			_ = tx.Rollback()
		}
	}
	cfg := s.snapshotConfig()
	report := cfg.BuildHealthReport(dbWritable)
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleRuntimeProfiles(w http.ResponseWriter, _ *http.Request) {
	cfg := s.snapshotConfig()
	rp := cfg.RuntimeProfiles
	if rp.Evaluators == nil {
		rp.Evaluators = map[string]config.EvaluatorConfig{}
	}
	if rp.PermissionPresets == nil {
		rp.PermissionPresets = map[string]config.PermissionPreset{}
	}
	if rp.Profiles == nil {
		rp.Profiles = map[string]config.ProfileConfig{}
	}
	writeJSON(w, http.StatusOK, rp)
}

func (s *Server) handlePlaybooks(w http.ResponseWriter, _ *http.Request) {
	_, list := s.snapshotPlaybooks()
	if list == nil {
		list = []playbook.Playbook{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"playbooks": list})
}

func (s *Server) handleCrmDeals(w http.ResponseWriter, r *http.Request) {
	_, _, crmAdp, _, _, _ := s.snapshotAdapters()
	deals, err := crmAdp.ListDeals(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	out := make([]crmDealDTO, 0, len(deals))
	for _, d := range deals {
		kind := strings.TrimSpace(d.DealType)
		if kind == "" {
			kind = "project"
		}
		currency := strings.TrimSpace(d.Currency)
		if currency == "" {
			currency = "USD"
		}
		channelID := ""
		if d.Raw != nil {
			if v, ok := d.Raw["mezonChannelId"].(string); ok {
				channelID = strings.TrimSpace(v)
			} else if v, ok := d.Raw["mezon_channel_id"].(string); ok {
				channelID = strings.TrimSpace(v)
			}
		}
		if channelID == "" && crmAdp.MockMode {
			if bundle, berr := crmAdp.GetDealBundle(r.Context(), d.ID); berr == nil && len(bundle.MezonTargets) > 0 {
				channelID = bundle.MezonTargets[0].ChannelID
			}
		}
		out = append(out, crmDealDTO{
			ID:             d.ID,
			Title:          d.Title,
			Kind:           kind,
			ClientName:     d.ClientName,
			Stage:          d.Stage,
			ValueUSD:       d.BudgetUSD,
			Currency:       currency,
			MezonChannelID: channelID,
			Summary:        d.Description,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"deals": out})
}

func (s *Server) handleListRooms(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rooms, err := s.store.ListRooms(r.Context(), q.Get("status"), q.Get("playbookId"), q.Get("parentRoomId"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (s *Server) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	var req createRoomIntake
	if err := decodeJSONBody(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	room, children, run, statusCode, err := s.createRoomFromIntake(r.Context(), req)
	if err != nil {
		writeError(w, statusCode, err.Error())
		return
	}
	resp := map[string]any{
		"room": room,
	}
	if len(children) > 0 {
		resp["childRooms"] = children
	}
	if run != nil {
		resp["run"] = run
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) createRoomFromIntake(ctx context.Context, req createRoomIntake) (domain.Room, []domain.Room, *domain.Run, int, error) {
	playbookID := firstNonEmpty(req.PlaybookID, req.PlaybookIDSnake)
	if playbookID == "" {
		return domain.Room{}, nil, nil, http.StatusBadRequest, fmt.Errorf("playbookId is required")
	}
	pb, ok := s.getPlaybook(playbookID)
	if !ok {
		return domain.Room{}, nil, nil, http.StatusBadRequest, fmt.Errorf("unknown playbookId %q", playbookID)
	}
	localAdp, ghAdp, crmAdp, cvAdp, _, _ := s.snapshotAdapters()

	repoPath := firstNonEmpty(req.RepoPath, req.RepoPathSnake)
	baseBranch := firstNonEmpty(req.BaseBranch, req.BaseBranchSnake, "main")
	extRefType := firstNonEmpty(req.ExternalRefType, req.ExternalRefTypeSnake)
	sourceType := firstNonEmpty(req.SourceType, req.SourceTypeSnake)
	extRefID := firstNonEmpty(req.ExternalRefID, req.ExternalRefIDSnake, req.DealID, req.DealIDSnake)
	mezonCh := firstNonEmpty(req.MezonChannelID, req.MezonChannelIDSnake)
	meworkJob := firstNonEmpty(req.MeworkJobID, req.MeworkJobIDSnake)
	autoStart := req.AutoStart || req.AutoStartSnake || req.StartImmediately || req.StartImmediatelySnk

	docPaths := req.DocPaths
	if len(docPaths) == 0 {
		docPaths = req.DocPathsSnake
	}
	batchItems := req.BatchItems
	if len(batchItems) == 0 {
		batchItems = req.BatchItemsSnake
	}
	mezonMsgs := req.MezonMessages
	if len(mezonMsgs) == 0 {
		mezonMsgs = req.MezonMessagesSnake
	}

	kind := strings.ToLower(firstNonEmpty(sourceType, extRefType))
	if kind == "" {
		switch {
		case repoPath != "":
			kind = "local_repo"
		case extRefID != "" && (strings.Contains(extRefID, "#") || strings.Contains(extRefID, "/issues/") || strings.Contains(extRefID, "/pull/")):
			kind = "github_issue"
		case extRefID != "":
			kind = "crm_deal"
		default:
			kind = "manual"
		}
	}
	if extRefType == "" {
		switch kind {
		case "crm_deal", "ncc_crm", "ncc_crm_deal":
			extRefType = "ncc_crm_deal"
		case "github", "github_issue":
			extRefType = "github_issue"
		case "github_pr":
			extRefType = "github_pr"
		case "local_repo":
			extRefType = "local_repo"
		default:
			extRefType = "manual"
		}
	}

	roomID := domain.NewID("rm")
	var evidence []domain.EvidenceItem
	derivedTitle := ""

	switch kind {
	case "local_repo":
		if repoPath == "" {
			return domain.Room{}, nil, nil, http.StatusBadRequest, fmt.Errorf("repoPath is required for local_repo intake")
		}
		if extRefID == "" {
			extRefID = repoPath
		}
		items, err := localAdp.CollectEvidence(ctx, adapter.EvidenceCollectRequest{
			RoomID:          roomID,
			ExternalRefType: extRefType,
			ExternalRefID:   extRefID,
			RepoPath:        repoPath,
			Files:           docPaths,
		})
		if err != nil {
			return domain.Room{}, nil, nil, http.StatusBadRequest, err
		}
		evidence = append(evidence, items...)
		derivedTitle = "Repo: " + filepath.Base(strings.TrimRight(repoPath, "/"))

	case "github", "github_issue", "github_pr":
		if extRefID == "" {
			return domain.Room{}, nil, nil, http.StatusBadRequest, fmt.Errorf("externalRefId (e.g. owner/repo#15) is required for github intake")
		}
		items, err := ghAdp.CollectEvidence(ctx, adapter.EvidenceCollectRequest{
			RoomID:          roomID,
			ExternalRefType: extRefType,
			ExternalRefID:   extRefID,
		})
		if err != nil {
			return domain.Room{}, nil, nil, http.StatusBadGateway, err
		}
		evidence = append(evidence, items...)
		if len(items) > 0 && items[0].Title != "" {
			derivedTitle = items[0].Title
		}
		if repoPath != "" {
			if repoItems, rerr := localAdp.CollectEvidence(ctx, adapter.EvidenceCollectRequest{
				RoomID:   roomID,
				RepoPath: repoPath,
				Files:    docPaths,
			}); rerr == nil {
				evidence = append(evidence, repoItems...)
			}
		} else if len(docPaths) > 0 {
			docItems, derr := s.normalizeDocPaths(ctx, roomID, docPaths)
			if derr != nil {
				return domain.Room{}, nil, nil, http.StatusBadRequest, derr
			}
			evidence = append(evidence, docItems...)
		}

	case "crm_deal", "ncc_crm", "ncc_crm_deal":
		if extRefID == "" {
			return domain.Room{}, nil, nil, http.StatusBadRequest, fmt.Errorf("externalRefId (deal ID) is required for crm_deal intake")
		}
		params := map[string]any{}
		if len(mezonMsgs) > 0 {
			params["mezonMessages"] = mezonMsgs
		}
		items, err := crmAdp.CollectEvidence(ctx, adapter.EvidenceCollectRequest{
			RoomID:          roomID,
			ExternalRefType: extRefType,
			ExternalRefID:   extRefID,
			Params:          params,
		})
		if err != nil {
			return domain.Room{}, nil, nil, http.StatusBadGateway, err
		}
		evidence = append(evidence, items...)

		if bundle, berr := crmAdp.GetDealBundle(ctx, extRefID); berr == nil {
			if bundle.Deal.Title != "" {
				derivedTitle = fmt.Sprintf("CRM #%s: %s", bundle.Deal.ID, bundle.Deal.Title)
			}
			if mezonCh == "" && len(bundle.MezonTargets) > 0 {
				mezonCh = bundle.MezonTargets[0].ChannelID
			}
		}

		if pb.EvidenceProfile == "crm_resource_deal" && cvAdp != nil {
			cvItems, cerr := cvAdp.CollectEvidence(ctx, adapter.EvidenceCollectRequest{
				RoomID: roomID,
				Files:  docPaths,
			})
			if cerr != nil {
				return domain.Room{}, nil, nil, http.StatusBadGateway, cerr
			}
			evidence = append(evidence, cvItems...)
		} else if len(docPaths) > 0 {
			docItems, derr := s.normalizeDocPaths(ctx, roomID, docPaths)
			if derr != nil {
				return domain.Room{}, nil, nil, http.StatusBadRequest, derr
			}
			evidence = append(evidence, docItems...)
		}

	default: // manual or custom
		if repoPath != "" {
			items, err := localAdp.CollectEvidence(ctx, adapter.EvidenceCollectRequest{
				RoomID:   roomID,
				RepoPath: repoPath,
				Files:    docPaths,
			})
			if err != nil {
				return domain.Room{}, nil, nil, http.StatusBadRequest, err
			}
			evidence = append(evidence, items...)
		} else if len(docPaths) > 0 {
			docItems, derr := s.normalizeDocPaths(ctx, roomID, docPaths)
			if derr != nil {
				return domain.Room{}, nil, nil, http.StatusBadRequest, derr
			}
			evidence = append(evidence, docItems...)
		}
	}

	taskDescription := firstNonEmpty(req.Description, req.Prompt)
	if taskDescription != "" {
		evKey := "ev:intake_notes"
		evTitle := "Task Description / Intake Notes"
		if kind == "manual" {
			rawBriefKey := firstNonEmpty(req.BriefEvKey, req.BriefEvKeySnake, "ev:manual_brief")
			evKey = adapter.SanitizeEvKey("ev:", strings.TrimPrefix(strings.TrimPrefix(rawBriefKey, "ev:"), "EV:"))
			evTitle = "Task Description"
		}
		evidence = append(evidence, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       evKey,
			SourceKind:  "user_note",
			Title:       evTitle,
			ContentText: taskDescription,
		})
	}
	if len(mezonMsgs) > 0 && kind != "crm_deal" && kind != "ncc_crm" && kind != "ncc_crm_deal" {
		pretty, _ := json.MarshalIndent(mezonMsgs, "", "  ")
		evidence = append(evidence, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:mezon_thread",
			SourceKind:  "mezon_thread",
			Title:       "Mezon Thread Messages",
			ContentText: string(pretty),
		})
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = firstNonEmpty(derivedTitle, "War-Room "+roomID)
	}

	ctxMeta := cloneMap(req.ContextMeta)
	if len(ctxMeta) == 0 && len(req.ContextMetaSnake) > 0 {
		ctxMeta = cloneMap(req.ContextMetaSnake)
	}
	if taskDescription != "" {
		ctxMeta["description"] = taskDescription
		ctxMeta["prompt"] = taskDescription
	}
	ctxMeta["source_type"] = kind

	// Single Room path
	if len(batchItems) == 0 {
		if _, hasItem := ctxMeta["item"]; !hasItem {
			ctxMeta["item"] = buildDefaultSingleItemMeta(roomID, title, extRefID, ctxMeta)
		} else if existingItem, ok := ctxMeta["item"].(map[string]any); ok {
			ctxMeta["item"] = normalizeRawItemMap(existingItem, roomID, title)
		}

		room := domain.Room{
			ID:              roomID,
			PlaybookID:      pb.ID,
			Title:           title,
			Status:          domain.RoomIntake,
			WorkspaceMode:   pb.WorkspaceMode,
			RepoPath:        repoPath,
			BaseBranch:      baseBranch,
			ExternalRefType: extRefType,
			ExternalRefID:   extRefID,
			MezonChannelID:  mezonCh,
			MeworkJobID:     meworkJob,
			ContextMeta:     ctxMeta,
		}
		if err := s.store.CreateRoom(ctx, &room); err != nil {
			return domain.Room{}, nil, nil, http.StatusInternalServerError, err
		}
		for i := range evidence {
			ev := evidence[i]
			ev.ID = ""
			ev.RoomID = room.ID
			if err := s.store.UpsertEvidence(ctx, &ev); err != nil {
				return domain.Room{}, nil, nil, http.StatusInternalServerError, err
			}
		}
		s.recordOpeningIntakeMessage(ctx, room.ID, taskDescription)

		var runPtr *domain.Run
		if autoStart && s.engine != nil {
			r, err := s.engine.StartRun(context.Background(), room.ID, runtime.RunOpts{
				TriggerKind:   domain.TriggerInitialDAG,
				TriggerPrompt: taskDescription,
				Async:         true,
			})
			if err != nil {
				return room, nil, nil, http.StatusInternalServerError, err
			}
			runPtr = &r
			if refreshed, gerr := s.store.GetRoom(ctx, room.ID); gerr == nil {
				room = refreshed
			}
		}
		return room, nil, runPtr, http.StatusCreated, nil
	}

	// Batch Parent + Child Rooms path
	parentMeta := cloneMap(ctxMeta)
	parentMeta["batch_count"] = len(batchItems)
	parent := domain.Room{
		ID:              roomID,
		PlaybookID:      pb.ID,
		Title:           title,
		Status:          domain.RoomIntake,
		WorkspaceMode:   pb.WorkspaceMode,
		RepoPath:        repoPath,
		BaseBranch:      baseBranch,
		ExternalRefType: extRefType,
		ExternalRefID:   extRefID,
		MezonChannelID:  mezonCh,
		MeworkJobID:     meworkJob,
		ContextMeta:     parentMeta,
	}
	if err := s.store.CreateRoom(ctx, &parent); err != nil {
		return domain.Room{}, nil, nil, http.StatusInternalServerError, err
	}
	for i := range evidence {
		ev := evidence[i]
		ev.ID = ""
		ev.RoomID = parent.ID
		if err := s.store.UpsertEvidence(ctx, &ev); err != nil {
			return domain.Room{}, nil, nil, http.StatusInternalServerError, err
		}
	}
	s.recordOpeningIntakeMessage(ctx, parent.ID, taskDescription)

	children := make([]domain.Room, 0, len(batchItems))
	for i, b := range batchItems {
		itemMeta := normalizeBatchItemMeta(b, i)
		childTitle := firstNonEmpty(b.Title, fmt.Sprint(itemMeta["change_id"]))
		childMeta := cloneMap(ctxMeta)
		childMeta["item"] = itemMeta
		if cid, ok := itemMeta["change_id"].(string); ok && cid != "" {
			childMeta["change_id"] = cid
		}
		branchName := ""
		if pb.WorkspaceMode == domain.WorkspaceGitWorktree {
			if cid, ok := itemMeta["change_id"].(string); ok && cid != "" {
				branchName = "feat/" + cid
			}
		}

		child := domain.Room{
			ID:              domain.NewID("rm"),
			ParentRoomID:    parent.ID,
			BatchOrder:      i,
			PlaybookID:      pb.ID,
			Title:           childTitle,
			Status:          domain.RoomIntake,
			WorkspaceMode:   pb.WorkspaceMode,
			RepoPath:        repoPath,
			BaseBranch:      baseBranch,
			BranchName:      branchName,
			ExternalRefType: extRefType,
			ExternalRefID:   extRefID,
			MezonChannelID:  mezonCh,
			MeworkJobID:     meworkJob,
			ContextMeta:     childMeta,
		}
		if err := s.store.CreateRoom(ctx, &child); err != nil {
			return domain.Room{}, nil, nil, http.StatusInternalServerError, err
		}
		for j := range evidence {
			ev := evidence[j]
			ev.ID = ""
			ev.RoomID = child.ID
			if err := s.store.UpsertEvidence(ctx, &ev); err != nil {
				return domain.Room{}, nil, nil, http.StatusInternalServerError, err
			}
		}
		children = append(children, child)
	}

	if autoStart && s.batchRunner != nil {
		go func(parentID string) {
			_ = s.batchRunner.StartBatch(context.Background(), parentID)
		}(parent.ID)
	}

	return parent, children, nil, http.StatusCreated, nil
}

func (s *Server) normalizeDocPaths(ctx context.Context, roomID string, docPaths []string) ([]domain.EvidenceItem, error) {
	var out []domain.EvidenceItem
	used := map[string]bool{}
	for _, p := range docPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		doc, err := s.normalizer.NormalizeFile(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("normalize docPath %s: %w", p, err)
		}
		stem := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		evKey := adapter.SanitizeEvKey("ev:doc_", stem)
		if used[evKey] {
			evKey = adapter.SanitizeEvKey("ev:doc_", fmt.Sprintf("%s_%d", stem, len(out)+1))
		}
		used[evKey] = true
		out = append(out, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       evKey,
			SourceKind:  "doc",
			Title:       doc.Title,
			SourceURL:   p,
			ContentText: doc.ContentMD,
			Metadata: map[string]any{
				"format":    doc.Format,
				"method":    doc.Method,
				"wordCount": doc.WordCount,
			},
		})
	}
	return out, nil
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9-]+`)

func slugify(s, fallback string) string {
	low := strings.ToLower(strings.TrimSpace(s))
	low = strings.ReplaceAll(low, "_", "-")
	low = strings.ReplaceAll(low, " ", "-")
	low = nonSlugChars.ReplaceAllString(low, "-")
	low = strings.Trim(low, "-")
	if low == "" {
		return fallback
	}
	return low
}

func normalizeBatchItemMeta(b batchItemIntake, idx int) map[string]any {
	changeID := firstNonEmpty(b.ChangeID, b.ChangeIDSnake)
	slug := strings.TrimSpace(b.Slug)
	if changeID == "" {
		switch {
		case b.Number > 0 && slug != "":
			changeID = fmt.Sprintf("iss-%d-%s", b.Number, slugify(slug, "item"))
		case slug != "":
			changeID = slugify(slug, fmt.Sprintf("item-%d", idx+1))
		case b.Number > 0:
			changeID = fmt.Sprintf("iss-%d", b.Number)
		default:
			changeID = fmt.Sprintf("item-%d", idx+1)
		}
	}
	if slug == "" {
		slug = changeID
	}
	needsResearch := b.NeedsResearch || b.NeedsResearchSnake
	needsHeavy := b.NeedsHeavyExtract || b.NeedsHeavyExtractSnk
	needsBalance := b.NeedsBalanceSim || b.NeedsBalanceSimSnake

	return map[string]any{
		"change_id":                changeID,
		"changeId":                 changeID,
		"slug":                     slug,
		"number":                   b.Number,
		"domain":                   strings.TrimSpace(b.Domain),
		"title":                    strings.TrimSpace(b.Title),
		"summary":                  strings.TrimSpace(b.Summary),
		"needs_research":           needsResearch,
		"needsResearch":            needsResearch,
		"needs_heavy_data_extract": needsHeavy,
		"needsHeavyDataExtract":    needsHeavy,
		"needs_balance_sim":        needsBalance,
		"needsBalanceSim":          needsBalance,
	}
}

func buildDefaultSingleItemMeta(roomID, title, extRefID string, meta map[string]any) map[string]any {
	changeID := ""
	if v, ok := meta["change_id"].(string); ok {
		changeID = strings.TrimSpace(v)
	} else if v, ok := meta["changeId"].(string); ok {
		changeID = strings.TrimSpace(v)
	}
	if changeID == "" {
		if strings.Contains(extRefID, "#") {
			parts := strings.Split(extRefID, "#")
			changeID = "iss-" + slugify(parts[len(parts)-1], roomID)
		} else {
			changeID = slugify(title, roomID)
		}
	}
	return normalizeRawItemMap(map[string]any{
		"change_id":                changeID,
		"slug":                     changeID,
		"number":                   0,
		"domain":                   "",
		"title":                    title,
		"needs_research":           boolVal(meta, "needs_research", "needsResearch"),
		"needs_heavy_data_extract": boolVal(meta, "needs_heavy_data_extract", "needsHeavyDataExtract"),
		"needs_balance_sim":        boolVal(meta, "needs_balance_sim", "needsBalanceSim"),
	}, roomID, title)
}

func normalizeRawItemMap(raw map[string]any, roomID, title string) map[string]any {
	out := cloneMap(raw)
	cid := firstNonEmpty(strVal(out, "change_id"), strVal(out, "changeId"))
	slug := strVal(out, "slug")
	num := intVal(out, "number")
	if cid == "" {
		if num > 0 && slug != "" {
			cid = fmt.Sprintf("iss-%d-%s", num, slugify(slug, "item"))
		} else if slug != "" {
			cid = slug
		} else {
			cid = slugify(title, roomID)
		}
	}
	if slug == "" {
		slug = cid
	}
	nr := boolVal(out, "needs_research", "needsResearch")
	nh := boolVal(out, "needs_heavy_data_extract", "needsHeavyDataExtract")
	nb := boolVal(out, "needs_balance_sim", "needsBalanceSim")

	out["change_id"] = cid
	out["changeId"] = cid
	out["slug"] = slug
	out["number"] = num
	out["domain"] = strVal(out, "domain")
	out["needs_research"] = nr
	out["needsResearch"] = nr
	out["needs_heavy_data_extract"] = nh
	out["needsHeavyDataExtract"] = nh
	out["needs_balance_sim"] = nb
	out["needsBalanceSim"] = nb
	return out
}

func cloneMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return map[string]any{}
	}
	cp := make(map[string]any, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func strVal(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func intVal(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func boolVal(m map[string]any, keys ...string) bool {
	if m == nil {
		return false
	}
	for _, k := range keys {
		if b, ok := m[k].(bool); ok {
			return b
		}
	}
	return false
}

func (s *Server) handleGetRoom(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	detail, err := s.store.GetRoomDetail(r.Context(), roomID)
	if err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDeleteRoom(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	if s.engine != nil {
		if runs, err := s.store.ListRuns(r.Context(), roomID); err == nil {
			for _, run := range runs {
				if run.Status == domain.RunRunning || run.Status == domain.RunFinishingEarly {
					_ = s.engine.CancelRun(r.Context(), run.ID)
				}
			}
		}
	}
	if err := s.store.DeleteRoom(r.Context(), roomID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": roomID})
}

func (s *Server) handleAddEvidence(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "file field is required")
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 32<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "read uploaded file: "+err.Error())
			return
		}

		doc, err := s.normalizer.NormalizeBytes(r.Context(), header.Filename, data)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}

		rawKey := firstNonEmpty(r.FormValue("evKey"), r.FormValue("ev_key"))
		var evKey string
		if rawKey != "" {
			evKey = adapter.SanitizeEvKey("ev:", strings.TrimPrefix(rawKey, "ev:"))
		} else {
			stem := strings.TrimSuffix(filepath.Base(header.Filename), filepath.Ext(header.Filename))
			evKey = adapter.SanitizeEvKey("ev:", stem)
		}
		title := firstNonEmpty(r.FormValue("title"), doc.Title, header.Filename)
		srcKind := firstNonEmpty(r.FormValue("sourceKind"), r.FormValue("source_kind"), "upload")

		ev := domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       evKey,
			SourceKind:  srcKind,
			Title:       title,
			SourceURL:   header.Filename,
			ContentText: doc.ContentMD,
			Metadata: map[string]any{
				"filename":  header.Filename,
				"format":    doc.Format,
				"method":    doc.Method,
				"wordCount": doc.WordCount,
				"uploaded":  true,
			},
		}
		if err := s.store.UpsertEvidence(r.Context(), &ev); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.hub.Publish(domain.SSEEvent{Type: "evidence.created", RoomID: roomID, Payload: ev})
		writeJSON(w, http.StatusCreated, map[string]any{"evidence": ev})
		return
	}

	var body struct {
		EvKey       string `json:"evKey"`
		EvKeySnake  string `json:"ev_key"`
		Title       string `json:"title"`
		ContentText string `json:"contentText"`
		ContentSnk  string `json:"content_text"`
		ContentMD   string `json:"contentMd"`
		SourceKind  string `json:"sourceKind"`
		SourceSnk   string `json:"source_kind"`
		SourceURL   string `json:"sourceUrl"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	content := firstNonEmpty(body.ContentText, body.ContentSnk, body.ContentMD)
	if content == "" {
		writeError(w, http.StatusBadRequest, "contentText is required")
		return
	}
	rawKey := firstNonEmpty(body.EvKey, body.EvKeySnake)
	if rawKey == "" {
		rawKey = "manual_note"
	}
	evKey := adapter.SanitizeEvKey("ev:", strings.TrimPrefix(rawKey, "ev:"))
	title := firstNonEmpty(body.Title, evKey)
	srcKind := firstNonEmpty(body.SourceKind, body.SourceSnk, "user_note")

	ev := domain.EvidenceItem{
		RoomID:      roomID,
		EvKey:       evKey,
		SourceKind:  srcKind,
		Title:       title,
		SourceURL:   body.SourceURL,
		ContentText: content,
	}
	if err := s.store.UpsertEvidence(r.Context(), &ev); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.hub.Publish(domain.SSEEvent{Type: "evidence.created", RoomID: roomID, Payload: ev})
	writeJSON(w, http.StatusCreated, map[string]any{"evidence": ev})
}

func (s *Server) handleStartRun(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	var body struct {
		StageID       string `json:"stageId"`
		StageIDSnake  string `json:"stage_id"`
		TriggerPrompt string `json:"triggerPrompt"`
	}
	if err := decodeJSONBody(r, &body, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	stageID := firstNonEmpty(body.StageID, body.StageIDSnake)
	run, statusCode, err := s.startRoomRun(r.Context(), roomID, stageID, body.TriggerPrompt)
	if err != nil {
		writeError(w, statusCode, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"run": run})
}

func (s *Server) startRoomRun(ctx context.Context, roomID, stageID, triggerPrompt string) (domain.Run, int, error) {
	if _, err := s.store.GetRoom(ctx, roomID); err != nil {
		return domain.Run{}, http.StatusNotFound, fmt.Errorf("room %q not found: %w", roomID, err)
	}
	if s.engine == nil {
		return domain.Run{}, http.StatusInternalServerError, fmt.Errorf("runtime engine not configured")
	}

	if stageID == "" {
		if children, err := s.store.ListChildRooms(ctx, roomID); err == nil && len(children) > 0 && s.batchRunner != nil {
			go func() {
				_ = s.batchRunner.StartBatch(context.Background(), roomID)
			}()
			var run domain.Run
			deadline := time.Now().Add(100 * time.Millisecond)
			for time.Now().Before(deadline) {
				if runs, rerr := s.store.ListRuns(ctx, roomID); rerr == nil && len(runs) > 0 {
					run = runs[len(runs)-1]
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			return run, http.StatusCreated, nil
		}
	}

	run, err := s.engine.StartRun(ctx, roomID, runtime.RunOpts{
		StageID:       stageID,
		TriggerPrompt: triggerPrompt,
		Async:         true,
	})
	if err != nil {
		return domain.Run{}, http.StatusBadRequest, err
	}
	return run, http.StatusCreated, nil
}

func (s *Server) handleResumeRun(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	runID := r.PathValue("runId")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		writeStoreErr(w, err, "run")
		return
	}
	if run.RoomID != roomID {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("run %s does not belong to room %s", runID, roomID))
		return
	}
	if s.engine == nil {
		writeError(w, http.StatusInternalServerError, "runtime engine not configured")
		return
	}

	prevStatus := run.Status
	children, _ := s.store.ListChildRooms(r.Context(), roomID)
	if len(children) > 0 && s.batchRunner != nil {
		go func() {
			_ = s.batchRunner.ResumeBatch(context.Background(), roomID)
		}()
	} else {
		go func() {
			_, _ = s.engine.ResumeRun(context.Background(), roomID, runID)
		}()
	}

	deadline := time.Now().Add(80 * time.Millisecond)
	for time.Now().Before(deadline) {
		if latest, gerr := s.store.GetRun(r.Context(), runID); gerr == nil {
			run = latest
			if latest.Status != prevStatus {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) handleFinishRunEarly(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	runID := r.PathValue("runId")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		writeStoreErr(w, err, "run")
		return
	}
	if run.RoomID != roomID {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("run %s does not belong to room %s", runID, roomID))
		return
	}
	if s.engine == nil {
		writeError(w, http.StatusInternalServerError, "runtime engine not configured")
		return
	}
	if err := s.engine.RequestFinish(r.Context(), roomID, runID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if fresh, err := s.store.GetRun(r.Context(), runID); err == nil {
		run = fresh
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	runID := r.PathValue("runId")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil {
		writeStoreErr(w, err, "run")
		return
	}
	if run.RoomID != roomID {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("run %s does not belong to room %s", runID, roomID))
		return
	}
	if s.engine == nil {
		writeError(w, http.StatusInternalServerError, "runtime engine not configured")
		return
	}
	if err := s.engine.CancelRun(r.Context(), runID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if fresh, err := s.store.GetRun(r.Context(), runID); err == nil {
		run = fresh
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) handleListAttempts(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	attempts, err := s.store.ListAttempts(r.Context(), roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"attempts": attempts})
}

func (s *Server) recordOpeningIntakeMessage(ctx context.Context, roomID, taskDescription string) {
	trimmed := strings.TrimSpace(taskDescription)
	if trimmed == "" || s.store == nil {
		return
	}
	humanActor, err := s.store.GetActorBySlug(ctx, "you")
	if err != nil || humanActor.ID == "" {
		humanActor = domain.Actor{
			ID:          "act_human_owner",
			Kind:        domain.ActorHuman,
			Slug:        "you",
			DisplayName: "Owner (@you)",
		}
		_ = s.store.UpsertActor(ctx, humanActor)
	}
	_ = s.store.AddMessage(ctx, &domain.RoomMessage{
		RoomID:      roomID,
		MessageKind: domain.MsgKindHuman,
		ActorID:     humanActor.ID,
		ActorSlug:   humanActor.Slug,
		ActorName:   humanActor.DisplayName,
		ActorKind:   humanActor.Kind,
		AuthorBadge: "BRIEF",
		SummaryMD:   trimmed,
		CreatedVia:  "intake_chat",
	})
}
