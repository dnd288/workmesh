package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
)

const (
	// ProtocolVersion is the MCP stdio JSON-RPC 2.0 protocol version.
	ProtocolVersion = "2024-11-05"
	serverName      = "workmesh-mcp"
	serverVersion   = "0.1.0"
)

// ServerOptions configures an MCP Server instance for stdio or HTTP transport.
type ServerOptions struct {
	Store         *store.Store
	GetConfig     func() *config.Config
	ProfilesPath  string
	PlaybooksDir  string
	SkillsDir     string
	AgentsDir     string
	TracesDir     string
	ServerURL     string
	HostSkillDirs []string
	OnReload      func(ctx context.Context) error
	OnCreateRoom          func(ctx context.Context, payload map[string]any) (any, error)
	OnStartRun            func(ctx context.Context, roomID string, stageID, triggerPrompt string) (any, error)
	OnUpdateSharedContext func(ctx context.Context, roomID, updatedBy, summary string, data domain.SharedContextData) (domain.SharedContextSnapshot, error)
	ListCLIModels         func(ctx context.Context, executor string) any
}

// Server implements a Model Context Protocol (MCP) JSON-RPC 2.0
// server backed by Workmesh's SQLite store and Playbook/Agent/Skill Studio.
type Server struct {
	store *store.Store
	opts  ServerOptions
	outMu sync.Mutex
}

// NewServer constructs an MCP Server backed by st.
func NewServer(st *store.Store) *Server {
	return NewServerWithOptions(ServerOptions{Store: st})
}

// NewServerWithOptions constructs a full Workmesh Studio & Control-Plane MCP Server.
func NewServerWithOptions(opts ServerOptions) *Server {
	return &Server{
		store: opts.Store,
		opts:  opts,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type toolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type resourceSpec struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

type resourceContent struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text"`
}

// ServeStdio runs the MCP JSON-RPC 2.0 loop on os.Stdin and os.Stdout.
func (s *Server) ServeStdio(ctx context.Context) error {
	return s.Serve(ctx, os.Stdin, os.Stdout)
}

// Serve reads newline-delimited JSON-RPC 2.0 messages from in and writes
// responses to out until EOF or context cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 64*1024)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				respBytes, hasResp := s.HandleRequest(ctx, []byte(trimmed))
				if hasResp {
					s.outMu.Lock()
					_, werr := out.Write(append(respBytes, '\n'))
					s.outMu.Unlock()
					if werr != nil {
						return fmt.Errorf("write MCP response: %w", werr)
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read MCP request: %w", err)
		}
	}
}

// HandleRequest processes one raw JSON-RPC 2.0 request or notification.
// Notifications (requests without an id) return (_, false).
func (s *Server) HandleRequest(ctx context.Context, raw []byte) ([]byte, bool) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		b, _ := json.Marshal(rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: -32700, Message: "Parse error: " + err.Error()},
		})
		return b, true
	}

	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		if isNotification {
			return nil, false
		}
		return marshalError(req.ID, -32600, "Invalid Request: jsonrpc must be 2.0")
	}

	switch req.Method {
	case "initialize":
		res := map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"subscribe": false, "listChanged": false},
				"prompts":   map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    serverName,
				"version": serverVersion,
			},
		}
		return marshalResult(req.ID, res)

	case "prompts/list":
		return marshalResult(req.ID, map[string]any{"prompts": s.promptSpecs()})

	case "prompts/get":
		var params struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return marshalError(req.ID, -32602, "Invalid params: name is required")
		}
		res, rpcErr := s.getPrompt(strings.TrimSpace(params.Name), params.Arguments)
		if rpcErr != nil {
			return marshalError(req.ID, rpcErr.Code, rpcErr.Message)
		}
		return marshalResult(req.ID, res)

	case "notifications/initialized", "initialized", "notifications/cancelled":
		if isNotification {
			return nil, false
		}
		return marshalResult(req.ID, map[string]any{})

	case "ping":
		return marshalResult(req.ID, map[string]any{})

	case "tools/list":
		return marshalResult(req.ID, map[string]any{"tools": s.toolSpecs()})

	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return marshalError(req.ID, -32602, "Invalid params: "+err.Error())
		}
		res, rpcErr := s.dispatchTool(ctx, params.Name, params.Arguments)
		if rpcErr != nil {
			return marshalError(req.ID, rpcErr.Code, rpcErr.Message)
		}
		return marshalResult(req.ID, res)

	case "resources/list":
		resources, err := s.listResources(ctx)
		if err != nil {
			return marshalError(req.ID, -32603, err.Error())
		}
		return marshalResult(req.ID, map[string]any{"resources": resources})

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.URI) == "" {
			return marshalError(req.ID, -32602, "Invalid params: uri is required")
		}
		contents, rpcErr := s.readResource(ctx, params.URI)
		if rpcErr != nil {
			return marshalError(req.ID, rpcErr.Code, rpcErr.Message)
		}
		return marshalResult(req.ID, map[string]any{"contents": contents})

	default:
		if isNotification {
			return nil, false
		}
		return marshalError(req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method))
	}
}

func marshalResult(id json.RawMessage, res any) ([]byte, bool) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  res,
	})
	return b, true
}

func marshalError(id json.RawMessage, code int, msg string) ([]byte, bool) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
	return b, true
}

func (s *Server) toolSpecs() []toolSpec {
	specs := []toolSpec{
		{
			Name:        "workmesh_list_rooms",
			Description: "List Workmesh rooms, optionally filtered by status, playbookId, or parentRoomId.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status":       map[string]any{"type": "string", "description": "Optional room status filter (INTAKE, RUNNING, WAITING_HITL, APPROVED, MERGED, FAILED)."},
					"playbookId":   map[string]any{"type": "string", "description": "Optional playbook ID filter."},
					"parentRoomId": map[string]any{"type": "string", "description": "Optional batch parent room ID filter."},
				},
			},
		},
		{
			Name:        "workmesh_get_room",
			Description: "Get complete Workmesh room state including childRooms, actors, evidence, runs, executions, attempts, messages, artifacts, debateFindings, and hitlDecisions.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId"},
				"properties": map[string]any{
					"roomId": map[string]any{"type": "string", "description": "Target room ID."},
				},
			},
		},
		{
			Name:        "workmesh_list_evidence",
			Description: "List all evidence items in a room's immutable EvidencePack (evKey, sourceKind, title, sha256, byte length).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId"},
				"properties": map[string]any{
					"roomId": map[string]any{"type": "string", "description": "Target room ID."},
				},
			},
		},
		{
			Name:        "workmesh_read_evidence",
			Description: "Read the full contentText and metadata of a specific evidence item by evKey (e.g. ev:crm_deal or ev:repo_canon).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId", "evKey"},
				"properties": map[string]any{
					"roomId": map[string]any{"type": "string", "description": "Target room ID."},
					"evKey":  map[string]any{"type": "string", "description": "Evidence key, e.g. ev:crm_deal."},
				},
			},
		},
		{
			Name:        "workmesh_post_message",
			Description: "Post a message into a Workmesh room feed with optional @mentions.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId", "summaryMd"},
				"properties": map[string]any{
					"roomId":      map[string]any{"type": "string"},
					"summaryMd":   map[string]any{"type": "string"},
					"runId":       map[string]any{"type": "string"},
					"stageExecId": map[string]any{"type": "string"},
					"actorSlug":   map[string]any{"type": "string", "description": "Actor slug (defaults to workmesh)."},
					"authorBadge": map[string]any{"type": "string"},
					"mentions":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Name:        "workmesh_add_finding",
			Description: "Record a structured DebateFinding against an artifact in a room.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId", "artifactKey", "severity", "title", "critiqueMd"},
				"properties": map[string]any{
					"roomId":          map[string]any{"type": "string"},
					"runId":           map[string]any{"type": "string"},
					"artifactKey":     map[string]any{"type": "string"},
					"artifactVersion": map[string]any{"type": "integer"},
					"raisedByRole":    map[string]any{"type": "string"},
					"raisedByModel":   map[string]any{"type": "string"},
					"targetRole":      map[string]any{"type": "string"},
					"targetModel":     map[string]any{"type": "string"},
					"severity":        map[string]any{"type": "string", "enum": []string{"HALLUCINATION", "MUST_FIX", "RISK", "JUDGMENT_CALL"}},
					"title":           map[string]any{"type": "string"},
					"critiqueMd":      map[string]any{"type": "string"},
					"evidenceKeys":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"optionALabel":    map[string]any{"type": "string"},
					"optionBLabel":    map[string]any{"type": "string"},
					"status":          map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_write_artifact",
			Description: "Write the next versioned Markdown artifact in a Workmesh room.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"roomId", "artifactKey", "title", "contentMd"},
				"properties": map[string]any{
					"roomId":          map[string]any{"type": "string"},
					"runId":           map[string]any{"type": "string"},
					"artifactKey":     map[string]any{"type": "string"},
					"title":           map[string]any{"type": "string"},
					"format":          map[string]any{"type": "string"},
					"contentMd":       map[string]any{"type": "string"},
					"baseEvKey":       map[string]any{"type": "string"},
					"gitSha":          map[string]any{"type": "string"},
					"producedByActor": map[string]any{"type": "string"},
					"changeNote":      map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_resolve_finding",
			Description: "Update status and resolution metadata on an existing DebateFinding.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"findingId", "status"},
				"properties": map[string]any{
					"findingId":     map[string]any{"type": "string"},
					"status":        map[string]any{"type": "string", "enum": []string{"OPEN", "FIXED", "REJECTED_WITH_REASON", "NEEDS_HITL", "RESOLVED_BY_HITL"}},
					"resolvedInVer": map[string]any{"type": "integer"},
					"note":          map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "workmesh_get_model_roi",
			Description: "Query the v_model_friction_roi analytics matrix across rooms, optionally filtered by playbookId.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"playbookId": map[string]any{"type": "string", "description": "Optional playbook ID filter."},
				},
			},
		},
	}
	specs = append(specs, s.studioToolSpecs()...)
	return append(specs, s.traceToolSpecs()...)
}

func (s *Server) dispatchTool(ctx context.Context, name string, rawArgs json.RawMessage) (toolCallResult, *rpcError) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}
	if s.isStudioTool(name) {
		return s.dispatchStudioTool(ctx, name, rawArgs)
	}
	if s.isTraceTool(name) {
		return s.dispatchTraceTool(ctx, name, rawArgs)
	}
	if s.store == nil {
		return toolErr("Workmesh store is not initialized"), nil
	}

	switch name {
	case "workmesh_list_rooms":
		var args struct {
			Status       string `json:"status"`
			PlaybookID   string `json:"playbookId"`
			ParentRoomID string `json:"parentRoomId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		rooms, err := s.store.ListRooms(ctx, args.Status, args.PlaybookID, args.ParentRoomID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(rooms), nil

	case "workmesh_get_room":
		var args struct {
			RoomID string `json:"roomId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId is required"}
		}
		detail, err := s.store.GetRoomDetail(ctx, args.RoomID)
		if err != nil {
			return toolErr(fmt.Sprintf("get room %s: %v", args.RoomID, err)), nil
		}
		return toolJSON(detail), nil

	case "workmesh_list_evidence":
		var args struct {
			RoomID string `json:"roomId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId is required"}
		}
		if _, err := s.store.GetRoom(ctx, args.RoomID); err != nil {
			return toolErr(fmt.Sprintf("room %s not found: %v", args.RoomID, err)), nil
		}
		items, err := s.store.ListEvidence(ctx, args.RoomID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		type evSummary struct {
			ID         string         `json:"id"`
			EvKey      string         `json:"evKey"`
			SourceKind string         `json:"sourceKind"`
			Title      string         `json:"title"`
			SourceURL  string         `json:"sourceUrl,omitempty"`
			SHA256     string         `json:"sha256"`
			Bytes      int            `json:"bytes"`
			Metadata   map[string]any `json:"metadata"`
			CreatedAt  string         `json:"createdAt"`
		}
		summaries := make([]evSummary, 0, len(items))
		for _, it := range items {
			summaries = append(summaries, evSummary{
				ID:         it.ID,
				EvKey:      it.EvKey,
				SourceKind: it.SourceKind,
				Title:      it.Title,
				SourceURL:  it.SourceURL,
				SHA256:     it.SHA256,
				Bytes:      len(it.ContentText),
				Metadata:   it.Metadata,
				CreatedAt:  it.CreatedAt,
			})
		}
		return toolJSON(summaries), nil

	case "workmesh_read_evidence":
		var args struct {
			RoomID string `json:"roomId"`
			EvKey  string `json:"evKey"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" || strings.TrimSpace(args.EvKey) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId and evKey are required"}
		}
		items, err := s.store.ListEvidence(ctx, args.RoomID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		for _, it := range items {
			if it.EvKey == args.EvKey {
				return toolJSON(it), nil
			}
		}
		return toolErr(fmt.Sprintf("evidence %q not found in room %s", args.EvKey, args.RoomID)), nil

	case "workmesh_post_message":
		var args struct {
			RoomID      string   `json:"roomId"`
			RunID       string   `json:"runId"`
			StageExecID string   `json:"stageExecId"`
			ActorSlug   string   `json:"actorSlug"`
			AuthorBadge string   `json:"authorBadge"`
			SummaryMD   string   `json:"summaryMd"`
			Mentions    []string `json:"mentions"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RoomID) == "" || strings.TrimSpace(args.SummaryMD) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId and summaryMd are required"}
		}
		if _, err := s.store.GetRoom(ctx, args.RoomID); err != nil {
			return toolErr(fmt.Sprintf("room %s not found: %v", args.RoomID, err)), nil
		}
		actorID, err := s.resolveActorID(ctx, args.ActorSlug)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		badge := args.AuthorBadge
		if badge == "" {
			badge = "mcp"
		}
		msg := &domain.RoomMessage{
			RoomID:      args.RoomID,
			RunID:       args.RunID,
			StageExecID: args.StageExecID,
			ActorID:     actorID,
			AuthorBadge: badge,
			SummaryMD:   args.SummaryMD,
			Mentions:    args.Mentions,
			CreatedVia:  "mcp",
		}
		if err := s.store.AddMessage(ctx, msg); err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(msg), nil

	case "workmesh_add_finding":
		var args struct {
			RoomID          string   `json:"roomId"`
			RunID           string   `json:"runId"`
			ArtifactKey     string   `json:"artifactKey"`
			ArtifactVersion int      `json:"artifactVersion"`
			RaisedByRole    string   `json:"raisedByRole"`
			RaisedByModel   string   `json:"raisedByModel"`
			TargetRole      string   `json:"targetRole"`
			TargetModel     string   `json:"targetModel"`
			Severity        string   `json:"severity"`
			Title           string   `json:"title"`
			CritiqueMD      string   `json:"critiqueMd"`
			EvidenceKeys    []string `json:"evidenceKeys"`
			OptionALabel    string   `json:"optionALabel"`
			OptionBLabel    string   `json:"optionBLabel"`
			Status          string   `json:"status"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.RoomID) == "" || strings.TrimSpace(args.ArtifactKey) == "" ||
			strings.TrimSpace(args.Title) == "" || strings.TrimSpace(args.CritiqueMD) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId, artifactKey, title, and critiqueMd are required"}
		}
		sev := strings.ToUpper(strings.TrimSpace(args.Severity))
		if !isValidSeverity(sev) {
			return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid severity %q", args.Severity)}
		}
		if _, err := s.store.GetRoom(ctx, args.RoomID); err != nil {
			return toolErr(fmt.Sprintf("room %s not found: %v", args.RoomID, err)), nil
		}
		runID := strings.TrimSpace(args.RunID)
		if runID == "" {
			runID = s.latestRunID(ctx, args.RoomID)
		}
		artVer := args.ArtifactVersion
		if artVer <= 0 {
			if art, err := s.store.GetLatestArtifact(ctx, args.RoomID, args.ArtifactKey); err == nil {
				artVer = art.Version
			} else {
				artVer = 1
			}
		}
		raisedBy := strings.TrimSpace(args.RaisedByRole)
		if raisedBy == "" {
			raisedBy = "mcp_reviewer"
		}
		targetRole := strings.TrimSpace(args.TargetRole)
		if targetRole == "" {
			targetRole = "author"
		}
		status := strings.ToUpper(strings.TrimSpace(args.Status))
		if status == "" {
			status = domain.FindingOpen
		}
		f := &domain.DebateFinding{
			RoomID:          args.RoomID,
			RunID:           runID,
			ArtifactKey:     args.ArtifactKey,
			ArtifactVersion: artVer,
			RaisedByRole:    raisedBy,
			RaisedByModel:   args.RaisedByModel,
			TargetRole:      targetRole,
			TargetModel:     args.TargetModel,
			Severity:        sev,
			Title:           args.Title,
			CritiqueMD:      args.CritiqueMD,
			EvidenceKeys:    args.EvidenceKeys,
			OptionALabel:    args.OptionALabel,
			OptionBLabel:    args.OptionBLabel,
			Status:          status,
		}
		if err := s.store.AddFinding(ctx, f); err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(f), nil

	case "workmesh_write_artifact":
		var args struct {
			RoomID          string `json:"roomId"`
			RunID           string `json:"runId"`
			ArtifactKey     string `json:"artifactKey"`
			Title           string `json:"title"`
			Format          string `json:"format"`
			ContentMD       string `json:"contentMd"`
			BaseEvKey       string `json:"baseEvKey"`
			GitSHA          string `json:"gitSha"`
			ProducedByActor string `json:"producedByActor"`
			ChangeNote      string `json:"changeNote"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.RoomID) == "" || strings.TrimSpace(args.ArtifactKey) == "" ||
			strings.TrimSpace(args.Title) == "" || strings.TrimSpace(args.ContentMD) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "roomId, artifactKey, title, and contentMd are required"}
		}
		if _, err := s.store.GetRoom(ctx, args.RoomID); err != nil {
			return toolErr(fmt.Sprintf("room %s not found: %v", args.RoomID, err)), nil
		}
		runID := strings.TrimSpace(args.RunID)
		if runID == "" {
			runID = s.latestRunID(ctx, args.RoomID)
		}
		actorID, err := s.resolveActorID(ctx, args.ProducedByActor)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		art := &domain.Artifact{
			RoomID:          args.RoomID,
			RunID:           runID,
			ArtifactKey:     args.ArtifactKey,
			Title:           args.Title,
			Format:          args.Format,
			ContentMD:       args.ContentMD,
			BaseEvKey:       args.BaseEvKey,
			GitSHA:          args.GitSHA,
			ProducedByActor: actorID,
			ChangeNote:      args.ChangeNote,
		}
		if err := s.store.SaveArtifactNextVersion(ctx, art); err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(art), nil

	case "workmesh_resolve_finding":
		var args struct {
			FindingID     string `json:"findingId"`
			Status        string `json:"status"`
			ResolvedInVer *int   `json:"resolvedInVer"`
			Note          string `json:"note"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "invalid arguments: " + err.Error()}
		}
		if strings.TrimSpace(args.FindingID) == "" || strings.TrimSpace(args.Status) == "" {
			return toolCallResult{}, &rpcError{Code: -32602, Message: "findingId and status are required"}
		}
		status := strings.ToUpper(strings.TrimSpace(args.Status))
		if !isValidFindingStatus(status) {
			return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("invalid finding status %q", args.Status)}
		}
		var exists string
		if err := s.store.DB().QueryRowContext(ctx, `SELECT id FROM debate_findings WHERE id = ?`, args.FindingID).Scan(&exists); err != nil {
			return toolErr(fmt.Sprintf("finding %s not found", args.FindingID)), nil
		}
		if err := s.store.ResolveFinding(ctx, args.FindingID, status, args.ResolvedInVer, args.Note); err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(map[string]any{
			"findingId":     args.FindingID,
			"status":        status,
			"resolvedInVer": args.ResolvedInVer,
			"note":          args.Note,
			"updated":       true,
		}), nil

	case "workmesh_get_model_roi":
		var args struct {
			PlaybookID string `json:"playbookId"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		rows, err := s.store.QueryModelROI(ctx, args.PlaybookID)
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return toolJSON(rows), nil

	default:
		return toolCallResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", name)}
	}
}

func (s *Server) listResources(ctx context.Context) ([]resourceSpec, error) {
	out := append([]resourceSpec{}, s.studioResources()...)
	if s.store == nil {
		return out, nil
	}
	rooms, err := s.store.ListRooms(ctx, "", "", "")
	if err != nil {
		return nil, err
	}

	out = append(out,
		resourceSpec{
			URI:         "workmesh://rooms",
			Name:        "All Workmesh Rooms",
			Description: "JSON list of all rooms in SQLite.",
			MimeType:    "application/json",
		},
		resourceSpec{
			URI:         "workmesh://analytics/model-roi",
			Name:        "Model Friction & ROI Matrix",
			Description: "Cross-room model ROI analytics from v_model_friction_roi.",
			MimeType:    "application/json",
		},
	)

	for _, r := range rooms {
		out = append(out, resourceSpec{
			URI:         "workmesh://rooms/" + r.ID,
			Name:        fmt.Sprintf("Room %s: %s", r.ID, r.Title),
			Description: fmt.Sprintf("Full RoomDetail JSON (%s, %s)", r.PlaybookID, r.Status),
			MimeType:    "application/json",
		})

		if evs, err := s.store.ListEvidence(ctx, r.ID); err == nil {
			for _, ev := range evs {
				out = append(out, resourceSpec{
					URI:         fmt.Sprintf("workmesh://rooms/%s/evidence/%s", r.ID, url.PathEscape(ev.EvKey)),
					Name:        fmt.Sprintf("[%s] %s", ev.EvKey, ev.Title),
					Description: fmt.Sprintf("Evidence item (%s) in room %s", ev.SourceKind, r.ID),
					MimeType:    "text/markdown",
				})
			}
		}

		if arts, err := s.store.ListArtifacts(ctx, r.ID); err == nil {
			seenKey := map[string]bool{}
			// ListArtifacts orders by artifact_key ASC, version ASC; collect latest per key.
			latestByKey := map[string]domain.Artifact{}
			var keys []string
			for _, a := range arts {
				if !seenKey[a.ArtifactKey] {
					seenKey[a.ArtifactKey] = true
					keys = append(keys, a.ArtifactKey)
				}
				latestByKey[a.ArtifactKey] = a
			}
			for _, k := range keys {
				a := latestByKey[k]
				out = append(out, resourceSpec{
					URI:         fmt.Sprintf("workmesh://rooms/%s/artifacts/%s", r.ID, url.PathEscape(a.ArtifactKey)),
					Name:        fmt.Sprintf("%s v%d: %s", a.ArtifactKey, a.Version, a.Title),
					Description: fmt.Sprintf("Latest artifact %s in room %s", a.ArtifactKey, r.ID),
					MimeType:    "text/markdown",
				})
			}
		}
	}
	return out, nil
}

func (s *Server) readResource(ctx context.Context, rawURI string) ([]resourceContent, *rpcError) {
	if contents, handled, rpcErr := s.readStudioResource(ctx, rawURI); handled {
		return contents, rpcErr
	}
	if s.store == nil {
		return nil, &rpcError{Code: -32603, Message: "Workmesh store is not initialized"}
	}
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "workmesh" {
		return nil, &rpcError{Code: -32602, Message: "invalid workmesh:// URI"}
	}

	// Host holds the root segment ("rooms" or "analytics")
	pathSegs := []string{u.Host}
	for _, seg := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if seg != "" {
			if unesc, err := url.PathUnescape(seg); err == nil {
				pathSegs = append(pathSegs, unesc)
			} else {
				pathSegs = append(pathSegs, seg)
			}
		}
	}

	switch {
	case len(pathSegs) == 1 && pathSegs[0] == "rooms":
		rooms, err := s.store.ListRooms(ctx, "", "", "")
		if err != nil {
			return nil, &rpcError{Code: -32603, Message: err.Error()}
		}
		b, _ := json.MarshalIndent(rooms, "", "  ")
		return []resourceContent{{URI: rawURI, MimeType: "application/json", Text: string(b)}}, nil

	case len(pathSegs) == 2 && pathSegs[0] == "analytics" && pathSegs[1] == "model-roi":
		rows, err := s.store.QueryModelROI(ctx, u.Query().Get("playbookId"))
		if err != nil {
			return nil, &rpcError{Code: -32603, Message: err.Error()}
		}
		b, _ := json.MarshalIndent(rows, "", "  ")
		return []resourceContent{{URI: rawURI, MimeType: "application/json", Text: string(b)}}, nil

	case len(pathSegs) == 2 && pathSegs[0] == "rooms":
		detail, err := s.store.GetRoomDetail(ctx, pathSegs[1])
		if err != nil {
			return nil, &rpcError{Code: -32002, Message: fmt.Sprintf("room %s not found", pathSegs[1])}
		}
		b, _ := json.MarshalIndent(detail, "", "  ")
		return []resourceContent{{URI: rawURI, MimeType: "application/json", Text: string(b)}}, nil

	case len(pathSegs) == 4 && pathSegs[0] == "rooms" && pathSegs[2] == "evidence":
		roomID := pathSegs[1]
		evKey := pathSegs[3]
		items, err := s.store.ListEvidence(ctx, roomID)
		if err != nil {
			return nil, &rpcError{Code: -32603, Message: err.Error()}
		}
		for _, it := range items {
			if it.EvKey == evKey {
				return []resourceContent{{URI: rawURI, MimeType: "text/markdown", Text: it.ContentText}}, nil
			}
		}
		return nil, &rpcError{Code: -32002, Message: fmt.Sprintf("evidence %s not found in room %s", evKey, roomID)}

	case len(pathSegs) == 4 && pathSegs[0] == "rooms" && pathSegs[2] == "artifacts":
		roomID := pathSegs[1]
		artKey := pathSegs[3]
		var (
			art domain.Artifact
			err error
		)
		if vStr := u.Query().Get("version"); vStr != "" {
			v, perr := strconv.Atoi(vStr)
			if perr != nil {
				return nil, &rpcError{Code: -32602, Message: "invalid version query parameter"}
			}
			art, err = s.store.GetArtifactVersion(ctx, roomID, artKey, v)
		} else {
			art, err = s.store.GetLatestArtifact(ctx, roomID, artKey)
		}
		if err != nil {
			return nil, &rpcError{Code: -32002, Message: fmt.Sprintf("artifact %s not found in room %s", artKey, roomID)}
		}
		return []resourceContent{{URI: rawURI, MimeType: "text/markdown", Text: art.ContentMD}}, nil

	default:
		return nil, &rpcError{Code: -32002, Message: "resource not found: " + rawURI}
	}
}

func (s *Server) resolveActorID(ctx context.Context, slugOrID string) (string, error) {
	val := strings.TrimSpace(slugOrID)
	if val == "" {
		if a, err := s.store.GetActorBySlug(ctx, "workmesh"); err == nil {
			return a.ID, nil
		}
		a := domain.Actor{
			ID:          "act_sys_workmesh",
			Kind:        domain.ActorSystem,
			Slug:        "workmesh",
			DisplayName: "Workmesh Runtime",
		}
		if err := s.store.UpsertActor(ctx, a); err != nil {
			return "", err
		}
		return a.ID, nil
	}

	if a, err := s.store.GetActorBySlug(ctx, val); err == nil {
		return a.ID, nil
	}
	if actors, err := s.store.ListActors(ctx); err == nil {
		for _, a := range actors {
			if a.ID == val {
				return a.ID, nil
			}
		}
	}
	a := domain.Actor{
		ID:          domain.NewID("act"),
		Kind:        domain.ActorAgent,
		Slug:        val,
		DisplayName: val,
	}
	if err := s.store.UpsertActor(ctx, a); err != nil {
		return "", fmt.Errorf("register MCP actor %q: %w", val, err)
	}
	return a.ID, nil
}

func (s *Server) latestRunID(ctx context.Context, roomID string) string {
	runs, err := s.store.ListRuns(ctx, roomID)
	if err != nil || len(runs) == 0 {
		return "mcp_manual"
	}
	return runs[len(runs)-1].ID
}

func isValidSeverity(sev string) bool {
	switch sev {
	case domain.SeverityHallucination, domain.SeverityMustFix, domain.SeverityRisk, domain.SeverityJudgmentCall:
		return true
	default:
		return false
	}
}

func isValidFindingStatus(st string) bool {
	switch st {
	case domain.FindingOpen, domain.FindingFixed, domain.FindingRejectedWithReason, domain.FindingNeedsHITL, domain.FindingResolvedByHITL:
		return true
	default:
		return false
	}
}

func toolJSON(v any) toolCallResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErr(err.Error())
	}
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(b)}},
	}
}

func toolErr(msg string) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}
