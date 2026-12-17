package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"workmesh/internal/adapter"
	"workmesh/internal/domain"
	"workmesh/internal/runtime"
)

func (s *Server) handleMeworkWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}

	cfg := s.snapshotConfig()
	secret := firstNonEmpty(cfg.MeworkSecret, cfg.HMACSecret)
	sig := strings.TrimSpace(r.Header.Get("X-Workmesh-Signature"))
	if sig == "" {
		writeError(w, http.StatusUnauthorized, "missing X-Workmesh-Signature header")
		return
	}
	if !adapter.VerifyHMAC(secret, body, sig) {
		writeError(w, http.StatusForbidden, "invalid X-Workmesh-Signature")
		return
	}

	var payload struct {
		Event          string                 `json:"event"`
		Action         string                 `json:"action"`
		JobID          string                 `json:"jobId"`
		JobIDSnake     string                 `json:"job_id"`
		RoomID         string                 `json:"roomId"`
		RoomIDSnake    string                 `json:"room_id"`
		PlaybookID     string                 `json:"playbookId"`
		PlaybookSnake  string                 `json:"playbook_id"`
		DealID         string                 `json:"dealId"`
		DealIDSnake    string                 `json:"deal_id"`
		ExternalRefID  string                 `json:"externalRefId"`
		ID             string                 `json:"id"`
		Title          string                 `json:"title"`
		DealType       string                 `json:"dealType"`
		Kind           string                 `json:"kind"`
		ChannelID      string                 `json:"channelId"`
		ChannelSnake   string                 `json:"channel_id"`
		ApprovedBy     string                 `json:"approvedBy"`
		ApprovedSnake  string                 `json:"approved_by"`
		Note           string                 `json:"note"`
		Actions        []string               `json:"actions"`
		AutoStart      bool                   `json:"autoStart"`
		MezonMessages  []adapter.MezonMessage `json:"mezonMessages"`
		Data           map[string]any         `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	action := strings.ToLower(strings.TrimSpace(payload.Action))
	event := strings.ToLower(strings.TrimSpace(payload.Event))
	roomID := firstNonEmpty(payload.RoomID, payload.RoomIDSnake, strVal(payload.Data, "roomId"), strVal(payload.Data, "room_id"))
	jobID := firstNonEmpty(payload.JobID, payload.JobIDSnake, strVal(payload.Data, "jobId"))
	if roomID == "" && strings.HasPrefix(jobID, "wm_") {
		roomID = strings.TrimPrefix(jobID, "wm_")
	}

	switch {
	case action == "workmesh_approve" || event == "workmesh_approve":
		if roomID == "" {
			writeError(w, http.StatusBadRequest, "roomId is required for workmesh_approve")
			return
		}
		note := strings.TrimSpace(payload.Note)
		approver := firstNonEmpty(payload.ApprovedBy, payload.ApprovedSnake)
		if note == "" {
			if approver != "" {
				note = fmt.Sprintf("Approved via Mework by %s", approver)
			} else {
				note = "Approved via Mework webhook"
			}
		}
		actions := payload.Actions
		if len(actions) == 0 {
			if room, err := s.store.GetRoom(r.Context(), roomID); err == nil {
				if pb, ok := s.getPlaybook(room.PlaybookID); ok {
					for _, stg := range pb.Stages {
						if stg.Kind == "hitl_gate" && len(stg.RequiresExplicitApprovalFor) > 0 {
							for _, a := range stg.RequiresExplicitApprovalFor {
								if a == "crm_write_back" || a == "github_comment" || a == "local_merge" {
									actions = append(actions, a)
								}
							}
						}
					}
				}
			}
		}
		room, dec, syncResults, code, err := s.executeApprovalAndSync(r.Context(), roomID, actions, note)
		if err != nil {
			writeError(w, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"action":      "workmesh_approve",
			"room":        room,
			"decision":    dec,
			"syncResults": syncResults,
		})

	case action == "workmesh_rework" || event == "workmesh_rework":
		if roomID == "" {
			writeError(w, http.StatusBadRequest, "roomId is required for workmesh_rework")
			return
		}
		room, err := s.store.GetRoom(r.Context(), roomID)
		if err != nil {
			writeStoreErr(w, err, "room")
			return
		}
		note := firstNonEmpty(payload.Note, strVal(payload.Data, "note"), "Rework requested via Mework")
		dec := domain.HitlDecision{
			RoomID:       roomID,
			DecisionKind: "REWORK_REQUESTED",
			Note:         note,
		}
		_ = s.store.AddHitlDecision(r.Context(), &dec)

		actorID := "act_human_owner"
		if a, err := s.store.GetActorBySlug(r.Context(), "you"); err == nil && a.ID != "" {
			actorID = a.ID
		}
		msg := domain.RoomMessage{
			RoomID:      roomID,
			ActorID:     actorID,
			AuthorBadge: "mework · rework",
			SummaryMD:   note,
			CreatedVia:  "human",
		}
		if err := s.store.AddMessage(r.Context(), &msg); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.hub.Publish(domain.SSEEvent{Type: "message.created", RoomID: roomID, Payload: msg})

		resp := map[string]any{
			"ok":       true,
			"action":   "workmesh_rework",
			"roomId":   roomID,
			"decision": dec,
			"message":  msg,
		}
		if s.mentionPlanner != nil {
			if pb, ok := s.getPlaybook(room.PlaybookID); ok && len(runtime.ParseMentions(pb, note)) > 0 {
				if run, rerr := s.mentionPlanner.RunMentionRevision(r.Context(), roomID, note); rerr == nil {
					resp["run"] = run
				} else if !errors.Is(rerr, runtime.ErrNoRolesMentioned) {
					resp["revisionError"] = rerr.Error()
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)

	case event == "deal.created" || event == "deal.stage.changed":
		dealID := firstNonEmpty(
			payload.DealID,
			payload.DealIDSnake,
			payload.ExternalRefID,
			payload.ID,
			strVal(payload.Data, "dealId"),
			strVal(payload.Data, "deal_id"),
			strVal(payload.Data, "id"),
		)
		if dealID == "" {
			writeError(w, http.StatusBadRequest, "dealId is required for deal.created webhook")
			return
		}

		dealType := strings.ToLower(firstNonEmpty(payload.DealType, payload.Kind, strVal(payload.Data, "dealType"), strVal(payload.Data, "kind")))
		pbID := firstNonEmpty(payload.PlaybookID, payload.PlaybookSnake, strVal(payload.Data, "playbookId"))
		if pbID == "" {
			targetProfile := "crm_project_deal"
			if strings.Contains(dealType, "resource") || strings.Contains(dealType, "cv") {
				targetProfile = "crm_resource_deal"
			}
			_, pbList := s.snapshotPlaybooks()
			for _, pb := range pbList {
				if pb.EvidenceProfile == targetProfile {
					pbID = pb.ID
					break
				}
			}
			if pbID == "" && len(pbList) > 0 {
				pbID = pbList[0].ID
			}
		}

		intake := createRoomIntake{
			PlaybookID:      pbID,
			Title:           firstNonEmpty(payload.Title, strVal(payload.Data, "title")),
			SourceType:      "crm_deal",
			ExternalRefType: "ncc_crm_deal",
			ExternalRefID:   dealID,
			MezonChannelID:  firstNonEmpty(payload.ChannelID, payload.ChannelSnake, strVal(payload.Data, "channelId")),
			MeworkJobID:     jobID,
			MezonMessages:   payload.MezonMessages,
			AutoStart:       payload.AutoStart,
		}
		room, children, run, code, err := s.createRoomFromIntake(r.Context(), intake)
		if err != nil {
			writeError(w, code, err.Error())
			return
		}
		resp := map[string]any{
			"ok":    true,
			"event": event,
			"room":  room,
		}
		if len(children) > 0 {
			resp["childRooms"] = children
		}
		if run != nil {
			resp["run"] = run
		}
		writeJSON(w, http.StatusCreated, resp)

	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported mework webhook event=%q action=%q", payload.Event, payload.Action))
	}
}
