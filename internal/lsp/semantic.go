package lsp

import (
	"sort"

	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/token"
)

// Semantic token type indices matching semanticTokenTypes.
const (
	semKeyword = iota
	semType
	semClass
	semInterface
	semEnum
	semEnumMember
	semFunction
	semMethod
	semProperty
	semParameter
	semVariable
	semString
	semNumber
	semComment
	semOperator
	semMacro
	semNamespace
	semStruct
)

// Semantic token modifier bitmasks matching semanticTokenModifiers.
const (
	modDeclaration    = 1 << 0
	modDefaultLibrary = 1 << 1
	modStatic         = 1 << 2
)

var semanticTokenTypes = []string{
	"keyword",
	"type",
	"class",
	"interface",
	"enum",
	"enumMember",
	"function",
	"method",
	"property",
	"parameter",
	"variable",
	"string",
	"number",
	"comment",
	"operator",
	"macro",
	"namespace",
	"struct",
}

var semanticTokenModifiers = []string{
	"declaration",
	"defaultLibrary",
	"static",
}

var builtinTypeSet = func() map[string]bool {
	m := make(map[string]bool, len(marshTypes))
	for _, t := range marshTypes {
		m[t] = true
	}
	return m
}()

var builtinFuncSet = func() map[string]bool {
	m := make(map[string]bool, len(builtinFuncs))
	for _, f := range builtinFuncs {
		m[f.label] = true
	}
	return m
}()

type rawSemToken struct {
	line      int
	col       int
	length    int
	tokenType int
	modifiers int
}

// buildSemanticTokens produces LSP delta-encoded semantic tokens for src using
// Marsh's own lexer plus symbol information from analysis a (may be nil).
func buildSemanticTokens(path, src string, a *docAnalysis) SemanticTokens {
	var raw []rawSemToken

	// 1. Scan comments directly from source (the lexer skips them).
	raw = append(raw, scanCommentTokens(src)...)

	// 2. Tokenize with Marsh lexer.
	tokens, _ := lexer.New(path, src).Tokenize()
	inUse := false
	inAttr := false

	for i, tok := range tokens {
		if tok.Type == token.EOF || tok.Type == token.ILLEGAL {
			continue
		}
		if tok.Type == token.USE {
			inUse = true
		} else if tok.Type == token.SEMICOLON {
			inUse = false
		}

		var prev token.Type
		var prev2Lit string
		if i > 0 {
			prev = tokens[i-1].Type
		}
		if i > 1 {
			prev2Lit = tokens[i-2].Literal
		}
		var next token.Type
		if i+1 < len(tokens) {
			next = tokens[i+1].Type
		}

		line := tok.Span.Line - 1
		col := tok.Span.Col - 1
		if line < 0 || col < 0 {
			continue
		}

		switch {
		case tok.Type == token.AT:
			inAttr = true
			raw = append(raw, rawSemToken{line, col, 1, semMacro, 0})

		case isKeywordToken(tok.Type):
			raw = append(raw, rawSemToken{line, col, len(tok.Literal), semKeyword, 0})

		case tok.Type == token.INT || tok.Type == token.FLOAT:
			raw = append(raw, rawSemToken{line, col, len(tok.Literal), semNumber, 0})

		case tok.Type == token.STRING:
			raw = append(raw, splitMultilineToken(src, tok.Span.Offset, line, col, scanStringLen(src, tok.Span.Offset), semString, 0)...)

		case tok.Type == token.CHAR:
			raw = append(raw, rawSemToken{line, col, scanCharLen(src, tok.Span.Offset), semString, 0})

		case tok.Type == token.INTERP_BEGIN:
			raw = append(raw, rawSemToken{line, col, 2, semString, 0})

		case tok.Type == token.INTERP_END:
			raw = append(raw, rawSemToken{line, col, 1, semString, 0})

		case tok.Type == token.INTERP_TEXT:
			raw = append(raw, splitMultilineToken(src, tok.Span.Offset, line, col, len(tok.Literal), semString, 0)...)

		case isOperatorToken(tok.Type):
			length := len(tok.Type.String())
			raw = append(raw, rawSemToken{line, col, length, semOperator, 0})

		case tok.Type == token.IDENT:
			tt, mods := classifyIdent(tok.Literal, prev, prev2Lit, next, inUse, inAttr, a)
			inAttr = false
			raw = append(raw, rawSemToken{line, col, len(tok.Literal), tt, mods})
		}
	}

	sort.Slice(raw, func(i, j int) bool {
		if raw[i].line != raw[j].line {
			return raw[i].line < raw[j].line
		}
		return raw[i].col < raw[j].col
	})

	data := make([]int, 0, len(raw)*5)
	prevLine, prevCol := 0, 0
	for _, t := range raw {
		if t.length <= 0 {
			continue
		}
		deltaLine := t.line - prevLine
		deltaCol := t.col
		if deltaLine == 0 {
			deltaCol = t.col - prevCol
		}
		if deltaCol < 0 {
			continue
		}
		data = append(data, deltaLine, deltaCol, t.length, t.tokenType, t.modifiers)
		prevLine = t.line
		prevCol = t.col
	}
	return SemanticTokens{Data: data}
}

func classifyIdent(name string, prev token.Type, prevLit string, next token.Type, inUse, inAttr bool, a *docAnalysis) (int, int) {
	if inAttr {
		return semMacro, 0
	}
	if inUse {
		return semNamespace, 0
	}
	switch prev {
	case token.CLASS:
		return semClass, modDeclaration
	case token.RECORD:
		return semStruct, modDeclaration
	case token.INTERFACE:
		return semInterface, modDeclaration
	case token.ENUM:
		return semEnum, modDeclaration
	}
	if prev == token.DOT || prev == token.SAFE_DOT {
		if a != nil {
			if tName := a.resolveReceiverType(prevLit); tName != "" {
				if mems, ok := a.members[tName]; ok {
					for _, m := range mems {
						if m.Name == name {
							mods := 0
							if m.IsStatic {
								mods |= modStatic
							}
							switch m.Kind {
							case CompMethod:
								return semMethod, mods
							case CompEnumMem:
								return semEnumMember, mods
							case CompProperty, CompField:
								return semProperty, mods
							}
						}
					}
				}
			}
		}
		if next == token.LPAREN {
			return semMethod, 0
		}
		return semProperty, 0
	}
	if builtinTypeSet[name] {
		return semType, modDefaultLibrary
	}
	if a != nil {
		if sym, ok := a.byName[name]; ok {
			switch sym.Kind {
			case CompClass:
				return semClass, 0
			case CompStruct:
				return semStruct, 0
			case CompIface:
				return semInterface, 0
			case CompEnum:
				return semEnum, 0
			case CompFunction:
				return semFunction, 0
			}
		}
	}
	if builtinFuncSet[name] && next == token.LPAREN {
		return semFunction, modDefaultLibrary
	}
	if next == token.LPAREN {
		return semFunction, 0
	}
	if a != nil {
		if a.params[name] {
			return semParameter, 0
		}
		if _, ok := a.varTypes[name]; ok {
			return semVariable, 0
		}
	}
	return semVariable, 0
}

func isKeywordToken(t token.Type) bool {
	return t >= token.PUB && t <= token.CONTINUE
}

func isOperatorToken(t token.Type) bool {
	return (t >= token.PLUS && t <= token.SAFE_DOT) || t == token.DOT_DOT
}

func scanCommentTokens(src string) []rawSemToken {
	var out []rawSemToken
	line, col := 0, 0
	n := len(src)
	inStr := false
	inRawStr := false
	inChar := false
	for i := 0; i < n; i++ {
		c := src[i]
		if inRawStr {
			if i+2 < n && src[i] == '"' && src[i+1] == '"' && src[i+2] == '"' {
				inRawStr = false
				i += 2
				col += 3
				continue
			}
			if c == '\n' {
				line++
				col = 0
			} else {
				col++
			}
			continue
		}
		if inStr {
			if c == '\\' && i+1 < n {
				i++
				col += 2
				continue
			}
			if c == '"' {
				inStr = false
			}
			if c == '\n' {
				line++
				col = 0
			} else {
				col++
			}
			continue
		}
		if inChar {
			if c == '\\' && i+1 < n {
				i++
				col += 2
				continue
			}
			if c == '\'' {
				inChar = false
			}
			col++
			continue
		}
		if c == '"' {
			if i+2 < n && src[i+1] == '"' && src[i+2] == '"' {
				inRawStr = true
				i += 2
				col += 3
				continue
			}
			inStr = true
			col++
			continue
		}
		if c == '\'' {
			inChar = true
			col++
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			startCol := col
			j := i
			for j < n && src[j] != '\n' {
				j++
			}
			out = append(out, rawSemToken{line, startCol, j - i, semComment, 0})
			i = j - 1
			col = startCol + (j - i - 1)
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			startLine, startCol := line, col
			segLen := 0
			i += 2
			col += 2
			segLen += 2
			for i < n {
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					segLen += 2
					out = append(out, rawSemToken{startLine, startCol, segLen, semComment, 0})
					i++
					col += 2
					break
				}
				if src[i] == '\n' {
					out = append(out, rawSemToken{startLine, startCol, segLen, semComment, 0})
					line++
					col = 0
					startLine = line
					startCol = 0
					segLen = 0
				} else {
					col++
					segLen++
				}
				i++
			}
			continue
		}
		if c == '\n' {
			line++
			col = 0
		} else {
			col++
		}
	}
	return out
}

func scanStringLen(src string, offset int) int {
	n := len(src)
	if offset < 0 || offset >= n {
		return 0
	}
	if offset+2 < n && src[offset] == '"' && src[offset+1] == '"' && src[offset+2] == '"' {
		for i := offset + 3; i+2 < n; i++ {
			if src[i] == '"' && src[i+1] == '"' && src[i+2] == '"' {
				return (i + 3) - offset
			}
		}
		return n - offset
	}
	if src[offset] != '"' {
		return 0
	}
	for i := offset + 1; i < n; i++ {
		if src[i] == '\\' {
			i++
			continue
		}
		if src[i] == '"' {
			return (i + 1) - offset
		}
		if src[i] == '\n' {
			return i - offset
		}
	}
	return n - offset
}

func scanCharLen(src string, offset int) int {
	n := len(src)
	if offset < 0 || offset >= n || src[offset] != '\'' {
		return 0
	}
	for i := offset + 1; i < n; i++ {
		if src[i] == '\\' {
			i++
			continue
		}
		if src[i] == '\'' {
			return (i + 1) - offset
		}
		if src[i] == '\n' {
			return i - offset
		}
	}
	return n - offset
}

func splitMultilineToken(src string, offset, startLine, startCol, length, tokenType, mods int) []rawSemToken {
	if offset < 0 || offset+length > len(src) || length <= 0 {
		return nil
	}
	var out []rawSemToken
	line, col := startLine, startCol
	segLen := 0
	for i := offset; i < offset+length; i++ {
		if src[i] == '\n' {
			if segLen > 0 {
				out = append(out, rawSemToken{line, col, segLen, tokenType, mods})
			}
			line++
			col = 0
			segLen = 0
		} else {
			segLen++
		}
	}
	if segLen > 0 {
		out = append(out, rawSemToken{line, col, segLen, tokenType, mods})
	}
	return out
}
