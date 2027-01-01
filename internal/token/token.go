package token

import "fmt"

// Type identifies a lexical token category.
type Type int

const (
	ILLEGAL Type = iota
	EOF

	// Identifiers and literals.
	IDENT
	INT
	FLOAT
	STRING
	CHAR

	// Interpolated string tokens: $"text {expr} more"
	INTERP_BEGIN // opening $"
	INTERP_TEXT  // literal segment inside interpolated string
	INTERP_END   // closing "

	// Keywords.
	PUB
	PRIV
	PROT
	CLASS
	RECORD
	INTERFACE
	ENUM
	ABSTRACT
	VIRTUAL
	OVERRIDE
	STATIC
	EXTERN
	NEW
	VAR
	IF
	ELSE
	WHILE
	FOR
	FOREACH
	IN
	IS
	MATCH
	WHEN
	RETURN
	FAIL
	DEFER
	SPAWN
	OR
	USE
	AS
	TRUE
	FALSE
	NULL
	THIS
	BASE
	BREAK
	CONTINUE

	// Operators.
	PLUS       // +
	MINUS      // -
	PLUS_PLUS  // ++
	MINUS_MINUS // --
	STAR       // *
	SLASH      // /
	PERCENT    // %
	ASSIGN     // =
	FAT_ARROW  // =>
	PLUS_EQ    // +=
	MINUS_EQ   // -=
	STAR_EQ    // *=
	SLASH_EQ   // /=
	PERCENT_EQ // %=
	EQ         // ==
	NEQ        // !=
	LT         // <
	LTE        // <=
	GT         // >
	GTE        // >=
	AND        // &&
	OR_OP      // ||
	BANG       // !
	QUESTION   // ?
	COALESCE   // ??
	SAFE_DOT   // ?.

	// Delimiters.
	COLON     // :
	SEMICOLON // ;
	COMMA     // ,
	DOT       // .
	DOT_DOT   // ..
	AT        // @
	LPAREN    // (
	RPAREN    // )
	LBRACE    // {
	RBRACE    // }
	LBRACKET  // [
	RBRACKET  // ]
)

var typeNames = map[Type]string{
	ILLEGAL:      "ILLEGAL",
	EOF:          "EOF",
	IDENT:        "IDENT",
	INT:          "INT",
	FLOAT:        "FLOAT",
	STRING:       "STRING",
	CHAR:         "CHAR",
	INTERP_BEGIN: "INTERP_BEGIN",
	INTERP_TEXT:  "INTERP_TEXT",
	INTERP_END:   "INTERP_END",
	PUB:          "pub",
	PRIV:         "priv",
	PROT:         "prot",
	CLASS:        "class",
	RECORD:       "record",
	INTERFACE:    "interface",
	ENUM:         "enum",
	ABSTRACT:     "abstract",
	VIRTUAL:      "virtual",
	OVERRIDE:     "override",
	STATIC:       "static",
	EXTERN:       "extern",
	NEW:          "new",
	VAR:          "var",
	IF:           "if",
	ELSE:         "else",
	WHILE:        "while",
	FOR:          "for",
	FOREACH:      "foreach",
	IN:           "in",
	IS:           "is",
	MATCH:        "match",
	WHEN:         "when",
	RETURN:       "return",
	FAIL:         "fail",
	DEFER:        "defer",
	SPAWN:        "spawn",
	OR:           "or",
	USE:          "use",
	AS:           "as",
	TRUE:         "true",
	FALSE:        "false",
	NULL:         "null",
	THIS:         "this",
	BASE:         "base",
	BREAK:        "break",
	CONTINUE:     "continue",
	PLUS:         "+",
	MINUS:        "-",
	PLUS_PLUS:    "++",
	MINUS_MINUS:  "--",
	STAR:         "*",
	SLASH:        "/",
	PERCENT:      "%",
	ASSIGN:       "=",
	FAT_ARROW:    "=>",
	PLUS_EQ:      "+=",
	MINUS_EQ:     "-=",
	STAR_EQ:      "*=",
	SLASH_EQ:     "/=",
	PERCENT_EQ:   "%=",
	EQ:           "==",
	NEQ:          "!=",
	LT:           "<",
	LTE:          "<=",
	GT:           ">",
	GTE:          ">=",
	AND:          "&&",
	OR_OP:        "||",
	BANG:         "!",
	QUESTION:     "?",
	COALESCE:     "??",
	SAFE_DOT:     "?.",
	COLON:        ":",
	SEMICOLON:    ";",
	COMMA:        ",",
	DOT:          ".",
	DOT_DOT:      "..",
	AT:           "@",
	LPAREN:       "(",
	RPAREN:       ")",
	LBRACE:       "{",
	RBRACE:       "}",
	LBRACKET:     "[",
	RBRACKET:     "]",
}

func (t Type) String() string {
	if s, ok := typeNames[t]; ok {
		return s
	}
	return fmt.Sprintf("TOKEN(%d)", t)
}

var keywords = map[string]Type{
	"pub":       PUB,
	"priv":      PRIV,
	"prot":      PROT,
	"class":     CLASS,
	"record":    RECORD,
	"interface": INTERFACE,
	"enum":      ENUM,
	"abstract":  ABSTRACT,
	"virtual":   VIRTUAL,
	"override":  OVERRIDE,
	"static":    STATIC,
	"extern":    EXTERN,
	"new":       NEW,
	"var":       VAR,
	"if":        IF,
	"else":      ELSE,
	"while":     WHILE,
	"for":       FOR,
	"foreach":   FOREACH,
	"in":        IN,
	"is":        IS,
	"match":     MATCH,
	"when":      WHEN,
	"return":    RETURN,
	"fail":      FAIL,
	"defer":     DEFER,
	"spawn":     SPAWN,
	"or":        OR,
	"use":       USE,
	"as":        AS,
	"true":      TRUE,
	"false":     FALSE,
	"null":      NULL,
	"this":      THIS,
	"base":      BASE,
	"break":     BREAK,
	"continue":  CONTINUE,
}

// LookupIdent returns the keyword token type for ident, or IDENT if none matches.
func LookupIdent(ident string) Type {
	if tok, ok := keywords[ident]; ok {
		return tok
	}
	return IDENT
}

// Span marks a source location (1-based line and column).
type Span struct {
	File   string
	Line   int
	Col    int
	Offset int
}

func (s Span) String() string {
	if s.File != "" {
		return fmt.Sprintf("%s:%d:%d", s.File, s.Line, s.Col)
	}
	return fmt.Sprintf("%d:%d", s.Line, s.Col)
}

// Token is a single lexical unit produced by the lexer.
type Token struct {
	Type    Type
	Literal string
	Span    Span
}
