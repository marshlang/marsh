package loader

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/compiler"
	"github.com/marshlang/marsh/internal/vm"
)

func writeTempFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func TestLoadMultiFileAndRun(t *testing.T) {
	t.Setenv("MARSH_STD", "../../std")
	dir := t.TempDir()
	writeTempFile(t, dir, "math/vec.mr", `
pub class Vec2(pub int X, pub int Y) {
    pub int Sum() {
        return X + Y;
    }
}
`)
	entry := writeTempFile(t, dir, "main.mr", `
use System.Console;
use math.vec;

int main() {
    var v = new Vec2(3, 4);
    Console.WriteLine($"sum={v.Sum()}");
    return 0;
}
`)

	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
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
	m := vm.New(mod)
	m.Stdout = &out
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	if code != 0 || strings.TrimSpace(out.String()) != "sum=7" {
		t.Fatalf("got code=%d stdout=%q, want code=0 stdout=\"sum=7\"", code, out.String())
	}
}

func TestLoadDetectsCycle(t *testing.T) {
	dir := t.TempDir()
	writeTempFile(t, dir, "a.mr", `
use b;
pub int A() { return 1; }
`)
	writeTempFile(t, dir, "b.mr", `
use a;
pub int B() { return 2; }
`)
	entry := filepath.Join(dir, "a.mr")
	_, err := Load(entry)
	if err == nil || !strings.Contains(err.Error(), "cyclic import") {
		t.Fatalf("expected cyclic import error, got: %v", err)
	}
}

func TestLoadMissingModule(t *testing.T) {
	dir := t.TempDir()
	entry := writeTempFile(t, dir, "main.mr", `
use does.not.exist;
int main() { return 0; }
`)
	_, err := Load(entry)
	if err == nil || !strings.Contains(err.Error(), "cannot find module") {
		t.Fatalf("expected missing module error, got: %v", err)
	}
}

func TestLoadStdMarshModules(t *testing.T) {
	dir := t.TempDir()
	entry := writeTempFile(t, dir, "main.mr", `
use System.Console;
use System.Math;
use System.IO;
use System.Text;

int main() {
    Console.WriteLine($"math={Math.Abs(-7)},{Math.Clamp(15, 0, 10)},{Math.Pow(2, 5)},{Math.Sum([1, 2, 3, 4])},{Math.Factorial(5)}");
    Console.WriteLine($"path={Path.GetFileName("a/b/c.mr")},{Path.GetDirectoryName("a/b/c.mr")},{Path.GetExtension("a/b/c.mr")}");
    Console.WriteLine($"str={Text.IsBlank("  ")},{Text.Repeat("ha", 3)},{Text.Join(["x", "y", "z"], "-")}");
    return 0;
}
`)
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "std"))
	if err != nil {
		t.Fatalf("abs std: %v", err)
	}
	t.Setenv("MARSH_STD", repoRoot)

	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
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
	m := vm.New(mod)
	m.Stdout = &out
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	want := strings.Join([]string{
		"math=7,10,32,10,120",
		"path=c.mr,a/b,.mr",
		"str=true,hahaha,x-y-z",
	}, "\n") + "\n"
	if code != 0 || out.String() != want {
		t.Fatalf("got code=%d stdout=%q, want code=0 stdout=%q", code, out.String(), want)
	}
}

func TestSystemFolderImportAndDateTime(t *testing.T) {
	dir := t.TempDir()
	entry := writeTempFile(t, dir, "main.mr", `
use System;

int main() {
    var dt = DateTime.FromUnixMs(0);
    var dt2 = DateTime.FromUnixMs(1704067200000);
    Console.WriteLine($"epoch={dt.ToIsoString()} y2024={dt2.ToDateString()} abs={Math.Abs(-3)}");
    return 0;
}
`)
	repoStd, err := filepath.Abs(filepath.Join("..", "..", "std"))
	if err != nil {
		t.Fatalf("abs std: %v", err)
	}
	t.Setenv("MARSH_STD", repoStd)

	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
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
	m := vm.New(mod)
	m.Stdout = &out
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	want := "epoch=1970-01-01T00:00:00Z y2024=2024-01-01 abs=3\n"
	if code != 0 || out.String() != want {
		t.Fatalf("got code=%d stdout=%q, want code=0 stdout=%q", code, out.String(), want)
	}
}

func TestEnforcePrivateAcrossModules(t *testing.T) {
	dir := t.TempDir()
	writeTempFile(t, dir, "secret.mr", `
int hiddenHelper() {
    return 42;
}

class HiddenClass(pub int X) {}

enum HiddenEnum { One }

pub int PublicCaller() {
    return hiddenHelper();
}
`)
	entry := writeTempFile(t, dir, "main.mr", `
use secret;

int main() {
    var a = PublicCaller();
    var b = hiddenHelper();
    var c = new HiddenClass(1);
    var d = HiddenEnum.One;
    return a + b + c.X;
}
`)
	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	_, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) != 3 {
		t.Fatalf("expected 3 private-access errors, got %d: %v", len(checkErrs), checkErrs)
	}
}

func TestLoadStdCollections(t *testing.T) {
	dir := t.TempDir()
	entry := writeTempFile(t, dir, "main.mr", `
use System.Console;
use System.Collections;

int main() {
    var nums = Range(1, 6);
    var evens = Where(nums, x => x % 2 == 0);
    var labels = Select(evens, x => $"#{x}");
    var sum = Reduce(evens, 0, (acc, x) => acc + x);
    var rev = Reverse(evens);

    Console.WriteLine($"evens={evens.Len()} labels={labels[0]},{labels[1]} sum={sum} rev={rev[0]},{rev[1]}");
    Console.WriteLine($"any={Any(nums, x => x == 3)} all={All(evens, x => x > 0)}");
    return 0;
}
`)
	repoStd, err := filepath.Abs(filepath.Join("..", "..", "std"))
	if err != nil {
		t.Fatalf("abs std: %v", err)
	}
	t.Setenv("MARSH_STD", repoStd)

	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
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
	m := vm.New(mod)
	m.Stdout = &out
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	want := "evens=2 labels=#2,#4 sum=6 rev=4,2\nany=true all=true\n"
	if code != 0 || out.String() != want {
		t.Fatalf("got code=%d stdout=%q, want code=0 stdout=%q", code, out.String(), want)
	}
}

func TestModuleNamespacesAndAliases(t *testing.T) {
	t.Setenv("MARSH_STD", "../../std")
	dir := t.TempDir()
	writeTempFile(t, dir, "ui/point.mr", `
pub enum Kind { Screen }

pub class Point(pub int X, pub int Y) {}

pub int Sum(Point p) {
    return p.X + p.Y;
}
`)
	writeTempFile(t, dir, "math/point.mr", `
pub enum Kind { World }

pub class Point(pub int X, pub int Y) {}

pub int Sum(Point p) {
    return (p.X + p.Y) * 10;
}
`)
	entry := writeTempFile(t, dir, "main.mr", `
use System.Console;
use ui.point as ui;
use math.point as math;

int main() {
    ui.Point a = new ui.Point(2, 3);
    math.Point b = new math.Point(2, 3);
    Console.WriteLine($"ui={ui.Sum(a)}:{ui.Kind.Screen} math={math.Sum(b)}:{math.Kind.World}");
    return 0;
}
`)
	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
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
	m := vm.New(mod)
	m.Stdout = &out
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	want := "ui=5:Kind.Screen math=50:math_point__Kind.World\n"
	if code != 0 || out.String() != want {
		t.Fatalf("got code=%d stdout=%q, want code=0 stdout=%q", code, out.String(), want)
	}
}

func TestExtensionMethodsAndChaining(t *testing.T) {
	dir := t.TempDir()
	entry := writeTempFile(t, dir, "main.mr", `
use System.Console;
use System.Collections;

int Double(this int x) {
    return x * 2;
}

int main() {
    var chained = Range(1, 7)
        .Where(x => x % 2 == 0)
        .Select(x => x * 10)
        .Reverse();
    var sum = chained.Reduce(0, (acc, x) => acc + x);
    var d = 5;
    Console.WriteLine($"chained={chained} sum={sum} dbl={d.Double().Double()}");
    return 0;
}
`)
	repoStd, err := filepath.Abs(filepath.Join("..", "..", "std"))
	if err != nil {
		t.Fatalf("abs std: %v", err)
	}
	t.Setenv("MARSH_STD", repoStd)

	file, err := Load(entry)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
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
	m := vm.New(mod)
	m.Stdout = &out
	code, err := m.Run()
	if err != nil {
		t.Fatalf("runtime error: %v", err)
	}
	want := "chained=[60, 40, 20] sum=120 dbl=20\n"
	if code != 0 || out.String() != want {
		t.Fatalf("got code=%d stdout=%q, want code=0 stdout=%q", code, out.String(), want)
	}
}
