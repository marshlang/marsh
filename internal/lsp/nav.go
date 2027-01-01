package lsp

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/token"
)

type importInfo struct {
	Span        token.Span
	Path        string
	Alias       string
	TargetURI   string   // first resolved file URI (for go-to-definition)
	TargetFiles []string // display paths of resolved target files
}

func findIdentLocations(uri, path, src, name string) []Range {
	if name == "" {
		return nil
	}
	tokens, _ := lexer.New(path, src).Tokenize()
	var ranges []Range
	for _, tok := range tokens {
		if tok.Type == token.IDENT && tok.Literal == name {
			ranges = append(ranges, spanToRange(tok.Span, len(name)))
		}
	}
	return ranges
}

func isValidIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 && !unicode.IsLetter(r) && r != '_' {
			return false
		}
		if i > 0 && !isWordChar(r) {
			return false
		}
	}
	return token.LookupIdent(s) == token.IDENT
}

func collectLocalVarDecls(b *ast.BlockStmt, out *[]*ast.VarDeclStmt) {
	if b == nil {
		return
	}
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *ast.VarDeclStmt:
			*out = append(*out, s)
		case *ast.BlockStmt:
			collectLocalVarDecls(s, out)
		case *ast.IfStmt:
			collectLocalVarDecls(s.Then, out)
			if blk, ok := s.Else.(*ast.BlockStmt); ok {
				collectLocalVarDecls(blk, out)
			}
		case *ast.WhileStmt:
			collectLocalVarDecls(s.Body, out)
		case *ast.ForStmt:
			collectLocalVarDecls(s.Body, out)
		case *ast.ForEachStmt:
			collectLocalVarDecls(s.Body, out)
		}
	}
}

func collectUnusedWarnings(entryFile *ast.File, allDecls []ast.Decl, imports []importInfo, path, src string) []Diagnostic {
	if entryFile == nil {
		return nil
	}
	tokens, _ := lexer.New(path, src).Tokenize()
	counts := make(map[string]int)
	nonImportIdents := make(map[string]bool)

	inUse := false
	for _, tok := range tokens {
		if tok.Type == token.USE {
			inUse = true
			continue
		}
		if tok.Type == token.SEMICOLON {
			inUse = false
			continue
		}
		if tok.Type == token.IDENT {
			counts[tok.Literal]++
			if !inUse {
				nonImportIdents[tok.Literal] = true
			}
		}
	}

	var diags []Diagnostic

	// 1. Unused local variables in entry file.
	var varDecls []*ast.VarDeclStmt
	for _, decl := range entryFile.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			collectLocalVarDecls(d.Body, &varDecls)
		case *ast.ClassDecl:
			for _, m := range d.Methods {
				collectLocalVarDecls(m.Body, &varDecls)
			}
		}
	}
	for _, v := range varDecls {
		if v.Name == "_" || strings.HasPrefix(v.Name, "_") {
			continue
		}
		if counts[v.Name] <= 1 {
			diags = append(diags, Diagnostic{
				Range:    spanToRange(v.Span, len(v.Name)),
				Severity: 2, // Warning
				Source:   "marsh",
				Message:  fmt.Sprintf("unused variable '%s'", v.Name),
			})
		}
	}

	// 2. Unused imports in entry file.
	fileSymbols := make(map[string][]string)
	for _, decl := range allDecls {
		f := decl.GetSpan().File
		switch d := decl.(type) {
		case *ast.ClassDecl:
			fileSymbols[f] = append(fileSymbols[f], d.Name)
		case *ast.InterfaceDecl:
			fileSymbols[f] = append(fileSymbols[f], d.Name)
		case *ast.EnumDecl:
			fileSymbols[f] = append(fileSymbols[f], d.Name)
		case *ast.FuncDecl:
			fileSymbols[f] = append(fileSymbols[f], d.Name)
			// Extension methods can be called via receiver.Method(...).
			if len(d.Params) > 0 && d.Params[0].IsThis {
				fileSymbols[f] = append(fileSymbols[f], d.Name)
			}
		}
	}
	for _, imp := range imports {
		if len(imp.TargetFiles) == 0 {
			continue
		}
		used := false
		if imp.Alias != "" && nonImportIdents[imp.Alias] {
			used = true
		}
		if !used {
			for _, tf := range imp.TargetFiles {
				for _, sym := range fileSymbols[tf] {
					if nonImportIdents[sym] {
						used = true
						break
					}
				}
				if used {
					break
				}
			}
		}
		if !used {
			diags = append(diags, Diagnostic{
				Range:    spanToRange(imp.Span, len(imp.Path)),
				Severity: 2, // Warning
				Source:   "marsh",
				Message:  fmt.Sprintf("unused import '%s'", imp.Path),
			})
		}
	}

	return diags
}
