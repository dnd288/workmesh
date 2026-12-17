package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workmesh/internal/config"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
	"workmesh/internal/store"
	"workmesh/internal/worker"
)

func copyDirFile(t *testing.T, src, dst string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func newSettingsTestServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	secPath := filepath.Join(dataDir, "secrets.env")
	profPath := filepath.Join(tmp, "configs", "runtime-profiles.yaml")
	pbDir := filepath.Join(tmp, "playbooks")
	skillsDir := filepath.Join(tmp, "skills")
	agentsDir := filepath.Join(tmp, "agents")

	copyDirFile(t, filepath.Join("..", "..", "configs", "runtime-profiles.yaml"), profPath)
	for _, fname := range []string{"project-deal-proposal.yaml", "resource-cv-enrich.yaml", "spec-driven-code-factory.yaml"} {
		copyDirFile(t, filepath.Join("..", "..", "playbooks", fname), filepath.Join(pbDir, fname))
	}
	for _, sk := range []string{"adversarial-reviewer", "citation-discipline", "openspec-tdd-worker"} {
		copyDirFile(t, filepath.Join("..", "..", "skills", sk, "SKILL.md"), filepath.Join(skillsDir, sk, "SKILL.md"))
	}

	rp, err := config.LoadRuntimeProfiles(profPath, skillsDir)
	if err != nil {
		t.Fatalf("LoadRuntimeProfiles: %v", err)
	}
	pbMap, _, err := playbook.LoadDir(pbDir, rp)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := &config.Config{
		Port:            3090,
		Bind:            "127.0.0.1",
		DataDir:         dataDir,
		SecretsPath:     secPath,
		ProfilesPath:    profPath,
		PlaybooksDir:    pbDir,
		SkillsDir:       skillsDir,
		AgentsDir:       agentsDir,
		CRMMockMode:     true,
		RuntimeProfiles: rp,
	}

	wsMgr := executor.NewWorkspaceManager(dataDir, skillsDir)
	chain := executor.NewFallbackChain(cfg, st, wsMgr, nil)
	inProc := worker.NewInProcessWorker(chain, st)
	wHub := worker.NewRemoteWorkerHub(inProc, st, cfg)
	ev1, ev2 := gate.BuildEvaluators(cfg)
	eng := runtime.NewEngine(runtime.EngineOpts{
		Store:             st,
		Config:            cfg,
		Playbooks:         pbMap,
		Worker:            wHub,
		WorkspaceMgr:      wsMgr,
		CommandGate:       gate.NewCommandGateRunner(),
		Evaluator:         ev1,
		FallbackEvaluator: ev2,
	})
	srv := NewServer(Deps{
		Config:       cfg,
		Store:        st,
		Engine:       eng,
		Chain:        chain,
		WorkerHub:    wHub,
		Playbooks:    pbMap,
		WorkspaceMgr: wsMgr,
	})
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	return srv, httpSrv, secPath
}

func TestSettingsCenterCRUDHotReloadAndProbes(t *testing.T) {
	t.Setenv("TYPESAFE_JEV_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")

	// Mock TypeSafe Jev & OpenAI-compatible provider servers
	mockJev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/systemone" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-1.14.0","answers":{"ping":{"type":"noul","noul":0.97}},"usage":{"prompt_tokens":12}}`))
	}))
	defer mockJev.Close()

	mockOpenAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-openrouter-secret-1234" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad auth"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"anthropic/claude-sonnet-4"}]}`))
	}))
	defer mockOpenAI.Close()

	_, httpSrv, secPath := newSettingsTestServer(t)

	// 1. PUT /api/settings/secrets saves masked keys to 0600 file and hot-reloads env
	saveSecBody, _ := json.Marshal(map[string]any{
		"values": map[string]string{
			"TYPESAFE_JEV_API_KEY": "jev-super-secret-9999",
			"OPENROUTER_API_KEY":   "sk-openrouter-secret-1234",
		},
	})
	req, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/secrets", bytes.NewReader(saveSecBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings/secrets failed: %v status=%v", err, resp.StatusCode)
	}
	rawSecResp, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	// Verify raw secret is NEVER leaked in API response, only masked
	if strings.Contains(string(rawSecResp), "sk-openrouter-secret-1234") || strings.Contains(string(rawSecResp), "jev-super-secret-9999") {
		t.Fatalf("raw secret leaked in /api/settings response: %s", string(rawSecResp))
	}
	if !strings.Contains(string(rawSecResp), "sk-o…1234") {
		t.Fatalf("expected masked OpenRouter secret sk-o…1234, got: %s", string(rawSecResp))
	}
	info, err := os.Stat(secPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 %s, got err=%v perm=%v", secPath, err, info.Mode().Perm())
	}

	// 2. GET /api/settings returns masked secrets + profiles + playbooks + presets
	gResp, err := http.Get(httpSrv.URL + "/api/settings")
	if err != nil || gResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/settings failed: %v", err)
	}
	var settingsPayload struct {
		RuntimeProfiles config.RuntimeProfilesConfig `json:"runtimeProfiles"`
		ProviderPresets []ProviderPreset             `json:"providerPresets"`
	}
	if err := json.NewDecoder(gResp.Body).Decode(&settingsPayload); err != nil {
		t.Fatal(err)
	}
	gResp.Body.Close()
	if len(settingsPayload.ProviderPresets) < 5 {
		t.Fatalf("expected provider presets in /api/settings")
	}

	// 3. Reject deleting profile currently bound to a playbook role
	badRP := settingsPayload.RuntimeProfiles
	badProfiles := make(map[string]config.ProfileConfig, len(badRP.Profiles))
	for k, v := range badRP.Profiles {
		if k != "agy" {
			badProfiles[k] = v
		}
	}
	badRP.Profiles = badProfiles
	badBytes, _ := json.Marshal(badRP)
	breq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/profiles", bytes.NewReader(badBytes))
	breq.Header.Set("Content-Type", "application/json")
	bresp, err := http.DefaultClient.Do(breq)
	if err != nil || bresp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting deletion of profile referenced by playbook, got status=%d err=%v", bresp.StatusCode, err)
	}
	_ = bresp.Body.Close()

	// 4. Add OpenRouter custom profile & point Jev to mock URL, persist atomically
	rp := settingsPayload.RuntimeProfiles
	ev := rp.Evaluators["jev"]
	ev.BaseURL = mockJev.URL
	rp.Evaluators["jev"] = ev
	rp.Profiles["openrouter_sonnet"] = config.ProfileConfig{
		Executor:    "api",
		Provider:    "openai_compatible",
		BaseURL:     mockOpenAI.URL,
		APIKeyEnv:   "OPENROUTER_API_KEY",
		Model:       "anthropic/claude-sonnet-4",
		Permissions: "worktree_coder",
		TimeoutSec:  120,
	}
	rpBytes, _ := json.Marshal(rp)
	preq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/profiles", bytes.NewReader(rpBytes))
	preq.Header.Set("Content-Type", "application/json")
	presp, err := http.DefaultClient.Do(preq)
	if err != nil || presp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings/profiles failed: %v status=%d", err, presp.StatusCode)
	}
	_ = presp.Body.Close()

	// 5. PUT /api/settings/playbooks/project-deal-proposal/roles swaps @ba -> openrouter_sonnet cleanly
	roleBytes, _ := json.Marshal(map[string]any{
		"roles": map[string]string{
			"ba": "openrouter_sonnet",
		},
	})
	rreq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/playbooks/project-deal-proposal/roles", bytes.NewReader(roleBytes))
	rreq.Header.Set("Content-Type", "application/json")
	rresp, err := http.DefaultClient.Do(rreq)
	if err != nil || rresp.StatusCode != http.StatusOK {
		t.Fatalf("PUT playbook roles failed: %v status=%d", err, rresp.StatusCode)
	}
	_ = rresp.Body.Close()

	// 6. POST /api/settings/test probes Jev and OpenRouter profile live!
	for _, probeBody := range []map[string]string{
		{"target": "jev"},
		{"target": "profile", "profileId": "openrouter_sonnet"},
		{"target": "crm"},
	} {
		pb, _ := json.Marshal(probeBody)
		tresp, err := http.Post(httpSrv.URL+"/api/settings/test", "application/json", bytes.NewReader(pb))
		if err != nil || tresp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/settings/test %v failed: %v", probeBody, err)
		}
		var out struct {
			OK      bool   `json:"ok"`
			Message string `json:"message"`
		}
		_ = json.NewDecoder(tresp.Body).Decode(&out)
		tresp.Body.Close()
		if !out.OK {
			t.Fatalf("expected test %v to succeed, got ok=false msg=%q", probeBody, out.Message)
		}
	}
}

func TestGeminiDecisionSettingsProbeAndHotReload(t *testing.T) {
	t.Setenv("TYPESAFE_JEV_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")

	mockGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-goog-api-key") != "AIzaSy-test-secret-5678" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid x-goog-api-key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model":"gemini-decision-2",
			"answers":{"ping":{"type":"noul","noul":0.99,"confidence":0.99}},
			"usage":{"total_input_tokens":24,"total_output_tokens":0}
		}`))
	}))
	defer mockGemini.Close()

	srv, httpSrv, _ := newSettingsTestServer(t)

	// 1. Save GEMINI_API_KEY securely
	secBody, _ := json.Marshal(map[string]any{
		"values": map[string]string{
			"GEMINI_API_KEY": "AIzaSy-test-secret-5678",
		},
	})
	sreq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/secrets", bytes.NewReader(secBody))
	sreq.Header.Set("Content-Type", "application/json")
	sresp, err := http.DefaultClient.Do(sreq)
	if err != nil || sresp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings/secrets failed: %v status=%v", err, sresp.StatusCode)
	}
	rawSec, _ := io.ReadAll(sresp.Body)
	sresp.Body.Close()
	if strings.Contains(string(rawSec), "AIzaSy-test-secret-5678") {
		t.Fatalf("raw GEMINI_API_KEY leaked in /api/settings response")
	}
	if !strings.Contains(string(rawSec), "AIza…5678") {
		t.Fatalf("expected masked GEMINI_API_KEY AIza…5678, got: %s", string(rawSec))
	}

	// 2. Fetch GET /api/settings, switch defaultEvaluator to gemini_decision & point to mock
	gresp, err := http.Get(httpSrv.URL + "/api/settings")
	if err != nil || gresp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/settings failed: %v", err)
	}
	var payload struct {
		RuntimeProfiles config.RuntimeProfilesConfig `json:"runtimeProfiles"`
		ProviderPresets []ProviderPreset             `json:"providerPresets"`
	}
	if err := json.NewDecoder(gresp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	gresp.Body.Close()

	rp := payload.RuntimeProfiles
	gemEv, ok := rp.Evaluators["gemini_decision"]
	if !ok {
		t.Fatalf("expected gemini_decision in default runtimeProfiles evaluators")
	}
	gemEv.BaseURL = mockGemini.URL
	rp.Evaluators["gemini_decision"] = gemEv
	rp.DefaultEvaluator = "gemini_decision"

	rpBytes, _ := json.Marshal(rp)
	preq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/profiles", bytes.NewReader(rpBytes))
	preq.Header.Set("Content-Type", "application/json")
	presp, err := http.DefaultClient.Do(preq)
	if err != nil || presp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings/profiles failed: %v status=%v", err, presp.StatusCode)
	}
	_ = presp.Body.Close()

	// 3. Probe gemini_decision live via /api/settings/test
	probeBody, _ := json.Marshal(map[string]string{"target": "gemini_decision"})
	tresp, err := http.Post(httpSrv.URL+"/api/settings/test", "application/json", bytes.NewReader(probeBody))
	if err != nil || tresp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/settings/test gemini_decision failed: %v", err)
	}
	var probeOut struct {
		OK      bool   `json:"ok"`
		Model   string `json:"model"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(tresp.Body).Decode(&probeOut)
	tresp.Body.Close()
	if !probeOut.OK || probeOut.Model != "gemini-decision-2" {
		t.Fatalf("expected gemini_decision probe OK with gemini-decision-2, got %+v", probeOut)
	}

	// Verify parseAgyModelsOutput handles carriage-return spinners and prioritizes gemini-pro-orchestrator-neon.
	parsedModels := parseAgyModelsOutput("\r\x1b[2K⠋ Fetching available models...\rgemini-4-neon-high             Gemini 4 Neon (High)\ngemini-pro-orchestrator-neon   Orchestrator (Neon)\n")
	if len(parsedModels) != 2 || parsedModels[0].ID != "gemini-pro-orchestrator-neon" {
		t.Fatalf("unexpected parsed agy models: %+v", parsedModels)
	}

	// Verify GET /api/settings returns cliModelCatalog and GET /api/settings/cli-models works.
	cmResp, err := http.Get(httpSrv.URL + "/api/settings/cli-models?executor=agy")
	if err != nil || cmResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/settings/cli-models failed: %v", err)
	}
	var cmOut struct {
		Executor string           `json:"executor"`
		Models   []CLIModelOption `json:"models"`
	}
	_ = json.NewDecoder(cmResp.Body).Decode(&cmOut)
	cmResp.Body.Close()
	if cmOut.Executor != "agy" || len(cmOut.Models) == 0 {
		t.Fatalf("expected non-empty agy models list, got %+v", cmOut)
	}

	// 4. Verify live Engine hot-reloaded primary evaluator to gemini_decision
	cfgSnap := srv.snapshotConfig()
	prim, _, _ := gate.BuildEvaluatorRegistry(cfgSnap)
	if prim.Name() != "gemini_decision" {
		t.Fatalf("expected hot-reloaded primary evaluator gemini_decision, got %s", prim.Name())
	}
}

func TestPlaybookRolePersonaAndSkillsCRUD(t *testing.T) {
	srv, httpSrv, _ := newSettingsTestServer(t)

	// 1. Create a shared skill via PUT /api/settings/skills/security-audit
	skBody, _ := json.Marshal(map[string]string{
		"content": "---\nname: security-audit\ndescription: Threat modeling checklist.\n---\n# Security Audit\n",
	})
	skReq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/skills/security-audit", bytes.NewReader(skBody))
	skReq.Header.Set("Content-Type", "application/json")
	skResp, err := http.DefaultClient.Do(skReq)
	if err != nil || skResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT skill failed: err=%v status=%v", err, skResp.StatusCode)
	}
	skResp.Body.Close()

	// 2. Create a brand new role inside project-deal-proposal with custom Soul, Memory, Skills & Runner
	roleBody, _ := json.Marshal(map[string]any{
		"label":             "Security Auditor",
		"mention":           "@security",
		"profile":           "agy",
		"model":             "gemini-4-carbon-high",
		"skills":            []string{"security-audit", "citation-discipline"},
		"canWriteArtifacts": []string{"security_notes"},
		"soulMd":            "# Security Soul\nChallenge every external integration.",
		"memoryMd":          "## Lessons\nAlways verify SSO claims.",
	})
	roleReq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/playbooks/project-deal-proposal/roles/security_auditor", bytes.NewReader(roleBody))
	roleReq.Header.Set("Content-Type", "application/json")
	roleResp, err := http.DefaultClient.Do(roleReq)
	if err != nil || roleResp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(roleResp.Body)
		t.Fatalf("PUT upsert role failed: err=%v status=%d body=%s", err, roleResp.StatusCode, string(rawErr))
	}
	rawRoleResp, _ := io.ReadAll(roleResp.Body)
	roleResp.Body.Close()

	if !strings.Contains(string(rawRoleResp), "Challenge every external integration.") ||
		!strings.Contains(string(rawRoleResp), `"security-audit"`) ||
		!strings.Contains(string(rawRoleResp), `"gemini-4-carbon-high"`) {
		t.Fatalf("expected saved SOUL, model override and skills in settings response, got: %s", string(rawRoleResp))
	}

	// 3. Deleting attached skill must return 400
	delSkReq, _ := http.NewRequest(http.MethodDelete, httpSrv.URL+"/api/settings/skills/security-audit", nil)
	delSkResp, err := http.DefaultClient.Do(delSkReq)
	if err != nil || delSkResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 blocking delete of attached skill, got status=%d err=%v", delSkResp.StatusCode, err)
	}
	delSkResp.Body.Close()

	// 4. Deleting a stage-referenced role (`ba`) must return 400
	delBaReq, _ := http.NewRequest(http.MethodDelete, httpSrv.URL+"/api/settings/playbooks/project-deal-proposal/roles/ba", nil)
	delBaResp, err := http.DefaultClient.Do(delBaReq)
	if err != nil || delBaResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 blocking delete of referenced role ba, got status=%d err=%v", delBaResp.StatusCode, err)
	}
	delBaResp.Body.Close()

	// 5. Deleting unused role `security_auditor` succeeds and cleans up agents dir; then deleting skill succeeds
	delRoleReq, _ := http.NewRequest(http.MethodDelete, httpSrv.URL+"/api/settings/playbooks/project-deal-proposal/roles/security_auditor", nil)
	delRoleResp, err := http.DefaultClient.Do(delRoleReq)
	if err != nil || delRoleResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting unused role, got status=%d err=%v", delRoleResp.StatusCode, err)
	}
	delRoleResp.Body.Close()

	cfgSnap := srv.snapshotConfig()
	if _, err := os.Stat(filepath.Join(cfgSnap.AgentsDir, "project-deal-proposal", "security_auditor")); !os.IsNotExist(err) {
		t.Fatalf("expected security_auditor persona directory removed, got err=%v", err)
	}

	delSk2Req, _ := http.NewRequest(http.MethodDelete, httpSrv.URL+"/api/settings/skills/security-audit", nil)
	delSk2Resp, err := http.DefaultClient.Do(delSk2Req)
	if err != nil || delSk2Resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting unreferenced skill, got status=%d err=%v", delSk2Resp.StatusCode, err)
	}
	delSk2Resp.Body.Close()
}

func TestStudioPlaybookCRUDHostImportAndLiveMCP(t *testing.T) {
	srv, httpSrv, _ := newSettingsTestServer(t)

	// 1. PUT /api/settings/playbooks/{id} creates a new Playbook & hot-reloads
	pbBody, _ := json.Marshal(map[string]any{
		"name":          "Live MCP Playbook",
		"workspaceMode": "scratch_ro",
		"roles": map[string]any{
			"scout": map[string]any{
				"label":   "Scout",
				"mention": "@scout",
				"profile": "agy",
				"model":   "gemini-4-neon-high",
			},
		},
		"stages": []map[string]any{
			{"id": "scan", "kind": "sequential", "role": "scout", "prompt": "Scan workspace."},
		},
		"personas": map[string]any{
			"scout": map[string]any{"soulMd": "# Scout\nFast triage."},
		},
	})
	pbReq, _ := http.NewRequest(http.MethodPut, httpSrv.URL+"/api/settings/playbooks/live-mcp-pb", bytes.NewReader(pbBody))
	pbReq.Header.Set("Content-Type", "application/json")
	pbResp, err := http.DefaultClient.Do(pbReq)
	if err != nil || pbResp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(pbResp.Body)
		t.Fatalf("PUT /api/settings/playbooks/live-mcp-pb failed: err=%v status=%d body=%s", err, pbResp.StatusCode, string(rawErr))
	}
	pbResp.Body.Close()

	// 2. Import a host skill via POST /api/settings/skills/import-host
	hostSkillDir := filepath.Join(t.TempDir(), "custom-host-skill")
	_ = os.MkdirAll(hostSkillDir, 0o755)
	_ = os.WriteFile(filepath.Join(hostSkillDir, "SKILL.md"), []byte("---\nname: custom-host-skill\ndescription: Imported from host\n---\n# Host\n"), 0o644)

	impBody, _ := json.Marshal(map[string]any{
		"slug":         "custom-host-skill",
		"sourcePath":   hostSkillDir,
		"scope":        "shared",
		"playbookId":   "live-mcp-pb",
		"roleId":       "scout",
		"attachToRole": true,
	})
	impReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/settings/skills/import-host", bytes.NewReader(impBody))
	impReq.Header.Set("Content-Type", "application/json")
	impResp, err := http.DefaultClient.Do(impReq)
	if err != nil || impResp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(impResp.Body)
		t.Fatalf("POST import-host failed: err=%v status=%d body=%s", err, impResp.StatusCode, string(rawErr))
	}
	impResp.Body.Close()

	// 3. Call live POST /mcp to update @scout model -> must hot-reload GET /api/settings immediately
	mcpBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "workmesh_upsert_role",
			"arguments": map[string]any{
				"playbookId": "live-mcp-pb",
				"roleId":     "scout",
				"model":      "gemini-4-carbon-high",
			},
		},
	})
	mcpReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/mcp", bytes.NewReader(mcpBody))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpResp, err := http.DefaultClient.Do(mcpReq)
	if err != nil || mcpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /mcp failed: err=%v status=%d", err, mcpResp.StatusCode)
	}
	mcpResp.Body.Close()

	// Reload endpoint also works cleanly
	relResp, err := http.Post(httpSrv.URL+"/api/settings/reload", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil || relResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/settings/reload failed: err=%v status=%v", err, relResp.StatusCode)
	}
	rawSettings, _ := io.ReadAll(relResp.Body)
	relResp.Body.Close()
	if !strings.Contains(string(rawSettings), "gemini-4-carbon-high") || !strings.Contains(string(rawSettings), "custom-host-skill") {
		t.Fatalf("expected MCP update + imported host skill live in /api/settings, got: %s", string(rawSettings))
	}

	// 4. DELETE /api/settings/playbooks/{id}
	delReq, _ := http.NewRequest(http.MethodDelete, httpSrv.URL+"/api/settings/playbooks/live-mcp-pb", nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE playbook failed: err=%v status=%d", err, delResp.StatusCode)
	}
	delResp.Body.Close()
	if _, ok := srv.getPlaybook("live-mcp-pb"); ok {
		t.Fatalf("expected live-mcp-pb removed after DELETE")
	}

	// 5. POST /api/settings/sync-host-runners returns mcpUrl & synced runners
	syncReqBody := bytes.NewReader([]byte(`{"runners":["agy","omp"],"removeUnready":false,"rebindPlaybooks":true}`))
	syncResp, err := http.Post(httpSrv.URL+"/api/settings/sync-host-runners", "application/json", syncReqBody)
	if err != nil || syncResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/settings/sync-host-runners failed: err=%v status=%v", err, syncResp.StatusCode)
	}
	rawSync, _ := io.ReadAll(syncResp.Body)
	syncResp.Body.Close()
	if !strings.Contains(string(rawSync), `"mcpUrl"`) || !strings.Contains(string(rawSync), `"syncedRunners"`) {
		t.Fatalf("unexpected sync-host-runners payload: %s", string(rawSync))
	}
}
