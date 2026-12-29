package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScaffoldAndLoad(t *testing.T) {
	base := t.TempDir()
	projDir := filepath.Join(base, "demo")
	if err := Scaffold(projDir); err != nil {
		t.Fatalf("Scaffold failed: %v", err)
	}
	cfg, err := Load(projDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Name != "demo" || cfg.Version != "0.1.0" || cfg.Entry != "src/main.mr" || cfg.Out != "build/demo.mrb" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(projDir, "src", "main.mr")); err != nil {
		t.Fatalf("expected src/main.mr to exist: %v", err)
	}
	// Second scaffold on same dir must fail.
	if err := Scaffold(projDir); err == nil {
		t.Fatal("expected error when scaffolding into existing directory")
	}
}
