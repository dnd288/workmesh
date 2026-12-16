package adapter

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"workmesh/internal/domain"
	"workmesh/internal/store"
)

// LocalRepoAdapter scans local git repositories, normalizes canon documents,
// diffs worktrees (including isolated git metadata clones), and performs
// HITL-gated --no-ff merges back into the base branch.
type LocalRepoAdapter struct {
	Normalizer *DocNormalizer
}

// NewLocalRepoAdapter constructs a LocalRepoAdapter with an optional DocNormalizer.
func NewLocalRepoAdapter(normalizer *DocNormalizer) *LocalRepoAdapter {
	if normalizer == nil {
		normalizer = NewDocNormalizer()
	}
	return &LocalRepoAdapter{Normalizer: normalizer}
}

func (a *LocalRepoAdapter) Name() string {
	return "local_repo"
}

// CollectEvidence implements EvidenceAdapter for local git repositories.
func (a *LocalRepoAdapter) CollectEvidence(ctx context.Context, req EvidenceCollectRequest) ([]domain.EvidenceItem, error) {
	repoPath := strings.TrimSpace(req.RepoPath)
	if repoPath == "" {
		return nil, fmt.Errorf("local_repo: repoPath is required")
	}
	return a.ScanRepo(ctx, req.RoomID, repoPath, req.Files)
}

// ScanRepo inspects git status/log, AGENTS.md, openspec/specs/*, docs/source/*,
// and explicit extraFiles, normalizing docs via DocNormalizer and synthesizing
// ev:repo_canon.
func (a *LocalRepoAdapter) ScanRepo(ctx context.Context, roomID, repoPath string, extraFiles []string) ([]domain.EvidenceItem, error) {
	absRepo, err := filepath.Abs(repoPath)
	if err != nil {
		return nil, fmt.Errorf("resolve repo path %s: %w", repoPath, err)
	}
	info, err := os.Stat(absRepo)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("repo path does not exist or is not a directory: %s", absRepo)
	}

	var items []domain.EvidenceItem
	now := domain.NowRFC3339()

	// 1. git status & current HEAD info
	if statusOut, err := runGit(ctx, absRepo, "status", "--short", "--branch"); err == nil {
		headSHA, _ := runGit(ctx, absRepo, "rev-parse", "--short", "HEAD")
		content := strings.TrimSpace(statusOut)
		if strings.TrimSpace(headSHA) != "" {
			content = fmt.Sprintf("HEAD: %s\n%s", strings.TrimSpace(headSHA), content)
		}
		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:git_status",
			SourceKind:  "repo_doc",
			Title:       "Git Repository Status",
			SourceURL:   absRepo,
			ContentText: strings.TrimSpace(content),
			Metadata:    map[string]any{"repoPath": absRepo},
			CreatedAt:   now,
		})
	}

	// 2. git log -n 10
	logOut, logErr := runGit(ctx, absRepo, "log", "-n", "10", "--oneline", "--decorate")
	if logErr == nil {
		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:git_log",
			SourceKind:  "repo_doc",
			Title:       "Recent Git Log (Last 10 Commits)",
			SourceURL:   absRepo,
			ContentText: strings.TrimSpace(logOut),
			Metadata:    map[string]any{"repoPath": absRepo},
			CreatedAt:   now,
		})
	} else if strings.Contains(logErr.Error(), "does not have any commits yet") {
		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:git_log",
			SourceKind:  "repo_doc",
			Title:       "Recent Git Log (Last 10 Commits)",
			SourceURL:   absRepo,
			ContentText: "(repository has no commits yet)",
			Metadata:    map[string]any{"repoPath": absRepo},
			CreatedAt:   now,
		})
	}

	// 3. AGENTS.md
	agentsPath := filepath.Join(absRepo, "AGENTS.md")
	if rawAgents, err := os.ReadFile(agentsPath); err == nil {
		doc, err := a.Normalizer.NormalizeBytes(ctx, agentsPath, rawAgents)
		text := string(rawAgents)
		if err == nil {
			text = doc.ContentMD
		}
		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:agents_md",
			SourceKind:  "repo_doc",
			Title:       "AGENTS.md",
			SourceURL:   agentsPath,
			ContentText: text,
			Metadata:    map[string]any{"path": "AGENTS.md"},
			CreatedAt:   now,
		})
	}

	// 4. openspec/specs/*
	var specsSummaryParts []string
	specsDir := filepath.Join(absRepo, "openspec", "specs")
	if stInfo, err := os.Stat(specsDir); err == nil && stInfo.IsDir() {
		specFiles := collectFilesSorted(specsDir, map[string]bool{
			".md": true, ".markdown": true, ".txt": true, ".json": true, ".yaml": true, ".yml": true,
		})
		for _, sf := range specFiles {
			rel, _ := filepath.Rel(absRepo, sf)
			doc, err := a.Normalizer.NormalizeFile(ctx, sf)
			if err != nil {
				continue
			}
			specsSummaryParts = append(specsSummaryParts, fmt.Sprintf("### %s\n\n%s", filepath.ToSlash(rel), doc.ContentMD))
		}
		if len(specsSummaryParts) > 0 {
			items = append(items, domain.EvidenceItem{
				RoomID:      roomID,
				EvKey:       "ev:openspec_specs",
				SourceKind:  "repo_doc",
				Title:       "OpenSpec Specifications",
				SourceURL:   specsDir,
				ContentText: strings.Join(specsSummaryParts, "\n\n---\n\n"),
				Metadata:    map[string]any{"fileCount": len(specsSummaryParts)},
				CreatedAt:   now,
			})
		}
	}

	// 5. Auto-normalize docs/source/* and explicit files into individual items + ev:repo_canon
	seenFiles := map[string]bool{}
	var sourceFiles []string

	sourceDir := filepath.Join(absRepo, "docs", "source")
	if stInfo, err := os.Stat(sourceDir); err == nil && stInfo.IsDir() {
		for _, p := range collectFilesSorted(sourceDir, map[string]bool{
			".doc": true, ".docx": true, ".pdf": true, ".md": true, ".markdown": true, ".txt": true, ".json": true,
		}) {
			clean := filepath.Clean(p)
			if !seenFiles[clean] {
				seenFiles[clean] = true
				sourceFiles = append(sourceFiles, clean)
			}
		}
	}
	for _, ef := range extraFiles {
		ef = strings.TrimSpace(ef)
		if ef == "" {
			continue
		}
		if !filepath.IsAbs(ef) {
			ef = filepath.Join(absRepo, ef)
		}
		clean := filepath.Clean(ef)
		if !seenFiles[clean] {
			seenFiles[clean] = true
			sourceFiles = append(sourceFiles, clean)
		}
	}

	var canonParts []string
	usedEvKeys := map[string]bool{
		"ev:git_status":     true,
		"ev:git_log":        true,
		"ev:agents_md":      true,
		"ev:openspec_specs": true,
		"ev:repo_canon":     true,
	}

	for _, fpath := range sourceFiles {
		doc, err := a.Normalizer.NormalizeFile(ctx, fpath)
		if err != nil {
			return nil, fmt.Errorf("normalize repo source %s: %w", fpath, err)
		}
		rel, relErr := filepath.Rel(absRepo, fpath)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			rel = filepath.Base(fpath)
		}
		rel = filepath.ToSlash(rel)

		baseName := strings.TrimSuffix(filepath.Base(fpath), filepath.Ext(fpath))
		evKey := SanitizeEvKey("ev:doc_", baseName)
		if usedEvKeys[evKey] {
			evKey = SanitizeEvKey("ev:doc_", rel)
		}
		usedEvKeys[evKey] = true

		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       evKey,
			SourceKind:  "repo_doc",
			Title:       doc.Title,
			SourceURL:   fpath,
			ContentText: doc.ContentMD,
			Metadata: map[string]any{
				"relativePath": rel,
				"format":       doc.Format,
				"method":       doc.Method,
				"wordCount":    doc.WordCount,
			},
			CreatedAt: now,
		})

		canonParts = append(canonParts, fmt.Sprintf("# Source Canon: %s (%s)\n\n%s", rel, evKey, doc.ContentMD))
	}

	if len(canonParts) > 0 {
		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:repo_canon",
			SourceKind:  "repo_doc",
			Title:       "Repository Canonical Documentation",
			SourceURL:   sourceDir,
			ContentText: strings.Join(canonParts, "\n\n---\n\n"),
			Metadata:    map[string]any{"sourceCount": len(canonParts)},
			CreatedAt:   now,
		})
	} else if len(specsSummaryParts) > 0 {
		items = append(items, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       "ev:repo_canon",
			SourceKind:  "repo_doc",
			Title:       "Repository Canonical Specifications",
			SourceURL:   specsDir,
			ContentText: strings.Join(specsSummaryParts, "\n\n---\n\n"),
			Metadata:    map[string]any{"sourceCount": len(specsSummaryParts), "from": "openspec/specs"},
			CreatedAt:   now,
		})
	}

	return items, nil
}

// SetupWorktree creates an isolated git worktree for a room branch, falling back
// to an independent local clone (isolatedGitMetadata = true) if git worktree
// cannot write outside the worktree boundary or forceIsolated is true.
func (a *LocalRepoAdapter) SetupWorktree(ctx context.Context, repoPath, worktreePath, baseBranch, branchName string, forceIsolated bool) (bool, error) {
	absRepo, err := filepath.Abs(repoPath)
	if err != nil {
		return false, err
	}
	absWT, err := filepath.Abs(worktreePath)
	if err != nil {
		return false, err
	}
	if baseBranch == "" {
		baseBranch = detectDefaultBranch(ctx, absRepo)
	}
	if branchName == "" {
		return false, fmt.Errorf("branchName is required")
	}
	if err := os.MkdirAll(filepath.Dir(absWT), 0o755); err != nil {
		return false, fmt.Errorf("mkdir worktree parent: %w", err)
	}

	isolated := forceIsolated
	if !isolated {
		// Create standard git worktree (try new branch first, then existing branch).
		_, err := runGit(ctx, absRepo, "worktree", "add", "-b", branchName, absWT, baseBranch)
		if err != nil {
			// If branch already exists, attach it to worktree.
			if _, err2 := runGit(ctx, absRepo, "worktree", "add", absWT, branchName); err2 != nil {
				isolated = true
			}
		}
	}

	if isolated {
		_ = os.RemoveAll(absWT)
		if _, err := runGit(ctx, absRepo, "clone", "--no-hardlinks", "--branch", baseBranch, absRepo, absWT); err != nil {
			return true, fmt.Errorf("isolated clone fallback failed: %w", err)
		}
		if _, err := runGit(ctx, absWT, "checkout", "-b", branchName); err != nil {
			if _, err2 := runGit(ctx, absWT, "checkout", branchName); err2 != nil {
				return true, fmt.Errorf("checkout branch %s in isolated worktree: %w", branchName, err)
			}
		}
	}

	_ = ensureWorkmeshGitExcluded(ctx, absWT)
	return isolated, nil
}

func ensureWorkmeshGitExcluded(ctx context.Context, worktreeDir string) error {
	exclRel, err := runGit(ctx, worktreeDir, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	exclPath := strings.TrimSpace(exclRel)
	if !filepath.IsAbs(exclPath) {
		exclPath = filepath.Join(worktreeDir, exclPath)
	}
	if err := os.MkdirAll(filepath.Dir(exclPath), 0o755); err != nil {
		return err
	}
	raw, _ := os.ReadFile(exclPath)
	if strings.Contains(string(raw), ".workmesh/") {
		return nil
	}
	prefix := ""
	if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) {
		prefix = "\n"
	}
	return os.WriteFile(exclPath, append(raw, []byte(prefix+".workmesh/\n")...), 0o644)
}

// DiffWorktree computes the unified diff (committed branch diff + uncommitted
// working tree changes + untracked files) for either standard git_worktree or
// isolated clone mode.
func (a *LocalRepoAdapter) DiffWorktree(ctx context.Context, repoPath, worktreePath, baseBranch, branchName string, isolated bool) (string, error) {
	workDir := strings.TrimSpace(worktreePath)
	if workDir == "" {
		workDir = strings.TrimSpace(repoPath)
	}
	if workDir == "" {
		return "", fmt.Errorf("diff worktree: repoPath or worktreePath is required")
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}

	if baseBranch == "" {
		if repoPath != "" {
			baseBranch = detectDefaultBranch(ctx, repoPath)
		} else {
			baseBranch = detectDefaultBranch(ctx, absWorkDir)
		}
	}

	baseRef := baseBranch
	if isolated && repoPath != "" {
		if sha, err := runGit(ctx, repoPath, "rev-parse", "--verify", baseBranch); err == nil {
			sha = strings.TrimSpace(sha)
			// Check if base commit exists in isolated worktree; if not, fetch it read-only.
			if _, err := runGit(ctx, absWorkDir, "cat-file", "-e", sha+"^{commit}"); err != nil {
				_, _ = runGit(ctx, absWorkDir, "fetch", "--no-tags", repoPath, baseBranch)
			}
			if _, err := runGit(ctx, absWorkDir, "cat-file", "-e", sha+"^{commit}"); err == nil {
				baseRef = sha
			}
		}
	} else if _, err := runGit(ctx, absWorkDir, "rev-parse", "--verify", baseRef); err != nil {
		// Fallback to HEAD~1 or HEAD if baseBranch doesn't exist locally
		if _, err2 := runGit(ctx, absWorkDir, "rev-parse", "--verify", "HEAD~1"); err2 == nil {
			baseRef = "HEAD~1"
		} else {
			baseRef = "HEAD"
		}
	}

	targetRef := "HEAD"
	if branchName != "" {
		if _, err := runGit(ctx, absWorkDir, "rev-parse", "--verify", branchName); err == nil {
			// If we are inside worktree, HEAD is normally on branchName, but
			// uncommitted edits exist on working tree; check if HEAD == branchName.
			curBranch, _ := runGit(ctx, absWorkDir, "rev-parse", "--abbrev-ref", "HEAD")
			if strings.TrimSpace(curBranch) != branchName {
				targetRef = branchName
			}
		}
	}

	var sections []string

	committedDiff, err := runGit(ctx, absWorkDir, "diff", baseRef+"..."+targetRef)
	if err != nil {
		committedDiff, err = runGit(ctx, absWorkDir, "diff", baseRef+".."+targetRef)
		if err != nil {
			return "", fmt.Errorf("git diff %s..%s: %w", baseRef, targetRef, err)
		}
	}
	if strings.TrimSpace(committedDiff) != "" {
		sections = append(sections, committedDiff)
	}

	if targetRef == "HEAD" {
		if uncommitted, err := runGit(ctx, absWorkDir, "diff", "HEAD"); err == nil && strings.TrimSpace(uncommitted) != "" {
			sections = append(sections, "# Uncommitted Changes\n"+uncommitted)
		}
		if untracked, err := runGit(ctx, absWorkDir, "ls-files", "--others", "--exclude-standard"); err == nil {
			var files []string
			for _, line := range strings.Split(strings.TrimSpace(untracked), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, ".workmesh/") || line == ".workmesh" {
					continue
				}
				files = append(files, line)
			}
			if len(files) > 0 {
				var ub strings.Builder
				ub.WriteString("# Untracked Files\n")
				for _, f := range files {
					ub.WriteString("+++ " + f + "\n")
					if raw, rerr := os.ReadFile(filepath.Join(absWorkDir, f)); rerr == nil && len(raw) <= 8192 && utf8.Valid(raw) {
						for _, ln := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
							ub.WriteString("+ " + ln + "\n")
						}
					}
				}
				sections = append(sections, ub.String())
			}
		}
	}

	return strings.TrimSpace(strings.Join(sections, "\n\n")), nil
}

// MergeApproved performs a `git merge --no-ff` from room.BranchName into
// room.BaseBranch inside room.RepoPath. When requireHITLGate is true, it
// strictly enforces st.HasApproveSync(ctx, room.ID) first.
func (a *LocalRepoAdapter) MergeApproved(ctx context.Context, st *store.Store, room domain.Room, requireHITLGate bool) (map[string]any, error) {
	if requireHITLGate {
		if err := VerifyApproval(ctx, st, room.ID); err != nil {
			return nil, err
		}
	}
	repoPath := strings.TrimSpace(room.RepoPath)
	if repoPath == "" {
		return nil, fmt.Errorf("merge approved: room %s has empty repoPath", room.ID)
	}
	absRepo, err := filepath.Abs(repoPath)
	if err != nil {
		return nil, err
	}
	branchName := strings.TrimSpace(room.BranchName)
	if branchName == "" {
		return nil, fmt.Errorf("merge approved: room %s has empty branchName", room.ID)
	}
	baseBranch := strings.TrimSpace(room.BaseBranch)
	if baseBranch == "" {
		baseBranch = detectDefaultBranch(ctx, absRepo)
	}

	// If isolated git metadata clone was used, bring commits from WorktreePath into RepoPath first.
	if room.IsolatedGitMeta && strings.TrimSpace(room.WorktreePath) != "" {
		absWT, err := filepath.Abs(room.WorktreePath)
		if err != nil {
			return nil, err
		}
		refspec := fmt.Sprintf("refs/heads/%s:refs/heads/%s", branchName, branchName)
		if _, err := runGit(ctx, absRepo, "fetch", absWT, refspec); err != nil {
			// Fallback to force refspec if branch ref already existed in repoPath
			if _, err2 := runGit(ctx, absRepo, "fetch", "-f", absWT, refspec); err2 != nil {
				return nil, fmt.Errorf("fetch isolated worktree branch %s: %w", branchName, err)
			}
		}
	}

	if _, err := runGit(ctx, absRepo, "checkout", baseBranch); err != nil {
		return nil, fmt.Errorf("checkout base branch %s: %w", baseBranch, err)
	}

	mergeMsg := fmt.Sprintf("workmesh: merge %s into %s (room %s)", branchName, baseBranch, room.ID)
	if _, err := runGit(ctx, absRepo, "merge", "--no-ff", branchName, "-m", mergeMsg); err != nil {
		return nil, fmt.Errorf("git merge --no-ff %s: %w", branchName, err)
	}

	sha, err := runGit(ctx, absRepo, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("read merge commit SHA: %w", err)
	}

	return map[string]any{
		"merged":          true,
		"repoPath":        absRepo,
		"baseBranch":      baseBranch,
		"branchName":      branchName,
		"mergeCommit":     strings.TrimSpace(sha),
		"isolated":        room.IsolatedGitMeta,
		"requireHitlGate": requireHITLGate,
	}, nil
}

// ExecuteAction implements ActionAdapter for local_merge actions.
func (a *LocalRepoAdapter) ExecuteAction(ctx context.Context, st *store.Store, req ActionRequest) (ActionResult, error) {
	requireGate := req.RequireHITLGate || req.ActionKind == "local_merge" || req.ActionKind == ""
	details, err := a.MergeApproved(ctx, st, req.Room, requireGate)
	if err != nil {
		return ActionResult{
			Adapter:    a.Name(),
			ActionKind: req.ActionKind,
			Success:    false,
			Summary:    err.Error(),
		}, err
	}
	return ActionResult{
		Adapter:    a.Name(),
		ActionKind: "local_merge",
		Success:    true,
		Summary:    fmt.Sprintf("Merged %s into %s (%v)", req.Room.BranchName, details["baseBranch"], details["mergeCommit"]),
		Details:    details,
	}, nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, errText)
	}
	return stdout.String(), nil
}

func detectDefaultBranch(ctx context.Context, repoPath string) string {
	for _, candidate := range []string{"main", "master"} {
		if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", candidate); err == nil {
			return candidate
		}
	}
	if cur, err := runGit(ctx, repoPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		cur = strings.TrimSpace(cur)
		if cur != "" && cur != "HEAD" {
			return cur
		}
	}
	return "main"
}

func collectFilesSorted(root string, allowedExts map[string]bool) []string {
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if allowedExts[ext] {
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out
}
