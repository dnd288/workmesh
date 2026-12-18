package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"workmesh/internal/config"
)

var defaultHostSecretsToStrip = map[string]bool{
	"CRM_API_TOKEN":         true,
	"WORKMESH_HMAC_SECRET":  true,
	"MEWORK_WEBHOOK_SECRET": true,
	"TYPESAFE_JEV_API_KEY":  true,
	"GEMINI_API_KEY":        true,
	"GOOGLE_API_KEY":        true,
	"MELLO_API_KEY":         true,
}

var supportedCLITypes = []string{
	"claude",
	"agy",
	"opencode",
	"codex",
	"pi",
	"muse",
	"omp",
}

// CLIExecutor drives any of the 7 local coding/review CLI harnesses with
// sanitized child environments, streaming JSON parsing, and PGID reaper cleanup.
type CLIExecutor struct {
	execType    string
	selfBinPath string
	gracePeriod time.Duration
}

// NewCLIExecutor constructs a CLIExecutor for one of the 7 supported CLI harnesses.
func NewCLIExecutor(execType, selfBinPath string) *CLIExecutor {
	return &CLIExecutor{
		execType:    strings.ToLower(strings.TrimSpace(execType)),
		selfBinPath: selfBinPath,
		gracePeriod: 2 * time.Second,
	}
}

// NewAllCLIExecutors constructs RoleExecutor instances for all 7 supported CLIs.
func NewAllCLIExecutors(selfBinPath string) map[string]RoleExecutor {
	out := make(map[string]RoleExecutor, len(supportedCLITypes))
	for _, t := range supportedCLITypes {
		out[t] = NewCLIExecutor(t, selfBinPath)
	}
	return out
}

// Type returns the CLI harness identifier (e.g., "claude", "muse", "omp").
func (c *CLIExecutor) Type() string {
	return c.execType
}

// BuildCLIArgs builds exact headless CLI arguments per SOLUTION_DESIGN.md §5.3.
func BuildCLIArgs(execType string, req ExecutionRequest) ([]string, error) {
	t := strings.ToLower(strings.TrimSpace(execType))
	model := strings.TrimSpace(req.Profile.Model)
	prompt := req.Prompt

	switch t {
	case "claude":
		args := []string{"-p", prompt, "--dangerously-skip-permissions"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, "--output-format", "stream-json", "--verbose")
		return args, nil

	case "agy":
		args := []string{"-p", prompt, "--dangerously-skip-permissions"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, "--output-format", "stream-json")
		return args, nil

	case "opencode":
		args := []string{"run"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, "--format", "json", prompt)
		return args, nil

	case "codex":
		args := []string{"exec"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, "--json", prompt)
		return args, nil

	case "pi":
		args := []string{"-p", "--mode", "json"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, prompt)
		return args, nil

	case "muse":
		promptFile := strings.TrimSpace(req.PromptFile)
		if promptFile == "" {
			promptFile = filepath.Join(".workmesh", "PROMPT.md")
		}
		args := []string{"exec", "--json"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, "--prompt-file", promptFile)
		return args, nil

	case "omp":
		args := []string{"-p", "--mode", "json", "--no-title"}
		if maxTime := strings.TrimSpace(req.Profile.MaxTime); maxTime != "" {
			args = append(args, "--max-time", maxTime)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if schema := resolveOutputSchemaArg(req); schema != "" {
			args = append(args, "--output-schema", schema)
		}
		args = append(args, prompt)
		return args, nil

	default:
		return nil, fmt.Errorf("unsupported CLI executor type %q", execType)
	}
}

func resolveOutputSchemaArg(req ExecutionRequest) string {
	schema := strings.TrimSpace(req.OutputSchema)
	if schema == "" {
		return ""
	}
	if req.WorkDir != "" {
		schemaFile := filepath.Join(req.WorkDir, ".workmesh", "schema.json")
		if _, err := os.Stat(schemaFile); err == nil && !fileExists(schema) && !strings.HasPrefix(schema, "{") {
			return schemaFile
		}
	}
	return schema
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// BuildChildEnv constructs a clean child process environment that:
//   - strips host secrets (CRM_API_TOKEN, WORKMESH_HMAC_SECRET, MEWORK_WEBHOOK_SECRET, TYPESAFE_JEV_API_KEY, MELLO_API_KEY),
//   - strips all keys listed in req.Profile.UnsetEnv (e.g., META_API_KEY),
//   - injects WORKMESH_CONTEXT_FILE and scoped req.Env vars,
//   - appends the Workmesh binary directory to PATH so `workmesh step` is directly callable.
func BuildChildEnv(baseEnv []string, req ExecutionRequest, selfBinPath string) []string {
	blocked := make(map[string]bool, len(defaultHostSecretsToStrip)+len(req.Profile.UnsetEnv))
	for k := range defaultHostSecretsToStrip {
		blocked[k] = true
	}
	for _, k := range req.Profile.UnsetEnv {
		trimmed := strings.TrimSpace(k)
		if trimmed != "" {
			blocked[trimmed] = true
		}
	}

	envMap := make(map[string]string, len(baseEnv)+len(req.Env)+2)
	for _, entry := range baseEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" || blocked[k] {
			continue
		}
		envMap[k] = v
	}

	for k, v := range req.Env {
		if k == "" || blocked[k] {
			continue
		}
		envMap[k] = v
	}

	ctxFile := strings.TrimSpace(req.ContextFile)
	if ctxFile == "" && strings.TrimSpace(req.WorkDir) != "" {
		ctxFile = filepath.Join(req.WorkDir, ".workmesh", "context.json")
	}
	if ctxFile != "" && !blocked["WORKMESH_CONTEXT_FILE"] {
		envMap["WORKMESH_CONTEXT_FILE"] = ctxFile
	}

	if selfBinPath == "" {
		if exe, err := os.Executable(); err == nil {
			selfBinPath = exe
		}
	}
	if selfBinPath != "" {
		selfDir := filepath.Dir(selfBinPath)
		if selfDir != "" && selfDir != "." {
			envMap["PATH"] = appendPathDir(envMap["PATH"], selfDir)
		}
	}

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func appendPathDir(curPath, dir string) string {
	if curPath == "" {
		return dir
	}
	parts := strings.Split(curPath, string(os.PathListSeparator))
	for _, p := range parts {
		if p == dir {
			return curPath
		}
	}
	return curPath + string(os.PathListSeparator) + dir
}

// Execute runs the CLI harness in its own process group, streams deltas, and tears down
// the child PGID cleanly (SIGTERM -> grace -> SIGKILL) on context cancellation or timeout.
func (c *CLIExecutor) Execute(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error) {
	started := time.Now()
	res := ExecutionResult{
		AttemptID:    req.AttemptID,
		ProfileID:    req.ProfileID,
		ExecutorType: c.execType,
		ModelName:    req.Profile.Model,
	}

	// Ensure .workmesh/PROMPT.md exists when running muse directly without WorkspaceManager.
	if c.execType == "muse" && req.WorkDir != "" && req.Prompt != "" {
		promptTarget := strings.TrimSpace(req.PromptFile)
		if promptTarget == "" {
			promptTarget = filepath.Join(req.WorkDir, ".workmesh", "PROMPT.md")
		} else if !filepath.IsAbs(promptTarget) {
			promptTarget = filepath.Join(req.WorkDir, promptTarget)
		}
		if _, err := os.Stat(promptTarget); os.IsNotExist(err) {
			_ = os.MkdirAll(filepath.Dir(promptTarget), 0o755)
			_ = os.WriteFile(promptTarget, []byte(req.Prompt), 0o644)
		}
	}

	args, err := BuildCLIArgs(c.execType, req)
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}

	bin := strings.TrimSpace(req.Profile.Binary)
	if bin == "" {
		bin = c.execType
	}
	var resolvedBin string
	if check := config.CheckBinary(c.execType, req.Profile.Binary, false, ""); check.Available {
		resolvedBin = check.Path
	} else {
		res.ExitCode = 127
		res.ErrorMessage = fmt.Sprintf("binary %q not found", bin)
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("%s", res.ErrorMessage)
	}

	timeout := req.Timeout
	if timeout <= 0 && req.Profile.TimeoutSec > 0 {
		timeout = time.Duration(req.Profile.TimeoutSec) * time.Second
	}
	execCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.Command(resolvedBin, args...)
	if strings.TrimSpace(req.WorkDir) != "" {
		cmd.Dir = req.WorkDir
	}
	cmd.Env = BuildChildEnv(os.Environ(), req, c.selfBinPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = fmt.Sprintf("stdout pipe: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = fmt.Sprintf("stderr pipe: %v", err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}

	if err := cmd.Start(); err != nil {
		res.ExitCode = 1
		res.ErrorMessage = fmt.Sprintf("start %s: %v", resolvedBin, err)
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}
	execStarted := time.Now()
	var coldStartMs, ttftMs atomic.Int64
	coldStartMs.Store(-1)
	ttftMs.Store(-1)

	parser := NewStreamParser(c.execType)
	var stderrBuf bytes.Buffer
	var ioWG sync.WaitGroup
	var deltaMu sync.Mutex
	emitDelta := func(s string) {
		if s == "" || onDelta == nil {
			return
		}
		deltaMu.Lock()
		onDelta(s)
		deltaMu.Unlock()
	}
	ioWG.Add(2)

	go func() {
		defer ioWG.Done()
		scanner := bufio.NewScanner(stdoutPipe)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			coldStartMs.CompareAndSwap(-1, time.Since(execStarted).Milliseconds())
			delta, liveLog := parser.FeedLineWithLog(scanner.Text())
			if delta != "" || liveLog != "" {
				ttftMs.CompareAndSwap(-1, time.Since(execStarted).Milliseconds())
			}
			chunk := liveLog
			if chunk == "" {
				chunk = delta
			}
			emitDelta(chunk)
		}
	}()

	go func() {
		defer ioWG.Done()
		scanner := bufio.NewScanner(stderrPipe)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			coldStartMs.CompareAndSwap(-1, time.Since(execStarted).Milliseconds())
			line := scanner.Text()
			stderrBuf.WriteString(line)
			stderrBuf.WriteByte('\n')
			emitDelta("[stderr] " + line + "\n")
		}
	}()

	waitCh := make(chan error, 1)
	go func() {
		ioWG.Wait()
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	var timedOut bool
	var canceled bool

	select {
	case waitErr = <-waitCh:
	case <-execCtx.Done():
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			timedOut = true
		} else {
			canceled = true
		}
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		grace := c.gracePeriod
		if grace <= 0 {
			grace = 2 * time.Second
		}
		select {
		case waitErr = <-waitCh:
		case <-time.After(grace):
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			waitErr = <-waitCh
		}
	}

	parsed := parser.Finalize()
	res.DurationMs = time.Since(started).Milliseconds()
	if cs := coldStartMs.Load(); cs >= 0 {
		res.ColdStartMs = cs
	}
	if tf := ttftMs.Load(); tf >= 0 {
		res.TTFTMs = tf
	} else if res.ColdStartMs > 0 {
		res.TTFTMs = res.ColdStartMs
	}
	res.RawOutput = parsed.RawOutput
	res.RawStream = parsed.RawStream
	res.Stderr = strings.TrimSpace(stderrBuf.String())
	res.StructuredJSON = parsed.StructuredJSON
	if parsed.ModelName != "" {
		res.ModelName = parsed.ModelName
	}
	res.InputTokens = parsed.InputTokens
	res.OutputTokens = parsed.OutputTokens
	res.CostUSD = parsed.CostUSD
	res.TimedOut = timedOut

	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			res.ExitCode = ee.ExitCode()
		}
		if res.ExitCode <= 0 {
			res.ExitCode = 1
		}
	}
	if timedOut {
		res.ExitCode = 124
		res.ErrorMessage = fmt.Sprintf("timeout after %s", timeout)
		return res, fmt.Errorf("cli %s timed out: %w", c.execType, execCtx.Err())
	}
	if canceled {
		if res.ExitCode == 0 {
			res.ExitCode = 130
		}
		res.ErrorMessage = "execution cancelled"
		return res, execCtx.Err()
	}

	if parsed.ErrorMessage != "" {
		res.ErrorMessage = parsed.ErrorMessage
		if res.ExitCode == 0 {
			res.ExitCode = 1
		}
	} else if waitErr != nil {
		if res.Stderr != "" {
			res.ErrorMessage = res.Stderr
		} else {
			res.ErrorMessage = waitErr.Error()
		}
	}

	if res.ExitCode != 0 {
		return res, fmt.Errorf("cli %s exited %d: %s", c.execType, res.ExitCode, res.ErrorMessage)
	}
	return res, nil
}
