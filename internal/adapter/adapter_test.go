package adapter

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"workmesh/internal/domain"
	"workmesh/internal/export"
	"workmesh/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedTestRoom(t *testing.T, st *store.Store, rm *domain.Room) {
	t.Helper()
	if err := st.CreateRoom(context.Background(), rm); err != nil {
		t.Fatalf("create room: %v", err)
	}
}

func grantApproval(t *testing.T, st *store.Store, roomID string) {
	t.Helper()
	if err := st.AddHitlDecision(context.Background(), &domain.HitlDecision{
		RoomID:       roomID,
		DecisionKind: "APPROVE_SYNC",
		Note:         "approved in test",
	}); err != nil {
		t.Fatalf("add APPROVE_SYNC: %v", err)
	}
}

func TestDocNormalizer_FormatsAndTOC(t *testing.T) {
	ctx := context.Background()
	norm := NewDocNormalizer()
	norm.DisableExternalTools = true
	norm.LongDocThreshold = 200

	t.Run("MarkdownMultiSectionTOC", func(t *testing.T) {
		md := "# Architecture\n\nIntro\n\n## Storage\n\nSQLite WAL\n\n## Runtime\n\nDAG Engine"
		doc, err := norm.NormalizeBytes(ctx, "arch.md", []byte(md))
		if err != nil {
			t.Fatalf("normalize md: %v", err)
		}
		if !strings.HasPrefix(doc.ContentMD, "## Table of Contents") {
			t.Fatalf("expected TOC prefix, got:\n%s", doc.ContentMD)
		}
		if len(doc.Sections) != 3 {
			t.Fatalf("expected 3 sections, got %d", len(doc.Sections))
		}
	})

	t.Run("JSONFormatting", func(t *testing.T) {
		doc, err := norm.NormalizeBytes(ctx, "config.json", []byte(`{"hp":100,"crit":0.25}`))
		if err != nil {
			t.Fatalf("normalize json: %v", err)
		}
		if !strings.Contains(doc.ContentMD, "```json") || !strings.Contains(doc.ContentMD, `"hp": 100`) {
			t.Fatalf("unexpected json output: %s", doc.ContentMD)
		}
	})

	t.Run("PureGoDOCX", func(t *testing.T) {
		docxBytes, err := export.ExportDOCX("Game Canon", "## Stats\n\nBase **HP** is `100`.\n\n| Stat | Value |\n| --- | --- |\n| HP | 100 |\n| ATK | 25 |\n\n## Rules\n\n- Deterministic RNG\n- No hardcoding")
		if err != nil {
			t.Fatalf("build docx: %v", err)
		}
		doc, err := norm.NormalizeBytes(ctx, "canon.docx", docxBytes)
		if err != nil {
			t.Fatalf("normalize docx: %v", err)
		}
		if doc.Method != "pure_go_docx" {
			t.Fatalf("expected pure_go_docx, got %s", doc.Method)
		}
		for _, want := range []string{"## Table of Contents", "# Game Canon", "## Stats", "**HP**", "`100`", "| HP | 100 |", "- Deterministic RNG"} {
			if !strings.Contains(doc.ContentMD, want) {
				t.Fatalf("expected %q in normalized docx:\n%s", want, doc.ContentMD)
			}
		}
	})

	t.Run("PureGoPDFCompressedAndPlain", func(t *testing.T) {
		// Build minimal PDF with zlib FlateDecode stream
		var compressed bytes.Buffer
		zw := zlib.NewWriter(&compressed)
		_, _ = zw.Write([]byte("BT\n/F1 12 Tf\n72 720 Td\n(Chapter 1 Canon Formulas) Tj\nT*\n(Damage = ATK * 1.5) Tj\nET\n"))
		_ = zw.Close()

		var pdf bytes.Buffer
		pdf.WriteString("%PDF-1.4\n1 0 obj << /Length ")
		pdf.WriteString(fmt.Sprintf("%d", compressed.Len()))
		pdf.WriteString(" /Filter /FlateDecode >>\nstream\n")
		pdf.Write(compressed.Bytes())
		pdf.WriteString("\nendstream\nendobj\n%%EOF\n")

		doc, err := norm.NormalizeBytes(ctx, "canon.pdf", pdf.Bytes())
		if err != nil {
			t.Fatalf("normalize pdf: %v", err)
		}
		if doc.Method != "pure_go_pdf" {
			t.Fatalf("expected pure_go_pdf, got %s", doc.Method)
		}
		if !strings.Contains(doc.ContentMD, "Chapter 1 Canon Formulas") || !strings.Contains(doc.ContentMD, "Damage = ATK * 1.5") {
			t.Fatalf("unexpected pdf extracted text:\n%s", doc.ContentMD)
		}
	})

	t.Run("LegacyDocViaMockLibreOffice", func(t *testing.T) {
		tmpBin := t.TempDir()
		mockLO := filepath.Join(tmpBin, "libreoffice")
		script := `#!/bin/sh
outdir=""
infile=""
while [ $# -gt 0 ]; do
  case "$1" in
    --outdir)
      outdir="$2"
      shift 2
      ;;
    -*)
      shift 1
      ;;
    *)
      infile="$1"
      shift 1
      ;;
  esac
done
base=$(basename "$infile" .doc)
cat > "$outdir/$base.txt" <<'EOF'
1. Overview

Legacy doc section one content.

2. Combat Rules

Legacy doc section two content.
EOF
`
		if err := os.WriteFile(mockLO, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		loNorm := NewDocNormalizer()
		loNorm.LibreOfficeBin = mockLO
		loNorm.DisableExternalTools = false

		doc, err := loNorm.NormalizeBytes(ctx, "TDAH_Version1.01.doc", []byte{0xD0, 0xCF, 0x11, 0xE0, 0x00, 0x01})
		if err != nil {
			t.Fatalf("normalize .doc via mock libreoffice: %v", err)
		}
		if doc.Method != "libreoffice" {
			t.Fatalf("expected libreoffice method, got %s", doc.Method)
		}
		if !strings.Contains(doc.ContentMD, "## Table of Contents") || !strings.Contains(doc.ContentMD, "Legacy doc section two content") {
			t.Fatalf("unexpected .doc output:\n%s", doc.ContentMD)
		}
	})
}

func initGitTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@workmesh.local")
	run("config", "user.name", "Workmesh Test")

	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# Repo Agents\nUse TDD."), 0o644); err != nil {
		t.Fatal(err)
	}
	specDir := filepath.Join(repo, "openspec", "specs", "combat")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, "spec.md"), []byte("# Combat Spec\nCrit rate = 15%"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(repo, "docs", "source")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	docxBytes, err := export.ExportDOCX("TDAH Canon", "## Progression\n\nXP curve = level * 100.\n\n## Balance\n\nWin rate 40%-60%.")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "TDAH_Canon.docx"), docxBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Demo Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	run("add", ".")
	run("commit", "-m", "initial commit")
	return repo
}

func TestLocalRepoAdapter_ScanDiffAndMergeApproved(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	repo := initGitTestRepo(t)
	wtParent := t.TempDir()
	wtPath := filepath.Join(wtParent, "wt-feat-1")

	adapter := NewLocalRepoAdapter(nil)

	// 1. Scan repository into evidence items
	items, err := adapter.CollectEvidence(ctx, EvidenceCollectRequest{
		RoomID:   "rm_test_repo",
		RepoPath: repo,
	})
	if err != nil {
		t.Fatalf("scan repo: %v", err)
	}
	evKeys := map[string]domain.EvidenceItem{}
	for _, it := range items {
		evKeys[it.EvKey] = it
	}
	for _, required := range []string{"ev:git_status", "ev:git_log", "ev:agents_md", "ev:openspec_specs", "ev:doc_tdah_canon", "ev:repo_canon"} {
		if _, ok := evKeys[required]; !ok {
			t.Fatalf("missing expected evidence key %q; got keys: %v", required, evKeys)
		}
	}
	if !strings.Contains(evKeys["ev:repo_canon"].ContentText, "XP curve = level * 100") {
		t.Fatalf("expected normalized docx content in ev:repo_canon, got:\n%s", evKeys["ev:repo_canon"].ContentText)
	}

	// 2. Create real git worktree, commit change, add uncommitted change, check DiffWorktree
	isolated, err := adapter.SetupWorktree(ctx, repo, wtPath, "main", "feat/iss-1-combat", false)
	if err != nil {
		t.Fatalf("setup worktree: %v", err)
	}
	if isolated {
		t.Fatalf("expected standard git worktree (isolated=false)")
	}
	if err := os.WriteFile(filepath.Join(wtPath, "combat.txt"), []byte("crit=0.15\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-C", wtPath, "config", "user.email", "wt@workmesh.local"},
		{"-C", wtPath, "config", "user.name", "WT"},
		{"-C", wtPath, "add", "combat.txt"},
		{"-C", wtPath, "commit", "-m", "add combat.txt"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(wtPath, "README.md"), []byte("# Demo Repo\nUpdated\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	diff, err := adapter.DiffWorktree(ctx, repo, wtPath, "main", "feat/iss-1-combat", false)
	if err != nil {
		t.Fatalf("diff worktree: %v", err)
	}
	if !strings.Contains(diff, "combat.txt") || !strings.Contains(diff, "+crit=0.15") || !strings.Contains(diff, "+Updated") {
		t.Fatalf("expected committed and uncommitted diff, got:\n%s", diff)
	}

	// Discard uncommitted README edit in worktree before merge
	_ = exec.Command("git", "-C", wtPath, "checkout", "--", "README.md").Run()

	// 3. MergeApproved gated by HITL
	rm := &domain.Room{
		PlaybookID:      "spec-driven-code-factory",
		Title:           "Issue 1 Combat",
		Status:          domain.RoomWaitingHITL,
		WorkspaceMode:   domain.WorkspaceGitWorktree,
		RepoPath:        repo,
		BaseBranch:      "main",
		BranchName:      "feat/iss-1-combat",
		WorktreePath:    wtPath,
		IsolatedGitMeta: false,
	}
	seedTestRoom(t, st, rm)

	if _, err := adapter.MergeApproved(ctx, st, *rm, true); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired before APPROVE_SYNC, got %v", err)
	}

	grantApproval(t, st, rm.ID)
	res, err := adapter.MergeApproved(ctx, st, *rm, true)
	if err != nil {
		t.Fatalf("merge approved failed: %v", err)
	}
	if merged, _ := res["merged"].(bool); !merged {
		t.Fatalf("expected merged=true, got %#v", res)
	}
	if _, err := os.Stat(filepath.Join(repo, "combat.txt")); err != nil {
		t.Fatalf("expected combat.txt on main after --no-ff merge: %v", err)
	}
}

func TestLocalRepoAdapter_IsolatedGitMetaFallback(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	repo := initGitTestRepo(t)
	wtPath := filepath.Join(t.TempDir(), "isolated-wt")

	adapter := NewLocalRepoAdapter(nil)
	isolated, err := adapter.SetupWorktree(ctx, repo, wtPath, "main", "feat/iso-2", true)
	if err != nil {
		t.Fatalf("setup isolated worktree: %v", err)
	}
	if !isolated {
		t.Fatalf("expected isolated=true")
	}

	if err := os.WriteFile(filepath.Join(wtPath, "isolated_feature.txt"), []byte("isolated ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-C", wtPath, "config", "user.email", "iso@workmesh.local"},
		{"-C", wtPath, "config", "user.name", "ISO"},
		{"-C", wtPath, "add", "isolated_feature.txt"},
		{"-C", wtPath, "commit", "-m", "isolated commit"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	diff, err := adapter.DiffWorktree(ctx, repo, wtPath, "main", "feat/iso-2", true)
	if err != nil {
		t.Fatalf("diff isolated worktree: %v", err)
	}
	if !strings.Contains(diff, "isolated_feature.txt") || !strings.Contains(diff, "+isolated ok") {
		t.Fatalf("expected isolated diff content, got:\n%s", diff)
	}

	rm := &domain.Room{
		PlaybookID:      "spec-driven-code-factory",
		Title:           "Isolated Merge",
		Status:          domain.RoomWaitingHITL,
		WorkspaceMode:   domain.WorkspaceGitWorktree,
		RepoPath:        repo,
		BaseBranch:      "main",
		BranchName:      "feat/iso-2",
		WorktreePath:    wtPath,
		IsolatedGitMeta: true,
	}
	seedTestRoom(t, st, rm)
	grantApproval(t, st, rm.ID)

	res, err := adapter.MergeApproved(ctx, st, *rm, true)
	if err != nil {
		t.Fatalf("merge isolated approved: %v", err)
	}
	if res["isolated"] != true || res["merged"] != true {
		t.Fatalf("unexpected isolated merge result: %#v", res)
	}
	if _, err := os.Stat(filepath.Join(repo, "isolated_feature.txt")); err != nil {
		t.Fatalf("expected isolated_feature.txt on main after merge: %v", err)
	}
}

func TestGitHubAdapter_RESTAndHITLGate(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	var commentPosted bool
	var issueClosed bool
	var createdIssue bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gh_test_token" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/15":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":   15,
				"title":    "Fix login race condition",
				"state":    "open",
				"body":     "Session refresh races under concurrent requests.",
				"html_url": "https://github.com/acme/app/issues/15",
				"user":     map[string]any{"login": "alice"},
				"labels":   []map[string]any{{"name": "bug"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/15/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 1, "user": map[string]any{"login": "bob"}, "body": "Reproduced on Go 1.26", "created_at": "2026-12-16T00:00:00Z"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/16":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":       16,
				"title":        "PR: Add mutex to session cache",
				"state":        "open",
				"body":         "Fixes #15",
				"html_url":     "https://github.com/acme/app/pull/16",
				"user":         map[string]any{"login": "bob"},
				"pull_request": map[string]any{"url": "https://api.github.com/repos/acme/app/pulls/16"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/16/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/16":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 16, "title": "PR: Add mutex to session cache", "state": "open",
				"additions": 10, "deletions": 2,
				"head": map[string]any{"ref": "fix/session"},
				"base": map[string]any{"ref": "main"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/16/files":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"filename": "session.go", "status": "modified", "additions": 10, "deletions": 2, "patch": "@@ -1,2 +1,10 @@\n+mu.Lock()"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/16/comments":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/labels/workmesh":
			http.Error(w, "not found", http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/labels":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"name":"workmesh"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues":
			createdIssue = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 99, "html_url": "https://github.com/acme/app/issues/99"})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues/15/comments":
			commentPosted = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 500, "html_url": "https://github.com/acme/app/issues/15#issuecomment-500"})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/app/issues/15":
			issueClosed = true
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 15, "state": "closed"})
		default:
			http.Error(w, "unexpected route "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gh := NewGitHubAdapter("gh_test_token", srv.URL)

	issueItems, err := gh.FetchIssueOrPR(ctx, "acme/app#15")
	if err != nil {
		t.Fatalf("fetch issue: %v", err)
	}
	if len(issueItems) != 1 || issueItems[0].EvKey != "ev:gh_issue_15" {
		t.Fatalf("expected ev:gh_issue_15, got %#v", issueItems)
	}
	if !strings.Contains(issueItems[0].ContentText, "Reproduced on Go 1.26") {
		t.Fatalf("expected comment text in evidence")
	}

	prItems, err := gh.FetchIssueOrPR(ctx, "https://github.com/acme/app/pull/16")
	if err != nil {
		t.Fatalf("fetch PR: %v", err)
	}
	if len(prItems) < 2 || prItems[0].EvKey != "ev:gh_pr_16" || prItems[1].EvKey != "ev:gh_pr_16_diff" {
		t.Fatalf("expected ev:gh_pr_16 and diff, got %#v", prItems)
	}

	if err := gh.EnsureLabel(ctx, "acme/app", "workmesh", "0e8a16", "Workmesh room"); err != nil {
		t.Fatalf("ensure label: %v", err)
	}
	num, url, err := gh.CreateIssue(ctx, "acme/app", "Batch task", "Body", []string{"workmesh"})
	if err != nil || !createdIssue || num != 99 || url == "" {
		t.Fatalf("create issue unexpected: num=%d url=%s err=%v", num, url, err)
	}

	rm := &domain.Room{PlaybookID: "spec-driven-code-factory", Title: "GH #15", ExternalRefType: "github_issue", ExternalRefID: "acme/app#15"}
	seedTestRoom(t, st, rm)

	if _, err := gh.PostSummaryAndMaybeClose(ctx, st, rm.ID, "acme/app#15", "Verified fix", true); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired without approval, got %v", err)
	}
	if commentPosted || issueClosed {
		t.Fatalf("must not mutate GitHub without APPROVE_SYNC")
	}

	grantApproval(t, st, rm.ID)
	res, err := gh.PostSummaryAndMaybeClose(ctx, st, rm.ID, "acme/app#15", "Verified fix", true)
	if err != nil {
		t.Fatalf("post summary and close: %v", err)
	}
	if !commentPosted || !issueClosed || res["closed"] != true {
		t.Fatalf("expected commentPosted & issueClosed, got %#v", res)
	}
}

func TestNccCrmAdapter_MockLiveAndHITLGate(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// 1. Mock mode fixtures (#42 and #43)
	mockCRM := NewNccCrmAdapter("", "", true)
	deals, err := mockCRM.ListDeals(ctx)
	if err != nil || len(deals) != 2 {
		t.Fatalf("expected 2 mock deals, got %d (err=%v)", len(deals), err)
	}

	ev42, err := mockCRM.CollectEvidence(ctx, EvidenceCollectRequest{RoomID: "rm_42", ExternalRefID: "42"})
	if err != nil {
		t.Fatalf("collect mock deal 42: %v", err)
	}
	keys42 := map[string]bool{}
	for _, e := range ev42 {
		keys42[e.EvKey] = true
	}
	for _, want := range []string{"ev:crm_deal", "ev:crm_quotes", "ev:crm_rate_cards", "ev:crm_comments", "ev:mezon_thread"} {
		if !keys42[want] {
			t.Fatalf("deal #42 missing %q", want)
		}
	}

	ev43, err := mockCRM.CollectEvidence(ctx, EvidenceCollectRequest{RoomID: "rm_43", ExternalRefID: "43"})
	if err != nil {
		t.Fatalf("collect mock deal 43: %v", err)
	}
	keys43 := map[string]bool{}
	for _, e := range ev43 {
		keys43[e.EvKey] = true
	}
	for _, want := range []string{"ev:crm_deal", "ev:crm_resource_requests", "ev:crm_employees", "ev:crm_skills"} {
		if !keys43[want] {
			t.Fatalf("deal #43 missing %q", want)
		}
	}

	// 2. Live HTTP mode + HITL write-back gate
	var postedComment bool
	var uploadedAttachment bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jwt_crm_secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/deals/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "42", "title": "Live Deal 42", "dealType": "project", "budgetUsd": 50000}})
		case r.Method == http.MethodGet && r.URL.Path == "/deals/42/quotes":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "q1", "dealId": "42", "totalAmount": 48000}})
		case r.Method == http.MethodGet && r.URL.Path == "/deal-resource-requests":
			_ = json.NewEncoder(w).Encode([]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/rate-cards":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "rc1", "role": "SA", "dailyRateUsd": 450}})
		case r.Method == http.MethodGet && r.URL.Path == "/employees":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "e1", "fullName": "Alice"}})
		case r.Method == http.MethodPost && r.URL.Path == "/skills/batch":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"employeeId": "e1", "name": "Python", "years": 5}})
		case r.Method == http.MethodGet && r.URL.Path == "/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "c1", "body": "Initial note"}})
		case r.Method == http.MethodGet && r.URL.Path == "/mezon/targets":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"channelId": "ch_1", "channelName": "#deal-42"}})
		case r.Method == http.MethodPost && r.URL.Path == "/comments":
			postedComment = true
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "cmt_new"})
		case r.Method == http.MethodPost && r.URL.Path == "/attachments/deal/42":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, "missing file", http.StatusBadRequest)
				return
			}
			b, _ := io.ReadAll(f)
			_ = f.Close()
			if len(b) > 0 {
				uploadedAttachment = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "att_new"})
		default:
			http.Error(w, "not found: "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	liveCRM := NewNccCrmAdapter(srv.URL, "jwt_crm_secret", false)
	bundle, err := liveCRM.GetDealBundle(ctx, "42")
	if err != nil {
		t.Fatalf("live get deal bundle: %v", err)
	}
	if bundle.Deal.Title != "Live Deal 42" || len(bundle.Quotes) != 1 || len(bundle.Skills) != 1 {
		t.Fatalf("unexpected live bundle: %#v", bundle)
	}

	rm := &domain.Room{PlaybookID: "project-deal-proposal", Title: "Deal 42", ExternalRefType: "ncc_crm_deal", ExternalRefID: "42"}
	seedTestRoom(t, st, rm)

	if _, err := liveCRM.WriteBack(ctx, st, rm.ID, "42", "Proposal v2", "proposal.pdf", []byte("%PDF-1.4\n")); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired without approval, got %v", err)
	}
	if postedComment || uploadedAttachment {
		t.Fatalf("CRM write-back fired before APPROVE_SYNC")
	}

	grantApproval(t, st, rm.ID)
	res, err := liveCRM.WriteBack(ctx, st, rm.ID, "42", "Proposal v2 approved", "proposal.pdf", []byte("%PDF-1.4\n"))
	if err != nil {
		t.Fatalf("approved write-back failed: %v", err)
	}
	if !postedComment || !uploadedAttachment || res["commentPosted"] != true || res["attachmentUploaded"] != true {
		t.Fatalf("expected live comment + attachment upload, got %#v", res)
	}
}

func TestCvPoolAdapter_ScanDirAndMockFallback(t *testing.T) {
	ctx := context.Background()

	// 1. Mock fallback when CVDir == "" and MockMode == true
	mockPool := NewCvPoolAdapter("", true, nil)
	mockCVs, err := mockPool.ScanCVs(ctx, "rm_cv", "")
	if err != nil {
		t.Fatalf("mock cv scan: %v", err)
	}
	if len(mockCVs) < 3 {
		t.Fatalf("expected >=3 built-in mock CVs, got %d", len(mockCVs))
	}

	// 2. Real directory scanning (.md + .docx)
	cvDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cvDir, "alice_dev.md"), []byte("# Alice Dev\n\n5 years Python & FastAPI."), 0o644); err != nil {
		t.Fatal(err)
	}
	docxCV, err := export.ExportDOCX("Bob AI", "## Experience\n\n4 years LangGraph & pgvector.")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cvDir, "bob_ai.docx"), docxCV, 0o644); err != nil {
		t.Fatal(err)
	}

	dirPool := NewCvPoolAdapter(cvDir, false, nil)
	dirItems, err := dirPool.ScanCVs(ctx, "rm_cv", "")
	if err != nil {
		t.Fatalf("dir cv scan: %v", err)
	}
	if len(dirItems) != 2 {
		t.Fatalf("expected 2 CVs in dir, got %d", len(dirItems))
	}
	filtered, err := dirPool.ScanCVs(ctx, "rm_cv", "LangGraph")
	if err != nil || len(filtered) != 1 || filtered[0].EvKey != "ev:cv_bob_ai" {
		t.Fatalf("expected filtered bob_ai CV, got %#v (err=%v)", filtered, err)
	}
}

func TestMeworkAdapter_HMACAndHITLWebhook(t *testing.T) {
	secret := "super-secret-hmac-key"
	payload := []byte(`{"room_id":"rm_1","status":"WAITING_HITL"}`)
	sig := SignHMAC(secret, payload)
	if !strings.HasPrefix(sig, "sha256=") {
		t.Fatalf("expected sha256= prefix, got %q", sig)
	}
	if !VerifyHMAC(secret, payload, sig) {
		t.Fatalf("expected valid HMAC verification")
	}
	if VerifyHMAC(secret, []byte(`tampered`), sig) {
		t.Fatalf("expected tampered payload to fail HMAC verification")
	}
	if VerifyHMAC("wrong-secret", payload, sig) {
		t.Fatalf("expected wrong secret to fail HMAC verification")
	}

	var gotReq MeworkWebhookRequest
	var sigVerified bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/webhook" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		sigVerified = VerifyHMAC(secret, raw, r.Header.Get("X-Workmesh-Signature"))
		_ = json.Unmarshal(raw, &gotReq)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	mw := NewMeworkAdapter(srv.URL, secret)
	err := mw.SendHITLWebhook(context.Background(), domain.Room{
		ID:             "rm_42",
		Title:          "Deal #42 AI Knowledge Portal",
		PlaybookID:     "project-deal-proposal",
		Status:         domain.RoomWaitingHITL,
		MezonChannelID: "mz_ch_42",
	}, "http://100.76.162.19:3090/rooms/rm_42", 2, "2 findings waiting HITL")
	if err != nil {
		t.Fatalf("send HITL webhook: %v", err)
	}
	if !sigVerified {
		t.Fatalf("X-Workmesh-Signature verification failed on receiver")
	}
	if gotReq.Source != "workmesh" || gotReq.Pipeline != "workmesh_hitl" || gotReq.PendingFindings != 2 {
		t.Fatalf("unexpected webhook body: %#v", gotReq)
	}
}

func TestMelloSyncAdapter_GatedOneWayExport(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	rm := &domain.Room{PlaybookID: "project-deal-proposal", Title: "Deal #42"}
	seedTestRoom(t, st, rm)

	var restCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/tickets" && r.Method == http.MethodPost {
			restCalled = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "tkt_101", "url": "http://mello.local/tickets/101"})
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	mello := NewMelloSyncAdapter("mello_key_123", srv.URL, "brd_1", "col_1")
	mello.MelloBin = ""
	mello.PreferREST = true

	if _, err := mello.ExportOneWay(ctx, st, rm.ID, "Proposal Summary", "# Approved"); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired without APPROVE_SYNC, got %v", err)
	}
	if restCalled {
		t.Fatalf("Mello REST API called before approval")
	}

	grantApproval(t, st, rm.ID)
	res, err := mello.ExportOneWay(ctx, st, rm.ID, "Proposal Summary", "# Approved")
	if err != nil {
		t.Fatalf("mello export failed: %v", err)
	}
	if !restCalled || res["id"] != "tkt_101" || res["via"] != "mello_rest" {
		t.Fatalf("unexpected mello REST result: %#v", res)
	}

	// Verify CLI invocation path with mock mello-cli script
	tmpBin := t.TempDir()
	mockCLI := filepath.Join(tmpBin, "mello-cli")
	script := `#!/bin/sh
echo '{"id":"tkt_cli_202","status":"created"}'
`
	if err := os.WriteFile(mockCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	melloCLI := NewMelloSyncAdapter("mello_key_123", "", "brd_1", "col_1")
	melloCLI.MelloBin = mockCLI
	melloCLI.PreferREST = false
	cliRes, err := melloCLI.ExportOneWay(ctx, st, rm.ID, "CLI Export", "Body")
	if err != nil {
		t.Fatalf("mello cli export failed: %v", err)
	}
	if cliRes["via"] != "mello_cli" || cliRes["id"] != "tkt_cli_202" {
		t.Fatalf("unexpected mello CLI result: %#v", cliRes)
	}
}

func TestExportPDF_RoundTripWithDocNormalizerAndPdftotext(t *testing.T) {
	ctx := context.Background()
	exp := &export.Exporter{DisableLibreOffice: true}
	pdfBytes, err := exp.ExportPDF(ctx, "Roundtrip Spec", "## Formulas\n\nDamage = ATK * 2\n\n- Check deterministic output")
	if err != nil {
		t.Fatalf("ExportPDF: %v", err)
	}

	// 1. Pure-Go PDF extractor round-trip
	pureNorm := NewDocNormalizer()
	pureNorm.DisableExternalTools = true
	docPure, err := pureNorm.NormalizeBytes(ctx, "roundtrip.pdf", pdfBytes)
	if err != nil {
		t.Fatalf("pure-go PDF normalize: %v", err)
	}
	if !strings.Contains(docPure.ContentMD, "Roundtrip Spec") || !strings.Contains(docPure.ContentMD, "Damage = ATK * 2") {
		t.Fatalf("pure-go PDF round-trip lost content:\n%s", docPure.ContentMD)
	}

	// 2. Real pdftotext verification if installed
	if _, err := exec.LookPath("pdftotext"); err == nil {
		cliNorm := NewDocNormalizer()
		docCLI, err := cliNorm.NormalizeBytes(ctx, "roundtrip.pdf", pdfBytes)
		if err != nil {
			t.Fatalf("pdftotext normalize: %v", err)
		}
		if docCLI.Method != "pdftotext" {
			t.Fatalf("expected pdftotext method, got %s", docCLI.Method)
		}
		if !strings.Contains(docCLI.ContentMD, "Roundtrip Spec") || !strings.Contains(docCLI.ContentMD, "Damage = ATK * 2") {
			t.Fatalf("pdftotext round-trip lost content:\n%s", docCLI.ContentMD)
		}
	}
}
