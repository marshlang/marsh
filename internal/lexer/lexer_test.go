package lexer

import (
	"testing"

	"github.com/marshlang/marsh/internal/token"
)

func TestLexerKeywordsAndOperators(t *testing.T) {
	src := `
@error
enum CheckoutError {
	EmptyCart,
	NotEnoughStock,
}

class Inventory(pub int Available) : IReservable {
	pub int!CheckoutError Reserve(int requested) {
		if requested == 0 {
			fail CheckoutError.EmptyCart;
		}
		Available -= requested;
		return Available;
	}
}
`
	tokens, errs := New("test.mr", src).Tokenize()
	if len(errs) != 0 {
		t.Fatalf("unexpected lex errors: %v", errs)
	}

	want := []token.Type{
		token.AT, token.IDENT,
		token.ENUM, token.IDENT, token.LBRACE,
		token.IDENT, token.COMMA,
		token.IDENT, token.COMMA,
		token.RBRACE,
		token.CLASS, token.IDENT, token.LPAREN, token.PUB, token.IDENT, token.IDENT, token.RPAREN, token.COLON, token.IDENT, token.LBRACE,
		token.PUB, token.IDENT, token.BANG, token.IDENT, token.IDENT, token.LPAREN, token.IDENT, token.IDENT, token.RPAREN, token.LBRACE,
		token.IF, token.IDENT, token.EQ, token.INT, token.LBRACE,
		token.FAIL, token.IDENT, token.DOT, token.IDENT, token.SEMICOLON,
		token.RBRACE,
		token.IDENT, token.MINUS_EQ, token.IDENT, token.SEMICOLON,
		token.RETURN, token.IDENT, token.SEMICOLON,
		token.RBRACE,
		token.RBRACE,
		token.EOF,
	}

	if len(tokens) != len(want) {
		t.Fatalf("got %d tokens, want %d\ntokens: %v", len(tokens), len(want), tokens)
	}
	for i, wt := range want {
		if tokens[i].Type != wt {
			t.Errorf("token[%d]: got %s (%q), want %s", i, tokens[i].Type, tokens[i].Literal, wt)
		}
	}
}

func TestLexerInterpolatedString(t *testing.T) {
	src := `$"Left: {remaining} (cost: {a + b}) {{ok}}"`
	tokens, errs := New("interp.mr", src).Tokenize()
	if len(errs) != 0 {
		t.Fatalf("unexpected lex errors: %v", errs)
	}

	wantTypes := []token.Type{
		token.INTERP_BEGIN,
		token.INTERP_TEXT,
		token.LBRACE, token.IDENT, token.RBRACE,
		token.INTERP_TEXT,
		token.LBRACE, token.IDENT, token.PLUS, token.IDENT, token.RBRACE,
		token.INTERP_TEXT,
		token.INTERP_END,
		token.EOF,
	}
	if len(tokens) != len(wantTypes) {
		t.Fatalf("got %d tokens, want %d\ntokens: %v", len(tokens), len(wantTypes), tokens)
	}
	for i, wt := range wantTypes {
		if tokens[i].Type != wt {
			t.Errorf("token[%d]: got %s (%q), want %s", i, tokens[i].Type, tokens[i].Literal, wt)
		}
	}
	if tokens[1].Literal != "Left: " {
		t.Errorf("segment 1: got %q, want %q", tokens[1].Literal, "Left: ")
	}
	if tokens[11].Literal != ") {ok}" {
		t.Errorf("segment 11: got %q, want %q", tokens[11].Literal, ") {ok}")
	}
}

func TestLexerCommentsAndNumbers(t *testing.T) {
	src := `
// line comment
/* block
   comment */
42 1_000 3.14 'a' '\n' "hi\t!"
`
	tokens, errs := New("num.mr", src).Tokenize()
	if len(errs) != 0 {
		t.Fatalf("unexpected lex errors: %v", errs)
	}
	if len(tokens) != 7 { // 6 literals + EOF
		t.Fatalf("got %d tokens, want 7: %v", len(tokens), tokens)
	}
	if tokens[0].Type != token.INT || tokens[0].Literal != "42" {
		t.Errorf("got %+v", tokens[0])
	}
	if tokens[1].Type != token.INT || tokens[1].Literal != "1000" {
		t.Errorf("got %+v", tokens[1])
	}
	if tokens[2].Type != token.FLOAT || tokens[2].Literal != "3.14" {
		t.Errorf("got %+v", tokens[2])
	}
	if tokens[3].Type != token.CHAR || tokens[3].Literal != "a" {
		t.Errorf("got %+v", tokens[3])
	}
	if tokens[4].Type != token.CHAR || tokens[4].Literal != "\n" {
		t.Errorf("got %+v", tokens[4])
	}
	if tokens[5].Type != token.STRING || tokens[5].Literal != "hi\t!" {
		t.Errorf("got %+v", tokens[5])
	}
}

func TestLexerRawMultilineString(t *testing.T) {
	src := "\"\"\"\n{\"name\": \"Marsh\"}\npath=C:\\tmp\"\"\""
	tokens, errs := New("raw.mr", src).Tokenize()
	if len(errs) != 0 {
		t.Fatalf("unexpected lex errors: %v", errs)
	}
	if len(tokens) != 2 || tokens[0].Type != token.STRING {
		t.Fatalf("unexpected tokens: %v", tokens)
	}
	want := "{\"name\": \"Marsh\"}\npath=C:\\tmp"
	if tokens[0].Literal != want {
		t.Errorf("got %q, want %q", tokens[0].Literal, want)
	}
}
