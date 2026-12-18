package server

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"workmesh/internal/domain"
	"workmesh/internal/telemetry"
)

type statusCapturingWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCapturingWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCapturingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusCapturingWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (s *Server) withOperationalLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		sw := &statusCapturingWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)

		if sw.status >= 500 && s.logger != nil {
			s.logger.Error("http.request.error",
				"method", r.Method,
				"path", r.URL.Path,
				"status", sw.status,
				"duration_ms", time.Since(started).Milliseconds(),
			)
		}
	})
}

func (s *Server) traceFileStore() *telemetry.TraceFileStore {
	if s.tracer != nil && s.tracer.FileStore() != nil {
		return s.tracer.FileStore()
	}
	cfg := s.snapshotConfig()
	dataDir := "data"
	if cfg != nil && strings.TrimSpace(cfg.DataDir) != "" {
		dataDir = cfg.DataDir
	}
	return telemetry.NewTraceFileStore(filepath.Join(dataDir, "traces"), telemetry.NewRedactor(cfg.CollectSecrets()...))
}

func (s *Server) resolveRoomRun(r *http.Request) (domain.Room, domain.Run, bool) {
	roomID := strings.TrimSpace(r.PathValue("id"))
	runID := strings.TrimSpace(r.PathValue("runId"))
	room, err := s.store.GetRoom(r.Context(), roomID)
	if err != nil {
		return domain.Room{}, domain.Run{}, false
	}
	if strings.EqualFold(runID, "latest") || runID == "" {
		run, rerr := s.store.GetLatestRunByRoom(r.Context(), roomID)
		if rerr != nil {
			return room, domain.Run{}, false
		}
		return room, run, true
	}
	run, err := s.store.GetRun(r.Context(), runID)
	if err != nil || run.RoomID != roomID {
		return room, domain.Run{}, false
	}
	return room, run, true
}

func (s *Server) handleGetRunTrace(w http.ResponseWriter, r *http.Request) {
	roomID := strings.TrimSpace(r.PathValue("id"))
	room, err := s.store.GetRoom(r.Context(), roomID)
	if err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	run, ok := func() (domain.Run, bool) {
		_, rn, found := s.resolveRoomRun(r)
		return rn, found
	}()
	if !ok {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	spans, err := s.store.ListTraceSpansByRun(r.Context(), run.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	analysis := telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)
	writeJSON(w, http.StatusOK, map[string]any{
		"run":      run,
		"spans":    spans,
		"analysis": analysis,
	})
}

func (s *Server) handleGetTracePayload(w http.ResponseWriter, r *http.Request) {
	_, run, ok := s.resolveRoomRun(r)
	if !ok {
		writeError(w, http.StatusNotFound, "room or run not found")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		if spanID := strings.TrimSpace(r.URL.Query().Get("spanId")); spanID != "" {
			ref = run.ID + "#" + spanID
		}
	}
	if ref == "" {
		writeError(w, http.StatusBadRequest, "ref or spanId query parameter is required")
		return
	}
	if !strings.HasPrefix(ref, run.ID+"#") {
		writeError(w, http.StatusForbidden, "payload ref does not belong to requested run")
		return
	}
	payload, err := s.traceFileStore().ReadPayload(ref)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payload": payload})
}

func (s *Server) handleAnalyzeRunTrace(w http.ResponseWriter, r *http.Request) {
	room, run, ok := s.resolveRoomRun(r)
	if !ok {
		writeError(w, http.StatusNotFound, "room or run not found")
		return
	}
	spans, err := s.store.ListTraceSpansByRun(r.Context(), run.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	analysis := telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)
	writeJSON(w, http.StatusOK, map[string]any{"analysis": analysis})
}

func (s *Server) handleExportRunTrace(w http.ResponseWriter, r *http.Request) {
	room, run, ok := s.resolveRoomRun(r)
	if !ok {
		writeError(w, http.StatusNotFound, "room or run not found")
		return
	}
	spans, err := s.store.ListTraceSpansByRun(r.Context(), run.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}

	switch format {
	case "jsonl":
		raw, err := s.traceFileStore().ReadRunJSONLRaw(run.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trace-%s.jsonl"`, run.ID))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)

	case "chrome":
		raw, err := telemetry.ExportChromeTrace(run, spans)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="chrome-trace-%s.json"`, run.ID))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)

	case "json":
		analysis := telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans)
		payloads, _ := s.traceFileStore().ReadRunPayloads(run.ID)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trace-%s.json"`, run.ID))
		writeJSON(w, http.StatusOK, map[string]any{
			"run":      run,
			"spans":    spans,
			"analysis": analysis,
			"payloads": payloads,
		})

	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported export format %q (expected json|jsonl|chrome)", format))
	}
}

func (s *Server) handleCompareRoomTraces(w http.ResponseWriter, r *http.Request) {
	roomID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}
	runA := strings.TrimSpace(r.URL.Query().Get("runA"))
	runB := strings.TrimSpace(r.URL.Query().Get("runB"))
	if runA == "" || runB == "" {
		writeError(w, http.StatusBadRequest, "runA and runB query parameters are required")
		return
	}
	s.serveTraceComparison(w, r, runA, runB)
}

func (s *Server) handleCompareTracesGlobal(w http.ResponseWriter, r *http.Request) {
	runA := strings.TrimSpace(r.URL.Query().Get("runA"))
	runB := strings.TrimSpace(r.URL.Query().Get("runB"))
	if runA == "" || runB == "" {
		writeError(w, http.StatusBadRequest, "runA and runB query parameters are required")
		return
	}
	s.serveTraceComparison(w, r, runA, runB)
}

func (s *Server) serveTraceComparison(w http.ResponseWriter, r *http.Request, runAID, runBID string) {
	loadAnalysis := func(runID string) (domain.TraceAnalysis, error) {
		run, err := s.store.GetRun(r.Context(), runID)
		if err != nil {
			return domain.TraceAnalysis{}, err
		}
		room, _ := s.store.GetRoom(r.Context(), run.RoomID)
		spans, err := s.store.ListTraceSpansByRun(r.Context(), run.ID)
		if err != nil {
			return domain.TraceAnalysis{}, err
		}
		return telemetry.AnalyzeRunTrace(run, room.PlaybookID, spans), nil
	}

	anA, err := loadAnalysis(runAID)
	if err != nil {
		writeStoreErr(w, err, "runA")
		return
	}
	anB, err := loadAnalysis(runBID)
	if err != nil {
		writeStoreErr(w, err, "runB")
		return
	}
	cmp := telemetry.CompareRunTraces(anA, anB)
	writeJSON(w, http.StatusOK, map[string]any{"comparison": cmp})
}
