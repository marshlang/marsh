package fmtmr

import "strings"

const indentUnit = "    "

// Format normalizes indentation (4 spaces), trailing whitespace, excessive blank lines,
// and trailing newline for Marsh source code while preserving raw multiline strings.
func Format(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(src, "\n")

	var out []string
	depth := 0
	inRaw := false
	inBlockComment := false
	blankRun := 0

	for _, rawLine := range lines {
		if inRaw {
			out = append(out, rawLine)
			if strings.Contains(rawLine, `"""`) {
				inRaw = false
			}
			continue
		}

		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			blankRun++
			if blankRun <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0

		// Dedent lines beginning with closing brace.
		lineDepth := depth
		if !inBlockComment && strings.HasPrefix(trimmed, "}") {
			lineDepth--
			if lineDepth < 0 {
				lineDepth = 0
			}
		}

		indent := strings.Repeat(indentUnit, lineDepth)
		out = append(out, indent+trimmed)

		// Update brace depth and multiline string/comment state by scanning the line.
		delta, nextRaw, nextBlock := scanLine(trimmed, inBlockComment)
		depth += delta
		if depth < 0 {
			depth = 0
		}
		inRaw = nextRaw
		inBlockComment = nextBlock
	}

	// Trim trailing blank lines and end with a single newline.
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

func scanLine(line string, inBlock bool) (delta int, enterRaw bool, stayBlock bool) {
	i := 0
	n := len(line)
	inStr := false
	inChar := false

	for i < n {
		if inBlock {
			if i+1 < n && line[i] == '*' && line[i+1] == '/' {
				inBlock = false
				i += 2
				continue
			}
			i++
			continue
		}
		if inStr {
			if line[i] == '\\' && i+1 < n {
				i += 2
				continue
			}
			if line[i] == '"' {
				inStr = false
			}
			i++
			continue
		}
		if inChar {
			if line[i] == '\\' && i+1 < n {
				i += 2
				continue
			}
			if line[i] == '\'' {
				inChar = false
			}
			i++
			continue
		}

		// Line comment.
		if i+1 < n && line[i] == '/' && line[i+1] == '/' {
			break
		}
		// Block comment start.
		if i+1 < n && line[i] == '/' && line[i+1] == '*' {
			inBlock = true
			i += 2
			continue
		}
		// Raw multiline string `"""..."""`.
		if i+2 < n && line[i] == '"' && line[i+1] == '"' && line[i+2] == '"' {
			closeIdx := strings.Index(line[i+3:], `"""`)
			if closeIdx == -1 {
				return delta, true, inBlock
			}
			i += 3 + closeIdx + 3
			continue
		}
		if line[i] == '"' {
			inStr = true
			i++
			continue
		}
		if line[i] == '\'' {
			inChar = true
			i++
			continue
		}
		if line[i] == '{' {
			delta++
		} else if line[i] == '}' {
			delta--
		}
		i++
	}
	return delta, false, inBlock
}
