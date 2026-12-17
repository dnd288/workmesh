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

// ReboundRole describes a Playbook role whose missing runner was rebound to an active runner.
type ReboundRole struct {
	PlaybookID string `json:"playbookId"`
	RoleID     string `json:"roleId"`
	From       string `json:"from"`
	To         string `json:"to"`
}

var preferredRunnerOrder = []string{
	"agy",
	"claude",
	"codex",
	"muse",
	"omp",
	"opencode",
	"pi",
	"deepseek_api",
	"openai_api",
	"anthropic_api",
	"openrouter_api",
}

// RebindOrphanedRoles scans all YAML files in playbooksDir and rebinds any role whose
// runner profile is absent from rp.Profiles to an available runner (choosing a second
// distinct runner for reviewer/qa/hr/audit roles when possible). Harness-specific Model
// overrides are cleared when switching runners.
func RebindOrphanedRoles(playbooksDir string, rp config.RuntimeProfilesConfig) ([]ReboundRole, error) {
	if len(rp.Profiles) == 0 {
		return nil, fmt.Errorf("cannot rebind playbook roles: no active profiles")
	}
	if strings.TrimSpace(playbooksDir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(playbooksDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read playbooks dir %s: %w", playbooksDir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	ordered := orderedActiveRunners(rp.Profiles)
	primary := ordered[0]
	reviewer := primary
	if len(ordered) >= 2 {
		reviewer = ordered[1]
	}

	var changes []ReboundRole
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		path := filepath.Join(playbooksDir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read playbook %s: %w", path, err)
		}
		var pb Playbook
		if err := yaml.Unmarshal(raw, &pb); err != nil {
			return nil, fmt.Errorf("parse playbook %s: %w", path, err)
		}

		roleIDs := make([]string, 0, len(pb.Roles))
		for id := range pb.Roles {
			roleIDs = append(roleIDs, id)
		}
		sort.Strings(roleIDs)

		modified := false
		for _, roleID := range roleIDs {
			role := pb.Roles[roleID]
			if _, ok := rp.Profiles[role.Profile]; ok {
				continue
			}
			target := primary
			lowRole := strings.ToLower(roleID)
			if len(ordered) >= 2 &&
				(strings.Contains(lowRole, "review") ||
					strings.Contains(lowRole, "qa") ||
					strings.Contains(lowRole, "hr") ||
					strings.Contains(lowRole, "audit")) {
				target = reviewer
			}
			changes = append(changes, ReboundRole{
				PlaybookID: pb.ID,
				RoleID:     roleID,
				From:       role.Profile,
				To:         target,
			})
			role.Profile = target
			role.Model = ""
			pb.Roles[roleID] = role
			modified = true
		}

		if modified {
			if err := SaveFile(path, pb, rp); err != nil {
				return nil, fmt.Errorf("save rebound playbook %s: %w", path, err)
			}
		}
	}
	return changes, nil
}

func orderedActiveRunners(profiles map[string]config.ProfileConfig) []string {
	seen := make(map[string]bool, len(profiles))
	out := make([]string, 0, len(profiles))
	for _, id := range preferredRunnerOrder {
		if _, ok := profiles[id]; ok {
			out = append(out, id)
			seen[id] = true
		}
	}
	var rest []string
	for id := range profiles {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}
