package debate

import (
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

// DiffRow represents one aligned side-by-side comparison line.
type DiffRow struct {
	Type      string `json:"type"` // equal | insert | delete | replace
	LeftLine  int    `json:"leftLine"`
	RightLine int    `json:"rightLine"`
	LeftText  string `json:"leftText"`
	RightText string `json:"rightText"`
}

// DiffResult contains both aligned side-by-side rows and a unified diff patch.
type DiffResult struct {
	OldLabel     string    `json:"oldLabel"`
	NewLabel     string    `json:"newLabel"`
	Rows         []DiffRow `json:"rows"`
	UnifiedPatch string    `json:"unifiedPatch"`
	AddedCount   int       `json:"addedCount"`
	RemovedCount int       `json:"removedCount"`
	EqualCount   int       `json:"equalCount"`
}

// ComputeDiff computes aligned side-by-side diff rows and a unified patch between oldText and newText.
func ComputeDiff(oldText, newText, oldLabel, newLabel string) DiffResult {
	if oldLabel == "" {
		oldLabel = "before"
	}
	if newLabel == "" {
		newLabel = "after"
	}

	aLines := splitLinesForDiff(oldText)
	bLines := splitLinesForDiff(newText)

	matcher := difflib.NewMatcher(aLines, bLines)
	opCodes := matcher.GetOpCodes()

	rows := make([]DiffRow, 0, len(aLines)+len(bLines))
	var addedCount, removedCount, equalCount int

	for _, op := range opCodes {
		switch op.Tag {
		case 'e':
			for i := op.I1; i < op.I2; i++ {
				j := op.J1 + (i - op.I1)
				rows = append(rows, DiffRow{
					Type:      "equal",
					LeftLine:  i + 1,
					RightLine: j + 1,
					LeftText:  trimLineEnd(aLines[i]),
					RightText: trimLineEnd(bLines[j]),
				})
				equalCount++
			}
		case 'd':
			for i := op.I1; i < op.I2; i++ {
				rows = append(rows, DiffRow{
					Type:      "delete",
					LeftLine:  i + 1,
					RightLine: 0,
					LeftText:  trimLineEnd(aLines[i]),
					RightText: "",
				})
				removedCount++
			}
		case 'i':
			for j := op.J1; j < op.J2; j++ {
				rows = append(rows, DiffRow{
					Type:      "insert",
					LeftLine:  0,
					RightLine: j + 1,
					LeftText:  "",
					RightText: trimLineEnd(bLines[j]),
				})
				addedCount++
			}
		case 'r':
			leftLen := op.I2 - op.I1
			rightLen := op.J2 - op.J1
			maxLen := leftLen
			if rightLen > maxLen {
				maxLen = rightLen
			}
			for k := 0; k < maxLen; k++ {
				switch {
				case k < leftLen && k < rightLen:
					rows = append(rows, DiffRow{
						Type:      "replace",
						LeftLine:  op.I1 + k + 1,
						RightLine: op.J1 + k + 1,
						LeftText:  trimLineEnd(aLines[op.I1+k]),
						RightText: trimLineEnd(bLines[op.J1+k]),
					})
					removedCount++
					addedCount++
				case k < leftLen:
					rows = append(rows, DiffRow{
						Type:      "delete",
						LeftLine:  op.I1 + k + 1,
						RightLine: 0,
						LeftText:  trimLineEnd(aLines[op.I1+k]),
						RightText: "",
					})
					removedCount++
				default:
					rows = append(rows, DiffRow{
						Type:      "insert",
						LeftLine:  0,
						RightLine: op.J1 + k + 1,
						LeftText:  "",
						RightText: trimLineEnd(bLines[op.J1+k]),
					})
					addedCount++
				}
			}
		}
	}

	unified, _ := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        aLines,
		FromFile: oldLabel,
		B:        bLines,
		ToFile:   newLabel,
		Context:  3,
	})

	return DiffResult{
		OldLabel:     oldLabel,
		NewLabel:     newLabel,
		Rows:         rows,
		UnifiedPatch: unified,
		AddedCount:   addedCount,
		RemovedCount: removedCount,
		EqualCount:   equalCount,
	}
}

func splitLinesForDiff(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.SplitAfter(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	} else {
		parts[len(parts)-1] += "\n"
	}
	return parts
}

func trimLineEnd(s string) string {
	return strings.TrimRight(s, "\r\n")
}
