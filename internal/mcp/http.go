package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"workmesh/internal/domain"
)

const maxHTTPBodyBytes = 4 << 20 // 4 MiB

// ServeHTTP exposes the MCP Server over Streamable HTTP (POST /mcp).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, Mcp-Session-Id")
	w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
		// Handled below.
	default:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "method not allowed; use POST /mcp", http.StatusMethodNotAllowed)
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxHTTPBodyBytes+1))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	if len(raw) > maxHTTPBodyBytes {
		http.Error(w, "MCP request exceeds 4 MiB limit", http.StatusRequestEntityTooLarge)
		return
	}

	sessionID := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if sessionID == "" {
		sessionID = domain.NewID("mcpsess")
	}
	w.Header().Set("Mcp-Session-Id", sessionID)

	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		respBytes, _ := marshalError(json.RawMessage("null"), -32600, "Invalid Request: empty body")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(append(respBytes, '\n'))
		return
	}

	// JSON-RPC 2.0 batch array support
	if strings.HasPrefix(trimmed, "[") {
		var items []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			respBytes, _ := marshalError(json.RawMessage("null"), -32700, "Parse error: "+err.Error())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(append(respBytes, '\n'))
			return
		}
		if len(items) == 0 {
			respBytes, _ := marshalError(json.RawMessage("null"), -32600, "Invalid Request: empty batch")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(append(respBytes, '\n'))
			return
		}
		resps := make([]json.RawMessage, 0, len(items))
		for _, item := range items {
			rb, hasResp := s.HandleRequest(r.Context(), item)
			if hasResp {
				resps = append(resps, json.RawMessage(rb))
			}
		}
		if len(resps) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		out, _ := json.Marshal(resps)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(append(out, '\n'))
		return
	}

	respBytes, hasResp := s.HandleRequest(r.Context(), []byte(trimmed))
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(respBytes, '\n'))
}
