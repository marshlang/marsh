package aot

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
)

func TestBuildAndRunNative(t *testing.T) {
	if _, err := findCC(); err != nil {
		t.Skipf("no C compiler available: %v", err)
	}

	src := `
pub class Console {
    @native("println")
    pub static extern void WriteLine(any value);
}

@error
enum DivError {
    Zero
}

int!DivError SafeDiv(int a, int b) {
    if b == 0 {
        fail DivError.Zero;
    }
    return a / b;
}

int!DivError Compute(int a, int b) {
    var q = SafeDiv(a, b)?;
    return q + 1;
}

class Counter(pub int Val) {
    pub void Add(int n) {
        Val += n;
    }
}

int main() {
    var c = new Counter(10);
    c.Add(5);
    var ok = Compute(20, 4) or 0;
    var bad = Compute(20, 0) or -1;
    var sum = 0;
    foreach var i in 1..5 {
        sum += i;
    }
    Console.WriteLine($"val={c.Val} ok={ok} bad={bad} sum={sum}");
    return 0;
}
`
	tokens, lexErrs := lexer.New("aot.mr", src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("aot.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}

	binPath := filepath.Join(t.TempDir(), "aot_test_bin")
	if err := BuildNative(prog, binPath); err != nil {
		t.Fatalf("BuildNative failed: %v", err)
	}

	out, err := exec.Command(binPath).Output()
	if err != nil {
		t.Fatalf("running native binary failed: %v", err)
	}
	want := "val=15 ok=6 bad=-1 sum=10\n"
	if string(out) != want {
		t.Errorf("got stdout %q, want %q", string(out), want)
	}
}

func TestBuildAndRunNativeGo(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("no go toolchain available: %v", err)
	}

	src := `
pub class Console {
    @native("println")
    pub static extern void WriteLine(any value);
}

@error
enum DivError {
    Zero
}

int!DivError SafeDiv(int a, int b) {
    if b == 0 {
        fail DivError.Zero;
    }
    return a / b;
}

class Counter(pub int Val) {
    pub void Add(int n) {
        Val += n;
    }
}

int main() {
    defer Console.WriteLine("done");
    var c = new Counter(10);
    c.Add(5);
    var items = [1, 2, 3, 4];
    var sum = 0;
    foreach var x in items {
        sum += x;
    }
    var ok = SafeDiv(20, 4) or 0;
    var bad = SafeDiv(20, 0) or -1;
    var mul = (int n) => n * 2;
    Console.WriteLine($"val={c.Val} sum={sum} ok={ok} bad={bad} mul={mul(7)}");
    return 0;
}
`
	tokens, lexErrs := lexer.New("aot_go.mr", src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("aot_go.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}

	binPath := filepath.Join(t.TempDir(), "aot_go_test_bin")
	if err := BuildNativeGo(prog, binPath); err != nil {
		t.Fatalf("BuildNativeGo failed: %v", err)
	}

	out, err := exec.Command(binPath).Output()
	if err != nil {
		t.Fatalf("running Go AOT binary failed: %v", err)
	}
	want := "val=15 sum=10 ok=5 bad=-1 mul=14\ndone\n"
	if string(out) != want {
		t.Errorf("got stdout %q, want %q", string(out), want)
	}
}
