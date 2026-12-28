package diag

import (
	"fmt"
	"os"
	"strings"

	"github.com/marshlang/marsh/internal/token"
)

// Format renders a compiler diagnostic with the offending source line and caret pointer.
func Format(span token.Span, category, message string) string {
	header := fmt.Sprintf("%s: %s: %s", span, category, message)
	if span.File == "" || span.Line <= 0 {
		return header
	}
	data, err := os.ReadFile(span.File)
	if err != nil {
		return header
	}
	return FormatWithSource(span, string(data), category, message)
}

// FormatWithSource renders a diagnostic using the provided source text.
func FormatWithSource(span token.Span, src, category, message string) string {
	header := fmt.Sprintf("%s: %s: %s", span, category, message)
	if span.Line <= 0 {
		return header
	}
	lines := strings.Split(src, "\n")
	if span.Line > len(lines) {
		return header
	}
	lineText := strings.TrimRight(lines[span.Line-1], "\r")
	lineNum := fmt.Sprintf("%d", span.Line)
	pad := strings.Repeat(" ", len(lineNum))

	var caretPad strings.Builder
	col := span.Col
	if col < 1 {
		col = 1
	}
	for i := 0; i < col-1 && i < len(lineText); i++ {
		if lineText[i] == '\t' {
			caretPad.WriteByte('\t')
		} else {
			caretPad.WriteByte(' ')
		}
	}

	return fmt.Sprintf("%s\n  %s | %s\n  %s | %s^", header, lineNum, lineText, pad, caretPad.String())
}
