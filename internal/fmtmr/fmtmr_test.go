package fmtmr

import "testing"

func TestFormatIndentationAndBlankLines(t *testing.T) {
	in := `
class Foo {
pub int Bar() {   
if true {
return 1;
}


return 0;
}
}
`
	want := `class Foo {
    pub int Bar() {
        if true {
            return 1;
        }

        return 0;
    }
}
`
	got := Format(in)
	if got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
	// Formatting must be idempotent.
	if Format(got) != got {
		t.Fatalf("Format is not idempotent")
	}
}

func TestFormatPreservesRawStringsAndIgnoresBracesInStrings(t *testing.T) {
	in := `int main() {
var s = "{ } } {";
var raw = """
line1
  indented
""";
return 0;
}`
	want := `int main() {
    var s = "{ } } {";
    var raw = """
line1
  indented
""";
    return 0;
}
`
	got := Format(in)
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
