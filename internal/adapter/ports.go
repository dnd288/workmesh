package adapter

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"workmesh/internal/domain"
	"workmesh/internal/store"
)

// ErrApprovalRequired is returned whenever a guarded write-back or merge is
// attempted for a room that does not yet have an APPROVE_SYNC record.
var ErrApprovalRequired = errors.New("HITL approval (APPROVE_SYNC) required before external action or merge")

// EvidenceAdapter collects and normalizes external or local sources into
// immutable domain.EvidenceItem snapshots for a room.
type EvidenceAdapter interface {
	Name() string
	CollectEvidence(ctx context.Context, req EvidenceCollectRequest) ([]domain.EvidenceItem, error)
}

// ActionAdapter performs post-execution or post-approval actions against
// external systems or git branches.
type ActionAdapter interface {
	Name() string
	ExecuteAction(ctx context.Context, st *store.Store, req ActionRequest) (ActionResult, error)
}

// EvidenceCollectRequest provides inputs for any EvidenceAdapter implementation.
type EvidenceCollectRequest struct {
	RoomID          string         `json:"roomId"`
	ExternalRefType string         `json:"externalRefType,omitempty"`
	ExternalRefID   string         `json:"externalRefId,omitempty"`
	RepoPath        string         `json:"repoPath,omitempty"`
	Files           []string       `json:"files,omitempty"`
	Params          map[string]any `json:"params,omitempty"`
}

// ActionRequest provides inputs for any ActionAdapter implementation.
type ActionRequest struct {
	Room               domain.Room    `json:"room"`
	ActionKind         string         `json:"actionKind"`
	ArtifactKey        string         `json:"artifactKey,omitempty"`
	Title              string         `json:"title,omitempty"`
	SummaryMD          string         `json:"summaryMd,omitempty"`
	AttachmentFilename string         `json:"attachmentFilename,omitempty"`
	AttachmentData     []byte         `json:"attachmentData,omitempty"`
	RequireHITLGate    bool           `json:"requireHitlGate"`
	Params             map[string]any `json:"params,omitempty"`
}

// ActionResult summarizes the outcome of an ActionAdapter execution.
type ActionResult struct {
	Adapter     string         `json:"adapter"`
	ActionKind  string         `json:"actionKind"`
	Success     bool           `json:"success"`
	Summary     string         `json:"summary"`
	ExternalURL string         `json:"externalUrl,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

// DocSection describes a heading or structural anchor discovered in a document.
type DocSection struct {
	Level  int    `json:"level"`
	Title  string `json:"title"`
	Anchor string `json:"anchor"`
	Line   int    `json:"line"`
}

// NormalizedDocument is the output of DocNormalizer for any supported file type.
type NormalizedDocument struct {
	SourcePath string       `json:"sourcePath,omitempty"`
	Title      string       `json:"title"`
	Format     string       `json:"format"`
	Method     string       `json:"method"`
	ContentMD  string       `json:"contentMd"`
	TOC        string       `json:"toc,omitempty"`
	Sections   []DocSection `json:"sections,omitempty"`
	WordCount  int          `json:"wordCount"`
	SHA256     string       `json:"sha256"`
}

// VerifyApproval enforces that the given room has an APPROVE_SYNC HITL decision
// recorded in SQLite before any gated write-back or merge executes.
func VerifyApproval(ctx context.Context, st *store.Store, roomID string) error {
	if st == nil {
		return fmt.Errorf("%w: store is nil", ErrApprovalRequired)
	}
	if strings.TrimSpace(roomID) == "" {
		return fmt.Errorf("%w: room ID is required", ErrApprovalRequired)
	}
	approved, err := st.HasApproveSync(ctx, roomID)
	if err != nil {
		return fmt.Errorf("check approval gate for room %s: %w", roomID, err)
	}
	if !approved {
		return fmt.Errorf("%w: room %s has no APPROVE_SYNC decision", ErrApprovalRequired, roomID)
	}
	return nil
}

var nonEvKeyChars = regexp.MustCompile(`[^a-z0-9_-]+`)
var multiUnderscore = regexp.MustCompile(`_+`)

// SanitizeEvKey formats a canonical evidence key strictly matching ev:[a-z0-9_-]+.
func SanitizeEvKey(prefix, raw string) string {
	p := strings.ToLower(strings.TrimSpace(prefix))
	if p == "" {
		p = "ev:"
	}
	if !strings.HasPrefix(p, "ev:") {
		p = "ev:" + p
	}
	pRest := nonEvKeyChars.ReplaceAllString(strings.TrimPrefix(p, "ev:"), "_")

	slug := strings.ToLower(strings.TrimSpace(raw))
	slug = strings.ReplaceAll(slug, ".", "_")
	slug = strings.ReplaceAll(slug, " ", "_")
	slug = nonEvKeyChars.ReplaceAllString(slug, "_")
	slug = multiUnderscore.ReplaceAllString(slug, "_")
	slug = strings.Trim(slug, "_-")

	combined := pRest + slug
	combined = multiUnderscore.ReplaceAllString(combined, "_")
	combined = strings.Trim(combined, "_-")
	if combined == "" {
		combined = "item"
	}
	return "ev:" + combined
}

// Registry provides thread-safe lookup of registered EvidenceAdapter and ActionAdapter instances.
type Registry struct {
	mu       sync.RWMutex
	evidence map[string]EvidenceAdapter
	actions  map[string]ActionAdapter
}

// NewRegistry returns an initialized empty adapter registry.
func NewRegistry() *Registry {
	return &Registry{
		evidence: make(map[string]EvidenceAdapter),
		actions:  make(map[string]ActionAdapter),
	}
}

// RegisterEvidence registers an EvidenceAdapter by its Name().
func (r *Registry) RegisterEvidence(a EvidenceAdapter) {
	if a == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evidence[a.Name()] = a
}

// RegisterAction registers an ActionAdapter by its Name().
func (r *Registry) RegisterAction(a ActionAdapter) {
	if a == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actions[a.Name()] = a
}

// GetEvidence returns a registered EvidenceAdapter by name.
func (r *Registry) GetEvidence(name string) (EvidenceAdapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.evidence[name]
	return a, ok
}

// GetAction returns a registered ActionAdapter by name.
func (r *Registry) GetAction(name string) (ActionAdapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.actions[name]
	return a, ok
}
