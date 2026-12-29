package lexer

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/marshlang/marsh/internal/token"
)

// Error describes a lexical error with its source location.
type Error struct {
	Span    token.Span
	Message string
}

func (e Error) Error() string {
	return fmt.Sprintf("%s: lex error: %s", e.Span, e.Message)
}

type interpFrame struct {
	braceDepth int
}

// Lexer converts Marsh source code into a stream of tokens.
type Lexer struct {
	file   string
	src    string
	pos    int
	line   int
	col    int
	errors []Error

	// Stack tracks nested interpolated strings ($"... { ... } ...").
	interpStack []interpFrame
	inInterp    bool // true when reading literal text inside an interpolated string
}

// New creates a new Lexer for the given source text.
func New(file, src string) *Lexer {
	return &Lexer{
		file: file,
		src:  src,
		line: 1,
		col:  1,
	}
}

// Tokenize scans the entire input and returns all tokens (ending with EOF) and any lexical errors.
func (l *Lexer) Tokenize() ([]token.Token, []Error) {
	var tokens []token.Token
	for {
		tok := l.nextToken()
		tokens = append(tokens, tok)
		if tok.Type == token.EOF {
			break
		}
	}
	return tokens, l.errors
}

func (l *Lexer) span() token.Span {
	return token.Span{
		File:   l.file,
		Line:   l.line,
		Col:    l.col,
		Offset: l.pos,
	}
}

func (l *Lexer) atEnd() bool {
	return l.pos >= len(l.src)
}

func (l *Lexer) peek() byte {
	if l.pos >= len(l.src) {
		return 0
	}
	return l.src[l.pos]
}

func (l *Lexer) peekNext() byte {
	if l.pos+1 >= len(l.src) {
		return 0
	}
	return l.src[l.pos+1]
}

func (l *Lexer) advance() byte {
	ch := l.src[l.pos]
	l.pos++
	if ch == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return ch
}

func (l *Lexer) addError(span token.Span, format string, args ...any) {
	l.errors = append(l.errors, Error{
		Span:    span,
		Message: fmt.Sprintf(format, args...),
	})
}

func (l *Lexer) skipWhitespaceAndComments() {
	for !l.atEnd() {
		ch := l.peek()
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			l.advance()
			continue
		}
		if ch == '/' && l.peekNext() == '/' {
			l.advance()
			l.advance()
			for !l.atEnd() && l.peek() != '\n' {
				l.advance()
			}
			continue
		}
		if ch == '/' && l.peekNext() == '*' {
			start := l.span()
			l.advance()
			l.advance()
			closed := false
			for !l.atEnd() {
				if l.peek() == '*' && l.peekNext() == '/' {
					l.advance()
					l.advance()
					closed = true
					break
				}
				l.advance()
			}
			if !closed {
				l.addError(start, "unterminated block comment")
			}
			continue
		}
		break
	}
}

func (l *Lexer) nextToken() token.Token {
	if l.inInterp {
		return l.scanInterpSegment()
	}

	l.skipWhitespaceAndComments()
	span := l.span()
	if l.atEnd() {
		if len(l.interpStack) > 0 {
			l.addError(span, "unterminated interpolated string")
			l.interpStack = nil
		}
		return token.Token{Type: token.EOF, Span: span}
	}

	ch := l.advance()

	// Interpolated string start: $"
	if ch == '$' && l.peek() == '"' {
		l.advance()
		l.interpStack = append(l.interpStack, interpFrame{braceDepth: 0})
		l.inInterp = true
		return token.Token{Type: token.INTERP_BEGIN, Literal: `$"`, Span: span}
	}

	// Raw/multiline string literal `"""..."""` or regular string literal.
	if ch == '"' {
		if l.peek() == '"' && l.peekNext() == '"' {
			l.advance()
			l.advance()
			return l.scanRawString(span)
		}
		return l.scanString(span)
	}

	// Character literal.
	if ch == '\'' {
		return l.scanChar(span)
	}

	// Numeric literal.
	if ch >= '0' && ch <= '9' {
		return l.scanNumber(ch, span)
	}

	// Identifier or keyword.
	if isIdentStart(ch) {
		return l.scanIdent(ch, span)
	}

	// Track braces for interpolated string expressions.
	if ch == '{' && len(l.interpStack) > 0 {
		l.interpStack[len(l.interpStack)-1].braceDepth++
		return token.Token{Type: token.LBRACE, Literal: "{", Span: span}
	}
	if ch == '}' && len(l.interpStack) > 0 {
		top := &l.interpStack[len(l.interpStack)-1]
		top.braceDepth--
		if top.braceDepth == 0 {
			l.inInterp = true
		}
		return token.Token{Type: token.RBRACE, Literal: "}", Span: span}
	}

	switch ch {
	case '+':
		if l.match('=') {
			return token.Token{Type: token.PLUS_EQ, Literal: "+=", Span: span}
		}
		if l.match('+') {
			return token.Token{Type: token.PLUS_PLUS, Literal: "++", Span: span}
		}
		return token.Token{Type: token.PLUS, Literal: "+", Span: span}
	case '-':
		if l.match('=') {
			return token.Token{Type: token.MINUS_EQ, Literal: "-=", Span: span}
		}
		if l.match('-') {
			return token.Token{Type: token.MINUS_MINUS, Literal: "--", Span: span}
		}
		return token.Token{Type: token.MINUS, Literal: "-", Span: span}
	case '*':
		if l.match('=') {
			return token.Token{Type: token.STAR_EQ, Literal: "*=", Span: span}
		}
		return token.Token{Type: token.STAR, Literal: "*", Span: span}
	case '/':
		if l.match('=') {
			return token.Token{Type: token.SLASH_EQ, Literal: "/=", Span: span}
		}
		return token.Token{Type: token.SLASH, Literal: "/", Span: span}
	case '%':
		if l.match('=') {
			return token.Token{Type: token.PERCENT_EQ, Literal: "%=", Span: span}
		}
		return token.Token{Type: token.PERCENT, Literal: "%", Span: span}
	case '=':
		if l.match('=') {
			return token.Token{Type: token.EQ, Literal: "==", Span: span}
		}
		if l.match('>') {
			return token.Token{Type: token.FAT_ARROW, Literal: "=>", Span: span}
		}
		return token.Token{Type: token.ASSIGN, Literal: "=", Span: span}
	case '!':
		if l.match('=') {
			return token.Token{Type: token.NEQ, Literal: "!=", Span: span}
		}
		return token.Token{Type: token.BANG, Literal: "!", Span: span}
	case '<':
		if l.match('=') {
			return token.Token{Type: token.LTE, Literal: "<=", Span: span}
		}
		return token.Token{Type: token.LT, Literal: "<", Span: span}
	case '>':
		if l.match('=') {
			return token.Token{Type: token.GTE, Literal: ">=", Span: span}
		}
		return token.Token{Type: token.GT, Literal: ">", Span: span}
	case '&':
		if l.match('&') {
			return token.Token{Type: token.AND, Literal: "&&", Span: span}
		}
	case '|':
		if l.match('|') {
			return token.Token{Type: token.OR_OP, Literal: "||", Span: span}
		}
	case '?':
		if l.match('?') {
			return token.Token{Type: token.COALESCE, Literal: "??", Span: span}
		}
		if l.match('.') {
			return token.Token{Type: token.SAFE_DOT, Literal: "?.", Span: span}
		}
		return token.Token{Type: token.QUESTION, Literal: "?", Span: span}
	case ':':
		return token.Token{Type: token.COLON, Literal: ":", Span: span}
	case ';':
		return token.Token{Type: token.SEMICOLON, Literal: ";", Span: span}
	case ',':
		return token.Token{Type: token.COMMA, Literal: ",", Span: span}
	case '.':
		if l.match('.') {
			return token.Token{Type: token.DOT_DOT, Literal: "..", Span: span}
		}
		return token.Token{Type: token.DOT, Literal: ".", Span: span}
	case '@':
		return token.Token{Type: token.AT, Literal: "@", Span: span}
	case '(':
		return token.Token{Type: token.LPAREN, Literal: "(", Span: span}
	case ')':
		return token.Token{Type: token.RPAREN, Literal: ")", Span: span}
	case '{':
		return token.Token{Type: token.LBRACE, Literal: "{", Span: span}
	case '}':
		return token.Token{Type: token.RBRACE, Literal: "}", Span: span}
	case '[':
		return token.Token{Type: token.LBRACKET, Literal: "[", Span: span}
	case ']':
		return token.Token{Type: token.RBRACKET, Literal: "]", Span: span}
	}

	l.addError(span, "unexpected character %q", ch)
	return token.Token{Type: token.ILLEGAL, Literal: string(ch), Span: span}
}

func (l *Lexer) match(expected byte) bool {
	if l.atEnd() || l.src[l.pos] != expected {
		return false
	}
	l.advance()
	return true
}

func (l *Lexer) scanInterpSegment() token.Token {
	span := l.span()
	if l.atEnd() {
		l.addError(span, "unterminated interpolated string")
		l.inInterp = false
		l.interpStack = nil
		return token.Token{Type: token.EOF, Span: span}
	}

	if l.peek() == '"' {
		l.advance()
		l.inInterp = false
		l.interpStack = l.interpStack[:len(l.interpStack)-1]
		return token.Token{Type: token.INTERP_END, Literal: `"`, Span: span}
	}

	if l.peek() == '{' && l.peekNext() != '{' {
		l.advance()
		l.inInterp = false
		l.interpStack[len(l.interpStack)-1].braceDepth = 1
		return token.Token{Type: token.LBRACE, Literal: "{", Span: span}
	}

	var buf strings.Builder
	for !l.atEnd() {
		ch := l.peek()
		if ch == '"' {
			break
		}
		if ch == '{' {
			if l.peekNext() == '{' {
				l.advance()
				l.advance()
				buf.WriteByte('{')
				continue
			}
			break
		}
		if ch == '}' && l.peekNext() == '}' {
			l.advance()
			l.advance()
			buf.WriteByte('}')
			continue
		}
		if ch == '\\' {
			l.advance()
			esc, ok := l.scanEscape(l.span())
			if ok {
				buf.WriteRune(esc)
			}
			continue
		}
		buf.WriteByte(l.advance())
	}

	return token.Token{Type: token.INTERP_TEXT, Literal: buf.String(), Span: span}
}

func (l *Lexer) scanRawString(start token.Span) token.Token {
	// Strip a single leading newline immediately after opening """.
	if l.peek() == '\r' && l.peekNext() == '\n' {
		l.advance()
		l.advance()
	} else if l.peek() == '\n' {
		l.advance()
	}

	var buf strings.Builder
	for !l.atEnd() {
		if l.peek() == '"' && l.peekNext() == '"' && l.pos+2 < len(l.src) && l.src[l.pos+2] == '"' {
			l.advance()
			l.advance()
			l.advance()
			return token.Token{Type: token.STRING, Literal: buf.String(), Span: start}
		}
		buf.WriteByte(l.advance())
	}
	l.addError(start, "unterminated raw string literal")
	return token.Token{Type: token.ILLEGAL, Literal: buf.String(), Span: start}
}

func (l *Lexer) scanString(start token.Span) token.Token {
	var buf strings.Builder
	for !l.atEnd() {
		ch := l.advance()
		if ch == '"' {
			return token.Token{Type: token.STRING, Literal: buf.String(), Span: start}
		}
		if ch == '\n' {
			l.addError(start, "unterminated string literal")
			return token.Token{Type: token.ILLEGAL, Literal: buf.String(), Span: start}
		}
		if ch == '\\' {
			esc, ok := l.scanEscape(l.span())
			if ok {
				buf.WriteRune(esc)
			}
			continue
		}
		buf.WriteByte(ch)
	}
	l.addError(start, "unterminated string literal")
	return token.Token{Type: token.ILLEGAL, Literal: buf.String(), Span: start}
}

func (l *Lexer) scanChar(start token.Span) token.Token {
	if l.atEnd() {
		l.addError(start, "unterminated character literal")
		return token.Token{Type: token.ILLEGAL, Span: start}
	}

	var r rune
	if l.peek() == '\\' {
		l.advance()
		var ok bool
		r, ok = l.scanEscape(l.span())
		if !ok {
			return token.Token{Type: token.ILLEGAL, Span: start}
		}
	} else {
		var size int
		r, size = utf8.DecodeRuneInString(l.src[l.pos:])
		for i := 0; i < size; i++ {
			l.advance()
		}
	}

	if !l.match('\'') {
		l.addError(start, "unterminated character literal")
		return token.Token{Type: token.ILLEGAL, Literal: string(r), Span: start}
	}
	return token.Token{Type: token.CHAR, Literal: string(r), Span: start}
}

func (l *Lexer) scanEscape(span token.Span) (rune, bool) {
	if l.atEnd() {
		l.addError(span, "unterminated escape sequence")
		return 0, false
	}
	ch := l.advance()
	switch ch {
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '\\':
		return '\\', true
	case '"':
		return '"', true
	case '\'':
		return '\'', true
	case '0':
		return 0, true
	default:
		l.addError(span, "unknown escape sequence \\%c", ch)
		return 0, false
	}
}

func (l *Lexer) scanNumber(first byte, start token.Span) token.Token {
	var buf strings.Builder
	buf.WriteByte(first)
	isFloat := false

	for !l.atEnd() {
		ch := l.peek()
		if ch >= '0' && ch <= '9' {
			buf.WriteByte(l.advance())
		} else if ch == '_' {
			l.advance()
		} else if ch == '.' && !isFloat && l.peekNext() >= '0' && l.peekNext() <= '9' {
			isFloat = true
			buf.WriteByte(l.advance())
		} else {
			break
		}
	}

	if isFloat {
		return token.Token{Type: token.FLOAT, Literal: buf.String(), Span: start}
	}
	return token.Token{Type: token.INT, Literal: buf.String(), Span: start}
}

func (l *Lexer) scanIdent(first byte, start token.Span) token.Token {
	var buf strings.Builder
	buf.WriteByte(first)
	for !l.atEnd() && isIdentPart(l.peek()) {
		buf.WriteByte(l.advance())
	}
	lit := buf.String()
	return token.Token{Type: token.LookupIdent(lit), Literal: lit, Span: start}
}

func isIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isIdentPart(ch byte) bool {
	return isIdentStart(ch) || (ch >= '0' && ch <= '9') || unicode.IsDigit(rune(ch))
}
