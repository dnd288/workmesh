package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
)

// JSONRepairFunc repairs malformed JSON output using a lightweight LLM pass (e.g., deepseek_flash).
type JSONRepairFunc func(ctx context.Context, rawText, schemaHint string) (string, error)

// OutputExtractor recovers durable structured results in priority order:
//  1. `workmesh step` SQLite rows for the stage/run,
//  2. `.workmesh/output.json`,
//  3. last fenced ```json block (or raw JSON payload) from assistant output,
//  4. optional Flash JSON repair pass.
type OutputExtractor struct {
	store         *store.Store
	repairProfile *config.ProfileConfig
	apiExec       *DirectApiExecutor
	repairFn      JSONRepairFunc
}

// NewOutputExtractor creates an OutputExtractor backed by store and optional Flash repair profile.
func NewOutputExtractor(st *store.Store, repairProfile *config.ProfileConfig) *OutputExtractor {
	return &OutputExtractor{
		store:         st,
		repairProfile: repairProfile,
		apiExec:       NewDirectApiExecutor(nil),
	}
}

// SetRepairFunc overrides the LLM JSON repair function (useful for unit tests).
func (e *OutputExtractor) SetRepairFunc(fn JSONRepairFunc) {
	e.repairFn = fn
}

// Extract applies the 4-step extraction fallback chain and returns ExtractedOutput.
func (e *OutputExtractor) Extract(ctx context.Context, req ExtractRequest) (ExtractedOutput, error) {
	// 1. Durable `workmesh step` SQLite writes
	if e.store != nil && strings.TrimSpace(req.RoomID) != "" {
		stepOut, ok, err := e.extractFromStepRows(ctx, req)
		if err != nil {
			return ExtractedOutput{}, err
		}
		if ok {
			return stepOut, nil
		}
	}

	// 2. .workmesh/output.json
	var invalidOutputJSON string
	if strings.TrimSpace(req.WorkDir) != "" {
		outFile := filepath.Join(req.WorkDir, ".workmesh", "output.json")
		if rawBytes, err := os.ReadFile(outFile); err == nil {
			trimmed := strings.TrimSpace(string(rawBytes))
			if trimmed != "" {
				if parsed, ok := normalizeValidJSON(trimmed); ok {
					return parsed, nil
				}
				invalidOutputJSON = trimmed
			}
		}
	}

	// 3. Last fenced ```json block or standalone JSON in RawOutput
	if rawJSON, ok := extractLastJSONBlock(req.RawOutput); ok {
		parsed, valid := normalizeValidJSON(rawJSON)
		if valid {
			parsed.Source = "fenced_json"
			return parsed, nil
		}
	}

	// 4. Optional Flash JSON repair pass
	candidate := invalidOutputJSON
	if candidate == "" {
		candidate = strings.TrimSpace(req.RawOutput)
	}
	if candidate != "" {
		repaired, ok, err := e.tryFlashRepair(ctx, candidate, req.SchemaHint)
		if err == nil && ok {
			return repaired, nil
		}
	}

	return ExtractedOutput{
		Source:  "raw_text",
		Summary: strings.TrimSpace(req.RawOutput),
	}, nil
}

func (e *OutputExtractor) extractFromStepRows(ctx context.Context, req ExtractRequest) (ExtractedOutput, bool, error) {
	var stepMsgs []domain.RoomMessage
	msgs, err := e.store.ListMessages(ctx, req.RoomID)
	if err != nil {
		return ExtractedOutput{}, false, fmt.Errorf("list messages for step extraction: %w", err)
	}
	for _, m := range msgs {
		if m.CreatedVia == "" || m.CreatedVia == "runtime" || m.CreatedVia == "human" {
			continue
		}
		if req.StageExecID != "" {
			if m.StageExecID == req.StageExecID {
				stepMsgs = append(stepMsgs, m)
			}
		} else if req.RunID != "" && m.RunID == req.RunID {
			stepMsgs = append(stepMsgs, m)
		}
	}

	var stepArtifacts []domain.Artifact
	artifacts, err := e.store.ListArtifacts(ctx, req.RoomID)
	if err != nil {
		return ExtractedOutput{}, false, fmt.Errorf("list artifacts for step extraction: %w", err)
	}
	for _, a := range artifacts {
		if req.RunID != "" && a.RunID != req.RunID {
			continue
		}
		if req.StartedAt != "" && !timeAfterOrEqual(a.CreatedAt, req.StartedAt) {
			continue
		}
		stepArtifacts = append(stepArtifacts, a)
	}

	var stepFindings []domain.DebateFinding
	findings, err := e.store.ListFindings(ctx, req.RoomID)
	if err != nil {
		return ExtractedOutput{}, false, fmt.Errorf("list findings for step extraction: %w", err)
	}
	for _, f := range findings {
		if req.RunID != "" && f.RunID != req.RunID {
			continue
		}
		if req.StartedAt != "" && !timeAfterOrEqual(f.CreatedAt, req.StartedAt) {
			continue
		}
		stepFindings = append(stepFindings, f)
	}

	if len(stepMsgs) == 0 && len(stepArtifacts) == 0 && len(stepFindings) == 0 {
		return ExtractedOutput{}, false, nil
	}

	summary := ""
	if len(stepMsgs) > 0 {
		summary = stepMsgs[len(stepMsgs)-1].SummaryMD
	} else if len(stepArtifacts) > 0 {
		summary = stepArtifacts[len(stepArtifacts)-1].Title
	} else if len(stepFindings) > 0 {
		summary = fmt.Sprintf("Recorded %d debate findings", len(stepFindings))
	}

	payload := map[string]any{
		"source":    "workmesh_step",
		"summary":   summary,
		"messages":  stepMsgs,
		"artifacts": stepArtifacts,
		"findings":  stepFindings,
	}
	rawJSON, _ := json.Marshal(payload)

	return ExtractedOutput{
		Source:         "workmesh_step",
		StructuredJSON: string(rawJSON),
		Data:           payload,
		Summary:        summary,
		StepMessages:   stepMsgs,
		StepArtifacts:  stepArtifacts,
		StepFindings:   stepFindings,
		HasStepWrites:  true,
	}, true, nil
}

func (e *OutputExtractor) tryFlashRepair(ctx context.Context, rawText, schemaHint string) (ExtractedOutput, bool, error) {
	var repairedText string
	var err error

	if e.repairFn != nil {
		repairedText, err = e.repairFn(ctx, rawText, schemaHint)
	} else if e.repairProfile != nil {
		if envName := strings.TrimSpace(e.repairProfile.APIKeyEnv); envName == "" || strings.TrimSpace(os.Getenv(envName)) != "" {
			prompt := fmt.Sprintf("Repair the following output into strictly valid JSON matching the requested structure. Return ONLY valid JSON without markdown explanation.\n\nSchema hint: %s\n\nRaw output:\n%s", schemaHint, rawText)
			res, execErr := e.apiExec.Execute(ctx, ExecutionRequest{
				ProfileID:    "flash_repair",
				Profile:      *e.repairProfile,
				SystemPrompt: "You are a strict JSON repair utility. Output valid JSON only.",
				Prompt:       prompt,
			}, nil)
			err = execErr
			repairedText = res.RawOutput
		} else {
			return ExtractedOutput{}, false, nil
		}
	} else {
		return ExtractedOutput{}, false, nil
	}

	if err != nil {
		return ExtractedOutput{}, false, err
	}

	candidate := strings.TrimSpace(repairedText)
	if block, ok := extractLastJSONBlock(candidate); ok {
		candidate = block
	}
	parsed, valid := normalizeValidJSON(candidate)
	if !valid {
		return ExtractedOutput{}, false, fmt.Errorf("repaired output is still invalid JSON")
	}
	parsed.Source = "flash_repair"
	parsed.Repaired = true
	return parsed, true, nil
}

func normalizeValidJSON(raw string) (ExtractedOutput, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return ExtractedOutput{}, false
	}
	var compactBuf strings.Builder
	compactBytes, err := json.Marshal(json.RawMessage(trimmed))
	if err != nil {
		return ExtractedOutput{}, false
	}
	compactBuf.Write(compactBytes)

	out := ExtractedOutput{
		Source:         "output_json",
		StructuredJSON: compactBuf.String(),
	}
	var obj map[string]any
	if err := json.Unmarshal(compactBytes, &obj); err == nil {
		out.Data = obj
		if s, ok := obj["summary"].(string); ok {
			out.Summary = s
		}
	}
	return out, true
}

var fencedBlockRe = regexp.MustCompile("(?s)```(?:json|JSON)?\\s*\\n?(.*?)\\n?```")

func extractLastJSONBlock(raw string) (string, bool) {
	matches := fencedBlockRe.FindAllStringSubmatch(raw, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(matches[i][1])
		if json.Valid([]byte(candidate)) {
			return candidate, true
		}
	}

	trimmed := strings.TrimSpace(raw)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		return trimmed, true
	}
	return "", false
}

func timeAfterOrEqual(ts, ref string) bool {
	t1, err1 := time.Parse(time.RFC3339Nano, ts)
	t2, err2 := time.Parse(time.RFC3339Nano, ref)
	if err1 == nil && err2 == nil {
		return !t1.Before(t2)
	}
	return ts >= ref
}
