package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"workmesh/internal/config"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
)

type CLIModelOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func defaultCLIModelCatalog() map[string][]CLIModelOption {
	return map[string][]CLIModelOption{
		"agy": {
			{ID: "gemini-pro-orchestrator-neon", Label: "Orchestrator (Neon) [Default]"},
			{ID: "gemini-pro-orchestrator", Label: "Orchestrator (Carbon)"},
			{ID: "gemini-pro-orchestrator-argon", Label: "Orchestrator (Argon)"},
			{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
			{ID: "gemini-4-neon-xhigh", Label: "Gemini 4 Neon (XHigh)"},
			{ID: "gemini-4-neon-medium", Label: "Gemini 4 Neon (Medium)"},
			{ID: "gemini-4-neon-low", Label: "Gemini 4 Neon (Low)"},
			{ID: "gemini-4-carbon-high", Label: "Gemini 4 Carbon (High)"},
			{ID: "gemini-4-carbon-medium", Label: "Gemini 4 Carbon (Medium)"},
			{ID: "gemini-4-carbon-low", Label: "Gemini 4 Carbon (Low)"},
			{ID: "gemini-4-hydrogen-medium", Label: "Gemini 4 Hydrogen (Medium)"},
			{ID: "gemini-4-hydrogen-high", Label: "Gemini 4 Hydrogen (High)"},
			{ID: "gemini-4-hydrogen-xhigh", Label: "Gemini 4 Hydrogen (XHigh)"},
			{ID: "gemini-4-hydrogen-low", Label: "Gemini 4 Hydrogen (Low)"},
			{ID: "claude-sonnet-5-5-high", Label: "Claude Sonnet 5.5 (High)"},
			{ID: "claude-sonnet-5-5-medium", Label: "Claude Sonnet 5.5 (Medium)"},
			{ID: "claude-sonnet-5-5-low", Label: "Claude Sonnet 5.5 (Low)"},
			{ID: "claude-opus-5-5-high", Label: "Claude Opus 5.5 (High)"},
			{ID: "claude-opus-5-5-medium", Label: "Claude Opus 5.5 (Medium)"},
			{ID: "claude-opus-5-5-low", Label: "Claude Opus 5.5 (Low)"},
		},
	}
}

type ProviderPreset struct {
	Key         string `json:"key"`
	ProfileID   string `json:"profileId"`
	Label       string `json:"label"`
	Executor    string `json:"executor"`
	Provider    string `json:"provider,omitempty"`
	BaseURL     string `json:"baseUrl,omitempty"`
	APIKeyEnv   string `json:"apiKeyEnv,omitempty"`
	Model       string `json:"model,omitempty"`
	Permissions string `json:"permissions"`
	TimeoutSec  int    `json:"timeoutSec"`
}

func defaultProviderPresets() []ProviderPreset {
	return []ProviderPreset{
		{
			Key:         "deepseek",
			ProfileID:   "deepseek_custom",
			Label:       "DeepSeek (Chat / Reasoner)",
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://api.deepseek.com/v1",
			APIKeyEnv:   "DEEPSEEK_API_KEY",
			Model:       "deepseek-chat",
			Permissions: "read_only_scratch",
			TimeoutSec:  300,
		},
		{
			Key:         "gemini_flash",
			ProfileID:   "gemini_flash",
			Label:       "Google Gemini Flash (OpenAI-Compatible)",
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://generativelanguage.googleapis.com/v1beta/openai",
			APIKeyEnv:   "GEMINI_API_KEY",
			Model:       "gemini-2.5-flash",
			Permissions: "read_only_scratch",
			TimeoutSec:  300,
		},
		{
			Key:         "openrouter",
			ProfileID:   "openrouter_sonnet",
			Label:       "OpenRouter (Claude / Gemini / Qwen)",
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://openrouter.ai/api/v1",
			APIKeyEnv:   "OPENROUTER_API_KEY",
			Model:       "anthropic/claude-sonnet-4",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		},
		{
			Key:         "openai",
			ProfileID:   "openai_gpt",
			Label:       "OpenAI Official",
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://api.openai.com/v1",
			APIKeyEnv:   "OPENAI_API_KEY",
			Model:       "gpt-4.1",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		},
		{
			Key:         "anthropic",
			ProfileID:   "anthropic_sonnet",
			Label:       "Anthropic Official (/v1/messages)",
			Executor:    "api",
			Provider:    "anthropic",
			BaseURL:     "https://api.anthropic.com",
			APIKeyEnv:   "ANTHROPIC_API_KEY",
			Model:       "claude-sonnet-4-20250514",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		},
		{
			Key:         "newapi",
			ProfileID:   "newapi_gateway",
			Label:       "New-API / LiteLLM / Custom Proxy",
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "http://127.0.0.1:3000/v1",
			APIKeyEnv:   "CUSTOM_OPENAI_API_KEY",
			Model:       "deepseek-chat",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		},
		{
			Key:         "ollama",
			ProfileID:   "ollama_local",
			Label:       "Ollama Local (OpenAI-Compatible)",
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "http://127.0.0.1:11434/v1",
			APIKeyEnv:   "CUSTOM_OPENAI_API_KEY",
			Model:       "qwen2.5-coder:32b",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		},
	}
}

func (s *Server) buildSettingsPayload() map[string]any {
	cfg := s.snapshotConfig()
	_, pbList := s.snapshotPlaybooks()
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
	if pbList == nil {
		pbList = []playbook.Playbook{}
	}
	personasByPB := make(map[string]map[string]playbook.RolePersona, len(pbList))
	for _, pb := range pbList {
		roleMap := make(map[string]playbook.RolePersona, len(pb.Roles))
		for roleID, role := range pb.Roles {
			roleMap[roleID] = playbook.LoadRolePersona(cfg.AgentsDir, pb.ID, roleID, role)
		}
		personasByPB[pb.ID] = roleMap
	}
	skillsCatalog := playbook.ListSkills(cfg.SkillsDir)
	hostSkills := playbook.DiscoverHostSkills()
	runnerStatus := config.EvaluateAllRunners(rp)
	detectedHostCLIs := config.DiscoverHostCLIs()
	port := cfg.Port
	if port <= 0 {
		port = 3090
	}
	payload := map[string]any{
		"settings":         config.BuildSettingsStatuses(cfg),
		"runtimeProfiles":  rp,
		"runnerStatus":     runnerStatus,
		"detectedHostCLIs": detectedHostCLIs,
		"playbooks":        pbList,
		"providerPresets":  defaultProviderPresets(),
		"cliModelCatalog":  defaultCLIModelCatalog(),
		"skillsCatalog":    skillsCatalog,
		"hostSkills":       hostSkills,
		"playbookPersonas": personasByPB,
		"agentsDir":        cfg.AgentsDir,
		"secretsPath":      cfg.SecretsPath,
		"profilesPath":     cfg.ProfilesPath,
		"mcpUrl":           fmt.Sprintf("http://127.0.0.1:%d/mcp", port),
	}
	if cfg.Tailscale && strings.TrimSpace(cfg.TailscaleIP) != "" {
		payload["tailscaleMcpUrl"] = fmt.Sprintf("http://%s:%d/mcp", strings.TrimSpace(cfg.TailscaleIP), port)
	}
	return payload
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.buildSettingsPayload())
}

func (s *Server) handleListCLIModels(w http.ResponseWriter, r *http.Request) {
	executor := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("executor")))
	writeJSON(w, http.StatusOK, s.listCLIModelCatalog(r.Context(), executor))
}

func (s *Server) listCLIModelCatalog(ctx context.Context, executor string) map[string]any {
	executor = strings.ToLower(strings.TrimSpace(executor))
	if executor == "" {
		executor = "agy"
	}
	fallback := defaultCLIModelCatalog()[executor]
	if fallback == nil {
		fallback = []CLIModelOption{}
	}
	if executor != "agy" {
		return map[string]any{
			"executor": executor,
			"source":   "catalog",
			"models":   fallback,
		}
	}

	cfg := s.snapshotConfig()
	explicitBin := ""
	if cfg != nil {
		for _, prof := range cfg.RuntimeProfiles.Profiles {
			if prof.Executor == "agy" && strings.TrimSpace(prof.Binary) != "" {
				explicitBin = strings.TrimSpace(prof.Binary)
				break
			}
		}
	}
	check := config.CheckBinary("agy", explicitBin, false, "agy")
	if !check.Available {
		return map[string]any{
			"executor": "agy",
			"source":   "catalog",
			"models":   fallback,
		}
	}

	cCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cCtx, check.Path, "models").CombinedOutput()
	if err != nil {
		return map[string]any{
			"executor": "agy",
			"source":   "catalog",
			"models":   fallback,
		}
	}
	parsed := parseAgyModelsOutput(string(out))
	if len(parsed) == 0 {
		return map[string]any{
			"executor": "agy",
			"source":   "catalog",
			"models":   fallback,
		}
	}
	return map[string]any{
		"executor": "agy",
		"source":   "live",
		"models":   parsed,
	}
}

func parseAgyModelsOutput(raw string) []CLIModelOption {
	clean := ansiEscapeRe.ReplaceAllString(raw, "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	seen := make(map[string]bool)
	var models []CLIModelOption
	for _, rawLine := range strings.Split(clean, "\n") {
		// Carriage-return spinner updates precede the actual first model row on the same line.
		parts := strings.Split(rawLine, "\r")
		line := strings.TrimSpace(parts[len(parts)-1])
		if line == "" || strings.Contains(line, "Fetching available models") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		id := strings.TrimSpace(fields[0])
		if id == "" || seen[id] || (!strings.Contains(id, "-") && !strings.Contains(id, ".")) {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(strings.Join(fields[1:], " "))
		if id == "gemini-pro-orchestrator-neon" && !strings.Contains(label, "Default") {
			label += " [Default]"
		}
		models = append(models, CLIModelOption{ID: id, Label: label})
	}
	// Put gemini-pro-orchestrator-neon first if returned by CLI.
	for i, m := range models {
		if m.ID == "gemini-pro-orchestrator-neon" && i > 0 {
			models = append([]CLIModelOption{m}, append(models[:i], models[i+1:]...)...)
			break
		}
	}
	return models
}

func (s *Server) handleSaveSecrets(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Values    map[string]string `json:"values"`
		ClearKeys []string          `json:"clearKeys"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	cfg := s.snapshotConfig()
	secPath := strings.TrimSpace(cfg.SecretsPath)
	if secPath == "" {
		dataDir := strings.TrimSpace(cfg.DataDir)
		if dataDir == "" {
			dataDir = "data"
		}
		secPath = filepath.Join(dataDir, "secrets.env")
		s.cfgMu.Lock()
		if s.cfg != nil {
			s.cfg.SecretsPath = secPath
		}
		s.cfgMu.Unlock()
	}

	if err := config.SaveSecretsFile(secPath, body.Values, body.ClearKeys); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.ReloadRuntime(nil, nil); err != nil {
		writeError(w, http.StatusInternalServerError, "saved secrets but reload failed: "+err.Error())
		return
	}

	payload := s.buildSettingsPayload()
	payload["health"] = s.snapshotConfig().BuildHealthReport(true)
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleSaveProfiles(w http.ResponseWriter, r *http.Request) {
	var rp config.RuntimeProfilesConfig
	if err := decodeJSONBody(r, &rp, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	rp.DefaultEvaluator = strings.TrimSpace(rp.DefaultEvaluator)
	if rp.Evaluators == nil {
		rp.Evaluators = map[string]config.EvaluatorConfig{}
	}
	if rp.PermissionPresets == nil {
		rp.PermissionPresets = map[string]config.PermissionPreset{}
	}
	if rp.Profiles == nil {
		rp.Profiles = map[string]config.ProfileConfig{}
	}

	cfg := s.snapshotConfig()
	if err := config.ValidateRuntimeProfiles(rp, cfg.SkillsDir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Verify all loaded playbooks remain valid (blocks deleting a profile currently bound to a role).
	_, pbList := s.snapshotPlaybooks()
	for _, pb := range pbList {
		if err := playbook.Validate(pb, rp); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("playbook %q conflict: %v", pb.ID, err))
			return
		}
	}

	if strings.TrimSpace(cfg.ProfilesPath) != "" {
		if err := config.SaveRuntimeProfiles(cfg.ProfilesPath, rp, cfg.SkillsDir); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := s.ReloadRuntime(&rp, nil); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	payload := s.buildSettingsPayload()
	payload["health"] = s.snapshotConfig().BuildHealthReport(true)
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleUpdatePlaybookRoles(w http.ResponseWriter, r *http.Request) {
	playbookID := r.PathValue("id")
	pb, ok := s.getPlaybook(playbookID)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", playbookID))
		return
	}

	var body struct {
		Roles        map[string]string `json:"roles"`
		RoleProfiles map[string]string `json:"roleProfiles"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	updates := body.Roles
	if len(updates) == 0 {
		updates = body.RoleProfiles
	}
	if len(updates) == 0 {
		writeError(w, http.StatusBadRequest, "roles map is required")
		return
	}

	cfg := s.snapshotConfig()

	// Deep copy roles map cleanly
	nextRoles := make(map[string]playbook.Role, len(pb.Roles))
	for k, v := range pb.Roles {
		nextRoles[k] = v
	}
	for roleID, profID := range updates {
		role, exists := nextRoles[roleID]
		if !exists {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown role %q in playbook %q", roleID, playbookID))
			return
		}
		trimmedProf := strings.TrimSpace(profID)
		oldProf := cfg.RuntimeProfiles.Profiles[role.Profile]
		newProf := cfg.RuntimeProfiles.Profiles[trimmedProf]
		if oldProf.Executor != "" && newProf.Executor != "" && !strings.EqualFold(oldProf.Executor, newProf.Executor) {
			role.Model = ""
		}
		role.Profile = trimmedProf
		nextRoles[roleID] = role
	}
	pb.Roles = nextRoles

	if status, err := s.savePlaybookAndReload(cfg, pb); err != nil {
		writeError(w, status, err.Error())
		return
	}

	resp := s.buildSettingsPayload()
	resp["playbook"] = pb
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) savePlaybookAndReload(cfg *config.Config, pb playbook.Playbook) (int, error) {
	if err := playbook.Validate(pb, cfg.RuntimeProfiles); err != nil {
		return http.StatusBadRequest, err
	}
	if strings.TrimSpace(cfg.PlaybooksDir) != "" {
		if path, ferr := playbook.FindPlaybookPath(cfg.PlaybooksDir, pb.ID); ferr == nil {
			if serr := playbook.SaveFile(path, pb, cfg.RuntimeProfiles); serr != nil {
				return http.StatusInternalServerError, serr
			}
		}
	}
	if err := s.ReloadRuntime(nil, &pb); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusOK, nil
}

func (s *Server) handleUpsertPlaybookRole(w http.ResponseWriter, r *http.Request) {
	playbookID := r.PathValue("id")
	roleID := strings.TrimSpace(r.PathValue("roleId"))
	pb, ok := s.getPlaybook(playbookID)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", playbookID))
		return
	}
	if err := playbook.ValidateSlug(roleID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var body struct {
		Label             string   `json:"label"`
		Mention           string   `json:"mention"`
		Profile           string   `json:"profile"`
		Model             string   `json:"model"`
		Skills            []string `json:"skills"`
		CanWriteArtifacts []string `json:"canWriteArtifacts"`
		SoulMD            string   `json:"soulMd"`
		MemoryMD          string   `json:"memoryMd"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	cfg := s.snapshotConfig()
	profID := strings.TrimSpace(body.Profile)
	if profID == "" {
		writeError(w, http.StatusBadRequest, "runner profile is required")
		return
	}
	if _, exists := cfg.RuntimeProfiles.Profiles[profID]; !exists {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown runner profile %q", profID))
		return
	}

	var cleanSkills []string
	seenSkill := make(map[string]bool)
	for _, sk := range body.Skills {
		trimmed := strings.TrimSpace(sk)
		if trimmed == "" || seenSkill[trimmed] {
			continue
		}
		if err := playbook.ValidateSlug(trimmed); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		seenSkill[trimmed] = true
		cleanSkills = append(cleanSkills, trimmed)
	}

	mention := strings.TrimSpace(body.Mention)
	if mention == "" {
		mention = "@" + roleID
	} else if !strings.HasPrefix(mention, "@") {
		mention = "@" + mention
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = roleID
	}

	var cleanArtifacts []string
	for _, art := range body.CanWriteArtifacts {
		if t := strings.TrimSpace(art); t != "" {
			cleanArtifacts = append(cleanArtifacts, t)
		}
	}

	nextRoles := make(map[string]playbook.Role, len(pb.Roles)+1)
	for k, v := range pb.Roles {
		nextRoles[k] = v
	}
	nextRoles[roleID] = playbook.Role{
		Label:             label,
		Mention:           mention,
		Profile:           profID,
		Model:             strings.TrimSpace(body.Model),
		Skills:            cleanSkills,
		CanWriteArtifacts: cleanArtifacts,
	}
	pb.Roles = nextRoles

	if err := playbook.Validate(pb, cfg.RuntimeProfiles); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(cfg.AgentsDir) != "" {
		if err := playbook.SaveRolePersona(cfg.AgentsDir, pb.ID, roleID, body.SoulMD, body.MemoryMD); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if status, err := s.savePlaybookAndReload(cfg, pb); err != nil {
		writeError(w, status, err.Error())
		return
	}

	resp := s.buildSettingsPayload()
	resp["playbook"] = pb
	resp["role"] = playbook.LoadRolePersona(cfg.AgentsDir, pb.ID, roleID, pb.Roles[roleID])
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeletePlaybookRole(w http.ResponseWriter, r *http.Request) {
	playbookID := r.PathValue("id")
	roleID := strings.TrimSpace(r.PathValue("roleId"))
	pb, ok := s.getPlaybook(playbookID)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", playbookID))
		return
	}
	if _, exists := pb.Roles[roleID]; !exists {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown role %q in playbook %q", roleID, playbookID))
		return
	}

	nextRoles := make(map[string]playbook.Role, len(pb.Roles))
	for k, v := range pb.Roles {
		if k != roleID {
			nextRoles[k] = v
		}
	}
	pb.Roles = nextRoles

	cfg := s.snapshotConfig()
	if status, err := s.savePlaybookAndReload(cfg, pb); err != nil {
		writeError(w, status, err.Error())
		return
	}
	if strings.TrimSpace(cfg.AgentsDir) != "" {
		_ = playbook.DeleteRolePersonaDir(cfg.AgentsDir, pb.ID, roleID)
	}

	resp := s.buildSettingsPayload()
	resp["playbook"] = pb
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSaveSkill(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	if err := playbook.ValidateSlug(slug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Content    string `json:"content"`
		PlaybookID string `json:"playbookId"`
		RoleID     string `json:"roleId"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	cfg := s.snapshotConfig()
	pbID := strings.TrimSpace(body.PlaybookID)
	roleID := strings.TrimSpace(body.RoleID)
	if pbID != "" && roleID != "" {
		pb, ok := s.getPlaybook(pbID)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", pbID))
			return
		}
		if _, exists := pb.Roles[roleID]; !exists {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown role %q in playbook %q", roleID, pbID))
			return
		}
		if err := playbook.SaveRoleLocalSkill(cfg.AgentsDir, pbID, roleID, slug, body.Content); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		if err := playbook.SaveSkill(cfg.SkillsDir, slug, body.Content); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, s.buildSettingsPayload())
}

func (s *Server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	if err := playbook.ValidateSlug(slug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.snapshotConfig()
	pbID := strings.TrimSpace(r.URL.Query().Get("playbookId"))
	roleID := strings.TrimSpace(r.URL.Query().Get("roleId"))
	if pbID != "" && roleID != "" {
		roleDir, err := playbook.RoleDir(cfg.AgentsDir, pbID, roleID)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := playbook.DeleteSkill(filepath.Join(roleDir, "skills"), slug); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.buildSettingsPayload())
		return
	}

	_, pbList := s.snapshotPlaybooks()
	for _, pb := range pbList {
		for rID, role := range pb.Roles {
			for _, sk := range role.Skills {
				if sk == slug {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("skill %q is attached to %s/@%s; detach it before deleting", slug, pb.ID, rID))
					return
				}
			}
		}
	}
	for profID, prof := range cfg.RuntimeProfiles.Profiles {
		for _, sk := range prof.Skills {
			if sk == slug {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("skill %q is referenced by runner %q", slug, profID))
				return
			}
		}
	}
	if err := playbook.DeleteSkill(cfg.SkillsDir, slug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.buildSettingsPayload())
}

func (s *Server) handleReloadSettings(w http.ResponseWriter, _ *http.Request) {
	if err := s.ReloadRuntime(nil, nil); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	payload := s.buildSettingsPayload()
	payload["health"] = s.snapshotConfig().BuildHealthReport(true)
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleSyncHostRunners(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Runners         []string `json:"runners"`
		RemoveUnready   *bool    `json:"removeUnready"`
		RebindPlaybooks *bool    `json:"rebindPlaybooks"`
	}
	rawBody, _ := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if len(bytes.TrimSpace(rawBody)) > 0 {
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json body")
			return
		}
	}

	removeUnready := true
	if req.RemoveUnready != nil {
		removeUnready = *req.RemoveUnready
	}
	rebindPlaybooks := true
	if req.RebindPlaybooks != nil {
		rebindPlaybooks = *req.RebindPlaybooks
	}

	selected := req.Runners
	if len(selected) == 0 {
		for _, cand := range config.DiscoverHostCandidates() {
			if cand.Ready && cand.ProfileID != "" {
				selected = append(selected, cand.ProfileID)
			}
		}
	}

	cfg := s.snapshotConfig()
	synced, report, err := config.SyncRuntimeProfiles(cfg.RuntimeProfiles, selected, removeUnready)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := config.SaveRuntimeProfiles(cfg.ProfilesPath, synced, cfg.SkillsDir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var rebound []playbook.ReboundRole
	if rebindPlaybooks {
		rebound, err = playbook.RebindOrphanedRoles(cfg.PlaybooksDir, synced)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if err := s.ReloadRuntime(nil, nil); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	payload := s.buildSettingsPayload()
	payload["syncedRunners"] = report.Active
	payload["added"] = report.Added
	payload["kept"] = report.Kept
	payload["removed"] = report.Removed
	payload["reboundRoles"] = rebound
	payload["health"] = s.snapshotConfig().BuildHealthReport(true)
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleUpsertPlaybook(w http.ResponseWriter, r *http.Request) {
	playbookID := strings.TrimSpace(r.PathValue("id"))
	if err := playbook.ValidateSlug(playbookID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var body struct {
		Name            string                   `json:"name"`
		WorkspaceMode   string                   `json:"workspaceMode"`
		EvidenceProfile string                   `json:"evidenceProfile"`
		Batch           *playbook.BatchConfig    `json:"batch"`
		Roles           map[string]playbook.Role `json:"roles"`
		Stages          []playbook.Stage         `json:"stages"`
		YAML            string                   `json:"yaml"`
		Personas        map[string]struct {
			SoulMD   *string `json:"soulMd"`
			MemoryMD *string `json:"memoryMd"`
		} `json:"personas"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	var pb playbook.Playbook
	if strings.TrimSpace(body.YAML) != "" {
		if err := yaml.Unmarshal([]byte(body.YAML), &pb); err != nil {
			writeError(w, http.StatusBadRequest, "invalid playbook YAML: "+err.Error())
			return
		}
		if pb.ID == "" {
			pb.ID = playbookID
		} else if pb.ID != playbookID {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("path id %q does not match YAML id %q", playbookID, pb.ID))
			return
		}
	} else {
		pb = playbook.Playbook{
			ID:              playbookID,
			Name:            firstNonEmpty(body.Name, playbookID),
			WorkspaceMode:   strings.TrimSpace(body.WorkspaceMode),
			EvidenceProfile: strings.TrimSpace(body.EvidenceProfile),
			Batch:           body.Batch,
			Roles:           body.Roles,
			Stages:          body.Stages,
		}
	}

	for rID, role := range pb.Roles {
		if err := playbook.ValidateSlug(rID); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(role.Label) == "" {
			role.Label = rID
		}
		if strings.TrimSpace(role.Mention) == "" {
			role.Mention = "@" + rID
		} else if !strings.HasPrefix(role.Mention, "@") {
			role.Mention = "@" + role.Mention
		}
		for _, sk := range role.Skills {
			if err := playbook.ValidateSlug(sk); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		pb.Roles[rID] = role
	}

	cfg := s.snapshotConfig()
	if err := playbook.Validate(pb, cfg.RuntimeProfiles); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if strings.TrimSpace(cfg.PlaybooksDir) != "" {
		targetPath, err := playbook.FindPlaybookPath(cfg.PlaybooksDir, pb.ID)
		if err != nil {
			targetPath = filepath.Join(cfg.PlaybooksDir, pb.ID+".yaml")
		}
		if err := playbook.SaveFile(targetPath, pb, cfg.RuntimeProfiles); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	if strings.TrimSpace(cfg.AgentsDir) != "" {
		for rID, role := range pb.Roles {
			existing := playbook.LoadRolePersona(cfg.AgentsDir, pb.ID, rID, role)
			pIn, has := body.Personas[rID]
			if has {
				soul := existing.SoulMD
				mem := existing.MemoryMD
				if pIn.SoulMD != nil {
					soul = *pIn.SoulMD
				}
				if pIn.MemoryMD != nil {
					mem = *pIn.MemoryMD
				}
				if err := playbook.SaveRolePersona(cfg.AgentsDir, pb.ID, rID, soul, mem); err != nil {
					writeError(w, http.StatusInternalServerError, err.Error())
					return
				}
			} else if strings.TrimSpace(existing.SoulMD) == "" {
				defaultSoul := fmt.Sprintf("# %s (%s)\n\nPlaybook `%s` role `%s`.\n", role.Label, role.Mention, pb.ID, rID)
				defaultMem := existing.MemoryMD
				if strings.TrimSpace(defaultMem) == "" {
					defaultMem = "## Durable Decisions & Lessons\n"
				}
				_ = playbook.SaveRolePersona(cfg.AgentsDir, pb.ID, rID, defaultSoul, defaultMem)
			}
		}
	}

	if err := s.ReloadRuntime(nil, &pb); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp := s.buildSettingsPayload()
	resp["playbook"] = pb
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeletePlaybook(w http.ResponseWriter, r *http.Request) {
	playbookID := strings.TrimSpace(r.PathValue("id"))
	if err := playbook.ValidateSlug(playbookID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, ok := s.getPlaybook(playbookID); !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", playbookID))
		return
	}

	cfg := s.snapshotConfig()
	if strings.TrimSpace(cfg.PlaybooksDir) != "" {
		if err := playbook.DeleteFile(cfg.PlaybooksDir, playbookID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if strings.TrimSpace(cfg.AgentsDir) != "" {
		_ = os.RemoveAll(filepath.Join(cfg.AgentsDir, playbookID))
	}
	if err := s.ReloadRuntime(nil, nil); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.buildSettingsPayload())
}

func (s *Server) handleImportHostSkill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Slug         string `json:"slug"`
		SourcePath   string `json:"sourcePath"`
		Scope        string `json:"scope"`
		PlaybookID   string `json:"playbookId"`
		RoleID       string `json:"roleId"`
		AttachToRole bool   `json:"attachToRole"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	slug := strings.TrimSpace(body.Slug)
	if err := playbook.ValidateSlug(slug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	cfg := s.snapshotConfig()
	pbID := strings.TrimSpace(body.PlaybookID)
	roleID := strings.TrimSpace(body.RoleID)
	scope := strings.ToLower(strings.TrimSpace(body.Scope))
	if scope == "" {
		if pbID != "" && roleID != "" && !body.AttachToRole {
			scope = "role"
		} else {
			scope = "shared"
		}
	}

	targetPB, targetRole := "", ""
	if scope == "role" {
		if pbID == "" || roleID == "" {
			writeError(w, http.StatusBadRequest, "playbookId and roleId are required when scope=role")
			return
		}
		pb, ok := s.getPlaybook(pbID)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", pbID))
			return
		}
		if _, exists := pb.Roles[roleID]; !exists {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown role %q in playbook %q", roleID, pbID))
			return
		}
		targetPB, targetRole = pbID, roleID
	}

	doc, err := playbook.ImportHostSkill(cfg.SkillsDir, cfg.AgentsDir, targetPB, targetRole, slug, body.SourcePath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if body.AttachToRole && pbID != "" && roleID != "" {
		pb, ok := s.getPlaybook(pbID)
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown playbook %q", pbID))
			return
		}
		role, exists := pb.Roles[roleID]
		if !exists {
			writeError(w, http.StatusNotFound, fmt.Sprintf("unknown role %q in playbook %q", roleID, pbID))
			return
		}
		already := false
		for _, sk := range role.Skills {
			if sk == slug {
				already = true
				break
			}
		}
		if !already {
			nextRoles := make(map[string]playbook.Role, len(pb.Roles))
			for k, v := range pb.Roles {
				nextRoles[k] = v
			}
			role.Skills = append(append([]string(nil), role.Skills...), slug)
			nextRoles[roleID] = role
			pb.Roles = nextRoles
			if status, serr := s.savePlaybookAndReload(cfg, pb); serr != nil {
				writeError(w, status, serr.Error())
				return
			}
		}
	}

	resp := s.buildSettingsPayload()
	resp["skill"] = doc
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTestSetting(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Target    string `json:"target"` // jev | profile | crm | github | mework
		ProfileID string `json:"profileId"`
	}
	if err := decodeJSONBody(r, &body, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	target := strings.ToLower(strings.TrimSpace(body.Target))
	cfg := s.snapshotConfig()
	start := time.Now()

	switch target {
	case "jev", "gemini_decision":
		writeJSON(w, http.StatusOK, probeSystem1Evaluator(r.Context(), cfg, target, start))

	case "profile":
		profID := strings.TrimSpace(body.ProfileID)
		prof, ok := cfg.RuntimeProfiles.Profiles[profID]
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown profile %q", profID))
			return
		}
		if prof.Executor == "api" {
			ok, detail, msg := probeAPIProfile(r.Context(), prof)
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        ok,
				"target":    "profile",
				"profileId": profID,
				"latencyMs": time.Since(start).Milliseconds(),
				"detail":    detail,
				"message":   msg,
			})
			return
		}
		check := config.CheckBinary(prof.Executor, prof.Binary, false, profID)
		if !check.Available {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"target":    "profile",
				"profileId": profID,
				"latencyMs": time.Since(start).Milliseconds(),
				"message":   fmt.Sprintf("Binary not found: %s", firstNonEmpty(prof.Binary, prof.Executor)),
			})
			return
		}
		pCtx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		out, err := exec.CommandContext(pCtx, check.Path, "--version").CombinedOutput()
		verLine := strings.TrimSpace(strings.Split(strings.TrimSpace(string(out)), "\n")[0])
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        true,
				"target":    "profile",
				"profileId": profID,
				"latencyMs": time.Since(start).Milliseconds(),
				"detail":    check.Path,
				"message":   fmt.Sprintf("Binary exists at %s (--version returned: %v)", check.Path, err),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"target":    "profile",
			"profileId": profID,
			"latencyMs": time.Since(start).Milliseconds(),
			"detail":    check.Path,
			"message":   fmt.Sprintf("CLI ready (%s): %s", check.Path, firstNonEmpty(verLine, "ok")),
		})

	case "crm":
		_, _, crmAdp, _, _, _ := s.snapshotAdapters()
		deals, err := crmAdp.ListDeals(r.Context())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"target":    "crm",
				"latencyMs": time.Since(start).Milliseconds(),
				"message":   err.Error(),
			})
			return
		}
		mode := "live"
		if crmAdp.MockMode {
			mode = "mock"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"target":    "crm",
			"latencyMs": time.Since(start).Milliseconds(),
			"message":   fmt.Sprintf("CRM %s mode OK — %d deal(s) available", mode, len(deals)),
		})

	case "github":
		ghCheck := config.CheckBinary("gh", "", false, "gh")
		hasToken := strings.TrimSpace(cfg.GitHubToken) != "" || strings.TrimSpace(os.Getenv("GITHUB_TOKEN")) != ""
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        ghCheck.Available || hasToken,
			"target":    "github",
			"latencyMs": time.Since(start).Milliseconds(),
			"message":   fmt.Sprintf("gh CLI=%v (%s), GITHUB_TOKEN set=%v", ghCheck.Available, ghCheck.Path, hasToken),
		})

	case "mework":
		_, _, _, _, mwAdp, _ := s.snapshotAdapters()
		if mwAdp == nil || !mwAdp.IsConfigured() {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"target":    "mework",
				"latencyMs": time.Since(start).Milliseconds(),
				"message":   "WORKMESH_MEWORK_URL is not configured",
			})
			return
		}
		pCtx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(pCtx, http.MethodGet, strings.TrimRight(cfg.MeworkURL, "/")+"/health", nil)
		resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":        false,
				"target":    "mework",
				"latencyMs": time.Since(start).Milliseconds(),
				"message":   err.Error(),
			})
			return
		}
		_ = resp.Body.Close()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        resp.StatusCode < 500,
			"target":    "mework",
			"latencyMs": time.Since(start).Milliseconds(),
			"message":   fmt.Sprintf("Mework responded HTTP %d from %s", resp.StatusCode, cfg.MeworkURL),
		})

	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported test target %q", target))
	}
}

func probeSystem1Evaluator(ctx context.Context, cfg *config.Config, evalID string, start time.Time) map[string]any {
	var evCfg config.EvaluatorConfig
	var ok bool
	if cfg != nil {
		evCfg, ok = cfg.RuntimeProfiles.Evaluators[evalID]
	}
	if !ok {
		if evalID == "gemini_decision" {
			evCfg = config.EvaluatorConfig{
				Kind:      "gemini_decision",
				BaseURL:   gate.DefaultGeminiDecisionBaseURL,
				Model:     gate.DefaultGeminiDecisionModel,
				APIKeyEnv: "GEMINI_API_KEY",
			}
		} else {
			evCfg = config.EvaluatorConfig{
				Kind:      "jev",
				BaseURL:   gate.DefaultJevBaseURL,
				Model:     gate.DefaultJevModel,
				APIKeyEnv: "TYPESAFE_JEV_API_KEY",
			}
		}
	}

	kind := gate.ResolveEvaluatorKind(evalID, evCfg)
	defaultKeyEnv := "TYPESAFE_JEV_API_KEY"
	if kind == "gemini_decision" {
		defaultKeyEnv = "GEMINI_API_KEY"
	}

	apiKey := gate.ResolveEvaluatorAPIKey(cfg, evalID, evCfg)
	if apiKey == "" {
		return map[string]any{
			"ok":        false,
			"target":    evalID,
			"latencyMs": time.Since(start).Milliseconds(),
			"message":   fmt.Sprintf("%s is not set — System 1 falls back (%s or offline safe fallback)", firstNonEmpty(evCfg.APIKeyEnv, defaultKeyEnv), firstNonEmpty(evCfg.FallbackProfile, "none")),
		}
	}

	probeCfg := evCfg
	probeCfg.TimeoutMs = 6000
	client := gate.BuildEvaluatorFromConfig(evalID, probeCfg, apiKey)
	resp, err := client.Evaluate(ctx, gate.EvalRequest{
		State: "Workmesh connectivity probe: 1 + 1 = 2.",
		Questions: []playbook.DecisionQuestion{
			{ID: "ping", Kind: "noul", Prompt: "Does state confirm 1 + 1 = 2?"},
		},
		Model: probeCfg.Model,
	})
	if err != nil {
		return map[string]any{
			"ok":        false,
			"target":    evalID,
			"latencyMs": time.Since(start).Milliseconds(),
			"message":   err.Error(),
		}
	}
	return map[string]any{
		"ok":        true,
		"target":    evalID,
		"latencyMs": resp.LatencyMs,
		"model":     resp.Model,
		"message":   fmt.Sprintf("Connected to %s (%s), confidence=%.2f", probeCfg.BaseURL, resp.Model, resp.MinConfidence),
	}
}

func probeAPIProfile(ctx context.Context, prof config.ProfileConfig) (bool, string, string) {
	base := strings.TrimRight(strings.TrimSpace(prof.BaseURL), "/")
	if base == "" {
		return false, "", "base_url is required for api profile"
	}
	isLocal := strings.Contains(base, "127.0.0.1") || strings.Contains(base, "localhost")
	apiKey := ""
	if prof.APIKeyEnv != "" {
		apiKey = strings.TrimSpace(os.Getenv(prof.APIKeyEnv))
	}
	if apiKey == "" && !isLocal {
		return false, prof.APIKeyEnv, fmt.Sprintf("Environment key %s is not set", firstNonEmpty(prof.APIKeyEnv, "API_KEY"))
	}

	pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 8 * time.Second}

	if strings.EqualFold(prof.Provider, "anthropic") {
		payload, _ := json.Marshal(map[string]any{
			"model":      firstNonEmpty(prof.Model, "claude-sonnet-4-20250514"),
			"max_tokens": 1,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
		req, err := http.NewRequestWithContext(pCtx, http.MethodPost, base+"/v1/messages", bytes.NewReader(payload))
		if err != nil {
			return false, "", err.Error()
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := client.Do(req)
		if err != nil {
			return false, "", err.Error()
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return true, base, fmt.Sprintf("Anthropic OK (HTTP %d, model %s)", resp.StatusCode, prof.Model)
		}
		return false, base, fmt.Sprintf("Anthropic HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return false, "", err.Error()
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, "", err.Error()
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, base, fmt.Sprintf("OpenAI-compatible OK (HTTP %d, model %s)", resp.StatusCode, prof.Model)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		// Some gateways disable GET /models: probe minimal chat completion instead
		cBody, _ := json.Marshal(map[string]any{
			"model":      prof.Model,
			"max_tokens": 1,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
		creq, _ := http.NewRequestWithContext(pCtx, http.MethodPost, base+"/chat/completions", bytes.NewReader(cBody))
		creq.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			creq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		cresp, cerr := client.Do(creq)
		if cerr != nil {
			return false, base, cerr.Error()
		}
		cb, _ := io.ReadAll(io.LimitReader(cresp.Body, 512))
		_ = cresp.Body.Close()
		if cresp.StatusCode >= 200 && cresp.StatusCode < 300 {
			return true, base, fmt.Sprintf("Chat Completions OK (HTTP %d, model %s)", cresp.StatusCode, prof.Model)
		}
		return false, base, fmt.Sprintf("HTTP %d: %s", cresp.StatusCode, strings.TrimSpace(string(cb)))
	}
	return false, base, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}
