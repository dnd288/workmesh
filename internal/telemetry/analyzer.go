package telemetry

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"workmesh/internal/domain"
)

// AnalyzeRunTrace computes 0-token runtime KPIs, kind/role breakdowns, and actionable bottlenecks.
func AnalyzeRunTrace(run domain.Run, playbookID string, spans []domain.TraceSpan) domain.TraceAnalysis {
	analysis := domain.TraceAnalysis{
		RunID:       run.ID,
		RoomID:      run.RoomID,
		PlaybookID:  playbookID,
		RunStatus:   run.Status,
		Bottlenecks: []domain.TraceBottleneck{},
		ByKind:      []domain.TraceBreakdownRow{},
		ByRole:      []domain.TraceBreakdownRow{},
	}

	// Track which attempt spans have child lead_round spans so we never double-count tokens/cost.
	attemptHasRounds := make(map[string]bool)
	for _, sp := range spans {
		if sp.SpanKind == domain.SpanKindLeadRound {
			if sp.ParentSpanID != "" {
				attemptHasRounds[sp.ParentSpanID] = true
			}
			if sp.AttemptID != "" {
				attemptHasRounds[sp.AttemptID] = true
			}
		}
	}

	var kpis domain.TraceKPIs
	kpis.SpanCount = len(spans)

	var minStart, maxEnd time.Time
	var ttftSum int64
	var ttftCount int64
	var cliAttemptCount int
	var cliDurationSum int64
	var leadRounds []domain.TraceSpan
	var leafWorkSpans []domain.TraceSpan
	var retrySpanIDs []string
	var coldStartSpanIDs []string
	var lowCacheSpanIDs []string
	var sys01SpanIDs []string

	byKindMap := make(map[string]*domain.TraceBreakdownRow)
	byRoleMap := make(map[string]*domain.TraceBreakdownRow)

	for _, sp := range spans {
		if st, err := time.Parse(time.RFC3339Nano, sp.StartedAt); err == nil {
			if minStart.IsZero() || st.Before(minStart) {
				minStart = st
			}
		}
		if et, err := time.Parse(time.RFC3339Nano, sp.EndedAt); err == nil {
			if maxEnd.IsZero() || et.After(maxEnd) {
				maxEnd = et
			}
		}

		isWrapper := sp.SpanKind == domain.SpanKindRun || sp.SpanKind == domain.SpanKindStage
		isNativeParentAttempt := sp.SpanKind == domain.SpanKindAttempt &&
			(attemptHasRounds[sp.ID] || (sp.AttemptID != "" && attemptHasRounds[sp.AttemptID]))

		if !isWrapper && !isNativeParentAttempt && sp.SpanKind != domain.SpanKindLeadTool && sp.SpanKind != domain.SpanKindHumanSteer {
			kpis.TotalInputTokens += sp.InputTokens
			kpis.TotalCachedInputTokens += sp.CachedInputTokens
			kpis.TotalOutputTokens += sp.OutputTokens
			kpis.TotalReasoningTokens += sp.ReasoningTokens
			kpis.TotalCostUSD += sp.CostUSD
		}

		// For concurrency speedup, sum work units cleanly (excluding run/stage wrappers, tools, and lead_round double-ups).
		if sp.SpanKind == domain.SpanKindAttempt ||
			sp.SpanKind == domain.SpanKindSystem0Gate ||
			sp.SpanKind == domain.SpanKindSystem1Router ||
			sp.SpanKind == domain.SpanKindPMCurate {
			kpis.SumSpanDurationMs += sp.DurationMs
			leafWorkSpans = append(leafWorkSpans, sp)
		}

		if sp.TTFTMs > 0 {
			ttftSum += sp.TTFTMs
			ttftCount++
			if sp.TTFTMs > kpis.MaxTTFTMs {
				kpis.MaxTTFTMs = sp.TTFTMs
			}
		}
		if sp.ColdStartMs > 0 {
			kpis.TotalColdStartMs += sp.ColdStartMs
			cliAttemptCount++
			cliDurationSum += sp.DurationMs
			if sp.DurationMs > 0 && float64(sp.ColdStartMs)/float64(sp.DurationMs) >= 0.30 {
				coldStartSpanIDs = append(coldStartSpanIDs, sp.ID)
			}
		}

		switch sp.SpanKind {
		case domain.SpanKindSystem0Gate:
			kpis.System0GateCount++
			sys01SpanIDs = append(sys01SpanIDs, sp.ID)
		case domain.SpanKindSystem1Router:
			kpis.System1FastHops++
			sys01SpanIDs = append(sys01SpanIDs, sp.ID)
		case domain.SpanKindLeadRound:
			kpis.LeadRoundsCount++
			leadRounds = append(leadRounds, sp)
			if sp.InputTokens >= 2000 && float64(sp.CachedInputTokens)/float64(sp.InputTokens) < 0.20 {
				lowCacheSpanIDs = append(lowCacheSpanIDs, sp.ID)
			}
		case domain.SpanKindLeadTool:
			kpis.ToolCallsCount++
		}

		if sp.Status == domain.SpanStatusError || sp.Status == domain.SpanStatusFallback {
			kpis.ErrorSpanCount++
		}
		if sp.Status == domain.SpanStatusFallback {
			kpis.FallbackCount++
			kpis.RetryCount++
			kpis.WasteDurationMs += sp.DurationMs
			kpis.WasteCostUSD += sp.CostUSD
			retrySpanIDs = append(retrySpanIDs, sp.ID)
		} else if sp.Status == domain.SpanStatusError && sp.SpanKind == domain.SpanKindAttempt {
			kpis.RetryCount++
			kpis.WasteDurationMs += sp.DurationMs
			kpis.WasteCostUSD += sp.CostUSD
			retrySpanIDs = append(retrySpanIDs, sp.ID)
		}

		// Breakdowns
		kr := byKindMap[sp.SpanKind]
		if kr == nil {
			kr = &domain.TraceBreakdownRow{Key: sp.SpanKind}
			byKindMap[sp.SpanKind] = kr
		}
		kr.Count++
		kr.DurationMs += sp.DurationMs
		if !isNativeParentAttempt {
			kr.InputTokens += sp.InputTokens
			kr.CachedInputTokens += sp.CachedInputTokens
			kr.OutputTokens += sp.OutputTokens
			kr.CostUSD += sp.CostUSD
		}
		if sp.Status == domain.SpanStatusError || sp.Status == domain.SpanStatusFallback {
			kr.ErrorCount++
		}

		if sp.RoleID != "" && !isWrapper {
			rr := byRoleMap[sp.RoleID]
			if rr == nil {
				rr = &domain.TraceBreakdownRow{Key: sp.RoleID}
				byRoleMap[sp.RoleID] = rr
			}
			rr.Count++
			if sp.SpanKind == domain.SpanKindAttempt || sp.SpanKind == domain.SpanKindSystem0Gate || sp.SpanKind == domain.SpanKindSystem1Router || sp.SpanKind == domain.SpanKindPMCurate {
				rr.DurationMs += sp.DurationMs
			}
			if !isNativeParentAttempt {
				rr.InputTokens += sp.InputTokens
				rr.CachedInputTokens += sp.CachedInputTokens
				rr.OutputTokens += sp.OutputTokens
				rr.CostUSD += sp.CostUSD
			}
			if sp.Status == domain.SpanStatusError || sp.Status == domain.SpanStatusFallback {
				rr.ErrorCount++
			}
		}
	}

	// Wall time from Run span or run timestamps or span bounds.
	for _, sp := range spans {
		if sp.SpanKind == domain.SpanKindRun && sp.DurationMs > kpis.WallTimeMs {
			kpis.WallTimeMs = sp.DurationMs
		}
	}
	if kpis.WallTimeMs == 0 && run.StartedAt != "" && run.FinishedAt != "" {
		if sT, e1 := time.Parse(time.RFC3339Nano, run.StartedAt); e1 == nil {
			if eT, e2 := time.Parse(time.RFC3339Nano, run.FinishedAt); e2 == nil && eT.After(sT) {
				kpis.WallTimeMs = eT.Sub(sT).Milliseconds()
			}
		}
	}
	if kpis.WallTimeMs == 0 && !minStart.IsZero() && maxEnd.After(minStart) {
		kpis.WallTimeMs = maxEnd.Sub(minStart).Milliseconds()
	}
	if kpis.WallTimeMs == 0 && kpis.SumSpanDurationMs > 0 {
		kpis.WallTimeMs = kpis.SumSpanDurationMs
	}

	if kpis.WallTimeMs > 0 && kpis.SumSpanDurationMs > 0 {
		kpis.ParallelSpeedup = round2(float64(kpis.SumSpanDurationMs) / float64(kpis.WallTimeMs))
	}
	if ttftCount > 0 {
		kpis.AvgTTFTMs = round2(float64(ttftSum) / float64(ttftCount))
	}
	if kpis.WallTimeMs > 0 && kpis.TotalColdStartMs > 0 {
		denom := float64(kpis.WallTimeMs)
		if cliDurationSum > kpis.WallTimeMs {
			denom = float64(cliDurationSum)
		}
		kpis.ColdStartPct = round4(float64(kpis.TotalColdStartMs) / denom)
	}
	if kpis.TotalInputTokens > 0 {
		kpis.CacheHitRate = round4(float64(kpis.TotalCachedInputTokens) / float64(kpis.TotalInputTokens))
	}
	kpis.TotalCostUSD = round6(kpis.TotalCostUSD)
	kpis.WasteCostUSD = round6(kpis.WasteCostUSD)

	analysis.KPIs = kpis

	// Convert breakdown maps sorted descending by duration then key.
	for _, r := range byKindMap {
		r.CostUSD = round6(r.CostUSD)
		analysis.ByKind = append(analysis.ByKind, *r)
	}
	sort.Slice(analysis.ByKind, func(i, j int) bool {
		if analysis.ByKind[i].DurationMs == analysis.ByKind[j].DurationMs {
			return analysis.ByKind[i].Key < analysis.ByKind[j].Key
		}
		return analysis.ByKind[i].DurationMs > analysis.ByKind[j].DurationMs
	})
	for _, r := range byRoleMap {
		r.CostUSD = round6(r.CostUSD)
		analysis.ByRole = append(analysis.ByRole, *r)
	}
	sort.Slice(analysis.ByRole, func(i, j int) bool {
		if analysis.ByRole[i].DurationMs == analysis.ByRole[j].DurationMs {
			return analysis.ByRole[i].Key < analysis.ByRole[j].Key
		}
		return analysis.ByRole[i].DurationMs > analysis.ByRole[j].DurationMs
	})

	// 0-Token Deterministic Bottleneck Rules
	if cliAttemptCount > 0 && (kpis.ColdStartPct >= 0.40 || (kpis.ColdStartPct >= 0.25 && kpis.TotalColdStartMs >= 3000)) {
		sev := "medium"
		if kpis.ColdStartPct >= 0.40 {
			sev = "high"
		}
		analysis.Bottlenecks = append(analysis.Bottlenecks, domain.TraceBottleneck{
			Code:       "HIGH_CLI_COLD_START",
			Severity:   sev,
			Title:      fmt.Sprintf("High CLI cold-start overhead (%.0f%% / %dms)", kpis.ColdStartPct*100, kpis.TotalColdStartMs),
			Detail:     fmt.Sprintf("%d CLI attempt(s) spent %dms booting before emitting the first output byte.", cliAttemptCount, kpis.TotalColdStartMs),
			Suggestion: "Enable Native Go Lead (`lead_harness: native_go`), switch routine workers to lighter runners (`omp`/`deepseek_api`), or enable System 1 `intake_triage`.",
			SpanIDs:    coldStartSpanIDs,
			ImpactMs:   kpis.TotalColdStartMs,
		})
	}

	if len(leadRounds) >= 2 && kpis.TotalInputTokens >= 2000 && kpis.CacheHitRate < 0.20 {
		analysis.Bottlenecks = append(analysis.Bottlenecks, domain.TraceBottleneck{
			Code:       "LOW_PROMPT_CACHE_HIT",
			Severity:   "medium",
			Title:      fmt.Sprintf("Low prompt cache hit rate (%.1f%% across %d Lead rounds)", kpis.CacheHitRate*100, len(leadRounds)),
			Detail:     fmt.Sprintf("Only %d of %d input tokens reused cached prefixes.", kpis.TotalCachedInputTokens, kpis.TotalInputTokens),
			Suggestion: "Keep the system prompt and tool definitions stable across rounds; avoid injecting volatile timestamps or large inline blobs before the end of transcript.",
			SpanIDs:    lowCacheSpanIDs,
		})
	}

	var spikeIDs []string
	var maxSpikeDelta int64
	for i := 1; i < len(leadRounds); i++ {
		prev := leadRounds[i-1].InputTokens
		cur := leadRounds[i].InputTokens
		if prev > 0 && cur >= prev*22/10 && cur-prev >= 4000 {
			spikeIDs = append(spikeIDs, leadRounds[i].ID)
			if cur-prev > maxSpikeDelta {
				maxSpikeDelta = cur - prev
			}
		}
	}
	if len(spikeIDs) > 0 {
		analysis.Bottlenecks = append(analysis.Bottlenecks, domain.TraceBottleneck{
			Code:       "TOKEN_SPIKE_BLOAT",
			Severity:   "medium",
			Title:      fmt.Sprintf("Prompt token spike (+%d tokens between consecutive rounds)", maxSpikeDelta),
			Detail:     fmt.Sprintf("%d round(s) grew >=2.2x (+>=4,000 tokens), likely due to large read_file/tool output or uncompressed worker transcripts.", len(spikeIDs)),
			Suggestion: "Read targeted line ranges with `read_file(start_line, end_line)`, ask workers for concise summaries, or verify SHARED_CONTEXT curation.",
			SpanIDs:    spikeIDs,
		})
	}

	if kpis.RetryCount > 0 || kpis.FallbackCount > 0 {
		sev := "medium"
		if kpis.WasteCostUSD >= 0.05 || kpis.FallbackCount > 0 || kpis.RetryCount >= 2 {
			sev = "high"
		}
		analysis.Bottlenecks = append(analysis.Bottlenecks, domain.TraceBottleneck{
			Code:       "RETRY_FALLBACK_WASTE",
			Severity:   sev,
			Title:      fmt.Sprintf("Retries & fallback waste (%d retries, %d fallbacks)", kpis.RetryCount, kpis.FallbackCount),
			Detail:     fmt.Sprintf("Failed/fallback attempts consumed %dms and $%.4f.", kpis.WasteDurationMs, kpis.WasteCostUSD),
			Suggestion: "Inspect failed attempt error payloads, reorder healthier primary runners in `runtime-profiles.yaml`, or add System 0 pre-checks earlier.",
			SpanIDs:    retrySpanIDs,
			ImpactMs:   kpis.WasteDurationMs,
			ImpactUSD:  kpis.WasteCostUSD,
		})
	}

	if kpis.WallTimeMs >= 3000 && len(leafWorkSpans) > 1 {
		var slowest domain.TraceSpan
		for _, sp := range leafWorkSpans {
			if sp.DurationMs > slowest.DurationMs {
				slowest = sp
			}
		}
		if slowest.ID != "" && slowest.DurationMs >= 3000 && float64(slowest.DurationMs)/float64(kpis.WallTimeMs) >= 0.45 {
			analysis.Bottlenecks = append(analysis.Bottlenecks, domain.TraceBottleneck{
				Code:       "SLOW_CRITICAL_SPAN",
				Severity:   "medium",
				Title:      fmt.Sprintf("Critical path dominated by %s (%dms / %.0f%% of wall time)", slowest.Name, slowest.DurationMs, float64(slowest.DurationMs)*100/float64(kpis.WallTimeMs)),
				Detail:     fmt.Sprintf("Span %s (%s · %s) accounted for %.0f%% of end-to-end wall time.", slowest.ID, slowest.RoleID, slowest.ModelName, float64(slowest.DurationMs)*100/float64(kpis.WallTimeMs)),
				Suggestion: "Split oversized tasks into parallel worker subtasks (`delegate --tasks-json` / `parallel` stage) or use a faster model for that role.",
				SpanIDs:    []string{slowest.ID},
				ImpactMs:   slowest.DurationMs,
			})
		}
	}

	if kpis.System0GateCount > 0 || kpis.System1FastHops > 0 {
		analysis.Bottlenecks = append(analysis.Bottlenecks, domain.TraceBottleneck{
			Code:       "SYSTEM01_SAVINGS",
			Severity:   "info",
			Title:      fmt.Sprintf("System 0/1 offloaded %d checks (%d System 0 gates, %d System 1 routes)", kpis.System0GateCount+kpis.System1FastHops, kpis.System0GateCount, kpis.System1FastHops),
			Detail:     "Deterministic shell gates (0 tokens) and millisecond System 1 routing handled validation/retries without waking System 2 frontier models.",
			Suggestion: "Keep deterministic checks inside `command_gate` / `run_gate` and leave simple task triage enabled in `decision_router`.",
			SpanIDs:    sys01SpanIDs,
		})
	}

	return analysis
}

func makeDelta(before, after float64) domain.TraceMetricDelta {
	delta := after - before
	var pct float64
	if math.Abs(before) > 1e-9 {
		pct = round2((delta / math.Abs(before)) * 100)
	}
	return domain.TraceMetricDelta{
		Before:   round4(before),
		After:    round4(after),
		Delta:    round4(delta),
		DeltaPct: pct,
	}
}

// CompareRunTraces computes KPI deltas and verdict comparing RunA (baseline) vs RunB (candidate).
func CompareRunTraces(a, b domain.TraceAnalysis) domain.TraceComparison {
	cmp := domain.TraceComparison{
		RunA:         a,
		RunB:         b,
		WallTimeMs:   makeDelta(float64(a.KPIs.WallTimeMs), float64(b.KPIs.WallTimeMs)),
		AvgTTFTMs:    makeDelta(a.KPIs.AvgTTFTMs, b.KPIs.AvgTTFTMs),
		ColdStartMs:  makeDelta(float64(a.KPIs.TotalColdStartMs), float64(b.KPIs.TotalColdStartMs)),
		CacheHitRate: makeDelta(a.KPIs.CacheHitRate*100, b.KPIs.CacheHitRate*100),
		InputTokens:  makeDelta(float64(a.KPIs.TotalInputTokens), float64(b.KPIs.TotalInputTokens)),
		OutputTokens: makeDelta(float64(a.KPIs.TotalOutputTokens), float64(b.KPIs.TotalOutputTokens)),
		CostUSD:      makeDelta(a.KPIs.TotalCostUSD, b.KPIs.TotalCostUSD),
		RetryCount:   makeDelta(float64(a.KPIs.RetryCount), float64(b.KPIs.RetryCount)),
		ErrorSpans:   makeDelta(float64(a.KPIs.ErrorSpanCount), float64(b.KPIs.ErrorSpanCount)),
	}

	improvedSignals := 0
	regressedSignals := 0

	if cmp.WallTimeMs.Delta < -250 || cmp.WallTimeMs.DeltaPct <= -10 {
		improvedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Wall time faster by %dms (%.1f%%)", int64(-cmp.WallTimeMs.Delta), cmp.WallTimeMs.DeltaPct))
	} else if cmp.WallTimeMs.Delta > 250 && cmp.WallTimeMs.DeltaPct >= 10 {
		regressedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Wall time slower by +%dms (+%.1f%%)", int64(cmp.WallTimeMs.Delta), cmp.WallTimeMs.DeltaPct))
	}

	if cmp.CostUSD.Delta <= -0.001 || cmp.CostUSD.DeltaPct <= -10 {
		improvedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Cost reduced by $%.4f (%.1f%%)", -cmp.CostUSD.Delta, cmp.CostUSD.DeltaPct))
	} else if cmp.CostUSD.Delta >= 0.001 && cmp.CostUSD.DeltaPct >= 10 {
		regressedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Cost increased by +$%.4f (+%.1f%%)", cmp.CostUSD.Delta, cmp.CostUSD.DeltaPct))
	}

	if cmp.CacheHitRate.Delta >= 5 {
		improvedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Prompt cache hit rate improved +%.1f pp", cmp.CacheHitRate.Delta))
	} else if cmp.CacheHitRate.Delta <= -5 {
		regressedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Prompt cache hit rate dropped %.1f pp", cmp.CacheHitRate.Delta))
	}

	if cmp.ErrorSpans.Delta < 0 {
		improvedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("Fewer error/fallback spans (%.0f -> %.0f)", cmp.ErrorSpans.Before, cmp.ErrorSpans.After))
	} else if cmp.ErrorSpans.Delta > 0 {
		regressedSignals++
		cmp.Highlights = append(cmp.Highlights, fmt.Sprintf("More error/fallback spans (%.0f -> %.0f)", cmp.ErrorSpans.Before, cmp.ErrorSpans.After))
	}

	switch {
	case improvedSignals > 0 && regressedSignals == 0:
		cmp.Verdict = "improved"
	case regressedSignals > 0 && improvedSignals == 0:
		cmp.Verdict = "regressed"
	case improvedSignals > 0 && regressedSignals > 0:
		cmp.Verdict = "mixed"
	default:
		cmp.Verdict = "neutral"
	}
	if len(cmp.Highlights) == 0 {
		cmp.Highlights = []string{"No material difference detected between Run A and Run B."}
	}
	return cmp
}

// ExportChromeTrace renders spans into Chrome Trace Event Format (loadable in chrome://tracing & Perfetto UI).
func ExportChromeTrace(run domain.Run, spans []domain.TraceSpan) ([]byte, error) {
	type traceEvent struct {
		Name string         `json:"name"`
		Cat  string         `json:"cat"`
		Ph   string         `json:"ph"`
		Ts   int64          `json:"ts"`
		Dur  int64          `json:"dur"`
		Pid  int            `json:"pid"`
		Tid  string         `json:"tid"`
		Args map[string]any `json:"args,omitempty"`
	}

	var baseStart time.Time
	for _, sp := range spans {
		if t, err := time.Parse(time.RFC3339Nano, sp.StartedAt); err == nil {
			if baseStart.IsZero() || t.Before(baseStart) {
				baseStart = t
			}
		}
	}
	if baseStart.IsZero() {
		baseStart = time.Now().UTC()
	}

	events := make([]traceEvent, 0, len(spans))
	for _, sp := range spans {
		tsUs := int64(0)
		if t, err := time.Parse(time.RFC3339Nano, sp.StartedAt); err == nil {
			tsUs = t.Sub(baseStart).Microseconds()
			if tsUs < 0 {
				tsUs = 0
			}
		}
		durUs := sp.DurationMs * 1000
		if st, e1 := time.Parse(time.RFC3339Nano, sp.StartedAt); e1 == nil {
			if et, e2 := time.Parse(time.RFC3339Nano, sp.EndedAt); e2 == nil && !et.Before(st) {
				if exactUs := et.Sub(st).Microseconds(); exactUs > durUs {
					durUs = exactUs
				}
			}
		}
		tid := strings.TrimSpace(sp.RoleID)
		if tid == "" {
			tid = sp.SpanKind
		}
		events = append(events, traceEvent{
			Name: sp.Name,
			Cat:  sp.SpanKind,
			Ph:   "X",
			Ts:   tsUs,
			Dur:  durUs,
			Pid:  1,
			Tid:  tid,
			Args: map[string]any{
				"spanId":            sp.ID,
				"parentSpanId":      sp.ParentSpanID,
				"status":            sp.Status,
				"profile":           sp.ProfileID,
				"executor":          sp.ExecutorType,
				"model":             sp.ModelName,
				"ttftMs":            sp.TTFTMs,
				"coldStartMs":       sp.ColdStartMs,
				"inputTokens":       sp.InputTokens,
				"cachedInputTokens": sp.CachedInputTokens,
				"outputTokens":      sp.OutputTokens,
				"costUsd":           sp.CostUSD,
				"payloadRef":        sp.PayloadRef,
				"error":             sp.ErrorMessage,
			},
		})
	}

	envelope := map[string]any{
		"traceEvents": events,
		"displayTimeUnit": "ms",
		"metadata": map[string]any{
			"runId":  run.ID,
			"roomId": run.RoomID,
			"status": run.Status,
		},
	}
	return json.MarshalIndent(envelope, "", "  ")
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
func round6(v float64) float64 { return math.Round(v*1000000) / 1000000 }
