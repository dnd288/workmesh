package setup

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/mattn/go-isatty"
)

// ErrCanceled is returned when the user aborts the interactive setup wizard.
var ErrCanceled = errors.New("setup canceled by user")

// HostRow summarizes detection status of a harness or CLI on the host machine.
type HostRow struct {
	ID            string
	Name          string
	BinaryFound   bool
	Authenticated bool
	Ready         bool
	Badge         string
	Reason        string
}

// Option represents a single item inside MultiSelect or SingleSelect.
type Option struct {
	ID          string
	Label       string
	Badge       string
	BadgeTone   string // "ok" | "warn" | "dim"
	Description string
	Checked     bool
}

// PromptUI handles ANSI interactive TUI prompts on real TTYs and cleanly
// falls back to numbered stdin prompts when piped or with --plain.
type PromptUI struct {
	In          io.Reader
	Out         io.Writer
	Interactive bool
	Color       bool
	inFile      *os.File
	lineReader  *bufio.Reader
}

// NewPromptUI creates a PromptUI bound to in and out.
func NewPromptUI(in io.Reader, out io.Writer, forcePlain bool) *PromptUI {
	inFile, inIsFile := in.(*os.File)
	outFile, outIsFile := out.(*os.File)
	isTTY := inIsFile && outIsFile && isatty.IsTerminal(inFile.Fd()) && isatty.IsTerminal(outFile.Fd())
	useColor := outIsFile && isatty.IsTerminal(outFile.Fd()) &&
		strings.TrimSpace(os.Getenv("NO_COLOR")) == "" &&
		strings.TrimSpace(os.Getenv("TERM")) != "dumb"

	return &PromptUI{
		In:          in,
		Out:         out,
		Interactive: isTTY && !forcePlain,
		Color:       useColor,
		inFile:      inFile,
		lineReader:  bufio.NewReader(in),
	}
}

func (u *PromptUI) style(code, text string) string {
	if !u.Color {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (u *PromptUI) bold(s string) string  { return u.style("1", s) }
func (u *PromptUI) dim(s string) string   { return u.style("2", s) }
func (u *PromptUI) cyan(s string) string  { return u.style("36", s) }
func (u *PromptUI) green(s string) string { return u.style("32", s) }
func (u *PromptUI) amber(s string) string { return u.style("33", s) }
func (u *PromptUI) red(s string) string   { return u.style("31", s) }

func (u *PromptUI) formatBadge(badge, tone string) string {
	if badge == "" {
		return ""
	}
	text := "[" + badge + "]"
	switch tone {
	case "ok":
		return u.green(text)
	case "warn":
		return u.amber(text)
	default:
		return u.dim(text)
	}
}

// RenderBanner prints the setup wizard header box.
func (u *PromptUI) RenderBanner(title, subtitle string) {
	line := strings.Repeat("─", 66)
	fmt.Fprintf(u.Out, "\n%s\n", u.cyan("┌"+line+"┐"))
	fmt.Fprintf(u.Out, "%s %-64s %s\n", u.cyan("│"), u.bold(title), u.cyan("│"))
	if subtitle != "" {
		fmt.Fprintf(u.Out, "%s %-64s %s\n", u.cyan("│"), u.dim(truncateRunes(subtitle, 64)), u.cyan("│"))
	}
	fmt.Fprintf(u.Out, "%s\n\n", u.cyan("└"+line+"┘"))
}

// RenderHostTable renders detected CLI harnesses and auth readiness on this host.
func (u *PromptUI) RenderHostTable(rows []HostRow) {
	fmt.Fprintf(u.Out, "%s\n", u.bold("Host Harness Scan:"))
	for _, r := range rows {
		tone := "dim"
		badge := r.Badge
		if badge == "" {
			switch {
			case r.Ready:
				badge = "READY"
				tone = "ok"
			case r.BinaryFound:
				badge = "NOT LOGGED IN"
				tone = "warn"
			default:
				badge = "NOT FOUND"
				tone = "dim"
			}
		} else if r.Ready {
			tone = "ok"
		} else if r.BinaryFound {
			tone = "warn"
		}
		fmt.Fprintf(u.Out, "  %-34s %-17s %s\n",
			r.Name,
			u.formatBadge(badge, tone),
			u.dim(truncateRunes(r.Reason, 52)),
		)
	}
	fmt.Fprintln(u.Out)
}

// MultiSelect renders a checkbox selector and returns the chosen option IDs in option order.
func (u *PromptUI) MultiSelect(stepTitle, hint string, opts []Option) ([]string, error) {
	if len(opts) == 0 {
		return nil, nil
	}
	items := append([]Option(nil), opts...)
	if !u.Interactive || u.inFile == nil {
		return u.multiSelectPlain(stepTitle, hint, items)
	}

	restore, err := enableRawMode(int(u.inFile.Fd()))
	if err != nil {
		return u.multiSelectPlain(stepTitle, hint, items)
	}
	defer restore()

	fmt.Fprint(u.Out, "\x1b[?25l")
	defer fmt.Fprint(u.Out, "\x1b[?25h")

	cursor := 0
	drawnLines := 0
	render := func() {
		if drawnLines > 0 {
			fmt.Fprintf(u.Out, "\x1b[%dA\r\x1b[J", drawnLines)
		}
		lines := 0
		fmt.Fprintf(u.Out, "%s\r\n", u.bold(stepTitle))
		lines++
		if hint != "" {
			fmt.Fprintf(u.Out, "%s\r\n", u.dim(hint))
			lines++
		}
		for i, opt := range items {
			ptr := "  "
			if i == cursor {
				ptr = u.cyan("▸ ")
			}
			box := "[ ]"
			if opt.Checked {
				box = u.green("[✓]")
			}
			label := opt.Label
			if i == cursor {
				label = u.bold(opt.Label)
			}
			badge := u.formatBadge(opt.Badge, opt.BadgeTone)
			if badge != "" {
				badge = " " + badge
			}
			desc := ""
			if opt.Description != "" {
				desc = " " + u.dim("— "+opt.Description)
			}
			fmt.Fprintf(u.Out, "%s%s %s%s%s\r\n", ptr, box, label, badge, desc)
			lines++
		}
		fmt.Fprintf(u.Out, "%s\r\n", u.dim("  ↑/↓: di chuyển · Space: chọn/bỏ · a: tất cả · Enter: tiếp tục · q: hủy"))
		lines++
		drawnLines = lines
	}

	render()
	for {
		key, kerr := readRawKey(u.inFile)
		if kerr != nil {
			return nil, ErrCanceled
		}
		switch key {
		case "up":
			cursor = (cursor - 1 + len(items)) % len(items)
		case "down":
			cursor = (cursor + 1) % len(items)
		case "space":
			items[cursor].Checked = !items[cursor].Checked
		case "all":
			allChecked := true
			for _, it := range items {
				if !it.Checked {
					allChecked = false
					break
				}
			}
			for i := range items {
				items[i].Checked = !allChecked
			}
		case "enter":
			if drawnLines > 0 {
				fmt.Fprintf(u.Out, "\x1b[%dA\r\x1b[J", drawnLines)
			}
			selected := collectChecked(items)
			fmt.Fprintf(u.Out, "%s %s\r\n\r\n", u.bold(stepTitle), u.cyan(summaryIDs(selected)))
			return selected, nil
		case "cancel":
			if drawnLines > 0 {
				fmt.Fprintf(u.Out, "\x1b[%dA\r\x1b[J", drawnLines)
			}
			return nil, ErrCanceled
		}
		render()
	}
}

func (u *PromptUI) multiSelectPlain(stepTitle, hint string, items []Option) ([]string, error) {
	fmt.Fprintln(u.Out, u.bold(stepTitle))
	if hint != "" {
		fmt.Fprintln(u.Out, u.dim(hint))
	}
	for i, opt := range items {
		mark := "[ ]"
		if opt.Checked {
			mark = "[x]"
		}
		badge := ""
		if opt.Badge != "" {
			badge = " [" + opt.Badge + "]"
		}
		desc := ""
		if opt.Description != "" {
			desc = " — " + opt.Description
		}
		fmt.Fprintf(u.Out, "  %d. %s %s%s%s\n", i+1, mark, opt.Label, badge, desc)
	}
	fmt.Fprint(u.Out, "Nhập số cách nhau dấu phẩy, 'all', 'none', hoặc Enter để giữ mặc định: ")

	line, err := u.readLine()
	if err != nil {
		return nil, ErrCanceled
	}
	trim := strings.TrimSpace(strings.ToLower(line))
	if trim == "q" || trim == "quit" || trim == "cancel" {
		return nil, ErrCanceled
	}
	switch trim {
	case "":
		// keep defaults
	case "all", "*":
		for i := range items {
			items[i].Checked = true
		}
	case "none", "0":
		for i := range items {
			items[i].Checked = false
		}
	default:
		for i := range items {
			items[i].Checked = false
		}
		tokens := strings.FieldsFunc(trim, func(r rune) bool {
			return r == ',' || r == ' ' || r == ';'
		})
		for _, tok := range tokens {
			idx, convErr := strconv.Atoi(tok)
			if convErr == nil && idx >= 1 && idx <= len(items) {
				items[idx-1].Checked = true
			}
		}
	}
	selected := collectChecked(items)
	fmt.Fprintf(u.Out, "-> Đã chọn: %s\n\n", summaryIDs(selected))
	return selected, nil
}

// SingleSelect renders a radio selector and returns the chosen option ID.
func (u *PromptUI) SingleSelect(stepTitle, hint string, opts []Option, defaultIdx int) (string, error) {
	if len(opts) == 0 {
		return "", nil
	}
	if defaultIdx < 0 || defaultIdx >= len(opts) {
		defaultIdx = 0
	}
	if !u.Interactive || u.inFile == nil {
		return u.singleSelectPlain(stepTitle, hint, opts, defaultIdx)
	}

	restore, err := enableRawMode(int(u.inFile.Fd()))
	if err != nil {
		return u.singleSelectPlain(stepTitle, hint, opts, defaultIdx)
	}
	defer restore()

	fmt.Fprint(u.Out, "\x1b[?25l")
	defer fmt.Fprint(u.Out, "\x1b[?25h")

	cursor := defaultIdx
	drawnLines := 0
	render := func() {
		if drawnLines > 0 {
			fmt.Fprintf(u.Out, "\x1b[%dA\r\x1b[J", drawnLines)
		}
		lines := 0
		fmt.Fprintf(u.Out, "%s\r\n", u.bold(stepTitle))
		lines++
		if hint != "" {
			fmt.Fprintf(u.Out, "%s\r\n", u.dim(hint))
			lines++
		}
		for i, opt := range opts {
			ptr := "  "
			radio := "( )"
			label := opt.Label
			if i == cursor {
				ptr = u.cyan("▸ ")
				radio = u.cyan("(●)")
				label = u.bold(opt.Label)
			}
			badge := u.formatBadge(opt.Badge, opt.BadgeTone)
			if badge != "" {
				badge = " " + badge
			}
			desc := ""
			if opt.Description != "" {
				desc = " " + u.dim("— "+opt.Description)
			}
			fmt.Fprintf(u.Out, "%s%s %s%s%s\r\n", ptr, radio, label, badge, desc)
			lines++
		}
		fmt.Fprintf(u.Out, "%s\r\n", u.dim("  ↑/↓: chọn · Enter: tiếp tục · q: hủy"))
		lines++
		drawnLines = lines
	}

	render()
	for {
		key, kerr := readRawKey(u.inFile)
		if kerr != nil {
			return "", ErrCanceled
		}
		switch key {
		case "up":
			cursor = (cursor - 1 + len(opts)) % len(opts)
		case "down":
			cursor = (cursor + 1) % len(opts)
		case "enter":
			if drawnLines > 0 {
				fmt.Fprintf(u.Out, "\x1b[%dA\r\x1b[J", drawnLines)
			}
			chosen := opts[cursor]
			fmt.Fprintf(u.Out, "%s %s\r\n\r\n", u.bold(stepTitle), u.cyan(chosen.Label))
			return chosen.ID, nil
		case "cancel":
			if drawnLines > 0 {
				fmt.Fprintf(u.Out, "\x1b[%dA\r\x1b[J", drawnLines)
			}
			return "", ErrCanceled
		}
		render()
	}
}

func (u *PromptUI) singleSelectPlain(stepTitle, hint string, opts []Option, defaultIdx int) (string, error) {
	fmt.Fprintln(u.Out, u.bold(stepTitle))
	if hint != "" {
		fmt.Fprintln(u.Out, u.dim(hint))
	}
	for i, opt := range opts {
		defMark := " "
		if i == defaultIdx {
			defMark = "*"
		}
		badge := ""
		if opt.Badge != "" {
			badge = " [" + opt.Badge + "]"
		}
		desc := ""
		if opt.Description != "" {
			desc = " — " + opt.Description
		}
		fmt.Fprintf(u.Out, "  %d.%s %s%s%s\n", i+1, defMark, opt.Label, badge, desc)
	}
	fmt.Fprintf(u.Out, "Chọn [1-%d] (Enter = %d): ", len(opts), defaultIdx+1)
	line, err := u.readLine()
	if err != nil {
		return "", ErrCanceled
	}
	trim := strings.TrimSpace(strings.ToLower(line))
	if trim == "q" || trim == "quit" || trim == "cancel" {
		return "", ErrCanceled
	}
	idx := defaultIdx
	if trim != "" {
		if n, convErr := strconv.Atoi(trim); convErr == nil && n >= 1 && n <= len(opts) {
			idx = n - 1
		}
	}
	fmt.Fprintf(u.Out, "-> Đã chọn: %s\n\n", opts[idx].Label)
	return opts[idx].ID, nil
}

// Confirm asks a yes/no confirmation prompt.
func (u *PromptUI) Confirm(prompt string, defaultYes bool) (bool, error) {
	suffix := "[y/N]"
	if defaultYes {
		suffix = "[Y/n]"
	}
	if !u.Interactive || u.inFile == nil {
		fmt.Fprintf(u.Out, "%s %s: ", u.bold(prompt), suffix)
		line, err := u.readLine()
		if err != nil {
			return false, ErrCanceled
		}
		trim := strings.TrimSpace(strings.ToLower(line))
		switch trim {
		case "":
			return defaultYes, nil
		case "y", "yes", "ok", "1":
			return true, nil
		case "n", "no", "0":
			return false, nil
		case "q", "quit", "cancel":
			return false, ErrCanceled
		default:
			return defaultYes, nil
		}
	}

	restore, err := enableRawMode(int(u.inFile.Fd()))
	if err != nil {
		return defaultYes, nil
	}
	defer restore()

	fmt.Fprintf(u.Out, "%s %s ", u.bold(prompt), u.dim(suffix))
	for {
		key, kerr := readRawKey(u.inFile)
		if kerr != nil {
			fmt.Fprint(u.Out, "\r\n")
			return false, ErrCanceled
		}
		switch key {
		case "y":
			fmt.Fprintf(u.Out, "%s\r\n\r\n", u.green("Yes"))
			return true, nil
		case "n":
			fmt.Fprintf(u.Out, "%s\r\n\r\n", u.amber("No"))
			return false, nil
		case "enter":
			if defaultYes {
				fmt.Fprintf(u.Out, "%s\r\n\r\n", u.green("Yes"))
			} else {
				fmt.Fprintf(u.Out, "%s\r\n\r\n", u.amber("No"))
			}
			return defaultYes, nil
		case "cancel":
			fmt.Fprint(u.Out, "\r\n")
			return false, ErrCanceled
		}
	}
}

func (u *PromptUI) readLine() (string, error) {
	line, err := u.lineReader.ReadString('\n')
	if err != nil && errors.Is(err, io.EOF) && len(line) > 0 {
		return line, nil
	}
	return line, err
}

func readRawKey(f *os.File) (string, error) {
	var buf [16]byte
	n, err := f.Read(buf[:])
	if err != nil {
		return "", err
	}
	seq := string(buf[:n])
	switch seq {
	case "\x03", "q", "Q", "\x1b":
		return "cancel", nil
	case "\r", "\n":
		return "enter", nil
	case " ":
		return "space", nil
	case "\x1b[A", "\x1bOA", "k", "K":
		return "up", nil
	case "\x1b[B", "\x1bOB", "j", "J":
		return "down", nil
	case "a", "A":
		return "all", nil
	case "y", "Y":
		return "y", nil
	case "n", "N":
		return "n", nil
	default:
		return "", nil
	}
}

func collectChecked(items []Option) []string {
	var out []string
	for _, it := range items {
		if it.Checked {
			out = append(out, it.ID)
		}
	}
	return out
}

func summaryIDs(ids []string) string {
	if len(ids) == 0 {
		return "(không chọn)"
	}
	return strings.Join(ids, ", ")
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-1]) + "…"
}
