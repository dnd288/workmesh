package telemetry

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"workmesh/internal/domain"
)

const DefaultMaxPayloadBytes = 64 * 1024

var (
	reBearerToken   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	reOpenAIKey     = regexp.MustCompile(`\bsk-(?:proj-|ant-[a-z0-9-]+-)?[A-Za-z0-9_-]{16,}\b`)
	reGoogleKey     = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{25,}\b`)
	reGitHubToken   = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{20,}\b`)
	reWorkmeshToken = regexp.MustCompile(`\bwm_[0-9a-f]{32,}\b`)
	reHeaderSecret  = regexp.MustCompile(`(?i)((?:x-api-key|authorization|api[-_]?key|attempt_token|access_token|secret)\s*[:=]\s*["']?)([A-Za-z0-9._~+/=-]{8,})(["']?)`)
)

// Redactor masks credentials, bearer tokens, API keys, and configured literal secrets.
type Redactor struct {
	literals []string
}

// NewRedactor builds a Redactor including optional explicit runtime secrets (len >= 8).
func NewRedactor(secrets ...string) *Redactor {
	seen := make(map[string]bool)
	var lits []string
	for _, s := range secrets {
		t := strings.TrimSpace(s)
		if len(t) < 8 || seen[t] {
			continue
		}
		seen[t] = true
		lits = append(lits, t)
	}
	// Replace longest literals first to avoid partial mask collisions.
	sort.Slice(lits, func(i, j int) bool {
		if len(lits[i]) == len(lits[j]) {
			return lits[i] < lits[j]
		}
		return len(lits[i]) > len(lits[j])
	})
	return &Redactor{literals: lits}
}

// Redact replaces known secret patterns and literal credentials inside s.
func (r *Redactor) Redact(s string) string {
	if s == "" {
		return ""
	}
	out := s
	if r != nil {
		for _, lit := range r.literals {
			if strings.Contains(out, lit) {
				out = strings.ReplaceAll(out, lit, "[REDACTED]")
			}
		}
	}
	out = reBearerToken.ReplaceAllString(out, "Bearer [REDACTED]")
	out = reOpenAIKey.ReplaceAllString(out, "[REDACTED_API_KEY]")
	out = reGoogleKey.ReplaceAllString(out, "[REDACTED_GOOGLE_KEY]")
	out = reGitHubToken.ReplaceAllString(out, "[REDACTED_GITHUB_TOKEN]")
	out = reWorkmeshToken.ReplaceAllString(out, "[REDACTED_WORKMESH_TOKEN]")
	out = reHeaderSecret.ReplaceAllString(out, `${1}[REDACTED]${3}`)
	return out
}

// CapAndRedact redacts secrets and caps s to maxBytes along valid UTF-8 boundaries.
func (r *Redactor) CapAndRedact(s string, maxBytes int) (string, bool) {
	redacted := r.Redact(s)
	if maxBytes <= 0 || len(redacted) <= maxBytes {
		return redacted, false
	}
	suffix := "\n...[truncated]"
	limit := maxBytes - len(suffix)
	if limit < 0 {
		limit = maxBytes
	}
	if limit > len(redacted) {
		limit = len(redacted)
	}
	for limit > 0 && !utf8.RuneStart(redacted[limit]) {
		limit--
	}
	if limit <= 0 && len(redacted) > 0 {
		return suffix, true
	}
	return redacted[:limit] + suffix, true
}

// RedactPayload scrubs all text fields in p and enforces maxBytes per blob.
func (r *Redactor) RedactPayload(p domain.TracePayload, maxBytes int) domain.TracePayload {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxPayloadBytes
	}
	var truncAny bool
	capField := func(v string) string {
		if v == "" {
			return ""
		}
		res, trunc := r.CapAndRedact(v, maxBytes)
		if trunc {
			truncAny = true
		}
		return res
	}
	p.SystemPrompt = capField(p.SystemPrompt)
	p.Prompt = capField(p.Prompt)
	p.ToolArgs = capField(p.ToolArgs)
	p.ToolOutput = capField(p.ToolOutput)
	p.Output = capField(p.Output)
	p.Stderr = capField(p.Stderr)
	p.ErrorBody = capField(p.ErrorBody)
	if len(p.Extra) > 0 {
		cleanExtra := make(map[string]any, len(p.Extra))
		for k, v := range p.Extra {
			if str, ok := v.(string); ok {
				cleanExtra[k] = capField(str)
			} else {
				cleanExtra[k] = v
			}
		}
		p.Extra = cleanExtra
	}
	p.Truncated = p.Truncated || truncAny
	return p
}
