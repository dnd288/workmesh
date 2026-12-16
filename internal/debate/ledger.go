package debate

import (
	"fmt"
	"strings"

	"workmesh/internal/domain"
)

// HasOpenBlockingFindings reports whether any finding in findings is still OPEN
// (not dismissed/overridden by human verdict) and matches one of triggerSeverities.
// When triggerSeverities is empty, it defaults to HALLUCINATION and MUST_FIX.
func HasOpenBlockingFindings(findings []domain.DebateFinding, triggerSeverities []string) bool {
	sevSet := make(map[string]bool, len(triggerSeverities))
	if len(triggerSeverities) == 0 {
		sevSet[domain.SeverityHallucination] = true
		sevSet[domain.SeverityMustFix] = true
	} else {
		for _, s := range triggerSeverities {
			norm := strings.ToUpper(strings.TrimSpace(s))
			if norm != "" {
				sevSet[norm] = true
			}
		}
	}

	for _, f := range findings {
		if !isFindingOpen(f) {
			continue
		}
		sev := strings.ToUpper(strings.TrimSpace(f.Severity))
		if sevSet[sev] {
			return true
		}
	}
	return false
}

func isFindingOpen(f domain.DebateFinding) bool {
	verdict := strings.ToUpper(strings.TrimSpace(f.HumanVerdict))
	if verdict == domain.VerdictDismissed || verdict == domain.VerdictOverridden {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(f.Status))
	return status == "" || status == domain.FindingOpen
}

// FormatFindingsPrompt formats debate findings into a deterministic Markdown ledger prompt
// for author revision or reviewer audit stages.
func FormatFindingsPrompt(findings []domain.DebateFinding) string {
	if len(findings) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("### Debate Findings Ledger\n")
	for _, f := range findings {
		status := strings.TrimSpace(f.Status)
		if status == "" {
			status = domain.FindingOpen
		}
		severity := strings.TrimSpace(f.Severity)
		id := strings.TrimSpace(f.ID)
		if id == "" {
			id = "finding"
		}
		sb.WriteString(fmt.Sprintf("- **[%s] [%s | %s]** %s", id, severity, status, f.Title))
		if f.ArtifactKey != "" {
			if f.ArtifactVersion > 0 {
				sb.WriteString(fmt.Sprintf(" (artifact: `%s` v%d)", f.ArtifactKey, f.ArtifactVersion))
			} else {
				sb.WriteString(fmt.Sprintf(" (artifact: `%s`)", f.ArtifactKey))
			}
		}
		sb.WriteByte('\n')

		if len(f.EvidenceKeys) > 0 {
			formattedKeys := make([]string, 0, len(f.EvidenceKeys))
			for _, k := range f.EvidenceKeys {
				formattedKeys = append(formattedKeys, "["+k+"]")
			}
			sb.WriteString(fmt.Sprintf("  - Evidence: %s\n", strings.Join(formattedKeys, ", ")))
		}
		if strings.TrimSpace(f.CritiqueMD) != "" {
			sb.WriteString(fmt.Sprintf("  - Critique: %s\n", strings.TrimSpace(f.CritiqueMD)))
		}
		if strings.TrimSpace(f.OptionALabel) != "" || strings.TrimSpace(f.OptionBLabel) != "" {
			sb.WriteString(fmt.Sprintf("  - Options: A=%q | B=%q\n", f.OptionALabel, f.OptionBLabel))
		}
		if strings.TrimSpace(f.HumanVerdict) != "" {
			sb.WriteString(fmt.Sprintf("  - Human Verdict: %s\n", f.HumanVerdict))
		}
		if strings.TrimSpace(f.ResolutionNote) != "" {
			sb.WriteString(fmt.Sprintf("  - Resolution Note: %s\n", strings.TrimSpace(f.ResolutionNote)))
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}
