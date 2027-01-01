package project

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const ManifestFile = "marsh.toml"

// Config represents a minimal Marsh project manifest (marsh.toml).
type Config struct {
	Name    string
	Version string
	Entry   string
	Out     string
}

// Load reads and parses marsh.toml from dir.
func Load(dir string) (*Config, error) {
	path := filepath.Join(dir, ManifestFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("error: cannot read '%s': %w", ManifestFile, err)
	}
	return Parse(string(data))
}

// Parse parses a minimal TOML manifest supporting the [project] section.
func Parse(src string) (*Config, error) {
	cfg := &Config{
		Version: "0.1.0",
		Entry:   "src/main.mr",
	}
	section := ""
	for lineNo, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if section != "" && section != "project" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq == -1 {
			return nil, fmt.Errorf("%s:%d: expected 'key = value'", ManifestFile, lineNo+1)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		switch key {
		case "name":
			cfg.Name = val
		case "version":
			cfg.Version = val
		case "entry":
			cfg.Entry = val
		case "out":
			cfg.Out = val
		}
	}
	if cfg.Name == "" {
		cfg.Name = "app"
	}
	if cfg.Out == "" {
		cfg.Out = filepath.ToSlash(filepath.Join("build", cfg.Name+".mrb"))
	}
	return cfg, nil
}

// Scaffold creates a new Marsh project directory with marsh.toml and src/main.mr.
func Scaffold(name string) error {
	if _, err := os.Stat(name); err == nil {
		return fmt.Errorf("error: directory '%s' already exists", name)
	}
	srcDir := filepath.Join(name, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		return fmt.Errorf("error: cannot create '%s': %w", srcDir, err)
	}

	projName := filepath.Base(name)
	manifest := fmt.Sprintf(`[project]
name = %q
version = "0.1.0"
entry = "src/main.mr"
out = "build/%s.mrb"
`, projName, projName)

	mainSrc := fmt.Sprintf(`use System.Console;

int main() {
    Console.WriteLine("Hello from %s!");
    return 0;
}
`, projName)

	if err := os.WriteFile(filepath.Join(name, ManifestFile), []byte(manifest), 0o644); err != nil {
		return fmt.Errorf("error: cannot write %s: %w", ManifestFile, err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.mr"), []byte(mainSrc), 0o644); err != nil {
		return fmt.Errorf("error: cannot write src/main.mr: %w", err)
	}
	return nil
}
