package export

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// Exporter converts Markdown artifacts into Markdown, OOXML DOCX, and PDF.
type Exporter struct {
	LibreOfficeBin     string
	DisableLibreOffice bool
}

// NewExporter creates an Exporter that auto-detects LibreOffice if installed.
func NewExporter() *Exporter {
	loBin, _ := exec.LookPath("libreoffice")
	return &Exporter{
		LibreOfficeBin: loBin,
	}
}

// ExportMarkdown formats title and Markdown content cleanly as UTF-8 bytes.
func ExportMarkdown(title, md string) []byte {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSpace(norm)

	t := strings.TrimSpace(title)
	if t != "" {
		firstLine := norm
		if idx := strings.IndexByte(norm, '\n'); idx >= 0 {
			firstLine = norm[:idx]
		}
		if !strings.EqualFold(strings.TrimSpace(firstLine), "# "+t) {
			if norm == "" {
				norm = "# " + t
			} else {
				norm = "# " + t + "\n\n" + norm
			}
		}
	}
	if norm == "" {
		return []byte("\n")
	}
	return []byte(norm + "\n")
}

// ExportDOCX builds a valid OOXML .docx archive in pure Go from Markdown.
func ExportDOCX(title, md string) ([]byte, error) {
	fullMD := string(ExportMarkdown(title, md))
	blocks := parseMarkdownBlocks(fullMD)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := map[string]string{
		"[Content_Types].xml":          contentTypesXML,
		"_rels/.rels":                  rootRelsXML,
		"word/_rels/document.xml.rels": documentRelsXML,
		"word/styles.xml":              stylesXML,
		"word/numbering.xml":           numberingXML,
		"word/document.xml":            buildDocumentXML(blocks),
	}

	order := []string{
		"[Content_Types].xml",
		"_rels/.rels",
		"word/_rels/document.xml.rels",
		"word/styles.xml",
		"word/numbering.xml",
		"word/document.xml",
	}

	for _, name := range order {
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			return nil, fmt.Errorf("create zip entry %s: %w", name, err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			_ = zw.Close()
			return nil, fmt.Errorf("write zip entry %s: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("close docx zip: %w", err)
	}
	return buf.Bytes(), nil
}

// ExportPDF converts Markdown into PDF using LibreOffice on generated DOCX when
// available, falling back to a pure-Go %PDF-1.4 writer if LibreOffice fails or
// is unavailable.
func ExportPDF(title, md string) ([]byte, error) {
	return NewExporter().ExportPDF(context.Background(), title, md)
}

// ExportPDF converts Markdown into PDF using this Exporter's configuration.
func (e *Exporter) ExportPDF(ctx context.Context, title, md string) ([]byte, error) {
	docxBytes, err := ExportDOCX(title, md)
	if err != nil {
		return nil, err
	}

	if !e.DisableLibreOffice && strings.TrimSpace(e.LibreOfficeBin) != "" {
		if pdfBytes, loErr := convertDOCXToPDFViaLibreOffice(ctx, e.LibreOfficeBin, docxBytes); loErr == nil && bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
			return pdfBytes, nil
		}
	}

	fullMD := string(ExportMarkdown(title, md))
	return buildFallbackPDF14(fullMD), nil
}

func convertDOCXToPDFViaLibreOffice(ctx context.Context, loBin string, docxBytes []byte) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "workmesh-export-pdf-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	inPath := filepath.Join(tmpDir, "document.docx")
	outDir := filepath.Join(tmpDir, "out")
	profileDir := filepath.Join(tmpDir, "profile")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(inPath, docxBytes, 0o600); err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, loBin,
		"--headless",
		"--norestore",
		"--nofirststartwizard",
		"-env:UserInstallation=file://"+profileDir,
		"--convert-to", "pdf",
		"--outdir", outDir,
		inPath,
	)
	cmd.Env = append(os.Environ(), "HOME="+tmpDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("libreoffice pdf conversion failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	pdfPath := filepath.Join(outDir, "document.pdf")
	out, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, fmt.Errorf("read converted pdf: %w", err)
	}
	return out, nil
}

// --- Markdown Parser ---

type blockKind int

const (
	blockParagraph blockKind = iota
	blockHeading
	blockListItem
	blockCode
	blockTable
	blockHR
)

type mdBlock struct {
	Kind    blockKind
	Level   int        // for heading (1..3)
	Ordered bool       // for list item
	Text    string     // raw text for paragraph/heading/list item
	Lang    string     // for code block
	Lines   []string   // for code block
	Rows    [][]string // for table
}

type inlineSpan struct {
	Text string
	Bold bool
	Code bool
}

var (
	headingLineRe   = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	unorderedListRe = regexp.MustCompile(`^\s*[-*+]\s+(.+)$`)
	orderedListRe   = regexp.MustCompile(`^\s*\d+[.)]\s+(.+)$`)
	tableSepRe      = regexp.MustCompile(`^\s*\|?(?:\s*:?-+:?\s*\|)+\s*(?:\s*:?-+:?\s*\|?)?\s*$`)
	hrRe            = regexp.MustCompile(`^\s*(?:---+|___+|\*\*\*+)\s*$`)
)

func parseMarkdownBlocks(md string) []mdBlock {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var blocks []mdBlock
	var paraLines []string

	flushPara := func() {
		if len(paraLines) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(paraLines, " "))
		if text != "" {
			blocks = append(blocks, mdBlock{Kind: blockParagraph, Text: text})
		}
		paraLines = nil
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// Fenced code block
		if strings.HasPrefix(trimmed, "```") {
			flushPara()
			lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			i++
			var codeLines []string
			for i < len(lines) {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
					i++
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			blocks = append(blocks, mdBlock{Kind: blockCode, Lang: lang, Lines: codeLines})
			continue
		}

		// Blank line
		if trimmed == "" {
			flushPara()
			i++
			continue
		}

		// Horizontal rule
		if hrRe.MatchString(trimmed) {
			flushPara()
			blocks = append(blocks, mdBlock{Kind: blockHR})
			i++
			continue
		}

		// Heading
		if m := headingLineRe.FindStringSubmatch(trimmed); len(m) == 3 {
			flushPara()
			lvl := len(m[1])
			if lvl > 3 {
				lvl = 3
			}
			blocks = append(blocks, mdBlock{Kind: blockHeading, Level: lvl, Text: strings.TrimSpace(m[2])})
			i++
			continue
		}

		// Markdown table (current line has | and next line is separator)
		if strings.Contains(trimmed, "|") && i+1 < len(lines) && tableSepRe.MatchString(strings.TrimSpace(lines[i+1])) {
			flushPara()
			var rows [][]string
			rows = append(rows, splitTableRow(trimmed))
			i += 2 // skip header and separator
			for i < len(lines) {
				rowTrim := strings.TrimSpace(lines[i])
				if rowTrim == "" || !strings.Contains(rowTrim, "|") {
					break
				}
				rows = append(rows, splitTableRow(rowTrim))
				i++
			}
			blocks = append(blocks, mdBlock{Kind: blockTable, Rows: rows})
			continue
		}

		// Unordered list item
		if m := unorderedListRe.FindStringSubmatch(line); len(m) == 2 {
			flushPara()
			blocks = append(blocks, mdBlock{Kind: blockListItem, Ordered: false, Text: strings.TrimSpace(m[1])})
			i++
			continue
		}

		// Ordered list item
		if m := orderedListRe.FindStringSubmatch(line); len(m) == 2 {
			flushPara()
			blocks = append(blocks, mdBlock{Kind: blockListItem, Ordered: true, Text: strings.TrimSpace(m[1])})
			i++
			continue
		}

		paraLines = append(paraLines, trimmed)
		i++
	}
	flushPara()
	return blocks
}

func splitTableRow(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = strings.TrimSpace(p)
	}
	return out
}

func parseInlineSpans(s string) []inlineSpan {
	var spans []inlineSpan
	var plain strings.Builder

	flushPlain := func() {
		if plain.Len() > 0 {
			spans = append(spans, inlineSpan{Text: plain.String()})
			plain.Reset()
		}
	}

	i := 0
	n := len(s)
	for i < n {
		// Inline code `...`
		if s[i] == '`' {
			end := strings.IndexByte(s[i+1:], '`')
			if end >= 0 {
				flushPlain()
				spans = append(spans, inlineSpan{Text: s[i+1 : i+1+end], Code: true})
				i = i + 1 + end + 1
				continue
			}
		}
		// Bold **...**
		if i+1 < n && s[i] == '*' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "**")
			if end >= 0 {
				flushPlain()
				spans = append(spans, inlineSpan{Text: s[i+2 : i+2+end], Bold: true})
				i = i + 2 + end + 2
				continue
			}
		}
		plain.WriteByte(s[i])
		i++
	}
	flushPlain()
	if len(spans) == 0 {
		spans = append(spans, inlineSpan{Text: ""})
	}
	return spans
}

// --- OOXML DOCX XML Builders ---

func xmlEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			// Filter invalid XML 1.0 control chars
			if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r != 0xFFFE && r != 0xFFFF) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func writeRunsXML(b *bytes.Buffer, spans []inlineSpan, forceBold bool) {
	for _, sp := range spans {
		b.WriteString("<w:r>")
		if sp.Code {
			b.WriteString(`<w:rPr><w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/><w:shd w:val="clear" w:color="auto" w:fill="F1F5F9"/></w:rPr>`)
		} else if sp.Bold || forceBold {
			b.WriteString(`<w:rPr><w:b/></w:rPr>`)
		}
		b.WriteString(`<w:t xml:space="preserve">`)
		b.WriteString(xmlEscape(sp.Text))
		b.WriteString(`</w:t></w:r>`)
	}
}

func buildDocumentXML(blocks []mdBlock) string {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)

	for _, blk := range blocks {
		switch blk.Kind {
		case blockHeading:
			style := fmt.Sprintf("Heading%d", blk.Level)
			b.WriteString(`<w:p><w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`)
			writeRunsXML(&b, parseInlineSpans(blk.Text), false)
			b.WriteString(`</w:p>`)

		case blockParagraph:
			b.WriteString(`<w:p>`)
			writeRunsXML(&b, parseInlineSpans(blk.Text), false)
			b.WriteString(`</w:p>`)

		case blockListItem:
			numID := "1"
			if blk.Ordered {
				numID = "2"
			}
			b.WriteString(`<w:p><w:pPr><w:pStyle w:val="ListParagraph"/><w:numPr><w:ilvl w:val="0"/><w:numId w:val="` + numID + `"/></w:numPr></w:pPr>`)
			writeRunsXML(&b, parseInlineSpans(blk.Text), false)
			b.WriteString(`</w:p>`)

		case blockCode:
			if len(blk.Lines) == 0 {
				b.WriteString(`<w:p><w:pPr><w:pStyle w:val="CodeBlock"/></w:pPr><w:r><w:t></w:t></w:r></w:p>`)
			} else {
				for _, line := range blk.Lines {
					b.WriteString(`<w:p><w:pPr><w:pStyle w:val="CodeBlock"/></w:pPr>`)
					b.WriteString(`<w:r><w:rPr><w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/></w:rPr><w:t xml:space="preserve">`)
					b.WriteString(xmlEscape(line))
					b.WriteString(`</w:t></w:r></w:p>`)
				}
			}

		case blockTable:
			if len(blk.Rows) == 0 {
				continue
			}
			cols := 0
			for _, r := range blk.Rows {
				if len(r) > cols {
					cols = len(r)
				}
			}
			if cols == 0 {
				continue
			}
			colWidth := 9000 / cols
			b.WriteString(`<w:tbl><w:tblPr><w:tblW w:w="9000" w:type="dxa"/><w:tblBorders>`)
			for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
				b.WriteString(`<w:` + side + ` w:val="single" w:sz="4" w:space="0" w:color="CBD5E1"/>`)
			}
			b.WriteString(`</w:tblBorders></w:tblPr><w:tblGrid>`)
			for c := 0; c < cols; c++ {
				b.WriteString(fmt.Sprintf(`<w:gridCol w:w="%d"/>`, colWidth))
			}
			b.WriteString(`</w:tblGrid>`)
			for rIdx, row := range blk.Rows {
				b.WriteString(`<w:tr>`)
				for c := 0; c < cols; c++ {
					cellText := ""
					if c < len(row) {
						cellText = row[c]
					}
					b.WriteString(fmt.Sprintf(`<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/>`, colWidth))
					if rIdx == 0 {
						b.WriteString(`<w:shd w:val="clear" w:color="auto" w:fill="E2E8F0"/>`)
					}
					b.WriteString(`</w:tcPr><w:p>`)
					writeRunsXML(&b, parseInlineSpans(cellText), rIdx == 0)
					b.WriteString(`</w:p></w:tc>`)
				}
				b.WriteString(`</w:tr>`)
			}
			b.WriteString(`</w:tbl>`)

		case blockHR:
			b.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="CBD5E1"/></w:pBdr></w:pPr></w:p>`)
		}
	}

	b.WriteString(`<w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>`)
	b.WriteString(`</w:body></w:document>`)
	return b.String()
}

const contentTypesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
  <Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>
</Types>`

const rootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`

const documentRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>
</Relationships>`

const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:style w:type="paragraph" w:default="1" w:styleId="Normal">
    <w:name w:val="Normal"/>
    <w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr>
    <w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri"/><w:sz w:val="22"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading1">
    <w:name w:val="heading 1"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:keepNext/><w:spacing w:before="240" w:after="120"/></w:pPr>
    <w:rPr><w:b/><w:sz w:val="36"/><w:color w:val="0F172A"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading2">
    <w:name w:val="heading 2"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:keepNext/><w:spacing w:before="200" w:after="80"/></w:pPr>
    <w:rPr><w:b/><w:sz w:val="28"/><w:color w:val="1E293B"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="Heading3">
    <w:name w:val="heading 3"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:keepNext/><w:spacing w:before="160" w:after="60"/></w:pPr>
    <w:rPr><w:b/><w:sz w:val="24"/><w:color w:val="334155"/></w:rPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="ListParagraph">
    <w:name w:val="List Paragraph"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr><w:ind w:left="720" w:hanging="360"/><w:spacing w:after="60"/></w:pPr>
  </w:style>
  <w:style w:type="paragraph" w:styleId="CodeBlock">
    <w:name w:val="Code Block"/>
    <w:basedOn w:val="Normal"/>
    <w:pPr>
      <w:shd w:val="clear" w:color="auto" w:fill="F4F4F5"/>
      <w:ind w:left="240" w:right="240"/>
      <w:spacing w:before="0" w:after="40" w:line="240" w:lineRule="auto"/>
    </w:pPr>
    <w:rPr><w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/><w:sz w:val="19"/></w:rPr>
  </w:style>
</w:styles>`

const numberingXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:abstractNum w:abstractNumId="1">
    <w:lvl w:ilvl="0">
      <w:start w:val="1"/>
      <w:numFmt w:val="bullet"/>
      <w:lvlText w:val="•"/>
      <w:lvlJc w:val="left"/>
      <w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr>
    </w:lvl>
  </w:abstractNum>
  <w:abstractNum w:abstractNumId="2">
    <w:lvl w:ilvl="0">
      <w:start w:val="1"/>
      <w:numFmt w:val="decimal"/>
      <w:lvlText w:val="%1."/>
      <w:lvlJc w:val="left"/>
      <w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr>
    </w:lvl>
  </w:abstractNum>
  <w:num w:numId="1"><w:abstractNumId w:val="1"/></w:num>
  <w:num w:numId="2"><w:abstractNumId w:val="2"/></w:num>
</w:numbering>`

// --- Pure-Go Minimal Valid %PDF-1.4 Fallback Writer ---

type pdfLine struct {
	Font    string // /F1 (Helvetica), /F2 (Helvetica-Bold), /F3 (Courier)
	Size    int
	Text    string
	Indent  int
	Leading int
}

func buildFallbackPDF14(md string) []byte {
	blocks := parseMarkdownBlocks(md)
	var lines []pdfLine

	addWrapped := func(font string, size, indent, leading int, text string, maxChars int) {
		ascii := transliterateASCII(text)
		wrapped := wrapText(ascii, maxChars)
		for _, w := range wrapped {
			lines = append(lines, pdfLine{Font: font, Size: size, Text: w, Indent: indent, Leading: leading})
		}
	}

	for _, blk := range blocks {
		switch blk.Kind {
		case blockHeading:
			size, lead, maxC := 12, 16, 78
			switch blk.Level {
			case 1:
				size, lead, maxC = 17, 22, 54
			case 2:
				size, lead, maxC = 14, 18, 66
			}
			lines = append(lines, pdfLine{Font: "/F2", Size: size, Text: "", Indent: 54, Leading: 6})
			addWrapped("/F2", size, 54, lead, stripInlineMarkers(blk.Text), maxC)

		case blockParagraph:
			addWrapped("/F1", 10, 54, 14, stripInlineMarkers(blk.Text), 88)
			lines = append(lines, pdfLine{Font: "/F1", Size: 10, Text: "", Indent: 54, Leading: 6})

		case blockListItem:
			prefix := "- "
			if blk.Ordered {
				prefix = "* "
			}
			addWrapped("/F1", 10, 66, 14, prefix+stripInlineMarkers(blk.Text), 84)

		case blockCode:
			for _, cl := range blk.Lines {
				addWrapped("/F3", 9, 64, 12, cl, 84)
			}
			lines = append(lines, pdfLine{Font: "/F1", Size: 10, Text: "", Indent: 54, Leading: 6})

		case blockTable:
			for rIdx, row := range blk.Rows {
				rowStr := "| " + strings.Join(row, " | ") + " |"
				font := "/F3"
				if rIdx == 0 {
					font = "/F2"
				}
				addWrapped(font, 9, 54, 13, stripInlineMarkers(rowStr), 88)
				if rIdx == 0 {
					addWrapped("/F3", 9, 54, 12, strings.Repeat("-", min(len(rowStr), 80)), 88)
				}
			}
			lines = append(lines, pdfLine{Font: "/F1", Size: 10, Text: "", Indent: 54, Leading: 6})

		case blockHR:
			lines = append(lines, pdfLine{Font: "/F3", Size: 9, Text: strings.Repeat("-", 72), Indent: 54, Leading: 14})
		}
	}

	if len(lines) == 0 {
		lines = append(lines, pdfLine{Font: "/F1", Size: 10, Text: " ", Indent: 54, Leading: 14})
	}

	// Paginate lines across US Letter 612 x 792
	const (
		pageTopY    = 742
		pageBottomY = 54
	)
	var pages [][]pdfLine
	var curPage []pdfLine
	y := pageTopY
	for _, ln := range lines {
		if y-ln.Leading < pageBottomY && len(curPage) > 0 {
			pages = append(pages, curPage)
			curPage = nil
			y = pageTopY
		}
		curPage = append(curPage, ln)
		y -= ln.Leading
	}
	if len(curPage) > 0 {
		pages = append(pages, curPage)
	}

	// Build PDF objects:
	// 1: Catalog
	// 2: Pages
	// 3: Font F1 (Helvetica)
	// 4: Font F2 (Helvetica-Bold)
	// 5: Font F3 (Courier)
	// For each page i (0..N-1):
	//   pageObj = 6 + i*2
	//   contentObj = 7 + i*2
	objects := make([]string, 0, 5+len(pages)*2)
	pageRefs := make([]string, len(pages))
	for i := range pages {
		pageRefs[i] = fmt.Sprintf("%d 0 R", 6+i*2)
	}

	objects = append(objects,
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		fmt.Sprintf("2 0 obj\n<< /Type /Pages /Kids [%s] /Count %d >>\nendobj\n", strings.Join(pageRefs, " "), len(pages)),
		"3 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
		"4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>\nendobj\n",
		"5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>\nendobj\n",
	)

	for i, pg := range pages {
		pageObjNum := 6 + i*2
		contentObjNum := 7 + i*2

		var stream bytes.Buffer
		curY := pageTopY
		for _, ln := range pg {
			if ln.Text != "" {
				stream.WriteString("BT\n")
				stream.WriteString(fmt.Sprintf("%s %d Tf\n", ln.Font, ln.Size))
				stream.WriteString(fmt.Sprintf("1 0 0 1 %d %d Tm\n", ln.Indent, curY))
				stream.WriteString("(" + escapePDFLiteral(ln.Text) + ") Tj\n")
				stream.WriteString("ET\n")
			}
			curY -= ln.Leading
		}
		streamStr := stream.String()

		objects = append(objects,
			fmt.Sprintf("%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R >> >> /Contents %d 0 R >>\nendobj\n", pageObjNum, contentObjNum),
			fmt.Sprintf("%d 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", contentObjNum, len(streamStr), streamStr),
		)
	}

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = pdf.Len()
		pdf.WriteString(obj)
	}

	xrefStart := pdf.Len()
	pdf.WriteString(fmt.Sprintf("xref\n0 %d\n", len(objects)+1))
	pdf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		pdf.WriteString(fmt.Sprintf("%010d 00000 n \n", offsets[i]))
	}
	pdf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefStart))
	return pdf.Bytes()
}

func escapePDFLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	return b.String()
}

func stripInlineMarkers(s string) string {
	spans := parseInlineSpans(s)
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.Text)
	}
	return b.String()
}

func wrapText(s string, maxChars int) []string {
	if maxChars <= 0 || len(s) <= maxChars {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	var cur strings.Builder
	for _, w := range words {
		if cur.Len() == 0 {
			for len(w) > maxChars {
				lines = append(lines, w[:maxChars])
				w = w[maxChars:]
			}
			cur.WriteString(w)
			continue
		}
		if cur.Len()+1+len(w) <= maxChars {
			cur.WriteByte(' ')
			cur.WriteString(w)
			continue
		}
		lines = append(lines, cur.String())
		cur.Reset()
		for len(w) > maxChars {
			lines = append(lines, w[:maxChars])
			w = w[maxChars:]
		}
		cur.WriteString(w)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

var vnTranslit = strings.NewReplacer(
	"à", "a", "á", "a", "ả", "a", "ã", "a", "ạ", "a",
	"ă", "a", "ằ", "a", "ắ", "a", "ẳ", "a", "ẵ", "a", "ặ", "a",
	"â", "a", "ầ", "a", "ấ", "a", "ẩ", "a", "ẫ", "a", "ậ", "a",
	"À", "A", "Á", "A", "Ả", "A", "Ã", "A", "Ạ", "A",
	"Ă", "A", "Ằ", "A", "Ắ", "A", "Ẳ", "A", "Ẵ", "A", "Ặ", "A",
	"Â", "A", "Ầ", "A", "Ấ", "A", "Ẩ", "A", "Ẫ", "A", "Ậ", "A",
	"è", "e", "é", "e", "ẻ", "e", "ẽ", "e", "ẹ", "e",
	"ê", "e", "ề", "e", "ế", "e", "ể", "e", "ễ", "e", "ệ", "e",
	"È", "E", "É", "E", "Ẻ", "E", "Ẽ", "E", "Ẹ", "E",
	"Ê", "E", "Ề", "E", "Ế", "E", "Ể", "E", "Ễ", "E", "Ệ", "E",
	"ì", "i", "í", "i", "ỉ", "i", "ĩ", "i", "ị", "i",
	"Ì", "I", "Í", "I", "Ỉ", "I", "Ĩ", "I", "Ị", "I",
	"ò", "o", "ó", "o", "ỏ", "o", "õ", "o", "ọ", "o",
	"ô", "o", "ồ", "o", "ố", "o", "ổ", "o", "ỗ", "o", "ộ", "o",
	"ơ", "o", "ờ", "o", "ớ", "o", "ở", "o", "ỡ", "o", "ợ", "o",
	"Ò", "O", "Ó", "O", "Ỏ", "O", "Õ", "O", "Ọ", "O",
	"Ô", "O", "Ồ", "O", "Ố", "O", "Ổ", "O", "Ỗ", "O", "Ộ", "O",
	"Ơ", "O", "Ờ", "O", "Ớ", "O", "Ở", "O", "Ỡ", "O", "Ợ", "O",
	"ù", "u", "ú", "u", "ủ", "u", "ũ", "u", "ụ", "u",
	"ư", "u", "ừ", "u", "ứ", "u", "ử", "u", "ữ", "u", "ự", "u",
	"Ù", "U", "Ú", "U", "Ủ", "U", "Ũ", "U", "Ụ", "U",
	"Ư", "U", "Ừ", "U", "Ứ", "U", "Ử", "U", "Ữ", "U", "Ự", "U",
	"ỳ", "y", "ý", "y", "ỷ", "y", "ỹ", "y", "ỵ", "y",
	"Ỳ", "Y", "Ý", "Y", "Ỷ", "Y", "Ỹ", "Y", "Ỵ", "Y",
	"đ", "d", "Đ", "D",
	"—", "-", "–", "-", "“", `"`, "”", `"`, "’", `'`, "‘", `'`, "•", "*", "↔", "<->", "→", "->",
)

func transliterateASCII(s string) string {
	s = vnTranslit.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		} else if unicode.IsSpace(r) {
			b.WriteByte(' ')
		} else {
			b.WriteByte('?')
		}
	}
	return strings.TrimSpace(b.String())
}
