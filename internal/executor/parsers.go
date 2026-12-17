package executor

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ParsedStream summarizes text output, structured JSON, usage, and errors from CLI stream parsing.
type ParsedStream struct {
	RawOutput      string
	RawStream      string
	StructuredJSON string
	ModelName      string
	InputTokens    int64
	OutputTokens   int64
	CostUSD        float64
	ErrorMessage   string
}

// StreamParser incrementally parses NDJSON / stream-json lines across all 7 Workmesh CLI drivers,
// gracefully falling back to plain-text lines when non-JSON output appears.
type StreamParser struct {
	execType string

	rawLines       []string
	plainLines     []string
	deltas         strings.Builder
	turnDelta      strings.Builder
	agyTextBuf     strings.Builder
	agyInitLogged  bool
	messages       []string
	finalResult    string
	structuredJSON string

	modelName          string
	inputTokens        int64
	outputTokens       int64
	resultInputTokens  int64
	resultOutputTokens int64
	hasResultUsage     bool
	costUSD            float64
	hasResultCost      bool
	errMsg             string
}

// NewStreamParser creates an incremental parser tailored for execType.
func NewStreamParser(execType string) *StreamParser {
	return &StreamParser{
		execType: strings.ToLower(strings.TrimSpace(execType)),
	}
}

// FeedLine parses a single line from stdout and returns any incremental text delta for streaming.
func (p *StreamParser) FeedLine(rawLine string) string {
	delta, _ := p.FeedLineWithLog(rawLine)
	return delta
}

// FeedLineWithLog parses a single line from stdout and returns both pure text delta and enriched live terminal stdout.
func (p *StreamParser) FeedLineWithLog(rawLine string) (string, string) {
	p.rawLines = append(p.rawLines, rawLine)
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return "", ""
	}

	if !strings.HasPrefix(trimmed, "{") {
		p.plainLines = append(p.plainLines, rawLine)
		line := rawLine + "\n"
		return line, line
	}

	var ev map[string]any
	if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
		p.plainLines = append(p.plainLines, rawLine)
		line := rawLine + "\n"
		return line, line
	}

	evType := asStr(ev["type"])
	evEvent := asStr(ev["event"])
	payloadType := asStr(ev["payload_type"])

	// 1. Muse JSONL envelope (payload_type)
	if payloadType != "" {
		return p.handleMuseEventWithLog(payloadType, ev)
	}

	// 2. AGY stream-json (event-keyed or step_update)
	if evEvent == "init" || evEvent == "step_update" || ev["step_update"] != nil || (evEvent == "result" && isMap(ev["result"])) {
		return p.handleAgyEventWithLog(evEvent, evType, ev)
	}

	switch evType {
	// Claude stream-json
	case "system":
		if m := asStr(ev["model"]); m != "" {
			p.modelName = m
		}
		return "", ""

	case "stream_event":
		inner := asMap(ev["event"])
		innerType := asStr(inner["type"])
		if innerType == "content_block_delta" {
			delta := asMap(inner["delta"])
			if txt := asStr(delta["text"]); txt != "" {
				p.deltas.WriteString(txt)
				p.turnDelta.WriteString(txt)
				return txt, txt
			}
			if thinking := asStr(delta["thinking"]); thinking != "" {
				return "", thinking
			}
		} else if innerType == "content_block_start" {
			cb := asMap(inner["content_block"])
			if asStr(cb["type"]) == "tool_use" {
				if name := asStr(cb["name"]); name != "" {
					return "", "\n▸ [tool] " + name + "\n"
				}
			}
		}
		return "", ""

	case "assistant":
		return p.handleClaudeAssistantWithLog(ev)

	case "result":
		delta, log := p.handleResultEventWithLog(ev)
		return delta, log

	// OpenCode JSON stream
	case "text":
		part := asMap(ev["part"])
		txt := asStr(part["text"])
		if txt == "" {
			txt = asStr(ev["text"])
		}
		if txt != "" {
			p.messages = append(p.messages, txt)
			p.deltas.WriteString(txt)
			return txt, txt
		}
		return "", ""

	case "message.part.updated":
		props := asMap(ev["properties"])
		if d := asStr(props["delta"]); d != "" {
			p.deltas.WriteString(d)
			p.turnDelta.WriteString(d)
			return d, d
		}
		if part := asMap(props["part"]); part != nil {
			pType := asStr(part["type"])
			if pType == "tool" {
				if log := formatOpenCodeToolPart(part); log != "" {
					return "", log
				}
			}
			if txt := asStr(part["text"]); txt != "" && p.turnDelta.Len() == 0 {
				p.messages = append(p.messages, txt)
				return txt, txt
			}
		}
		return "", ""

	case "step_finish":
		if part := asMap(ev["part"]); part != nil {
			if tok := asMap(part["tokens"]); tok != nil {
				in := asInt64(tok["input"])
				out := asInt64(tok["output"])
				if cache := asMap(tok["cache"]); cache != nil {
					in += asInt64(cache["read"]) + asInt64(cache["write"])
				}
				p.inputTokens += in
				p.outputTokens += out
			}
			if cost, ok := asFloat64(part["cost"]); ok && cost > 0 {
				p.costUSD += cost
			}
		}
		return "", ""

	// Codex exec --json
	case "response.output_text.delta":
		if d := asStr(ev["delta"]); d != "" {
			p.deltas.WriteString(d)
			p.turnDelta.WriteString(d)
			return d, d
		}
		return "", ""

	case "item.updated":
		if d := asStr(ev["delta"]); d != "" {
			p.deltas.WriteString(d)
			p.turnDelta.WriteString(d)
			return d, d
		}
		return "", ""

	case "item.started":
		if item := asMap(ev["item"]); item != nil {
			if log := formatCodexItemStart(item); log != "" {
				return "", log
			}
		}
		return "", ""

	case "item.completed":
		return p.handleCodexItemCompletedWithLog(ev)

	case "turn.completed":
		if usage := asMap(ev["usage"]); usage != nil {
			in, out := extractInputOutput(usage)
			p.inputTokens += in
			p.outputTokens += out
		}
		return "", ""

	case "turn.failed":
		if errObj := asMap(ev["error"]); errObj != nil {
			if msg := asStr(errObj["message"]); msg != "" {
				p.errMsg = msg
			}
		}
		if p.errMsg == "" {
			p.errMsg = asStr(ev["message"])
		}
		if p.errMsg != "" {
			return "", "\n[error] " + p.errMsg + "\n"
		}
		return "", ""

	// Pi & OMP JSON mode
	case "message_update":
		ame := asMap(ev["assistantMessageEvent"])
		if ame != nil {
			aType := asStr(ame["type"])
			if aType == "text_delta" || asStr(ame["delta"]) != "" {
				if d := asStr(ame["delta"]); d != "" {
					if aType == "thinking_delta" {
						return "", d
					}
					p.deltas.WriteString(d)
					p.turnDelta.WriteString(d)
					return d, d
				}
			}
		}
		return "", ""

	case "message_end":
		d := p.handlePiMessageEnd(ev)
		return d, d

	case "tool_execution_start":
		toolName := firstNonEmptyStr(asStr(ev["toolName"]), asStr(ev["name"]), "tool")
		preview := compactAnyPreview(ev["args"], ev["input"])
		if preview != "" {
			return "", fmt.Sprintf("\n▸ [%s] %s\n", toolName, preview)
		}
		return "", fmt.Sprintf("\n▸ [%s]\n", toolName)

	case "tool_execution_update":
		snippet := firstNonEmptyStr(asStr(ev["delta"]), asStr(ev["output"]), extractContentText(ev["partialResult"]))
		if snippet != "" {
			return "", snippet
		}
		return "", ""

	case "tool_execution_end":
		toolName := asStr(ev["toolName"])
		if toolName == "yield" {
			if raw := extractYieldJSON(ev["result"]); raw != "" {
				p.structuredJSON = raw
			} else if raw := extractYieldJSON(ev["details"]); raw != "" {
				p.structuredJSON = raw
			}
		}
		if toolName != "" {
			if isErr, ok := ev["isError"].(bool); ok && isErr {
				return "", fmt.Sprintf("\n[error] [%s] failed\n", toolName)
			}
			return "", fmt.Sprintf("\n✓ [%s] done\n", toolName)
		}
		return "", ""

	case "agent_end":
		if len(p.messages) == 0 {
			if msgs, ok := ev["messages"].([]any); ok {
				for _, rawMsg := range msgs {
					m := asMap(rawMsg)
					if asStr(m["role"]) == "assistant" {
						if txt := extractContentText(m["content"]); txt != "" {
							p.messages = append(p.messages, txt)
						}
					}
				}
			}
		}
		return "", ""

	case "error":
		p.errMsg = extractErrorString(ev)
		if p.errMsg != "" {
			return "", "\n[error] " + p.errMsg + "\n"
		}
		return "", ""
	}

	// Generic JSON fallback for unrecognized line shapes
	if d := asStr(ev["delta"]); d != "" {
		p.deltas.WriteString(d)
		return d, d
	}
	if txt := asStr(ev["text"]); txt != "" {
		p.messages = append(p.messages, txt)
		return txt, txt
	}
	return "", ""
}

func (p *StreamParser) handleMuseEventWithLog(payloadType string, ev map[string]any) (string, string) {
	payload := asMap(ev["payload"])
	switch payloadType {
	case "run.output.delta":
		if txt := asStr(payload["text"]); txt != "" {
			p.deltas.WriteString(txt)
			p.turnDelta.WriteString(txt)
			return txt, txt
		}
	case "run.usage":
		if models, ok := payload["models"].([]any); ok {
			var sumIn, sumOut int64
			for _, rawM := range models {
				m := asMap(rawM)
				if m == nil {
					continue
				}
				if modName := asStr(m["model"]); modName != "" && p.modelName == "" {
					p.modelName = modName
				}
				sumIn += asInt64(m["input_tokens"]) + asInt64(m["cached_tokens"])
				sumOut += asInt64(m["output_tokens"]) + asInt64(m["reasoning_tokens"])
			}
			p.resultInputTokens = sumIn
			p.resultOutputTokens = sumOut
			p.hasResultUsage = true
		}
	case "run.terminal.completed":
		if txt := asStr(payload["text"]); txt != "" {
			p.finalResult = txt
			if p.deltas.Len() == 0 {
				return txt, txt
			}
		}
	case "run.terminal.failed", "run.lifecycle.failed":
		msg := firstNonEmptyStr(asStr(payload["error"]), asStr(payload["reason"]), asStr(payload["text"]))
		if msg != "" {
			p.errMsg = msg
			return "", "\n[error] " + msg + "\n"
		}
	default:
		if strings.Contains(payloadType, "tool") || strings.Contains(payloadType, "step") {
			cmd := firstNonEmptyStr(asStr(payload["command"]), asStr(payload["cmd"]))
			if cmd != "" {
				return "", "\n$ " + cmd + "\n"
			}
			summary := firstNonEmptyStr(asStr(payload["tool"]), asStr(payload["name"]), asStr(payload["text"]), compactAnyPreview(payload["args"], payload["input"]))
			if summary != "" {
				return "", fmt.Sprintf("\n▸ [%s] %s\n", payloadType, summary)
			}
			return "", fmt.Sprintf("\n▸ [%s]\n", payloadType)
		}
	}
	return "", ""
}

func (p *StreamParser) handleAgyEventWithLog(evEvent, evType string, ev map[string]any) (string, string) {
	key := evEvent
	if key == "" {
		key = evType
	}
	switch key {
	case "init":
		if !p.agyInitLogged {
			p.agyInitLogged = true
			if model := asStr(ev["model"]); model != "" {
				return "", fmt.Sprintf("[agy] session started (%s)\n", model)
			}
			return "", "[agy] session started\n"
		}
		return "", ""
	case "step_update":
		step := asMap(ev["step_update"])
		if step == nil {
			return "", ""
		}
		stepType := asStr(step["step_type"])
		state := asStr(step["state"])
		if stepType == "agent_response" {
			delta := asStr(step["text_delta"])
			if delta != "" {
				p.agyTextBuf.WriteString(delta)
				p.deltas.WriteString(delta)
			}
			if state == "DONE" {
				in, out := extractInputOutput(asMap(step["usage"]))
				p.inputTokens += in
				p.outputTokens += out
				if txt := strings.TrimSpace(p.agyTextBuf.String()); txt != "" {
					p.messages = append(p.messages, txt)
					p.agyTextBuf.Reset()
				}
			}
			return delta, delta
		}

		// Non-response agy steps (commands, tool calls, thinking, status)
		if cmd := firstNonEmptyStr(asStr(step["command"]), asStr(step["cmd"])); cmd != "" {
			return "", "\n$ " + cmd + "\n"
		}
		if txt := firstNonEmptyStr(asStr(step["text_delta"]), asStr(step["thinking"])); txt != "" {
			return "", txt
		}
		toolName := firstNonEmptyStr(asStr(step["tool_name"]), asStr(step["name"]), stepType)
		preview := compactAnyPreview(step["args"], step["input"], step["summary"], step["path"])
		if preview != "" {
			return "", fmt.Sprintf("\n▸ [%s] %s\n", toolName, preview)
		}
		if toolName != "" && state != "" {
			return "", fmt.Sprintf("\n▸ [%s] %s\n", toolName, state)
		}
		return "", ""
	case "result":
		if resMap := asMap(ev["result"]); resMap != nil {
			if resp := strings.TrimSpace(asStr(resMap["response"])); resp != "" {
				p.finalResult = resp
			}
			if usage := asMap(resMap["usage"]); usage != nil {
				in, out := extractInputOutput(usage)
				if in > 0 || out > 0 {
					p.resultInputTokens = in
					p.resultOutputTokens = out
					p.hasResultUsage = true
				}
			}
			status := asStr(resMap["status"])
			if status != "" && status != "SUCCESS" && status != "DONE" {
				msg := firstNonEmptyStr(asStr(resMap["error"]), p.finalResult, fmt.Sprintf("agy reported status %s", status))
				p.errMsg = msg
				return "", "\n[error] " + msg + "\n"
			}
		}
	}
	return "", ""
}

func (p *StreamParser) handleClaudeAssistantWithLog(ev map[string]any) (string, string) {
	msg := asMap(ev["message"])
	if msg == nil {
		return "", ""
	}
	if m := asStr(msg["model"]); m != "" {
		p.modelName = m
	}
	if usage := asMap(msg["usage"]); usage != nil {
		in, out := extractInputOutput(usage)
		p.inputTokens += in
		p.outputTokens += out
	}

	var toolLogs []string
	if blocks, ok := msg["content"].([]any); ok {
		for _, raw := range blocks {
			b := asMap(raw)
			if asStr(b["type"]) == "tool_use" {
				name := firstNonEmptyStr(asStr(b["name"]), "tool")
				preview := compactAnyPreview(b["input"])
				if preview != "" {
					toolLogs = append(toolLogs, fmt.Sprintf("\n▸ [%s] %s\n", name, preview))
				} else {
					toolLogs = append(toolLogs, fmt.Sprintf("\n▸ [%s]\n", name))
				}
			}
		}
	}

	txt := extractContentText(msg["content"])
	hadTurnDelta := p.turnDelta.Len() > 0
	if txt != "" {
		p.messages = append(p.messages, txt)
		if hadTurnDelta {
			p.turnDelta.Reset()
		}
	}
	delta := ""
	if txt != "" && !hadTurnDelta {
		delta = txt
	}
	liveLog := strings.Join(toolLogs, "") + delta
	return delta, liveLog
}

func (p *StreamParser) handleResultEventWithLog(ev map[string]any) (string, string) {
	if resMap := asMap(ev["result"]); resMap != nil {
		return p.handleAgyEventWithLog("result", "result", ev)
	}
	if resStr := asStr(ev["result"]); resStr != "" {
		p.finalResult = resStr
	}
	if cost, ok := asFloat64(ev["total_cost_usd"]); ok && cost > 0 {
		p.costUSD = cost
		p.hasResultCost = true
	}
	if usage := asMap(ev["usage"]); usage != nil {
		in, out := extractInputOutput(usage)
		if in > 0 || out > 0 {
			p.resultInputTokens = in
			p.resultOutputTokens = out
			p.hasResultUsage = true
		}
	}
	if isErr, ok := ev["is_error"].(bool); ok && isErr {
		msg := p.finalResult
		if msg == "" {
			msg = extractErrorString(ev)
		}
		if msg == "" {
			msg = "agent reported error in result event"
		}
		p.errMsg = msg
		return "", "\n[error] " + msg + "\n"
	}
	return "", ""
}

func (p *StreamParser) handleCodexItemCompletedWithLog(ev map[string]any) (string, string) {
	item := asMap(ev["item"])
	if item == nil {
		return "", ""
	}
	iType := asStr(item["type"])
	if iType == "command_execution" {
		out := strings.TrimSpace(asStr(item["aggregated_output"]))
		if out != "" {
			return "", out + "\n"
		}
		return "", ""
	}
	if iType != "agent_message" && iType != "message" && iType != "assistant_message" {
		return "", ""
	}
	txt := asStr(item["text"])
	if txt == "" {
		txt = extractContentText(item["content"])
	}
	if txt == "" {
		return "", ""
	}
	p.messages = append(p.messages, txt)
	if p.turnDelta.Len() > 0 {
		p.turnDelta.Reset()
		return "", ""
	}
	return txt, txt
}

func formatCodexItemStart(item map[string]any) string {
	iType := asStr(item["type"])
	if iType == "command_execution" {
		if cmd := asStr(item["command"]); cmd != "" {
			return "\n$ " + cmd + "\n"
		}
	}
	if iType == "tool_call" || iType == "mcp_tool_call" {
		name := firstNonEmptyStr(asStr(item["name"]), asStr(item["tool"]), iType)
		preview := compactAnyPreview(item["arguments"], item["input"])
		if preview != "" {
			return fmt.Sprintf("\n▸ [%s] %s\n", name, preview)
		}
		return fmt.Sprintf("\n▸ [%s]\n", name)
	}
	return ""
}

func formatOpenCodeToolPart(part map[string]any) string {
	tool := firstNonEmptyStr(asStr(part["tool"]), asStr(part["name"]), "tool")
	state := asMap(part["state"])
	status := asStr(state["status"])
	input := asMap(state["input"])
	if cmd := firstNonEmptyStr(asStr(input["command"]), asStr(input["cmd"])); cmd != "" && (status == "running" || status == "") {
		return "\n$ " + cmd + "\n"
	}
	if status == "completed" {
		if out := strings.TrimSpace(asStr(state["output"])); out != "" {
			if len(out) > 280 {
				out = out[:280] + "…"
			}
			return fmt.Sprintf("\n✓ [%s] %s\n", tool, out)
		}
		return fmt.Sprintf("\n✓ [%s] done\n", tool)
	}
	if preview := compactAnyPreview(input); preview != "" {
		return fmt.Sprintf("\n▸ [%s] %s\n", tool, preview)
	}
	return ""
}

func compactAnyPreview(vals ...any) string {
	for _, v := range vals {
		if v == nil {
			continue
		}
		switch t := v.(type) {
		case string:
			s := strings.TrimSpace(t)
			if s != "" {
				return truncateOneLine(s, 140)
			}
		case map[string]any:
			if cmd := firstNonEmptyStr(asStr(t["command"]), asStr(t["cmd"]), asStr(t["path"]), asStr(t["file_path"]), asStr(t["query"])); cmd != "" {
				return truncateOneLine(cmd, 140)
			}
			if b, err := json.Marshal(t); err == nil && len(b) > 2 {
				return truncateOneLine(string(b), 140)
			}
		}
	}
	return ""
}

func truncateOneLine(s string, max int) string {
	one := strings.Join(strings.Fields(s), " ")
	if len(one) <= max {
		return one
	}
	return one[:max-1] + "…"
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (p *StreamParser) handlePiMessageEnd(ev map[string]any) string {
	msg := asMap(ev["message"])
	if msg == nil {
		return ""
	}
	if role := asStr(msg["role"]); role != "" && role != "assistant" {
		return ""
	}
	if m := asStr(msg["model"]); m != "" {
		p.modelName = m
	}
	if usage := asMap(msg["usage"]); usage != nil {
		in, out := extractInputOutput(usage)
		if in == 0 && out == 0 {
			if tot := asInt64(usage["totalTokens"]); tot > 0 {
				out = tot
			}
		}
		p.inputTokens += in
		p.outputTokens += out
		if costMap := asMap(usage["cost"]); costMap != nil {
			if c, ok := asFloat64(costMap["total"]); ok && c > 0 {
				p.costUSD += c
			}
		} else if c, ok := asFloat64(usage["cost"]); ok && c > 0 {
			p.costUSD += c
		}
	}
	txt := extractContentText(msg["content"])
	if txt == "" {
		return ""
	}
	p.messages = append(p.messages, txt)
	if p.turnDelta.Len() > 0 {
		p.turnDelta.Reset()
		return ""
	}
	return txt
}

// Finalize returns the consolidated stream output, metrics, and any stream error.
func (p *StreamParser) Finalize() ParsedStream {
	if p.agyTextBuf.Len() > 0 {
		if txt := strings.TrimSpace(p.agyTextBuf.String()); txt != "" {
			p.messages = append(p.messages, txt)
		}
		p.agyTextBuf.Reset()
	}

	rawOut := ""
	switch {
	case p.finalResult != "":
		rawOut = p.finalResult
	case len(p.messages) > 0:
		rawOut = strings.Join(p.messages, "\n\n")
	case p.deltas.Len() > 0:
		rawOut = p.deltas.String()
	case len(p.plainLines) > 0:
		rawOut = strings.Join(p.plainLines, "\n")
	}

	inTok, outTok := p.inputTokens, p.outputTokens
	if p.hasResultUsage {
		inTok, outTok = p.resultInputTokens, p.resultOutputTokens
	}

	return ParsedStream{
		RawOutput:      rawOut,
		RawStream:      strings.Join(p.rawLines, "\n"),
		StructuredJSON: p.structuredJSON,
		ModelName:      p.modelName,
		InputTokens:    inTok,
		OutputTokens:   outTok,
		CostUSD:        p.costUSD,
		ErrorMessage:   p.errMsg,
	}
}

func extractInputOutput(usage map[string]any) (int64, int64) {
	if usage == nil {
		return 0, 0
	}
	in := asInt64(usage["input_tokens"])
	if in == 0 {
		in = asInt64(usage["input"])
	}
	in += asInt64(usage["cache_read_input_tokens"]) + asInt64(usage["cache_creation_input_tokens"])
	in += asInt64(usage["cached_input_tokens"]) + asInt64(usage["cacheRead"]) + asInt64(usage["cacheWrite"])

	out := asInt64(usage["output_tokens"])
	if out == 0 {
		out = asInt64(usage["output"])
	}
	out += asInt64(usage["reasoning_tokens"])

	if in == 0 && out == 0 {
		if tot := asInt64(usage["total_tokens"]); tot > 0 {
			out = tot
		}
	}
	return in, out
}

func extractContentText(content any) string {
	switch c := content.(type) {
	case string:
		return strings.TrimSpace(c)
	case []any:
		var parts []string
		for _, raw := range c {
			b := asMap(raw)
			if b == nil {
				continue
			}
			bType := asStr(b["type"])
			if bType == "text" || bType == "output_text" || bType == "" {
				if txt := asStr(b["text"]); strings.TrimSpace(txt) != "" {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func extractYieldJSON(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		trimmed := strings.TrimSpace(val)
		if json.Valid([]byte(trimmed)) {
			return trimmed
		}
	case map[string]any:
		// Check if Pi/OMP tool result wraps content blocks or direct JSON data
		if data, ok := val["data"]; ok {
			if b, err := json.Marshal(data); err == nil && json.Valid(b) {
				return string(b)
			}
		}
		if content, ok := val["content"].([]any); ok {
			if txt := extractContentText(content); json.Valid([]byte(txt)) {
				return txt
			}
		}
		if b, err := json.Marshal(val); err == nil && json.Valid(b) {
			return string(b)
		}
	}
	return ""
}

func extractErrorString(ev map[string]any) string {
	if s := asStr(ev["message"]); s != "" {
		return s
	}
	switch e := ev["error"].(type) {
	case string:
		return e
	case map[string]any:
		if m := asStr(e["message"]); m != "" {
			return m
		}
		if b, err := json.Marshal(e); err == nil {
			return string(b)
		}
	}
	return ""
}

func isMap(v any) bool {
	_, ok := v.(map[string]any)
	return ok
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asStr(v any) string {
	s, _ := v.(string)
	return s
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return 0
	}
}

func asFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}
