package debate

import (
	"strings"
	"testing"

	"workmesh/internal/domain"
)

func TestExtractAndValidateCitations(t *testing.T) {
	text := `
Budget is 50k USD [ev:crm_deal] with timeline 6 weeks [ev:crm_quotes].
Repeated cite [ev:crm_deal] should deduplicate.
Fabricated cite [ev:phantom_doc] and another [ev:fake-2] must be flagged.
Invalid pattern [ev:UpperCase] or [foo:bar] should not match.
`
	validKeys := map[string]bool{
		"ev:crm_deal":   true,
		"ev:crm_quotes": true,
	}

	valid, missing := ExtractAndValidateCitations(text, validKeys)
	if len(valid) != 2 || valid[0] != "ev:crm_deal" || valid[1] != "ev:crm_quotes" {
		t.Fatalf("unexpected valid citations: %v", valid)
	}
	if len(missing) != 2 || missing[0] != "ev:phantom_doc" || missing[1] != "ev:fake-2" {
		t.Fatalf("unexpected missing citations: %v", missing)
	}

	emptyValid, emptyMissing := ExtractAndValidateCitations("No citations here.", validKeys)
	if emptyValid == nil || len(emptyValid) != 0 || emptyMissing == nil || len(emptyMissing) != 0 {
		t.Fatalf("expected non-nil empty slices, got valid=%#v missing=%#v", emptyValid, emptyMissing)
	}
}

func TestComputeDiffSideBySideAndUnified(t *testing.T) {
	oldText := "line 1\nold line 2\nline 3\nremoved line 4\nline 5\n"
	newText := "line 1\nnew line 2\nnew extra 2b\nline 3\nline 5\ninserted end\n"

	res := ComputeDiff(oldText, newText, "proposal v1", "proposal v2")
	if res.OldLabel != "proposal v1" || res.NewLabel != "proposal v2" {
		t.Fatalf("unexpected labels: %+v", res)
	}
	if !strings.Contains(res.UnifiedPatch, "--- proposal v1") || !strings.Contains(res.UnifiedPatch, "+++ proposal v2") {
		t.Fatalf("expected unified patch headers, got:\n%s", res.UnifiedPatch)
	}
	if !strings.Contains(res.UnifiedPatch, "-old line 2") || !strings.Contains(res.UnifiedPatch, "+new line 2") {
		t.Fatalf("expected changed lines in unified patch, got:\n%s", res.UnifiedPatch)
	}

	var seenEqual, seenReplace, seenInsert, seenDelete bool
	for _, r := range res.Rows {
		switch r.Type {
		case "equal":
			seenEqual = true
			if r.LeftLine == 0 || r.RightLine == 0 || r.LeftText != r.RightText {
				t.Fatalf("invalid equal row: %+v", r)
			}
		case "replace":
			seenReplace = true
			if r.LeftLine == 0 || r.RightLine == 0 {
				t.Fatalf("invalid replace row: %+v", r)
			}
		case "insert":
			seenInsert = true
			if r.LeftLine != 0 || r.RightLine == 0 || r.LeftText != "" {
				t.Fatalf("invalid insert row: %+v", r)
			}
		case "delete":
			seenDelete = true
			if r.LeftLine == 0 || r.RightLine != 0 || r.RightText != "" {
				t.Fatalf("invalid delete row: %+v", r)
			}
		default:
			t.Fatalf("unexpected row type %q", r.Type)
		}
	}
	if !seenEqual || !seenReplace || !seenInsert || !seenDelete {
		t.Fatalf("expected equal/replace/insert/delete rows, got equal=%v replace=%v insert=%v delete=%v (rows=%+v)",
			seenEqual, seenReplace, seenInsert, seenDelete, res.Rows)
	}
	if res.EqualCount != 3 {
		t.Fatalf("expected EqualCount=3, got %d", res.EqualCount)
	}
	if res.AddedCount != 3 || res.RemovedCount != 2 {
		t.Fatalf("expected AddedCount=3 RemovedCount=2, got added=%d removed=%d", res.AddedCount, res.RemovedCount)
	}

	emptyDiff := ComputeDiff("", "only line", "", "")
	if emptyDiff.OldLabel != "before" || emptyDiff.NewLabel != "after" {
		t.Fatalf("expected default labels before/after, got %q/%q", emptyDiff.OldLabel, emptyDiff.NewLabel)
	}
	if emptyDiff.AddedCount != 1 || len(emptyDiff.Rows) != 1 || emptyDiff.Rows[0].Type != "insert" {
		t.Fatalf("unexpected empty diff result: %+v", emptyDiff)
	}
}

func TestDebateLedgerHelpers(t *testing.T) {
	if HasOpenBlockingFindings(nil, nil) {
		t.Fatalf("expected false for empty findings")
	}

	findings := []domain.DebateFinding{
		{
			ID:              "fnd_01",
			ArtifactKey:     "proposal",
			ArtifactVersion: 1,
			Severity:        domain.SeverityRisk,
			Title:           "Minor assumption",
			CritiqueMD:      "Clarify SLA hours",
			Status:          domain.FindingOpen,
		},
		{
			ID:              "fnd_02",
			ArtifactKey:     "proposal",
			ArtifactVersion: 1,
			Severity:        domain.SeverityMustFix,
			Title:           "Missing quote item",
			CritiqueMD:      "Quote #2 omits QA cost",
			EvidenceKeys:    []string{"ev:crm_quotes"},
			OptionALabel:    "Add QA line item",
			OptionBLabel:    "Exclude QA in assumptions",
			Status:          domain.FindingFixed,
		},
	}

	// Only RISK is open; default triggers are HALLUCINATION + MUST_FIX
	if HasOpenBlockingFindings(findings, nil) {
		t.Fatalf("expected false when MUST_FIX is FIXED and only RISK is OPEN")
	}
	if !HasOpenBlockingFindings(findings, []string{"RISK"}) {
		t.Fatalf("expected true when triggerSeverities includes RISK")
	}

	// Open HALLUCINATION finding triggers loop, unless human dismissed/overridden
	hall := domain.DebateFinding{
		ID:       "fnd_03",
		Severity: domain.SeverityHallucination,
		Title:    "Invented ISO cert",
		Status:   domain.FindingOpen,
	}
	findings = append(findings, hall)
	if !HasOpenBlockingFindings(findings, []string{domain.SeverityHallucination, domain.SeverityMustFix}) {
		t.Fatalf("expected true for open HALLUCINATION")
	}

	findings[2].HumanVerdict = domain.VerdictDismissed
	if HasOpenBlockingFindings(findings, nil) {
		t.Fatalf("expected false when finding is human-dismissed")
	}

	if FormatFindingsPrompt(nil) != "" {
		t.Fatalf("expected empty prompt for nil findings")
	}
	prompt := FormatFindingsPrompt(findings)
	for _, want := range []string{"fnd_01", "fnd_02", "MUST_FIX", "proposal", "[ev:crm_quotes]", "Quote #2 omits QA cost", "Add QA line item"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("expected %q in formatted prompt:\n%s", want, prompt)
		}
	}
}
