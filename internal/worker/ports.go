package worker

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
)

const (
	// LocalInProcessWorkerID is the canonical ID recorded for the local in-process worker.
	LocalInProcessWorkerID = "wkr_local_inprocess"

	StatusOnline  = "ONLINE"
	StatusBusy    = "BUSY"
	StatusOffline = "OFFLINE"

	// SignatureHeader carries the HMAC-SHA256 signature ("sha256=<hex>") for worker HTTP calls.
	SignatureHeader = "X-Workmesh-Signature"
)

// WorkerTransport abstracts in-process and remote Tailscale worker execution behind a single seam.
type WorkerTransport interface {
	DispatchAttempt(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error)
	Health(ctx context.Context) []domain.Worker
}

// RemoteJob carries a complete self-contained execution unit sent to a remote `workmesh worker`.
type RemoteJob struct {
	JobID           string                       `json:"jobId"`
	WorkerID        string                       `json:"workerId,omitempty"`
	CreatedAt       string                       `json:"createdAt"`
	ChainRequest    executor.ChainRequest        `json:"chainRequest"`
	Evidence        []domain.EvidenceItem        `json:"evidence,omitempty"`
	Artifacts       []domain.Artifact            `json:"artifacts,omitempty"`
	RuntimeProfiles config.RuntimeProfilesConfig `json:"runtimeProfiles"`
}

// wireChainRequest mirrors executor.ChainRequest without non-serializable func fields (OnDelta, OnEvent).
type wireChainRequest struct {
	Room                 domain.Room           `json:"room"`
	RunID                string                `json:"runId"`
	StageExecID          string                `json:"stageExecId"`
	StageID              string                `json:"stageId"`
	RoleID               string                `json:"roleId"`
	RoleLabel            string                `json:"roleLabel,omitempty"`
	RoleSoul             string                `json:"roleSoul,omitempty"`
	RoleMemory           string                `json:"roleMemory,omitempty"`
	Skills               []string              `json:"skills,omitempty"`
	InlineSkills         map[string]string     `json:"inlineSkills,omitempty"`
	SharedContextMD      string                `json:"sharedContextMd,omitempty"`
	ProfileID            string                `json:"profileId"`
	ModelOverride        string                `json:"modelOverride,omitempty"`
	Prompt               string                `json:"prompt"`
	SystemPrompt         string                `json:"systemPrompt,omitempty"`
	OutputSchema         string                `json:"outputSchema,omitempty"`
	ChangeID             string                `json:"changeId,omitempty"`
	RepoURL              string                `json:"repoUrl,omitempty"`
	ForceIsolatedGitMeta bool                  `json:"forceIsolatedGitMeta,omitempty"`
	Evidence             []domain.EvidenceItem `json:"evidence,omitempty"`
	Inputs               map[string]string     `json:"inputs,omitempty"`
	ExtraContext         map[string]any        `json:"extraContext,omitempty"`
	WorkerID             string                `json:"workerId,omitempty"`
	ServerURL            string                `json:"serverUrl,omitempty"`
	Timeout              time.Duration         `json:"timeout,omitempty"`
	Env                  map[string]string     `json:"env,omitempty"`
}

func toWireChainRequest(req executor.ChainRequest) wireChainRequest {
	return wireChainRequest{
		Room:                 req.Room,
		RunID:                req.RunID,
		StageExecID:          req.StageExecID,
		StageID:              req.StageID,
		RoleID:               req.RoleID,
		RoleLabel:            req.RoleLabel,
		RoleSoul:             req.RoleSoul,
		RoleMemory:           req.RoleMemory,
		Skills:               req.Skills,
		InlineSkills:         req.InlineSkills,
		SharedContextMD:      req.SharedContextMD,
		ProfileID:            req.ProfileID,
		ModelOverride:        req.ModelOverride,
		Prompt:               req.Prompt,
		SystemPrompt:         req.SystemPrompt,
		OutputSchema:         req.OutputSchema,
		ChangeID:             req.ChangeID,
		RepoURL:              req.RepoURL,
		ForceIsolatedGitMeta: req.ForceIsolatedGitMeta,
		Evidence:             req.Evidence,
		Inputs:               req.Inputs,
		ExtraContext:         req.ExtraContext,
		WorkerID:             req.WorkerID,
		ServerURL:            req.ServerURL,
		Timeout:              req.Timeout,
		Env:                  req.Env,
	}
}

func fromWireChainRequest(w wireChainRequest) executor.ChainRequest {
	return executor.ChainRequest{
		Room:                 w.Room,
		RunID:                w.RunID,
		StageExecID:          w.StageExecID,
		StageID:              w.StageID,
		RoleID:               w.RoleID,
		RoleLabel:            w.RoleLabel,
		RoleSoul:             w.RoleSoul,
		RoleMemory:           w.RoleMemory,
		Skills:               w.Skills,
		InlineSkills:         w.InlineSkills,
		SharedContextMD:      w.SharedContextMD,
		ProfileID:            w.ProfileID,
		ModelOverride:        w.ModelOverride,
		Prompt:               w.Prompt,
		SystemPrompt:         w.SystemPrompt,
		OutputSchema:         w.OutputSchema,
		ChangeID:             w.ChangeID,
		RepoURL:              w.RepoURL,
		ForceIsolatedGitMeta: w.ForceIsolatedGitMeta,
		Evidence:             w.Evidence,
		Inputs:               w.Inputs,
		ExtraContext:         w.ExtraContext,
		WorkerID:             w.WorkerID,
		ServerURL:            w.ServerURL,
		Timeout:              w.Timeout,
		Env:                  w.Env,
	}
}

type wireRemoteJob struct {
	JobID           string                       `json:"jobId"`
	WorkerID        string                       `json:"workerId,omitempty"`
	CreatedAt       string                       `json:"createdAt"`
	ChainRequest    wireChainRequest             `json:"chainRequest"`
	Evidence        []domain.EvidenceItem        `json:"evidence,omitempty"`
	Artifacts       []domain.Artifact            `json:"artifacts,omitempty"`
	RuntimeProfiles config.RuntimeProfilesConfig `json:"runtimeProfiles"`
}

// MarshalJSON serializes RemoteJob safely, omitting ChainRequest callback func fields.
func (j RemoteJob) MarshalJSON() ([]byte, error) {
	return json.Marshal(wireRemoteJob{
		JobID:           j.JobID,
		WorkerID:        j.WorkerID,
		CreatedAt:       j.CreatedAt,
		ChainRequest:    toWireChainRequest(j.ChainRequest),
		Evidence:        j.Evidence,
		Artifacts:       j.Artifacts,
		RuntimeProfiles: j.RuntimeProfiles,
	})
}

// UnmarshalJSON deserializes RemoteJob cleanly into executor.ChainRequest.
func (j *RemoteJob) UnmarshalJSON(data []byte) error {
	var w wireRemoteJob
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	j.JobID = w.JobID
	j.WorkerID = w.WorkerID
	j.CreatedAt = w.CreatedAt
	j.ChainRequest = fromWireChainRequest(w.ChainRequest)
	j.Evidence = w.Evidence
	j.Artifacts = w.Artifacts
	j.RuntimeProfiles = w.RuntimeProfiles
	return nil
}

// RemoteJobResult carries the ChainResult or error back from a remote worker.
type RemoteJobResult struct {
	JobID    string               `json:"jobId"`
	WorkerID string               `json:"workerId,omitempty"`
	Result   executor.ChainResult `json:"result"`
	Error    string               `json:"error,omitempty"`
}

// RegisterRequest registers a worker daemon with the control plane.
type RegisterRequest struct {
	ID           string   `json:"id"`
	DisplayName  string   `json:"displayName"`
	EndpointURL  string   `json:"endpointUrl,omitempty"`
	Capabilities []string `json:"capabilities"`
	Status       string   `json:"status,omitempty"`
}

// HeartbeatRequest updates worker liveness and optional capability metadata.
type HeartbeatRequest struct {
	ID           string   `json:"id"`
	WorkerID     string   `json:"workerId,omitempty"`
	Status       string   `json:"status,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// PollRequest carries optional long-poll timeout metadata.
type PollRequest struct {
	WorkerID  string `json:"workerId,omitempty"`
	TimeoutMs int64  `json:"timeoutMs,omitempty"`
}

// SignHMAC computes "sha256=<lowercase hex HMAC-SHA256>" over payload using secret.
func SignHMAC(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyHMAC performs a constant-time HMAC-SHA256 verification against sigHeader.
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
	return hmac.Equal(gotMAC, mac.Sum(nil))
}
