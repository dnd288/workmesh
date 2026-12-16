package worker

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/store"
)

var defaultLocalCapabilities = []string{
	"local", "api", "claude", "agy", "opencode", "codex", "pi", "muse", "omp",
}

// InProcessWorker executes execution attempts locally in-process via executor.FallbackChain
// and registers itself in SQLite (`wkr_local_inprocess`, ONLINE).
type InProcessWorker struct {
	chain       *executor.FallbackChain
	store       *store.Store
	workerID    string
	displayName string

	mu           sync.RWMutex
	capabilities []string
}

// NewInProcessWorker constructs an InProcessWorker and immediately registers it in st if non-nil.
func NewInProcessWorker(chain *executor.FallbackChain, st *store.Store, capabilities ...string) *InProcessWorker {
	caps := normalizeCaps(capabilities)
	if len(caps) == 0 {
		caps = append([]string(nil), defaultLocalCapabilities...)
	}
	w := &InProcessWorker{
		chain:        chain,
		store:        st,
		workerID:     LocalInProcessWorkerID,
		displayName:  "Local In-Process Worker",
		capabilities: caps,
	}
	_ = w.Register(context.Background())
	return w
}

// SetCapabilities updates the advertised capabilities of the in-process worker.
func (w *InProcessWorker) SetCapabilities(capabilities []string) {
	w.mu.Lock()
	caps := normalizeCaps(capabilities)
	if len(caps) == 0 {
		caps = append([]string(nil), defaultLocalCapabilities...)
	}
	w.capabilities = caps
	w.mu.Unlock()
	_ = w.Register(context.Background())
}

// Register upserts `wkr_local_inprocess` as ONLINE in the workers table.
func (w *InProcessWorker) Register(ctx context.Context) error {
	if w == nil || w.store == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return w.store.UpsertWorker(ctx, w.snapshot())
}

// DispatchAttempt delegates execution directly to executor.FallbackChain.
func (w *InProcessWorker) DispatchAttempt(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
	if w == nil || w.chain == nil {
		return executor.ChainResult{}, fmt.Errorf("in-process worker requires a configured FallbackChain")
	}
	if strings.TrimSpace(req.WorkerID) == "" || strings.TrimSpace(req.WorkerID) == "local" {
		req.WorkerID = w.workerID
	}
	return w.chain.Execute(ctx, req)
}

// Health refreshes `wkr_local_inprocess` heartbeat and returns known workers.
func (w *InProcessWorker) Health(ctx context.Context) []domain.Worker {
	if ctx == nil {
		ctx = context.Background()
	}
	self := w.snapshot()
	if w.store == nil {
		return []domain.Worker{self}
	}
	_ = w.store.UpsertWorker(ctx, self)
	list, err := w.store.ListWorkers(ctx)
	if err != nil {
		return []domain.Worker{self}
	}
	return list
}

func (w *InProcessWorker) snapshot() domain.Worker {
	w.mu.RLock()
	caps := append([]string(nil), w.capabilities...)
	w.mu.RUnlock()
	return domain.Worker{
		ID:              w.workerID,
		DisplayName:     w.displayName,
		EndpointURL:     "",
		Capabilities:    caps,
		Status:          StatusOnline,
		LastHeartbeatAt: domain.NowRFC3339(),
	}
}

func normalizeCaps(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		for _, part := range strings.Split(raw, ",") {
			c := strings.ToLower(strings.TrimSpace(part))
			if c == "" || seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}
