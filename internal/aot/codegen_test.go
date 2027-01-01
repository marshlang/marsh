package aot

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
)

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

func TestBuildAndRunNativeGoFullParity(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("no go toolchain available: %v", err)
	}

	src := `
pub class Console {
    @native("println")
    pub static extern void WriteLine(any value);
}

@error
pub enum ParseError {
    InvalidFormat,
    Overflow
}

pub class Convert {
    @native("parseInt")
    pub static extern int!ParseError ToInt(string s);
}

pub class Regex {
    @native("regexFind")
    pub static extern string? Find(string pattern, string input);
}

pub class Hash {
    @native("base64Encode")
    pub static extern string Base64Encode(string input);
}

int main() {
    // match with multi-pattern and guard
    var score = 15;
    var label = match score {
        0 => "zero",
        1, 2 => "small",
        _ when score > 10 => "large",
        _ => "medium",
    };

    // tuples + destructuring + ItemN
    (int, string) pair = (7, "ok");
    var (code, msg) = pair;

    // list methods, slicing, negative indexing
    var nums = [10, 20, 30];
    nums.Add(40);
    var last = nums[-1];
    var mid = nums[1..3];

    // map methods
    Map<string, int> counts = {};
    counts.Set("a", 5);
    var hasA = counts.ContainsKey("a");

    // concurrency: spawn + Task<T> + Chan<T>
    var ch = new Chan<int>(4);
    var job = spawn {
        foreach var i in 1..4 {
            ch.Send(i * 10);
        }
        ch.Close();
        return 99;
    };
    var chSum = 0;
    foreach var v in ch {
        chSum += v;
    }
    var jobVal = job.Await();

    // native stdlib
    var n = Convert.ToInt("42") or 0;
    var hit = Regex.Find("[0-9]+", "id=88") ?? "";
    var b64 = Hash.Base64Encode("ok");
    var trimmed = "  hi  ".Trim().ToUpper();

    Console.WriteLine($"{label}|{code}:{msg}|{last},{mid.Len()}|{hasA}|{chSum},{jobVal}|{n},{hit},{b64},{trimmed}");
    return 0;
}
`
	tokens, lexErrs := lexer.New("aot_full.mr", src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("aot_full.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}

	binPath := filepath.Join(t.TempDir(), "aot_go_full_bin")
	if err := BuildNativeGo(prog, binPath); err != nil {
		t.Fatalf("BuildNativeGo failed: %v", err)
	}

	out, err := exec.Command(binPath).Output()
	if err != nil {
		t.Fatalf("running Go AOT full parity binary failed: %v", err)
	}
	want := "large|7:ok|40,2|true|60,99|42,88,b2s=,HI\n"
	if string(out) != want {
		t.Errorf("got stdout %q, want %q", string(out), want)
	}
}
