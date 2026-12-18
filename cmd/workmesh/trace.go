package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
)

func runTrace(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh trace: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", cfg.DBPath, "SQLite database path")
	tracesDirFlag := fs.String("traces-dir", filepath.Join(cfg.DataDir, "traces"), "Directory storing JSONL trace payloads")
	roomFlag := fs.String("room", "", "Resolve latest run of roomId")
	analyzeFlag := fs.Bool("analyze", false, "Print full 0-token bottleneck analysis report")
	payloadFlag := fs.String("payload", "", "Print redacted debug payload for spanId")
	compareFlag := fs.String("compare", "", "Compare baseline run against candidate runId")
	exportFlag := fs.String("export", "", "Export trace in json | jsonl | chrome format")
	outFlag := fs.String("o", "", "Output file path for --export (defaults to stdout)")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	rest := fs.Args()
	runID := ""
	if len(rest) > 0 {
		runID = strings.TrimSpace(rest[0])
	}

	st, err := store.Open(*dbFlag)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh trace: open db %s: %v\n", *dbFlag, err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	var run domain.Run
	if runID != "" {
		run, err = st.GetRun(ctx, runID)
		if err != nil {
			fmt.Fprintf(stderr, "workmesh trace: load run %s: %v\n", runID, err)
			return 1
		}
	} else if strings.TrimSpace(*roomFlag) != "" {
		run, err = st.GetLatestRunByRoom(ctx, strings.TrimSpace(*roomFlag))
		if err != nil {
			fmt.Fprintf(stderr, "workmesh trace: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprintln(stderr, "usage: workmesh trace <runId> [--room <roomId>] [--analyze] [--payload <spanId>] [--compare <runId2>] [--export json|jsonl|chrome] [-o <path>]")
		return 2
	}

	room, _ := st.GetRoom(ctx, run.RoomID)
	spans, err := st.ListTraceSpansByRun(ctx, run.ID)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh trace: list spans: %v\n", err)
		return 1
	}
	tfs := telemetry.NewTraceFileStore(*tracesDirFlag, telemetry.NewRedactor(cfg.CollectSecrets()...))

	// 1. Export mode
	if expFmt := strings.ToLower(strings.TrimSpace(*exportFlag)); expFmt != "" {
		var outBytes []byte
		switch expFmt {
		case "chrome":
			outBytes, err = telemetry.ExportChromeTrace(run, spans)
		case "jsonl":
			outBytes, err = tfs.ReadRunJSONLRaw(run.ID)
		case "json":
			an := telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)
			payloads, _ := tfs.ReadRunPayloads(run.ID)
			outBytes, err = json.MarshalIndent(map[string]any{
				"run":      run,
				"spans":    spans,
				"analysis": an,
				"payloads": payloads,
			}, "", "  ")
		default:
			fmt.Fprintf(stderr, "workmesh trace: unknown export format %q (expected json|jsonl|chrome)\n", expFmt)
			return 2
		}
		if err != nil {
			fmt.Fprintf(stderr, "workmesh trace: export %s: %v\n", expFmt, err)
			return 1
		}
		if strings.TrimSpace(*outFlag) != "" {
			if werr := os.WriteFile(*outFlag, outBytes, 0o600); werr != nil {
				fmt.Fprintf(stderr, "workmesh trace: write %s: %v\n", *outFlag, werr)
				return 1
			}
			fmt.Fprintf(stdout, "Exported %s trace (%d bytes) to %s\n", expFmt, len(outBytes), *outFlag)
			return 0
		}
		_, _ = stdout.Write(append(outBytes, '\n'))
		return 0
	}

	// 2. Compare mode
	if candID := strings.TrimSpace(*compareFlag); candID != "" {
		runB, berr := st.GetRun(ctx, candID)
		if berr != nil {
			fmt.Fprintf(stderr, "workmesh trace: load candidate run %s: %v\n", candID, berr)
			return 1
		}
		roomB, _ := st.GetRoom(ctx, runB.RoomID)
		spansB, serr := st.ListTraceSpansByRun(ctx, runB.ID)
		if serr != nil {
			fmt.Fprintf(stderr, "workmesh trace: list spans %s: %v\n", runB.ID, serr)
			return 1
		}
		cmp := telemetry.CompareRunTraces(
			telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans),
			telemetry.AnalyzeRunTrace(runB, roomB.PlaybookID, spansB),
		)
		fmt.Fprintf(stdout, "Compare %s (A) -> %s (B) | Verdict: %s\n", run.ID, runB.ID, strings.ToUpper(cmp.Verdict))
		fmt.Fprintf(stdout, "  Wall Time : %.0fms -> %.0fms (%+.0fms / %+.1f%%)\n", cmp.WallTimeMs.Before, cmp.WallTimeMs.After, cmp.WallTimeMs.Delta, cmp.WallTimeMs.DeltaPct)
		fmt.Fprintf(stdout, "  Avg TTFT  : %.0fms -> %.0fms (%+.0fms / %+.1f%%)\n", cmp.AvgTTFTMs.Before, cmp.AvgTTFTMs.After, cmp.AvgTTFTMs.Delta, cmp.AvgTTFTMs.DeltaPct)
		fmt.Fprintf(stdout, "  ColdStart : %.0fms -> %.0fms (%+.0fms)\n", cmp.ColdStartMs.Before, cmp.ColdStartMs.After, cmp.ColdStartMs.Delta)
		fmt.Fprintf(stdout, "  Cache Hit : %.1f%% -> %.1f%% (%+.1f pp)\n", cmp.CacheHitRate.Before, cmp.CacheHitRate.After, cmp.CacheHitRate.Delta)
		fmt.Fprintf(stdout, "  Tokens In : %.0f -> %.0f (%+.0f)\n", cmp.InputTokens.Before, cmp.InputTokens.After, cmp.InputTokens.Delta)
		fmt.Fprintf(stdout, "  Cost USD  : $%.4f -> $%.4f ($%+.4f / %+.1f%%)\n", cmp.CostUSD.Before, cmp.CostUSD.After, cmp.CostUSD.Delta, cmp.CostUSD.DeltaPct)
		for _, h := range cmp.Highlights {
			fmt.Fprintf(stdout, "  - %s\n", h)
		}
		return 0
	}

	// 3. Single Span Payload Inspector
	if spanID := strings.TrimSpace(*payloadFlag); spanID != "" {
		p, perr := tfs.ReadPayload(run.ID + "#" + spanID)
		if perr != nil {
			fmt.Fprintf(stderr, "workmesh trace: read payload %s: %v\n", spanID, perr)
			return 1
		}
		b, _ := json.MarshalIndent(p, "", "  ")
		_, _ = stdout.Write(append(b, '\n'))
		return 0
	}

	an := telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)
	fmt.Fprintf(stdout, "Run: %s | Room: %s (%s) | Status: %s | Spans: %d\n",
		run.ID, room.Title, room.PlaybookID, run.Status, an.KPIs.SpanCount)
	fmt.Fprintf(stdout, "KPIs: wall=%dms | speedup=%.2fx | avgTTFT=%.0fms | coldStart=%dms (%.1f%%) | cacheHit=%.1f%% | tokens=%d/%d | cost=$%.4f | sys0=%d sys1=%d\n\n",
		an.KPIs.WallTimeMs, an.KPIs.ParallelSpeedup, an.KPIs.AvgTTFTMs,
		an.KPIs.TotalColdStartMs, an.KPIs.ColdStartPct*100, an.KPIs.CacheHitRate*100,
		an.KPIs.TotalInputTokens, an.KPIs.TotalOutputTokens, an.KPIs.TotalCostUSD,
		an.KPIs.System0GateCount, an.KPIs.System1FastHops)

	// Print hierarchical waterfall tree
	children := make(map[string][]domain.TraceSpan)
	seenID := make(map[string]bool, len(spans))
	for _, sp := range spans {
		seenID[sp.ID] = true
	}
	var roots []domain.TraceSpan
	for _, sp := range spans {
		if sp.ParentSpanID == "" || !seenID[sp.ParentSpanID] {
			roots = append(roots, sp)
		} else {
			children[sp.ParentSpanID] = append(children[sp.ParentSpanID], sp)
		}
	}
	var printTree func(sp domain.TraceSpan, depth int)
	printTree = func(sp domain.TraceSpan, depth int) {
		indent := strings.Repeat("  ", depth)
		extra := ""
		if sp.ColdStartMs > 0 {
			extra += fmt.Sprintf(" cold=%dms", sp.ColdStartMs)
		}
		if sp.TTFTMs > 0 {
			extra += fmt.Sprintf(" ttft=%dms", sp.TTFTMs)
		}
		if sp.InputTokens > 0 || sp.OutputTokens > 0 {
			extra += fmt.Sprintf(" tok=%d/%d", sp.InputTokens, sp.OutputTokens)
		}
		if sp.CachedInputTokens > 0 {
			extra += fmt.Sprintf("(cache=%d)", sp.CachedInputTokens)
		}
		if sp.CostUSD > 0 {
			extra += fmt.Sprintf(" $%.4f", sp.CostUSD)
		}
		if sp.ErrorMessage != "" {
			extra += fmt.Sprintf(" ERR=%q", sp.ErrorMessage)
		}
		fmt.Fprintf(stdout, "%s[%s] %s (%s) %dms%s\n", indent, sp.Status, sp.Name, sp.ID, sp.DurationMs, extra)
		for _, ch := range children[sp.ID] {
			printTree(ch, depth+1)
		}
	}
	for _, r := range roots {
		printTree(r, 0)
	}

	if *analyzeFlag || len(an.Bottlenecks) > 0 {
		fmt.Fprintln(stdout, "\nBottlenecks & Optimization Hints:")
		if len(an.Bottlenecks) == 0 {
			fmt.Fprintln(stdout, "  - None detected.")
		}
		for _, b := range an.Bottlenecks {
			fmt.Fprintf(stdout, "  [%s] %s (%s)\n      %s\n      -> %s\n",
				strings.ToUpper(b.Severity), b.Title, b.Code, b.Detail, b.Suggestion)
		}
	}
	return 0
}
