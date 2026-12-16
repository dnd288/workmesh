package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"workmesh/internal/config"
	"workmesh/internal/domain"
)

// CvPoolAdapter ingests raw candidate CVs from WORKMESH_CV_DIR (.md/.txt/.pdf/.docx/.doc)
// using DocNormalizer, or provides realistic built-in mock CVs when MockMode is
// enabled and CVDir is empty.
type CvPoolAdapter struct {
	CVDir      string
	MockMode   bool
	Normalizer *DocNormalizer
}

// NewCvPoolAdapter builds a CvPoolAdapter.
func NewCvPoolAdapter(cvDir string, mockMode bool, normalizer *DocNormalizer) *CvPoolAdapter {
	if normalizer == nil {
		normalizer = NewDocNormalizer()
	}
	return &CvPoolAdapter{
		CVDir:      strings.TrimSpace(cvDir),
		MockMode:   mockMode,
		Normalizer: normalizer,
	}
}

// NewCvPoolAdapterFromConfig builds a CvPoolAdapter from Workmesh Config.
func NewCvPoolAdapterFromConfig(cfg *config.Config, normalizer *DocNormalizer) *CvPoolAdapter {
	if cfg == nil {
		return NewCvPoolAdapter("", true, normalizer)
	}
	return NewCvPoolAdapter(cfg.CVDir, cfg.CRMMockMode, normalizer)
}

func (a *CvPoolAdapter) Name() string {
	return "cv_pool"
}

// CollectEvidence implements EvidenceAdapter by scanning WORKMESH_CV_DIR or
// returning built-in mock CVs when MockMode is enabled and CVDir is empty.
func (a *CvPoolAdapter) CollectEvidence(ctx context.Context, req EvidenceCollectRequest) ([]domain.EvidenceItem, error) {
	query := ""
	if req.Params != nil {
		if q, ok := req.Params["query"].(string); ok {
			query = q
		}
	}
	items, err := a.ScanCVs(ctx, req.RoomID, query)
	if err != nil {
		return nil, err
	}
	for _, f := range req.Files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		doc, err := a.Normalizer.NormalizeFile(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("normalize CV file %s: %w", f, err)
		}
		base := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
		items = append(items, domain.EvidenceItem{
			RoomID:      req.RoomID,
			EvKey:       SanitizeEvKey("ev:cv_", base),
			SourceKind:  "cv_raw",
			Title:       "CV: " + doc.Title,
			SourceURL:   f,
			ContentText: doc.ContentMD,
			Metadata: map[string]any{
				"filename": filepath.Base(f),
				"format":   doc.Format,
				"method":   doc.Method,
			},
			CreatedAt: domain.NowRFC3339(),
		})
	}
	return items, nil
}

// ScanCVs scans WORKMESH_CV_DIR for .md/.txt/.pdf/.docx/.doc files and normalizes
// them into ev:cv_* evidence items. When CVDir is empty and MockMode is true, it
// returns built-in mock candidate CVs.
func (a *CvPoolAdapter) ScanCVs(ctx context.Context, roomID, filterQuery string) ([]domain.EvidenceItem, error) {
	q := strings.ToLower(strings.TrimSpace(filterQuery))

	if a.CVDir == "" {
		if !a.MockMode {
			return []domain.EvidenceItem{}, nil
		}
		mocks := mockCVItems(roomID)
		if q == "" {
			return mocks, nil
		}
		var filtered []domain.EvidenceItem
		for _, m := range mocks {
			if strings.Contains(strings.ToLower(m.Title+" "+m.ContentText), q) {
				filtered = append(filtered, m)
			}
		}
		return filtered, nil
	}

	info, err := os.Stat(a.CVDir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("CV directory does not exist or is not a directory: %s", a.CVDir)
	}

	files := collectFilesSorted(a.CVDir, map[string]bool{
		".md": true, ".markdown": true, ".txt": true, ".pdf": true, ".docx": true, ".doc": true,
	})

	now := domain.NowRFC3339()
	usedKeys := map[string]bool{}
	var out []domain.EvidenceItem

	for _, fpath := range files {
		doc, err := a.Normalizer.NormalizeFile(ctx, fpath)
		if err != nil {
			return nil, fmt.Errorf("normalize CV %s: %w", fpath, err)
		}
		if q != "" && !strings.Contains(strings.ToLower(filepath.Base(fpath)+" "+doc.Title+" "+doc.ContentMD), q) {
			continue
		}
		rel, _ := filepath.Rel(a.CVDir, fpath)
		base := strings.TrimSuffix(filepath.Base(fpath), filepath.Ext(fpath))
		evKey := SanitizeEvKey("ev:cv_", base)
		if usedKeys[evKey] {
			evKey = SanitizeEvKey("ev:cv_", strings.TrimSuffix(rel, filepath.Ext(rel)))
		}
		usedKeys[evKey] = true

		out = append(out, domain.EvidenceItem{
			RoomID:      roomID,
			EvKey:       evKey,
			SourceKind:  "cv_raw",
			Title:       "CV: " + doc.Title,
			SourceURL:   fpath,
			ContentText: doc.ContentMD,
			Metadata: map[string]any{
				"filename":     filepath.Base(fpath),
				"relativePath": filepath.ToSlash(rel),
				"format":       doc.Format,
				"method":       doc.Method,
				"wordCount":    doc.WordCount,
			},
			CreatedAt: now,
		})
	}
	return out, nil
}

// IngestUploadedCV normalizes an uploaded CV file buffer into a domain.EvidenceItem.
func (a *CvPoolAdapter) IngestUploadedCV(ctx context.Context, roomID, candidateSlug, filename string, data []byte) (domain.EvidenceItem, error) {
	doc, err := a.Normalizer.NormalizeBytes(ctx, filename, data)
	if err != nil {
		return domain.EvidenceItem{}, err
	}
	slug := strings.TrimSpace(candidateSlug)
	if slug == "" {
		slug = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	}
	return domain.EvidenceItem{
		RoomID:      roomID,
		EvKey:       SanitizeEvKey("ev:cv_", slug),
		SourceKind:  "cv_raw",
		Title:       "CV: " + doc.Title,
		SourceURL:   filename,
		ContentText: doc.ContentMD,
		Metadata: map[string]any{
			"filename": filename,
			"format":   doc.Format,
			"method":   doc.Method,
			"uploaded": true,
		},
		CreatedAt: domain.NowRFC3339(),
	}, nil
}

func mockCVItems(roomID string) []domain.EvidenceItem {
	now := domain.NowRFC3339()
	return []domain.EvidenceItem{
		{
			RoomID:     roomID,
			EvKey:      "ev:cv_nguyen_minh_tuan",
			SourceKind: "cv_raw",
			Title:      "CV: Nguyen Minh Tuan — Senior Backend & AI Engineer",
			SourceURL:  "mock://cv/nguyen_minh_tuan.md",
			ContentText: strings.TrimSpace(`# Nguyen Minh Tuan — Senior Backend & AI Engineer

## Summary
- Total Experience: 5.5 years in Python backend engineering and applied NLP/RAG systems.
- English: IELTS 7.0 (fluent client standups & technical writing).
- Availability: Immediate.

## Core Skills
- Languages: Python (5.5 yrs), SQL (5 yrs), Bash
- Frameworks: FastAPI (4 yrs), Pydantic, Celery, LlamaIndex (2 yrs)
- Databases: PostgreSQL + pgvector (4 yrs), Redis
- Infra: Docker, GitHub Actions, AWS ECS

## Work Experience
### FinTech Document Q&A Portal (2025 - Present)
- Built hybrid BM25 + pgvector retrieval API in FastAPI serving 1,200 internal analysts (p95 latency 380ms).
- Implemented page-level citation verification and PDF ingestion via PyMuPDF + OCR fallback.

### Multi-tenant Invoice Extraction API (2024 - 2025)
- Designed async FastAPI ingestion pipeline processing 40k invoices/day on Docker & PostgreSQL.

## Note on Gaps
- Has production LlamaIndex RAG experience; has NOT used LangGraph or Kubernetes in production.`),
			Metadata:  map[string]any{"employeeId": "emp_01", "mock": true},
			CreatedAt: now,
		},
		{
			RoomID:     roomID,
			EvKey:      "ev:cv_tran_thu_ha",
			SourceKind: "cv_raw",
			Title:      "CV: Tran Thu Ha — Senior AI / MLOps Engineer",
			SourceURL:  "mock://cv/tran_thu_ha.md",
			ContentText: strings.TrimSpace(`# Tran Thu Ha — Senior AI / MLOps Engineer

## Summary
- Total Experience: 4.5 years in Python, ML serving, and Kubernetes MLOps.
- English: Upper-Intermediate (B2).
- Availability: 2027-01-02.

## Core Skills
- Languages: Python (4.5 yrs)
- Frameworks: FastAPI (3 yrs), PyTorch (3.5 yrs), LangGraph (1 yr prototype/internal)
- Databases: PostgreSQL (2 yrs), Qdrant (1.5 yrs)
- Infra: Docker (3.5 yrs), Kubernetes (3.5 yrs), Prometheus

## Work Experience
### Healthcare Clinical Notes Assistant (2025)
- Developed internal multi-step retrieval agent using FastAPI and LangGraph for clinical summarization.
- Containerized inference workers on Kubernetes with GPU autoscaling.

### Kubeflow Model Serving Platform (2023 - 2024)
- Operated model pipelines on Kubernetes and Docker for 12 ML models.

## Note on Gaps
- Vector DB production experience is on Qdrant, not PostgreSQL pgvector.`),
			Metadata:  map[string]any{"employeeId": "emp_02", "mock": true},
			CreatedAt: now,
		},
		{
			RoomID:     roomID,
			EvKey:      "ev:cv_le_hoang_nam",
			SourceKind: "cv_raw",
			Title:      "CV: Le Hoang Nam — Mid Python Engineer",
			SourceURL:  "mock://cv/le_hoang_nam.md",
			ContentText: strings.TrimSpace(`# Le Hoang Nam — Mid Python Engineer

## Summary
- Total Experience: 3.0 years Python/Django backend development.
- English: B1+ (reading/writing strong, spoken conversational).
- Availability: Immediate.

## Core Skills
- Python (3 yrs), Django (3 yrs), PostgreSQL (2.5 yrs), Docker (2 yrs).

## Work Experience
### E-commerce Order Fulfillment Service (2024 - 2025)
- Built REST APIs in Django and Celery for order state synchronization.

## Note on Gaps
- No FastAPI, no pgvector, and no production RAG/LLM experience.`),
			Metadata:  map[string]any{"employeeId": "emp_03", "mock": true},
			CreatedAt: now,
		},
		{
			RoomID:     roomID,
			EvKey:      "ev:cv_pham_quoc_bao",
			SourceKind: "cv_raw",
			Title:      "CV: Pham Quoc Bao — Principal Systems & AI Engineer",
			SourceURL:  "mock://cv/pham_quoc_bao.md",
			ContentText: strings.TrimSpace(`# Pham Quoc Bao — Principal Systems & AI Engineer

## Summary
- Total Experience: 6.5 years building distributed backend systems in Python and Go.
- English: Fluent (C1).
- Availability: 2027-01-15.

## Core Skills
- Python (6 yrs), Go (4 yrs), FastAPI (3.5 yrs), PostgreSQL + pgvector (5 yrs), Kubernetes (4.5 yrs).

## Work Experience
### Enterprise Hybrid Search Engine (2025)
- Architected Python/FastAPI + pgvector semantic search cluster handling 8M indexed chunks.

### High-Throughput Telemetry Pipeline (2024)
- Built Go + Kubernetes event collector sustaining 50k events/sec.`),
			Metadata:  map[string]any{"employeeId": "emp_04", "mock": true},
			CreatedAt: now,
		},
	}
}
