package adapter

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"workmesh/internal/domain"
)

const (
	defaultLongDocThreshold  = 1500
	defaultMinSectionsForTOC = 2
)

// DocNormalizer normalizes .md, .txt, .json, .pdf, .docx, and .doc files into
// clean UTF-8 Markdown/text and automatically prepends a Table of Contents on
// multi-section or long documents.
type DocNormalizer struct {
	PdftotextBin         string
	LibreOfficeBin       string
	AntiwordBin          string
	LongDocThreshold     int
	MinSectionsForTOC    int
	DisableExternalTools bool
}

// NewDocNormalizer creates a DocNormalizer with auto-discovered optional CLI binaries.
func NewDocNormalizer() *DocNormalizer {
	pdfBin, _ := exec.LookPath("pdftotext")
	loBin, _ := exec.LookPath("libreoffice")
	awBin, _ := exec.LookPath("antiword")
	return &DocNormalizer{
		PdftotextBin:      pdfBin,
		LibreOfficeBin:    loBin,
		AntiwordBin:       awBin,
		LongDocThreshold:  defaultLongDocThreshold,
		MinSectionsForTOC: defaultMinSectionsForTOC,
	}
}

// NormalizeFile reads path from disk and normalizes it according to its file extension.
func (d *DocNormalizer) NormalizeFile(ctx context.Context, path string) (NormalizedDocument, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return NormalizedDocument{}, fmt.Errorf("read file %s: %w", path, err)
	}
	doc, err := d.NormalizeBytes(ctx, path, data)
	if err != nil {
		return NormalizedDocument{}, err
	}
	doc.SourcePath = path
	return doc, nil
}

// NormalizeBytes normalizes raw bytes using the extension of filename.
func (d *DocNormalizer) NormalizeBytes(ctx context.Context, filename string, data []byte) (NormalizedDocument, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	base := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	if base == "" {
		base = "document"
	}

	var (
		rawText string
		method  string
		err     error
	)

	switch ext {
	case ".md", ".markdown", ".txt", ".text", ".csv", ".log", ".yaml", ".yml":
		rawText = cleanText(decodeTextBytes(data))
		method = "direct"
	case ".json":
		rawText = normalizeJSONText(data)
		method = "json"
	case ".docx":
		rawText, err = extractDOCXMarkdown(data)
		method = "pure_go_docx"
	case ".pdf":
		rawText, method, err = d.extractPDFText(ctx, data)
	case ".doc":
		rawText, method, err = d.extractLegacyDocText(ctx, filename, data)
	default:
		if utf8.Valid(data) {
			rawText = cleanText(string(data))
			method = "direct_utf8"
		} else {
			return NormalizedDocument{}, fmt.Errorf("unsupported document extension %q", ext)
		}
	}
	if err != nil {
		return NormalizedDocument{}, fmt.Errorf("normalize %s (%s): %w", filepath.Base(filename), ext, err)
	}

	rawText = strings.TrimSpace(rawText)
	if rawText == "" {
		rawText = fmt.Sprintf("*(Empty document: %s)*", filepath.Base(filename))
	}

	withTOC, toc, sections := d.ensureTOC(rawText)
	title := inferDocTitle(base, sections)

	return NormalizedDocument{
		SourcePath: filename,
		Title:      title,
		Format:     ext,
		Method:     method,
		ContentMD:  withTOC,
		TOC:        toc,
		Sections:   sections,
		WordCount:  len(strings.Fields(withTOC)),
		SHA256:     domain.SHA256Hex(withTOC),
	}, nil
}

func decodeTextBytes(data []byte) string {
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		return decodeUTF16(data[2:], binary.LittleEndian)
	}
	if len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF {
		return decodeUTF16(data[2:], binary.BigEndian)
	}
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
	}
	if utf8.Valid(data) {
		return string(data)
	}
	return strings.ToValidUTF8(string(data), "?")
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u16 := make([]uint16, len(b)/2)
	for i := range u16 {
		u16[i] = order.Uint16(b[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}

func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\f':
			b.WriteString("\n\n---\n\n")
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeJSONText(data []byte) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, trimmed, "", "  "); err == nil {
		return "```json\n" + buf.String() + "\n```"
	}
	return cleanText(decodeTextBytes(data))
}

func inferDocTitle(fallback string, sections []DocSection) string {
	for _, sec := range sections {
		if sec.Level == 1 && sec.Title != "" && !strings.EqualFold(sec.Title, "Table of Contents") {
			return sec.Title
		}
	}
	for _, sec := range sections {
		if sec.Title != "" && !strings.EqualFold(sec.Title, "Table of Contents") {
			return sec.Title
		}
	}
	return fallback
}

// --- TOC extraction & prepending ---

var (
	mdHeadingRe       = regexp.MustCompile(`^(#{1,4})\s+(.+?)\s*#*\s*$`)
	numberedHeadingRe = regexp.MustCompile(`^(\d+(?:\.\d+){0,2})[.)]\s+([A-ZÀ-Ỹ0-9][^\n]{2,90})$`)
	chapterHeadingRe  = regexp.MustCompile(`^(?i)(chapter|section|part|phần|chương|mục)\s+[0-9ivxlcdm]+[\s:.\-–]+.{2,90}$`)
	nonAnchorRe       = regexp.MustCompile(`[^a-z0-9\s_-]+`)
)

func (d *DocNormalizer) thresholdChars() int {
	if d.LongDocThreshold > 0 {
		return d.LongDocThreshold
	}
	return defaultLongDocThreshold
}

func (d *DocNormalizer) minSections() int {
	if d.MinSectionsForTOC > 0 {
		return d.MinSectionsForTOC
	}
	return defaultMinSectionsForTOC
}

func (d *DocNormalizer) ensureTOC(content string) (string, string, []DocSection) {
	// If the document already begins with a Table of Contents, keep as-is and just parse sections.
	if hasExistingTOC(content) {
		sections := extractSections(content)
		return content, "", sections
	}

	sections := extractSections(content)
	if len(sections) == 0 {
		promoted := promotePlainTextHeadings(content)
		if promoted != content {
			content = promoted
			sections = extractSections(content)
		}
	}

	isLong := len(content) >= d.thresholdChars()
	if len(sections) == 0 && isLong {
		// Long unstructured text: synthesize chunk markers so agents can jump cleanly.
		content = injectChunkSections(content, 60)
		sections = extractSections(content)
	}

	needTOC := len(sections) >= d.minSections() || (isLong && len(sections) >= 1)
	if !needTOC {
		return content, "", sections
	}

	// Calculate line offset caused by prepending TOC.
	tocLinesCount := len(sections) + 3 // "## Table of Contents\n" + lines + "\n\n"
	var tocBuf strings.Builder
	tocBuf.WriteString("## Table of Contents\n")
	adjusted := make([]DocSection, len(sections))
	for i, sec := range sections {
		adj := sec
		adj.Line = sec.Line + tocLinesCount
		adjusted[i] = adj
		indent := strings.Repeat("  ", max(0, sec.Level-1))
		tocBuf.WriteString(fmt.Sprintf("%s- [%s](#%s) (line %d)\n", indent, sec.Title, sec.Anchor, adj.Line))
	}
	tocStr := strings.TrimSpace(tocBuf.String())
	return tocStr + "\n\n" + content, tocStr, adjusted
}

func hasExistingTOC(content string) bool {
	lines := strings.Split(content, "\n")
	limit := min(len(lines), 15)
	for i := 0; i < limit; i++ {
		l := strings.TrimSpace(strings.ToLower(lines[i]))
		if l == "## table of contents" || l == "# table of contents" {
			return true
		}
	}
	return false
}

func extractSections(content string) []DocSection {
	lines := strings.Split(content, "\n")
	var out []DocSection
	inCode := false
	seenAnchors := map[string]int{}
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		m := mdHeadingRe.FindStringSubmatch(trimmed)
		if len(m) != 3 {
			continue
		}
		title := strings.TrimSpace(m[2])
		if strings.EqualFold(title, "Table of Contents") {
			continue
		}
		anchor := slugifyAnchor(title)
		if cnt := seenAnchors[anchor]; cnt > 0 {
			seenAnchors[anchor] = cnt + 1
			anchor = fmt.Sprintf("%s-%d", anchor, cnt)
		} else {
			seenAnchors[anchor] = 1
		}
		out = append(out, DocSection{
			Level:  len(m[1]),
			Title:  title,
			Anchor: anchor,
			Line:   idx + 1,
		})
	}
	return out
}

func promotePlainTextHeadings(content string) string {
	lines := strings.Split(content, "\n")
	var out []string
	inCode := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			out = append(out, line)
			continue
		}
		if inCode || trimmed == "" {
			out = append(out, line)
			continue
		}
		prevBlank := i == 0 || strings.TrimSpace(lines[i-1]) == ""
		nextBlank := i == len(lines)-1 || strings.TrimSpace(lines[i+1]) == ""
		if chapterHeadingRe.MatchString(trimmed) && prevBlank {
			out = append(out, "## "+trimmed)
			continue
		}
		if m := numberedHeadingRe.FindStringSubmatch(trimmed); len(m) == 3 && prevBlank {
			depth := strings.Count(m[1], ".") + 1
			if depth > 3 {
				depth = 3
			}
			out = append(out, strings.Repeat("#", depth)+" "+trimmed)
			continue
		}
		if prevBlank && nextBlank && isAllCapsHeader(trimmed) {
			out = append(out, "## "+trimmed)
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func isAllCapsHeader(s string) bool {
	if len(s) < 4 || len(s) > 80 || strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		return false
	}
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsLower(r) {
				return false
			}
		}
	}
	return letters >= 3
}

func injectChunkSections(content string, linesPerChunk int) string {
	lines := strings.Split(content, "\n")
	if len(lines) <= linesPerChunk {
		return "### Section 1 (Lines 1-" + strconv.Itoa(len(lines)) + ")\n\n" + content
	}
	var out []string
	chunk := 1
	for i := 0; i < len(lines); i += linesPerChunk {
		end := min(i+linesPerChunk, len(lines))
		out = append(out, fmt.Sprintf("### Section %d (Lines %d-%d)", chunk, i+1, end), "")
		out = append(out, lines[i:end]...)
		out = append(out, "")
		chunk++
	}
	return strings.Join(out, "\n")
}

func slugifyAnchor(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonAnchorRe.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), "-")
	if s == "" {
		return "section"
	}
	return s
}

// --- Pure-Go DOCX parser (archive/zip + encoding/xml) ---

func extractDOCXMarkdown(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("open docx zip: %w", err)
	}
	var docFile *zip.File
	var extraFiles []*zip.File
	for _, f := range zr.File {
		switch {
		case f.Name == "word/document.xml":
			docFile = f
		case strings.HasPrefix(f.Name, "word/footnotes") && strings.HasSuffix(f.Name, ".xml"):
			extraFiles = append(extraFiles, f)
		}
	}
	if docFile == nil {
		return "", fmt.Errorf("missing word/document.xml in docx archive")
	}

	sort.Slice(extraFiles, func(i, j int) bool { return extraFiles[i].Name < extraFiles[j].Name })

	mainMD, err := parseWordprocessingXML(docFile)
	if err != nil {
		return "", err
	}
	var parts []string
	if strings.TrimSpace(mainMD) != "" {
		parts = append(parts, mainMD)
	}
	for _, ef := range extraFiles {
		if extraMD, err := parseWordprocessingXML(ef); err == nil && strings.TrimSpace(extraMD) != "" {
			parts = append(parts, extraMD)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func parseWordprocessingXML(f *zip.File) (string, error) {
	rc, err := f.Open()
	if err != nil {
		return "", fmt.Errorf("open %s: %w", f.Name, err)
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var blocks []string

	type paraState struct {
		active   bool
		style    string
		isList   bool
		text     strings.Builder
		runBold  bool
		runCode  bool
		inRunPr  bool
		inParaPr bool
		inText   bool
	}
	type tableState struct {
		active bool
		rows   [][]string
		curRow []string
		inCell bool
		cell   strings.Builder
	}

	var p paraState
	var tbl tableState

	flushRunText := func(raw string) {
		if !p.active || raw == "" {
			return
		}
		target := &p.text
		if tbl.active && tbl.inCell {
			target = &tbl.cell
		}
		switch {
		case p.runCode:
			target.WriteString("`" + raw + "`")
		case p.runBold && !strings.HasPrefix(strings.ToLower(p.style), "heading") && !strings.EqualFold(p.style, "title"):
			target.WriteString("**" + raw + "**")
		default:
			target.WriteString(raw)
		}
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse %s: %w", f.Name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tbl":
				tbl = tableState{active: true}
			case "tr":
				if tbl.active {
					tbl.curRow = nil
				}
			case "tc":
				if tbl.active {
					tbl.inCell = true
					tbl.cell.Reset()
				}
			case "p":
				p = paraState{active: true}
			case "pPr":
				if p.active {
					p.inParaPr = true
				}
			case "pStyle":
				if p.inParaPr {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							p.style = a.Value
						}
					}
				}
			case "numPr":
				if p.inParaPr {
					p.isList = true
				}
			case "r":
				if p.active {
					p.runBold = false
					p.runCode = false
				}
			case "rPr":
				if p.active {
					p.inRunPr = true
				}
			case "b":
				if p.inRunPr {
					val := "true"
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							val = strings.ToLower(a.Value)
						}
					}
					p.runBold = val != "false" && val != "0"
				}
			case "rFonts":
				if p.inRunPr {
					for _, a := range t.Attr {
						if a.Name.Local == "ascii" || a.Name.Local == "hAnsi" {
							low := strings.ToLower(a.Value)
							if strings.Contains(low, "courier") || strings.Contains(low, "consolas") || strings.Contains(low, "mono") {
								p.runCode = true
							}
						}
					}
				}
			case "t", "instrText":
				if p.active {
					p.inText = true
				}
			case "tab":
				flushRunText("\t")
			case "br", "cr":
				if tbl.active && tbl.inCell {
					tbl.cell.WriteString(" ")
				} else if p.active {
					p.text.WriteString("\n")
				}
			}
		case xml.CharData:
			if p.active && p.inText {
				flushRunText(string(t))
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t", "instrText":
				p.inText = false
			case "rPr":
				p.inRunPr = false
			case "r":
				p.runBold = false
				p.runCode = false
			case "pPr":
				p.inParaPr = false
			case "p":
				if tbl.active && tbl.inCell {
					if tbl.cell.Len() > 0 && !strings.HasSuffix(tbl.cell.String(), " ") {
						tbl.cell.WriteString(" ")
					}
				} else {
					line := strings.TrimSpace(p.text.String())
					if line != "" {
						blocks = append(blocks, formatDOCXParagraph(p.style, p.isList, line))
					}
				}
				p = paraState{}
			case "tc":
				if tbl.active && tbl.inCell {
					cellText := strings.Join(strings.Fields(tbl.cell.String()), " ")
					cellText = strings.ReplaceAll(cellText, "|", `\|`)
					tbl.curRow = append(tbl.curRow, cellText)
					tbl.inCell = false
				}
			case "tr":
				if tbl.active && len(tbl.curRow) > 0 {
					tbl.rows = append(tbl.rows, tbl.curRow)
					tbl.curRow = nil
				}
			case "tbl":
				if tbl.active && len(tbl.rows) > 0 {
					blocks = append(blocks, formatMarkdownTable(tbl.rows))
				}
				tbl = tableState{}
			}
		}
	}

	return strings.Join(blocks, "\n\n"), nil
}

func formatDOCXParagraph(style string, isList bool, text string) string {
	low := strings.ToLower(strings.TrimSpace(style))
	switch {
	case low == "title" || low == "heading1" || low == "heading 1":
		return "# " + text
	case low == "heading2" || low == "heading 2" || low == "subtitle":
		return "## " + text
	case low == "heading3" || low == "heading 3":
		return "### " + text
	case low == "heading4" || low == "heading 4":
		return "#### " + text
	case strings.Contains(low, "code"):
		return "```\n" + text + "\n```"
	case isList || strings.Contains(low, "list"):
		return "- " + text
	default:
		return text
	}
}

func formatMarkdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return ""
	}
	var b strings.Builder
	writeRow := func(r []string) {
		b.WriteString("|")
		for i := 0; i < cols; i++ {
			val := ""
			if i < len(r) {
				val = r[i]
			}
			b.WriteString(" " + val + " |")
		}
		b.WriteString("\n")
	}
	writeRow(rows[0])
	b.WriteString("|")
	for i := 0; i < cols; i++ {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for _, r := range rows[1:] {
		writeRow(r)
	}
	return strings.TrimRight(b.String(), "\n")
}

// --- PDF extraction: pdftotext with pure-Go fallback ---

func (d *DocNormalizer) extractPDFText(ctx context.Context, data []byte) (string, string, error) {
	if !d.DisableExternalTools && d.PdftotextBin != "" {
		if txt, err := runPdftotext(ctx, d.PdftotextBin, data); err == nil && strings.TrimSpace(txt) != "" {
			return cleanText(txt), "pdftotext", nil
		}
	}
	txt, err := extractPDFTextPureGo(data)
	if err != nil {
		return "", "", err
	}
	return cleanText(txt), "pure_go_pdf", nil
}

func runPdftotext(ctx context.Context, bin string, data []byte) (string, error) {
	tmpDir, err := os.MkdirTemp("", "workmesh-pdf-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	inPath := filepath.Join(tmpDir, "input.pdf")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, "-layout", "-enc", "UTF-8", inPath, "-")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s failed: %w (%s)", bin, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

var pdfStreamRe = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\n?endstream`)

func extractPDFTextPureGo(data []byte) (string, error) {
	if !bytes.Contains(data, []byte("%PDF-")) {
		return "", fmt.Errorf("invalid PDF header")
	}

	var out []string
	matches := pdfStreamRe.FindAllSubmatch(data, -1)
	for _, m := range matches {
		rawStream := m[1]
		decoded := maybeInflateZlib(rawStream)
		if txt := parsePDFTextStream(decoded); txt != "" {
			out = append(out, txt)
		}
	}

	// Some minimal PDFs place BT..ET directly without standard newline formatting.
	if len(out) == 0 {
		if txt := parsePDFTextStream(data); txt != "" {
			out = append(out, txt)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("no extractable text found in PDF")
	}
	return strings.Join(out, "\n\n"), nil
}

func maybeInflateZlib(raw []byte) []byte {
	trimmed := bytes.TrimLeft(raw, "\r\n")
	if len(trimmed) < 2 {
		return raw
	}
	zr, err := zlib.NewReader(bytes.NewReader(trimmed))
	if err != nil {
		return raw
	}
	defer zr.Close()
	b, err := io.ReadAll(io.LimitReader(zr, 32*1024*1024))
	if err != nil || len(b) == 0 {
		return raw
	}
	return b
}

func parsePDFTextStream(stream []byte) string {
	s := string(stream)
	var lines []string
	var cur strings.Builder

	flushLine := func() {
		line := strings.TrimSpace(cur.String())
		if line != "" {
			lines = append(lines, line)
		}
		cur.Reset()
	}

	i := 0
	n := len(s)
	inBT := false
	for i < n {
		// Detect BT / ET boundaries
		if !inBT {
			if matchPDFTokenAt(s, i, "BT") {
				inBT = true
				i += 2
				continue
			}
			i++
			continue
		}
		if matchPDFTokenAt(s, i, "ET") {
			flushLine()
			inBT = false
			i += 2
			continue
		}

		// Literal string (...)
		if s[i] == '(' {
			lit, nextIdx := readPDFLiteralString(s, i)
			i = nextIdx
			op, opNext := peekPDFOperator(s, i)
			switch op {
			case "Tj":
				cur.WriteString(lit)
				i = opNext
			case "'", `"`:
				flushLine()
				cur.WriteString(lit)
				i = opNext
			default:
				// Hold or append if followed closely by Tj/TJ
				cur.WriteString(lit)
			}
			continue
		}

		// Hex string <...>
		if s[i] == '<' && (i+1 >= n || s[i+1] != '<') {
			hexTxt, nextIdx := readPDFHexString(s, i)
			i = nextIdx
			op, opNext := peekPDFOperator(s, i)
			if op == "Tj" || op == "'" || op == `"` {
				if op != "Tj" {
					flushLine()
				}
				cur.WriteString(hexTxt)
				i = opNext
			}
			continue
		}

		// Array [...] TJ
		if s[i] == '[' {
			arrTxt, nextIdx := readPDFTextArray(s, i)
			i = nextIdx
			op, opNext := peekPDFOperator(s, i)
			if op == "TJ" {
				cur.WriteString(arrTxt)
				i = opNext
			}
			continue
		}

		// Line positioning operators
		if matchPDFTokenAt(s, i, "T*") || matchPDFTokenAt(s, i, "Td") || matchPDFTokenAt(s, i, "TD") || matchPDFTokenAt(s, i, "Tm") {
			flushLine()
			i += 2
			continue
		}
		i++
	}
	flushLine()
	return strings.Join(lines, "\n")
}

func matchPDFTokenAt(s string, idx int, tok string) bool {
	if idx+len(tok) > len(s) || s[idx:idx+len(tok)] != tok {
		return false
	}
	if idx > 0 && isPDFIdentChar(s[idx-1]) {
		return false
	}
	if idx+len(tok) < len(s) && isPDFIdentChar(s[idx+len(tok)]) {
		return false
	}
	return true
}

func isPDFIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func peekPDFOperator(s string, idx int) (string, int) {
	n := len(s)
	for idx < n && (s[idx] == ' ' || s[idx] == '\t' || s[idx] == '\r' || s[idx] == '\n') {
		idx++
	}
	start := idx
	for idx < n && s[idx] != ' ' && s[idx] != '\t' && s[idx] != '\r' && s[idx] != '\n' && s[idx] != '(' && s[idx] != '[' && s[idx] != '<' {
		idx++
	}
	return s[start:idx], idx
}

func readPDFLiteralString(s string, start int) (string, int) {
	var b strings.Builder
	depth := 0
	i := start
	n := len(s)
	for i < n {
		ch := s[i]
		if ch == '(' {
			if depth > 0 {
				b.WriteByte('(')
			}
			depth++
			i++
			continue
		}
		if ch == ')' {
			depth--
			i++
			if depth <= 0 {
				break
			}
			b.WriteByte(')')
			continue
		}
		if ch == '\\' && i+1 < n {
			i++
			esc := s[i]
			switch esc {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'b', 'f':
			case '(', ')', '\\':
				b.WriteByte(esc)
			default:
				if esc >= '0' && esc <= '7' {
					oct := string(esc)
					for k := 0; k < 2 && i+1 < n && s[i+1] >= '0' && s[i+1] <= '7'; k++ {
						i++
						oct += string(s[i])
					}
					if v, err := strconv.ParseUint(oct, 8, 8); err == nil {
						b.WriteByte(byte(v))
					}
				} else {
					b.WriteByte(esc)
				}
			}
			i++
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), i
}

func readPDFHexString(s string, start int) (string, int) {
	end := strings.IndexByte(s[start+1:], '>')
	if end < 0 {
		return "", len(s)
	}
	rawHex := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s[start+1:start+1+end])
	if len(rawHex)%2 == 1 {
		rawHex += "0"
	}
	rawBytes, err := hex.DecodeString(rawHex)
	if err != nil {
		return "", start + 1 + end + 1
	}
	if len(rawBytes) >= 2 && rawBytes[0] == 0xFE && rawBytes[1] == 0xFF {
		return decodeUTF16(rawBytes[2:], binary.BigEndian), start + 1 + end + 1
	}
	return string(rawBytes), start + 1 + end + 1
}

func readPDFTextArray(s string, start int) (string, int) {
	var b strings.Builder
	i := start + 1
	n := len(s)
	var numBuf strings.Builder
	flushKerning := func() {
		if numBuf.Len() > 0 {
			if v, err := strconv.ParseFloat(numBuf.String(), 64); err == nil && v < -120 {
				b.WriteByte(' ')
			}
			numBuf.Reset()
		}
	}
	for i < n {
		ch := s[i]
		if ch == ']' {
			flushKerning()
			i++
			break
		}
		if ch == '(' {
			flushKerning()
			lit, nextIdx := readPDFLiteralString(s, i)
			b.WriteString(lit)
			i = nextIdx
			continue
		}
		if ch == '<' {
			flushKerning()
			hexTxt, nextIdx := readPDFHexString(s, i)
			b.WriteString(hexTxt)
			i = nextIdx
			continue
		}
		if (ch >= '0' && ch <= '9') || ch == '-' || ch == '.' {
			numBuf.WriteByte(ch)
		} else {
			flushKerning()
		}
		i++
	}
	return b.String(), i
}

// --- Legacy .doc extraction via LibreOffice headless ---

func (d *DocNormalizer) extractLegacyDocText(ctx context.Context, filename string, data []byte) (string, string, error) {
	if !d.DisableExternalTools && d.LibreOfficeBin != "" {
		if txt, err := runLibreOfficeConvertTxt(ctx, d.LibreOfficeBin, filepath.Base(filename), data); err == nil && strings.TrimSpace(txt) != "" {
			return cleanText(decodeTextBytes([]byte(txt))), "libreoffice", nil
		}
	}
	if !d.DisableExternalTools && d.AntiwordBin != "" {
		if txt, err := runAntiword(ctx, d.AntiwordBin, data); err == nil && strings.TrimSpace(txt) != "" {
			return cleanText(txt), "antiword", nil
		}
	}
	// If the file is actually plain UTF-8 text misnamed .doc (common in mock fixtures), accept it cleanly.
	if utf8.Valid(data) && isMostlyPrintableText(data) {
		return cleanText(string(data)), "plain_text_doc", nil
	}
	return "", "", fmt.Errorf("libreoffice headless conversion failed or unavailable for legacy .doc")
}

func runLibreOfficeConvertTxt(ctx context.Context, bin, baseName string, data []byte) (string, error) {
	tmpDir, err := os.MkdirTemp("", "workmesh-lo-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	if baseName == "" || !strings.HasSuffix(strings.ToLower(baseName), ".doc") {
		baseName = "document.doc"
	}
	inPath := filepath.Join(tmpDir, baseName)
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return "", err
	}
	outDir := filepath.Join(tmpDir, "out")
	profileDir := filepath.Join(tmpDir, "profile")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return "", err
	}

	cmd := exec.CommandContext(ctx, bin,
		"--headless",
		"--norestore",
		"--nofirststartwizard",
		"-env:UserInstallation=file://"+profileDir,
		"--convert-to", "txt:Text (encoded):UTF8",
		"--outdir", outDir,
		inPath,
	)
	cmd.Env = append(os.Environ(), "HOME="+tmpDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("libreoffice convert failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	txtName := strings.TrimSuffix(baseName, filepath.Ext(baseName)) + ".txt"
	outBytes, err := os.ReadFile(filepath.Join(outDir, txtName))
	if err != nil {
		return "", fmt.Errorf("read converted txt: %w", err)
	}
	return string(outBytes), nil
}

func runAntiword(ctx context.Context, bin string, data []byte) (string, error) {
	tmpDir, err := os.MkdirTemp("", "workmesh-aw-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	inPath := filepath.Join(tmpDir, "input.doc")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, inPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("antiword failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func isMostlyPrintableText(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	printable := 0
	total := 0
	for _, r := range string(data) {
		total++
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsPrint(r) {
			printable++
		}
	}
	return total > 0 && float64(printable)/float64(total) >= 0.90
}
