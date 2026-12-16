package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
)

const defaultGitHubAPIBase = "https://api.github.com"

// GitHubAdapter integrates with GitHub Issues and Pull Requests using the
// `gh` CLI when available against github.com, or GitHub REST API v3 directly
// with GITHUB_TOKEN and configurable BaseURL.
type GitHubAdapter struct {
	Token      string
	BaseURL    string
	GHBin      string
	PreferREST bool
	HTTPClient *http.Client
}

// NewGitHubAdapter constructs a GitHubAdapter with explicit token and API base URL.
func NewGitHubAdapter(token, baseURL string) *GitHubAdapter {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultGitHubAPIBase
	}
	ghBin := ""
	if base == defaultGitHubAPIBase {
		ghBin, _ = exec.LookPath("gh")
	}
	return &GitHubAdapter{
		Token:      strings.TrimSpace(token),
		BaseURL:    base,
		GHBin:      ghBin,
		PreferREST: base != defaultGitHubAPIBase,
		HTTPClient: &http.Client{Timeout: 25 * time.Second},
	}
}

// NewGitHubAdapterFromConfig constructs a GitHubAdapter using Workmesh Config.
func NewGitHubAdapterFromConfig(cfg *config.Config) *GitHubAdapter {
	tok := ""
	if cfg != nil {
		tok = cfg.GitHubToken
	}
	return NewGitHubAdapter(tok, defaultGitHubAPIBase)
}

func (a *GitHubAdapter) Name() string {
	return "github"
}

func (a *GitHubAdapter) useCLI() bool {
	return a.GHBin != "" && !a.PreferREST && (a.BaseURL == "" || a.BaseURL == defaultGitHubAPIBase)
}

var (
	ghURLRe   = regexp.MustCompile(`^https?://[^/]+/([^/]+)/([^/]+)/(issues|pull)/(\d+)`)
	ghSlashRe = regexp.MustCompile(`^(?:(pr|issue):)?([^/\s#]+)/([^/\s#]+)/(issues|pull)/(\d+)$`)
	ghHashRe  = regexp.MustCompile(`^(?:(pr|issue):)?([^/\s#]+)/([^/\s#]+)#(\d+)$`)
)

// ParseGitHubRef parses references such as:
//   - "owner/repo#42"
//   - "pr:owner/repo#42"
//   - "owner/repo/issues/42" or "owner/repo/pull/42"
//   - "https://github.com/owner/repo/issues/42"
//   - "https://github.com/owner/repo/pull/42"
func ParseGitHubRef(ref string) (owner, repo string, number int, isPR bool, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", 0, false, fmt.Errorf("empty GitHub reference")
	}
	if m := ghURLRe.FindStringSubmatch(ref); len(m) == 5 {
		num, _ := strconv.Atoi(m[4])
		return m[1], m[2], num, m[3] == "pull", nil
	}
	if m := ghSlashRe.FindStringSubmatch(ref); len(m) == 6 {
		num, _ := strconv.Atoi(m[5])
		return m[2], m[3], num, m[1] == "pr" || m[4] == "pull", nil
	}
	if m := ghHashRe.FindStringSubmatch(ref); len(m) == 5 {
		num, _ := strconv.Atoi(m[4])
		return m[2], m[3], num, m[1] == "pr", nil
	}
	return "", "", 0, false, fmt.Errorf("invalid GitHub reference %q (expected owner/repo#123 or GitHub URL)", ref)
}

func parseOwnerRepo(ownerRepo string) (string, string, error) {
	parts := strings.Split(strings.TrimSpace(ownerRepo), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid owner/repo %q", ownerRepo)
	}
	return parts[0], parts[1], nil
}

// CollectEvidence implements EvidenceAdapter by fetching a GitHub Issue or PR.
func (a *GitHubAdapter) CollectEvidence(ctx context.Context, req EvidenceCollectRequest) ([]domain.EvidenceItem, error) {
	ref := strings.TrimSpace(req.ExternalRefID)
	if ref == "" && req.Params != nil {
		if v, ok := req.Params["ref"].(string); ok {
			ref = strings.TrimSpace(v)
		}
	}
	if ref == "" {
		return nil, fmt.Errorf("github: externalRefId (e.g. owner/repo#15) is required")
	}
	items, err := a.FetchIssueOrPR(ctx, ref)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].RoomID = req.RoomID
	}
	return items, nil
}

type ghUser struct {
	Login string `json:"login"`
}

type ghLabel struct {
	Name string `json:"name"`
}

type ghIssueResp struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	User        ghUser    `json:"user"`
	Labels      []ghLabel `json:"labels"`
	CreatedAt   string    `json:"created_at"`
	UpdatedAt   string    `json:"updated_at"`
	PullRequest *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
}

type ghCommentResp struct {
	ID        int64  `json:"id"`
	User      ghUser `json:"user"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	Path      string `json:"path,omitempty"`
	Line      int    `json:"line,omitempty"`
}

type ghPullResp struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Body      string `json:"body"`
	HTMLURL   string `json:"html_url"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Head      struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type ghPullFileResp struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch"`
}

// FetchIssueOrPR retrieves a GitHub Issue or Pull Request (including comments
// and PR diff/files) and formats it as []domain.EvidenceItem using ev:gh_issue_<n>
// or ev:gh_pr_<n>.
func (a *GitHubAdapter) FetchIssueOrPR(ctx context.Context, ref string) ([]domain.EvidenceItem, error) {
	owner, repo, num, isPR, err := ParseGitHubRef(ref)
	if err != nil {
		return nil, err
	}
	if a.useCLI() {
		if items, err := a.fetchViaGHCLI(ctx, owner, repo, num, isPR); err == nil {
			return items, nil
		}
	}
	return a.fetchViaREST(ctx, owner, repo, num, isPR)
}

func (a *GitHubAdapter) fetchViaGHCLI(ctx context.Context, owner, repo string, num int, isPR bool) ([]domain.EvidenceItem, error) {
	repoSlug := owner + "/" + repo
	kind := "issue"
	if isPR {
		kind = "pr"
	}
	fields := "number,title,state,body,url,author,labels,comments,createdAt,updatedAt"
	if isPR {
		fields += ",headRefName,baseRefName,files,reviews"
	}
	out, err := a.runGH(ctx, kind, "view", strconv.Itoa(num), "--repo", repoSlug, "--json", fields)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		State       string `json:"state"`
		Body        string `json:"body"`
		URL         string `json:"url"`
		HeadRefName string `json:"headRefName"`
		BaseRefName string `json:"baseRefName"`
		Author      struct {
			Login string `json:"login"`
		} `json:"author"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Comments []struct {
			Author struct {
				Login string `json:"login"`
			} `json:"author"`
			Body      string `json:"body"`
			CreatedAt string `json:"createdAt"`
		} `json:"comments"`
		Files []struct {
			Path      string `json:"path"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return nil, fmt.Errorf("parse gh %s view JSON: %w", kind, err)
	}

	// Detect if an untagged ref was actually a PR URL
	if !isPR && strings.Contains(parsed.URL, "/pull/") {
		isPR = true
	}

	var labelNames []string
	for _, l := range parsed.Labels {
		labelNames = append(labelNames, l.Name)
	}

	var md strings.Builder
	kindLabel := "Issue"
	evKey := fmt.Sprintf("ev:gh_issue_%d", num)
	srcKind := "github_issue"
	if isPR {
		kindLabel = "Pull Request"
		evKey = fmt.Sprintf("ev:gh_pr_%d", num)
		srcKind = "github_pr"
	}

	md.WriteString(fmt.Sprintf("# GitHub %s %s#%d: %s\n\n", kindLabel, repoSlug, num, parsed.Title))
	md.WriteString(fmt.Sprintf("- **State:** %s\n- **Author:** @%s\n", parsed.State, parsed.Author.Login))
	if len(labelNames) > 0 {
		md.WriteString(fmt.Sprintf("- **Labels:** %s\n", strings.Join(labelNames, ", ")))
	}
	if isPR && parsed.HeadRefName != "" {
		md.WriteString(fmt.Sprintf("- **Branch:** `%s` -> `%s`\n", parsed.HeadRefName, parsed.BaseRefName))
	}
	md.WriteString(fmt.Sprintf("- **URL:** %s\n\n## Description\n\n%s\n", parsed.URL, strings.TrimSpace(parsed.Body)))

	if len(parsed.Comments) > 0 {
		md.WriteString("\n## Discussion Comments\n")
		for _, c := range parsed.Comments {
			md.WriteString(fmt.Sprintf("\n### @%s (%s)\n\n%s\n", c.Author.Login, c.CreatedAt, strings.TrimSpace(c.Body)))
		}
	}

	if len(parsed.Files) > 0 {
		md.WriteString("\n## Changed Files\n")
		for _, f := range parsed.Files {
			md.WriteString(fmt.Sprintf("- `%s` (+%d / -%d)\n", f.Path, f.Additions, f.Deletions))
		}
	}

	items := []domain.EvidenceItem{
		{
			EvKey:       evKey,
			SourceKind:  srcKind,
			Title:       fmt.Sprintf("%s#%d: %s", repoSlug, num, parsed.Title),
			SourceURL:   parsed.URL,
			ContentText: strings.TrimSpace(md.String()),
			Metadata: map[string]any{
				"owner":  owner,
				"repo":   repo,
				"number": num,
				"isPR":   isPR,
				"state":  parsed.State,
				"labels": labelNames,
				"author": parsed.Author.Login,
			},
			CreatedAt: domain.NowRFC3339(),
		},
	}

	if isPR {
		if diffOut, derr := a.runGH(ctx, "pr", "diff", strconv.Itoa(num), "--repo", repoSlug); derr == nil && strings.TrimSpace(diffOut) != "" {
			items = append(items, domain.EvidenceItem{
				EvKey:       fmt.Sprintf("ev:gh_pr_%d_diff", num),
				SourceKind:  "github_pr",
				Title:       fmt.Sprintf("%s#%d PR Diff", repoSlug, num),
				SourceURL:   parsed.URL + "/files",
				ContentText: strings.TrimSpace(diffOut),
				Metadata:    map[string]any{"owner": owner, "repo": repo, "number": num},
				CreatedAt:   domain.NowRFC3339(),
			})
		}
	}
	return items, nil
}

func (a *GitHubAdapter) fetchViaREST(ctx context.Context, owner, repo string, num int, isPR bool) ([]domain.EvidenceItem, error) {
	issuePath := fmt.Sprintf("/repos/%s/%s/issues/%d", url.PathEscape(owner), url.PathEscape(repo), num)
	var issue ghIssueResp
	if err := a.doJSON(ctx, http.MethodGet, issuePath, nil, &issue); err != nil {
		return nil, fmt.Errorf("fetch GitHub issue %s/%s#%d: %w", owner, repo, num, err)
	}
	if issue.PullRequest != nil {
		isPR = true
	}

	commentsPath := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", url.PathEscape(owner), url.PathEscape(repo), num)
	var comments []ghCommentResp
	_ = a.doJSON(ctx, http.MethodGet, commentsPath, nil, &comments)

	var prInfo ghPullResp
	var prFiles []ghPullFileResp
	var prReviewComments []ghCommentResp
	if isPR {
		prPath := fmt.Sprintf("/repos/%s/%s/pulls/%d", url.PathEscape(owner), url.PathEscape(repo), num)
		if err := a.doJSON(ctx, http.MethodGet, prPath, nil, &prInfo); err == nil {
			if issue.Title == "" {
				issue.Title = prInfo.Title
			}
			if issue.Body == "" {
				issue.Body = prInfo.Body
			}
			if issue.HTMLURL == "" {
				issue.HTMLURL = prInfo.HTMLURL
			}
		}
		_ = a.doJSON(ctx, http.MethodGet, prPath+"/files", nil, &prFiles)
		_ = a.doJSON(ctx, http.MethodGet, prPath+"/comments", nil, &prReviewComments)
	}

	var labelNames []string
	for _, l := range issue.Labels {
		labelNames = append(labelNames, l.Name)
	}

	repoSlug := owner + "/" + repo
	kindLabel := "Issue"
	evKey := fmt.Sprintf("ev:gh_issue_%d", num)
	srcKind := "github_issue"
	if isPR {
		kindLabel = "Pull Request"
		evKey = fmt.Sprintf("ev:gh_pr_%d", num)
		srcKind = "github_pr"
	}

	var md strings.Builder
	md.WriteString(fmt.Sprintf("# GitHub %s %s#%d: %s\n\n", kindLabel, repoSlug, num, issue.Title))
	md.WriteString(fmt.Sprintf("- **State:** %s\n- **Author:** @%s\n", issue.State, issue.User.Login))
	if len(labelNames) > 0 {
		md.WriteString(fmt.Sprintf("- **Labels:** %s\n", strings.Join(labelNames, ", ")))
	}
	if isPR && prInfo.Head.Ref != "" {
		md.WriteString(fmt.Sprintf("- **Branch:** `%s` -> `%s` (+%d / -%d)\n",
			prInfo.Head.Ref, prInfo.Base.Ref, prInfo.Additions, prInfo.Deletions))
	}
	md.WriteString(fmt.Sprintf("- **URL:** %s\n\n## Description\n\n%s\n", issue.HTMLURL, strings.TrimSpace(issue.Body)))

	if len(comments) > 0 {
		md.WriteString("\n## Comments\n")
		for _, c := range comments {
			md.WriteString(fmt.Sprintf("\n### @%s (%s)\n\n%s\n", c.User.Login, c.CreatedAt, strings.TrimSpace(c.Body)))
		}
	}
	if len(prReviewComments) > 0 {
		md.WriteString("\n## PR Review Comments\n")
		for _, c := range prReviewComments {
			md.WriteString(fmt.Sprintf("\n### @%s on `%s:%d` (%s)\n\n%s\n",
				c.User.Login, c.Path, c.Line, c.CreatedAt, strings.TrimSpace(c.Body)))
		}
	}
	if len(prFiles) > 0 {
		md.WriteString("\n## Changed Files\n")
		for _, f := range prFiles {
			md.WriteString(fmt.Sprintf("- `%s` [%s] (+%d / -%d)\n", f.Filename, f.Status, f.Additions, f.Deletions))
		}
	}

	now := domain.NowRFC3339()
	items := []domain.EvidenceItem{
		{
			EvKey:       evKey,
			SourceKind:  srcKind,
			Title:       fmt.Sprintf("%s#%d: %s", repoSlug, num, issue.Title),
			SourceURL:   issue.HTMLURL,
			ContentText: strings.TrimSpace(md.String()),
			Metadata: map[string]any{
				"owner":  owner,
				"repo":   repo,
				"number": num,
				"isPR":   isPR,
				"state":  issue.State,
				"labels": labelNames,
				"author": issue.User.Login,
			},
			CreatedAt: now,
		},
	}

	if isPR && len(prFiles) > 0 {
		var patchBuf strings.Builder
		for _, f := range prFiles {
			if strings.TrimSpace(f.Patch) == "" {
				continue
			}
			patchBuf.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n%s\n\n", f.Filename, f.Filename, f.Patch))
		}
		if patchBuf.Len() > 0 {
			items = append(items, domain.EvidenceItem{
				EvKey:       fmt.Sprintf("ev:gh_pr_%d_diff", num),
				SourceKind:  "github_pr",
				Title:       fmt.Sprintf("%s#%d PR Diff", repoSlug, num),
				SourceURL:   issue.HTMLURL + "/files",
				ContentText: strings.TrimSpace(patchBuf.String()),
				Metadata:    map[string]any{"owner": owner, "repo": repo, "number": num},
				CreatedAt:   now,
			})
		}
	}

	return items, nil
}

// EnsureLabel ensures a label exists on the target repository.
func (a *GitHubAdapter) EnsureLabel(ctx context.Context, ownerRepo, name, color, description string) error {
	owner, repo, err := parseOwnerRepo(ownerRepo)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("label name is required")
	}
	color = strings.TrimPrefix(strings.TrimSpace(color), "#")
	if color == "" {
		color = "0e8a16"
	}

	if a.useCLI() {
		args := []string{"label", "create", name, "--repo", owner + "/" + repo, "--color", color, "--force"}
		if description != "" {
			args = append(args, "--description", description)
		}
		if _, err := a.runGH(ctx, args...); err == nil {
			return nil
		}
	}

	getPath := fmt.Sprintf("/repos/%s/%s/labels/%s", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(name))
	var existing map[string]any
	if err := a.doJSON(ctx, http.MethodGet, getPath, nil, &existing); err == nil {
		return nil
	}

	createPath := fmt.Sprintf("/repos/%s/%s/labels", url.PathEscape(owner), url.PathEscape(repo))
	payload := map[string]string{
		"name":        name,
		"color":       color,
		"description": description,
	}
	var created map[string]any
	if err := a.doJSON(ctx, http.MethodPost, createPath, payload, &created); err != nil {
		if strings.Contains(err.Error(), "already_exists") || strings.Contains(err.Error(), "422") {
			return nil
		}
		return err
	}
	return nil
}

// CreateIssue creates a new GitHub Issue and returns its issue number and URL.
func (a *GitHubAdapter) CreateIssue(ctx context.Context, ownerRepo, title, body string, labels []string) (int, string, error) {
	owner, repo, err := parseOwnerRepo(ownerRepo)
	if err != nil {
		return 0, "", err
	}
	if strings.TrimSpace(title) == "" {
		return 0, "", fmt.Errorf("issue title is required")
	}

	if a.useCLI() {
		args := []string{"issue", "create", "--repo", owner + "/" + repo, "--title", title, "--body", body}
		for _, l := range labels {
			if strings.TrimSpace(l) != "" {
				args = append(args, "--label", l)
			}
		}
		if out, err := a.runGH(ctx, args...); err == nil {
			htmlURL := strings.TrimSpace(out)
			if _, _, num, _, perr := ParseGitHubRef(htmlURL); perr == nil {
				return num, htmlURL, nil
			}
		}
	}

	path := fmt.Sprintf("/repos/%s/%s/issues", url.PathEscape(owner), url.PathEscape(repo))
	payload := map[string]any{
		"title": title,
		"body":  body,
	}
	if len(labels) > 0 {
		payload["labels"] = labels
	}
	var resp struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := a.doJSON(ctx, http.MethodPost, path, payload, &resp); err != nil {
		return 0, "", err
	}
	return resp.Number, resp.HTMLURL, nil
}

// PostSummaryAndMaybeClose posts a summary comment to the referenced GitHub
// Issue/PR and optionally closes it. Strictly gated by st.HasApproveSync.
func (a *GitHubAdapter) PostSummaryAndMaybeClose(ctx context.Context, st *store.Store, roomID, ref, summaryMD string, closeIssue bool) (map[string]any, error) {
	if err := VerifyApproval(ctx, st, roomID); err != nil {
		return nil, err
	}
	owner, repo, num, isPR, err := ParseGitHubRef(ref)
	if err != nil {
		return nil, err
	}
	repoSlug := owner + "/" + repo

	var commentURL string
	if a.useCLI() {
		kind := "issue"
		if isPR {
			kind = "pr"
		}
		cliOK := true
		if strings.TrimSpace(summaryMD) != "" {
			out, err := a.runGH(ctx, kind, "comment", strconv.Itoa(num), "--repo", repoSlug, "--body", summaryMD)
			if err != nil {
				cliOK = false
			} else {
				commentURL = strings.TrimSpace(out)
			}
		}
		if cliOK && closeIssue {
			if _, cerr := a.runGH(ctx, kind, "close", strconv.Itoa(num), "--repo", repoSlug); cerr != nil {
				cliOK = false
			}
		}
		if cliOK {
			return map[string]any{
				"repo":       repoSlug,
				"number":     num,
				"isPR":       isPR,
				"commented":  strings.TrimSpace(summaryMD) != "",
				"commentUrl": commentURL,
				"closed":     closeIssue,
				"via":        "gh_cli",
			}, nil
		}
	}

	if strings.TrimSpace(summaryMD) != "" {
		cPath := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", url.PathEscape(owner), url.PathEscape(repo), num)
		var cResp struct {
			ID      int64  `json:"id"`
			HTMLURL string `json:"html_url"`
		}
		if err := a.doJSON(ctx, http.MethodPost, cPath, map[string]string{"body": summaryMD}, &cResp); err != nil {
			return nil, fmt.Errorf("post GitHub comment on %s#%d: %w", repoSlug, num, err)
		}
		commentURL = cResp.HTMLURL
	}

	if closeIssue {
		pPath := fmt.Sprintf("/repos/%s/%s/issues/%d", url.PathEscape(owner), url.PathEscape(repo), num)
		var pResp map[string]any
		if err := a.doJSON(ctx, http.MethodPatch, pPath, map[string]string{"state": "closed"}, &pResp); err != nil {
			return nil, fmt.Errorf("close GitHub %s#%d: %w", repoSlug, num, err)
		}
	}

	return map[string]any{
		"repo":       repoSlug,
		"number":     num,
		"isPR":       isPR,
		"commented":  strings.TrimSpace(summaryMD) != "",
		"commentUrl": commentURL,
		"closed":     closeIssue,
		"via":        "rest_api",
	}, nil
}

// ExecuteAction implements ActionAdapter for github_comment / github_close actions.
func (a *GitHubAdapter) ExecuteAction(ctx context.Context, st *store.Store, req ActionRequest) (ActionResult, error) {
	ref := req.Room.ExternalRefID
	if req.Params != nil {
		if r, ok := req.Params["ref"].(string); ok && strings.TrimSpace(r) != "" {
			ref = r
		}
	}
	closeIssue := req.ActionKind == "github_close"
	if req.Params != nil {
		if c, ok := req.Params["close"].(bool); ok {
			closeIssue = c
		}
	}
	details, err := a.PostSummaryAndMaybeClose(ctx, st, req.Room.ID, ref, req.SummaryMD, closeIssue)
	if err != nil {
		return ActionResult{
			Adapter:    a.Name(),
			ActionKind: req.ActionKind,
			Success:    false,
			Summary:    err.Error(),
		}, err
	}
	extURL, _ := details["commentUrl"].(string)
	return ActionResult{
		Adapter:     a.Name(),
		ActionKind:  req.ActionKind,
		Success:     true,
		Summary:     fmt.Sprintf("Synced summary to GitHub %s", ref),
		ExternalURL: extURL,
		Details:     details,
	}, nil
}

func (a *GitHubAdapter) runGH(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, a.GHBin, args...)
	if a.Token != "" {
		cmd.Env = append(cmd.Environ(), "GH_TOKEN="+a.Token, "GITHUB_TOKEN="+a.Token)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("gh %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (a *GitHubAdapter) doJSON(ctx context.Context, method, path string, reqBody any, out any) error {
	base := strings.TrimRight(a.BaseURL, "/")
	if base == "" {
		base = defaultGitHubAPIBase
	}
	fullURL := base + path

	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "workmesh/1.0")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.Token)
	}

	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub API %s %s failed (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode GitHub response %s: %w", path, err)
		}
	}
	return nil
}
