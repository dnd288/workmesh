package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCommandGateRunnerSuccessFailureAndEnvStripping(t *testing.T) {
	secrets := []string{
		"CRM_API_TOKEN",
		"WORKMESH_HMAC_SECRET",
		"MEWORK_WEBHOOK_SECRET",
		"TYPESAFE_JEV_API_KEY",
		"MELLO_API_KEY",
		"DEEPSEEK_API_KEY",
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
	}
	for _, k := range secrets {
		t.Setenv(k, "super-secret-"+k)
	}

	runner := NewCommandGateRunner()
	dir := t.TempDir()

	cmd := `pwd; echo "EXTRA=$WORKMESH_TEST_VAR"; ` +
		`for k in CRM_API_TOKEN WORKMESH_HMAC_SECRET MEWORK_WEBHOOK_SECRET TYPESAFE_JEV_API_KEY MELLO_API_KEY DEEPSEEK_API_KEY OPENAI_API_KEY ANTHROPIC_API_KEY; do ` +
		`eval "val=\$$k"; echo "$k=[$val]"; done`

	res := runner.Run(context.Background(), cmd, dir, 5*time.Second, map[string]string{
		"WORKMESH_TEST_VAR": "hello-gate",
	})
	if res.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", res.ExitCode, res.Stderr)
	}
	if res.TimedOut {
		t.Fatalf("expected TimedOut=false")
	}
	if !strings.Contains(res.Stdout, dir) {
		t.Fatalf("expected cwd %s in stdout, got %q", dir, res.Stdout)
	}
	if !strings.Contains(res.Stdout, "EXTRA=hello-gate") {
		t.Fatalf("expected extraEnv in stdout, got %q", res.Stdout)
	}
	for _, k := range secrets {
		want := k + "=[]"
		if !strings.Contains(res.Stdout, want) {
			t.Fatalf("expected stripped secret %s, got stdout:\n%s", want, res.Stdout)
		}
	}

	failRes := runner.Run(context.Background(), `echo "err out" >&2; exit 42`, dir, 5*time.Second, nil)
	if failRes.ExitCode != 42 {
		t.Fatalf("expected exit 42, got %d", failRes.ExitCode)
	}
	if !strings.Contains(failRes.Stderr, "err out") {
		t.Fatalf("expected stderr capture, got %q", failRes.Stderr)
	}
}

func TestCommandGateRunnerTimeoutKillsProcessGroup(t *testing.T) {
	runner := NewCommandGateRunner()
	start := time.Now()

	// Spawn a background child process holding stdout open to confirm -pgid kill cleans up both.
	res := runner.Run(context.Background(), `sleep 20 & wait`, t.TempDir(), 120*time.Millisecond, nil)
	elapsed := time.Since(start)

	if !res.TimedOut {
		t.Fatalf("expected TimedOut=true, got false (exit=%d)", res.ExitCode)
	}
	if res.ExitCode != 124 {
		t.Fatalf("expected ExitCode=124 on timeout, got %d", res.ExitCode)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected -pgid kill to return promptly, took %v", elapsed)
	}
}

func TestCommandGateRunnerCancelAnd4KBTails(t *testing.T) {
	runner := NewCommandGateRunner()

	// 1. Context cancel kills -pgid
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	cancelRes := runner.Run(ctx, `sleep 20 & wait`, t.TempDir(), 5*time.Second, nil)
	if time.Since(start) > 2*time.Second {
		t.Fatalf("expected cancel to kill -pgid quickly, took %v", time.Since(start))
	}
	if cancelRes.TimedOut {
		t.Fatalf("expected TimedOut=false on explicit cancel")
	}

	// 2. 4KB tail truncation preserves ending marker
	tailRes := runner.Run(context.Background(), `python3 -c 'print("A"*8000 + "TAIL_END_MARKER")' 2>/dev/null || printf '%0.sA' {1..8000}; echo "TAIL_END_MARKER"`, t.TempDir(), 5*time.Second, nil)
	if tailRes.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d", tailRes.ExitCode)
	}
	if len(tailRes.StdoutTail) > 4096 {
		t.Fatalf("expected StdoutTail <= 4096 bytes, got %d", len(tailRes.StdoutTail))
	}
	if !strings.HasSuffix(strings.TrimSpace(tailRes.StdoutTail), "TAIL_END_MARKER") {
		t.Fatalf("expected StdoutTail to keep ending marker, got %q", tailRes.StdoutTail[max(0, len(tailRes.StdoutTail)-40):])
	}
}

func TestAssertJSONFile(t *testing.T) {
	dir := t.TempDir()
	kpiPath := filepath.Join(dir, "balance.kpi.json")
	if err := os.WriteFile(kpiPath, []byte(`{"win_rate_min": 0.44, "win_rate_max": 0.56, "overflow": false}`), 0o644); err != nil {
		t.Fatal(err)
	}

	ok, data, err := AssertJSONFile(kpiPath, "win_rate_min >= 0.38 && win_rate_max <= 0.62 && overflow == false")
	if err != nil {
		t.Fatalf("AssertJSONFile error: %v", err)
	}
	if !ok {
		t.Fatalf("expected AssertJSONFile to pass")
	}
	if data["win_rate_min"] != 0.44 {
		t.Fatalf("expected parsed data win_rate_min=0.44, got %v", data["win_rate_min"])
	}

	failOk, _, err := AssertJSONFile(kpiPath, "win_rate_min >= 0.50")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if failOk {
		t.Fatalf("expected AssertJSONFile to return false")
	}

	if _, _, err := AssertJSONFile(filepath.Join(dir, "missing.json"), "a == 1"); err == nil {
		t.Fatalf("expected error for missing file")
	}
}

func TestCommandGateRunStreaming(t *testing.T) {
	runner := NewCommandGateRunner()
	var mu sync.Mutex
	var lines []string
	res := runner.RunStreaming(
		context.Background(),
		`echo "step one"; echo "warn two" >&2; echo "step three"`,
		t.TempDir(),
		5*time.Second,
		nil,
		func(stream, line string) {
			mu.Lock()
			lines = append(lines, stream+":"+line)
			mu.Unlock()
		},
	)
	if res.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", res.ExitCode, res.Stderr)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"stdout:step one", "stderr:warn two", "stdout:step three"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in streamed lines, got:\n%s", want, joined)
		}
	}
	if !strings.Contains(res.Stdout, "step one") || !strings.Contains(res.Stderr, "warn two") {
		t.Fatalf("expected final Stdout/Stderr populated, got out=%q err=%q", res.Stdout, res.Stderr)
	}
}
