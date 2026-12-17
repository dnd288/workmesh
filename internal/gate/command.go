package gate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const defaultTailBytes = 4096

var strippedSecretEnvVars = map[string]bool{
	"CRM_API_TOKEN":         true,
	"WORKMESH_HMAC_SECRET":  true,
	"MEWORK_WEBHOOK_SECRET": true,
	"TYPESAFE_JEV_API_KEY":  true,
	"MELLO_API_KEY":         true,
	"DEEPSEEK_API_KEY":      true,
	"OPENAI_API_KEY":        true,
	"ANTHROPIC_API_KEY":     true,
}

// CommandResult captures execution output and status from a System 0 command gate.
type CommandResult struct {
	ExitCode   int    `json:"exitCode"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	StdoutTail string `json:"stdoutTail"`
	StderrTail string `json:"stderrTail"`
	DurationMs int64  `json:"durationMs"`
	TimedOut   bool   `json:"timedOut"`
}

// CommandGateRunner executes deterministic bash command gates with process-group isolation
// and stripped external secrets.
type CommandGateRunner struct {
	TailBytes int
}

// NewCommandGateRunner creates a CommandGateRunner keeping 4KB stdout/stderr tails.
func NewCommandGateRunner() *CommandGateRunner {
	return &CommandGateRunner{TailBytes: defaultTailBytes}
}

// Run executes cmdStr via `bash -lc` in a dedicated process group (`Setpgid: true`),
// stripping external secret env vars and killing `-pgid` on timeout or cancellation.
func (r *CommandGateRunner) Run(ctx context.Context, cmdStr, cwd string, timeout time.Duration, extraEnv map[string]string) CommandResult {
	return r.RunStreaming(ctx, cmdStr, cwd, timeout, extraEnv, nil)
}

// RunStreaming executes cmdStr like Run while invoking onLine("stdout"|"stderr", line) in real time.
func (r *CommandGateRunner) RunStreaming(
	ctx context.Context,
	cmdStr, cwd string,
	timeout time.Duration,
	extraEnv map[string]string,
	onLine func(stream, line string),
) CommandResult {
	tailLimit := defaultTailBytes
	if r != nil && r.TailBytes > 0 {
		tailLimit = r.TailBytes
	}

	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if err := runCtx.Err(); err != nil {
		timedOut := errors.Is(err, context.DeadlineExceeded)
		exitCode := -1
		if timedOut {
			exitCode = 124
		}
		errMsg := err.Error()
		return CommandResult{
			ExitCode:   exitCode,
			Stderr:     errMsg,
			StderrTail: tailUTF8(errMsg, tailLimit),
			DurationMs: time.Since(start).Milliseconds(),
			TimedOut:   timedOut,
		}
	}

	cmd := exec.Command("bash", "-lc", cmdStr)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = buildSanitizedEnv(extraEnv)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var stdoutBuf, stderrBuf bytes.Buffer
	var ioWG sync.WaitGroup
	var emitMu sync.Mutex
	emitLine := func(stream, line string) {
		if onLine == nil {
			return
		}
		emitMu.Lock()
		onLine(stream, line)
		emitMu.Unlock()
	}

	if onLine != nil {
		stdoutPipe, err := cmd.StdoutPipe()
		if err != nil {
			errMsg := fmt.Sprintf("stdout pipe: %v", err)
			return CommandResult{ExitCode: -1, Stderr: errMsg, StderrTail: tailUTF8(errMsg, tailLimit), DurationMs: time.Since(start).Milliseconds()}
		}
		stderrPipe, err := cmd.StderrPipe()
		if err != nil {
			errMsg := fmt.Sprintf("stderr pipe: %v", err)
			return CommandResult{ExitCode: -1, Stderr: errMsg, StderrTail: tailUTF8(errMsg, tailLimit), DurationMs: time.Since(start).Milliseconds()}
		}

		if err := cmd.Start(); err != nil {
			errMsg := err.Error()
			return CommandResult{
				ExitCode:   -1,
				Stderr:     errMsg,
				StderrTail: tailUTF8(errMsg, tailLimit),
				DurationMs: time.Since(start).Milliseconds(),
			}
		}

		ioWG.Add(2)
		go func() {
			defer ioWG.Done()
			scanner := bufio.NewScanner(stdoutPipe)
			scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for scanner.Scan() {
				line := scanner.Text()
				stdoutBuf.WriteString(line)
				stdoutBuf.WriteByte('\n')
				emitLine("stdout", line)
			}
		}()
		go func() {
			defer ioWG.Done()
			scanner := bufio.NewScanner(stderrPipe)
			scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for scanner.Scan() {
				line := scanner.Text()
				stderrBuf.WriteString(line)
				stderrBuf.WriteByte('\n')
				emitLine("stderr", line)
			}
		}()
	} else {
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf

		if err := cmd.Start(); err != nil {
			errMsg := err.Error()
			return CommandResult{
				ExitCode:   -1,
				Stderr:     errMsg,
				StderrTail: tailUTF8(errMsg, tailLimit),
				DurationMs: time.Since(start).Milliseconds(),
			}
		}
	}

	doneCh := make(chan error, 1)
	go func() {
		ioWG.Wait()
		doneCh <- cmd.Wait()
	}()

	var waitErr error
	var timedOut bool

	select {
	case waitErr = <-doneCh:
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			timedOut = true
		}
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		waitErr = <-doneCh
	}

	stdout := stdoutBuf.String()
	stderr := stderrBuf.String()
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if timedOut {
			exitCode = 124
		} else if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
		if stderr == "" && !errors.As(waitErr, &exitErr) {
			stderr = waitErr.Error()
		}
	}

	return CommandResult{
		ExitCode:   exitCode,
		Stdout:     stdout,
		Stderr:     stderr,
		StdoutTail: tailUTF8(stdout, tailLimit),
		StderrTail: tailUTF8(stderr, tailLimit),
		DurationMs: time.Since(start).Milliseconds(),
		TimedOut:   timedOut,
	}
}

func buildSanitizedEnv(extraEnv map[string]string) []string {
	merged := make(map[string]string)
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if strippedSecretEnvVars[k] {
			continue
		}
		merged[k] = v
	}
	for k, v := range extraEnv {
		if strippedSecretEnvVars[k] {
			continue
		}
		merged[k] = v
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func tailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// AssertJSONFile reads a JSON object from filePath and evaluates expr against its fields.
func AssertJSONFile(filePath, expr string) (bool, map[string]any, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return false, nil, fmt.Errorf("read json file %s: %w", filePath, err)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return false, nil, fmt.Errorf("parse json file %s: %w", filePath, err)
	}
	if data == nil {
		return false, nil, fmt.Errorf("json file %s must contain a JSON object", filePath)
	}
	ok, err := EvaluateExpr(expr, data)
	if err != nil {
		return false, data, err
	}
	return ok, data, nil
}
