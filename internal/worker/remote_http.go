package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/store"
)

const (
	defaultHeartbeatTTL    = 60 * time.Second
	defaultAgentPollWait   = 15 * time.Second
	defaultAgentHeartbeat  = 15 * time.Second
	defaultRemoteHTTPWait  = 30 * time.Second
)

type remoteOutcome struct {
	result executor.ChainResult
	err    error
}

type queuedRemoteJob struct {
	job            RemoteJob
	targetWorkerID string
	requiredCaps   []string
	assignedTo     string
	doneCh         chan remoteOutcome
}

type workerRecord struct {
	worker   domain.Worker
	lastSeen time.Time
}

// RemoteWorkerHub manages remote `workmesh worker` daemons, queues matching jobs for long-polling,
// and falls back to InProcessWorker when no matching remote worker is available or local execution is preferred.
type RemoteWorkerHub struct {
	local        *InProcessWorker
	store        *store.Store
	cfg          *config.Config
	preferLocal  bool
	heartbeatTTL time.Duration
	hmacSecret   string
	requireHMAC  bool

	mu       sync.Mutex
	workers  map[string]*workerRecord
	queue    []*queuedRemoteJob
	inflight map[string]*queuedRemoteJob
	jobsByID map[string]*queuedRemoteJob
	waitCh   chan struct{}
}

// NewRemoteWorkerHub constructs a RemoteWorkerHub implementing WorkerTransport.
func NewRemoteWorkerHub(local *InProcessWorker, st *store.Store, cfg *config.Config) *RemoteWorkerHub {
	secret := ""
	if cfg != nil {
		secret = strings.TrimSpace(cfg.HMACSecret)
	}
	return &RemoteWorkerHub{
		local:        local,
		store:        st,
		cfg:          cfg,
		heartbeatTTL: defaultHeartbeatTTL,
		hmacSecret:   secret,
		workers:      make(map[string]*workerRecord),
		inflight:     make(map[string]*queuedRemoteJob),
		jobsByID:     make(map[string]*queuedRemoteJob),
		waitCh:       make(chan struct{}),
	}
}

// SetPreferLocal controls whether unlabeled requests prefer InProcessWorker over remote workers.
func (h *RemoteWorkerHub) SetPreferLocal(prefer bool) {
	h.mu.Lock()
	h.preferLocal = prefer
	h.mu.Unlock()
}

// SetHeartbeatTTL configures how long a remote worker remains ONLINE without a heartbeat/poll.
func (h *RemoteWorkerHub) SetHeartbeatTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	h.mu.Lock()
	h.heartbeatTTL = ttl
	h.mu.Unlock()
}

// SetHMACSecret sets the optional HMAC-SHA256 secret used by HTTP route helpers.
func (h *RemoteWorkerHub) SetHMACSecret(secret string) {
	h.mu.Lock()
	h.hmacSecret = strings.TrimSpace(secret)
	h.mu.Unlock()
}

// SetRequireHMAC requires all worker HTTP calls to include a valid X-Workmesh-Signature.
func (h *RemoteWorkerHub) SetRequireHMAC(req bool) {
	h.mu.Lock()
	h.requireHMAC = req
	h.mu.Unlock()
}

// Register adds or updates a remote worker record in memory and SQLite.
func (h *RemoteWorkerHub) Register(ctx context.Context, w domain.Worker) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id := strings.TrimSpace(w.ID)
	if id == "" {
		id = domain.NewID("wkr")
	}
	w.ID = id
	if strings.TrimSpace(w.DisplayName) == "" {
		w.DisplayName = id
	}
	w.Capabilities = normalizeCaps(w.Capabilities)
	if strings.TrimSpace(w.Status) == "" {
		w.Status = StatusOnline
	}
	now := time.Now().UTC()
	w.LastHeartbeatAt = now.Format(time.RFC3339Nano)

	h.mu.Lock()
	h.workers[id] = &workerRecord{
		worker:   w,
		lastSeen: now,
	}
	h.broadcastLocked()
	h.mu.Unlock()

	if h.store != nil {
		if err := h.store.UpsertWorker(ctx, w); err != nil {
			return fmt.Errorf("upsert worker %s: %w", id, err)
		}
	}
	return nil
}

// Heartbeat updates a registered worker's liveness timestamp, status, and optional capabilities.
func (h *RemoteWorkerHub) Heartbeat(ctx context.Context, workerID, status string, capabilities []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id := strings.TrimSpace(workerID)
	if id == "" {
		return fmt.Errorf("worker id is required")
	}
	now := time.Now().UTC()

	h.mu.Lock()
	rec, ok := h.workers[id]
	if !ok {
		rec = &workerRecord{
			worker: domain.Worker{
				ID:          id,
				DisplayName: id,
				Status:      StatusOnline,
			},
		}
		h.workers[id] = rec
	}
	if strings.TrimSpace(status) != "" {
		rec.worker.Status = strings.ToUpper(strings.TrimSpace(status))
	} else if rec.worker.Status == "" || rec.worker.Status == StatusOffline {
		rec.worker.Status = StatusOnline
	}
	if capabilities != nil {
		rec.worker.Capabilities = normalizeCaps(capabilities)
	}
	rec.worker.LastHeartbeatAt = now.Format(time.RFC3339Nano)
	rec.lastSeen = now
	snapshot := rec.worker
	h.broadcastLocked()
	h.mu.Unlock()

	if h.store != nil {
		return h.store.UpsertWorker(ctx, snapshot)
	}
	return nil
}

// DispatchAttempt routes the execution request to a matching remote worker or falls back to InProcessWorker.
func (h *RemoteWorkerHub) DispatchAttempt(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	targetID := strings.TrimSpace(req.WorkerID)
	if targetID == LocalInProcessWorkerID || targetID == "local" {
		if h.local == nil {
			return executor.ChainResult{}, fmt.Errorf("no local in-process worker configured")
		}
		return h.local.DispatchAttempt(ctx, req)
	}

	requiredCaps := h.resolveRequiredCapabilities(req)

	h.mu.Lock()
	h.markStaleLocked(time.Now().UTC())
	matchedWorkerID := h.findMatchingWorkerLocked(targetID, requiredCaps)
	preferLocal := h.preferLocal && targetID == ""
	h.mu.Unlock()

	if preferLocal || matchedWorkerID == "" {
		if h.local == nil {
			return executor.ChainResult{}, fmt.Errorf("no matching remote worker online (required=%v) and no local worker available", requiredCaps)
		}
		return h.local.DispatchAttempt(ctx, req)
	}

	job, err := h.buildRemoteJob(ctx, req, targetID)
	if err != nil {
		return executor.ChainResult{}, err
	}

	pj := &queuedRemoteJob{
		job:            job,
		targetWorkerID: targetID,
		requiredCaps:   requiredCaps,
		doneCh:         make(chan remoteOutcome, 1),
	}

	h.mu.Lock()
	h.queue = append(h.queue, pj)
	h.jobsByID[job.JobID] = pj
	h.broadcastLocked()
	h.mu.Unlock()

	select {
	case out := <-pj.doneCh:
		if out.err == nil && h.store != nil {
			h.persistRemoteAttempts(ctx, req, pj.assignedTo, out.result)
		}
		return out.result, out.err

	case <-ctx.Done():
		h.mu.Lock()
		h.removeJobLocked(job.JobID)
		h.mu.Unlock()
		return executor.ChainResult{}, ctx.Err()
	}
}

// PollJob long-polls for the next pending job matching workerID's capabilities up to timeout.
func (h *RemoteWorkerHub) PollJob(ctx context.Context, workerID string, timeout time.Duration) (RemoteJob, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := strings.TrimSpace(workerID)
	if id == "" {
		return RemoteJob{}, false, fmt.Errorf("workerID is required")
	}

	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	for {
		now := time.Now().UTC()
		h.mu.Lock()
		rec, ok := h.workers[id]
		if !ok {
			h.mu.Unlock()
			return RemoteJob{}, false, fmt.Errorf("worker %q is not registered", id)
		}
		rec.lastSeen = now
		rec.worker.LastHeartbeatAt = now.Format(time.RFC3339Nano)
		if rec.worker.Status == StatusOffline || rec.worker.Status == "" {
			rec.worker.Status = StatusOnline
		}

		if idx := h.findQueuedJobForWorkerLocked(rec.worker); idx >= 0 {
			pj := h.queue[idx]
			h.queue = append(h.queue[:idx], h.queue[idx+1:]...)
			pj.assignedTo = id
			pj.job.WorkerID = id
			pj.job.ChainRequest.WorkerID = id
			h.inflight[pj.job.JobID] = pj
			rec.worker.Status = StatusBusy
			workerSnap := rec.worker
			jobCopy := pj.job
			h.mu.Unlock()

			if h.store != nil {
				_ = h.store.UpsertWorker(ctx, workerSnap)
			}
			return jobCopy, true, nil
		}

		waitCh := h.waitCh
		workerSnap := rec.worker
		h.mu.Unlock()

		if h.store != nil {
			_ = h.store.UpsertWorker(ctx, workerSnap)
		}

		if timeout <= 0 {
			return RemoteJob{}, false, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return RemoteJob{}, false, nil
		}

		timer := time.NewTimer(remaining)
		select {
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
			return RemoteJob{}, false, nil
		case <-ctx.Done():
			timer.Stop()
			return RemoteJob{}, false, ctx.Err()
		}
	}
}

// SubmitResult completes an inflight remote job and delivers its ChainResult back to DispatchAttempt.
func (h *RemoteWorkerHub) SubmitResult(ctx context.Context, workerID, jobID string, result executor.ChainResult, errMsg string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	wID := strings.TrimSpace(workerID)
	jID := strings.TrimSpace(jobID)
	if jID == "" {
		return fmt.Errorf("jobID is required")
	}

	h.mu.Lock()
	pj, ok := h.inflight[jID]
	if !ok {
		pj, ok = h.jobsByID[jID]
	}
	if !ok {
		h.mu.Unlock()
		return fmt.Errorf("unknown or completed job %q", jID)
	}
	if wID != "" && pj.assignedTo != "" && pj.assignedTo != wID {
		h.mu.Unlock()
		return fmt.Errorf("job %q is assigned to worker %q, not %q", jID, pj.assignedTo, wID)
	}

	delete(h.inflight, jID)
	delete(h.jobsByID, jID)

	var workerSnap *domain.Worker
	targetRecID := wID
	if targetRecID == "" {
		targetRecID = pj.assignedTo
	}
	if rec, exists := h.workers[targetRecID]; exists {
		now := time.Now().UTC()
		rec.lastSeen = now
		rec.worker.LastHeartbeatAt = now.Format(time.RFC3339Nano)
		rec.worker.Status = StatusOnline
		snap := rec.worker
		workerSnap = &snap
	}
	h.mu.Unlock()

	if workerSnap != nil && h.store != nil {
		_ = h.store.UpsertWorker(ctx, *workerSnap)
	}

	var retErr error
	if strings.TrimSpace(errMsg) != "" {
		retErr = errors.New(strings.TrimSpace(errMsg))
	}
	select {
	case pj.doneCh <- remoteOutcome{result: result, err: retErr}:
	default:
	}
	return nil
}

// Health marks stale remote workers OFFLINE and returns the merged worker list.
func (h *RemoteWorkerHub) Health(ctx context.Context) []domain.Worker {
	if ctx == nil {
		ctx = context.Background()
	}
	h.MarkStaleOffline(ctx)

	if h.local != nil {
		return h.local.Health(ctx)
	}
	if h.store != nil {
		list, err := h.store.ListWorkers(ctx)
		if err == nil {
			return list
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]domain.Worker, 0, len(h.workers))
	for _, rec := range h.workers {
		out = append(out, rec.worker)
	}
	return out
}

// MarkStaleOffline transitions remote workers silent past heartbeatTTL to OFFLINE.
func (h *RemoteWorkerHub) MarkStaleOffline(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	h.mu.Lock()
	changed := h.markStaleLocked(time.Now().UTC())
	h.mu.Unlock()

	if h.store != nil {
		for _, w := range changed {
			_ = h.store.UpsertWorker(ctx, w)
		}
	}
}

func (h *RemoteWorkerHub) markStaleLocked(now time.Time) []domain.Worker {
	var changed []domain.Worker
	for id, rec := range h.workers {
		if id == LocalInProcessWorkerID {
			continue
		}
		if rec.worker.Status != StatusOffline && now.Sub(rec.lastSeen) > h.heartbeatTTL {
			rec.worker.Status = StatusOffline
			changed = append(changed, rec.worker)
		}
	}
	return changed
}

func (h *RemoteWorkerHub) resolveRequiredCapabilities(req executor.ChainRequest) []string {
	var caps []string
	if h.cfg != nil {
		if prof, ok := h.cfg.RuntimeProfiles.Profiles[req.ProfileID]; ok {
			if strings.TrimSpace(prof.Executor) != "" {
				caps = append(caps, prof.Executor)
			}
		}
	}
	if req.ExtraContext != nil {
		switch raw := req.ExtraContext["required_capabilities"].(type) {
		case []string:
			caps = append(caps, raw...)
		case []any:
			for _, item := range raw {
				if s, ok := item.(string); ok {
					caps = append(caps, s)
				}
			}
		case string:
			caps = append(caps, raw)
		}
	}
	caps = normalizeCaps(caps)
	if len(caps) == 0 && strings.TrimSpace(req.ProfileID) != "" {
		caps = []string{strings.ToLower(strings.TrimSpace(req.ProfileID))}
	}
	return caps
}

func (h *RemoteWorkerHub) findMatchingWorkerLocked(targetWorkerID string, requiredCaps []string) string {
	if targetWorkerID != "" {
		rec, ok := h.workers[targetWorkerID]
		if !ok || rec.worker.Status == StatusOffline {
			return ""
		}
		return targetWorkerID
	}
	var fallbackBusy string
	for id, rec := range h.workers {
		if id == LocalInProcessWorkerID || rec.worker.Status == StatusOffline {
			continue
		}
		if workerMatchesCaps(rec.worker, requiredCaps) {
			if rec.worker.Status == StatusOnline {
				return id
			}
			if fallbackBusy == "" {
				fallbackBusy = id
			}
		}
	}
	return fallbackBusy
}

func (h *RemoteWorkerHub) findQueuedJobForWorkerLocked(w domain.Worker) int {
	for i, pj := range h.queue {
		if pj.targetWorkerID != "" {
			if pj.targetWorkerID == w.ID {
				return i
			}
			continue
		}
		if workerMatchesCaps(w, pj.requiredCaps) {
			return i
		}
	}
	return -1
}

func workerMatchesCaps(w domain.Worker, requiredCaps []string) bool {
	if len(requiredCaps) == 0 {
		return true
	}
	capSet := make(map[string]bool, len(w.Capabilities))
	for _, c := range w.Capabilities {
		norm := strings.ToLower(strings.TrimSpace(c))
		if norm == "*" || norm == "all" {
			return true
		}
		capSet[norm] = true
	}
	for _, reqCap := range requiredCaps {
		if capSet[strings.ToLower(strings.TrimSpace(reqCap))] {
			return true
		}
	}
	return false
}

func (h *RemoteWorkerHub) buildRemoteJob(ctx context.Context, req executor.ChainRequest, targetID string) (RemoteJob, error) {
	ev := req.Evidence
	if len(ev) == 0 && h.store != nil && req.Room.ID != "" {
		if loaded, err := h.store.ListEvidence(ctx, req.Room.ID); err == nil {
			ev = loaded
		}
	}
	var artifacts []domain.Artifact
	if h.store != nil && req.Room.ID != "" {
		if loaded, err := h.store.ListArtifacts(ctx, req.Room.ID); err == nil {
			artifacts = loaded
		}
	}
	var rp config.RuntimeProfilesConfig
	if h.cfg != nil {
		rp = h.cfg.RuntimeProfiles
	}
	reqCopy := req
	reqCopy.OnDelta = nil
	reqCopy.OnEvent = nil
	if len(reqCopy.Evidence) == 0 && len(ev) > 0 {
		reqCopy.Evidence = ev
	}
	return RemoteJob{
		JobID:           domain.NewID("job"),
		WorkerID:        targetID,
		CreatedAt:       domain.NowRFC3339(),
		ChainRequest:    reqCopy,
		Evidence:        ev,
		Artifacts:       artifacts,
		RuntimeProfiles: rp,
	}, nil
}

func (h *RemoteWorkerHub) persistRemoteAttempts(ctx context.Context, req executor.ChainRequest, workerID string, res executor.ChainResult) {
	if h.store == nil || req.StageExecID == "" {
		return
	}
	history := res.AttemptHistory
	if len(history) == 0 && res.Attempt.ID != "" {
		history = []domain.ExecutionAttempt{res.Attempt}
	}
	for _, ea := range history {
		if ea.ID == "" {
			ea.ID = domain.NewID("att")
		}
		if ea.StageExecID == "" {
			ea.StageExecID = req.StageExecID
		}
		if ea.RunID == "" {
			ea.RunID = req.RunID
		}
		if ea.RoomID == "" {
			ea.RoomID = req.Room.ID
		}
		if workerID != "" {
			ea.WorkerID = workerID
		}
		if ea.Status == "" {
			ea.Status = domain.AttemptSucceeded
		}
		_ = h.store.CreateAttempt(ctx, &ea)
	}
}

func (h *RemoteWorkerHub) removeJobLocked(jobID string) {
	delete(h.inflight, jobID)
	delete(h.jobsByID, jobID)
	for i, pj := range h.queue {
		if pj.job.JobID == jobID {
			h.queue = append(h.queue[:i], h.queue[i+1:]...)
			break
		}
	}
}

func (h *RemoteWorkerHub) broadcastLocked() {
	close(h.waitCh)
	h.waitCh = make(chan struct{})
}

// RegisterHTTPRoutes mounts worker register, heartbeat, list, poll, and result endpoints on mux.
func (h *RemoteWorkerHub) RegisterHTTPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/workers/register", h.HandleRegister)
	mux.HandleFunc("POST /api/workers/heartbeat", h.HandleHeartbeat)
	mux.HandleFunc("GET /api/workers/list", h.HandleList)
	mux.HandleFunc("POST /api/workers/{id}/poll", h.HandlePoll)
	mux.HandleFunc("GET /api/workers/{id}/poll", h.HandlePoll)
	mux.HandleFunc("POST /api/workers/{id}/result", h.HandleResult)
}

func (h *RemoteWorkerHub) verifyOptionalHMAC(r *http.Request, body []byte) bool {
	h.mu.Lock()
	secret := h.hmacSecret
	reqHMAC := h.requireHMAC
	h.mu.Unlock()
	if secret == "" {
		return true
	}
	sig := r.Header.Get(SignatureHeader)
	if sig == "" {
		return !reqHMAC
	}
	return VerifyHMAC(secret, body, sig)
}

// HandleRegister handles POST /api/workers/register.
func (h *RemoteWorkerHub) HandleRegister(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !h.verifyOptionalHMAC(r, body) {
		http.Error(w, "invalid HMAC signature", http.StatusUnauthorized)
		return
	}
	var req RegisterRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	worker := domain.Worker{
		ID:           req.ID,
		DisplayName:  req.DisplayName,
		EndpointURL:  req.EndpointURL,
		Capabilities: req.Capabilities,
		Status:       req.Status,
	}
	if err := h.Register(r.Context(), worker); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "workerId": worker.ID})
}

// HandleHeartbeat handles POST /api/workers/heartbeat.
func (h *RemoteWorkerHub) HandleHeartbeat(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !h.verifyOptionalHMAC(r, body) {
		http.Error(w, "invalid HMAC signature", http.StatusUnauthorized)
		return
	}
	var req HeartbeatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = strings.TrimSpace(req.WorkerID)
	}
	if err := h.Heartbeat(r.Context(), id, req.Status, req.Capabilities); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleList handles GET /api/workers/list.
func (h *RemoteWorkerHub) HandleList(w http.ResponseWriter, r *http.Request) {
	workers := h.Health(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"workers": workers})
}

// HandlePoll handles POST/GET /api/workers/{id}/poll.
func (h *RemoteWorkerHub) HandlePoll(w http.ResponseWriter, r *http.Request) {
	workerID := r.PathValue("id")
	if workerID == "" {
		workerID = extractWorkerIDFromPath(r.URL.Path, "/poll")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body) > 0 && !h.verifyOptionalHMAC(r, body) {
		http.Error(w, "invalid HMAC signature", http.StatusUnauthorized)
		return
	}

	timeout := defaultAgentPollWait
	if q := strings.TrimSpace(r.URL.Query().Get("timeoutMs")); q != "" {
		if ms, err := strconv.ParseInt(q, 10, 64); err == nil && ms >= 0 {
			timeout = time.Duration(ms) * time.Millisecond
		}
	}
	if len(bytes.TrimSpace(body)) > 0 {
		var pr PollRequest
		if json.Unmarshal(body, &pr) == nil && pr.TimeoutMs > 0 {
			timeout = time.Duration(pr.TimeoutMs) * time.Millisecond
		}
	}

	job, ok, err := h.PollJob(r.Context(), workerID, timeout)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// HandleResult handles POST /api/workers/{id}/result.
func (h *RemoteWorkerHub) HandleResult(w http.ResponseWriter, r *http.Request) {
	workerID := r.PathValue("id")
	if workerID == "" {
		workerID = extractWorkerIDFromPath(r.URL.Path, "/result")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !h.verifyOptionalHMAC(r, body) {
		http.Error(w, "invalid HMAC signature", http.StatusUnauthorized)
		return
	}
	var res RemoteJobResult
	if err := json.Unmarshal(body, &res); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.SubmitResult(r.Context(), workerID, res.JobID, res.Result, res.Error); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func extractWorkerIDFromPath(path, suffix string) string {
	trimmed := strings.TrimPrefix(path, "/api/workers/")
	trimmed = strings.TrimSuffix(trimmed, suffix)
	return strings.Trim(trimmed, "/")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WorkerAgentConfig configures the client-side `workmesh worker` daemon.
type WorkerAgentConfig struct {
	ID                string
	DisplayName       string
	ServerURL         string
	Capabilities      []string
	HMACSecret        string
	DataDir           string
	SkillsDir         string
	SelfBinPath       string
	PollTimeout       time.Duration
	HeartbeatInterval time.Duration
	HTTPClient        *http.Client
	ChainFactory      func(cfg *config.Config, wsMgr *executor.WorkspaceManager) *executor.FallbackChain
}

// WorkerAgent polls `<serverURL>/api/workers/{id}/poll`, runs executor.FallbackChain locally,
// and submits results back to `<serverURL>/api/workers/{id}/result`.
type WorkerAgent struct {
	cfg        WorkerAgentConfig
	httpClient *http.Client
	wsMgr      *executor.WorkspaceManager
}

// NewWorkerAgent creates a remote WorkerAgent client daemon.
func NewWorkerAgent(cfg WorkerAgentConfig) *WorkerAgent {
	if strings.TrimSpace(cfg.ID) == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "remote"
		}
		cfg.ID = "wkr_" + host
	}
	if strings.TrimSpace(cfg.DisplayName) == "" {
		cfg.DisplayName = cfg.ID
	}
	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	cfg.Capabilities = normalizeCaps(cfg.Capabilities)
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = defaultAgentPollWait
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = defaultAgentHeartbeat
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = filepath.Join(os.TempDir(), "workmesh-worker", cfg.ID)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.PollTimeout + defaultRemoteHTTPWait}
	}
	return &WorkerAgent{
		cfg:        cfg,
		httpClient: client,
		wsMgr:      executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir),
	}
}

// ID returns the configured worker ID.
func (a *WorkerAgent) ID() string {
	return a.cfg.ID
}

// Register registers this worker daemon on the control-plane server.
func (a *WorkerAgent) Register(ctx context.Context) error {
	payload := RegisterRequest{
		ID:           a.cfg.ID,
		DisplayName:  a.cfg.DisplayName,
		Capabilities: a.cfg.Capabilities,
		Status:       StatusOnline,
	}
	return a.postSignedJSON(ctx, a.cfg.ServerURL+"/api/workers/register", payload, nil)
}

// Heartbeat sends a liveness heartbeat to the control-plane server.
func (a *WorkerAgent) Heartbeat(ctx context.Context, status string) error {
	if strings.TrimSpace(status) == "" {
		status = StatusOnline
	}
	payload := HeartbeatRequest{
		ID:           a.cfg.ID,
		WorkerID:     a.cfg.ID,
		Status:       status,
		Capabilities: a.cfg.Capabilities,
	}
	return a.postSignedJSON(ctx, a.cfg.ServerURL+"/api/workers/heartbeat", payload, nil)
}

// PollOnce polls `<serverURL>/api/workers/{id}/poll` once and returns `(job, true, nil)` when work is assigned.
func (a *WorkerAgent) PollOnce(ctx context.Context) (RemoteJob, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := fmt.Sprintf("%s/api/workers/%s/poll?timeoutMs=%d",
		a.cfg.ServerURL, url.PathEscape(a.cfg.ID), a.cfg.PollTimeout.Milliseconds())
	reqPayload := PollRequest{
		WorkerID:  a.cfg.ID,
		TimeoutMs: a.cfg.PollTimeout.Milliseconds(),
	}
	rawBody, err := json.Marshal(reqPayload)
	if err != nil {
		return RemoteJob{}, false, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return RemoteJob{}, false, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if a.cfg.HMACSecret != "" {
		httpReq.Header.Set(SignatureHeader, SignHMAC(a.cfg.HMACSecret, rawBody))
	}

	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return RemoteJob{}, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		return RemoteJob{}, false, nil
	}
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return RemoteJob{}, false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RemoteJob{}, false, fmt.Errorf("poll http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if len(bytes.TrimSpace(respBytes)) == 0 {
		return RemoteJob{}, false, nil
	}
	var job RemoteJob
	if err := json.Unmarshal(respBytes, &job); err != nil {
		return RemoteJob{}, false, fmt.Errorf("decode polled job: %w", err)
	}
	if strings.TrimSpace(job.JobID) == "" {
		return RemoteJob{}, false, nil
	}
	return job, true, nil
}

// ExecuteJob executes a RemoteJob locally via executor.FallbackChain.
func (a *WorkerAgent) ExecuteJob(ctx context.Context, job RemoteJob) (executor.ChainResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := &config.Config{
		DataDir:         a.cfg.DataDir,
		SkillsDir:       a.cfg.SkillsDir,
		SelfBinPath:     a.cfg.SelfBinPath,
		RuntimeProfiles: job.RuntimeProfiles,
	}
	var chain *executor.FallbackChain
	if a.cfg.ChainFactory != nil {
		chain = a.cfg.ChainFactory(cfg, a.wsMgr)
	} else {
		chain = executor.NewFallbackChain(cfg, nil, a.wsMgr, nil)
	}

	req := job.ChainRequest
	req.WorkerID = a.cfg.ID
	if len(req.Evidence) == 0 && len(job.Evidence) > 0 {
		req.Evidence = job.Evidence
	}
	if req.ServerURL == "" {
		req.ServerURL = a.cfg.ServerURL
	}
	if len(job.Artifacts) > 0 {
		if req.Inputs == nil {
			req.Inputs = make(map[string]string, len(job.Artifacts))
		}
		for _, art := range job.Artifacts {
			key := "artifact_" + art.ArtifactKey + ".md"
			if _, exists := req.Inputs[key]; !exists {
				req.Inputs[key] = art.ContentMD
			}
		}
	}
	return chain.Execute(ctx, req)
}

// SubmitResult posts a completed RemoteJobResult back to `<serverURL>/api/workers/{id}/result`.
func (a *WorkerAgent) SubmitResult(ctx context.Context, jobID string, res executor.ChainResult, execErr error) error {
	payload := RemoteJobResult{
		JobID:    jobID,
		WorkerID: a.cfg.ID,
		Result:   res,
	}
	if execErr != nil {
		payload.Error = execErr.Error()
	}
	endpoint := fmt.Sprintf("%s/api/workers/%s/result", a.cfg.ServerURL, url.PathEscape(a.cfg.ID))
	return a.postSignedJSON(ctx, endpoint, payload, nil)
}

// RunOnce polls once and, if a job is received, executes it locally and submits the result.
func (a *WorkerAgent) RunOnce(ctx context.Context) (bool, error) {
	job, ok, err := a.PollOnce(ctx)
	if err != nil || !ok {
		return false, err
	}
	res, execErr := a.ExecuteJob(ctx, job)
	if subErr := a.SubmitResult(ctx, job.JobID, res, execErr); subErr != nil {
		return true, fmt.Errorf("submit job %s result: %w", job.JobID, subErr)
	}
	return true, execErr
}

// Run registers the worker, starts periodic heartbeats, and processes jobs until ctx is cancelled.
func (a *WorkerAgent) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.Register(ctx); err != nil {
		return err
	}

	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	go func() {
		ticker := time.NewTicker(a.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				_ = a.Heartbeat(hbCtx, StatusOnline)
			}
		}
	}()

	for {
		if err := ctx.Err(); err != nil {
			_ = a.Heartbeat(context.Background(), StatusOffline)
			return err
		}
		_, err := a.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
				_ = a.Heartbeat(context.Background(), StatusOffline)
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
}

func (a *WorkerAgent) postSignedJSON(ctx context.Context, endpoint string, payload any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.cfg.HMACSecret != "" {
		req.Header.Set(SignatureHeader, SignHMAC(a.cfg.HMACSecret, raw))
	}

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("http %d from %s: %s", resp.StatusCode, endpoint, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		return json.Unmarshal(respBytes, out)
	}
	return nil
}
