package vm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/compiler"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
)

func stdPrelude(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, name := range []string{"System/Text.mr", "System/Console.mr", "System/IO.mr", "System/Environment.mr", "System/Convert.mr"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "std", name))
		if err != nil {
			t.Fatalf("read std/%s: %v", name, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "use System.") {
				continue
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func mergeStd(t *testing.T, src string) string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "use System.") {
			continue
		}
		lines = append(lines, line)
	}
	return stdPrelude(t) + strings.Join(lines, "\n")
}

func runSource(t *testing.T, src string) (int, string, string) {
	t.Helper()
	full := mergeStd(t, src)
	tokens, lexErrs := lexer.New("test.mr", full).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("test.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}
	mod, err := compiler.Compile(prog)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	var out, errOut bytes.Buffer
	machine := New(mod)
	machine.Stdout = &out
	machine.Stderr = &errOut
	code, err := machine.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	return code, out.String(), errOut.String()
}

func TestRunDesignCheckoutExample(t *testing.T) {
	src := `
use System.Console;

@error
enum CheckoutError {
    EmptyCart,
    NotEnoughStock,
}

interface IReservable {
    int!CheckoutError Reserve(int requested);
}

class Inventory(pub int Available) : IReservable {
    pub int!CheckoutError Reserve(int requested) {
        if requested == 0 {
            fail CheckoutError.EmptyCart;
        }
        if requested > Available {
            fail CheckoutError.NotEnoughStock;
        }
        Available -= requested;
        return Available;
    }
}

class CheckoutService(priv IReservable inventory) {
    pub int!CheckoutError Run(int requested) {
        var remaining = inventory.Reserve(requested)?;
        Console.WriteLine($"Order reserved. Left: {remaining}");
        return remaining;
    }
}

int main() {
    var service = new CheckoutService(new Inventory(8));
    var left = service.Run(3) or err {
        if err == CheckoutError.EmptyCart {
            Console.ErrorLine("Add at least one item.");
        } else {
            Console.ErrorLine("Not enough stock.");
        }
        return 1;
    };

    var safeLeft = service.Run(99) or 0;
    Console.WriteLine($"left={left} safe={safeLeft}");
    return 0;
}
`
	code, stdout, stderr := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "Order reserved. Left: 5") {
		t.Errorf("expected reservation output, got: %q", stdout)
	}
	if !strings.Contains(stdout, "left=5 safe=0") {
		t.Errorf("expected fallback output, got: %q", stdout)
	}
}

func TestRunErrorHandlerBlock(t *testing.T) {
	src := `
@error enum Err { Boom }

int!Err FailAlways() {
    fail Err.Boom;
}

int main() {
    var v = FailAlways() or err {
        if err == Err.Boom {
            Console.ErrorLine("caught boom");
        }
        return 7;
    };
    return v;
}
`
	code, _, stderr := runSource(t, src)
	if code != 7 {
		t.Fatalf("got exit code %d, want 7", code)
	}
	if !strings.Contains(stderr, "caught boom") {
		t.Errorf("expected stderr message, got: %q", stderr)
	}
}

func TestRunInheritanceAndVirtualOverride(t *testing.T) {
	src := `
class Animal(pub string Name) {
    pub virtual string Speak() {
        return "...";
    }
}

class Dog(pub string Name) : Animal {
    pub override string Speak() {
        return $"{Name}: Woof!";
    }
}

int main() {
    Animal a = new Dog("Rex");
    Console.WriteLine(a.Speak());
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	if strings.TrimSpace(stdout) != "Rex: Woof!" {
		t.Errorf("got stdout %q, want %q", stdout, "Rex: Woof!")
	}
}

func TestRunShortCircuitLogicalOps(t *testing.T) {
	src := `
bool Boom() {
    Console.WriteLine("BOOM");
    return true;
}

int main() {
    if false && Boom() {
        return 1;
    }
    if true || Boom() {
        Console.WriteLine("or-short-circuited");
    }
    if true && !false {
        Console.WriteLine("and-ok");
    }
    if false || true {
        Console.WriteLine("or-ok");
    }
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	if strings.Contains(stdout, "BOOM") {
		t.Fatalf("expected short-circuit to skip Boom(), got stdout: %q", stdout)
	}
	for _, want := range []string{"or-short-circuited", "and-ok", "or-ok"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in stdout: %q", want, stdout)
		}
	}
}

func TestRunFieldInitializers(t *testing.T) {
	src := `
class Base {
    prot int baseCount = 10;
}

class Counter(pub int Step) : Base {
    priv int value = 0;

    pub int Next() {
        value += Step;
        return baseCount + value;
    }
}

int main() {
    var c = new Counter(5);
    Console.WriteLine(c.Next());
    Console.WriteLine(c.Next());
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "15\n20\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunListMapStringMethods(t *testing.T) {
	src := `
int main() {
    var nums = [1, 2];
    nums.Add(3);
    Console.WriteLine($"len={nums.Len()} has2={nums.Contains(2)} pop={nums.Pop()} lenAfter={nums.Len()}");

    var m = {"a": 1};
    m.Set("b", 2);
    Console.WriteLine($"mapLen={m.Len()} hasB={m.ContainsKey("b")} rem={m.Remove("a")} mapLen2={m.Len()}");

    var s = "  Hello, Marsh!  ".Trim();
    Console.WriteLine($"{s.ToUpper()} | {s.StartsWith("Hello")} | {s.Contains("Marsh")}");
    var parts = s.Split(", ");
    Console.WriteLine($"parts={parts.Len()} first={parts[0]} second={parts[1]}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"len=3 has2=true pop=3 lenAfter=2",
		"mapLen=2 hasB=true rem=true mapLen2=1",
		"HELLO, MARSH! | true | true",
		"parts=2 first=Hello second=Marsh!",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunIncDec(t *testing.T) {
	src := `
class Counter {
    pub int n = 10;
}

int main() {
    var i = 5;
    Console.WriteLine($"post={i++} after={i}");
    Console.WriteLine($"pre={++i} after={i}");
    Console.WriteLine($"postDec={i--} after={i}");
    Console.WriteLine($"preDec={--i} after={i}");

    var sum = 0;
    for var k = 0; k < 4; k++ {
        sum += k;
    }
    Console.WriteLine($"sum={sum}");

    var c = new Counter();
    Console.WriteLine($"fieldPost={c.n++} fieldPre={++c.n}");
    var list = [1, 2];
    Console.WriteLine($"idxPost={list[0]++} idxNow={list[0]}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"post=5 after=6",
		"pre=7 after=7",
		"postDec=7 after=6",
		"preDec=5 after=5",
		"sum=6",
		"fieldPost=10 fieldPre=12",
		"idxPost=1 idxNow=2",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunForEach(t *testing.T) {
	src := `
int main() {
    var nums = [10, 20, 30, 40];
    var sum = 0;
    foreach var n in nums {
        if n == 20 {
            continue;
        }
        if n == 40 {
            break;
        }
        sum += n;
    }
    Console.WriteLine($"sum={sum}");

    var word = "hi!";
    var chars = "";
    foreach var ch in word {
        chars = $"{chars}{ch}-";
    }
    Console.WriteLine($"chars={chars}");

    var m = {"only": 99};
    foreach var k in m {
        Console.WriteLine($"map={k}:{m[k]}");
    }
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "sum=40\nchars=h-i-!-\nmap=only:99\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunOrErrStatementFallThrough(t *testing.T) {
	src := `
@error enum Err { Bad }

void!Err FailVoid() {
    fail Err.Bad;
}

int!Err FailInt() {
    fail Err.Bad;
}

int main() {
    FailVoid() or err {
        Console.WriteLine($"void caught: {err}");
    };
    FailInt() or err {
        Console.WriteLine($"int caught: {err}");
    };
    Console.WriteLine("continued");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "void caught: Err.Bad\nint caught: Err.Bad\ncontinued\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunMatch(t *testing.T) {
	src := `
@error enum CheckoutError {
    EmptyCart,
    NotEnoughStock,
}

enum Priority {
    Low,
    Medium,
    High,
}

int!CheckoutError Buy(int qty) {
    if qty == 0 {
        fail CheckoutError.EmptyCart;
    }
    if qty > 5 {
        fail CheckoutError.NotEnoughStock;
    }
    return 5 - qty;
}

string Label(Priority p) {
    return match p {
        Priority.Low => "low",
        Priority.Medium => "medium",
        Priority.High => "high",
    };
}

int main() {
    Console.WriteLine(Label(Priority.Low));
    Console.WriteLine(Label(Priority.High));

    Buy(99) or err {
        match err {
            CheckoutError.EmptyCart => Console.WriteLine("empty"),
            CheckoutError.NotEnoughStock => Console.WriteLine("no-stock"),
        }
    };

    var code = 2;
    var desc = match code {
        1 => "one",
        2 => "two",
        _ => "other",
    };
    Console.WriteLine(desc);
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "low\nhigh\nno-stock\ntwo\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunStdFs(t *testing.T) {
	path := filepath.ToSlash(filepath.Join(t.TempDir(), "notes.txt"))
	src := `
use System.Console;
use System.IO;

int main() {
    var path = "` + path + `";
    Console.WriteLine($"existsBefore={File.Exists(path)}");

    var missing = File.ReadAllText(path) or "fallback";
    Console.WriteLine($"missing={missing}");

    File.WriteAllText(path, "hello") or err {
        Console.ErrorLine($"write failed: {err}");
        return 1;
    };
    File.AppendAllText(path, " marsh") or err {
        Console.ErrorLine($"append failed: {err}");
        return 1;
    };
    Console.WriteLine($"existsAfter={File.Exists(path)}");

    var content = File.ReadAllText(path) or err {
        match err {
            IoError.NotFound => Console.ErrorLine("not found"),
            IoError.PermissionDenied => Console.ErrorLine("denied"),
            IoError.Failed => Console.ErrorLine("failed"),
        }
        return 1;
    };
    Console.WriteLine($"content={content}");

    File.Delete(path) or err {
        Console.ErrorLine($"remove failed: {err}");
        return 1;
    };
    Console.WriteLine($"existsFinal={File.Exists(path)}");
    return 0;
}
`
	code, stdout, stderr := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0 (stderr: %s)", code, stderr)
	}
	want := strings.Join([]string{
		"existsBefore=false",
		"missing=fallback",
		"existsAfter=true",
		"content=hello marsh",
		"existsFinal=false",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunParseAndEnvAndExit(t *testing.T) {
	t.Setenv("MARSH_TEST_NAME", "Marsh")
	src := `
int main() {
    var n = Convert.ToInt(" 42 ") or 0;
    var bad = Convert.ToInt("abc") or err {
        match err {
            ParseError.InvalidFormat => Console.WriteLine("invalid-int"),
            ParseError.Overflow => Console.WriteLine("overflow-int"),
        }
        return 1;
    };
    var f = Convert.ToFloat("3.5") or 0.0;
    var a = Environment.Args();
    var env = Environment.Get("MARSH_TEST_NAME");
    var missing = Environment.Get("MARSH_DOES_NOT_EXIST_12345");
    Console.WriteLine($"n={n} f={f} args={a.Len()} env={env} missing={missing}");
    if bad == 0 {
        return 1;
    }
    return 0;
}
`
	tokens, lexErrs := lexer.New("test.mr", stdPrelude(t)+src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("test.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}
	mod, err := compiler.Compile(prog)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	var out bytes.Buffer
	m := New(mod)
	m.Stdout = &out
	m.Args = []string{"--flag", "value"}
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	if code != 1 {
		t.Fatalf("got exit code %d, want 1", code)
	}
	if strings.TrimSpace(out.String()) != "invalid-int" {
		t.Errorf("got stdout %q, want %q", out.String(), "invalid-int")
	}
}

func TestRunParseSuccessAndArgsAndExit(t *testing.T) {
	t.Setenv("MARSH_TEST_NAME", "Marsh")
	src := `
int main() {
    var n = Convert.ToInt("42") or 0;
    var f = Convert.ToFloat("2.5") or 0.0;
    var a = Environment.Args();
    var env = Environment.Get("MARSH_TEST_NAME");
    Console.WriteLine($"n={n} f={f} first={a[0]} len={a.Len()} env={env}");
    Environment.Exit(3);
    Console.WriteLine("should-not-run");
    return 0;
}
`
	tokens, lexErrs := lexer.New("test.mr", stdPrelude(t)+src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("test.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}
	mod, err := compiler.Compile(prog)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	var out bytes.Buffer
	m := New(mod)
	m.Stdout = &out
	m.Args = []string{"hello", "world"}
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	if code != 3 {
		t.Fatalf("got exit code %d, want 3", code)
	}
	want := "n=42 f=2.5 first=hello len=2 env=Marsh\n"
	if out.String() != want {
		t.Errorf("got stdout %q, want %q", out.String(), want)
	}
}

func TestRunCoalesceAndBaseCall(t *testing.T) {
	src := `
class Greeter {
    pub virtual string Greet(string name) {
        return $"Hello, {name}";
    }
}

class ExcitedGreeter : Greeter {
    pub override string Greet(string name) {
        return $"{base.Greet(name)}!";
    }
}

int main() {
    string? missing = null;
    string? present = "Marsh";
    Console.WriteLine(missing ?? "default");
    Console.WriteLine(present ?? "default");

    var g = new ExcitedGreeter();
    Console.WriteLine(g.Greet(present ?? "World"));
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "default\nMarsh\nHello, Marsh!\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunProperties(t *testing.T) {
	src := `
class Person(pub string First, pub string Last) {
    pub int Age { get; priv set; } = 20;
    pub string Nick { get; set; } = "";
    pub string FullName => $"{First} {Last}";

    pub void Birthday() {
        Age++;
    }
}

int main() {
    var p = new Person("Ada", "Lovelace");
    p.Nick = "Countess";
    p.Birthday();
    Console.WriteLine($"{p.FullName} ({p.Nick}), age={p.Age}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "Ada Lovelace (Countess), age=21\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunInputDirsTimeAndRand(t *testing.T) {
	base := filepath.ToSlash(t.TempDir())
	src := `
use System.Console;
use System.IO;

int main() {
    var line1 = Console.ReadLine() ?? "eof";
    var line2 = Console.ReadLine() ?? "eof";
    Console.WriteLine($"lines={line1},{line2}");

    var dir = File.Join("` + base + `", "sub");
    File.CreateDir(dir) or err {
        Console.ErrorLine($"mkdir failed: {err}");
        return 1;
    };
    var file = File.Join(dir, "a.txt");
    File.WriteAllText(file, "ok") or err {
        return 1;
    };
    var entries = File.ListDir(dir) or [];
    Console.WriteLine($"isDir={File.IsDir(dir)} count={entries.Len()} first={entries[0]}");

    var t0 = Environment.NowMs();
    Environment.Sleep(1);
    var t1 = Environment.NowMs();
    var r = Environment.RandInt(10, 20);
    Console.WriteLine($"timeOk={t1 >= t0} randOk={r >= 10 && r < 20}");
    return 0;
}
`
	tokens, lexErrs := lexer.New("test.mr", mergeStd(t, src)).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("test.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}
	mod, err := compiler.Compile(prog)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	var out, errOut bytes.Buffer
	m := New(mod)
	m.Stdin = strings.NewReader("hello marsh\n")
	m.Stdout = &out
	m.Stderr = &errOut
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	if code != 0 {
		t.Fatalf("got exit code %d, want 0 (stderr: %s)", code, errOut.String())
	}
	want := strings.Join([]string{
		"lines=hello marsh,eof",
		"isDir=true count=1 first=a.txt",
		"timeOk=true randOk=true",
	}, "\n") + "\n"
	if out.String() != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestRunLambdasAndClosures(t *testing.T) {
	src := `
List<int> Filter(List<int> items, Func<int, bool> pred) {
    List<int> result = [];
    foreach var x in items {
        if pred(x) {
            result.Add(x);
        }
    }
    return result;
}

int main() {
    Func<int, int> dbl = x => x * 2;
    Func<int, int, int> add = (int a, int b) => a + b;
    var factor = 3;
    Func<int, int> mul = x => x * factor;
    Func<void> sayHi = () => {
        Console.WriteLine("hi from lambda");
    };

    sayHi();
    Console.WriteLine($"dbl={dbl(5)} add={add(4, 6)} mul={mul(7)}");

    var threshold = 2;
    var big = Filter([1, 2, 3, 4, 5], x => x > threshold);
    Console.WriteLine($"big={big.Len()} first={big[0]} last={big[big.Len() - 1]}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "hi from lambda\ndbl=10 add=10 mul=21\nbig=3 first=3 last=5\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunBaseConstructorAndAbstract(t *testing.T) {
	src := `
abstract class Animal(pub string Name) {
    pub abstract string Speak();
}

class Dog(string dogName, pub string Breed) : Animal(dogName) {
    pub override string Speak() {
        return $"{Name} ({Breed}): Woof!";
    }
}

int main() {
    Animal a = new Dog("Rex", "Husky");
    Console.WriteLine(a.Speak());
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "Rex (Husky): Woof!\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunSafeCallAndNullNarrowing(t *testing.T) {
	src := `
class User(pub string Name) {
    pub string Upper() {
        return Name.ToUpper();
    }
}

int main() {
    User? nobody = null;
    User? ada = new User("Ada");

    Console.WriteLine(nobody?.Name ?? "anon");
    Console.WriteLine(ada?.Name ?? "anon");
    Console.WriteLine(nobody?.Upper() ?? "none");
    Console.WriteLine(ada?.Upper() ?? "none");

    string? greeting = "hello";
    if greeting != null {
        Console.WriteLine(greeting.ToUpper());
    }

    string? empty = null;
    if empty == null {
        Console.WriteLine("was-null");
    } else {
        Console.WriteLine(empty.ToUpper());
    }
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"anon",
		"Ada",
		"none",
		"ADA",
		"HELLO",
		"was-null",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunIsTypeCheck(t *testing.T) {
	src := `
interface IPet {}

class Animal(pub string Name) {}
class Dog(string n) : Animal(n), IPet {}
class Cat(string n) : Animal(n) {}

int main() {
    Animal a = new Dog("Rex");
    Animal b = new Cat("Mittens");
    Animal? c = null;

    Console.WriteLine($"aDog={a is Dog} aAnimal={a is Animal} aPet={a is IPet} aCat={a is Cat}");
    Console.WriteLine($"bDog={b is Dog} bCat={b is Cat} cDog={c is Dog}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "aDog=true aAnimal=true aPet=true aCat=false\nbDog=false bCat=true cDog=false\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunDefaultParams(t *testing.T) {
	src := `
string Greet(string name, string prefix = "Hello", string suffix = "!") {
    return $"{prefix}, {name}{suffix}";
}

class Logger {
    pub void Log(string msg, bool shout = false) {
        if shout {
            Console.WriteLine(msg.ToUpper());
        } else {
            Console.WriteLine(msg);
        }
    }
}

int main() {
    Console.WriteLine(Greet("Marsh"));
    Console.WriteLine(Greet("Marsh", "Hi"));
    Console.WriteLine(Greet("Marsh", "Hey", "?"));

    var log = new Logger();
    log.Log("quiet");
    log.Log("loud", true);
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"Hello, Marsh!",
		"Hi, Marsh!",
		"Hey, Marsh?",
		"quiet",
		"LOUD",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunGenerics(t *testing.T) {
	src := `
class Box<T>(pub T Value) {
    pub T Get() {
        return Value;
    }
}

class Pair<A, B>(pub A First, pub B Second) {}

T Identity<T>(T x) {
    return x;
}

T FirstItem<T>(List<T> items) {
    return items[0];
}

List<B> Transform<A, B>(List<A> items, Func<A, B> fn) {
    List<B> out = [];
    foreach var x in items {
        out.Add(fn(x));
    }
    return out;
}

int main() {
    var intBox = new Box<int>(42);
    var strBox = new Box<string>("marsh");
    var pair = new Pair<string, int>("age", 7);

    Console.WriteLine($"boxes={intBox.Get()},{strBox.Get()} pair={pair.First}:{pair.Second}");
    Console.WriteLine($"id={Identity<int>(9)},{Identity("ok")} first={FirstItem([10, 20, 30])}");

    var doubled = Transform([1, 2, 3], x => x * 10);
    Console.WriteLine($"tx={doubled[0]},{doubled[1]},{doubled[2]}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"boxes=42,marsh pair=age:7",
		"id=9,ok first=10",
		"tx=10,20,30",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunTernaryOperator(t *testing.T) {
	src := `
@error enum Err { Fail }

int!Err Ok(int v) {
    return v;
}

int!Err Calc(bool flag) {
    var x = Ok(10)? - 3;
    var sign = flag ? 1 : -1;
    return x * sign;
}

int main() {
    var a = Calc(true) or 0;
    var b = Calc(false) or 0;
    var label = a > 0 ? "pos" : "neg";
    Console.WriteLine($"a={a} b={b} label={label}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "a=7 b=-7 label=pos\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunRecords(t *testing.T) {
	src := `
record User(string Name, int Age);
record Point<T>(T X, T Y);

int main() {
    var a = new User("Ala", 22);
    var b = new User("Ala", 22);
    var c = new User("Jan", 17);

    Console.WriteLine($"eq={a == b} neq={a != c} diff={a == c}");
    Console.WriteLine(a);

    var p1 = new Point<int>(1, 2);
    var p2 = new Point<int>(1, 2);
    Console.WriteLine($"ptEq={p1 == p2}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "eq=true neq=true diff=false\nUser { Name = Ala, Age = 22 }\nptEq=true\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunMutableClosures(t *testing.T) {
	src := `
Func<int> MakeCounter(int start) {
    var count = start;
    return () => {
        count++;
        return count;
    };
}

int main() {
    var c1 = MakeCounter(10);
    var c2 = MakeCounter(0);
    Console.WriteLine($"c1={c1()},{c1()} c2={c2()}");

    var total = 0;
    Func<int, void> add = n => {
        total += n;
    };
    Func<int> get = () => total;
    add(5);
    add(7);
    Console.WriteLine($"total={total} get={get()}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "c1=11,12 c2=1\ntotal=12 get=12\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunStaticMembers(t *testing.T) {
	src := `
class Counter {
    pub static int Total = 0;

    pub static int Next() {
        Total++;
        return Total;
    }
}

class User(pub string Name) {
    pub static User Guest() {
        return new User("Guest");
    }
}

int main() {
    var g = User.Guest();
    var a = Counter.Next();
    var b = Counter.Next();
    Counter.Total += 10;
    Console.WriteLine($"{g.Name} {a} {b} {Counter.Total}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "Guest 1 2 12\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunDefer(t *testing.T) {
	src := `
@error enum Err { Boom }

int!Err FailWithDefer() {
    defer Console.WriteLine("cleanup-fail");
    Console.WriteLine("before-fail");
    fail Err.Boom;
}

int!Err PropagateWithDefer() {
    defer {
        Console.WriteLine("cleanup-prop");
    }
    var x = FailWithDefer()?;
    return x;
}

int ReturnOrder() {
    defer Console.WriteLine("second");
    defer Console.WriteLine("first");
    Console.WriteLine("body");
    return 42;
}

int main() {
    var r = ReturnOrder();
    Console.WriteLine($"ret={r}");
    PropagateWithDefer() or err {
        Console.WriteLine($"caught={err}");
    };
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"body",
		"first",
		"second",
		"ret=42",
		"before-fail",
		"cleanup-fail",
		"cleanup-prop",
		"caught=Err.Boom",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunIsPatternBinding(t *testing.T) {
	src := `
class Animal(pub string Name) {}
class Dog(string n, pub string Breed) : Animal(n) {
    pub string Bark() {
        return $"{Name} ({Breed}): Woof!";
    }
}
class Cat(string n) : Animal(n) {}

int main() {
    Animal a = new Dog("Rex", "Husky");
    Animal b = new Cat("Mittens");

    if a is Dog d {
        Console.WriteLine(d.Bark());
    }
    if b is Dog d2 {
        Console.WriteLine(d2.Bark());
    } else {
        Console.WriteLine("not-a-dog");
    }
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "Rex (Husky): Woof!\nnot-a-dog\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunSliceAndRangeLoop(t *testing.T) {
	src := `
int main() {
    var sum = 0;
    foreach var i in 1..6 {
        sum += i;
    }
    Console.WriteLine($"sum={sum}");

    var nums = [10, 20, 30, 40, 50];
    var mid = nums[1..4];
    var head = nums[..2];
    var tail = nums[3..];
    Console.WriteLine($"mid={mid} head={head} tail={tail}");

    var word = "MarshLang";
    Console.WriteLine($"s1={word[0..5]} s2={word[5..]} s3={word[..5]}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := strings.Join([]string{
		"sum=15",
		"mid=[20, 30, 40] head=[10, 20] tail=[40, 50]",
		"s1=Marsh s2=Lang s3=Marsh",
	}, "\n") + "\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunCustomIterable(t *testing.T) {
	src := `
interface Iterator<T> {
    T? Next();
}

interface Iterable<T> {
    Iterator<T> Iter();
}

class CountIter(priv int cur, priv int end) : Iterator<int> {
    pub int? Next() {
        if cur >= end {
            return null;
        }
        var val = cur;
        cur++;
        return val;
    }
}

class CountRange(priv int start, priv int end) : Iterable<int> {
    pub Iterator<int> Iter() {
        return new CountIter(start, end);
    }
}

int main() {
    var out = "";
    foreach var n in new CountRange(1, 6) {
        if n == 3 {
            continue;
        }
        if n == 5 {
            break;
        }
        out = $"{out}{n},";
    }
    Console.WriteLine(out);
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "1,2,4,\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunRuntimeStackTrace(t *testing.T) {
	src := `
int Inner(int x) {
    return 10 / x;
}

int Middle() {
    return Inner(0);
}

int main() {
    return Middle();
}
`
	tokens, lexErrs := lexer.New("trace.mr", src).Tokenize()
	if len(lexErrs) != 0 {
		t.Fatalf("lex errors: %v", lexErrs)
	}
	file, parseErrs := parser.New("trace.mr", tokens).ParseFile()
	if len(parseErrs) != 0 {
		t.Fatalf("parse errors: %v", parseErrs)
	}
	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 0 {
		t.Fatalf("type errors: %v", checkErrs)
	}
	mod, err := compiler.Compile(prog)
	if err != nil {
		t.Fatalf("compile error: %v", err)
	}
	_, runErr := New(mod).Run()
	if runErr == nil {
		t.Fatal("expected division by zero runtime error")
	}
	msg := runErr.Error()
	for _, want := range []string{"division by zero", "stack trace:", "at Inner", "at Middle", "at main"} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected %q in error:\n%s", want, msg)
		}
	}
}

func TestRunExpressionBodiedFuncsAndMethods(t *testing.T) {
	src := `
int Add(int a, int b) => a + b;
int Double(this int x) => x * 2;
void Say(string msg) => Console.WriteLine(msg);

class Person(pub string Name) {
    pub string Greet() => $"Hi, {Name}!";
    pub static string Tag() => "marsh-user";
}

int main() {
    var p = new Person("Ada");
    Say(p.Greet());
    Console.WriteLine($"{Add(3, 4)} {5.Double()} {Person.Tag()}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "Hi, Ada!\n7 10 marsh-user\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunNamedArguments(t *testing.T) {
	src := `
string Greet(string name, string prefix = "Hello", string suffix = "!") => $"{prefix}, {name}{suffix}";

int main() {
    Console.WriteLine(Greet(name: "Ada", suffix: "?"));
    Console.WriteLine(Greet("Ada", suffix: "..."));
    Console.WriteLine(Greet(prefix: "Yo", name: "Marsh"));
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "Hello, Ada?\nHello, Ada...\nYo, Marsh!\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunMatchMultiPatternAndGuard(t *testing.T) {
	src := `
string Classify(int n) => match n {
    0 => "zero",
    1, 2, 3 => "small",
    _ when n < 0 => "negative",
    _ when n % 2 == 0 => "big-even",
    _ => "big-odd",
};

int main() {
    Console.WriteLine($"{Classify(0)} {Classify(2)} {Classify(-5)} {Classify(10)} {Classify(9)}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "zero small negative big-even big-odd\n"
	if stdout != want {
		t.Errorf("got stdout %q, want %q", stdout, want)
	}
}

func TestRunTuplesAndDestructuring(t *testing.T) {
	src := `
(int, int) MinMax(List<int> nums) {
    var lo = nums[0];
    var hi = nums[0];
    foreach var n in nums {
        if n < lo { lo = n; }
        if n > hi { hi = n; }
    }
    return (lo, hi);
}

int main() {
    var (lo, hi) = MinMax([5, 1, 9, 3]);
    Console.WriteLine($"min={lo} max={hi}");

    var pair = ("Ada", 22);
    Console.WriteLine($"{pair.Item1}:{pair.Item2} eq={pair == ("Ada", 22)} str={pair}");
    var (_, age) = pair;
    Console.WriteLine($"age={age}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "min=1 max=9\nAda:22 eq=true str=(Ada, 22)\nage=22\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunNegativeIndexing(t *testing.T) {
	src := `
int main() {
    var nums = [10, 20, 30, 40];
    nums[-1] = 99;
    Console.WriteLine($"last={nums[-1]} prev={nums[-2]} slice={nums[-2..]} trim={nums[..-1]}");

    var word = "Marsh!";
    Console.WriteLine($"ch={word[-1]} tail={word[-2..]} init={word[..-1]}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "last=99 prev=30 slice=[30, 99] trim=[10, 20, 30]\nch=! tail=h! init=Marsh\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunSpawnAndChannels(t *testing.T) {
	src := `
int main() {
    var job = spawn {
        return 21 * 2;
    };
    Console.WriteLine($"job={job.Await()}");

    var ch = new Chan<int>(5);
    spawn {
        foreach var i in 1..5 {
            ch.Send(i * i);
        }
        ch.Close();
    };

    var sum = 0;
    foreach var val in ch {
        sum += val;
    }
    Console.WriteLine($"sum={sum}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "job=42\nsum=30\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestRunGenericMethods(t *testing.T) {
	src := `
class Util {
    pub static T Identity<T>(T x) => x;

    pub string Pair<T, U>(T a, U b) => $"{a}:{b}";
}

int main() {
    var u = new Util();
    Console.WriteLine($"id={Util.Identity(42)},{Util.Identity<string>("hi")}");
    Console.WriteLine($"pair={u.Pair(1, "one")},{u.Pair<bool, int>(true, 7)}");
    return 0;
}
`
	code, stdout, _ := runSource(t, src)
	if code != 0 {
		t.Fatalf("got exit code %d, want 0", code)
	}
	want := "id=42,hi\npair=1:one,true:7\n"
	if stdout != want {
		t.Errorf("got stdout:\n%s\nwant:\n%s", stdout, want)
	}
}
