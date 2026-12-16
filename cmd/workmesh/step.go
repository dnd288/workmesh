package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
)

func runStep(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printStepUsage(stderr)
		return 1
	}

	sub := strings.TrimSpace(args[0])
	rest := args[1:]

	switch sub {
	case "post-message":
		return runStepPostMessage(rest, stdout, stderr)
	case "add-finding":
		return runStepAddFinding(rest, stdout, stderr)
	case "write-artifact":
		return runStepWriteArtifact(rest, stdout, stderr)
	case "resolve-finding":
		return runStepResolveFinding(rest, stdout, stderr)
	case "list-evidence":
		return runStepListEvidence(rest, stdout, stderr)
	case "assert-json":
		return runStepAssertJSON(rest, stdout, stderr)
	case "validate-openspec":
		return runStepValidateOpenSpec(rest, stdout, stderr)
	case "merge-worktree":
		return runStepMergeWorktree(rest, stdout, stderr)
	case "-h", "--help", "help":
		printStepUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "workmesh step: unknown subcommand %q\n\n", sub)
		printStepUsage(stderr)
		return 1
	}
}

func printStepUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: workmesh step <subcommand> [flags]

Subcommands:
  post-message       Post a message into the current room via scoped attempt token
  add-finding        Record a structured DebateFinding against an artifact
  write-artifact     Write the next versioned Markdown artifact in the current room
  resolve-finding    Update a DebateFinding status (FIXED, REJECTED_WITH_REASON, etc.)
  list-evidence      Print valid EvidencePack items for the current room as JSON
  assert-json        Evaluate a deterministic expression against a JSON file (local)
  validate-openspec  Validate openspec/changes/<id>/{proposal.md,design.md,tasks.md,specs/}
  merge-worktree     Commit worktree changes and merge branch into base branch (--no-ff)
`)
}

func loadAttemptContext() (executor.AttemptContextFile, error) {
	var ctxObj executor.AttemptContextFile

	ctxPath := strings.TrimSpace(os.Getenv("WORKMESH_CONTEXT_FILE"))
	if ctxPath == "" {
		if cwd, err := os.Getwd(); err == nil {
			dir := cwd
			for {
				cand := filepath.Join(dir, ".workmesh", "context.json")
				if info, serr := os.Stat(cand); serr == nil && !info.IsDir() {
					ctxPath = cand
					break
				}
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
	}

	if ctxPath != "" {
		raw, err := os.ReadFile(ctxPath)
		if err != nil {
			return ctxObj, fmt.Errorf("read %s: %w", ctxPath, err)
		}
		if err := json.Unmarshal(raw, &ctxObj); err != nil {
			return ctxObj, fmt.Errorf("parse %s: %w", ctxPath, err)
		}
	}

	if v := strings.TrimSpace(os.Getenv("WORKMESH_SERVER_URL")); v != "" && ctxObj.ServerURL == "" {
		ctxObj.ServerURL = v
	}
	if v := strings.TrimSpace(os.Getenv("WORKMESH_ROOM_ID")); v != "" && ctxObj.RoomID == "" {
		ctxObj.RoomID = v
	}
	if v := strings.TrimSpace(os.Getenv("WORKMESH_ATTEMPT_TOKEN")); v != "" && ctxObj.AttemptToken == "" {
		ctxObj.AttemptToken = v
	}
	if v := strings.TrimSpace(os.Getenv("WORKMESH_ATTEMPT_ID")); v != "" && ctxObj.AttemptID == "" {
		ctxObj.AttemptID = v
	}

	if ctxObj.ServerURL == "" || ctxObj.RoomID == "" || ctxObj.AttemptToken == "" {
		return ctxObj, fmt.Errorf("missing attempt context (.workmesh/context.json or WORKMESH_CONTEXT_FILE with server_url, room_id, attempt_token)")
	}
	return ctxObj, nil
}

func loadAttemptContextOptional() (executor.AttemptContextFile, bool) {
	ctxObj, err := loadAttemptContext()
	if err == nil {
		return ctxObj, true
	}
	// Still try partial read without requiring ServerURL/AttemptToken
	ctxPath := strings.TrimSpace(os.Getenv("WORKMESH_CONTEXT_FILE"))
	if ctxPath == "" {
		if cwd, gerr := os.Getwd(); gerr == nil {
			dir := cwd
			for {
				cand := filepath.Join(dir, ".workmesh", "context.json")
				if info, serr := os.Stat(cand); serr == nil && !info.IsDir() {
					ctxPath = cand
					break
				}
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
	}
	if ctxPath != "" {
		if raw, rerr := os.ReadFile(ctxPath); rerr == nil {
			if json.Unmarshal(raw, &ctxObj) == nil {
				return ctxObj, true
			}
		}
	}
	return ctxObj, false
}

func doStepRequest(ctxObj executor.AttemptContextFile, method, subPath string, payload any) ([]byte, error) {
	base := strings.TrimRight(strings.TrimSpace(ctxObj.ServerURL), "/")
	endpoint := fmt.Sprintf("%s/api/rooms/%s/step/%s", base, url.PathEscape(ctxObj.RoomID), strings.TrimPrefix(subPath, "/"))

	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+ctxObj.AttemptToken)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return respBytes, nil
}

func splitCSVFlags(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runStepPostMessage(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step post-message", flag.ContinueOnError)
	fs.SetOutput(stderr)
	summaryFlag := fs.String("summary", "", "Markdown summary message")
	summaryFileFlag := fs.String("summary-file", "", "Path to Markdown summary file")
	mentionsFlag := fs.String("mentions", "", "Comma-separated @mentions")
	badgeFlag := fs.String("badge", "", "Optional author badge")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	summary := strings.TrimSpace(*summaryFlag)
	if summary == "" && strings.TrimSpace(*summaryFileFlag) != "" {
		raw, err := os.ReadFile(*summaryFileFlag)
		if err != nil {
			fmt.Fprintf(stderr, "step post-message: read %s: %v\n", *summaryFileFlag, err)
			return 1
		}
		summary = strings.TrimSpace(string(raw))
	}
	if summary == "" {
		fmt.Fprintln(stderr, "step post-message: --summary or --summary-file is required")
		return 2
	}

	ctxObj, err := loadAttemptContext()
	if err != nil {
		fmt.Fprintf(stderr, "step post-message: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"summary":  summary,
		"mentions": splitCSVFlags(*mentionsFlag),
	}
	if strings.TrimSpace(*badgeFlag) != "" {
		payload["authorBadge"] = strings.TrimSpace(*badgeFlag)
	}

	respBytes, err := doStepRequest(ctxObj, http.MethodPost, "message", payload)
	if err != nil {
		fmt.Fprintf(stderr, "step post-message: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSpace(string(respBytes)))
	return 0
}

func runStepAddFinding(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step add-finding", flag.ContinueOnError)
	fs.SetOutput(stderr)
	sevFlag := fs.String("severity", "MUST_FIX", "HALLUCINATION | MUST_FIX | RISK | JUDGMENT_CALL")
	artFlag := fs.String("artifact", "", "Target artifact key")
	artVerFlag := fs.Int("artifact-version", 0, "Target artifact version")
	evFlag := fs.String("evidence", "", "Comma-separated ev:... keys")
	titleFlag := fs.String("title", "", "Short finding title")
	critiqueFlag := fs.String("critique", "", "Detailed critique markdown")
	critiqueFileFlag := fs.String("critique-file", "", "Path to critique markdown file")
	optAFlag := fs.String("option-a", "", "Option A label for JUDGMENT_CALL")
	optBFlag := fs.String("option-b", "", "Option B label for JUDGMENT_CALL")
	targetRoleFlag := fs.String("target-role", "", "Target author role")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	critique := strings.TrimSpace(*critiqueFlag)
	if critique == "" && strings.TrimSpace(*critiqueFileFlag) != "" {
		raw, err := os.ReadFile(*critiqueFileFlag)
		if err != nil {
			fmt.Fprintf(stderr, "step add-finding: read %s: %v\n", *critiqueFileFlag, err)
			return 1
		}
		critique = strings.TrimSpace(string(raw))
	}
	title := strings.TrimSpace(*titleFlag)
	if title == "" {
		title = critique
	}
	if critique == "" {
		critique = title
	}
	if strings.TrimSpace(*artFlag) == "" || title == "" {
		fmt.Fprintln(stderr, "step add-finding: --artifact and --title (or --critique) are required")
		return 2
	}

	ctxObj, err := loadAttemptContext()
	if err != nil {
		fmt.Fprintf(stderr, "step add-finding: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"severity":        strings.ToUpper(strings.TrimSpace(*sevFlag)),
		"artifactKey":     strings.TrimSpace(*artFlag),
		"artifactVersion": *artVerFlag,
		"evidenceKeys":    splitCSVFlags(*evFlag),
		"title":           title,
		"critiqueMd":      critique,
		"optionALabel":    strings.TrimSpace(*optAFlag),
		"optionBLabel":    strings.TrimSpace(*optBFlag),
		"targetRole":      strings.TrimSpace(*targetRoleFlag),
	}

	respBytes, err := doStepRequest(ctxObj, http.MethodPost, "finding", payload)
	if err != nil {
		fmt.Fprintf(stderr, "step add-finding: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSpace(string(respBytes)))
	return 0
}

func runStepWriteArtifact(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step write-artifact", flag.ContinueOnError)
	fs.SetOutput(stderr)
	keyFlag := fs.String("key", "", "Artifact key (e.g. proposal, enriched_cv)")
	fileFlag := fs.String("file", "", "Path to Markdown file")
	contentFlag := fs.String("content", "", "Inline Markdown content")
	titleFlag := fs.String("title", "", "Artifact title")
	noteFlag := fs.String("note", "", "Change note")
	baseEvFlag := fs.String("base-ev-key", "", "Optional baseline evidence key")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	key := strings.TrimSpace(*keyFlag)
	content := *contentFlag
	if strings.TrimSpace(content) == "" && strings.TrimSpace(*fileFlag) != "" {
		raw, err := os.ReadFile(*fileFlag)
		if err != nil {
			fmt.Fprintf(stderr, "step write-artifact: read %s: %v\n", *fileFlag, err)
			return 1
		}
		content = string(raw)
	}
	if key == "" || strings.TrimSpace(content) == "" {
		fmt.Fprintln(stderr, "step write-artifact: --key and (--file or --content) are required")
		return 2
	}

	ctxObj, err := loadAttemptContext()
	if err != nil {
		fmt.Fprintf(stderr, "step write-artifact: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"key":       key,
		"title":     strings.TrimSpace(*titleFlag),
		"contentMd": content,
		"note":      strings.TrimSpace(*noteFlag),
		"baseEvKey": strings.TrimSpace(*baseEvFlag),
	}

	respBytes, err := doStepRequest(ctxObj, http.MethodPost, "artifact", payload)
	if err != nil {
		fmt.Fprintf(stderr, "step write-artifact: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSpace(string(respBytes)))
	return 0
}

func runStepResolveFinding(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step resolve-finding", flag.ContinueOnError)
	fs.SetOutput(stderr)
	idFlag := fs.String("id", "", "Finding ID")
	statusFlag := fs.String("status", "", "FIXED | REJECTED_WITH_REASON | NEEDS_HITL | RESOLVED_BY_HITL")
	inVerFlag := fs.Int("in-version", -1, "Resolved in artifact version")
	noteFlag := fs.String("note", "", "Resolution note")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if strings.TrimSpace(*idFlag) == "" || strings.TrimSpace(*statusFlag) == "" {
		fmt.Fprintln(stderr, "step resolve-finding: --id and --status are required")
		return 2
	}

	ctxObj, err := loadAttemptContext()
	if err != nil {
		fmt.Fprintf(stderr, "step resolve-finding: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"id":     strings.TrimSpace(*idFlag),
		"status": strings.ToUpper(strings.TrimSpace(*statusFlag)),
		"note":   strings.TrimSpace(*noteFlag),
	}
	if *inVerFlag >= 0 {
		payload["resolvedInVer"] = *inVerFlag
	}

	respBytes, err := doStepRequest(ctxObj, http.MethodPost, "resolve", payload)
	if err != nil {
		fmt.Fprintf(stderr, "step resolve-finding: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSpace(string(respBytes)))
	return 0
}

func runStepListEvidence(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step list-evidence", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctxObj, err := loadAttemptContext()
	if err != nil {
		fmt.Fprintf(stderr, "step list-evidence: %v\n", err)
		return 1
	}

	respBytes, err := doStepRequest(ctxObj, http.MethodGet, "evidence", nil)
	if err != nil {
		fmt.Fprintf(stderr, "step list-evidence: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSpace(string(respBytes)))
	return 0
}

func runStepAssertJSON(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step assert-json", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fileFlag := fs.String("file", "", "Path to JSON file")
	exprFlag := fs.String("expr", "", "Boolean assertion expression")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	filePath := strings.TrimSpace(*fileFlag)
	expr := strings.TrimSpace(*exprFlag)
	if filePath == "" || expr == "" {
		fmt.Fprintln(stderr, "step assert-json: --file and --expr are required")
		return 2
	}

	ok, data, err := gate.AssertJSONFile(filePath, expr)
	if err != nil {
		fmt.Fprintf(stderr, "assert-json error: %v\n", err)
		return 1
	}

	out, _ := json.Marshal(map[string]any{
		"ok":   ok,
		"file": filePath,
		"expr": expr,
		"data": data,
	})
	if !ok {
		fmt.Fprintln(stderr, string(out))
		return 1
	}
	fmt.Fprintln(stdout, string(out))
	return 0
}

func runStepValidateOpenSpec(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step validate-openspec", flag.ContinueOnError)
	fs.SetOutput(stderr)
	changeFlag := fs.String("change", "", "OpenSpec change ID under openspec/changes/<id>")
	repoFlag := fs.String("repo", ".", "Repository / worktree root path")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	changeID := strings.TrimSpace(*changeFlag)
	if changeID == "" && fs.NArg() > 0 {
		changeID = strings.TrimSpace(fs.Arg(0))
	}
	if changeID == "" {
		if ctxObj, ok := loadAttemptContextOptional(); ok && strings.TrimSpace(ctxObj.ChangeID) != "" {
			changeID = strings.TrimSpace(ctxObj.ChangeID)
		}
	}
	if changeID == "" {
		fmt.Fprintln(stderr, "validate-openspec: --change <id> is required")
		return 2
	}
	if filepath.IsAbs(changeID) || strings.Contains(changeID, "..") || strings.ContainsAny(changeID, `/\`) {
		fmt.Fprintf(stderr, "validate-openspec: invalid change id %q\n", changeID)
		return 1
	}

	root := strings.TrimSpace(*repoFlag)
	if root == "" {
		root = "."
	}
	changeDir := filepath.Join(root, "openspec", "changes", changeID)
	info, err := os.Stat(changeDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "validate-openspec: change directory missing: %s\n", changeDir)
		return 1
	}

	var problems []string
	for _, fname := range []string{"proposal.md", "design.md", "tasks.md"} {
		fpath := filepath.Join(changeDir, fname)
		raw, rerr := os.ReadFile(fpath)
		if rerr != nil {
			problems = append(problems, fmt.Sprintf("missing %s", fpath))
			continue
		}
		if strings.TrimSpace(string(raw)) == "" {
			problems = append(problems, fmt.Sprintf("empty %s", fpath))
			continue
		}
		if fname == "design.md" && !strings.Contains(string(raw), "### [DECISION LOG]") {
			problems = append(problems, fmt.Sprintf("%s missing required '### [DECISION LOG]' section", fpath))
		}
	}

	specsDir := filepath.Join(changeDir, "specs")
	sInfo, serr := os.Stat(specsDir)
	if serr != nil || !sInfo.IsDir() {
		problems = append(problems, fmt.Sprintf("missing specs/ directory: %s", specsDir))
	} else {
		nonEmptyCount := 0
		_ = filepath.WalkDir(specsDir, func(p string, d os.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			if raw, rerr := os.ReadFile(p); rerr == nil && strings.TrimSpace(string(raw)) != "" {
				nonEmptyCount++
			}
			return nil
		})
		if nonEmptyCount == 0 {
			problems = append(problems, fmt.Sprintf("specs/ directory %s contains no non-empty spec files", specsDir))
		}
	}

	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintf(stderr, "validate-openspec FAIL: %s\n", p)
		}
		return 1
	}

	fmt.Fprintf(stdout, "validate-openspec PASS: %s (proposal.md, design.md [DECISION LOG], tasks.md, specs/)\n", changeDir)
	return 0
}

func runStepMergeWorktree(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("step merge-worktree", flag.ContinueOnError)
	fs.SetOutput(stderr)
	changeFlag := fs.String("change", "", "Change ID")
	repoFlag := fs.String("repo", "", "Base git repository path")
	wtFlag := fs.String("worktree", "", "Worktree / isolated clone directory path")
	branchFlag := fs.String("branch", "", "Feature branch name")
	baseFlag := fs.String("base", "", "Base branch name (default main)")
	isolatedFlag := fs.Bool("isolated", false, "Force isolated git metadata clone merge")
	dataDirFlag := fs.String("data-dir", "data", "Workmesh data directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var isolatedSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "isolated" {
			isolatedSet = true
		}
	})

	ctxObj, hasCtx := loadAttemptContextOptional()
	changeID := strings.TrimSpace(*changeFlag)
	if changeID == "" && hasCtx {
		changeID = strings.TrimSpace(ctxObj.ChangeID)
	}

	worktreePath := strings.TrimSpace(*wtFlag)
	if worktreePath == "" && hasCtx {
		worktreePath = strings.TrimSpace(ctxObj.WorkDir)
	}
	if worktreePath == "" {
		if cwd, err := os.Getwd(); err == nil {
			worktreePath = cwd
		}
	}

	repoPath := strings.TrimSpace(*repoFlag)
	branchName := strings.TrimSpace(*branchFlag)
	baseBranch := strings.TrimSpace(*baseFlag)
	isolated := *isolatedFlag

	if hasCtx && ctxObj.Extra != nil {
		if repoPath == "" {
			if v, ok := ctxObj.Extra["repo_path"].(string); ok {
				repoPath = strings.TrimSpace(v)
			} else if v, ok := ctxObj.Extra["repoPath"].(string); ok {
				repoPath = strings.TrimSpace(v)
			}
		}
	}

	if hasCtx && ctxObj.ServerURL != "" && ctxObj.RoomID != "" && (repoPath == "" || !isolatedSet || branchName == "" || baseBranch == "") {
		if rm, err := fetchRoomFromServer(ctxObj.ServerURL, ctxObj.RoomID); err == nil {
			if repoPath == "" {
				repoPath = strings.TrimSpace(rm.RepoPath)
			}
			if worktreePath == "" {
				worktreePath = strings.TrimSpace(rm.WorktreePath)
			}
			if branchName == "" {
				branchName = strings.TrimSpace(rm.BranchName)
			}
			if baseBranch == "" {
				baseBranch = strings.TrimSpace(rm.BaseBranch)
			}
			if !isolatedSet {
				isolated = rm.IsolatedGitMeta
			}
		}
	}

	if branchName == "" && hasCtx {
		branchName = strings.TrimSpace(ctxObj.BranchName)
	}
	if baseBranch == "" && hasCtx {
		baseBranch = strings.TrimSpace(ctxObj.BaseBranch)
	}
	if baseBranch == "" {
		baseBranch = "main"
	}

	if worktreePath != "" {
		if branchName == "" {
			if out, err := exec.Command("git", "-C", worktreePath, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
				br := strings.TrimSpace(string(out))
				if br != "" && br != "HEAD" {
					branchName = br
				}
			}
		}
		dotGitInfo, dotGitErr := os.Stat(filepath.Join(worktreePath, ".git"))
		if repoPath == "" {
			if dotGitErr == nil && !dotGitInfo.IsDir() {
				// Standard linked git worktree: common dir is <repo>/.git
				if out, err := exec.Command("git", "-C", worktreePath, "rev-parse", "--git-common-dir").Output(); err == nil {
					common := strings.TrimSpace(string(out))
					if !filepath.IsAbs(common) {
						common = filepath.Join(worktreePath, common)
					}
					repoPath = filepath.Dir(filepath.Clean(common))
				}
			} else if dotGitErr == nil && dotGitInfo.IsDir() {
				// Isolated clone: check origin remote URL if local path
				if out, err := exec.Command("git", "-C", worktreePath, "remote", "get-url", "origin").Output(); err == nil {
					orig := strings.TrimSpace(string(out))
					if orig != "" && !strings.Contains(orig, "://") {
						repoPath = orig
					}
				}
			}
		}
		if !isolatedSet && dotGitErr == nil && dotGitInfo.IsDir() && repoPath != "" && filepath.Clean(repoPath) != filepath.Clean(worktreePath) {
			isolated = true
		}
	}

	if branchName == "" && changeID != "" {
		branchName = "feat/" + changeID
	}

	wsMgr := executor.NewWorkspaceManager(strings.TrimSpace(*dataDirFlag), "")
	sha, err := wsMgr.MergeWorktree(context.Background(), repoPath, worktreePath, baseBranch, branchName, isolated)
	if err != nil {
		fmt.Fprintf(stderr, "merge-worktree error: %v\n", err)
		return 1
	}

	out, _ := json.Marshal(map[string]any{
		"merged":   true,
		"commit":   sha,
		"repoPath": repoPath,
		"branch":   branchName,
		"base":     baseBranch,
		"isolated": isolated,
	})
	fmt.Fprintln(stdout, string(out))
	return 0
}

func fetchRoomFromServer(serverURL, roomID string) (domain.Room, error) {
	endpoint := fmt.Sprintf("%s/api/rooms/%s", strings.TrimRight(serverURL, "/"), url.PathEscape(roomID))
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(endpoint)
	if err != nil {
		return domain.Room{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return domain.Room{}, fmt.Errorf("GET %s: status %d", endpoint, resp.StatusCode)
	}
	var detail domain.RoomDetail
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&detail); err != nil {
		return domain.Room{}, err
	}
	return detail.Room, nil
}
