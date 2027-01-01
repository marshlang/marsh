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
		targets, err := l.resolveImportTargets(curDir, imp)
		if err != nil {
			return err
		}
		for _, t := range targets {
			if imp.Alias != "" {
				if l.aliases[displayPath] == nil {
					l.aliases[displayPath] = make(map[string]string)
				}
				l.aliases[displayPath][imp.Alias] = t.display
			} else {
				l.unqualified[displayPath] = append(l.unqualified[displayPath], t.display)
			}
			if err := l.visit(t.abs, t.display); err != nil {
				return err
			}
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

type importTarget struct {
	abs     string
	display string
}

func (l *Loader) resolveImportTargets(curDir string, imp *ast.ImportDecl) ([]importTarget, error) {
	rel := joinModulePath(imp.Path)
	dirRel := filepath.Join(imp.Path...)

	roots := []string{curDir, l.rootDir}
	if len(imp.Path) > 0 && imp.Path[0] == "System" {
		if stdEnv := os.Getenv("MARSH_STD"); stdEnv != "" {
			roots = append([]string{stdEnv}, roots...)
		}
		if cwd, err := os.Getwd(); err == nil {
			roots = append(roots, filepath.Join(cwd, "std"))
		}
		if exe, err := os.Executable(); err == nil {
			roots = append(roots, filepath.Join(filepath.Dir(exe), "std"))
		}
	}

	// 1. Exact file match: `Foo/Bar.mr`
	for _, root := range roots {
		cand := filepath.Join(root, rel)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			abs, _ := filepath.Abs(cand)
			return []importTarget{{abs: abs, display: rel}}, nil
		}
	}

	// 2. Directory package match: `Foo/*.mr` (e.g. `use System;`)
	for _, root := range roots {
		dirCand := filepath.Join(root, dirRel)
		info, err := os.Stat(dirCand)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(dirCand)
		if err != nil {
			continue
		}
		var out []importTarget
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".mr") {
				continue
			}
			abs, _ := filepath.Abs(filepath.Join(dirCand, e.Name()))
			out = append(out, importTarget{abs: abs, display: filepath.Join(dirRel, e.Name())})
		}
		if len(out) > 0 {
			return out, nil
		}
	}

	return nil, fmt.Errorf("%s: import error: cannot find module '%s' (looked for '%s')",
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
