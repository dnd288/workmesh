package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/playbook"
	"workmesh/internal/store"
)

func setupMCPStore(t *testing.T) (*store.Store, domain.Room, domain.Run) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	rm := domain.Room{
		PlaybookID:    "project-deal-proposal",
		Title:         "Deal #42 AI Knowledge Portal",
		Status:        domain.RoomWaitingHITL,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &rm); err != nil {
		t.Fatalf("create room: %v", err)
	}
	if err := st.UpsertEvidence(ctx, &domain.EvidenceItem{
		RoomID:      rm.ID,
		EvKey:       "ev:crm_deal",
		SourceKind:  "crm_deal",
		Title:       "Deal #42",
		ContentText: "Budget: $68,000 USD, Timeline: 12 weeks.",
	}); err != nil {
		t.Fatalf("upsert evidence: %v", err)
	}
	run := domain.Run{
		RoomID:      rm.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunCompleted,
	}
	if err := st.CreateRun(ctx, &run); err != nil {
		t.Fatalf("create run: %v", err)
	}
	se := domain.StageExecution{
		RunID:     run.ID,
		RoomID:    rm.ID,
		StageID:   "review_and_fix",
		StageKind: "review_loop",
		Status:    domain.StageSucceeded,
	}
	if err := st.CreateStageExecution(ctx, &se); err != nil {
		t.Fatalf("create stage exec: %v", err)
	}
	ea := domain.ExecutionAttempt{
		StageExecID:  se.ID,
		RunID:        run.ID,
		RoomID:       rm.ID,
		AttemptNumber: 1,
		ProfileID:    "claude_reviewer",
		ExecutorType: "claude",
		ModelName:    "claude-sonnet",
		Status:       domain.AttemptSucceeded,
		CostUSD:      0.05,
	}
	if err := st.CreateAttempt(ctx, &ea); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	return st, rm, run
}

func TestMCPServer_StdioSessionToolsAndResources(t *testing.T) {
	st, rm, _ := setupMCPStore(t)
	srv := NewServer(st)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(ctx, inR, outW)
		_ = outW.Close()
	}()

	reader := bufio.NewReader(outR)

	callRPC := func(id any, method string, params any) map[string]any {
		t.Helper()
		req := map[string]any{
			"jsonrpc": "2.0",
			"method":  method,
		}
		if id != nil {
			req["id"] = id
		}
		if params != nil {
			req["params"] = params
		}
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := inW.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		if id == nil {
			return nil
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read response for %s: %v", method, err)
		}
		var resp map[string]any
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("unmarshal response for %s: %v\nraw=%s", method, err, string(line))
		}
		return resp
	}

	callTool := func(id int, name string, args map[string]any) (string, bool) {
		resp := callRPC(id, "tools/call", map[string]any{
			"name":      name,
			"arguments": args,
		})
		if resp["error"] != nil {
			t.Fatalf("tool %s returned RPC error: %#v", name, resp["error"])
		}
		res := resp["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		content := res["content"].([]any)
		text := content[0].(map[string]any)["text"].(string)
		return text, isErr
	}

	// 1. Initialize & notifications/initialized
	initResp := callRPC(1, "initialize", map[string]any{"protocolVersion": "2024-11-05"})
	initResult := initResp["result"].(map[string]any)
	if initResult["protocolVersion"] != ProtocolVersion {
		t.Fatalf("expected protocolVersion %s, got %v", ProtocolVersion, initResult["protocolVersion"])
	}
	callRPC(nil, "notifications/initialized", map[string]any{})

	// 2. tools/list contains all 29 tools (9 room/debate + 17 studio/orchestration + 3 trace)
	listResp := callRPC(2, "tools/list", map[string]any{})
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 29 {
		t.Fatalf("expected 29 MCP tools, got %d", len(tools))
	}
	toolNames := map[string]bool{}
	for _, tl := range tools {
		toolNames[tl.(map[string]any)["name"].(string)] = true
	}
	for _, expected := range []string{
		"workmesh_list_rooms",
		"workmesh_get_room",
		"workmesh_list_evidence",
		"workmesh_read_evidence",
		"workmesh_post_message",
		"workmesh_add_finding",
		"workmesh_write_artifact",
		"workmesh_resolve_finding",
		"workmesh_get_model_roi",
		"workmesh_list_runners",
		"workmesh_sync_host_runners",
		"workmesh_list_skills",
		"workmesh_import_host_skill",
		"workmesh_upsert_playbook",
		"workmesh_upsert_role",
		"workmesh_create_room",
		"workmesh_start_run",
		"workmesh_get_shared_context",
		"workmesh_update_shared_context",
		"workmesh_get_run_trace",
		"workmesh_analyze_run",
		"workmesh_compare_runs",
	} {
		if !toolNames[expected] {
			t.Fatalf("missing tool %q in tools/list", expected)
		}
	}

	// 3. List rooms & get room
	roomsTxt, isErr := callTool(3, "workmesh_list_rooms", map[string]any{})
	if isErr || !strings.Contains(roomsTxt, rm.ID) {
		t.Fatalf("workmesh_list_rooms unexpected: isErr=%v txt=%s", isErr, roomsTxt)
	}
	roomTxt, isErr := callTool(4, "workmesh_get_room", map[string]any{"roomId": rm.ID})
	if isErr || !strings.Contains(roomTxt, "Deal #42 AI Knowledge Portal") {
		t.Fatalf("workmesh_get_room unexpected: isErr=%v txt=%s", isErr, roomTxt)
	}

	// 4. List & read evidence
	evListTxt, isErr := callTool(5, "workmesh_list_evidence", map[string]any{"roomId": rm.ID})
	if isErr || !strings.Contains(evListTxt, "ev:crm_deal") {
		t.Fatalf("workmesh_list_evidence unexpected: %s", evListTxt)
	}
	evReadTxt, isErr := callTool(6, "workmesh_read_evidence", map[string]any{"roomId": rm.ID, "evKey": "ev:crm_deal"})
	if isErr || !strings.Contains(evReadTxt, "$68,000 USD") {
		t.Fatalf("workmesh_read_evidence unexpected: %s", evReadTxt)
	}

	// 5. Post message
	msgTxt, isErr := callTool(7, "workmesh_post_message", map[string]any{
		"roomId":    rm.ID,
		"actorSlug": "external_claude",
		"summaryMd": "Checked WBS against [ev:crm_deal].",
		"mentions":  []string{"@presales"},
	})
	if isErr || !strings.Contains(msgTxt, `"createdVia": "mcp"`) {
		t.Fatalf("workmesh_post_message unexpected: isErr=%v txt=%s", isErr, msgTxt)
	}

	// 6. Write artifact (v1)
	artTxt, isErr := callTool(8, "workmesh_write_artifact", map[string]any{
		"roomId":      rm.ID,
		"artifactKey": "proposal",
		"title":       "Deal #42 Proposal",
		"contentMd":   "# Proposal\n\nBudget $68k [ev:crm_deal].",
		"changeNote":  "Initial draft via MCP",
	})
	if isErr || !strings.Contains(artTxt, `"version": 1`) {
		t.Fatalf("workmesh_write_artifact unexpected: isErr=%v txt=%s", isErr, artTxt)
	}

	// 7. Add finding & resolve finding
	fndTxt, isErr := callTool(9, "workmesh_add_finding", map[string]any{
		"roomId":        rm.ID,
		"artifactKey":   "proposal",
		"raisedByRole":  "reviewer",
		"raisedByModel": "claude-sonnet",
		"targetRole":    "presales",
		"targetModel":   "gemini-pro",
		"severity":      "MUST_FIX",
		"title":         "Missing Azure AD SSO scope",
		"critiqueMd":    "Clarify Azure AD SSO effort [ev:crm_deal].",
		"evidenceKeys":  []string{"ev:crm_deal"},
	})
	if isErr {
		t.Fatalf("workmesh_add_finding error: %s", fndTxt)
	}
	var addedFinding domain.DebateFinding
	if err := json.Unmarshal([]byte(fndTxt), &addedFinding); err != nil {
		t.Fatalf("decode finding: %v", err)
	}

	resTxt, isErr := callTool(10, "workmesh_resolve_finding", map[string]any{
		"findingId":     addedFinding.ID,
		"status":        "FIXED",
		"resolvedInVer": 2,
		"note":          "Added Azure AD SSO to WBS v2",
	})
	if isErr || !strings.Contains(resTxt, `"status": "FIXED"`) {
		t.Fatalf("workmesh_resolve_finding unexpected: isErr=%v txt=%s", isErr, resTxt)
	}

	// 8. Model ROI
	roiTxt, isErr := callTool(11, "workmesh_get_model_roi", map[string]any{"playbookId": "project-deal-proposal"})
	if isErr || !strings.Contains(roiTxt, `"acceptedCriticalCount": 1`) {
		t.Fatalf("workmesh_get_model_roi unexpected: isErr=%v txt=%s", isErr, roiTxt)
	}

	// 9. resources/list & resources/read
	resList := callRPC(12, "resources/list", map[string]any{})
	resources := resList["result"].(map[string]any)["resources"].([]any)
	var foundArtURI, foundEvURI string
	for _, r := range resources {
		uri := r.(map[string]any)["uri"].(string)
		if strings.Contains(uri, "/artifacts/proposal") {
			foundArtURI = uri
		}
		if strings.Contains(uri, "/evidence/") {
			foundEvURI = uri
		}
	}
	if foundArtURI == "" || foundEvURI == "" {
		t.Fatalf("expected artifact & evidence resources in resources/list, got %#v", resources)
	}

	readArt := callRPC(13, "resources/read", map[string]any{"uri": foundArtURI})
	contents := readArt["result"].(map[string]any)["contents"].([]any)
	if !strings.Contains(contents[0].(map[string]any)["text"].(string), "Budget $68k") {
		t.Fatalf("unexpected artifact resource content: %#v", contents)
	}

	readEv := callRPC(14, "resources/read", map[string]any{"uri": foundEvURI})
	evContents := readEv["result"].(map[string]any)["contents"].([]any)
	if !strings.Contains(evContents[0].(map[string]any)["text"].(string), "12 weeks") {
		t.Fatalf("unexpected evidence resource content: %#v", evContents)
	}

	// 10. Error paths
	missingRes := callRPC(15, "resources/read", map[string]any{"uri": "workmesh://rooms/nonexistent"})
	if missingRes["error"] == nil {
		t.Fatalf("expected error for missing resource")
	}
	unknownTool := callRPC(16, "tools/call", map[string]any{"name": "no_such_tool", "arguments": map[string]any{}})
	if unknownTool["error"] == nil {
		t.Fatalf("expected error for unknown tool")
	}

	_ = inW.Close()
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}

func TestMCPServer_StudioCRUDHostSkillsAndHTTPTransport(t *testing.T) {
	tmp := t.TempDir()
	profilesPath := filepath.Join(tmp, "configs", "runtime-profiles.yaml")
	playbooksDir := filepath.Join(tmp, "playbooks")
	skillsDir := filepath.Join(tmp, "skills")
	agentsDir := filepath.Join(tmp, "agents")
	hostDir := filepath.Join(tmp, "host-skills")
	_ = os.MkdirAll(filepath.Dir(profilesPath), 0o755)
	_ = os.MkdirAll(playbooksDir, 0o755)
	_ = os.MkdirAll(skillsDir, 0o755)
	_ = os.MkdirAll(agentsDir, 0o755)

	// Host skill (including symlinked dir)
	linkedTarget := filepath.Join(tmp, "linked-docx")
	_ = os.MkdirAll(linkedTarget, 0o755)
	_ = os.WriteFile(filepath.Join(linkedTarget, "SKILL.md"), []byte("---\nname: docx\ndescription: Docx formatter\n---\n# Docx\n"), 0o644)
	_ = os.MkdirAll(hostDir, 0o755)
	_ = os.Symlink(linkedTarget, filepath.Join(hostDir, "docx"))

	rpYAML := `permission_presets:
  worktree_coder:
    read: auto
    write_worktree: auto
    external_write: confirm
    destructive: deny
profiles:
  agy:
    executor: agy
    model: gemini-pro-orchestrator-neon
    permissions: worktree_coder
    timeout_sec: 900
  claude:
    executor: claude
    model: sonnet
    permissions: worktree_coder
    timeout_sec: 600
`
	if err := os.WriteFile(profilesPath, []byte(rpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	var reloadCount atomic.Int32
	var createdRoom bool
	var startedRun bool

	srv := NewServerWithOptions(ServerOptions{
		ProfilesPath:  profilesPath,
		PlaybooksDir:  playbooksDir,
		SkillsDir:     skillsDir,
		AgentsDir:     agentsDir,
		HostSkillDirs: []string{hostDir},
		OnReload: func(_ context.Context) error {
			reloadCount.Add(1)
			return nil
		},
		OnCreateRoom: func(_ context.Context, payload map[string]any) (any, error) {
			createdRoom = true
			return map[string]any{"room": map[string]any{"id": "rm_mcp_1", "playbookId": payload["playbookId"]}}, nil
		},
		OnStartRun: func(_ context.Context, roomID, stageID, _ string) (any, error) {
			startedRun = true
			return map[string]any{"run": map[string]any{"id": "run_mcp_1", "roomId": roomID, "stageId": stageID}}, nil
		},
		ListCLIModels: func(_ context.Context, _ string) any {
			return map[string]any{"source": "catalog", "models": []map[string]string{{"id": "gemini-4-neon-high", "label": "Neon"}}}
		},
	})

	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()

	postMCP := func(body any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/mcp", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /mcp failed: %v", err)
		}
		defer resp.Body.Close()
		outRaw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusAccepted {
			return resp.StatusCode, nil
		}
		var out map[string]any
		if err := json.Unmarshal(outRaw, &out); err != nil {
			t.Fatalf("decode MCP HTTP JSON (%d): %v raw=%s", resp.StatusCode, err, string(outRaw))
		}
		return resp.StatusCode, out
	}

	callStudioTool := func(id int, name string, args map[string]any) (string, bool) {
		code, resp := postMCP(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		if code != http.StatusOK || resp["error"] != nil {
			t.Fatalf("HTTP MCP tool %s failed: code=%d resp=%#v", name, code, resp)
		}
		res := resp["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		txt := res["content"].([]any)[0].(map[string]any)["text"].(string)
		return txt, isErr
	}

	// GET /mcp -> 405 Method Not Allowed
	getResp, err := http.Get(httpSrv.URL + "/mcp")
	if err != nil || getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /mcp, got %v err=%v", getResp.StatusCode, err)
	}
	getResp.Body.Close()

	// initialize & notification -> 202
	_, initOut := postMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	if initOut["result"] == nil {
		t.Fatalf("expected initialize result, got %#v", initOut)
	}
	notifCode, _ := postMCP(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if notifCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for notification, got %d", notifCode)
	}

	// Resource workmesh://schema/playbook & prompt design_playbook
	_, resRead := postMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/read", "params": map[string]any{"uri": "workmesh://schema/playbook"}})
	schemaText := resRead["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(schemaText, "Workmesh Playbook Schema Reference") {
		t.Fatalf("unexpected playbook schema resource: %s", schemaText)
	}
	_, promptOut := postMCP(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "prompts/get", "params": map[string]any{"name": "design_playbook", "arguments": map[string]string{"goal": "PR review"}}})
	if promptOut["result"] == nil {
		t.Fatalf("expected prompts/get result: %#v", promptOut)
	}

	// List runners & skills (host skill discovery)
	runTxt, isErr := callStudioTool(4, "workmesh_list_runners", map[string]any{})
	if isErr || !strings.Contains(runTxt, "gemini-4-neon-high") {
		t.Fatalf("workmesh_list_runners unexpected: %s", runTxt)
	}
	skTxt, isErr := callStudioTool(5, "workmesh_list_skills", map[string]any{})
	if isErr || !strings.Contains(skTxt, `"slug": "docx"`) {
		t.Fatalf("expected discovered host docx skill, got: %s", skTxt)
	}

	// Upsert playbook + personas
	pbYAML := `id: go-pr-review
name: Go PR Review
workspace_mode: git_worktree
roles:
  arch:
    label: Architect
    mention: "@arch"
    profile: agy
    model: gemini-4-neon-high
stages:
  - id: review
    kind: sequential
    role: arch
    prompt: "Review diff cleanly."
`
	upPbTxt, isErr := callStudioTool(6, "workmesh_upsert_playbook", map[string]any{
		"id":              "go-pr-review",
		"yaml":            pbYAML,
		"sharedContextMd": "# Go Review Conventions\n- Check every error return.",
		"personas": map[string]any{
			"arch": map[string]any{
				"soulMd":   "# Arch Soul\nVerify error handling.",
				"memoryMd": "## Mem\nInitial lesson.",
			},
		},
	})
	if isErr || !strings.Contains(upPbTxt, `"reloaded": true`) {
		t.Fatalf("workmesh_upsert_playbook failed: isErr=%v txt=%s", isErr, upPbTxt)
	}
	getPbTxt, isErr := callStudioTool(61, "workmesh_get_playbook", map[string]any{"playbookId": "go-pr-review"})
	if isErr || !strings.Contains(getPbTxt, "Check every error return.") {
		t.Fatalf("expected sharedContextMd in workmesh_get_playbook, got isErr=%v txt=%s", isErr, getPbTxt)
	}

	// Cycle check rejected cleanly
	_, cycleErr := callStudioTool(7, "workmesh_upsert_playbook", map[string]any{
		"id": "bad-cycle",
		"yaml": "id: bad-cycle\nname: Bad\nworkspace_mode: scratch_ro\nroles:\n  a:\n    profile: agy\nstages:\n  - id: s1\n    kind: sequential\n    role: a\n    depends_on: [s2]\n  - id: s2\n    kind: sequential\n    role: a\n    depends_on: [s1]\n",
	})
	if !cycleErr {
		t.Fatalf("expected cycle playbook rejection")
	}

	// Import host skill `docx` & attach to `@arch`, then update role WITHOUT touching SOUL.md
	impTxt, isErr := callStudioTool(8, "workmesh_import_host_skill", map[string]any{
		"slug":         "docx",
		"scope":        "shared",
		"playbookId":   "go-pr-review",
		"roleId":       "arch",
		"attachToRole": true,
	})
	if isErr || !strings.Contains(impTxt, `"attachedRole": true`) {
		t.Fatalf("workmesh_import_host_skill failed: isErr=%v txt=%s", isErr, impTxt)
	}

	roleTxt, isErr := callStudioTool(9, "workmesh_upsert_role", map[string]any{
		"playbookId": "go-pr-review",
		"roleId":     "arch",
		"model":      "gemini-4-carbon-high",
	})
	if isErr || !strings.Contains(roleTxt, "Verify error handling.") || !strings.Contains(roleTxt, "gemini-4-carbon-high") {
		t.Fatalf("expected workmesh_upsert_role to preserve SOUL.md & set model, got: %s", roleTxt)
	}

	// Sync host runners with explicit selection & reload cleanly
	syncTxt, isErr := callStudioTool(10, "workmesh_sync_host_runners", map[string]any{
		"runners":         []string{"agy", "deepseek_api"},
		"removeUnready":   false,
		"rebindPlaybooks": false,
	})
	if isErr || !strings.Contains(syncTxt, `"reloaded": true`) || !strings.Contains(syncTxt, `"agy"`) {
		t.Fatalf("workmesh_sync_host_runners failed: isErr=%v txt=%s", isErr, syncTxt)
	}

	// Cannot delete stage-referenced role `arch`
	_, delRefErr := callStudioTool(10, "workmesh_delete_role", map[string]any{
		"playbookId": "go-pr-review",
		"roleId":     "arch",
	})
	if !delRefErr {
		t.Fatalf("expected error deleting referenced role arch")
	}

	// Create room & start run hooks
	rmTxt, isErr := callStudioTool(11, "workmesh_create_room", map[string]any{"playbookId": "go-pr-review", "title": "PR #1"})
	if isErr || !createdRoom || !strings.Contains(rmTxt, "rm_mcp_1") {
		t.Fatalf("workmesh_create_room failed: isErr=%v txt=%s", isErr, rmTxt)
	}
	srTxt, isErr := callStudioTool(12, "workmesh_start_run", map[string]any{"roomId": "rm_mcp_1"})
	if isErr || !startedRun || !strings.Contains(srTxt, "run_mcp_1") {
		t.Fatalf("workmesh_start_run failed: isErr=%v txt=%s", isErr, srTxt)
	}

	// Delete playbook cleanly & verify reload fired
	_, isErr = callStudioTool(13, "workmesh_delete_playbook", map[string]any{"playbookId": "go-pr-review"})
	if isErr {
		t.Fatalf("workmesh_delete_playbook failed")
	}
	if _, err := os.Stat(filepath.Join(playbooksDir, "go-pr-review.yaml")); !os.IsNotExist(err) {
		t.Fatalf("expected playbook YAML deleted")
	}
	if reloadCount.Load() < 3 {
		t.Fatalf("expected OnReload fired multiple times, got %d", reloadCount.Load())
	}

	// Shared context get/update via MCP stdio store
	scSt, scRm, _ := setupMCPStore(t)
	scSrv := NewServer(scSt)
	scUpRes, rpcErr := scSrv.dispatchStudioTool(context.Background(), "workmesh_update_shared_context", json.RawMessage(`{"roomId":"`+scRm.ID+`","goalConventions":"Audit auth flow","addDecisions":["Enforce strict JWT validation"],"addNotes":["Focus on token expiry"]}`))
	if rpcErr != nil || scUpRes.IsError || !strings.Contains(firstContentText(scUpRes), "Enforce strict JWT validation") {
		t.Fatalf("workmesh_update_shared_context failed: rpcErr=%v res=%+v", rpcErr, scUpRes)
	}
	scGetRes, rpcErr := scSrv.dispatchStudioTool(context.Background(), "workmesh_get_shared_context", json.RawMessage(`{"roomId":"`+scRm.ID+`"}`))
	if rpcErr != nil || scGetRes.IsError || !strings.Contains(firstContentText(scGetRes), "Focus on token expiry") {
		t.Fatalf("workmesh_get_shared_context failed: rpcErr=%v res=%+v", rpcErr, scGetRes)
	}

	_ = config.ProfileConfig{}
	_ = playbook.Role{}
}

func TestMCPTraceToolsGetAnalyzeAndCompare(t *testing.T) {
	st, rm, _ := setupMCPStore(t)
	ctx := context.Background()
	tracesDir := t.TempDir() + "/traces"

	r1 := &domain.Run{ID: "run_mcp_a", RoomID: rm.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunCompleted, StartedAt: domain.NowRFC3339()}
	r2 := &domain.Run{ID: "run_mcp_b", RoomID: rm.ID, TriggerKind: domain.TriggerManualStage, Status: domain.RunCompleted, StartedAt: domain.NowRFC3339()}
	_ = st.CreateRun(ctx, r1)
	_ = st.CreateRun(ctx, r2)

	tfs := NewServerWithOptions(ServerOptions{Store: st, TracesDir: tracesDir}).traceFileStore()
	ref, err := tfs.AppendPayload(domain.TracePayload{
		SpanID: "spn_m1",
		RunID:  r1.ID,
		RoomID: rm.ID,
		Prompt: "Analyze Bearer secret12345678",
		Output: "Found issue",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.InsertTraceSpan(ctx, &domain.TraceSpan{
		ID:          "spn_m1",
		RunID:       r1.ID,
		RoomID:      rm.ID,
		SpanKind:    domain.SpanKindAttempt,
		Name:        "attempt.agy",
		RoleID:      "coder",
		Status:      domain.SpanStatusError,
		DurationMs:  4000,
		ColdStartMs: 2200,
		CostUSD:     0.02,
		PayloadRef:  ref,
	})
	_ = st.InsertTraceSpan(ctx, &domain.TraceSpan{
		ID:         "spn_m2",
		RunID:      r2.ID,
		RoomID:     rm.ID,
		SpanKind:   domain.SpanKindLeadRound,
		Name:       "lead.round.1",
		RoleID:     "lead",
		DurationMs: 1000,
		CostUSD:    0.003,
	})

	srv := NewServerWithOptions(ServerOptions{Store: st, TracesDir: tracesDir})

	res1, rpcErr := srv.dispatchTraceTool(ctx, "workmesh_get_run_trace", json.RawMessage(`{"runId":"run_mcp_a","includeErrorPayloads":true}`))
	if rpcErr != nil || res1.IsError || !strings.Contains(firstContentText(res1), "Found issue") || strings.Contains(firstContentText(res1), "secret12345678") {
		t.Fatalf("workmesh_get_run_trace failed: rpcErr=%v res=%+v", rpcErr, res1)
	}

	res2, rpcErr := srv.dispatchTraceTool(ctx, "workmesh_analyze_run", json.RawMessage(`{"runId":"run_mcp_a"}`))
	if rpcErr != nil || res2.IsError || !strings.Contains(firstContentText(res2), "HIGH_CLI_COLD_START") {
		t.Fatalf("workmesh_analyze_run failed: rpcErr=%v res=%+v", rpcErr, res2)
	}

	res3, rpcErr := srv.dispatchTraceTool(ctx, "workmesh_compare_runs", json.RawMessage(`{"runA":"run_mcp_a","runB":"run_mcp_b"}`))
	if rpcErr != nil || res3.IsError || !strings.Contains(firstContentText(res3), `"verdict": "improved"`) {
		t.Fatalf("workmesh_compare_runs failed: rpcErr=%v res=%+v", rpcErr, res3)
	}
}
