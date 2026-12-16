package adapter

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
)

// SignHMAC computes the canonical Workmesh webhook signature header value:
// "sha256=<lowercase hex HMAC-SHA256>".
func SignHMAC(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyHMAC performs a constant-time comparison between sigHeader ("sha256=<hex>")
// and the HMAC-SHA256 digest of payload computed with secret.
func VerifyHMAC(secret string, payload []byte, sigHeader string) bool {
	if strings.TrimSpace(secret) == "" {
		return false
	}
	sig := strings.TrimSpace(sigHeader)
	const prefix = "sha256="
	if len(sig) <= len(prefix) || !strings.EqualFold(sig[:len(prefix)], prefix) {
		return false
	}
	gotMAC, err := hex.DecodeString(sig[len(prefix):])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	expectedMAC := mac.Sum(nil)
	return hmac.Equal(gotMAC, expectedMAC)
}

// MeworkWebhookRequest matches mework's POST /api/v1/webhook WebhookRequest contract.
type MeworkWebhookRequest struct {
	Source          string         `json:"source"`
	Pipeline        string         `json:"pipeline"`
	Event           string         `json:"event,omitempty"`
	RoomID          string         `json:"room_id"`
	Title           string         `json:"title"`
	PlaybookID      string         `json:"playbook_id"`
	Status          string         `json:"status"`
	UIURL           string         `json:"ui_url"`
	ChannelID       string         `json:"channel_id,omitempty"`
	JobID           string         `json:"job_id,omitempty"`
	ExternalRefType string         `json:"external_ref_type,omitempty"`
	ExternalRefID   string         `json:"external_ref_id,omitempty"`
	PendingFindings int            `json:"pending_findings"`
	Summary         string         `json:"summary"`
	Payload         map[string]any `json:"payload,omitempty"`
	Timestamp       string         `json:"timestamp"`
}

// MeworkAdapter dispatches signed HITL and post-approval notification webhooks
// to the mework daemon (extensions/workmesh/).
type MeworkAdapter struct {
	BaseURL    string
	Secret     string
	HTTPClient *http.Client
}

// NewMeworkAdapter creates a MeworkAdapter with explicit base URL and HMAC secret.
func NewMeworkAdapter(baseURL, secret string) *MeworkAdapter {
	return &MeworkAdapter{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Secret:     secret,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// NewMeworkAdapterFromConfig builds a MeworkAdapter from Workmesh Config.
func NewMeworkAdapterFromConfig(cfg *config.Config) *MeworkAdapter {
	if cfg == nil {
		return NewMeworkAdapter("", "")
	}
	secret := cfg.MeworkSecret
	if strings.TrimSpace(secret) == "" {
		secret = cfg.HMACSecret
	}
	return NewMeworkAdapter(cfg.MeworkURL, secret)
}

func (a *MeworkAdapter) Name() string {
	return "mework"
}

func (a *MeworkAdapter) IsConfigured() bool {
	return strings.TrimSpace(a.BaseURL) != ""
}

// SendHITLWebhook sends an HMAC-SHA256 signed WebhookRequest to mework's
// /api/v1/webhook endpoint so mework can render an interactive Mezon HITL
// approval card.
func (a *MeworkAdapter) SendHITLWebhook(ctx context.Context, room domain.Room, uiURL string, pendingFindings int, summary string) error {
	return a.sendWebhook(ctx, "hitl_waiting", room, uiURL, pendingFindings, summary)
}

func (a *MeworkAdapter) sendWebhook(ctx context.Context, event string, room domain.Room, uiURL string, pendingFindings int, summary string) error {
	if !a.IsConfigured() {
		return fmt.Errorf("mework URL is not configured")
	}

	reqBody := MeworkWebhookRequest{
		Source:          "workmesh",
		Pipeline:        "workmesh_hitl",
		Event:           event,
		RoomID:          room.ID,
		Title:           room.Title,
		PlaybookID:      room.PlaybookID,
		Status:          room.Status,
		UIURL:           uiURL,
		ChannelID:       room.MezonChannelID,
		JobID:           room.MeworkJobID,
		ExternalRefType: room.ExternalRefType,
		ExternalRefID:   room.ExternalRefID,
		PendingFindings: pendingFindings,
		Summary:         summary,
		Payload: map[string]any{
			"roomId":          room.ID,
			"title":           room.Title,
			"playbookId":      room.PlaybookID,
			"status":          room.Status,
			"uiUrl":           uiURL,
			"channelId":       room.MezonChannelID,
			"pendingFindings": pendingFindings,
			"summary":         summary,
		},
		Timestamp: domain.NowRFC3339(),
	}

	raw, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("marshal mework webhook: %w", err)
	}

	endpoint := a.BaseURL + "/api/v1/webhook"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Workmesh-Signature", SignHMAC(a.Secret, raw))

	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send mework webhook: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mework webhook returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// ExecuteAction implements ActionAdapter for post-approval mezon_notify actions.
func (a *MeworkAdapter) ExecuteAction(ctx context.Context, st *store.Store, req ActionRequest) (ActionResult, error) {
	if req.RequireHITLGate || req.ActionKind == "mezon_notify" {
		if err := VerifyApproval(ctx, st, req.Room.ID); err != nil {
			return ActionResult{
				Adapter:    a.Name(),
				ActionKind: req.ActionKind,
				Success:    false,
				Summary:    err.Error(),
			}, err
		}
	}
	uiURL := ""
	if req.Params != nil {
		if u, ok := req.Params["uiUrl"].(string); ok {
			uiURL = u
		}
	}
	if err := a.sendWebhook(ctx, "approved_sync", req.Room, uiURL, 0, req.SummaryMD); err != nil {
		return ActionResult{
			Adapter:    a.Name(),
			ActionKind: req.ActionKind,
			Success:    false,
			Summary:    err.Error(),
		}, err
	}
	return ActionResult{
		Adapter:    a.Name(),
		ActionKind: "mezon_notify",
		Success:    true,
		Summary:    "Sent signed approval notification to Mework",
		Details:    map[string]any{"roomId": req.Room.ID, "channelId": req.Room.MezonChannelID},
	}, nil
}
