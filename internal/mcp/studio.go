package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
)

type studioConfig struct {
	profilesPath string
	playbooksDir string
	skillsDir    string
	agentsDir    string
	rp           config.RuntimeProfilesConfig
}

func (s *Server) effectiveStudioConfig() (studioConfig, error) {
	sc := studioConfig{
		profilesPath: strings.TrimSpace(s.opts.ProfilesPath),
		playbooksDir: strings.TrimSpace(s.opts.PlaybooksDir),
		skillsDir:    strings.TrimSpace(s.opts.SkillsDir),
		agentsDir:    strings.TrimSpace(s.opts.AgentsDir),
	}
	if s.opts.GetConfig != nil {
		if cfg := s.opts.GetConfig(); cfg != nil {
			if sc.profilesPath == "" {
				sc.profilesPath = strings.TrimSpace(cfg.ProfilesPath)
			}
			if sc.playbooksDir == "" {
				sc.playbooksDir = strings.TrimSpace(cfg.PlaybooksDir)
			}
			if sc.skillsDir == "" {
				sc.skillsDir = strings.TrimSpace(cfg.SkillsDir)
			}
			if sc.agentsDir == "" {
				sc.agentsDir = strings.TrimSpace(cfg.AgentsDir)
			}
			sc.rp = cfg.RuntimeProfiles
		}
	}
	if sc.profilesPath == "" {
		sc.profilesPath = "configs/runtime-profiles.yaml"
	}
	if sc.playbooksDir == "" {
		sc.playbooksDir = "playbooks"
	}
	if sc.skillsDir == "" {
		sc.skillsDir = "skills"
	}
	if sc.agentsDir == "" {
		sc.agentsDir = "agents"
	}

	// If GetConfig wasn't wired (stdio CLI mode), load current profiles fresh from disk.
	if s.opts.GetConfig == nil && sc.profilesPath != "" {
		if _, err := os.Stat(sc.profilesPath); err == nil {
			rp, err := config.LoadRuntimeProfiles(sc.profilesPath, sc.skillsDir)
			if err != nil {
				return sc, fmt.Errorf("load runtime profiles %s: %w", sc.profilesPath, err)
			}
			sc.rp = rp
		}
	}
	return sc, nil
}

func (s *Server) triggerReload(ctx context.Context) (bool, string) {
	if s.opts.OnReload != nil {
		if err := s.opts.OnReload(ctx); err != nil {
			return false, err.Error()
		}
		return true, "in-process reload"
	}
	base := strings.TrimRight(strings.TrimSpace(s.opts.ServerURL), "/")
	if base == "" {
		return false, "no running server URL configured; changes saved on disk"
	}
	rCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rCtx, http.MethodPost, base+"/api/settings/reload", bytes.NewReader([]byte("{}")))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false, fmt.Sprintf("saved to disk; daemon at %s not reachable (%v)", base, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, fmt.Sprintf("reloaded live daemon at %s", base)
	}
	return false, fmt.Sprintf("saved to disk; reload returned HTTP %d", resp.StatusCode)
}

func (s *Server) isStudioTool(name string) bool {
	switch name {
	case "workmesh_list_runners",
		"workmesh_sync_host_runners",
		"workmesh_list_skills",
		"workmesh_read_skill",
		"workmesh_upsert_skill",
		"workmesh_import_host_skill",
		"workmesh_delete_skill",
		"workmesh_list_playbooks",
		"workmesh_get_playbook",
		"workmesh_upsert_playbook",
		"workmesh_delete_playbook",
		"workmesh_upsert_role",
		"workmesh_delete_role",
		"workmesh_create_room",
		"workmesh_start_run",
		"workmesh_get_shared_context",
		"workmesh_update_shared_context":
		return true
	default:
		return false
	}
}

func (s *Server) studioToolSpecs() []toolSpec {
	return []toolSpec{
		{
			Name:        "workmesh_list_runners",
			Description: "List all configured execution runners/harnesses (e.g. agy, claude, codex, muse, omp, opencode, pi, deepseek_api), System 1 evaluators, permission presets, and live available agy models.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "workmesh_sync_host_runners",
			Description: "Sync Workmesh configs/runtime-profiles.yaml with host-detected ready runners (one runner per logged-in CLI or configured API key), optionally pruning unready runners, rebinding orphaned Playbook roles, and hot-reloading Workmesh.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"runners":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional explicit runner IDs to sync; defaults to all ready CLIs & configured API runners on the host."},
					"removeUnready":   map[string]any{"type": "boolean", "description": "Prune existing runners absent from the synced set (default true)."},
					"rebindPlaybooks": map[string]any{"type": "boolean", "description": "Rebind Playbook roles pointing to removed runners onto active runners (default true)."},
				},
			},
		},
		{
			Name:        "workmesh_list_skills",
			Description: "Discover available skills across Workmesh shared skills/, optional role-local agents/<pb>/<role>/skills/, and installed host skill folders (~/.claude/skills, ~/.gemini/config/skills, ~/.agents/skills, ~/.codex/skills, plugins). Returns concise summaries; call workmesh_read_skill for full SKILL.md.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"includeHost": map[string]any{"type": "boolean", "description": "Include discovered host machine skills (default true)."},
					"playbookId":  map[string]any{"type": "string", "description": "Optional playbook ID when inspecting role-local skills."},
					"roleId":      map[string]any{"type": "string", "description": "Optional role ID when inspecting role-local skills."},
				},
			},
		},
		{
			Name:        "workmesh_read_skill",
			Description: "Read the complete SKILL.md content of a shared, role-local, or host-discovered skill by slug.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"slug"},
				"properties": map[string]any{
					"slug":       map[string]any{"type": "string"},
					"scope":      map[string]any{"type": "string", "enum": []string{"shared", "role", "host"}, "description": "Optional scope hint."},
					"playbookId": map[string]any{"type": "string", "description": "Required when scope is role."},
					"roleId":     map[string]any{"type": "string", "description": "Required when scope is role."},
				},
			},
		},
		{
			Name:        "workmesh_upsert_skill",
			Description: "Create or update a SKILL.md bundle in Workmesh shared skills/ or role-local agents/<pb>/<role>/skills/, optionally attaching it to a playbook role and hot-reloading Workmesh.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"slug", "content"},
				"properties": map[string]any{
					"slug":         map[string]any{"type": "string", "description": "Path-safe skill slug (lowercase a-z, 0-9, -, _)."},
					"content":      map[string]any{"type": "string", "description": "Full Markdown content starting with YAML frontmatter (name, description)."},
					"scope":        map[string]any{"type": "string", "enum": []string{"shared", "role"}, "description": "Defaults to shared (or role when playbookId+roleId provided and attachToRole is false)."},
					"playbookId":   map[string]any{"type": "string"},
					"roleId":       map[string]any{"type": "string"},
					"attachToRole": map[string]any{"type": "boolean", "description": "When true with playbookId+roleId, appends slug to role.skills in playbook YAML."},
				},
			},
		},
		{
			Name:        "workmesh_import_host_skill",
			Description: "Import an installed host SKILL.md into Workmesh (shared skills/ or role-local agents/<pb>/<role>/skills/), optionally attaching it to a playbook role and hot-reloading.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"slug"},
				"properties": map[string]any{
					"slug":         map[string]any{"type": "string", "description": "Host skill slug (e.g. presales-estimate, mello, docx, omarchy)."},
					"sourcePath":   map[string]any{"type": "string", "description": "Optional explicit path to skill dir or SKILL.md; auto-resolved by slug if omitted."},
					"scope":        map[string]any{"type": "string", "enum": []string{"shared", "role"}, "description": "Defaults to shared when attachToRole is true or no role is given."},
					"playbookId":   map[string]any{"type": "string"},
					"roleId":       map[string]any{"type": "string"},
					"attachToRole": map[string]any{"type": "boolean", "description": "When true with playbookId+roleId, attaches the imported skill to role.skills in playbook YAML."},
				},
			},
		},
		{
			Name:        "workmesh_delete_skill",
			Description: "Delete a shared or role-local skill from Workmesh (blocked if still attached to any playbook role or runner).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"slug"},
				"properties": map[string]any{
					"slug":       map[string]any{"type": "string"},
					"playbookId": map[string]any{"type": "string", "description": "Provide with roleId to delete a role-local skill."},
					"roleId":     map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_list_playbooks",
			Description: "List all Playbooks in playbooks/ with workspaceMode, roles (runner, model override, skills), and stage pipeline summary.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "workmesh_get_playbook",
			Description: "Read complete Playbook definition, raw YAML, and every role's SOUL.md, MEMORY.md, and role-local skills.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"playbookId"},
				"properties": map[string]any{
					"playbookId": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_upsert_playbook",
			Description: "Create or update a complete Workmesh Playbook (either structured roles+stages JSON or raw YAML) and optional role SOUL.md/MEMORY.md personas. Validates DAG cycles, max_loops<=3, and runners before saving and hot-reloading. Read workmesh://schema/playbook first if designing from scratch.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id":              map[string]any{"type": "string", "description": "Playbook slug (lowercase a-z, 0-9, -, _)."},
					"name":            map[string]any{"type": "string"},
					"workspaceMode":   map[string]any{"type": "string", "enum": []string{"scratch_ro", "git_worktree"}},
					"evidenceProfile": map[string]any{"type": "string"},
					"batch":           map[string]any{"type": "object"},
					"orchestrator":    map[string]any{"type": "object", "description": "Optional default @pm orchestrator config ({ enabled?, profile?, model?, maxContextBytes?, timeoutMs? }). Defaults to enabled."},
					"sharedContext":   map[string]any{"type": "object", "description": "Optional Shared Context config ({ enabled?, maxBytes?, initialSeedMd?, injectRawHints? })."},
					"sharedContextMd": map[string]any{"type": "string", "description": "Optional markdown written to agents/<id>/SHARED.md and seeded into every room run."},
					"roles":           map[string]any{"type": "object", "description": "Map of roleId -> {label, mention, profile, model?, skills?, canWriteArtifacts?}."},
					"stages":          map[string]any{"type": "array", "description": "Ordered DAG stages array."},
					"yaml":            map[string]any{"type": "string", "description": "Optional full raw YAML playbook definition (alternative to structured fields)."},
					"personas":        map[string]any{"type": "object", "description": "Optional map of roleId -> {soulMd?, memoryMd?}."},
				},
			},
		},
		{
			Name:        "workmesh_delete_playbook",
			Description: "Delete a Playbook YAML and its agents/<playbookId>/ persona directory, then hot-reload.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"playbookId"},
				"properties": map[string]any{
					"playbookId": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_upsert_role",
			Description: "Create or update a single Playbook Agent Role (label, @mention, runner profile, per-agent model override, attached skills, SOUL.md, MEMORY.md). Omitted soulMd/memoryMd/skills preserve existing values. Hot-reloads live server.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"playbookId", "roleId"},
				"properties": map[string]any{
					"playbookId":        map[string]any{"type": "string"},
					"roleId":            map[string]any{"type": "string"},
					"label":             map[string]any{"type": "string"},
					"mention":           map[string]any{"type": "string"},
					"profile":           map[string]any{"type": "string", "description": "Runner ID from workmesh_list_runners (required for new roles)."},
					"model":             map[string]any{"type": "string", "description": "Optional model override for this agent (empty string clears override)."},
					"skills":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"canWriteArtifacts": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"soulMd":            map[string]any{"type": "string"},
					"memoryMd":          map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_delete_role",
			Description: "Remove an unused Agent Role and its persona directory from a Playbook (blocked if still referenced by any stage).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"playbookId", "roleId"},
				"properties": map[string]any{
					"playbookId": map[string]any{"type": "string"},
					"roleId":     map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_create_room",
			Description: "Create a new War-Room from a Playbook (with CRM deal ID, local repo path, manual prompt, or batch items), optionally auto-starting the DAG run.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"playbookId"},
				"properties": map[string]any{
					"playbookId": map[string]any{"type": "string"},
					"title":      map[string]any{"type": "string"},
					"sourceType": map[string]any{"type": "string", "enum": []string{"manual", "crm_deal", "local_repo", "github_issue", "github_pr"}},
					"dealId":     map[string]any{"type": "string"},
					"repoPath":   map[string]any{"type": "string"},
					"baseBranch": map[string]any{"type": "string"},
					"prompt":     map[string]any{"type": "string"},
					"docPaths":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"batchItems": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					"autoStart":  map[string]any{"type": "boolean"},
				},
			},
		},
		{
			Name:        "workmesh_start_run",
			Description: "Start (or trigger a single stage in) an existing Workmesh Room.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId"},
				"properties": map[string]any{
					"roomId":        map[string]any{"type": "string"},
					"stageId":       map[string]any{"type": "string"},
					"triggerPrompt": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_get_shared_context",
			Description: "Inspect the current curated @pm Shared Context snapshot, rendered SHARED_CONTEXT.md, neutral reviewer view, and recent version history for a Room.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId"},
				"properties": map[string]any{
					"roomId": map[string]any{"type": "string"},
					"limit":  map[string]any{"type": "integer", "description": "Max history snapshots to include (default 10)."},
				},
			},
		},
		{
			Name:        "workmesh_update_shared_context",
			Description: "Update a Room's curated @pm Shared Context (set or append decisions, constraints, findings, user notes, or next handoff) and broadcast live context.updated SSE.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId"},
				"properties": map[string]any{
					"roomId":          map[string]any{"type": "string"},
					"summary":         map[string]any{"type": "string"},
					"updatedBy":       map[string]any{"type": "string"},
					"goalConventions": map[string]any{"type": "string"},
					"agreedDecisions": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"addDecisions":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"keyFindings":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"addFindings":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"notesFromUsers":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"addNotes":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"nextHandoff":     map[string]any{"type": "string"},
				},
			},
		},
	}
}

func (s *Server) dispatchStudioTool(ctx context.Context, name string, rawArgs json.RawMessage) (toolCallResult, *rpcError) {
	sc, err := s.effectiveStudioConfig()
	if err != nil {
		return toolErr(err.Error()), nil
	}

	switch name {
	case "workmesh_list_runners":
		var agyModels any
		if s.opts.ListCLIModels != nil {
			agyModels = s.opts.ListCLIModels(ctx, "agy")
		}
		statusMap := config.EvaluateAllRunners(sc.rp)
		hostCLIs := config.DiscoverHostCLIs()
		readyRunners := make(map[string]config.ProfileConfig)
		notReadyRunners := make(map[string]config.RunnerStatus)
		for pid, prof := range sc.rp.Profiles {
			if st, ok := statusMap[pid]; ok && st.Ready {
				readyRunners[pid] = prof
			} else if ok {
				notReadyRunners[pid] = st
			}
		}
		return toolJSON(map[string]any{
			"defaultEvaluator":  sc.rp.DefaultEvaluator,
			"evaluators":        sc.rp.Evaluators,
			"permissionPresets": sc.rp.PermissionPresets,
			"readyRunners":      readyRunners,
			"notReadyRunners":   notReadyRunners,
			"runners":           sc.rp.Profiles,
			"runnerStatus":      statusMap,
			"detectedHostCLIs":  hostCLIs,
			"agyModels":         agyModels,
		}), nil

	case "workmesh_sync_host_runners":
		var args struct {
			Runners         []string `json:"runners"`
			RemoveUnready   *bool    `json:"removeUnready"`
			RebindPlaybooks *bool    `json:"rebindPlaybooks"`
		}
		if len(bytes.TrimSpace(rawArgs)) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
			}
		}
		removeUnready := true
		if args.RemoveUnready != nil {
			removeUnready = *args.RemoveUnready
		}
		rebindPlaybooks := true
		if args.RebindPlaybooks != nil {
			rebindPlaybooks = *args.RebindPlaybooks
		}
		selected := args.Runners
		if len(selected) == 0 {
			for _, cand := range config.DiscoverHostCandidates() {
				if cand.Ready && cand.ProfileID != "" {
					selected = append(selected, cand.ProfileID)
				}
			}
		}
		synced, report, err := config.SyncRuntimeProfiles(sc.rp, selected, removeUnready)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		if err := config.SaveRuntimeProfiles(sc.profilesPath, synced, sc.skillsDir); err != nil {
			return toolErr(fmt.Sprintf("save runtime profiles: %v", err)), nil
		}
		var rebound []playbook.ReboundRole
		if rebindPlaybooks {
			rebound, err = playbook.RebindOrphanedRoles(sc.playbooksDir, synced)
			if err != nil {
				return toolErr(fmt.Sprintf("rebind orphaned playbook roles: %v", err)), nil
			}
		}
		reloaded, reloadDetail := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"syncedRunners": report.Active,
			"added":         report.Added,
			"kept":          report.Kept,
			"removed":       report.Removed,
			"reboundRoles":  rebound,
			"reloaded":      reloaded,
			"reloadDetail":  reloadDetail,
		}), nil

	case "workmesh_list_skills":
		var args struct {
			IncludeHost *bool  `json:"includeHost"`
			PlaybookID  string `json:"playbookId"`
			RoleID      string `json:"roleId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		includeHost := true
		if args.IncludeHost != nil {
			includeHost = *args.IncludeHost
		}
		shared := summarizeSkills(playbook.ListSkills(sc.skillsDir))
		var roleLocal []skillSummary
		if strings.TrimSpace(args.PlaybookID) != "" && strings.TrimSpace(args.RoleID) != "" {
			roleLocal = summarizeSkills(playbook.ListRoleLocalSkills(sc.agentsDir, args.PlaybookID, args.RoleID))
		}
		var host []skillSummary
		if includeHost {
			host = summarizeSkills(playbook.DiscoverHostSkills(s.opts.HostSkillDirs...))
		}
		return toolJSON(map[string]any{
			"skillsDir": sc.skillsDir,
			"agentsDir": sc.agentsDir,
			"shared":    shared,
			"roleLocal": roleLocal,
			"host":      host,
		}), nil

	case "workmesh_read_skill":
		var args struct {
			Slug       string `json:"slug"`
			Scope      string `json:"scope"`
			PlaybookID string `json:"playbookId"`
			RoleID     string `json:"roleId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Slug) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "slug is required"}
		}
		slug := strings.TrimSpace(args.Slug)
		if err := playbook.ValidateSlug(slug); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		scope := strings.ToLower(strings.TrimSpace(args.Scope))
		findIn := func(docs []playbook.SkillDoc) (playbook.SkillDoc, bool) {
			for _, d := range docs {
				if d.Slug == slug {
					return d, true
				}
			}
			return playbook.SkillDoc{}, false
		}
		if scope == "" || scope == "role" {
			if strings.TrimSpace(args.PlaybookID) != "" && strings.TrimSpace(args.RoleID) != "" {
				if d, ok := findIn(playbook.ListRoleLocalSkills(sc.agentsDir, args.PlaybookID, args.RoleID)); ok {
					return toolJSON(d), nil
				}
			}
			if scope == "role" {
				return toolErr(fmt.Sprintf("role-local skill %q not found", slug)), nil
			}
		}
		if scope == "" || scope == "shared" {
			if d, ok := findIn(playbook.ListSkills(sc.skillsDir)); ok {
				return toolJSON(d), nil
			}
			if scope == "shared" {
				return toolErr(fmt.Sprintf("shared skill %q not found in %s", slug, sc.skillsDir)), nil
			}
		}
		if scope == "" || scope == "host" {
			if d, ok := findIn(playbook.DiscoverHostSkills(s.opts.HostSkillDirs...)); ok {
				return toolJSON(d), nil
			}
		}
		return toolErr(fmt.Sprintf("skill %q not found", slug)), nil

	case "workmesh_upsert_skill":
		var args struct {
			Slug         string `json:"slug"`
			Content      string `json:"content"`
			Scope        string `json:"scope"`
			PlaybookID   string `json:"playbookId"`
			RoleID       string `json:"roleId"`
			AttachToRole bool   `json:"attachToRole"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		slug := strings.TrimSpace(args.Slug)
		if err := playbook.ValidateSlug(slug); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if strings.TrimSpace(args.Content) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "content is required"}
		}
		pbID := strings.TrimSpace(args.PlaybookID)
		roleID := strings.TrimSpace(args.RoleID)
		scope := strings.ToLower(strings.TrimSpace(args.Scope))
		if scope == "" {
			if pbID != "" && roleID != "" && !args.AttachToRole {
				scope = "role"
			} else {
				scope = "shared"
			}
		}

		var savedPath string
		if scope == "role" {
			if pbID == "" || roleID == "" {
				return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId and roleId are required when scope=role"}
			}
			if _, _, err := loadPlaybookByID(sc.playbooksDir, pbID, sc.rp); err != nil {
				return toolErr(err.Error()), nil
			}
			if err := playbook.SaveRoleLocalSkill(sc.agentsDir, pbID, roleID, slug, args.Content); err != nil {
				return toolErr(err.Error()), nil
			}
			if rDir, err := playbook.RoleDir(sc.agentsDir, pbID, roleID); err == nil {
				savedPath = filepath.Join(rDir, "skills", slug, "SKILL.md")
			}
		} else {
			if err := playbook.SaveSkill(sc.skillsDir, slug, args.Content); err != nil {
				return toolErr(err.Error()), nil
			}
			savedPath = filepath.Join(sc.skillsDir, slug, "SKILL.md")
		}

		attached := false
		if args.AttachToRole && pbID != "" && roleID != "" {
			if err := attachSkillToPlaybookRole(sc, pbID, roleID, slug); err != nil {
				return toolErr(err.Error()), nil
			}
			attached = true
		}

		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"slug":         slug,
			"scope":        scope,
			"path":         savedPath,
			"attachedRole": attached,
			"reloaded":     reloaded,
			"reloadNote":   reloadNote,
		}), nil

	case "workmesh_import_host_skill":
		var args struct {
			Slug         string `json:"slug"`
			SourcePath   string `json:"sourcePath"`
			Scope        string `json:"scope"`
			PlaybookID   string `json:"playbookId"`
			RoleID       string `json:"roleId"`
			AttachToRole bool   `json:"attachToRole"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Slug) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "slug is required"}
		}
		slug := strings.TrimSpace(args.Slug)
		pbID := strings.TrimSpace(args.PlaybookID)
		roleID := strings.TrimSpace(args.RoleID)
		scope := strings.ToLower(strings.TrimSpace(args.Scope))
		if scope == "" {
			if pbID != "" && roleID != "" && !args.AttachToRole {
				scope = "role"
			} else {
				scope = "shared"
			}
		}
		targetPB, targetRole := "", ""
		if scope == "role" {
			if pbID == "" || roleID == "" {
				return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId and roleId are required when scope=role"}
			}
			pb, _, err := loadPlaybookByID(sc.playbooksDir, pbID, sc.rp)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			if _, ok := pb.Roles[roleID]; !ok {
				return toolErr(fmt.Sprintf("unknown role %q in playbook %q", roleID, pbID)), nil
			}
			targetPB, targetRole = pbID, roleID
		}

		doc, err := playbook.ImportHostSkill(sc.skillsDir, sc.agentsDir, targetPB, targetRole, slug, args.SourcePath, s.opts.HostSkillDirs...)
		if err != nil {
			return toolErr(err.Error()), nil
		}

		attached := false
		if args.AttachToRole && pbID != "" && roleID != "" {
			if err := attachSkillToPlaybookRole(sc, pbID, roleID, slug); err != nil {
				return toolErr(err.Error()), nil
			}
			attached = true
		}

		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"skill":        doc,
			"attachedRole": attached,
			"reloaded":     reloaded,
			"reloadNote":   reloadNote,
		}), nil

	case "workmesh_delete_skill":
		var args struct {
			Slug       string `json:"slug"`
			PlaybookID string `json:"playbookId"`
			RoleID     string `json:"roleId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Slug) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "slug is required"}
		}
		slug := strings.TrimSpace(args.Slug)
		if err := playbook.ValidateSlug(slug); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		pbID := strings.TrimSpace(args.PlaybookID)
		roleID := strings.TrimSpace(args.RoleID)
		if pbID != "" && roleID != "" {
			rDir, err := playbook.RoleDir(sc.agentsDir, pbID, roleID)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			if err := playbook.DeleteSkill(filepath.Join(rDir, "skills"), slug); err != nil {
				return toolErr(err.Error()), nil
			}
		} else {
			if _, pbs, err := playbook.LoadDir(sc.playbooksDir, sc.rp); err == nil {
				for _, pb := range pbs {
					for rID, role := range pb.Roles {
						for _, sk := range role.Skills {
							if sk == slug {
								return toolErr(fmt.Sprintf("skill %q is still attached to %s/@%s; detach it first", slug, pb.ID, rID)), nil
							}
						}
					}
				}
			}
			for profID, prof := range sc.rp.Profiles {
				for _, sk := range prof.Skills {
					if sk == slug {
						return toolErr(fmt.Sprintf("skill %q is referenced by runner %q", slug, profID)), nil
					}
				}
			}
			if err := playbook.DeleteSkill(sc.skillsDir, slug); err != nil {
				return toolErr(err.Error()), nil
			}
		}
		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"deleted":    slug,
			"reloaded":   reloaded,
			"reloadNote": reloadNote,
		}), nil

	case "workmesh_list_playbooks":
		_, list, err := playbook.LoadDir(sc.playbooksDir, sc.rp)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(map[string]any{
			"playbooksDir": sc.playbooksDir,
			"playbooks":    summarizePlaybooks(list),
		}), nil

	case "workmesh_get_playbook":
		var args struct {
			PlaybookID string `json:"playbookId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.PlaybookID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId is required"}
		}
		pb, path, err := loadPlaybookByID(sc.playbooksDir, strings.TrimSpace(args.PlaybookID), sc.rp)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		rawYAML, _ := os.ReadFile(path)
		personas := make(map[string]playbook.RolePersona, len(pb.Roles))
		for rID, role := range pb.Roles {
			personas[rID] = playbook.LoadRolePersona(sc.agentsDir, pb.ID, rID, role)
		}
		return toolJSON(map[string]any{
			"path":            path,
			"playbook":        pb,
			"yaml":            string(rawYAML),
			"sharedContextMd": playbook.LoadPlaybookSharedContext(sc.agentsDir, pb.ID),
			"personas":        personas,
		}), nil

	case "workmesh_upsert_playbook":
		var args struct {
			ID              string                       `json:"id"`
			Name            *string                      `json:"name"`
			WorkspaceMode   *string                      `json:"workspaceMode"`
			EvidenceProfile *string                      `json:"evidenceProfile"`
			Orchestrator    *config.OrchestratorConfig   `json:"orchestrator"`
			SharedContext   *playbook.SharedContextConfig `json:"sharedContext"`
			SharedContextMD *string                      `json:"sharedContextMd"`
			Batch           *playbook.BatchConfig        `json:"batch"`
			Roles           map[string]playbook.Role     `json:"roles"`
			Stages          []playbook.Stage             `json:"stages"`
			YAML            string                       `json:"yaml"`
			Personas        map[string]struct {
				SoulMD   *string `json:"soulMd"`
				MemoryMD *string `json:"memoryMd"`
			} `json:"personas"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}

		var pb playbook.Playbook
		if strings.TrimSpace(args.YAML) != "" {
			if err := yaml.Unmarshal([]byte(args.YAML), &pb); err != nil {
				return toolErr(fmt.Sprintf("parse playbook YAML: %v", err)), nil
			}
			if strings.TrimSpace(args.ID) != "" {
				if pb.ID != "" && pb.ID != strings.TrimSpace(args.ID) {
					return toolErr(fmt.Sprintf("id %q does not match YAML id %q", args.ID, pb.ID)), nil
				}
				pb.ID = strings.TrimSpace(args.ID)
			}
		} else {
			pbID := strings.TrimSpace(args.ID)
			if pbID == "" {
				return toolCallResult{}, &rpcError{Code: -32602, Message: "id (or yaml with id) is required"}
			}
			// Preserve existing fields when doing partial structured updates.
			if existing, _, err := loadPlaybookByID(sc.playbooksDir, pbID, sc.rp); err == nil {
				pb = existing
			} else {
				pb.ID = pbID
			}
			if args.Name != nil {
				pb.Name = strings.TrimSpace(*args.Name)
			}
			if pb.Name == "" {
				pb.Name = pb.ID
			}
			if args.WorkspaceMode != nil {
				pb.WorkspaceMode = strings.TrimSpace(*args.WorkspaceMode)
			}
			if args.EvidenceProfile != nil {
				pb.EvidenceProfile = strings.TrimSpace(*args.EvidenceProfile)
			}
			if args.Batch != nil {
				pb.Batch = args.Batch
			}
			if args.Orchestrator != nil {
				pb.Orchestrator = *args.Orchestrator
			}
			if args.SharedContext != nil {
				pb.SharedContext = args.SharedContext
			}
			if args.Roles != nil {
				pb.Roles = args.Roles
			}
			if args.Stages != nil {
				pb.Stages = args.Stages
			}
		}

		if err := playbook.ValidateSlug(pb.ID); err != nil {
			return toolErr(fmt.Sprintf("invalid playbook id: %v", err)), nil
		}
		for rID, r := range pb.Roles {
			if err := playbook.ValidateSlug(rID); err != nil {
				return toolErr(fmt.Sprintf("invalid role id %q: %v", rID, err)), nil
			}
			if strings.TrimSpace(r.Mention) == "" {
				r.Mention = "@" + rID
			} else if !strings.HasPrefix(r.Mention, "@") {
				r.Mention = "@" + r.Mention
			}
			if strings.TrimSpace(r.Label) == "" {
				r.Label = rID
			}
			for _, sk := range r.Skills {
				if err := playbook.ValidateSlug(sk); err != nil {
					return toolErr(fmt.Sprintf("invalid skill slug %q on role %q: %v", sk, rID, err)), nil
				}
			}
			pb.Roles[rID] = r
		}

		targetPath, err := playbook.FindPlaybookPath(sc.playbooksDir, pb.ID)
		if err != nil {
			targetPath = filepath.Join(sc.playbooksDir, pb.ID+".yaml")
		}
		if err := playbook.SaveFile(targetPath, pb, sc.rp); err != nil {
			return toolErr(err.Error()), nil
		}

		// Save optional agents/<id>/SHARED.md static convention seed
		if args.SharedContextMD != nil && strings.TrimSpace(sc.agentsDir) != "" {
			if err := playbook.SavePlaybookSharedContext(sc.agentsDir, pb.ID, *args.SharedContextMD); err != nil {
				return toolErr(err.Error()), nil
			}
		}

		// Save/seed role SOUL.md & MEMORY.md
		for rID, r := range pb.Roles {
			existingPersona := playbook.LoadRolePersona(sc.agentsDir, pb.ID, rID, r)
			pInput, hasOverride := args.Personas[rID]
			if hasOverride {
				soul := existingPersona.SoulMD
				mem := existingPersona.MemoryMD
				if pInput.SoulMD != nil {
					soul = *pInput.SoulMD
				}
				if pInput.MemoryMD != nil {
					mem = *pInput.MemoryMD
				}
				if err := playbook.SaveRolePersona(sc.agentsDir, pb.ID, rID, soul, mem); err != nil {
					return toolErr(err.Error()), nil
				}
			} else if sc.agentsDir != "" && strings.TrimSpace(existingPersona.SoulMD) == "" {
				defaultSoul := fmt.Sprintf("# %s (%s)\n\nPlaybook `%s` role `%s`.\nAlways ground claims in evidence and follow attached SKILL.md modules.\n", r.Label, r.Mention, pb.ID, rID)
				defaultMem := existingPersona.MemoryMD
				if strings.TrimSpace(defaultMem) == "" {
					defaultMem = "## Durable Decisions & Lessons\n"
				}
				_ = playbook.SaveRolePersona(sc.agentsDir, pb.ID, rID, defaultSoul, defaultMem)
			}
		}

		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"path":       targetPath,
			"playbook":   pb,
			"reloaded":   reloaded,
			"reloadNote": reloadNote,
		}), nil

	case "workmesh_delete_playbook":
		var args struct {
			PlaybookID string `json:"playbookId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.PlaybookID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId is required"}
		}
		pbID := strings.TrimSpace(args.PlaybookID)
		if err := playbook.ValidateSlug(pbID); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		if err := playbook.DeleteFile(sc.playbooksDir, pbID); err != nil {
			return toolErr(err.Error()), nil
		}
		if strings.TrimSpace(sc.agentsDir) != "" {
			_ = os.RemoveAll(filepath.Join(sc.agentsDir, pbID))
		}
		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"deleted":    pbID,
			"reloaded":   reloaded,
			"reloadNote": reloadNote,
		}), nil

	case "workmesh_upsert_role":
		var args struct {
			PlaybookID        string    `json:"playbookId"`
			RoleID            string    `json:"roleId"`
			Label             *string   `json:"label"`
			Mention           *string   `json:"mention"`
			Profile           *string   `json:"profile"`
			Model             *string   `json:"model"`
			Skills            *[]string `json:"skills"`
			CanWriteArtifacts *[]string `json:"canWriteArtifacts"`
			SoulMD            *string   `json:"soulMd"`
			MemoryMD          *string   `json:"memoryMd"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		pbID := strings.TrimSpace(args.PlaybookID)
		roleID := strings.TrimSpace(args.RoleID)
		if pbID == "" || roleID == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId and roleId are required"}
		}
		if err := playbook.ValidateSlug(roleID); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: err.Error()}
		}
		pb, pbPath, err := loadPlaybookByID(sc.playbooksDir, pbID, sc.rp)
		if err != nil {
			return toolErr(err.Error()), nil
		}

		role, exists := pb.Roles[roleID]
		if args.Profile != nil {
			role.Profile = strings.TrimSpace(*args.Profile)
		}
		if role.Profile == "" {
			return toolErr("profile (runner ID) is required"), nil
		}
		if _, ok := sc.rp.Profiles[role.Profile]; !ok {
			return toolErr(fmt.Sprintf("unknown runner profile %q", role.Profile)), nil
		}
		if args.Model != nil {
			role.Model = strings.TrimSpace(*args.Model)
		}
		if args.Label != nil {
			role.Label = strings.TrimSpace(*args.Label)
		}
		if role.Label == "" {
			role.Label = roleID
		}
		if args.Mention != nil {
			m := strings.TrimSpace(*args.Mention)
			if m == "" {
				m = "@" + roleID
			} else if !strings.HasPrefix(m, "@") {
				m = "@" + m
			}
			role.Mention = m
		} else if !exists || strings.TrimSpace(role.Mention) == "" {
			role.Mention = "@" + roleID
		}
		if args.Skills != nil {
			var cleanSkills []string
			seen := make(map[string]bool)
			for _, sk := range *args.Skills {
				t := strings.TrimSpace(sk)
				if t == "" || seen[t] {
					continue
				}
				if err := playbook.ValidateSlug(t); err != nil {
					return toolErr(fmt.Sprintf("invalid skill slug %q: %v", t, err)), nil
				}
				seen[t] = true
				cleanSkills = append(cleanSkills, t)
			}
			role.Skills = cleanSkills
		}
		if args.CanWriteArtifacts != nil {
			var cleanArts []string
			for _, a := range *args.CanWriteArtifacts {
				if t := strings.TrimSpace(a); t != "" {
					cleanArts = append(cleanArts, t)
				}
			}
			role.CanWriteArtifacts = cleanArts
		}

		nextRoles := make(map[string]playbook.Role, len(pb.Roles)+1)
		for k, v := range pb.Roles {
			nextRoles[k] = v
		}
		nextRoles[roleID] = role
		pb.Roles = nextRoles

		if err := playbook.SaveFile(pbPath, pb, sc.rp); err != nil {
			return toolErr(err.Error()), nil
		}

		if sc.agentsDir != "" {
			curPersona := playbook.LoadRolePersona(sc.agentsDir, pb.ID, roleID, role)
			soul := curPersona.SoulMD
			mem := curPersona.MemoryMD
			if args.SoulMD != nil {
				soul = *args.SoulMD
			} else if !exists && strings.TrimSpace(soul) == "" {
				soul = fmt.Sprintf("# %s (%s)\n\nPlaybook `%s` role `%s`.\n", role.Label, role.Mention, pb.ID, roleID)
			}
			if args.MemoryMD != nil {
				mem = *args.MemoryMD
			} else if !exists && strings.TrimSpace(mem) == "" {
				mem = "## Durable Decisions & Lessons\n"
			}
			if err := playbook.SaveRolePersona(sc.agentsDir, pb.ID, roleID, soul, mem); err != nil {
				return toolErr(err.Error()), nil
			}
		}

		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"playbookId": pb.ID,
			"roleId":     roleID,
			"role":       role,
			"persona":    playbook.LoadRolePersona(sc.agentsDir, pb.ID, roleID, role),
			"reloaded":   reloaded,
			"reloadNote": reloadNote,
		}), nil

	case "workmesh_delete_role":
		var args struct {
			PlaybookID string `json:"playbookId"`
			RoleID     string `json:"roleId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		pbID := strings.TrimSpace(args.PlaybookID)
		roleID := strings.TrimSpace(args.RoleID)
		if pbID == "" || roleID == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId and roleId are required"}
		}
		pb, pbPath, err := loadPlaybookByID(sc.playbooksDir, pbID, sc.rp)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		if _, ok := pb.Roles[roleID]; !ok {
			return toolErr(fmt.Sprintf("unknown role %q in playbook %q", roleID, pbID)), nil
		}
		nextRoles := make(map[string]playbook.Role, len(pb.Roles))
		for k, v := range pb.Roles {
			if k != roleID {
				nextRoles[k] = v
			}
		}
		pb.Roles = nextRoles
		if err := playbook.SaveFile(pbPath, pb, sc.rp); err != nil {
			return toolErr(err.Error()), nil
		}
		if strings.TrimSpace(sc.agentsDir) != "" {
			_ = playbook.DeleteRolePersonaDir(sc.agentsDir, pbID, roleID)
		}
		reloaded, reloadNote := s.triggerReload(ctx)
		return toolJSON(map[string]any{
			"deleted":    roleID,
			"playbookId": pbID,
			"reloaded":   reloaded,
			"reloadNote": reloadNote,
		}), nil

	case "workmesh_create_room":
		var payload map[string]any
		if err := json.Unmarshal(rawArgs, &payload); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		pbID, _ := payload["playbookId"].(string)
		if strings.TrimSpace(pbID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "playbookId is required"}
		}
		if s.opts.OnCreateRoom != nil {
			out, err := s.opts.OnCreateRoom(ctx, payload)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			return toolJSON(out), nil
		}
		return s.forwardHTTPJSON(ctx, http.MethodPost, "/api/rooms", payload)

	case "workmesh_start_run":
		var args struct {
			RoomID        string `json:"roomId"`
			StageID       string `json:"stageId"`
			TriggerPrompt string `json:"triggerPrompt"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId is required"}
		}
		if s.opts.OnStartRun != nil {
			out, err := s.opts.OnStartRun(ctx, strings.TrimSpace(args.RoomID), strings.TrimSpace(args.StageID), args.TriggerPrompt)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			return toolJSON(out), nil
		}
		return s.forwardHTTPJSON(ctx, http.MethodPost, "/api/rooms/"+strings.TrimSpace(args.RoomID)+"/runs", map[string]any{
			"stageId":       strings.TrimSpace(args.StageID),
			"triggerPrompt": args.TriggerPrompt,
		})

	case "workmesh_get_shared_context":
		var args struct {
			RoomID string `json:"roomId"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId is required"}
		}
		roomID := strings.TrimSpace(args.RoomID)
		if s.store == nil {
			return s.forwardHTTPJSON(ctx, http.MethodGet, "/api/rooms/"+roomID+"/shared-context", nil)
		}
		if _, err := s.store.GetRoom(ctx, roomID); err != nil {
			return toolErr(err.Error()), nil
		}
		limit := args.Limit
		if limit <= 0 {
			limit = 10
		}
		latest, err := s.store.GetLatestSharedContext(ctx, roomID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		history, err := s.store.ListSharedContextHistory(ctx, roomID, limit)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(map[string]any{
			"sharedContext": latest,
			"history":       history,
		}), nil

	case "workmesh_update_shared_context":
		var args struct {
			RoomID          string   `json:"roomId"`
			Summary         string   `json:"summary"`
			UpdatedBy       string   `json:"updatedBy"`
			GoalConventions *string  `json:"goalConventions"`
			AgreedDecisions []string `json:"agreedDecisions"`
			AddDecisions    []string `json:"addDecisions"`
			KeyFindings     []string `json:"keyFindings"`
			AddFindings     []string `json:"addFindings"`
			NotesFromUsers  []string `json:"notesFromUsers"`
			AddNotes        []string `json:"addNotes"`
			NextHandoff     *string  `json:"nextHandoff"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId is required"}
		}
		roomID := strings.TrimSpace(args.RoomID)
		if s.store == nil && s.opts.OnUpdateSharedContext == nil {
			return s.forwardHTTPJSON(ctx, http.MethodPut, "/api/rooms/"+roomID+"/shared-context", args)
		}

		var data domain.SharedContextData
		if s.store != nil {
			rm, err := s.store.GetRoom(ctx, roomID)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			if latest, err := s.store.GetLatestSharedContext(ctx, roomID); err == nil && latest != nil {
				data = latest.Data
			} else {
				data.GoalConventions = rm.Title
			}
		}
		if args.GoalConventions != nil {
			data.GoalConventions = strings.TrimSpace(*args.GoalConventions)
		}
		if args.AgreedDecisions != nil {
			data.AgreedDecisions = args.AgreedDecisions
		}
		if len(args.AddDecisions) > 0 {
			data.AgreedDecisions = mergeUniqueStrings(data.AgreedDecisions, args.AddDecisions)
		}
		if args.KeyFindings != nil {
			data.KeyFindings = args.KeyFindings
		}
		if len(args.AddFindings) > 0 {
			data.KeyFindings = mergeUniqueStrings(data.KeyFindings, args.AddFindings)
		}
		if args.NotesFromUsers != nil {
			data.NotesFromUsers = args.NotesFromUsers
		}
		if len(args.AddNotes) > 0 {
			data.NotesFromUsers = mergeUniqueStrings(data.NotesFromUsers, args.AddNotes)
		}
		if args.NextHandoff != nil {
			data.NextHandoff = strings.TrimSpace(*args.NextHandoff)
		}

		updatedBy := strings.TrimSpace(args.UpdatedBy)
		if updatedBy == "" {
			updatedBy = "mcp"
		}
		summary := strings.TrimSpace(args.Summary)
		if summary == "" {
			summary = "Updated Shared Context via MCP"
		}

		if s.opts.OnUpdateSharedContext != nil {
			snap, err := s.opts.OnUpdateSharedContext(ctx, roomID, updatedBy, summary, data)
			if err != nil {
				return toolErr(err.Error()), nil
			}
			return toolJSON(map[string]any{"sharedContext": snap}), nil
		}

		snap := domain.SharedContextSnapshot{
			RoomID:       roomID,
			UpdatedBy:    updatedBy,
			TriggerStage: "mcp_update",
			Summary:      summary,
			Data:         data,
			RenderedMD:   runtime.RenderSharedContextMD(data, 16*1024),
			NeutralMD:    runtime.RenderNeutralReviewerContextMD(data, 16*1024),
		}
		if err := s.store.SaveSharedContextNextVersion(ctx, &snap); err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(map[string]any{"sharedContext": snap}), nil
	}
	return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", name)}
}

func mergeUniqueStrings(base, add []string) []string {
	seen := make(map[string]bool, len(base)+len(add))
	out := make([]string, 0, len(base)+len(add))
	for _, list := range [][]string{base, add} {
		for _, item := range list {
			t := strings.TrimSpace(item)
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) forwardHTTPJSON(ctx context.Context, method, path string, body any) (toolCallResult, *rpcError) {
	base := strings.TrimRight(strings.TrimSpace(s.opts.ServerURL), "/")
	if base == "" {
		return toolErr("Workmesh live HTTP server URL is not configured; start `workmesh serve` or connect to `/mcp` on the running server"), nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	fCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fCtx, method, base+path, bytes.NewReader(raw))
	if err != nil {
		return toolErr(err.Error()), nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return toolErr(fmt.Sprintf("Workmesh server at %s is not reachable (%v). Start `workmesh serve` first.", base, err)), nil
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return toolErr(fmt.Sprintf("HTTP %d from %s%s: %s", resp.StatusCode, base, path, strings.TrimSpace(string(respBody)))), nil
	}
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(respBody)}},
	}, nil
}

func loadPlaybookByID(playbooksDir, playbookID string, rp config.RuntimeProfilesConfig) (playbook.Playbook, string, error) {
	path, err := playbook.FindPlaybookPath(playbooksDir, playbookID)
	if err != nil {
		return playbook.Playbook{}, "", err
	}
	pb, err := playbook.LoadFile(path, rp)
	if err != nil {
		return playbook.Playbook{}, "", err
	}
	return pb, path, nil
}

func attachSkillToPlaybookRole(sc studioConfig, pbID, roleID, skillSlug string) error {
	pb, pbPath, err := loadPlaybookByID(sc.playbooksDir, pbID, sc.rp)
	if err != nil {
		return err
	}
	role, exists := pb.Roles[roleID]
	if !exists {
		return fmt.Errorf("unknown role %q in playbook %q", roleID, pbID)
	}
	for _, s := range role.Skills {
		if s == skillSlug {
			return nil
		}
	}
	role.Skills = append(role.Skills, skillSlug)
	pb.Roles[roleID] = role
	return playbook.SaveFile(pbPath, pb, sc.rp)
}

type skillSummary struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Scope        string `json:"scope"`
	Source       string `json:"source,omitempty"`
	Path         string `json:"path,omitempty"`
	ContentBytes int    `json:"contentBytes"`
}

func summarizeSkills(docs []playbook.SkillDoc) []skillSummary {
	out := make([]skillSummary, 0, len(docs))
	for _, d := range docs {
		out = append(out, skillSummary{
			Slug:         d.Slug,
			Name:         d.Name,
			Description:  d.Description,
			Scope:        d.Scope,
			Source:       d.Source,
			Path:         d.Path,
			ContentBytes: len(d.Content),
		})
	}
	return out
}

func summarizePlaybooks(pbs []playbook.Playbook) []map[string]any {
	out := make([]map[string]any, 0, len(pbs))
	for _, pb := range pbs {
		roles := make(map[string]any, len(pb.Roles))
		for rID, r := range pb.Roles {
			roles[rID] = map[string]any{
				"label":   r.Label,
				"mention": r.Mention,
				"profile": r.Profile,
				"model":   r.Model,
				"skills":  r.Skills,
			}
		}
		stages := make([]map[string]any, 0, len(pb.Stages))
		for _, st := range pb.Stages {
			stages = append(stages, map[string]any{
				"id":        st.ID,
				"kind":      st.Kind,
				"title":     st.Title,
				"role":      st.Role,
				"dependsOn": st.DependsOn,
			})
		}
		out = append(out, map[string]any{
			"id":              pb.ID,
			"name":            pb.Name,
			"workspaceMode":   pb.WorkspaceMode,
			"evidenceProfile": pb.EvidenceProfile,
			"batch":           pb.Batch,
			"roles":           roles,
			"stages":          stages,
		})
	}
	return out
}

func (s *Server) studioResources() []resourceSpec {
	return []resourceSpec{
		{
			URI:         "workmesh://schema/playbook",
			Name:        "Workmesh Playbook YAML Schema & Guide",
			Description: "Complete specification of Playbook roles, SOUL.md/MEMORY.md, skills injection, and the 7 DAG stage kinds.",
			MimeType:    "text/markdown",
		},
		{
			URI:         "workmesh://studio/runners",
			Name:        "Workmesh Configured Runners",
			Description: "Current runtime-profiles runners, evaluators, permission presets, and live CLI models.",
			MimeType:    "application/json",
		},
		{
			URI:         "workmesh://studio/playbooks",
			Name:        "Workmesh Playbooks Catalog",
			Description: "Summary of all Playbooks currently loaded in playbooks/.",
			MimeType:    "application/json",
		},
		{
			URI:         "workmesh://studio/skills",
			Name:        "Workmesh & Host Skills Catalog",
			Description: "All Workmesh shared skills and auto-discovered host machine skills.",
			MimeType:    "application/json",
		},
	}
}

func (s *Server) readStudioResource(ctx context.Context, rawURI string) ([]resourceContent, bool, *rpcError) {
	switch rawURI {
	case "workmesh://schema/playbook":
		sc, err := s.effectiveStudioConfig()
		if err != nil {
			return nil, true, &rpcError{Code: -32603, Message: err.Error()}
		}
		return []resourceContent{{
			URI:      rawURI,
			MimeType: "text/markdown",
			Text:     playbookSchemaMarkdown(sc),
		}}, true, nil

	case "workmesh://studio/runners":
		res, rpcErr := s.dispatchStudioTool(ctx, "workmesh_list_runners", json.RawMessage("{}"))
		if rpcErr != nil {
			return nil, true, rpcErr
		}
		return []resourceContent{{URI: rawURI, MimeType: "application/json", Text: firstContentText(res)}}, true, nil

	case "workmesh://studio/playbooks":
		res, rpcErr := s.dispatchStudioTool(ctx, "workmesh_list_playbooks", json.RawMessage("{}"))
		if rpcErr != nil {
			return nil, true, rpcErr
		}
		return []resourceContent{{URI: rawURI, MimeType: "application/json", Text: firstContentText(res)}}, true, nil

	case "workmesh://studio/skills":
		res, rpcErr := s.dispatchStudioTool(ctx, "workmesh_list_skills", json.RawMessage("{}"))
		if rpcErr != nil {
			return nil, true, rpcErr
		}
		return []resourceContent{{URI: rawURI, MimeType: "application/json", Text: firstContentText(res)}}, true, nil
	}
	return nil, false, nil
}

func firstContentText(res toolCallResult) string {
	if len(res.Content) > 0 {
		return res.Content[0].Text
	}
	return "{}"
}

func (s *Server) promptSpecs() []map[string]any {
	return []map[string]any{
		{
			"name":        "design_playbook",
			"description": "Guided workflow to design & install a new Workmesh Playbook, Agents (SOUL/MEMORY/model), and Skills via Workmesh MCP.",
			"arguments": []map[string]any{
				{"name": "goal", "description": "What problem or workflow the new Playbook should solve.", "required": true},
			},
		},
		{
			"name":        "tune_agent_role",
			"description": "Inspect and tune an existing Playbook Agent's SOUL.md, MEMORY.md, runner/model, and attached skills.",
			"arguments": []map[string]any{
				{"name": "playbookId", "description": "Target Playbook ID.", "required": true},
				{"name": "roleId", "description": "Target Role ID.", "required": true},
			},
		},
	}
}

func (s *Server) getPrompt(name string, args map[string]string) (map[string]any, *rpcError) {
	switch name {
	case "design_playbook":
		goal := strings.TrimSpace(args["goal"])
		return map[string]any{
			"description": "Design and save a Workmesh Playbook + Agents + Skills cleanly via Workmesh MCP.",
			"messages": []map[string]any{
				{
					"role": "user",
					"content": map[string]any{
						"type": "text",
						"text": fmt.Sprintf(
							"Design a Workmesh Playbook for this goal: %s\n\n"+
								"Follow this order:\n"+
								"1. Call `workmesh_list_runners`, `workmesh_list_skills`, and read `workmesh://schema/playbook`.\n"+
								"2. Import any relevant host skills (`workmesh_import_host_skill`) or create new ones (`workmesh_upsert_skill`).\n"+
								"3. Save the complete Playbook + per-role SOUL.md/MEMORY.md via `workmesh_upsert_playbook`.\n"+
								"4. Summarize the created Playbook ID, roles, runner/model bindings, skills, and stages.",
							goal,
						),
					},
				},
			},
		}, nil

	case "tune_agent_role":
		pbID := strings.TrimSpace(args["playbookId"])
		roleID := strings.TrimSpace(args["roleId"])
		return map[string]any{
			"description": "Inspect and update a Playbook Agent's runner, model override, SOUL.md, MEMORY.md, and skills.",
			"messages": []map[string]any{
				{
					"role": "user",
					"content": map[string]any{
						"type": "text",
						"text": fmt.Sprintf(
							"Inspect playbook %q role %q via `workmesh_get_playbook`, `workmesh_list_runners`, and `workmesh_list_skills`. "+
								"Recommend improvements and apply updates using `workmesh_upsert_role` and `workmesh_import_host_skill` / `workmesh_upsert_skill`.",
							pbID, roleID,
						),
					},
				},
			},
		}, nil

	default:
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown prompt: %s", name)}
	}
}

func playbookSchemaMarkdown(sc studioConfig) string {
	const bt = "`"
	statusMap := config.EvaluateAllRunners(sc.rp)
	readyList := make([]string, 0, len(sc.rp.Profiles))
	for pid := range sc.rp.Profiles {
		if st, ok := statusMap[pid]; ok && st.Ready {
			readyList = append(readyList, pid)
		}
	}
	var quotedReady []string
	for _, r := range readyList {
		quotedReady = append(quotedReady, "'"+r+"'")
	}
	// deterministic order without needing extra imports if already sorted, let's sort simple inline
	for i := 0; i < len(quotedReady); i++ {
		for j := i + 1; j < len(quotedReady); j++ {
			if quotedReady[j] < quotedReady[i] {
				quotedReady[i], quotedReady[j] = quotedReady[j], quotedReady[i]
			}
		}
	}
	runnersDisplay := strings.Join(quotedReady, ", ")
	if runnersDisplay == "" {
		runnersDisplay = "call 'workmesh_list_runners' for live ready runners on this host"
	}

	tmpl := `
# Workmesh Playbook Schema Reference

## Top-Level Fields
- 'id': lowercase slug ('^[a-z0-9][a-z0-9_-]{0,63}$')
- 'name': human-readable Playbook title
- 'workspace_mode': 'scratch_ro' (read-only/isolated scratch) or 'git_worktree' (isolated git worktree branch)
- 'evidence_profile': optional ('crm_project_deal', 'crm_resource_deal', etc.)
- 'batch': optional '{ mode: "sequential_children", intake_adapter: "local_repo" }'
- 'orchestrator': optional '{ enabled: true, profile?, model?, max_context_bytes?, timeout_ms? }' — default '@pm' orchestrator stays ON automatically unless 'enabled: false'.
- 'shared_context': optional '{ enabled: true, max_bytes: 16384, initial_seed_md?, inject_raw_hints: true }' (also reads static 'agents/<playbook_id>/SHARED.md').

## Default @pm Orchestrator & 2-Layer Shared Context
- Every DAG defaults to having an active '@pm' PM Orchestrator that maintains 'SHARED_CONTEXT.md' (curated Goal, Agreed Decisions, Progress Timeline, Key Findings, Next Handoff) across stages and before every 'hitl_gate'.
- Raw stage transcripts & gate logs are placed under 'inputs/raw/' so downstream roles stay lean.
- 'review_loop' reviewers automatically receive a Neutral Reviewer View (stripping author timeline & handoff narrative).

## Roles ('roles.<role_id>')
- 'label', 'mention' ('@role')
- 'profile': MUST be a host-ready runner ID from 'workmesh_list_runners' 'readyRunners' (currently ready on this host: __READY_RUNNERS__)
- 'model': optional per-agent model override (only affects primary attempt; leave empty to inherit runner default)
- 'skills': list of shared skill slugs from 'skills/' (role-local skills in 'agents/<pb>/<role>/skills/' auto-load)
- 'can_write_artifacts': list of artifact keys
- Personas live on disk in 'agents/<playbook_id>/<role_id>/{SOUL.md,MEMORY.md,skills/}'.

## Stages ('stages[]') — 8 Valid 'kind' Values
1. 'parallel': 'tasks: [{ role, produces_artifact?, output_schema?, prompt }]', optional 'depends_on', 'when'
2. 'sequential': 'role', 'prompt', optional 'produces_artifact', 'output_schema', 'depends_on', 'when'
3. 'command_gate': 'cmd', 'on_pass', 'on_fail', optional 'timeout_sec' (0-token deterministic shell check)
4. 'decision_gate': 'provider: system1', 'state_from[]', 'questions[{ id, kind: noul|choice|score, prompt, options?, scale? }]', 'routes[{ when?, goto?, default? }]'
5. 'review_loop': 'max_loops' ('1..3'), 'reviewer_role', 'author_role', 'target_artifact', optional 'extra_artifact', 'reviewer_receives_raw_evidence', 'trigger_loop_on_severities'
6. 'loop_group': 'max_loops' ('1..3'), nested 'stages[]'
7. 'hitl_gate': 'auto_verify_diff_on_mention', 'requires_explicit_approval_for[]'
8. 'supervisor' (Bounded Orchestrator): 'lead_role', 'allowed_workers[]', optional 'max_turns' ('1..10', default 5), 'max_delegations' ('1..20', default 8), 'max_parallel_workers' ('1..8', default 4), 'timeout_sec', 'auto_hitl_on_synthesize'. Inside a 'supervisor' stage, the Lead coordinates dynamically via 'workmesh step delegate', 'workmesh step run-gate', and 'workmesh step synthesize', while humans can send plain Live Steer messages mid-run without restarting the DAG.

## Prompt Template Variables & Constraints Enforced by 'playbook.Validate'
- Variables: '{{room.worktree_path}}', '{{room.branch_name}}', '{{item.change_id}}', '{{loop.feedback}}'
- Stage IDs must be unique; 'depends_on' must be acyclic (DAG).
- 'max_loops' MUST be between '1' and '3'.
- Supervisor hard caps: 'max_turns <= 10', 'max_delegations <= 20', 'max_parallel_workers <= 8'; 'allowed_workers[]' cannot include 'lead_role'.
- Every referenced 'role' and 'profile' MUST exist.
- 'choice' requires >=2 options; 'score' requires 2..10 scale items.
- Destructive commands ('git push --force', 'git push -f', 'rm -rf /') in 'command_gate' or 'supervisor' 'run-gate' are blocked.

## Reference Bounded Supervisor Recipe
Check 'lead-team-supervisor' via 'workmesh_get_playbook("lead-team-supervisor")' for a turnkey Lead Orchestrator + Architect/Coder/Reviewer Thread UI example.

## Minimal Example (using host-ready runners)
'''yaml
id: go-pr-review
name: Go PR Adversarial Review
workspace_mode: git_worktree
roles:
  arch:
    label: Architecture Reviewer
    mention: "@arch"
    profile: agy
    model: gemini-4-neon-high
    skills: [citation-discipline]
    can_write_artifacts: [review_summary]
  sec:
    label: Security Reviewer
    mention: "@sec"
    profile: omp
    skills: [adversarial-reviewer, citation-discipline]
stages:
  - id: draft_review
    kind: sequential
    title: Architecture & Code Review
    role: arch
    produces_artifact: review_summary
    prompt: "Review diff in {{room.worktree_path}} and write findings [ev:...]."
  - id: security_audit
    kind: review_loop
    depends_on: [draft_review]
    max_loops: 1
    reviewer_role: sec
    author_role: arch
    target_artifact: review_summary
    reviewer_receives_raw_evidence: true
    trigger_loop_on_severities: [HALLUCINATION, MUST_FIX]
  - id: hitl_approval
    kind: hitl_gate
    depends_on: [security_audit]
    auto_verify_diff_on_mention: true
'''
`
	tmpl = strings.ReplaceAll(tmpl, "__READY_RUNNERS__", runnersDisplay)
	return strings.TrimSpace(strings.ReplaceAll(tmpl, "'", bt))
}
