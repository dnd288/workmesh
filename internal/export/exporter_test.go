package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

const sampleMarkdown = `
# Overview

This proposal covers **AI Knowledge Portal** with ` + "`pgvector`" + ` hybrid search.

## Scope & Architecture

- Ingestion pipeline for PDF and DOCX
- Role-based access control

1. Phase 1 Discovery
2. Phase 2 Delivery

### Pricing Summary

| Role | Man-Days | Total USD |
| :--- | ---: | ---: |
| BA Senior | 18 | 6120 |
| SA Principal | 15 | 7200 |

` + "```go\nfunc Health() string {\n\treturn \"ok\"\n}\n```\n"

func TestExportMarkdown(t *testing.T) {
	out := string(ExportMarkdown("Deal #42 Proposal", "## Exec Summary\n\nReady for review."))
	if !strings.HasPrefix(out, "# Deal #42 Proposal\n\n## Exec Summary") {
		t.Fatalf("unexpected markdown export:\n%s", out)
	}
	// Should not duplicate title if already present
	out2 := string(ExportMarkdown("Overview", "# Overview\n\nBody"))
	if strings.Count(out2, "# Overview") != 1 {
		t.Fatalf("title was duplicated:\n%s", out2)
	}
}

func TestExportDOCX_ValidOOXMLStructure(t *testing.T) {
	docxBytes, err := ExportDOCX("Deal #42 Proposal", sampleMarkdown)
	if err != nil {
		t.Fatalf("ExportDOCX failed: %v", err)
	}
	if len(docxBytes) < 500 {
		t.Fatalf("docx surprisingly small: %d bytes", len(docxBytes))
	}

	zr, err := zip.NewReader(bytes.NewReader(docxBytes), int64(len(docxBytes)))
	if err != nil {
		t.Fatalf("open docx zip: %v", err)
	}

	requiredFiles := map[string]bool{
		"[Content_Types].xml":          false,
		"_rels/.rels":                  false,
		"word/_rels/document.xml.rels": false,
		"word/styles.xml":              false,
		"word/numbering.xml":           false,
		"word/document.xml":            false,
	}

	var docXML string
	for _, f := range zr.File {
		if _, ok := requiredFiles[f.Name]; ok {
			requiredFiles[f.Name] = true
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}

		// Verify every XML entry is strictly well-formed XML
		dec := xml.NewDecoder(bytes.NewReader(raw))
		for {
			if _, err := dec.Token(); err != nil {
				if err == io.EOF {
					break
				}
				t.Fatalf("malformed XML in %s: %v\n%s", f.Name, err, string(raw))
			}
		}
		if f.Name == "word/document.xml" {
			docXML = string(raw)
		}
	}

	for name, seen := range requiredFiles {
		if !seen {
			t.Fatalf("missing required OOXML file %s", name)
		}
	}

	for _, want := range []string{
		`w:val="Heading1"`,
		`w:val="Heading2"`,
		`w:val="Heading3"`,
		`w:val="CodeBlock"`,
		`<w:b/>`,
		`Courier New`,
		`<w:numId w:val="1"/>`,
		`<w:numId w:val="2"/>`,
		`<w:tbl>`,
		`AI Knowledge Portal`,
		`pgvector`,
		`SA Principal`,
	} {
		if !strings.Contains(docXML, want) {
			t.Fatalf("expected %q in word/document.xml", want)
		}
	}
}

func TestExportPDF_PureGoFallback(t *testing.T) {
	exp := &Exporter{DisableLibreOffice: true}

	// Build a long multi-page document to verify pagination & xref table integrity
	var longMD strings.Builder
	longMD.WriteString(sampleMarkdown)
	longMD.WriteString("\n## Detailed Appendix (Báo cáo)\n\n")
	for i := 1; i <= 80; i++ {
		longMD.WriteString("- Requirement line item for verification and pagination test.\n")
	}

	pdfBytes, err := exp.ExportPDF(context.Background(), "Deal #42 Proposal", longMD.String())
	if err != nil {
		t.Fatalf("ExportPDF fallback failed: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4\n")) {
		t.Fatalf("expected %%PDF-1.4 header, got %q", string(pdfBytes[:min(len(pdfBytes), 20)]))
	}
	if !bytes.Contains(pdfBytes, []byte("xref\n")) || !bytes.Contains(pdfBytes, []byte("%%EOF")) {
		t.Fatalf("missing xref or EOF trailer in fallback PDF")
	}
	if !bytes.Contains(pdfBytes, []byte("/Count 2")) && !bytes.Contains(pdfBytes, []byte("/Count 3")) {
		t.Fatalf("expected multi-page PDF (/Count >= 2), got:\n%s", string(pdfBytes[:min(len(pdfBytes), 600)]))
	}
	if !bytes.Contains(pdfBytes, []byte("AI Knowledge Portal")) || !bytes.Contains(pdfBytes, []byte("Bao cao")) {
		t.Fatalf("expected rendered ASCII/transliterated text in fallback PDF")
	}
}
