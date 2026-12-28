package diag

import (
	"strings"
	"testing"

	"github.com/marshlang/marsh/internal/token"
)

func TestFormatWithSource(t *testing.T) {
	src := "int main() {\n    int x = \"oops\";\n    return x;\n}\n"
	span := token.Span{File: "bad.mr", Line: 2, Col: 13}
	got := FormatWithSource(span, src, "type error", "cannot assign 'string' to 'int'")

	wantHeader := "bad.mr:2:13: type error: cannot assign 'string' to 'int'"
	if !strings.Contains(got, wantHeader) {
		t.Errorf("missing header %q in:\n%s", wantHeader, got)
	}
	if !strings.Contains(got, "  2 |     int x = \"oops\";") {
		t.Errorf("missing source line in:\n%s", got)
	}
	if !strings.Contains(got, "    |             ^") {
		t.Errorf("misaligned caret in:\n%s", got)
	}
}

func TestFormatWithSourceOutOfRange(t *testing.T) {
	span := token.Span{File: "bad.mr", Line: 99, Col: 1}
	got := FormatWithSource(span, "int main() {}", "parse error", "unexpected EOF")
	want := "bad.mr:99:1: parse error: unexpected EOF"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
