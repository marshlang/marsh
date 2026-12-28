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
	dir := t.TempDir()
	writeTempFile(t, dir, "math/vec.mr", `
pub class Vec2(pub int X, pub int Y) {
    pub int Sum() {
        return X + Y;
    }
}
`)
	entry := writeTempFile(t, dir, "main.mr", `
import std.io;
import math.vec;

int main() {
    var v = new Vec2(3, 4);
    println($"sum={v.Sum()}");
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
import b;
pub int A() { return 1; }
`)
	writeTempFile(t, dir, "b.mr", `
import a;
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
import does.not.exist;
int main() { return 0; }
`)
	_, err := Load(entry)
	if err == nil || !strings.Contains(err.Error(), "cannot find module") {
		t.Fatalf("expected missing module error, got: %v", err)
	}
}
