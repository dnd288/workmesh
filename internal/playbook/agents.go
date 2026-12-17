package playbook

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxRoleMemoryBytes = 64 * 1024

var validSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidateSlug checks that an identifier (role ID, playbook ID, or skill slug) is path-safe.
func ValidateSlug(s string) error {
	trimmed := strings.TrimSpace(s)
	if !validSlugRe.MatchString(trimmed) {
		return fmt.Errorf("invalid identifier %q (must match ^[a-z0-9][a-z0-9_-]{0,63}$)", s)
	}
	return nil
}

// RolePersona combines a Playbook Role's runtime settings with its OpenClaw/Multica-style
// SOUL.md identity, persistent MEMORY.md knowledge, and role-local/shared skills.
type RolePersona struct {
	PlaybookID        string   `json:"playbookId"`
	RoleID            string   `json:"roleId"`
	Label             string   `json:"label"`
	Mention           string   `json:"mention"`
	Profile           string   `json:"profile"`
	Model             string   `json:"model,omitempty"`
	Skills            []string `json:"skills,omitempty"`
	LocalSkills       []string `json:"localSkills,omitempty"`
	CanWriteArtifacts []string `json:"canWriteArtifacts,omitempty"`
	SoulMD            string   `json:"soulMd"`
	MemoryMD          string   `json:"memoryMd"`
	SoulPath          string   `json:"soulPath,omitempty"`
	MemoryPath        string   `json:"memoryPath,omitempty"`
	SkillsDir         string   `json:"skillsDir,omitempty"`
}

// SkillDoc represents a reusable SKILL.md module (either shared in skills/ or role-local).
type SkillDoc struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Path        string `json:"path,omitempty"`
	Scope       string `json:"scope"` // "shared" or "role"
}

// RoleDir returns <agentsDir>/<playbookID>/<roleID> after validating path safety.
func RoleDir(agentsDir, playbookID, roleID string) (string, error) {
	if strings.TrimSpace(agentsDir) == "" {
		return "", fmt.Errorf("agents directory is not configured")
	}
	if err := ValidateSlug(playbookID); err != nil {
		return "", fmt.Errorf("invalid playbook id: %w", err)
	}
	if err := ValidateSlug(roleID); err != nil {
		return "", fmt.Errorf("invalid role id: %w", err)
	}
	return filepath.Join(agentsDir, playbookID, roleID), nil
}

// LoadRolePersona loads SOUL.md, MEMORY.md, and role-local skills for a role.
// Missing files cleanly return empty strings without failing.
func LoadRolePersona(agentsDir, playbookID, roleID string, role Role) RolePersona {
	skillsCopy := append([]string(nil), role.Skills...)
	canWriteCopy := append([]string(nil), role.CanWriteArtifacts...)
	out := RolePersona{
		PlaybookID:        playbookID,
		RoleID:            roleID,
		Label:             role.Label,
		Mention:           role.Mention,
		Profile:           role.Profile,
		Model:             role.Model,
		Skills:            skillsCopy,
		CanWriteArtifacts: canWriteCopy,
	}

	dir, err := RoleDir(agentsDir, playbookID, roleID)
	if err != nil {
		return out
	}

	soulPath := filepath.Join(dir, "SOUL.md")
	memPath := filepath.Join(dir, "MEMORY.md")
	roleSkillsDir := filepath.Join(dir, "skills")

	out.SoulPath = soulPath
	out.MemoryPath = memPath
	out.SkillsDir = roleSkillsDir

	if raw, err := os.ReadFile(soulPath); err == nil {
		out.SoulMD = string(raw)
	}
	if raw, err := os.ReadFile(memPath); err == nil {
		out.MemoryMD = string(raw)
	}

	localDocs := listSkillsInDir(roleSkillsDir, "role")
	for _, sd := range localDocs {
		out.LocalSkills = append(out.LocalSkills, sd.Slug)
	}
	return out
}

// SaveRolePersona atomically writes SOUL.md and MEMORY.md under <agentsDir>/<playbookID>/<roleID>/.
func SaveRolePersona(agentsDir, playbookID, roleID, soulMD, memoryMD string) error {
	dir, err := RoleDir(agentsDir, playbookID, roleID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir role persona dir: %w", err)
	}
	if err := atomicWriteFile(filepath.Join(dir, "SOUL.md"), []byte(soulMD), 0o644); err != nil {
		return fmt.Errorf("write SOUL.md: %w", err)
	}
	if len(memoryMD) > maxRoleMemoryBytes {
		memoryMD = memoryMD[:maxRoleMemoryBytes]
	}
	if err := atomicWriteFile(filepath.Join(dir, "MEMORY.md"), []byte(memoryMD), 0o644); err != nil {
		return fmt.Errorf("write MEMORY.md: %w", err)
	}
	return nil
}

// SaveRoleMemory atomically persists MEMORY.md (capped at 64 KB) after an execution attempt.
func SaveRoleMemory(agentsDir, playbookID, roleID, memoryMD string) error {
	dir, err := RoleDir(agentsDir, playbookID, roleID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir role persona dir: %w", err)
	}
	if len(memoryMD) > maxRoleMemoryBytes {
		memoryMD = memoryMD[:maxRoleMemoryBytes]
	}
	return atomicWriteFile(filepath.Join(dir, "MEMORY.md"), []byte(memoryMD), 0o644)
}

// DeleteRolePersonaDir removes <agentsDir>/<playbookID>/<roleID>/ if it exists.
func DeleteRolePersonaDir(agentsDir, playbookID, roleID string) error {
	dir, err := RoleDir(agentsDir, playbookID, roleID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// ListSkills returns all shared SKILL.md bundles inside skillsDir sorted by slug.
func ListSkills(skillsDir string) []SkillDoc {
	return listSkillsInDir(skillsDir, "shared")
}

// ListRoleLocalSkills returns SKILL.md bundles scoped specifically to one playbook role.
func ListRoleLocalSkills(agentsDir, playbookID, roleID string) []SkillDoc {
	dir, err := RoleDir(agentsDir, playbookID, roleID)
	if err != nil {
		return nil
	}
	return listSkillsInDir(filepath.Join(dir, "skills"), "role")
}

func listSkillsInDir(dir, scope string) []SkillDoc {
	if strings.TrimSpace(dir) == "" {
		return []SkillDoc{}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []SkillDoc{}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	out := make([]SkillDoc, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		slug := e.Name()
		if ValidateSlug(slug) != nil {
			continue
		}
		skillFile := filepath.Join(dir, slug, "SKILL.md")
		raw, err := os.ReadFile(skillFile)
		if err != nil {
			continue
		}
		content := string(raw)
		name, desc := parseSkillFrontmatter(content)
		if name == "" {
			name = slug
		}
		out = append(out, SkillDoc{
			Slug:        slug,
			Name:        name,
			Description: desc,
			Content:     content,
			Path:        skillFile,
			Scope:       scope,
		})
	}
	return out
}

// SaveSkill writes a shared skill SKILL.md atomically to <skillsDir>/<slug>/SKILL.md.
func SaveSkill(skillsDir, slug, content string) error {
	if strings.TrimSpace(skillsDir) == "" {
		return fmt.Errorf("skills directory is not configured")
	}
	if err := ValidateSlug(slug); err != nil {
		return fmt.Errorf("invalid skill slug: %w", err)
	}
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("skill content cannot be empty")
	}
	targetDir := filepath.Join(skillsDir, slug)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("mkdir skill dir: %w", err)
	}
	return atomicWriteFile(filepath.Join(targetDir, "SKILL.md"), []byte(content), 0o644)
}

// SaveRoleLocalSkill writes a role-scoped SKILL.md atomically to <agentsDir>/<pb>/<role>/skills/<slug>/SKILL.md.
func SaveRoleLocalSkill(agentsDir, playbookID, roleID, slug, content string) error {
	roleDir, err := RoleDir(agentsDir, playbookID, roleID)
	if err != nil {
		return err
	}
	return SaveSkill(filepath.Join(roleDir, "skills"), slug, content)
}

// DeleteSkill removes <skillsDir>/<slug>/ cleanly.
func DeleteSkill(skillsDir, slug string) error {
	if strings.TrimSpace(skillsDir) == "" {
		return fmt.Errorf("skills directory is not configured")
	}
	if err := ValidateSlug(slug); err != nil {
		return fmt.Errorf("invalid skill slug: %w", err)
	}
	return os.RemoveAll(filepath.Join(skillsDir, slug))
}

func parseSkillFrontmatter(content string) (string, string) {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "---") {
		return "", ""
	}
	rest := strings.TrimPrefix(trimmed, "---")
	rest = strings.TrimLeft(rest, "\r\n")
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return "", ""
	}
	fmBlock := rest[:endIdx]
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(fmBlock), &fm); err != nil {
		return "", ""
	}
	return strings.TrimSpace(fm.Name), strings.TrimSpace(fm.Description)
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".workmesh-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
