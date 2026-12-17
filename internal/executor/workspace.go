package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"workmesh/internal/domain"
)

// WorkspaceManager prepares isolated scratch_ro directories and git_worktree sandboxes.
type WorkspaceManager struct {
	dataDir   string
	skillsDir string
}

// NewWorkspaceManager constructs a WorkspaceManager storing workspaces, bare repos,
// and worktrees under dataDir and loading SKILL.md bundles from skillsDir.
func NewWorkspaceManager(dataDir, skillsDir string) *WorkspaceManager {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "data"
	}
	return &WorkspaceManager{
		dataDir:   dataDir,
		skillsDir: skillsDir,
	}
}

// Prepare sets up the attempt's working directory according to opts.Room.WorkspaceMode.
func (wm *WorkspaceManager) Prepare(ctx context.Context, opts WorkspacePrepOpts) (PreparedWorkspace, error) {
	mode := strings.TrimSpace(opts.Room.WorkspaceMode)
	if mode == "" {
		mode = domain.WorkspaceScratchRO
	}

	switch mode {
	case domain.WorkspaceScratchRO:
		return wm.prepareScratchRO(opts)
	case domain.WorkspaceGitWorktree:
		return wm.prepareGitWorktree(ctx, opts)
	default:
		return PreparedWorkspace{}, fmt.Errorf("unsupported workspace mode %q", mode)
	}
}

func (wm *WorkspaceManager) prepareScratchRO(opts WorkspacePrepOpts) (PreparedWorkspace, error) {
	roomSeg := safeSegment(opts.Room.ID, "room")
	attSeg := safeSegment(opts.AttemptID, domain.NewID("att"))
	workDir := filepath.Join(wm.dataDir, "workspaces", roomSeg, attSeg)
	evidenceDir := filepath.Join(workDir, "evidence")
	inputsDir := filepath.Join(workDir, "inputs")
	workmeshDir := filepath.Join(workDir, ".workmesh")

	for _, dir := range []string{workDir, evidenceDir, inputsDir, workmeshDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return PreparedWorkspace{}, fmt.Errorf("create workspace dir %s: %w", dir, err)
		}
	}

	evKeys, err := writeEvidenceDir(evidenceDir, opts.Evidence)
	if err != nil {
		return PreparedWorkspace{}, err
	}
	if err := writeInputsDir(inputsDir, opts.Inputs); err != nil {
		return PreparedWorkspace{}, err
	}

	ws := PreparedWorkspace{
		Mode:        domain.WorkspaceScratchRO,
		WorkDir:     workDir,
		WorkmeshDir: workmeshDir,
		ContextFile: filepath.Join(workmeshDir, "context.json"),
		PromptFile:  filepath.Join(workmeshDir, "PROMPT.md"),
		EvidenceDir: evidenceDir,
		InputsDir:   inputsDir,
		ValidEvKeys: evKeys,
	}

	if err := wm.populateWorkmeshDir(&ws, opts, ""); err != nil {
		return PreparedWorkspace{}, err
	}
	return ws, nil
}

func (wm *WorkspaceManager) prepareGitWorktree(ctx context.Context, opts WorkspacePrepOpts) (PreparedWorkspace, error) {
	changeID := strings.TrimSpace(opts.ChangeID)
	if changeID == "" && opts.Room.ContextMeta != nil {
		if v, ok := opts.Room.ContextMeta["change_id"].(string); ok {
			changeID = strings.TrimSpace(v)
		}
		if changeID == "" {
			if itemMap, ok := opts.Room.ContextMeta["item"].(map[string]any); ok {
				if v, ok := itemMap["change_id"].(string); ok {
					changeID = strings.TrimSpace(v)
				} else if v, ok := itemMap["changeId"].(string); ok {
					changeID = strings.TrimSpace(v)
				}
			}
		}
	}
	if changeID == "" {
		changeID = opts.Room.ID
	}
	changeSlug := safeSegment(changeID, "change")

	baseBranch := strings.TrimSpace(opts.Room.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}
	branchName := strings.TrimSpace(opts.Room.BranchName)
	if branchName == "" {
		branchName = "feat/" + changeSlug
	}

	repoURL := strings.TrimSpace(opts.RepoURL)
	repoPath := strings.TrimSpace(opts.Room.RepoPath)
	if repoURL == "" && looksLikeRemoteURL(repoPath) {
		repoURL = repoPath
		repoPath = ""
	}

	isRemote := false
	if repoURL != "" {
		isRemote = true
		barePath, err := wm.ensureBareRepo(ctx, repoURL)
		if err != nil {
			return PreparedWorkspace{}, err
		}
		repoPath = barePath
	}

	if repoPath == "" {
		return PreparedWorkspace{}, fmt.Errorf("git_worktree requires room.repoPath or repoURL")
	}
	absRepo, err := filepath.Abs(repoPath)
	if err == nil {
		repoPath = absRepo
	}

	if !isRemote {
		if err := ensureLocalRepoReady(ctx, repoPath, baseBranch); err != nil {
			return PreparedWorkspace{}, err
		}
	}

	worktreePath := strings.TrimSpace(opts.Room.WorktreePath)
	if worktreePath == "" {
		if isRemote || isBareRepo(ctx, repoPath) {
			worktreePath = filepath.Join(wm.dataDir, "worktrees", safeSegment(opts.Room.ID, changeSlug))
		} else {
			worktreePath = filepath.Join(repoPath, ".worktrees", changeSlug)
			_ = addGitInfoExclude(repoPath, ".worktrees/")
		}
	}
	if absWT, err := filepath.Abs(worktreePath); err == nil {
		worktreePath = absWT
	}

	isolated := opts.ForceIsolatedGitMeta || opts.Room.IsolatedGitMeta

	if isExistingGitDir(ctx, worktreePath) {
		if !isLinkedWorktree(worktreePath) {
			isolated = true
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(worktreePath), 0o755); err != nil {
			return PreparedWorkspace{}, fmt.Errorf("mkdir worktree parent: %w", err)
		}

		if !isolated {
			if err := createLinkedWorktree(ctx, repoPath, worktreePath, baseBranch, branchName); err != nil {
				// Automatic fallback when git worktree add fails (e.g. sandbox locks parent .git/worktrees).
				_ = os.RemoveAll(worktreePath)
				isolated = true
			}
		}
		if isolated {
			if err := createIsolatedWorktree(ctx, repoPath, worktreePath, baseBranch, branchName); err != nil {
				return PreparedWorkspace{}, err
			}
		}
	}

	_ = ensureGitIdentity(ctx, worktreePath)
	if err := addGitInfoExclude(worktreePath, ".workmesh/"); err != nil {
		return PreparedWorkspace{}, fmt.Errorf("exclude .workmesh in git info/exclude: %w", err)
	}

	workmeshDir := filepath.Join(worktreePath, ".workmesh")
	evidenceDir := filepath.Join(workmeshDir, "evidence")
	inputsDir := filepath.Join(workmeshDir, "inputs")
	for _, dir := range []string{workmeshDir, evidenceDir, inputsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return PreparedWorkspace{}, fmt.Errorf("create .workmesh dir %s: %w", dir, err)
		}
	}

	evKeys, err := writeEvidenceDir(evidenceDir, opts.Evidence)
	if err != nil {
		return PreparedWorkspace{}, err
	}
	if err := writeInputsDir(inputsDir, opts.Inputs); err != nil {
		return PreparedWorkspace{}, err
	}

	ws := PreparedWorkspace{
		Mode:            domain.WorkspaceGitWorktree,
		WorkDir:         worktreePath,
		WorktreePath:    worktreePath,
		BranchName:      branchName,
		BaseBranch:      baseBranch,
		IsolatedGitMeta: isolated,
		WorkmeshDir:     workmeshDir,
		ContextFile:     filepath.Join(workmeshDir, "context.json"),
		PromptFile:      filepath.Join(workmeshDir, "PROMPT.md"),
		EvidenceDir:     evidenceDir,
		InputsDir:       inputsDir,
		ValidEvKeys:     evKeys,
	}

	if err := wm.populateWorkmeshDir(&ws, opts, changeSlug); err != nil {
		return PreparedWorkspace{}, err
	}
	return ws, nil
}

func (wm *WorkspaceManager) populateWorkmeshDir(ws *PreparedWorkspace, opts WorkspacePrepOpts, changeID string) error {
	if ws.ValidEvKeys == nil {
		ws.ValidEvKeys = []string{}
	}
	promptText := opts.Prompt
	if strings.TrimSpace(promptText) == "" {
		promptText = fmt.Sprintf("Room: %s\nStage: %s\nRole: %s\n", opts.Room.ID, opts.StageID, opts.RoleID)
	}
	if err := os.WriteFile(ws.PromptFile, []byte(promptText), 0o644); err != nil {
		return fmt.Errorf("write PROMPT.md: %w", err)
	}

	if strings.TrimSpace(opts.OutputSchema) != "" {
		schemaPath := filepath.Join(ws.WorkmeshDir, "schema.json")
		if err := os.WriteFile(schemaPath, []byte(opts.OutputSchema), 0o644); err != nil {
			return fmt.Errorf("write schema.json: %w", err)
		}
		ws.SchemaFile = schemaPath
	}

	if strings.TrimSpace(opts.RoleSoul) != "" {
		soulPath := filepath.Join(ws.WorkmeshDir, "SOUL.md")
		if err := os.WriteFile(soulPath, []byte(opts.RoleSoul), 0o644); err != nil {
			return fmt.Errorf("write .workmesh/SOUL.md: %w", err)
		}
		ws.SoulFile = soulPath
	}
	if strings.TrimSpace(opts.RoleMemory) != "" || strings.TrimSpace(opts.RoleSoul) != "" {
		memPath := filepath.Join(ws.WorkmeshDir, "MEMORY.md")
		if err := os.WriteFile(memPath, []byte(opts.RoleMemory), 0o644); err != nil {
			return fmt.Errorf("write .workmesh/MEMORY.md: %w", err)
		}
		ws.MemoryFile = memPath
	}
	if strings.TrimSpace(opts.SharedContextMD) != "" {
		scPath := filepath.Join(ws.WorkmeshDir, "SHARED_CONTEXT.md")
		if err := os.WriteFile(scPath, []byte(opts.SharedContextMD), 0o644); err != nil {
			return fmt.Errorf("write .workmesh/SHARED_CONTEXT.md: %w", err)
		}
		ws.SharedContextFile = scPath
	}

	skillOrder := collectWorkspaceSkills(opts.Skills, opts.RoleLocalSkillsDir, opts.InlineSkills)
	var excludePatterns []string

	for _, sk := range skillOrder {
		skClean := safeSegment(sk, "")
		if skClean == "" {
			continue
		}

		srcDir := ""
		inlineContent := ""
		if strings.TrimSpace(opts.RoleLocalSkillsDir) != "" {
			cand := filepath.Join(opts.RoleLocalSkillsDir, sk)
			if _, serr := os.Stat(filepath.Join(cand, "SKILL.md")); serr == nil {
				srcDir = cand
			}
		}
		if srcDir == "" && strings.TrimSpace(wm.skillsDir) != "" {
			cand := filepath.Join(wm.skillsDir, sk)
			if _, serr := os.Stat(filepath.Join(cand, "SKILL.md")); serr == nil {
				srcDir = cand
			}
		}
		if srcDir == "" && len(opts.InlineSkills) > 0 {
			if txt, ok := opts.InlineSkills[sk]; ok && strings.TrimSpace(txt) != "" {
				inlineContent = txt
			}
		}
		if srcDir == "" && inlineContent == "" {
			continue
		}

		wmSkillDir := filepath.Join(ws.WorkmeshDir, "skills", skClean)
		if err := writeSkillBundle(wmSkillDir, srcDir, inlineContent); err != nil {
			return fmt.Errorf("materialize skill %s into .workmesh: %w", skClean, err)
		}

		// Mirror skills into runner-native directories in the working folder.
		nativeTargets := []string{".agents/skills/" + skClean}
		if ws.Mode == domain.WorkspaceScratchRO || strings.EqualFold(opts.ExecutorType, "claude") {
			nativeTargets = append(nativeTargets, ".claude/skills/"+skClean)
		}
		for _, relTarget := range nativeTargets {
			dstDir := filepath.Join(ws.WorkDir, filepath.FromSlash(relTarget))
			if ws.Mode == domain.WorkspaceGitWorktree {
				// Never clobber an existing tracked skill folder in a git worktree repo.
				if _, serr := os.Stat(dstDir); serr == nil {
					continue
				}
				excludePatterns = append(excludePatterns, relTarget+"/")
			}
			if err := writeSkillBundle(dstDir, srcDir, inlineContent); err != nil {
				return fmt.Errorf("materialize skill %s into %s: %w", skClean, relTarget, err)
			}
		}

		ws.LoadedSkills = append(ws.LoadedSkills, skClean)
	}

	if ws.Mode == domain.WorkspaceGitWorktree && len(excludePatterns) > 0 {
		if err := addGitInfoExclude(ws.WorkDir, excludePatterns...); err != nil {
			return fmt.Errorf("exclude injected skills in git info/exclude: %w", err)
		}
	}

	if ws.Mode == domain.WorkspaceScratchRO && (ws.SoulFile != "" || ws.MemoryFile != "" || ws.SharedContextFile != "" || len(ws.LoadedSkills) > 0) {
		if err := writeScratchPersonaFiles(ws, opts); err != nil {
			return err
		}
	}

	ctxPayload := AttemptContextFile{
		RoomID:            opts.Room.ID,
		RunID:             opts.RunID,
		StageExecID:       opts.StageExecID,
		StageID:           opts.StageID,
		RoleID:            opts.RoleID,
		AttemptID:         opts.AttemptID,
		ServerURL:         opts.ServerURL,
		AttemptToken:      opts.AttemptToken,
		WorkDir:           ws.WorkDir,
		EvidenceDir:       ws.EvidenceDir,
		InputsDir:         ws.InputsDir,
		SoulFile:          ws.SoulFile,
		MemoryFile:        ws.MemoryFile,
		SharedContextFile: ws.SharedContextFile,
		ValidEvKeys:       ws.ValidEvKeys,
		LoadedSkills: ws.LoadedSkills,
		BranchName:   ws.BranchName,
		BaseBranch:   ws.BaseBranch,
		ChangeID:     changeID,
		Extra:        opts.ExtraContext,
	}
	rawCtx, err := json.MarshalIndent(ctxPayload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal context.json: %w", err)
	}
	if err := os.WriteFile(ws.ContextFile, append(rawCtx, '\n'), 0o644); err != nil {
		return fmt.Errorf("write context.json: %w", err)
	}
	return nil
}

func (wm *WorkspaceManager) ensureBareRepo(ctx context.Context, repoURL string) (string, error) {
	bareRoot := filepath.Join(wm.dataDir, "bare-repos")
	if err := os.MkdirAll(bareRoot, 0o755); err != nil {
		return "", fmt.Errorf("mkdir bare-repos: %w", err)
	}
	barePath := filepath.Join(bareRoot, slugFromURL(repoURL)+".git")
	if _, err := os.Stat(barePath); os.IsNotExist(err) {
		if _, err := runGit(ctx, "", "clone", "--bare", repoURL, barePath); err != nil {
			return "", fmt.Errorf("git clone --bare %s: %w", repoURL, err)
		}
		return barePath, nil
	}
	if _, err := runGit(ctx, barePath, "fetch", "--prune", "origin", "+refs/heads/*:refs/heads/*"); err != nil {
		if _, err2 := runGit(ctx, barePath, "fetch", "--prune"); err2 != nil {
			return "", fmt.Errorf("git fetch bare repo %s: %w", barePath, err)
		}
	}
	return barePath, nil
}

// MergeWorktree commits any pending tracked/untracked changes in worktreePath (excluding .workmesh/),
// syncs isolated clone metadata back if isolated=true, and merges branchName into baseBranch with --no-ff.
func (wm *WorkspaceManager) MergeWorktree(ctx context.Context, repoPath, worktreePath, baseBranch, branchName string, isolated bool) (string, error) {
	if strings.TrimSpace(baseBranch) == "" {
		baseBranch = "main"
	}

	if strings.TrimSpace(worktreePath) != "" {
		_ = ensureGitIdentity(ctx, worktreePath)
		_ = addGitInfoExclude(worktreePath, ".workmesh/")
		if status, err := runGit(ctx, worktreePath, "status", "--porcelain"); err == nil && strings.TrimSpace(status) != "" {
			if _, err := runGit(ctx, worktreePath, "add", "-A"); err != nil {
				return "", fmt.Errorf("git add in worktree: %w", err)
			}
			msg := "workmesh: commit changes"
			if branchName != "" {
				msg = fmt.Sprintf("workmesh: commit %s", branchName)
			}
			if _, err := runGit(ctx, worktreePath, "commit", "-m", msg); err != nil {
				return "", fmt.Errorf("git commit in worktree: %w", err)
			}
		}
		if strings.TrimSpace(branchName) == "" {
			if br, err := runGit(ctx, worktreePath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
				branchName = strings.TrimSpace(br)
			}
		}
	}

	if strings.TrimSpace(repoPath) == "" {
		return "", fmt.Errorf("repoPath is required for MergeWorktree")
	}
	if strings.TrimSpace(branchName) == "" {
		return "", fmt.Errorf("branchName is required for MergeWorktree")
	}

	if isolated && strings.TrimSpace(worktreePath) != "" {
		refSpec := fmt.Sprintf("+refs/heads/%s:refs/heads/%s", branchName, branchName)
		if _, err := runGit(ctx, repoPath, "fetch", worktreePath, refSpec); err != nil {
			return "", fmt.Errorf("fetch isolated clone branch %s: %w", branchName, err)
		}
	}

	if isBareRepo(ctx, repoPath) {
		tmpDir, err := os.MkdirTemp("", "workmesh-bare-merge-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmpDir)
		if _, err := runGit(ctx, "", "clone", "--no-hardlinks", "--branch", baseBranch, repoPath, tmpDir); err != nil {
			return "", fmt.Errorf("clone bare repo for merge: %w", err)
		}
		_ = ensureGitIdentity(ctx, tmpDir)
		if _, err := runGit(ctx, tmpDir, "merge", "--no-ff", "origin/"+branchName, "-m", fmt.Sprintf("Merge branch '%s' into %s", branchName, baseBranch)); err != nil {
			if _, err2 := runGit(ctx, tmpDir, "fetch", repoPath, branchName); err2 != nil {
				return "", fmt.Errorf("merge branch %s: %w", branchName, err)
			}
			if _, err2 := runGit(ctx, tmpDir, "merge", "--no-ff", "FETCH_HEAD", "-m", fmt.Sprintf("Merge branch '%s' into %s", branchName, baseBranch)); err2 != nil {
				return "", fmt.Errorf("merge branch %s: %w", branchName, err2)
			}
		}
		if _, err := runGit(ctx, tmpDir, "push", "origin", baseBranch); err != nil {
			return "", fmt.Errorf("push merged %s to bare repo: %w", baseBranch, err)
		}
		sha, err := runGit(ctx, repoPath, "rev-parse", "refs/heads/"+baseBranch)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(sha), nil
	}

	_ = ensureGitIdentity(ctx, repoPath)
	if _, err := runGit(ctx, repoPath, "checkout", baseBranch); err != nil {
		return "", fmt.Errorf("checkout base branch %s: %w", baseBranch, err)
	}
	mergeMsg := fmt.Sprintf("Merge branch '%s' into %s", branchName, baseBranch)
	if _, err := runGit(ctx, repoPath, "merge", "--no-ff", branchName, "-m", mergeMsg); err != nil {
		return "", fmt.Errorf("merge --no-ff %s: %w", branchName, err)
	}
	return wm.GetWorktreeHeadSHA(repoPath), nil
}

// GetWorktreeHeadSHA returns the current HEAD commit SHA of dir, or "" if unavailable.
func (wm *WorkspaceManager) GetWorktreeHeadSHA(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	out, err := runGit(context.Background(), dir, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// WriteFinishRequested creates the .workmesh/FINISH_REQUESTED graceful-finish marker file.
func (wm *WorkspaceManager) WriteFinishRequested(workDir string) error {
	if strings.TrimSpace(workDir) == "" {
		return fmt.Errorf("workDir is required")
	}
	dir := filepath.Join(workDir, ".workmesh")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	content := fmt.Sprintf("requested_at=%s\n", time.Now().UTC().Format(time.RFC3339Nano))
	return os.WriteFile(filepath.Join(dir, "FINISH_REQUESTED"), []byte(content), 0o644)
}

func ensureLocalRepoReady(ctx context.Context, repoPath, baseBranch string) error {
	if _, err := runGit(ctx, repoPath, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("%s is not a git repository: %w", repoPath, err)
	}
	if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", "HEAD"); err != nil {
		// Unborn repo with zero commits: create an initial commit on baseBranch.
		_ = ensureGitIdentity(ctx, repoPath)
		_, _ = runGit(ctx, repoPath, "symbolic-ref", "HEAD", "refs/heads/"+baseBranch)
		status, _ := runGit(ctx, repoPath, "status", "--porcelain")
		if strings.TrimSpace(status) != "" {
			if _, err := runGit(ctx, repoPath, "add", "-A"); err != nil {
				return fmt.Errorf("stage initial files: %w", err)
			}
			if _, err := runGit(ctx, repoPath, "commit", "-m", "chore: initial commit"); err != nil {
				return fmt.Errorf("create initial commit: %w", err)
			}
		} else {
			if _, err := runGit(ctx, repoPath, "commit", "--allow-empty", "-m", "chore: initial commit"); err != nil {
				return fmt.Errorf("create empty initial commit: %w", err)
			}
		}
	}

	if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", "refs/heads/"+baseBranch); err != nil {
		if _, err := runGit(ctx, repoPath, "branch", baseBranch, "HEAD"); err != nil {
			return fmt.Errorf("ensure base branch %s: %w", baseBranch, err)
		}
	}
	return nil
}

func createLinkedWorktree(ctx context.Context, repoPath, worktreePath, baseBranch, branchName string) error {
	_, _ = runGit(ctx, repoPath, "worktree", "prune")
	if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", "refs/heads/"+branchName); err == nil {
		_, err = runGit(ctx, repoPath, "worktree", "add", worktreePath, branchName)
		return err
	}
	_, err := runGit(ctx, repoPath, "worktree", "add", "-b", branchName, worktreePath, baseBranch)
	return err
}

func createIsolatedWorktree(ctx context.Context, repoPath, worktreePath, baseBranch, branchName string) error {
	if _, err := runGit(ctx, "", "clone", "--no-hardlinks", "--branch", baseBranch, repoPath, worktreePath); err != nil {
		if _, err2 := runGit(ctx, "", "clone", "--no-hardlinks", repoPath, worktreePath); err2 != nil {
			return fmt.Errorf("isolated git clone --no-hardlinks: %w", err)
		}
	}
	if _, err := runGit(ctx, worktreePath, "rev-parse", "--verify", "refs/heads/"+branchName); err == nil {
		if _, err := runGit(ctx, worktreePath, "checkout", branchName); err != nil {
			return fmt.Errorf("checkout branch %s in isolated clone: %w", branchName, err)
		}
	} else if _, err := runGit(ctx, worktreePath, "rev-parse", "--verify", "refs/remotes/origin/"+branchName); err == nil {
		if _, err := runGit(ctx, worktreePath, "checkout", "-b", branchName, "origin/"+branchName); err != nil {
			return fmt.Errorf("checkout remote branch %s in isolated clone: %w", branchName, err)
		}
	} else {
		if _, err := runGit(ctx, worktreePath, "checkout", "-b", branchName); err != nil {
			return fmt.Errorf("create branch %s in isolated clone: %w", branchName, err)
		}
	}
	return nil
}

func addGitInfoExclude(gitDirOrWorktree string, patterns ...string) error {
	commonDir, err := runGit(context.Background(), gitDirOrWorktree, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	commonDir = strings.TrimSpace(commonDir)
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDirOrWorktree, commonDir)
	}
	excludePath := filepath.Join(commonDir, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}

	existingBytes, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := string(existingBytes)
	existingLines := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		existingLines[strings.TrimSpace(line)] = true
	}

	var toAdd []string
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p != "" && !existingLines[p] {
			toAdd = append(toAdd, p)
			existingLines[p] = true
		}
	}
	if len(toAdd) == 0 {
		return nil
	}

	var buf strings.Builder
	buf.WriteString(content)
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		buf.WriteByte('\n')
	}
	for _, p := range toAdd {
		buf.WriteString(p)
		buf.WriteByte('\n')
	}
	return os.WriteFile(excludePath, []byte(buf.String()), 0o644)
}

func ensureGitIdentity(ctx context.Context, dir string) error {
	if name, err := runGit(ctx, dir, "config", "user.name"); err != nil || strings.TrimSpace(name) == "" {
		_, _ = runGit(ctx, dir, "config", "user.name", "Workmesh")
	}
	if email, err := runGit(ctx, dir, "config", "user.email"); err != nil || strings.TrimSpace(email) == "" {
		_, _ = runGit(ctx, dir, "config", "user.email", "workmesh@local")
	}
	return nil
}

func isBareRepo(ctx context.Context, dir string) bool {
	out, err := runGit(ctx, dir, "rev-parse", "--is-bare-repository")
	return err == nil && strings.TrimSpace(out) == "true"
}

func isExistingGitDir(ctx context.Context, dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	out, err := runGit(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

func isLinkedWorktree(worktreePath string) bool {
	info, err := os.Stat(filepath.Join(worktreePath, ".git"))
	if err != nil {
		return false
	}
	// Linked worktrees have a .git file ("gitdir: ..."), whereas isolated clones have a .git directory.
	return !info.IsDir()
}

func writeEvidenceDir(evidenceDir string, items []domain.EvidenceItem) ([]string, error) {
	keys := make([]string, 0, len(items))
	for i, ev := range items {
		keys = append(keys, ev.EvKey)
		name := safeSegment(strings.ReplaceAll(ev.EvKey, ":", "_"), fmt.Sprintf("ev_%d", i)) + ".md"
		target := filepath.Join(evidenceDir, name)

		// If re-preparing into an existing attempt/worktree dir, remove prior read-only file first.
		if _, err := os.Stat(target); err == nil {
			_ = os.Chmod(target, 0o644)
			_ = os.Remove(target)
		}

		var body strings.Builder
		fmt.Fprintf(&body, "# %s (%s)\n", ev.Title, ev.EvKey)
		if ev.SourceKind != "" {
			fmt.Fprintf(&body, "- Source: %s\n", ev.SourceKind)
		}
		if ev.SourceURL != "" {
			fmt.Fprintf(&body, "- URL: %s\n", ev.SourceURL)
		}
		body.WriteString("\n")
		body.WriteString(ev.ContentText)
		if !strings.HasSuffix(ev.ContentText, "\n") {
			body.WriteByte('\n')
		}

		if err := os.WriteFile(target, []byte(body.String()), 0o644); err != nil {
			return nil, fmt.Errorf("write evidence %s: %w", target, err)
		}
		if err := os.Chmod(target, 0o444); err != nil {
			return nil, fmt.Errorf("chmod 0444 evidence %s: %w", target, err)
		}
	}
	return keys, nil
}

func writeInputsDir(inputsDir string, inputs map[string]string) error {
	for relName, content := range inputs {
		clean := filepath.Clean(relName)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
			return fmt.Errorf("invalid input filename %q", relName)
		}
		target := filepath.Join(inputsDir, clean)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("mkdir input dir %s: %w", target, err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write input %s: %w", target, err)
		}
	}
	return nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fullArgs := make([]string, 0, len(args)+2)
	if dir != "" {
		fullArgs = append(fullArgs, "-C", dir)
	}
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, msg)
	}
	return stdout.String(), nil
}

func looksLikeRemoteURL(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "http://") ||
		strings.HasPrefix(low, "ssh://") ||
		strings.HasPrefix(low, "git@") ||
		strings.HasPrefix(low, "file://")
}

var unsafeSegRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func safeSegment(s, fallback string) string {
	clean := strings.Trim(unsafeSegRe.ReplaceAllString(strings.TrimSpace(s), "-"), ".-")
	if clean == "" {
		return fallback
	}
	return clean
}

func slugFromURL(raw string) string {
	s := strings.TrimSuffix(strings.TrimSpace(raw), ".git")
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "ssh://")
	s = strings.TrimPrefix(s, "file://")
	s = strings.ReplaceAll(s, ":", "-")
	return safeSegment(s, "repo")
}

func collectWorkspaceSkills(explicit []string, localDir string, inline map[string]string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(sk string) {
		k := strings.TrimSpace(sk)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	for _, sk := range explicit {
		add(sk)
	}
	if strings.TrimSpace(localDir) != "" {
		if entries, err := os.ReadDir(localDir); err == nil {
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				if _, err := os.Stat(filepath.Join(localDir, e.Name(), "SKILL.md")); err == nil {
					add(e.Name())
				}
			}
		}
	}
	if len(inline) > 0 {
		var keys []string
		for k := range inline {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k)
		}
	}
	return out
}

func writeSkillBundle(dstDir, srcDir, inlineContent string) error {
	if srcDir != "" {
		return copyDirRecursive(srcDir, dstDir)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dstDir, "SKILL.md"), []byte(inlineContent), 0o644)
}

func copyDirRecursive(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		srcPath := filepath.Join(src, e.Name())
		dstPath := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirRecursive(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dstPath, raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func writeScratchPersonaFiles(ws *PreparedWorkspace, opts WorkspacePrepOpts) error {
	if strings.TrimSpace(opts.RoleSoul) != "" {
		if err := os.WriteFile(filepath.Join(ws.WorkDir, "SOUL.md"), []byte(opts.RoleSoul), 0o644); err != nil {
			return fmt.Errorf("write workspace SOUL.md: %w", err)
		}
	}
	if ws.MemoryFile != "" {
		if err := os.WriteFile(filepath.Join(ws.WorkDir, "MEMORY.md"), []byte(opts.RoleMemory), 0o644); err != nil {
			return fmt.Errorf("write workspace MEMORY.md: %w", err)
		}
	}
	if ws.SharedContextFile != "" {
		if err := os.WriteFile(filepath.Join(ws.WorkDir, "SHARED_CONTEXT.md"), []byte(opts.SharedContextMD), 0o644); err != nil {
			return fmt.Errorf("write workspace SHARED_CONTEXT.md: %w", err)
		}
	}
	var sb strings.Builder
	label := strings.TrimSpace(opts.RoleLabel)
	if label == "" {
		label = opts.RoleID
	}
	fmt.Fprintf(&sb, "# Role Agent Workspace: %s (`%s`)\n\n", label, opts.RoleID)
	if ws.SharedContextFile != "" {
		sb.WriteString("- Read `SHARED_CONTEXT.md` (`.workmesh/SHARED_CONTEXT.md`) for curated DAG goals, agreed decisions, findings, and handoffs before inspecting `inputs/raw/`.\n")
	}
	if ws.SoulFile != "" {
		sb.WriteString("- Read `SOUL.md` (`.workmesh/SOUL.md`) for role identity and guardrails.\n")
	}
	if ws.MemoryFile != "" {
		sb.WriteString("- Read `MEMORY.md` (`.workmesh/MEMORY.md`) for persistent role knowledge; updates written to `.workmesh/MEMORY.md` sync back after completion.\n")
	}
	if len(ws.LoadedSkills) > 0 {
		sb.WriteString("- Loaded skills materialized in `.agents/skills/` and `.claude/skills/`:\n")
		for _, sk := range ws.LoadedSkills {
			fmt.Fprintf(&sb, "  - `.agents/skills/%s/SKILL.md`\n", sk)
		}
	}
	return os.WriteFile(filepath.Join(ws.WorkDir, "AGENTS.md"), []byte(sb.String()), 0o644)
}
