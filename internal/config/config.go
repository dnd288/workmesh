package config

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Port            int
	Bind            string
	Tailscale       bool
	TailscaleIP     string
	DBPath             string
	DataDir            string
	SecretsPath        string
	ProfilesPath       string
	PlaybooksDir       string
	SkillsDir          string
	AgentsDir          string
	HMACSecret         string
	CRMURL             string
	CRMAPIToken        string
	CRMMockMode        bool
	CVDir              string
	MeworkURL          string
	MeworkSecret       string
	JevAPIKey          string
	GeminiAPIKey       string
	DeepSeekAPIKey     string
	OpenAIAPIKey       string
	AnthropicAPIKey    string
	OpenRouterAPIKey   string
	CustomOpenAIAPIKey string
	GitHubToken        string
	MelloAPIKey        string
	MelloBaseURL       string
	BlazoEndpoint      string
	SelfBinPath        string

	RuntimeProfiles RuntimeProfilesConfig
}

// CollectSecrets returns non-empty configured credential strings so loggers and trace stores can scrub them.
func (c *Config) CollectSecrets() []string {
	if c == nil {
		return nil
	}
	return []string{
		c.DeepSeekAPIKey,
		c.OpenAIAPIKey,
		c.AnthropicAPIKey,
		c.OpenRouterAPIKey,
		c.GeminiAPIKey,
		c.JevAPIKey,
		c.CustomOpenAIAPIKey,
		c.HMACSecret,
		c.MeworkSecret,
		c.CRMAPIToken,
		c.GitHubToken,
		c.MelloAPIKey,
	}
}

type RuntimeProfilesConfig struct {
	DefaultEvaluator  string                      `yaml:"default_evaluator,omitempty" json:"defaultEvaluator,omitempty"`
	Orchestrator      OrchestratorConfig          `yaml:"orchestrator,omitempty" json:"orchestrator,omitempty"`
	Evaluators        map[string]EvaluatorConfig  `yaml:"evaluators" json:"evaluators"`
	PermissionPresets map[string]PermissionPreset `yaml:"permission_presets" json:"permissionPresets"`
	Profiles          map[string]ProfileConfig    `yaml:"profiles" json:"profiles"`
}

type OrchestratorConfig struct {
	Enabled         *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Profile         string `yaml:"profile,omitempty" json:"profile,omitempty"`
	Model           string `yaml:"model,omitempty" json:"model,omitempty"`
	MaxContextBytes int    `yaml:"max_context_bytes,omitempty" json:"maxContextBytes,omitempty"`
	TimeoutMs       int    `yaml:"timeout_ms,omitempty" json:"timeoutMs,omitempty"`
}

func (c OrchestratorConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type EvaluatorConfig struct {
	Kind                string `yaml:"kind,omitempty" json:"kind,omitempty"`
	BaseURL             string `yaml:"base_url" json:"baseUrl"`
	Model               string `yaml:"model" json:"model"`
	APIKeyEnv           string `yaml:"api_key_env" json:"apiKeyEnv"`
	TimeoutMs           int    `yaml:"timeout_ms" json:"timeoutMs"`
	MaxStateTokens      int    `yaml:"max_state_tokens" json:"maxStateTokens"`
	MaxQuestionTokens   int    `yaml:"max_question_tokens" json:"maxQuestionTokens"`
	AllowLongContext262 bool   `yaml:"allow_long_context_262k" json:"allowLongContext262k"`
	FallbackProfile     string `yaml:"fallback_profile" json:"fallbackProfile"`
}

type PermissionPreset struct {
	Read          string `yaml:"read" json:"read"`
	WriteWorktree string `yaml:"write_worktree" json:"writeWorktree"`
	ExternalWrite string `yaml:"external_write" json:"externalWrite"`
	Destructive   string `yaml:"destructive" json:"destructive"`
}

type ProfileConfig struct {
	Executor       string   `yaml:"executor" json:"executor"`
	Provider       string   `yaml:"provider,omitempty" json:"provider,omitempty"`
	BaseURL        string   `yaml:"base_url,omitempty" json:"baseUrl,omitempty"`
	APIKeyEnv      string   `yaml:"api_key_env,omitempty" json:"apiKeyEnv,omitempty"`
	Model          string   `yaml:"model,omitempty" json:"model,omitempty"`
	Binary         string   `yaml:"binary,omitempty" json:"binary,omitempty"`
	UnsetEnv       []string `yaml:"unset_env,omitempty" json:"unsetEnv,omitempty"`
	Permissions    string   `yaml:"permissions" json:"permissions"`
	TimeoutSec     int      `yaml:"timeout_sec" json:"timeoutSec"`
	MaxTime        string   `yaml:"max_time,omitempty" json:"maxTime,omitempty"`
	RetryOnSignals []string `yaml:"retry_on_signals,omitempty" json:"retryOnSignals,omitempty"`
	Fallback       []string `yaml:"fallback,omitempty" json:"fallback,omitempty"`
	Skills         []string `yaml:"skills,omitempty" json:"skills,omitempty"`
}

type ToolCheck struct {
	Name      string `json:"name"`
	Required  bool   `json:"required"`
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Note      string `json:"note,omitempty"`
}

type HealthReport struct {
	Status          string      `json:"status"`
	Tools           []ToolCheck `json:"tools"`
	EnvFlags        map[string]bool `json:"envFlags"`
	TailscaleIP     string      `json:"tailscaleIp,omitempty"`
	DBWritable      bool        `json:"dbWritable"`
	ProfilesLoaded  int         `json:"profilesLoaded"`
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	return v == "1" || v == "true" || v == "yes"
}

func Load() (*Config, error) {
	dataDir := envOr("WORKMESH_DATA_DIR", "data")
	secretsPath := filepath.Join(dataDir, "secrets.env")
	LoadEnvFiles(false, ".env", secretsPath)

	port, err := strconv.Atoi(envOr("WORKMESH_PORT", "3090"))
	if err != nil || port <= 0 {
		port = 3090
	}
	selfBin, _ := os.Executable()
	cfg := &Config{
		Port:         port,
		Bind:         envOr("WORKMESH_BIND", "127.0.0.1"),
		Tailscale:    envBool("WORKMESH_TAILSCALE", false),
		TailscaleIP:  DetectTailscaleIP(),
		DBPath:       envOr("WORKMESH_DB_PATH", filepath.Join(dataDir, "workmesh.db")),
		DataDir:      dataDir,
		SecretsPath:  secretsPath,
		ProfilesPath: envOr("WORKMESH_PROFILES_PATH", "configs/runtime-profiles.yaml"),
		PlaybooksDir: envOr("WORKMESH_PLAYBOOKS_DIR", "playbooks"),
		SkillsDir:    envOr("WORKMESH_SKILLS_DIR", "skills"),
		AgentsDir:    envOr("WORKMESH_AGENTS_DIR", "agents"),
		HMACSecret:   envOr("WORKMESH_HMAC_SECRET", "workmesh-dev-hmac-secret"),
		SelfBinPath:  selfBin,
	}
	cfg.RefreshFromEnv()

	if _, err := os.Stat(cfg.ProfilesPath); err == nil {
		rp, err := LoadRuntimeProfiles(cfg.ProfilesPath, cfg.SkillsDir)
		if err != nil {
			return nil, err
		}
		cfg.RuntimeProfiles = rp
	}
	return cfg, nil
}

// RefreshFromEnv reloads environment variables (including managed secrets) into Config fields.
func (c *Config) RefreshFromEnv() {
	if c == nil {
		return
	}
	c.CRMURL = envOr("WORKMESH_CRM_URL", "")
	c.CRMAPIToken = envOr("CRM_API_TOKEN", "")
	c.CRMMockMode = envBool("CRM_MOCK_MODE", c.CRMURL == "")
	c.CVDir = envOr("WORKMESH_CV_DIR", "")
	c.MeworkURL = envOr("WORKMESH_MEWORK_URL", "")
	c.MeworkSecret = envOr("MEWORK_WEBHOOK_SECRET", envOr("WORKMESH_HMAC_SECRET", "workmesh-dev-hmac-secret"))
	c.JevAPIKey = envOr("TYPESAFE_JEV_API_KEY", "")
	c.GeminiAPIKey = envOr("GEMINI_API_KEY", envOr("GOOGLE_API_KEY", ""))
	c.DeepSeekAPIKey = envOr("DEEPSEEK_API_KEY", "")
	c.OpenAIAPIKey = envOr("OPENAI_API_KEY", "")
	c.AnthropicAPIKey = envOr("ANTHROPIC_API_KEY", "")
	c.OpenRouterAPIKey = envOr("OPENROUTER_API_KEY", "")
	c.CustomOpenAIAPIKey = envOr("CUSTOM_OPENAI_API_KEY", "")
	c.GitHubToken = envOr("GITHUB_TOKEN", "")
	c.MelloAPIKey = envOr("MELLO_API_KEY", "")
	c.MelloBaseURL = envOr("MELLO_BASE_URL", "")
	c.BlazoEndpoint = envOr("BLAZO_ENDPOINT", envOr("OTEL_EXPORTER_OTLP_ENDPOINT", ""))
}

// SaveRuntimeProfiles validates rp against skillsDir and writes it atomically to path.
func SaveRuntimeProfiles(path string, rp RuntimeProfilesConfig, skillsDir string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("profiles path cannot be empty")
	}
	if err := ValidateRuntimeProfiles(rp, skillsDir); err != nil {
		return err
	}
	out, err := yaml.Marshal(&rp)
	if err != nil {
		return fmt.Errorf("marshal runtime profiles: %w", err)
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir profiles dir: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".runtime-profiles-*.yaml")
	if err != nil {
		return fmt.Errorf("create temp profiles file: %w", err)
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
		return fmt.Errorf("rename runtime profiles: %w", err)
	}
	cleanup = false
	return nil
}

func LoadRuntimeProfiles(path, skillsDir string) (RuntimeProfilesConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return RuntimeProfilesConfig{}, fmt.Errorf("read runtime profiles %s: %w", path, err)
	}
	var rp RuntimeProfilesConfig
	if err := yaml.Unmarshal(raw, &rp); err != nil {
		return RuntimeProfilesConfig{}, fmt.Errorf("parse runtime profiles %s: %w", path, err)
	}
	if err := ValidateRuntimeProfiles(rp, skillsDir); err != nil {
		return RuntimeProfilesConfig{}, err
	}
	return rp, nil
}

var validExecutors = map[string]bool{
	"api": true, "claude": true, "agy": true, "opencode": true,
	"pi": true, "codex": true, "muse": true, "omp": true,
}

func ValidateRuntimeProfiles(rp RuntimeProfilesConfig, skillsDir string) error {
	if len(rp.Profiles) == 0 {
		return fmt.Errorf("runtime-profiles.yaml: profiles cannot be empty")
	}
	defaultEval := strings.TrimSpace(rp.DefaultEvaluator)
	if defaultEval != "" && !strings.EqualFold(defaultEval, "auto") {
		if _, ok := rp.Evaluators[defaultEval]; !ok {
			return fmt.Errorf("default_evaluator references missing evaluator %q", defaultEval)
		}
	}
	if p := strings.TrimSpace(rp.Orchestrator.Profile); p != "" {
		if _, ok := rp.Profiles[p]; !ok {
			return fmt.Errorf("orchestrator references missing profile %q", p)
		}
	}
	for name, ev := range rp.Evaluators {
		if k := strings.ToLower(strings.TrimSpace(ev.Kind)); k != "" && k != "jev" && k != "gemini_decision" {
			return fmt.Errorf("evaluator %q has invalid kind %q (must be jev or gemini_decision)", name, ev.Kind)
		}
		if ev.FallbackProfile != "" {
			if _, ok := rp.Profiles[ev.FallbackProfile]; !ok {
				return fmt.Errorf("evaluator %q references missing fallback_profile %q", name, ev.FallbackProfile)
			}
		}
	}
	for name, prof := range rp.Profiles {
		if !validExecutors[prof.Executor] {
			return fmt.Errorf("profile %q has invalid executor %q", name, prof.Executor)
		}
		if prof.Permissions != "" {
			if _, ok := rp.PermissionPresets[prof.Permissions]; !ok {
				return fmt.Errorf("profile %q references missing permissions preset %q", name, prof.Permissions)
			}
		}
		for _, fb := range prof.Fallback {
			if _, ok := rp.Profiles[fb]; !ok {
				return fmt.Errorf("profile %q references missing fallback profile %q", name, fb)
			}
		}
		if skillsDir != "" {
			for _, sk := range prof.Skills {
				skillFile := filepath.Join(skillsDir, sk, "SKILL.md")
				if _, err := os.Stat(skillFile); err != nil {
					return fmt.Errorf("profile %q references missing skill file %s", name, skillFile)
				}
			}
		}
	}
	// Cycle detection in fallback chains
	for name := range rp.Profiles {
		seen := map[string]bool{}
		if err := detectFallbackCycle(name, rp.Profiles, seen); err != nil {
			return err
		}
	}
	return nil
}

func detectFallbackCycle(cur string, profiles map[string]ProfileConfig, seen map[string]bool) error {
	if seen[cur] {
		return fmt.Errorf("runtime-profiles.yaml: cyclic fallback detected at %q", cur)
	}
	seen[cur] = true
	for _, next := range profiles[cur].Fallback {
		cp := make(map[string]bool, len(seen))
		for k, v := range seen {
			cp[k] = v
		}
		if err := detectFallbackCycle(next, profiles, cp); err != nil {
			return err
		}
	}
	return nil
}

func DetectTailscaleIP() string {
	if iface, err := net.InterfaceByName("tailscale0"); err == nil {
		if addrs, err := iface.Addrs(); err == nil {
			for _, a := range addrs {
				if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
					return ipnet.IP.To4().String()
				}
			}
		}
	}
	out, err := exec.Command("tailscale", "ip", "-4").Output()
	if err == nil {
		ip := strings.TrimSpace(strings.Split(string(out), "\n")[0])
		if net.ParseIP(ip) != nil {
			return ip
		}
	}
	return ""
}

func CheckBinary(name, explicitPath string, required bool, note string) ToolCheck {
	tc := ToolCheck{Name: name, Required: required, Note: note}
	if explicitPath != "" {
		if info, err := os.Stat(explicitPath); err == nil && !info.IsDir() {
			tc.Available = true
			tc.Path = explicitPath
			return tc
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		tc.Available = true
		tc.Path = p
		return tc
	}
	if home, herr := os.UserHomeDir(); herr == nil && strings.TrimSpace(home) != "" {
		candidates := []string{
			filepath.Join(home, ".local", "bin", name),
			filepath.Join(home, ".local", "share", "mise", "shims", name),
			filepath.Join(home, ".local", "state", "omarchy", "agent-accounts", "bin", name),
		}
		for _, cand := range candidates {
			if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				tc.Available = true
				tc.Path = cand
				return tc
			}
		}
	}
	tc.Available = false
	return tc
}

func (c *Config) BuildHealthReport(dbWritable bool) HealthReport {
	var checks []ToolCheck

	// Core tools
	checks = append(checks,
		CheckBinary("git", "", true, "Core VCS & worktrees"),
		CheckBinary("dotnet", "", false, "Required for TDAH .NET Playbook"),
		CheckBinary("gh", "", false, "GitHub Issues/PRs adapter"),
		CheckBinary("libreoffice", "", false, "Doc & PDF conversion"),
		CheckBinary("pdftotext", "", false, "PDF text extraction"),
		CheckBinary("openspec", "", false, "Optional: fallback workmesh step validate-openspec active"),
		CheckBinary("mello-cli", "", false, "Optional Phase 3 one-way Mello export"),
	)

	// Profiles' CLI binaries + real host auth/config readiness
	profileNames := make([]string, 0, len(c.RuntimeProfiles.Profiles))
	for k := range c.RuntimeProfiles.Profiles {
		profileNames = append(profileNames, k)
	}
	sort.Strings(profileNames)
	for _, k := range profileNames {
		p := c.RuntimeProfiles.Profiles[k]
		st := CheckRunnerStatus(k, p)
		displayName := "cli:" + k + " (" + p.Executor + ")"
		if p.Executor == "api" {
			displayName = "profile:" + k
		}
		loc := st.BinaryPath
		if loc == "" && p.Executor == "api" {
			loc = p.BaseURL
		}
		checks = append(checks, ToolCheck{
			Name:      displayName,
			Required:  false,
			Available: st.Ready,
			Path:      loc,
			Note:      st.Reason,
		})
	}

	envFlags := map[string]bool{
		"TYPESAFE_JEV_API_KEY":  strings.TrimSpace(c.JevAPIKey) != "",
		"GEMINI_API_KEY":        strings.TrimSpace(c.GeminiAPIKey) != "",
		"DEEPSEEK_API_KEY":      strings.TrimSpace(c.DeepSeekAPIKey) != "",
		"OPENAI_API_KEY":        strings.TrimSpace(c.OpenAIAPIKey) != "",
		"ANTHROPIC_API_KEY":     strings.TrimSpace(c.AnthropicAPIKey) != "",
		"OPENROUTER_API_KEY":    strings.TrimSpace(c.OpenRouterAPIKey) != "",
		"CUSTOM_OPENAI_API_KEY": strings.TrimSpace(c.CustomOpenAIAPIKey) != "",
		"CRM_API_TOKEN":         strings.TrimSpace(c.CRMAPIToken) != "",
		"CRM_MOCK_MODE":         c.CRMMockMode,
		"MEWORK_CONFIGURED":     strings.TrimSpace(c.MeworkURL) != "",
		"BLAZO_CONFIGURED":      strings.TrimSpace(c.BlazoEndpoint) != "",
	}

	return HealthReport{
		Status:         "ok",
		Tools:          checks,
		EnvFlags:       envFlags,
		TailscaleIP:    c.TailscaleIP,
		DBWritable:     dbWritable,
		ProfilesLoaded: len(c.RuntimeProfiles.Profiles),
	}
}
