// Package workmesh implements a Mework Plugin API v1 extension that bridges
// CRM/Mezon events into Workmesh rooms and handles Mezon DM HITL approval
// callbacks signed with HMAC-SHA256 (X-Workmesh-Signature).
//
// Installation: copy or symlink this directory to
//
//	~/src/mezon-assistant/extensions/workmesh
//
// and call workmesh.Register(ctx) from extensions/register.go.
package workmesh

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"mezon-assistant/extensions"
	"mezon-assistant/internal/core"
	"mezon-assistant/internal/eventbus"
	"mezon-assistant/internal/ingress"
	"mezon-assistant/internal/mezonbot"
)

const (
	// PluginID identifies this extension inside Mework's registry and event rules.
	PluginID = "workmesh"

	// HITLPipeline is the webhook pipeline name dispatched by Workmesh when a room
	// pauses at a hitl_gate and requests an async Mezon DM approval card.
	HITLPipeline = "workmesh_hitl"

	// ActionApprove and ActionRework are registered on mezonbot via RegisterApprovalAction.
	ActionApprove = "workmesh_approve"
	ActionRework  = "workmesh_rework"

	// SignatureHeader carries the HMAC-SHA256 digest ("sha256=<hex>") between
	// Mework and Workmesh.
	SignatureHeader = "X-Workmesh-Signature"

	defaultWorkmeshURL      = "http://127.0.0.1:3090"
	defaultProposalPlaybook = "project-deal-proposal"
	defaultResourcePlaybook = "resource-cv-enrich"
	defaultHTTPTimeout      = 15 * time.Second
)

// Config controls how the Mework extension communicates with Workmesh.
type Config struct {
	WorkmeshURL      string
	HMACSecret       string
	DefaultPlaybook  string
	ResourcePlaybook string
	ReviewBaseURL    string
	HTTPTimeout      time.Duration
}

// LoadConfigFromEnv builds a Config from environment variables with safe defaults.
func LoadConfigFromEnv() Config {
	workmeshURL := strings.TrimRight(envOr("WORKMESH_URL", defaultWorkmeshURL), "/")
	secret := envOr("WORKMESH_HMAC_SECRET", envOr("MEWORK_WEBHOOK_SECRET", ""))
	reviewBase := strings.TrimRight(envOr("WORKMESH_REVIEW_BASE_URL", workmeshURL), "/")

	timeout := defaultHTTPTimeout
	if raw := strings.TrimSpace(os.Getenv("WORKMESH_HTTP_TIMEOUT_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			timeout = time.Duration(sec) * time.Second
		}
	}

	return Config{
		WorkmeshURL:      workmeshURL,
		HMACSecret:       secret,
		DefaultPlaybook:  envOr("WORKMESH_DEFAULT_PLAYBOOK", defaultProposalPlaybook),
		ResourcePlaybook: envOr("WORKMESH_RESOURCE_PLAYBOOK", defaultResourcePlaybook),
		ReviewBaseURL:    reviewBase,
		HTTPTimeout:      timeout,
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// MezonMessage captures thread context forwarded from Mework to Workmesh intake.
type MezonMessage struct {
	ID        string `json:"id,omitempty"`
	ChannelID string `json:"channelId,omitempty"`
	Sender    string `json:"sender,omitempty"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp,omitempty"`
}

// CreateRoomRequest matches Workmesh POST /api/rooms intake payload.
type CreateRoomRequest struct {
	PlaybookID      string         `json:"playbookId"`
	Title           string         `json:"title"`
	SourceType      string         `json:"sourceType"`
	ExternalRefType string         `json:"externalRefType,omitempty"`
	ExternalRefID   string         `json:"externalRefId,omitempty"`
	MezonChannelID  string         `json:"mezonChannelId,omitempty"`
	MeworkJobID     string         `json:"meworkJobId,omitempty"`
	AutoStart       bool           `json:"autoStart"`
	MezonMessages   []MezonMessage `json:"mezonMessages,omitempty"`
	ContextMeta     map[string]any `json:"contextMeta,omitempty"`
}

// CreateRoomResponse represents the room created by Workmesh POST /api/rooms.
type CreateRoomResponse struct {
	ID         string `json:"id"`
	PlaybookID string `json:"playbookId"`
	Title      string `json:"title"`
	Status     string `json:"status"`
}

// MeworkActionCallback is sent by Mework to Workmesh POST /api/webhooks/mework
// when a human clicks Approve or Request Rework on a Mezon DM approval card.
type MeworkActionCallback struct {
	Event      string `json:"event"`
	Action     string `json:"action"`
	JobID      string `json:"jobId"`
	RoomID     string `json:"roomId"`
	RunID      string `json:"runId,omitempty"`
	ChannelID  string `json:"channelId,omitempty"`
	ApprovedBy string `json:"approvedBy,omitempty"`
	Note       string `json:"note,omitempty"`
	Timestamp  string `json:"timestamp"`
}

// JobBinding correlates a Mework approval jobID with a Workmesh room/run.
type JobBinding struct {
	JobID        string
	RoomID       string
	RunID        string
	PlaybookID   string
	Title        string
	ChannelID    string
	TargetUserID string
	ReviewURL    string
	Summary      string
	CreatedAt    time.Time
}

// Pipeline implements Mework Plugin API v1 for Workmesh intake and HITL callbacks.
type Pipeline struct {
	cfg  Config
	ext  extensions.Context
	http *http.Client

	mu   sync.RWMutex
	jobs map[string]JobBinding
}

// NewPipeline constructs a Workmesh extension Pipeline with the given config and context.
func NewPipeline(cfg Config, ext extensions.Context) *Pipeline {
	if cfg.WorkmeshURL == "" {
		cfg.WorkmeshURL = defaultWorkmeshURL
	}
	cfg.WorkmeshURL = strings.TrimRight(cfg.WorkmeshURL, "/")
	if cfg.ReviewBaseURL == "" {
		cfg.ReviewBaseURL = cfg.WorkmeshURL
	}
	cfg.ReviewBaseURL = strings.TrimRight(cfg.ReviewBaseURL, "/")
	if cfg.DefaultPlaybook == "" {
		cfg.DefaultPlaybook = defaultProposalPlaybook
	}
	if cfg.ResourcePlaybook == "" {
		cfg.ResourcePlaybook = defaultResourcePlaybook
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = defaultHTTPTimeout
	}

	return &Pipeline{
		cfg:  cfg,
		ext:  ext,
		http: &http.Client{Timeout: cfg.HTTPTimeout},
		jobs: make(map[string]JobBinding),
	}
}

// Manifest returns plugin metadata for Mework's core registry.
func (p *Pipeline) Manifest() core.PluginManifest {
	return core.PluginManifest{
		ID:          PluginID,
		Name:        "Workmesh Multi-Agent DAG Bridge",
		Version:     "1.0.0",
		Description: "Forwards CRM/Mezon intake events to Workmesh /api/rooms and handles Mezon DM HITL approval callbacks.",
	}
}

// Rules declares the eventbus routing rules handled by this extension.
func (p *Pipeline) Rules() []*eventbus.EventRule {
	return []*eventbus.EventRule{
		{
			ID:       "workmesh-crm-deal-created",
			Source:   "ncc-crm",
			Event:    "deal.created",
			Pipeline: PluginID,
		},
		{
			ID:       "workmesh-crm-deal-stage-changed",
			Source:   "ncc-crm",
			Event:    "deal.stage.changed",
			Pipeline: PluginID,
		},
		{
			ID:       "workmesh-hitl-dm-card",
			Source:   "workmesh",
			Event:    HITLPipeline,
			Pipeline: HITLPipeline,
		},
	}
}

// Register wires the Workmesh pipeline, event rules, and Mezon DM approval
// actions (`workmesh_approve`, `workmesh_rework`) into Mework Plugin API v1.
func Register(ctx extensions.Context) error {
	cfg := LoadConfigFromEnv()
	p := NewPipeline(cfg, ctx)

	if ctx.Registry != nil {
		ctx.Registry.Register(p)
	}
	if ctx.EventBus != nil {
		for _, rule := range p.Rules() {
			ctx.EventBus.AddRule(rule)
		}
	}
	if ctx.RegisterApprovalAction != nil {
		ctx.RegisterApprovalAction(ActionApprove, p.HandleApprove)
		ctx.RegisterApprovalAction(ActionRework, p.HandleRework)
	}
	return nil
}

// Execute processes incoming Mework webhook/event requests for either:
//   - pipeline == "workmesh_hitl": validates signature and prepares a Mezon DM HITL approval card
//   - CRM / Mezon events (e.g. deal.created, deal.stage.changed): forwards intake to Workmesh /api/rooms
func (p *Pipeline) Execute(ctx context.Context, req ingress.WebhookRequest) error {
	switch strings.TrimSpace(req.Pipeline) {
	case HITLPipeline:
		return p.handleHITLWebhook(ctx, req)
	case "", PluginID:
		return p.forwardIntakeToWorkmesh(ctx, req)
	default:
		return p.forwardIntakeToWorkmesh(ctx, req)
	}
}

func (p *Pipeline) forwardIntakeToWorkmesh(ctx context.Context, req ingress.WebhookRequest) error {
	payload, jobID := p.buildCreateRoomRequest(req)
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("workmesh: marshal create room request: %w", err)
	}

	respBody, status, err := p.postSignedJSON(ctx, p.cfg.WorkmeshURL+"/api/rooms", body)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("workmesh: POST /api/rooms returned HTTP %d: %s", status, strings.TrimSpace(string(respBody)))
	}

	var created CreateRoomResponse
	if err := json.Unmarshal(respBody, &created); err == nil && created.ID != "" {
		p.bindJob(JobBinding{
			JobID:      jobID,
			RoomID:     created.ID,
			PlaybookID: created.PlaybookID,
			Title:      created.Title,
			ChannelID:  req.ChannelID,
			ReviewURL:  fmt.Sprintf("%s/?room=%s", p.cfg.ReviewBaseURL, created.ID),
			CreatedAt:  time.Now().UTC(),
		})
	}
	return nil
}

func (p *Pipeline) handleHITLWebhook(ctx context.Context, req ingress.WebhookRequest) error {
	if p.cfg.HMACSecret != "" {
		sig := stringField(req.Data, "signature", "x_workmesh_signature", "hmac")
		canonical, err := buildHITLCanonicalPayload(req)
		if err != nil {
			return fmt.Errorf("workmesh: build canonical hitl payload: %w", err)
		}
		if sig != "" && !VerifySignature(p.cfg.HMACSecret, canonical, sig) {
			return errors.New("workmesh: invalid X-Workmesh-Signature on workmesh_hitl payload")
		}
	}

	roomID := stringField(req.Data, "room_id", "roomId")
	if roomID == "" {
		return errors.New("workmesh: workmesh_hitl payload missing room_id")
	}
	runID := stringField(req.Data, "run_id", "runId")
	title := stringField(req.Data, "title")
	if title == "" {
		title = "Workmesh Room " + roomID
	}
	summary := stringField(req.Data, "summary", "summaryMd")
	reviewURL := stringField(req.Data, "review_url", "reviewUrl")
	if reviewURL == "" {
		reviewURL = fmt.Sprintf("%s/?room=%s", p.cfg.ReviewBaseURL, roomID)
	}
	targetUserID := stringField(req.Data, "target_user_id", "targetUserId")
	playbookID := stringField(req.Data, "playbook_id", "playbookId")

	jobID := stringField(req.Data, "job_id", "jobId", "mework_job_id", "meworkJobId")
	if jobID == "" {
		if req.MessageID != "" {
			jobID = "wm_" + req.MessageID
		} else {
			jobID = "wm_" + roomID
		}
	}

	p.bindJob(JobBinding{
		JobID:        jobID,
		RoomID:       roomID,
		RunID:        runID,
		PlaybookID:   playbookID,
		Title:        title,
		ChannelID:    req.ChannelID,
		TargetUserID: targetUserID,
		ReviewURL:    reviewURL,
		Summary:      summary,
		CreatedAt:    time.Now().UTC(),
	})

	_ = ctx
	return nil
}

// HandleApprove implements mezonbot.ActionHandler for "workmesh_approve".
func (p *Pipeline) HandleApprove(ctx context.Context, jobID string) (*mezonbot.ApprovalRecord, error) {
	return p.handleApprovalAction(ctx, ActionApprove, "approved", jobID)
}

// HandleRework implements mezonbot.ActionHandler for "workmesh_rework".
func (p *Pipeline) HandleRework(ctx context.Context, jobID string) (*mezonbot.ApprovalRecord, error) {
	return p.handleApprovalAction(ctx, ActionRework, "rework_requested", jobID)
}

func (p *Pipeline) handleApprovalAction(
	ctx context.Context,
	action string,
	status string,
	jobID string,
) (*mezonbot.ApprovalRecord, error) {
	binding, ok := p.lookupJob(jobID)
	if !ok {
		roomID := strings.TrimPrefix(strings.TrimSpace(jobID), "wm_")
		if roomID == "" || roomID == jobID {
			return nil, fmt.Errorf("workmesh: unknown approval job %q", jobID)
		}
		binding = JobBinding{
			JobID:  jobID,
			RoomID: roomID,
		}
	}

	callback := MeworkActionCallback{
		Event:     "approval.action",
		Action:    action,
		JobID:     jobID,
		RoomID:    binding.RoomID,
		RunID:     binding.RunID,
		ChannelID: binding.ChannelID,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	body, err := json.Marshal(callback)
	if err != nil {
		return nil, fmt.Errorf("workmesh: marshal callback: %w", err)
	}

	respBody, code, err := p.postSignedJSON(ctx, p.cfg.WorkmeshURL+"/api/webhooks/mework", body)
	if err != nil {
		return nil, err
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("workmesh: callback POST /api/webhooks/mework failed HTTP %d: %s", code, strings.TrimSpace(string(respBody)))
	}

	return &mezonbot.ApprovalRecord{
		JobID:  jobID,
		Status: status,
	}, nil
}

func (p *Pipeline) buildCreateRoomRequest(req ingress.WebhookRequest) (CreateRoomRequest, string) {
	playbookID := stringField(req.Data, "playbookId", "playbook_id")
	if playbookID == "" {
		dealType := strings.ToLower(stringField(req.Data, "dealType", "deal_type", "kind"))
		if strings.Contains(dealType, "resource") || strings.Contains(dealType, "cv") {
			playbookID = p.cfg.ResourcePlaybook
		} else {
			playbookID = p.cfg.DefaultPlaybook
		}
	}

	dealID := stringField(req.Data, "dealId", "deal_id", "externalRefId", "external_ref_id", "id")
	title := stringField(req.Data, "title", "dealName", "deal_name", "name")
	if title == "" {
		if dealID != "" {
			title = fmt.Sprintf("CRM Deal #%s", dealID)
		} else {
			title = "Mework Intake Room"
		}
	}

	extRefType := stringField(req.Data, "externalRefType", "external_ref_type")
	sourceType := "manual"
	if strings.Contains(strings.ToLower(req.Source), "crm") || dealID != "" {
		sourceType = "crm_deal"
		if extRefType == "" {
			extRefType = "ncc_crm_deal"
		}
	} else if extRefType == "" && req.Source != "" {
		extRefType = req.Source
	}

	jobID := stringField(req.Data, "jobId", "job_id", "meworkJobId", "mework_job_id")
	if jobID == "" {
		if req.MessageID != "" {
			jobID = "mw_" + req.MessageID
		} else if dealID != "" {
			jobID = "mw_deal_" + dealID
		} else {
			jobID = fmt.Sprintf("mw_%d", time.Now().UTC().UnixNano())
		}
	}

	msgs := extractMezonMessages(req)
	meta := map[string]any{
		"source":     req.Source,
		"clan_id":    req.ClanID,
		"channel_id": req.ChannelID,
		"message_id": req.MessageID,
	}
	if eventName := stringField(req.Data, "event", "eventType"); eventName != "" {
		meta["event"] = eventName
	}
	if dealID != "" {
		meta["deal_id"] = dealID
	}

	return CreateRoomRequest{
		PlaybookID:      playbookID,
		Title:           title,
		SourceType:      sourceType,
		ExternalRefType: extRefType,
		ExternalRefID:   dealID,
		MezonChannelID:  req.ChannelID,
		MeworkJobID:     jobID,
		AutoStart:       true,
		MezonMessages:   msgs,
		ContextMeta:     meta,
	}, jobID
}

func extractMezonMessages(req ingress.WebhookRequest) []MezonMessage {
	var out []MezonMessage
	if rawList, ok := req.Data["mezonMessages"].([]any); ok {
		for _, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			content := stringField(m, "content", "text", "body")
			if content == "" {
				continue
			}
			out = append(out, MezonMessage{
				ID:        stringField(m, "id"),
				ChannelID: firstNonEmpty(stringField(m, "channelId", "channel_id"), req.ChannelID),
				Sender:    stringField(m, "sender", "author", "username"),
				Content:   content,
				Timestamp: stringField(m, "timestamp", "createdAt", "created_at"),
			})
		}
	}
	if len(out) == 0 {
		if msgText := stringField(req.Data, "message", "text", "summary", "notes"); msgText != "" {
			out = append(out, MezonMessage{
				ID:        req.MessageID,
				ChannelID: req.ChannelID,
				Sender:    stringField(req.Data, "sender", "author"),
				Content:   msgText,
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			})
		}
	}
	return out
}

func (p *Pipeline) postSignedJSON(ctx context.Context, url string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("workmesh: build request %s: %w", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.cfg.HMACSecret != "" {
		req.Header.Set(SignatureHeader, SignPayload(p.cfg.HMACSecret, body))
	}

	resp, err := p.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("workmesh: POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("workmesh: read response %s: %w", url, err)
	}
	return respBody, resp.StatusCode, nil
}

func (p *Pipeline) bindJob(b JobBinding) {
	if b.JobID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.jobs[b.JobID] = b
}

func (p *Pipeline) lookupJob(jobID string) (JobBinding, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	b, ok := p.jobs[jobID]
	return b, ok
}

// SignPayload generates the X-Workmesh-Signature header value ("sha256=<hex>")
// for raw HTTP request bytes using HMAC-SHA256.
func SignPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature validates an X-Workmesh-Signature header value against body
// using constant-time HMAC-SHA256 comparison. Both "sha256=<hex>" and raw
// "<hex>" formats are accepted.
func VerifySignature(secret string, body []byte, signatureHeader string) bool {
	if secret == "" || strings.TrimSpace(signatureHeader) == "" {
		return false
	}
	rawHex := strings.TrimSpace(signatureHeader)
	rawHex = strings.TrimPrefix(rawHex, "sha256=")
	rawHex = strings.TrimPrefix(rawHex, "SHA256=")

	gotMAC, err := hex.DecodeString(rawHex)
	if err != nil || len(gotMAC) != sha256.Size {
		return false
	}

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	expectedMAC := mac.Sum(nil)
	return hmac.Equal(gotMAC, expectedMAC)
}

// VerifyRequestSignature validates the X-Workmesh-Signature HTTP header on an
// incoming HTTP request body.
func VerifyRequestSignature(secret string, body []byte, headers http.Header) error {
	if secret == "" {
		return nil
	}
	sig := headers.Get(SignatureHeader)
	if sig == "" {
		return fmt.Errorf("missing %s header", SignatureHeader)
	}
	if !VerifySignature(secret, body, sig) {
		return fmt.Errorf("invalid %s signature", SignatureHeader)
	}
	return nil
}

func buildHITLCanonicalPayload(req ingress.WebhookRequest) ([]byte, error) {
	clone := make(map[string]any, len(req.Data))
	for k, v := range req.Data {
		switch strings.ToLower(k) {
		case "signature", "x_workmesh_signature", "hmac":
			continue
		default:
			clone[k] = v
		}
	}
	return json.Marshal(clone)
}

func stringField(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case string:
			if s := strings.TrimSpace(t); s != "" {
				return s
			}
		case float64:
			return strconv.FormatInt(int64(t), 10)
		case int:
			return strconv.Itoa(t)
		case int64:
			return strconv.FormatInt(t, 10)
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
