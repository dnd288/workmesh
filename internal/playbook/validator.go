package playbook

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"workmesh/internal/config"
)

const (
	MaxAllowedLoops          = 3
	MaxSupervisorTurns       = 10
	MaxSupervisorDelegations = 20
	MaxSupervisorParallel    = 8
)

var validStageKinds = map[string]bool{
	"parallel":      true,
	"sequential":    true,
	"command_gate":  true,
	"decision_gate": true,
	"review_loop":   true,
	"loop_group":    true,
	"supervisor":    true,
	"hitl_gate":     true,
}

// IsDestructiveCommand enforces command_gate and supervisor System 0 shell safety guardrails.
func IsDestructiveCommand(cmd string) bool {
	low := strings.ToLower(strings.TrimSpace(cmd))
	if low == "" {
		return false
	}
	blocked := []string{
		"git push --force",
		"git push -f",
		"rm -rf /",
		"git reset --hard",
	}
	for _, pat := range blocked {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}

func LoadFile(path string, rp config.RuntimeProfilesConfig) (Playbook, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Playbook{}, fmt.Errorf("read playbook %s: %w", path, err)
	}
	var pb Playbook
	if err := yaml.Unmarshal(raw, &pb); err != nil {
		return Playbook{}, fmt.Errorf("parse playbook %s: %w", path, err)
	}
	if err := Validate(pb, rp); err != nil {
		return Playbook{}, fmt.Errorf("validate playbook %s: %w", path, err)
	}
	return pb, nil
}

func LoadDir(dir string, rp config.RuntimeProfilesConfig) (map[string]Playbook, []Playbook, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("read playbooks dir %s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	byID := map[string]Playbook{}
	list := []Playbook{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		pb, err := LoadFile(filepath.Join(dir, e.Name()), rp)
		if err != nil {
			return nil, nil, err
		}
		if _, dup := byID[pb.ID]; dup {
			return nil, nil, fmt.Errorf("duplicate playbook id %q", pb.ID)
		}
		byID[pb.ID] = pb
		list = append(list, pb)
	}
	return byID, list, nil
}

// FindPlaybookPath locates the YAML file inside dir whose parsed ID equals playbookID.
func FindPlaybookPath(dir, playbookID string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("read playbooks dir %s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			continue
		}
		var hdr struct {
			ID string `yaml:"id"`
		}
		if yaml.Unmarshal(raw, &hdr) == nil && strings.TrimSpace(hdr.ID) == playbookID {
			return p, nil
		}
	}
	return "", fmt.Errorf("playbook %q not found in %s", playbookID, dir)
}

// SaveFile validates pb against rp and writes it atomically to path.
func SaveFile(path string, pb Playbook, rp config.RuntimeProfilesConfig) error {
	if err := Validate(pb, rp); err != nil {
		return err
	}
	out, err := yaml.Marshal(&pb)
	if err != nil {
		return fmt.Errorf("marshal playbook %s: %w", pb.ID, err)
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir playbooks dir: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".playbook-*.yaml")
	if err != nil {
		return fmt.Errorf("create temp playbook: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename playbook: %w", err)
	}
	cleanup = false
	return nil
}

// DeleteFile removes the YAML file for playbookID inside dir.
func DeleteFile(dir, playbookID string) error {
	path, err := FindPlaybookPath(dir, playbookID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("delete playbook %s: %w", playbookID, err)
	}
	return nil
}

func Validate(pb Playbook, rp config.RuntimeProfilesConfig) error {
	if strings.TrimSpace(pb.ID) == "" {
		return fmt.Errorf("playbook id is required")
	}
	if strings.TrimSpace(pb.WorkspaceMode) == "" {
		return fmt.Errorf("workspace_mode is required")
	}
	if pb.WorkspaceMode != "scratch_ro" && pb.WorkspaceMode != "git_worktree" {
		return fmt.Errorf("invalid workspace_mode %q", pb.WorkspaceMode)
	}
	if len(pb.Roles) == 0 {
		return fmt.Errorf("playbook %q: roles cannot be empty", pb.ID)
	}
	if p := strings.TrimSpace(pb.Orchestrator.Profile); p != "" {
		if _, ok := rp.Profiles[p]; !ok {
			return fmt.Errorf("playbook %q: orchestrator references unknown profile %q", pb.ID, p)
		}
	}
	for roleID, r := range pb.Roles {
		if r.Profile == "" {
			return fmt.Errorf("role %q missing profile", roleID)
		}
		if _, ok := rp.Profiles[r.Profile]; !ok {
			return fmt.Errorf("role %q references unknown profile %q", roleID, r.Profile)
		}
	}
	if len(pb.Stages) == 0 {
		return fmt.Errorf("playbook %q: stages cannot be empty", pb.ID)
	}

	seenIDs := map[string]bool{}
	if err := validateStageList(pb, pb.Stages, rp, seenIDs); err != nil {
		return err
	}
	if err := detectStageCycles(pb.Stages); err != nil {
		return err
	}
	return nil
}

func validateStageList(pb Playbook, stages []Stage, rp config.RuntimeProfilesConfig, seenIDs map[string]bool) error {
	topIDs := map[string]bool{}
	for _, s := range stages {
		if strings.TrimSpace(s.ID) == "" {
			return fmt.Errorf("stage with empty id")
		}
		if seenIDs[s.ID] {
			return fmt.Errorf("duplicate stage id %q", s.ID)
		}
		seenIDs[s.ID] = true
		topIDs[s.ID] = true
	}

	for _, s := range stages {
		if !validStageKinds[s.Kind] {
			return fmt.Errorf("stage %q has invalid kind %q", s.ID, s.Kind)
		}
		for _, dep := range s.DependsOn {
			if dep == s.ID {
				return fmt.Errorf("stage %q cannot depend on itself", s.ID)
			}
			if !topIDs[dep] && !seenIDs[dep] {
				return fmt.Errorf("stage %q depends_on unknown stage %q", s.ID, dep)
			}
		}

		switch s.Kind {
		case "parallel":
			if len(s.Tasks) == 0 {
				return fmt.Errorf("parallel stage %q needs tasks", s.ID)
			}
			for _, t := range s.Tasks {
				if _, ok := pb.Roles[t.Role]; !ok {
					return fmt.Errorf("parallel stage %q references unknown role %q", s.ID, t.Role)
				}
			}
		case "sequential":
			if _, ok := pb.Roles[s.Role]; !ok {
				return fmt.Errorf("sequential stage %q references unknown role %q", s.ID, s.Role)
			}
		case "command_gate":
			if strings.TrimSpace(s.Cmd) == "" {
				return fmt.Errorf("command_gate %q missing cmd", s.ID)
			}
			// Guard: destructive/external push commands blocked inside YAML command gates
			if IsDestructiveCommand(s.Cmd) {
				return fmt.Errorf("command_gate %q violates destructive guardrail", s.ID)
			}
		case "decision_gate":
			if len(s.Questions) == 0 {
				return fmt.Errorf("decision_gate %q requires >= 1 question", s.ID)
			}
			for _, q := range s.Questions {
				switch q.Kind {
				case "noul":
				case "choice":
					if len(q.Options) < 2 {
						return fmt.Errorf("decision_gate %q choice question %q needs >= 2 options", s.ID, q.ID)
					}
				case "score":
					if len(q.Scale) < 2 || len(q.Scale) > 10 {
						return fmt.Errorf("decision_gate %q score question %q needs 2..10 scale entries", s.ID, q.ID)
					}
				default:
					return fmt.Errorf("decision_gate %q question %q invalid kind %q", s.ID, q.ID, q.Kind)
				}
			}
		case "review_loop":
			if s.MaxLoops < 1 || s.MaxLoops > MaxAllowedLoops {
				return fmt.Errorf("review_loop %q max_loops=%d must be between 1 and %d", s.ID, s.MaxLoops, MaxAllowedLoops)
			}
			if _, ok := pb.Roles[s.ReviewerRole]; !ok {
				return fmt.Errorf("review_loop %q unknown reviewer_role %q", s.ID, s.ReviewerRole)
			}
			if _, ok := pb.Roles[s.AuthorRole]; !ok {
				return fmt.Errorf("review_loop %q unknown author_role %q", s.ID, s.AuthorRole)
			}
		case "loop_group":
			if s.MaxLoops < 1 || s.MaxLoops > MaxAllowedLoops {
				return fmt.Errorf("loop_group %q max_loops=%d must be between 1 and %d", s.ID, s.MaxLoops, MaxAllowedLoops)
			}
			if len(s.Stages) == 0 {
				return fmt.Errorf("loop_group %q stages cannot be empty", s.ID)
			}
			if err := validateStageList(pb, s.Stages, rp, seenIDs); err != nil {
				return err
			}
			if err := detectStageCycles(s.Stages); err != nil {
				return err
			}
		case "supervisor":
			if strings.TrimSpace(s.LeadRole) == "" {
				return fmt.Errorf("supervisor %q missing lead_role", s.ID)
			}
			if _, ok := pb.Roles[s.LeadRole]; !ok {
				return fmt.Errorf("supervisor %q unknown lead_role %q", s.ID, s.LeadRole)
			}
			if s.MaxTurns < 0 || s.MaxTurns > MaxSupervisorTurns {
				return fmt.Errorf("supervisor %q max_turns=%d must be between 0 and %d", s.ID, s.MaxTurns, MaxSupervisorTurns)
			}
			if s.MaxDelegations < 0 || s.MaxDelegations > MaxSupervisorDelegations {
				return fmt.Errorf("supervisor %q max_delegations=%d must be between 0 and %d", s.ID, s.MaxDelegations, MaxSupervisorDelegations)
			}
			if s.MaxParallelWorkers < 0 || s.MaxParallelWorkers > MaxSupervisorParallel {
				return fmt.Errorf("supervisor %q max_parallel_workers=%d must be between 0 and %d", s.ID, s.MaxParallelWorkers, MaxSupervisorParallel)
			}
			for _, w := range s.AllowedWorkers {
				if w == s.LeadRole {
					return fmt.Errorf("supervisor %q allowed_workers cannot include lead_role %q", s.ID, s.LeadRole)
				}
				if _, ok := pb.Roles[w]; !ok {
					return fmt.Errorf("supervisor %q allowed_workers references unknown role %q", s.ID, w)
				}
			}
			switch strings.ToLower(strings.TrimSpace(s.LeadHarness)) {
			case "", "auto", "native_go", "cli":
			default:
				return fmt.Errorf("supervisor %q invalid lead_harness %q (expected auto|native_go|cli)", s.ID, s.LeadHarness)
			}
			if s.DecisionRouter != nil {
				mc := s.DecisionRouter.MinConfidence
				if mc != 0 && (mc < 0.5 || mc > 1.0) {
					return fmt.Errorf("supervisor %q decision_router.min_confidence=%.2f must be between 0.5 and 1.0", s.ID, mc)
				}
				if fc := strings.TrimSpace(s.DecisionRouter.FastCoderRole); fc != "" {
					if fc == s.LeadRole {
						return fmt.Errorf("supervisor %q decision_router.fast_coder_role cannot be lead_role %q", s.ID, s.LeadRole)
					}
					if _, ok := pb.Roles[fc]; !ok {
						return fmt.Errorf("supervisor %q decision_router.fast_coder_role references unknown role %q", s.ID, fc)
					}
				}
				if rv := strings.TrimSpace(s.DecisionRouter.ReviewerRole); rv != "" {
					if rv == s.LeadRole {
						return fmt.Errorf("supervisor %q decision_router.reviewer_role cannot be lead_role %q", s.ID, s.LeadRole)
					}
					if _, ok := pb.Roles[rv]; !ok {
						return fmt.Errorf("supervisor %q decision_router.reviewer_role references unknown role %q", s.ID, rv)
					}
				}
			}
		case "hitl_gate":
			// Policy OK: explicit approval gate
		}
	}
	return nil
}

func detectStageCycles(stages []Stage) error {
	adj := map[string][]string{}
	for _, s := range stages {
		adj[s.ID] = s.DependsOn
	}
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("cycle detected in stage depends_on involving %q", id)
		case visited:
			return nil
		}
		state[id] = visiting
		for _, dep := range adj[id] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = visited
		return nil
	}
	for _, s := range stages {
		if err := visit(s.ID); err != nil {
			return err
		}
	}
	return nil
}
