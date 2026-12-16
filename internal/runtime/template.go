package runtime

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"workmesh/internal/domain"
)

// TemplateVars supplies context values for RenderTemplate.
type TemplateVars struct {
	Room         domain.Room
	Item         map[string]any
	LoopOuter    int
	LoopInner    int
	LoopFeedback string
	StageOutputs map[string]string
	Artifacts    map[string]string
	Extra        map[string]string
}

var templatePlaceholderRe = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)

// RenderTemplate resolves `{{item.*}}`, `{{room.*}}`, `{{loop.feedback}}`, `{{loop.outer}}`,
// `{{loop.inner}}`, `{{stage.<id>.output}}`, and `{{artifact.<key>}}` cleanly.
// Missing keys resolve to "" without returning an error.
func RenderTemplate(tmpl string, vars TemplateVars) string {
	if tmpl == "" {
		return ""
	}
	roomMap := buildRoomMap(vars.Room)
	itemMap := buildItemMap(vars.Room, vars.Item)

	return templatePlaceholderRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		sub := templatePlaceholderRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		expr := strings.TrimSpace(sub[1])
		switch expr {
		case "loop.feedback":
			return vars.LoopFeedback
		case "loop.outer":
			return strconv.Itoa(vars.LoopOuter)
		case "loop.inner":
			return strconv.Itoa(vars.LoopInner)
		}

		if strings.HasPrefix(expr, "room.") {
			path := strings.Split(strings.TrimPrefix(expr, "room."), ".")
			if val, ok := lookupNested(roomMap, path); ok {
				return formatTemplateVal(val)
			}
			return ""
		}

		if strings.HasPrefix(expr, "item.") {
			path := strings.Split(strings.TrimPrefix(expr, "item."), ".")
			if val, ok := lookupNested(itemMap, path); ok {
				return formatTemplateVal(val)
			}
			return ""
		}

		if strings.HasPrefix(expr, "stage.") && strings.HasSuffix(expr, ".output") {
			stageID := strings.TrimSuffix(strings.TrimPrefix(expr, "stage."), ".output")
			if vars.StageOutputs != nil {
				return vars.StageOutputs[stageID]
			}
			return ""
		}

		if strings.HasPrefix(expr, "artifact.") {
			key := strings.TrimPrefix(expr, "artifact.")
			if vars.Artifacts != nil {
				return vars.Artifacts[key]
			}
			return ""
		}

		if strings.HasPrefix(expr, "artifacts.") {
			key := strings.TrimPrefix(expr, "artifacts.")
			if vars.Artifacts != nil {
				return vars.Artifacts[key]
			}
			return ""
		}

		if vars.Extra != nil {
			if val, ok := vars.Extra[expr]; ok {
				return val
			}
		}
		return ""
	})
}

// BuildConditionEnv exposes `item.*` (from room.ContextMeta["item"] or room.ContextMeta),
// `room.*`, and `stage.<id>.output` for `when:` expression evaluation via gate.EvaluateExpr.
func BuildConditionEnv(room domain.Room, outputs map[string]string) map[string]any {
	itemMap := buildItemMap(room, nil)
	roomMap := buildRoomMap(room)

	stageMap := make(map[string]any, len(outputs))
	for k, v := range outputs {
		stageMap[k] = map[string]any{
			"output": v,
		}
	}

	outCopy := make(map[string]string, len(outputs))
	for k, v := range outputs {
		outCopy[k] = v
	}

	return map[string]any{
		"item":    itemMap,
		"room":    roomMap,
		"stage":   stageMap,
		"outputs": outCopy,
	}
}

func buildRoomMap(room domain.Room) map[string]any {
	return map[string]any{
		"id":                room.ID,
		"parent_room_id":    room.ParentRoomID,
		"parentRoomId":      room.ParentRoomID,
		"batch_order":       room.BatchOrder,
		"batchOrder":        room.BatchOrder,
		"playbook_id":       room.PlaybookID,
		"playbookId":        room.PlaybookID,
		"title":             room.Title,
		"status":            room.Status,
		"workspace_mode":    room.WorkspaceMode,
		"workspaceMode":     room.WorkspaceMode,
		"repo_path":         room.RepoPath,
		"repoPath":          room.RepoPath,
		"base_branch":       room.BaseBranch,
		"baseBranch":        room.BaseBranch,
		"branch_name":       room.BranchName,
		"branchName":        room.BranchName,
		"worktree_path":     room.WorktreePath,
		"worktreePath":      room.WorktreePath,
		"isolated_git_meta": room.IsolatedGitMeta,
		"isolatedGitMeta":   room.IsolatedGitMeta,
		"external_ref_type": room.ExternalRefType,
		"externalRefType":   room.ExternalRefType,
		"external_ref_id":   room.ExternalRefID,
		"externalRefId":     room.ExternalRefID,
		"mezon_channel_id":  room.MezonChannelID,
		"mezonChannelId":    room.MezonChannelID,
		"mework_job_id":     room.MeworkJobID,
		"meworkJobId":       room.MeworkJobID,
	}
}

func buildItemMap(room domain.Room, extraItem map[string]any) map[string]any {
	merged := make(map[string]any)
	for k, v := range room.ContextMeta {
		if k == "item" {
			continue
		}
		merged[k] = v
	}
	if room.ContextMeta != nil {
		if nested, ok := room.ContextMeta["item"].(map[string]any); ok {
			for k, v := range nested {
				merged[k] = v
			}
		}
	}
	for k, v := range extraItem {
		merged[k] = v
	}
	return merged
}

func lookupNested(root map[string]any, parts []string) (any, bool) {
	var cur any = root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		val, exists := m[p]
		if !exists {
			return nil, false
		}
		cur = val
	}
	return cur, true
}

func formatTemplateVal(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32)
	default:
		return fmt.Sprint(x)
	}
}
