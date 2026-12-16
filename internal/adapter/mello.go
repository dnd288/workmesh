package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/store"
)

// MelloSyncAdapter performs Phase 3 one-way post-approval export to Mello via
// mello-cli or Mello REST API. It never acts as a control plane and is strictly
// gated by st.HasApproveSync.
type MelloSyncAdapter struct {
	APIKey     string
	BaseURL    string
	BoardID    string
	ColumnID   string
	MelloBin   string
	PreferREST bool
	HTTPClient *http.Client
}

// NewMelloSyncAdapter creates a MelloSyncAdapter.
func NewMelloSyncAdapter(apiKey, baseURL, boardID, columnID string) *MelloSyncAdapter {
	bin, _ := exec.LookPath("mello-cli")
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	return &MelloSyncAdapter{
		APIKey:     strings.TrimSpace(apiKey),
		BaseURL:    base,
		BoardID:    strings.TrimSpace(boardID),
		ColumnID:   strings.TrimSpace(columnID),
		MelloBin:   bin,
		PreferREST: base != "" && bin == "",
		HTTPClient: &http.Client{Timeout: 20 * time.Second},
	}
}

// NewMelloSyncAdapterFromConfig builds a MelloSyncAdapter from Workmesh Config.
func NewMelloSyncAdapterFromConfig(cfg *config.Config) *MelloSyncAdapter {
	if cfg == nil {
		return NewMelloSyncAdapter("", "", "", "")
	}
	return NewMelloSyncAdapter(cfg.MelloAPIKey, cfg.MelloBaseURL, "", "")
}

func (a *MelloSyncAdapter) Name() string {
	return "mello_sync"
}

// ExportOneWay creates a one-way export card/ticket in Mello containing the
// approved summary/artifact Markdown. Strictly requires st.HasApproveSync.
func (a *MelloSyncAdapter) ExportOneWay(ctx context.Context, st *store.Store, roomID, title, markdown string) (map[string]any, error) {
	if err := VerifyApproval(ctx, st, roomID); err != nil {
		return nil, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Workmesh Export (" + roomID + ")"
	}

	if a.MelloBin != "" && !a.PreferREST && a.ColumnID != "" {
		res, err := a.exportViaCLI(ctx, title, markdown)
		if err == nil {
			res["roomId"] = roomID
			return res, nil
		}
		if a.BaseURL == "" {
			return nil, err
		}
	}

	if a.BaseURL != "" {
		res, err := a.exportViaREST(ctx, roomID, title, markdown)
		if err != nil {
			return nil, err
		}
		res["roomId"] = roomID
		return res, nil
	}

	if a.MelloBin != "" && a.ColumnID == "" {
		return nil, fmt.Errorf("mello_sync: columnId is required for mello-cli ticket create when MELLO_BASE_URL REST fallback is not set")
	}
	return nil, fmt.Errorf("mello_sync: neither mello-cli nor MELLO_BASE_URL is configured")
}

func (a *MelloSyncAdapter) exportViaCLI(ctx context.Context, title, markdown string) (map[string]any, error) {
	args := []string{"--json", "--no-input"}
	if a.APIKey != "" {
		args = append(args, "--token", a.APIKey)
	}
	if a.BaseURL != "" {
		args = append(args, "--base-url", a.BaseURL)
	}
	args = append(args, "ticket", "create",
		"--column-id", a.ColumnID,
		"--title", title,
		"--description-markdown", markdown,
	)
	cmd := exec.CommandContext(ctx, a.MelloBin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("mello-cli failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		parsed = map[string]any{"rawOutput": strings.TrimSpace(stdout.String())}
	}
	parsed["via"] = "mello_cli"
	return parsed, nil
}

func (a *MelloSyncAdapter) exportViaREST(ctx context.Context, roomID, title, markdown string) (map[string]any, error) {
	endpoint := a.BaseURL + "/api/v1/tickets"
	if strings.HasSuffix(a.BaseURL, "/api/v1") {
		endpoint = a.BaseURL + "/tickets"
	}

	payload := map[string]any{
		"title":                title,
		"description":          markdown,
		"description_markdown": markdown,
		"source":               "workmesh",
		"room_id":              roomID,
	}
	if a.BoardID != "" {
		payload["board_id"] = a.BoardID
	}
	if a.ColumnID != "" {
		payload["column_id"] = a.ColumnID
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if a.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+a.APIKey)
		req.Header.Set("X-API-Key", a.APIKey)
	}

	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mello REST export: %w", err)
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("mello REST %s returned %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var out map[string]any
	if err := json.Unmarshal(respBytes, &out); err != nil {
		out = map[string]any{"rawBody": strings.TrimSpace(string(respBytes))}
	}
	out["via"] = "mello_rest"
	return out, nil
}

// ExecuteAction implements ActionAdapter for mello_sync one-way export actions.
func (a *MelloSyncAdapter) ExecuteAction(ctx context.Context, st *store.Store, req ActionRequest) (ActionResult, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = req.Room.Title
	}
	details, err := a.ExportOneWay(ctx, st, req.Room.ID, title, req.SummaryMD)
	if err != nil {
		return ActionResult{
			Adapter:    a.Name(),
			ActionKind: "mello_sync",
			Success:    false,
			Summary:    err.Error(),
		}, err
	}
	extURL, _ := details["url"].(string)
	if extURL == "" {
		extURL, _ = details["html_url"].(string)
	}
	return ActionResult{
		Adapter:     a.Name(),
		ActionKind:  "mello_sync",
		Success:     true,
		Summary:     fmt.Sprintf("Exported %q to Mello (one-way)", title),
		ExternalURL: extURL,
		Details:     details,
	}, nil
}
