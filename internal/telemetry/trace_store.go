package telemetry

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"workmesh/internal/domain"
)

const (
	DefaultRetentionAge  = 30 * 24 * time.Hour
	DefaultMaxTraceFiles = 200
)

var ErrTracePayloadNotFound = errors.New("trace payload not found")

// TraceFileStore stores heavy redacted per-span debug payloads as append-only JSONL files
// partitioned per run (<tracesDir>/<runId>.jsonl).
type TraceFileStore struct {
	dir             string
	redactor        *Redactor
	maxPayloadBytes int

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewTraceFileStore constructs a JSONL payload store rooted at dir.
func NewTraceFileStore(dir string, redactor *Redactor) *TraceFileStore {
	if redactor == nil {
		redactor = NewRedactor()
	}
	return &TraceFileStore{
		dir:             strings.TrimSpace(dir),
		redactor:        redactor,
		maxPayloadBytes: DefaultMaxPayloadBytes,
		locks:           make(map[string]*sync.Mutex),
	}
}

func (s *TraceFileStore) SetMaxPayloadBytes(n int) {
	if n > 0 {
		s.maxPayloadBytes = n
	}
}

func isSafeTraceToken(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return !strings.Contains(v, "..")
}

func (s *TraceFileStore) lockFor(runID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lk := s.locks[runID]
	if lk == nil {
		lk = &sync.Mutex{}
		s.locks[runID] = lk
	}
	return lk
}

func (s *TraceFileStore) runFilePath(runID string) (string, error) {
	if s == nil || s.dir == "" {
		return "", fmt.Errorf("trace directory not configured")
	}
	clean := strings.TrimSpace(runID)
	if !isSafeTraceToken(clean) {
		return "", fmt.Errorf("invalid trace runId %q", runID)
	}
	return filepath.Join(s.dir, clean+".jsonl"), nil
}

// AppendPayload redacts, caps, and appends p into <dir>/<runId>.jsonl, returning "<runId>#<spanId>".
func (s *TraceFileStore) AppendPayload(p domain.TracePayload) (string, error) {
	if s == nil || s.dir == "" {
		return "", nil
	}
	path, err := s.runFilePath(p.RunID)
	if err != nil {
		return "", err
	}
	if !isSafeTraceToken(p.SpanID) {
		return "", fmt.Errorf("invalid spanId %q", p.SpanID)
	}
	ref := p.RunID + "#" + p.SpanID
	p.Ref = ref
	if p.Timestamp == "" {
		p.Timestamp = domain.NowRFC3339()
	}
	p = s.redactor.RedactPayload(p, s.maxPayloadBytes)

	line, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("marshal trace payload: %w", err)
	}

	lk := s.lockFor(p.RunID)
	lk.Lock()
	defer lk.Unlock()

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return "", fmt.Errorf("create trace dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", fmt.Errorf("open trace file: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(append(line, '\n')); err != nil {
		return "", fmt.Errorf("write trace line: %w", err)
	}
	return ref, nil
}

// ReadPayload retrieves one span debug payload identified by ref "<runId>#<spanId>".
func (s *TraceFileStore) ReadPayload(ref string) (domain.TracePayload, error) {
	parts := strings.SplitN(strings.TrimSpace(ref), "#", 2)
	if len(parts) != 2 || !isSafeTraceToken(parts[0]) || !isSafeTraceToken(parts[1]) {
		return domain.TracePayload{}, fmt.Errorf("invalid trace payload ref %q", ref)
	}
	runID, spanID := parts[0], parts[1]
	payloads, err := s.ReadRunPayloads(runID)
	if err != nil {
		return domain.TracePayload{}, err
	}
	for _, p := range payloads {
		if p.SpanID == spanID {
			return p, nil
		}
	}
	return domain.TracePayload{}, fmt.Errorf("%w: %s", ErrTracePayloadNotFound, ref)
}

// ReadRunPayloads reads all payload records recorded in <dir>/<runId>.jsonl.
func (s *TraceFileStore) ReadRunPayloads(runID string) ([]domain.TracePayload, error) {
	path, err := s.runFilePath(runID)
	if err != nil {
		return nil, err
	}
	lk := s.lockFor(runID)
	lk.Lock()
	defer lk.Unlock()

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []domain.TracePayload{}, nil
		}
		return nil, err
	}
	defer f.Close()

	var out []domain.TracePayload
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var p domain.TracePayload
		if json.Unmarshal([]byte(line), &p) == nil {
			out = append(out, p)
		}
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("scan trace file: %w", err)
	}
	return out, nil
}

// ReadRunJSONLRaw returns the raw JSONL bytes of a run trace file (already scrubbed on write).
func (s *TraceFileStore) ReadRunJSONLRaw(runID string) ([]byte, error) {
	path, err := s.runFilePath(runID)
	if err != nil {
		return nil, err
	}
	lk := s.lockFor(runID)
	lk.Lock()
	defer lk.Unlock()

	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []byte{}, nil
		}
		return nil, err
	}
	return b, nil
}

// Prune removes trace JSONL files older than maxAge or exceeding maxFiles (keeps newest files).
func (s *TraceFileStore) Prune(maxAge time.Duration, maxFiles int) (int, error) {
	if s == nil || s.dir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	type fileMeta struct {
		path    string
		modTime time.Time
	}
	var metas []fileMeta
	cutoff := time.Now().Add(-maxAge)
	removed := 0

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(s.dir, e.Name())
		if maxAge > 0 && info.ModTime().Before(cutoff) {
			if os.Remove(full) == nil {
				removed++
				continue
			}
		}
		metas = append(metas, fileMeta{path: full, modTime: info.ModTime()})
	}

	if maxFiles > 0 && len(metas) > maxFiles {
		sort.Slice(metas, func(i, j int) bool {
			return metas[i].modTime.After(metas[j].modTime)
		})
		for _, m := range metas[maxFiles:] {
			if os.Remove(m.path) == nil {
				removed++
			}
		}
	}
	return removed, nil
}
