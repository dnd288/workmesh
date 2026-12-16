package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
)

// NccCrmAdapter connects to ncc-crm-v2 using Bearer JWT authentication or serves
// rich offline fixtures when MockMode is enabled (CRM_MOCK_MODE=true).
type NccCrmAdapter struct {
	BaseURL    string
	APIToken   string
	MockMode   bool
	HTTPClient *http.Client
}

// NewNccCrmAdapter creates an NccCrmAdapter instance.
func NewNccCrmAdapter(baseURL, token string, mockMode bool) *NccCrmAdapter {
	return &NccCrmAdapter{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIToken:   strings.TrimSpace(token),
		MockMode:   mockMode,
		HTTPClient: &http.Client{Timeout: 25 * time.Second},
	}
}

// NewNccCrmAdapterFromConfig builds an NccCrmAdapter from Workmesh Config.
func NewNccCrmAdapterFromConfig(cfg *config.Config) *NccCrmAdapter {
	if cfg == nil {
		return NewNccCrmAdapter("", "", true)
	}
	return NewNccCrmAdapter(cfg.CRMURL, cfg.CRMAPIToken, cfg.CRMMockMode)
}

func (a *NccCrmAdapter) Name() string {
	return "ncc_crm"
}

type CrmDeal struct {
	ID            string         `json:"id"`
	Title         string         `json:"title"`
	DealType      string         `json:"dealType"` // project | resource
	Stage         string         `json:"stage"`
	ClientName    string         `json:"clientName"`
	BudgetUSD     float64        `json:"budgetUsd"`
	Currency      string         `json:"currency"`
	DurationWeeks int            `json:"durationWeeks,omitempty"`
	OwnerName     string         `json:"ownerName,omitempty"`
	Description   string         `json:"description"`
	TechStack     []string       `json:"techStack,omitempty"`
	UpdatedAt     string         `json:"updatedAt,omitempty"`
	Raw           map[string]any `json:"raw,omitempty"`
}

type CrmQuoteItem struct {
	Role        string  `json:"role"`
	Level       string  `json:"level"`
	Quantity    int     `json:"quantity"`
	ManDays     float64 `json:"manDays"`
	UnitRateUSD float64 `json:"unitRateUsd"`
	SubtotalUSD float64 `json:"subtotalUsd"`
}

type CrmQuote struct {
	ID          string         `json:"id"`
	DealID      string         `json:"dealId"`
	Title       string         `json:"title"`
	TotalAmount float64        `json:"totalAmount"`
	Currency    string         `json:"currency"`
	Status      string         `json:"status"`
	Items       []CrmQuoteItem `json:"items,omitempty"`
}

type CrmResourceRequest struct {
	ID               string   `json:"id"`
	DealID           string   `json:"dealId"`
	RoleTitle        string   `json:"roleTitle"`
	Seniority        string   `json:"seniority"`
	Quantity         int      `json:"quantity"`
	MustHaveSkills   []string `json:"mustHaveSkills"`
	NiceToHaveSkills []string `json:"niceToHaveSkills,omitempty"`
	Language         string   `json:"language,omitempty"`
	StartDate        string   `json:"startDate,omitempty"`
	DurationMonths   int      `json:"durationMonths,omitempty"`
	Notes            string   `json:"notes,omitempty"`
}

type CrmRateCard struct {
	ID             string  `json:"id"`
	Role           string  `json:"role"`
	Level          string  `json:"level"`
	DailyRateUSD   float64 `json:"dailyRateUsd"`
	MonthlyRateUSD float64 `json:"monthlyRateUsd"`
	Currency       string  `json:"currency"`
}

type CrmSkill struct {
	EmployeeID string  `json:"employeeId,omitempty"`
	Name       string  `json:"name"`
	Level      string  `json:"level"`
	Years      float64 `json:"years"`
}

type CrmEmployee struct {
	ID             string     `json:"id"`
	FullName       string     `json:"fullName"`
	Email          string     `json:"email,omitempty"`
	Role           string     `json:"role"`
	Seniority      string     `json:"seniority"`
	Availability   string     `json:"availability"`
	YearsExp       float64    `json:"yearsExp"`
	Skills         []CrmSkill `json:"skills,omitempty"`
	Projects       []string   `json:"projects,omitempty"`
	Bio            string     `json:"bio,omitempty"`
	CVAttachmentID string     `json:"cvAttachmentId,omitempty"`
}

type CrmComment struct {
	ID         string `json:"id"`
	EntityType string `json:"entityType"`
	EntityID   string `json:"entityId"`
	Author     string `json:"author"`
	Body       string `json:"body"`
	CreatedAt  string `json:"createdAt"`
}

type CrmMezonTarget struct {
	ChannelID   string `json:"channelId"`
	ChannelName string `json:"channelName"`
	ThreadID    string `json:"threadId,omitempty"`
	EntityType  string `json:"entityType"`
	EntityID    string `json:"entityId"`
}

type MezonMessage struct {
	ID        string `json:"id"`
	Sender    string `json:"sender"`
	Timestamp string `json:"timestamp"`
	Content   string `json:"content"`
	ChannelID string `json:"channelId,omitempty"`
}

type DealBundle struct {
	Deal             CrmDeal              `json:"deal"`
	Quotes           []CrmQuote           `json:"quotes"`
	ResourceRequests []CrmResourceRequest `json:"resourceRequests"`
	RateCards        []CrmRateCard        `json:"rateCards"`
	Employees        []CrmEmployee        `json:"employees"`
	Skills           []CrmSkill           `json:"skills"`
	Comments         []CrmComment         `json:"comments"`
	MezonTargets     []CrmMezonTarget     `json:"mezonTargets"`
	MezonMessages    []MezonMessage       `json:"mezonMessages"`
}

// ListDeals fetches active deals from ncc-crm-v2 or returns mock fixtures.
func (a *NccCrmAdapter) ListDeals(ctx context.Context) ([]CrmDeal, error) {
	if a.MockMode {
		return []CrmDeal{mockDeal42().Deal, mockDeal43().Deal}, nil
	}
	raw, err := a.doHTTP(ctx, http.MethodGet, "/deals", nil, "")
	if err != nil {
		return nil, fmt.Errorf("list CRM deals: %w", err)
	}
	deals, err := decodeListOrEnvelope[CrmDeal](raw)
	if err != nil {
		return nil, fmt.Errorf("decode CRM deals: %w", err)
	}
	return deals, nil
}

// GetDealBundle fetches the full context bundle for a deal across verified
// ncc-crm-v2 endpoints or returns rich mock fixtures when MockMode is enabled.
func (a *NccCrmAdapter) GetDealBundle(ctx context.Context, dealID string) (DealBundle, error) {
	id := strings.TrimPrefix(strings.TrimSpace(dealID), "#")
	if id == "" {
		return DealBundle{}, fmt.Errorf("deal ID is required")
	}
	if a.MockMode {
		switch id {
		case "42":
			return mockDeal42(), nil
		case "43":
			return mockDeal43(), nil
		default:
			return DealBundle{}, fmt.Errorf("mock CRM deal #%s not found (available fixtures: 42, 43)", id)
		}
	}

	var bundle DealBundle
	dealRaw, err := a.doHTTP(ctx, http.MethodGet, "/deals/"+url.PathEscape(id), nil, "")
	if err != nil {
		return bundle, fmt.Errorf("get CRM deal %s: %w", id, err)
	}
	bundle.Deal, err = decodeItemOrEnvelope[CrmDeal](dealRaw)
	if err != nil {
		return bundle, fmt.Errorf("decode CRM deal %s: %w", id, err)
	}

	if qRaw, err := a.doHTTP(ctx, http.MethodGet, "/deals/"+url.PathEscape(id)+"/quotes", nil, ""); err == nil {
		bundle.Quotes, _ = decodeListOrEnvelope[CrmQuote](qRaw)
	}
	if rrRaw, err := a.doHTTP(ctx, http.MethodGet, "/deal-resource-requests?dealId="+url.QueryEscape(id), nil, ""); err == nil {
		reqs, _ := decodeListOrEnvelope[CrmResourceRequest](rrRaw)
		for _, rr := range reqs {
			if rr.DealID == "" || rr.DealID == id {
				bundle.ResourceRequests = append(bundle.ResourceRequests, rr)
			}
		}
	}
	if rcRaw, err := a.doHTTP(ctx, http.MethodGet, "/rate-cards", nil, ""); err == nil {
		bundle.RateCards, _ = decodeListOrEnvelope[CrmRateCard](rcRaw)
	}
	if empRaw, err := a.doHTTP(ctx, http.MethodGet, "/employees", nil, ""); err == nil {
		bundle.Employees, _ = decodeListOrEnvelope[CrmEmployee](empRaw)
	}
	if len(bundle.Employees) > 0 {
		empIDs := make([]string, 0, len(bundle.Employees))
		for _, e := range bundle.Employees {
			if e.ID != "" {
				empIDs = append(empIDs, e.ID)
			}
		}
		if len(empIDs) > 0 {
			payload, _ := json.Marshal(map[string]any{"employeeIds": empIDs})
			skRaw, err := a.doHTTP(ctx, http.MethodPost, "/skills/batch", bytes.NewReader(payload), "application/json")
			if err != nil {
				skRaw, err = a.doHTTP(ctx, http.MethodGet, "/skills/batch?employeeIds="+url.QueryEscape(strings.Join(empIDs, ",")), nil, "")
			}
			if err == nil {
				bundle.Skills = decodeSkillsBatch(skRaw)
			}
		}
	}
	if cRaw, err := a.doHTTP(ctx, http.MethodGet, "/comments?entityType=deal&entityId="+url.QueryEscape(id), nil, ""); err == nil {
		bundle.Comments, _ = decodeListOrEnvelope[CrmComment](cRaw)
	}
	if mzRaw, err := a.doHTTP(ctx, http.MethodGet, "/mezon/targets?entityType=deal&entityId="+url.QueryEscape(id), nil, ""); err == nil {
		bundle.MezonTargets, _ = decodeListOrEnvelope[CrmMezonTarget](mzRaw)
	}

	return bundle, nil
}

// CollectEvidence implements EvidenceAdapter for CRM Deals, producing canonical
// evidence keys expected by Playbook 1 & 2 (ev:crm_deal, ev:crm_quotes,
// ev:crm_rate_cards, ev:crm_resource_requests, ev:crm_employees, ev:crm_skills,
// ev:crm_comments, ev:mezon_thread).
func (a *NccCrmAdapter) CollectEvidence(ctx context.Context, req EvidenceCollectRequest) ([]domain.EvidenceItem, error) {
	dealID := strings.TrimSpace(req.ExternalRefID)
	if dealID == "" && req.Params != nil {
		if v, ok := req.Params["dealId"].(string); ok {
			dealID = strings.TrimSpace(v)
		}
	}
	bundle, err := a.GetDealBundle(ctx, dealID)
	if err != nil {
		return nil, err
	}

	// Merge optional mezonMessages passed by mework or Web UI upload
	if req.Params != nil {
		if rawMsgs, ok := req.Params["mezonMessages"]; ok && rawMsgs != nil {
			b, _ := json.Marshal(rawMsgs)
			var extra []MezonMessage
			if json.Unmarshal(b, &extra) == nil && len(extra) > 0 {
				bundle.MezonMessages = append(bundle.MezonMessages, extra...)
			}
		}
	}

	now := domain.NowRFC3339()
	srcBase := a.BaseURL
	if a.MockMode || srcBase == "" {
		srcBase = "mock://ncc-crm-v2"
	}

	var items []domain.EvidenceItem
	addJSONItem := func(evKey, srcKind, title, path string, payload any) {
		pretty, _ := json.MarshalIndent(payload, "", "  ")
		items = append(items, domain.EvidenceItem{
			RoomID:      req.RoomID,
			EvKey:       evKey,
			SourceKind:  srcKind,
			Title:       title,
			SourceURL:   srcBase + path,
			ContentText: string(pretty),
			Metadata:    map[string]any{"dealId": bundle.Deal.ID, "mock": a.MockMode},
			CreatedAt:   now,
		})
	}

	addJSONItem("ev:crm_deal", "crm_deal", fmt.Sprintf("CRM Deal #%s: %s", bundle.Deal.ID, bundle.Deal.Title), "/deals/"+bundle.Deal.ID, bundle.Deal)

	if len(bundle.Quotes) > 0 {
		addJSONItem("ev:crm_quotes", "crm_quotes", fmt.Sprintf("CRM Quotes (Deal #%s)", bundle.Deal.ID), "/deals/"+bundle.Deal.ID+"/quotes", bundle.Quotes)
	}
	if len(bundle.RateCards) > 0 {
		addJSONItem("ev:crm_rate_cards", "crm_rate_cards", "CRM Rate Cards", "/rate-cards", bundle.RateCards)
	}
	if len(bundle.ResourceRequests) > 0 {
		addJSONItem("ev:crm_resource_requests", "crm_resource_requests", fmt.Sprintf("Resource Requests (Deal #%s)", bundle.Deal.ID), "/deal-resource-requests", bundle.ResourceRequests)
	}
	if len(bundle.Employees) > 0 {
		addJSONItem("ev:crm_employees", "crm_employees", "CRM Employee Pool", "/employees", bundle.Employees)
	}
	if len(bundle.Skills) > 0 {
		addJSONItem("ev:crm_skills", "crm_skills", "CRM Employee Skills Matrix", "/skills/batch", bundle.Skills)
	}
	if len(bundle.Comments) > 0 {
		addJSONItem("ev:crm_comments", "crm_comments", fmt.Sprintf("CRM Deal Comments (#%s)", bundle.Deal.ID), "/comments", bundle.Comments)
	}
	if len(bundle.MezonTargets) > 0 || len(bundle.MezonMessages) > 0 {
		var mzBuf strings.Builder
		mzBuf.WriteString(fmt.Sprintf("# Mezon Context for Deal #%s\n\n", bundle.Deal.ID))
		for _, t := range bundle.MezonTargets {
			mzBuf.WriteString(fmt.Sprintf("- **Target Channel:** %s (`%s`)\n", t.ChannelName, t.ChannelID))
		}
		if len(bundle.MezonMessages) > 0 {
			mzBuf.WriteString("\n## Messages\n")
			for _, m := range bundle.MezonMessages {
				mzBuf.WriteString(fmt.Sprintf("\n- **[%s] %s**: %s\n", m.Timestamp, m.Sender, m.Content))
			}
		}
		items = append(items, domain.EvidenceItem{
			RoomID:      req.RoomID,
			EvKey:       "ev:mezon_thread",
			SourceKind:  "mezon_msg",
			Title:       fmt.Sprintf("Mezon Thread (Deal #%s)", bundle.Deal.ID),
			SourceURL:   srcBase + "/mezon/targets",
			ContentText: strings.TrimSpace(mzBuf.String()),
			Metadata:    map[string]any{"dealId": bundle.Deal.ID, "messageCount": len(bundle.MezonMessages)},
			CreatedAt:   now,
		})
	}

	return items, nil
}

// WriteBack posts an approved summary comment and optional attachment back to
// ncc-crm-v2. It MUST verify st.HasApproveSync(ctx, roomID) and refuse with
// ErrApprovalRequired if not approved.
func (a *NccCrmAdapter) WriteBack(ctx context.Context, st *store.Store, roomID, dealID, summaryMD, attachFilename string, attachData []byte) (map[string]any, error) {
	if err := VerifyApproval(ctx, st, roomID); err != nil {
		return nil, err
	}
	id := strings.TrimPrefix(strings.TrimSpace(dealID), "#")
	if id == "" {
		return nil, fmt.Errorf("crm write-back: dealID is required")
	}
	if strings.TrimSpace(summaryMD) == "" && len(attachData) == 0 {
		return nil, fmt.Errorf("crm write-back: summaryMD or attachment data is required")
	}

	if a.MockMode {
		return map[string]any{
			"mock":               true,
			"dealId":             id,
			"roomId":             roomID,
			"commentPosted":      strings.TrimSpace(summaryMD) != "",
			"attachmentUploaded": len(attachData) > 0,
			"attachmentFilename": attachFilename,
			"attachmentBytes":    len(attachData),
		}, nil
	}

	result := map[string]any{
		"mock":   false,
		"dealId": id,
		"roomId": roomID,
	}

	if strings.TrimSpace(summaryMD) != "" {
		payload, _ := json.Marshal(map[string]any{
			"entityType": "deal",
			"entityId":   id,
			"content":    summaryMD,
		})
		respBytes, err := a.doHTTP(ctx, http.MethodPost, "/comments", bytes.NewReader(payload), "application/json")
		if err != nil {
			return nil, fmt.Errorf("post CRM comment for deal %s: %w", id, err)
		}
		result["commentPosted"] = true
		var cResp map[string]any
		if json.Unmarshal(respBytes, &cResp) == nil {
			result["commentResponse"] = cResp
		}
	}

	if len(attachData) > 0 {
		fname := strings.TrimSpace(attachFilename)
		if fname == "" {
			fname = "workmesh-export.md"
		}
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", fname)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(attachData); err != nil {
			return nil, err
		}
		_ = mw.Close()

		attBytes, err := a.doHTTP(ctx, http.MethodPost, "/attachments/deal/"+url.PathEscape(id), &body, mw.FormDataContentType())
		if err != nil {
			return nil, fmt.Errorf("upload CRM attachment for deal %s: %w", id, err)
		}
		result["attachmentUploaded"] = true
		result["attachmentFilename"] = fname
		var aResp map[string]any
		if json.Unmarshal(attBytes, &aResp) == nil {
			result["attachmentResponse"] = aResp
		}
	}

	return result, nil
}

// ExecuteAction implements ActionAdapter for crm_write_back actions.
func (a *NccCrmAdapter) ExecuteAction(ctx context.Context, st *store.Store, req ActionRequest) (ActionResult, error) {
	dealID := req.Room.ExternalRefID
	if req.Params != nil {
		if id, ok := req.Params["dealId"].(string); ok && strings.TrimSpace(id) != "" {
			dealID = id
		}
	}
	details, err := a.WriteBack(ctx, st, req.Room.ID, dealID, req.SummaryMD, req.AttachmentFilename, req.AttachmentData)
	if err != nil {
		return ActionResult{
			Adapter:    a.Name(),
			ActionKind: "crm_write_back",
			Success:    false,
			Summary:    err.Error(),
		}, err
	}
	return ActionResult{
		Adapter:    a.Name(),
		ActionKind: "crm_write_back",
		Success:    true,
		Summary:    fmt.Sprintf("Synced approved output to CRM Deal #%s", strings.TrimPrefix(dealID, "#")),
		Details:    details,
	}, nil
}

func (a *NccCrmAdapter) doHTTP(ctx context.Context, method, path string, body io.Reader, contentType string) ([]byte, error) {
	if a.BaseURL == "" {
		return nil, fmt.Errorf("WORKMESH_CRM_URL not configured and CRM_MOCK_MODE=false")
	}
	req, err := http.NewRequestWithContext(ctx, method, a.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if a.APIToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.APIToken)
	}
	client := a.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("CRM HTTP %s %s returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func decodeSkillsBatch(raw []byte) []CrmSkill {
	if list, err := decodeListOrEnvelope[CrmSkill](raw); err == nil && len(list) > 0 {
		return list
	}
	var byEmp map[string][]CrmSkill
	if err := json.Unmarshal(raw, &byEmp); err == nil && len(byEmp) > 0 {
		var out []CrmSkill
		for empID, skills := range byEmp {
			for _, sk := range skills {
				if sk.EmployeeID == "" {
					sk.EmployeeID = empID
				}
				out = append(out, sk)
			}
		}
		return out
	}
	return nil
}

// DownloadAttachment retrieves a CRM attachment payload via GET /attachments/download/:id.
func (a *NccCrmAdapter) DownloadAttachment(ctx context.Context, attachmentID string) ([]byte, error) {
	id := strings.TrimSpace(attachmentID)
	if id == "" {
		return nil, fmt.Errorf("attachment ID is required")
	}
	if a.MockMode {
		return []byte(fmt.Sprintf("Mock CRM attachment content for %s", id)), nil
	}
	return a.doHTTP(ctx, http.MethodGet, "/attachments/download/"+url.PathEscape(id), nil, "")
}

func decodeItemOrEnvelope[T any](raw []byte) (T, error) {
	var zero T
	var env struct {
		Data *T `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Data != nil {
		return *env.Data, nil
	}
	var item T
	if err := json.Unmarshal(raw, &item); err != nil {
		return zero, err
	}
	return item, nil
}

func decodeListOrEnvelope[T any](raw []byte) ([]T, error) {
	var list []T
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var env struct {
		Data  []T `json:"data"`
		Items []T `json:"items"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if env.Data != nil {
		return env.Data, nil
	}
	return env.Items, nil
}

// --- Rich Offline Mock Fixtures ---

func mockRateCards() []CrmRateCard {
	return []CrmRateCard{
		{ID: "rc_ba_sr", Role: "Business Analyst", Level: "Senior", DailyRateUSD: 340, MonthlyRateUSD: 6800, Currency: "USD"},
		{ID: "rc_sa_pr", Role: "Solution Architect", Level: "Principal", DailyRateUSD: 480, MonthlyRateUSD: 9600, Currency: "USD"},
		{ID: "rc_dev_sr", Role: "Backend / AI Engineer", Level: "Senior", DailyRateUSD: 420, MonthlyRateUSD: 8400, Currency: "USD"},
		{ID: "rc_fe_sr", Role: "Frontend React Engineer", Level: "Senior", DailyRateUSD: 360, MonthlyRateUSD: 7200, Currency: "USD"},
		{ID: "rc_qa_sr", Role: "QA Automation Engineer", Level: "Senior", DailyRateUSD: 300, MonthlyRateUSD: 6000, Currency: "USD"},
		{ID: "rc_pm_sr", Role: "Project Manager", Level: "Senior", DailyRateUSD: 380, MonthlyRateUSD: 7600, Currency: "USD"},
	}
}

func mockDeal42() DealBundle {
	return DealBundle{
		Deal: CrmDeal{
			ID:            "42",
			Title:         "AI Knowledge Portal",
			DealType:      "project",
			Stage:         "Proposal Review",
			ClientName:    "Sunshine Financial Group",
			BudgetUSD:     68000,
			Currency:      "USD",
			DurationWeeks: 12,
			OwnerName:     "Minh Nguyen (Account Exec)",
			Description:   "Build an internal AI Knowledge Portal indexing 50,000+ PDF/DOCX compliance policies, Vietnamese+English hybrid RAG search with citations, Azure AD / OIDC SSO, role-based access control, and audit logging.",
			TechStack:     []string{"Python", "FastAPI", "PostgreSQL", "pgvector", "React 19", "TypeScript", "OIDC SSO"},
			UpdatedAt:     "2026-12-16T09:30:00Z",
		},
		Quotes: []CrmQuote{
			{
				ID:          "qt_42_v1",
				DealID:      "42",
				Title:       "AI Knowledge Portal — Phase 1 MVP Quote",
				TotalAmount: 65880,
				Currency:    "USD",
				Status:      "DRAFT",
				Items: []CrmQuoteItem{
					{Role: "Business Analyst", Level: "Senior", Quantity: 1, ManDays: 18, UnitRateUSD: 340, SubtotalUSD: 6120},
					{Role: "Solution Architect", Level: "Principal", Quantity: 1, ManDays: 15, UnitRateUSD: 480, SubtotalUSD: 7200},
					{Role: "Backend / AI Engineer", Level: "Senior", Quantity: 2, ManDays: 70, UnitRateUSD: 420, SubtotalUSD: 29400},
					{Role: "Frontend React Engineer", Level: "Senior", Quantity: 1, ManDays: 35, UnitRateUSD: 360, SubtotalUSD: 12600},
					{Role: "QA Automation Engineer", Level: "Senior", Quantity: 1, ManDays: 22, UnitRateUSD: 300, SubtotalUSD: 6600},
					{Role: "Project Manager", Level: "Senior", Quantity: 1, ManDays: 10.4, UnitRateUSD: 380, SubtotalUSD: 3960},
				},
			},
		},
		RateCards: mockRateCards(),
		Comments: []CrmComment{
			{
				ID:         "cmt_42_1",
				EntityType: "deal",
				EntityID:   "42",
				Author:     "Minh Nguyen",
				Body:       "Client legal team requires document-level ACLs mirroring SharePoint permissions and strict citation back to page number.",
				CreatedAt:  "2026-12-15T14:20:00Z",
			},
			{
				ID:         "cmt_42_2",
				EntityType: "deal",
				EntityID:   "42",
				Author:     "Lan Pham (Presales)",
				Body:       "Budget ceiling is strictly $68,000 USD. Do not include custom model fine-tuning unless priced as Phase 2 optional add-on.",
				CreatedAt:  "2026-12-16T08:15:00Z",
			},
		},
		MezonTargets: []CrmMezonTarget{
			{ChannelID: "mz_ch_deal_42", ChannelName: "#deal-42-ai-knowledge-portal", ThreadID: "th_4201", EntityType: "deal", EntityID: "42"},
		},
		MezonMessages: []MezonMessage{
			{ID: "msg_42_1", Sender: "Minh Nguyen", Timestamp: "2026-12-16T09:00:00Z", Content: "Khach hang hoi them ve viec ho tro OCR cho scan PDF tieng Viet va SSO qua Azure AD.", ChannelID: "mz_ch_deal_42"},
			{ID: "msg_42_2", Sender: "Lan Pham", Timestamp: "2026-12-16T09:12:00Z", Content: "Timeline go-live bat buoc trong 12 tuan de kip dot kiem toan Q1. Can chot ro assumption ve chat luong file scan.", ChannelID: "mz_ch_deal_42"},
		},
	}
}

func mockDeal43() DealBundle {
	employees := mockEmployees()
	var skills []CrmSkill
	for _, e := range employees {
		for _, sk := range e.Skills {
			sk.EmployeeID = e.ID
			skills = append(skills, sk)
		}
	}
	return DealBundle{
		Deal: CrmDeal{
			ID:            "43",
			Title:         "2x Senior Python AI Devs",
			DealType:      "resource",
			Stage:         "Resource Matching",
			ClientName:    "Nexus Global Labs",
			BudgetUSD:     18000,
			Currency:      "USD",
			DurationWeeks: 24,
			OwnerName:     "Huy Tran (Delivery Lead)",
			Description:   "Dedicated staff augmentation for 2 Senior Python AI Engineers to build production multi-agent RAG workflows using FastAPI, LangGraph, PostgreSQL pgvector, and Docker/Kubernetes.",
			TechStack:     []string{"Python", "FastAPI", "LangGraph", "RAG", "PostgreSQL", "pgvector", "Docker", "Kubernetes"},
			UpdatedAt:     "2026-12-16T10:00:00Z",
		},
		ResourceRequests: []CrmResourceRequest{
			{
				ID:               "rr_43_1",
				DealID:           "43",
				RoleTitle:        "Senior Python AI Engineer",
				Seniority:        "Senior (4+ years)",
				Quantity:         2,
				MustHaveSkills:   []string{"Python", "FastAPI", "RAG / LLM Orchestration", "PostgreSQL pgvector", "Docker"},
				NiceToHaveSkills: []string{"LangGraph", "Kubernetes", "Evaluation/Guardrails", "Go"},
				Language:         "English B2+ (client standups)",
				StartDate:        "2027-01-05",
				DurationMonths:   6,
				Notes:            "Client will run a 45-min technical verification interview on production RAG latency & chunking.",
			},
		},
		RateCards: mockRateCards(),
		Employees: employees,
		Skills:    skills,
		Comments: []CrmComment{
			{
				ID:         "cmt_43_1",
				EntityType: "deal",
				EntityID:   "43",
				Author:     "Huy Tran",
				Body:       "Client rejected previous vendor CVs due to inflated LangGraph claims. Keep enriched CVs strictly factual.",
				CreatedAt:  "2026-12-16T07:45:00Z",
			},
		},
		MezonTargets: []CrmMezonTarget{
			{ChannelID: "mz_ch_deal_43", ChannelName: "#deal-43-nexus-python-ai", ThreadID: "th_4301", EntityType: "deal", EntityID: "43"},
		},
		MezonMessages: []MezonMessage{
			{ID: "msg_43_1", Sender: "Huy Tran", Timestamp: "2026-12-16T09:40:00Z", Content: "Can chot gap 2 ung vien Python AI trong tuan nay. Ban nao chua co production LangGraph thi danh dau ro de phong van kiem tra.", ChannelID: "mz_ch_deal_43"},
		},
	}
}

func mockEmployees() []CrmEmployee {
	return []CrmEmployee{
		{
			ID:           "emp_01",
			FullName:     "Nguyen Minh Tuan",
			Email:        "tuan.nguyen@ncc.example",
			Role:         "Senior Backend & AI Engineer",
			Seniority:    "Senior",
			Availability: "Immediate",
			YearsExp:     5.5,
			Skills: []CrmSkill{
				{Name: "Python", Level: "Expert", Years: 5.5},
				{Name: "FastAPI", Level: "Expert", Years: 4.0},
				{Name: "RAG / LlamaIndex", Level: "Advanced", Years: 2.0},
				{Name: "PostgreSQL / pgvector", Level: "Advanced", Years: 4.0},
				{Name: "Docker", Level: "Advanced", Years: 4.0},
			},
			Projects: []string{"FinTech Document Q&A Portal (2025)", "Multi-tenant Invoice Extraction API (2024)"},
			Bio:      "5.5 years Python backend and production RAG indexing experience; English IELTS 7.0.",
		},
		{
			ID:           "emp_02",
			FullName:     "Tran Thu Ha",
			Email:        "ha.tran@ncc.example",
			Role:         "Senior AI / MLOps Engineer",
			Seniority:    "Senior",
			Availability: "2027-01-02",
			YearsExp:     4.5,
			Skills: []CrmSkill{
				{Name: "Python", Level: "Expert", Years: 4.5},
				{Name: "FastAPI", Level: "Advanced", Years: 3.0},
				{Name: "LangGraph", Level: "Intermediate", Years: 1.0},
				{Name: "Docker / Kubernetes", Level: "Advanced", Years: 3.5},
				{Name: "PyTorch", Level: "Advanced", Years: 3.5},
			},
			Projects: []string{"Healthcare Clinical Notes Assistant (2025)", "Kubeflow Model Serving Platform (2023)"},
			Bio:      "4.5 years Python & ML serving on Kubernetes; built prototype multi-agent workflow with LangGraph.",
		},
		{
			ID:           "emp_03",
			FullName:     "Le Hoang Nam",
			Email:        "nam.le@ncc.example",
			Role:         "Mid Python Engineer",
			Seniority:    "Middle",
			Availability: "Immediate",
			YearsExp:     3.0,
			Skills: []CrmSkill{
				{Name: "Python", Level: "Advanced", Years: 3.0},
				{Name: "Django", Level: "Advanced", Years: 3.0},
				{Name: "PostgreSQL", Level: "Intermediate", Years: 2.5},
				{Name: "Docker", Level: "Intermediate", Years: 2.0},
			},
			Projects: []string{"E-commerce Order Fulfillment Service (2024)"},
			Bio:      "3 years Python/Django backend; no production RAG or pgvector projects yet.",
		},
		{
			ID:           "emp_04",
			FullName:     "Pham Quoc Bao",
			Email:        "bao.pham@ncc.example",
			Role:         "Principal Systems & AI Engineer",
			Seniority:    "Senior",
			Availability: "2027-01-15",
			YearsExp:     6.5,
			Skills: []CrmSkill{
				{Name: "Python", Level: "Expert", Years: 6.0},
				{Name: "Go", Level: "Expert", Years: 4.0},
				{Name: "FastAPI", Level: "Advanced", Years: 3.5},
				{Name: "PostgreSQL / pgvector", Level: "Expert", Years: 5.0},
				{Name: "Kubernetes", Level: "Expert", Years: 4.5},
			},
			Projects: []string{"Enterprise Hybrid Search Engine (2025)", "High-Throughput Telemetry Pipeline (2024)"},
			Bio:      "6.5 years distributed systems & hybrid vector/BM25 search in Python and Go.",
		},
	}
}
