package loader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/diag"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
)

// isBuiltinModule reports whether the import path refers to a built-in virtual module.
func isBuiltinModule(path []string) bool {
	if len(path) == 0 {
		return false
	}
	return path[0] == "std"
}

type state int

const (
	stateUnvisited state = iota
	stateVisiting
	stateVisited
)

// Loader resolves multi-file Marsh imports in topological order with cycle detection.
type Loader struct {
	rootDir     string
	states      map[string]state
	stack       []string
	decls       []ast.Decl
	aliases     map[string]map[string]string
	unqualified map[string][]string
}

// Load parses entryPath and all transitively imported .mr files, returning a merged AST.
func Load(entryPath string) (*ast.File, error) {
	absEntry, err := filepath.Abs(entryPath)
	if err != nil {
		return nil, fmt.Errorf("error: cannot resolve '%s': %w", entryPath, err)
	}
	l := &Loader{
		rootDir:     filepath.Dir(absEntry),
		states:      make(map[string]state),
		aliases:     make(map[string]map[string]string),
		unqualified: make(map[string][]string),
	}
	if err := l.visit(absEntry, entryPath); err != nil {
		return nil, err
	}
	return &ast.File{
		Path:        entryPath,
		Decls:       l.decls,
		Aliases:     l.aliases,
		Unqualified: l.unqualified,
	}, nil
}

func (l *Loader) visit(absPath, displayPath string) error {
	switch l.states[absPath] {
	case stateVisited:
		return nil
	case stateVisiting:
		cycle := l.formatCycle(absPath)
		return fmt.Errorf("import error: cyclic import detected: %s", cycle)
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Errorf("error: cannot read '%s': %w", displayPath, err)
	}

	tokens, lexErrs := lexer.New(displayPath, string(data)).Tokenize()
	if len(lexErrs) > 0 {
		lines := make([]string, len(lexErrs))
		for i, e := range lexErrs {
			lines[i] = diag.FormatWithSource(e.Span, string(data), "lex error", e.Message)
		}
		return fmt.Errorf("%s", strings.Join(lines, "\n"))
	}

	file, parseErrs := parser.New(displayPath, tokens).ParseFile()
	if len(parseErrs) > 0 {
		lines := make([]string, len(parseErrs))
		for i, e := range parseErrs {
			lines[i] = diag.FormatWithSource(e.Span, string(data), "parse error", e.Message)
		}
		return fmt.Errorf("%s", strings.Join(lines, "\n"))
	}

	l.states[absPath] = stateVisiting
	l.stack = append(l.stack, absPath)

	curDir := filepath.Dir(absPath)
	for _, imp := range file.Imports {
		targetAbs, targetDisplay, err := l.resolveImport(curDir, imp)
		if err != nil {
			if isBuiltinModule(imp.Path) {
				continue
			}
			return err
		}
		if imp.Alias != "" {
			if l.aliases[displayPath] == nil {
				l.aliases[displayPath] = make(map[string]string)
			}
			l.aliases[displayPath][imp.Alias] = targetDisplay
		} else {
			l.unqualified[displayPath] = append(l.unqualified[displayPath], targetDisplay)
		}
		if err := l.visit(targetAbs, targetDisplay); err != nil {
			return err
		}
	}

	l.stack = l.stack[:len(l.stack)-1]
	l.states[absPath] = stateVisited
	l.decls = append(l.decls, file.Decls...)
	return nil
}

func joinModulePath(parts []string) string {
	segs := make([]string, len(parts))
	copy(segs, parts)
	segs[len(segs)-1] += ".mr"
	return filepath.Join(segs...)
}

func (l *Loader) resolveImport(curDir string, imp *ast.ImportDecl) (string, string, error) {
	rel := joinModulePath(imp.Path)

	candidates := []string{
		filepath.Join(curDir, rel),
		filepath.Join(l.rootDir, rel),
	}
	if len(imp.Path) > 0 && imp.Path[0] == "std" {
		if stdEnv := os.Getenv("MARSH_STD"); stdEnv != "" {
			sub := joinModulePath(imp.Path[1:])
			candidates = append([]string{filepath.Join(stdEnv, sub)}, candidates...)
		}
		if cwd, err := os.Getwd(); err == nil {
			candidates = append(candidates, filepath.Join(cwd, rel))
		}
		if exe, err := os.Executable(); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(exe), rel))
		}
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			abs, _ := filepath.Abs(cand)
			return abs, rel, nil
		}
	}
	return "", "", fmt.Errorf("%s: import error: cannot find module '%s' (looked for '%s')",
		imp.Span, strings.Join(imp.Path, "."), rel)
}

func (l *Loader) formatCycle(target string) string {
	var parts []string
	started := false
	for _, p := range l.stack {
		if p == target {
			started = true
		}
		if started {
			parts = append(parts, filepath.Base(p))
		}
	}
	parts = append(parts, filepath.Base(target))
	return strings.Join(parts, " -> ")
}
