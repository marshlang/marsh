package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
	"github.com/marshlang/marsh/internal/token"
)

type symInfo struct {
	Name      string
	Detail    string
	Kind      int // Comp*
	SymKind   int // Sym*
	Location  Location
	OwnerType string // non-empty for class/interface members or enum variants
	IsStatic  bool
}

type docAnalysis struct {
	uri         string
	path        string
	src         string
	file        *ast.File
	allDecls    []ast.Decl
	diagnostics []Diagnostic
	symbols     []symInfo
	byName      map[string]symInfo
	members     map[string][]symInfo            // type name -> members / variants
	varTypes    map[string]string               // simple local/param/field name -> type name
	params      map[string]bool                 // parameter names for semantic highlighting
	localSyms   map[string]symInfo              // local vars/params for hover, go-to-def, completion
	signatures  map[string]SignatureInformation // callable name or "Type.Method" -> signature
	absFiles    map[string]string               // displayPath -> absolute path
}

func (a *docAnalysis) resolveReceiverType(recv string) string {
	if recv == "" {
		return ""
	}
	if _, ok := a.members[recv]; ok {
		return recv
	}
	if _, ok := builtinTypeMethods[recv]; ok {
		return recv
	}
	if tName, ok := a.varTypes[recv]; ok {
		return tName
	}
	return ""
}

func (a *docAnalysis) declURI(file string) string {
	if file == "" {
		return a.uri
	}
	if abs, ok := a.absFiles[file]; ok {
		return PathToURI(abs)
	}
	return PathToURI(file)
}

var stdModules = []string{
	"std.math",
	"std.string",
	"std.path",
	"std.collections",
	"std.json",
	"std.testing",
}

type builtinDoc struct {
	label  string
	detail string
	kind   int
}

var marshKeywords = []string{
	"pub", "priv", "prot", "class", "record", "interface", "enum",
	"static", "abstract", "virtual", "override", "new", "var",
	"if", "else", "while", "for", "foreach", "in", "match", "when",
	"return", "fail", "defer", "spawn", "or", "use", "as",
	"true", "false", "null", "this", "base", "is", "break", "continue",
}

var marshTypes = []string{
	"int", "float", "bool", "char", "string", "void", "any",
	"List", "Map", "Func", "Task", "Chan", "IoError", "ParseError",
}

var builtinFuncs = []builtinDoc{
	{"print", "void print(any value)", CompFunction},
	{"println", "void println(any value)", CompFunction},
	{"eprint", "void eprint(any value)", CompFunction},
	{"eprintln", "void eprintln(any value)", CompFunction},
	{"toString", "string toString(any value)", CompFunction},
	{"len", "int len(any value)", CompFunction},
	{"readLine", "string? readLine()", CompFunction},
	{"readFile", "string!IoError readFile(string path)", CompFunction},
	{"writeFile", "void!IoError writeFile(string path, string content)", CompFunction},
	{"appendFile", "void!IoError appendFile(string path, string content)", CompFunction},
	{"fileExists", "bool fileExists(string path)", CompFunction},
	{"removeFile", "void!IoError removeFile(string path)", CompFunction},
	{"listDir", "List<string>!IoError listDir(string path)", CompFunction},
	{"mkdir", "void!IoError mkdir(string path)", CompFunction},
	{"isDir", "bool isDir(string path)", CompFunction},
	{"pathJoin", "string pathJoin(string a, string b)", CompFunction},
	{"parseInt", "int!ParseError parseInt(string s)", CompFunction},
	{"parseFloat", "float!ParseError parseFloat(string s)", CompFunction},
	{"args", "List<string> args()", CompFunction},
	{"getEnv", "string? getEnv(string name)", CompFunction},
	{"exit", "void exit(int code)", CompFunction},
	{"nowMs", "int nowMs()", CompFunction},
	{"sleep", "void sleep(int ms)", CompFunction},
	{"randInt", "int randInt(int min, int max)", CompFunction},
}

var builtinTypeMethods = map[string][]CompletionItem{
	"List": {
		{Label: "Add", Kind: CompMethod, Detail: "void Add(T value)"},
		{Label: "Pop", Kind: CompMethod, Detail: "T Pop()"},
		{Label: "Len", Kind: CompMethod, Detail: "int Len()"},
		{Label: "Contains", Kind: CompMethod, Detail: "bool Contains(T value)"},
		{Label: "Clear", Kind: CompMethod, Detail: "void Clear()"},
	},
	"Map": {
		{Label: "Set", Kind: CompMethod, Detail: "void Set(K key, V value)"},
		{Label: "Get", Kind: CompMethod, Detail: "V? Get(K key)"},
		{Label: "ContainsKey", Kind: CompMethod, Detail: "bool ContainsKey(K key)"},
		{Label: "Remove", Kind: CompMethod, Detail: "bool Remove(K key)"},
		{Label: "Len", Kind: CompMethod, Detail: "int Len()"},
		{Label: "Keys", Kind: CompMethod, Detail: "List<K> Keys()"},
	},
	"string": {
		{Label: "Len", Kind: CompMethod, Detail: "int Len()"},
		{Label: "Contains", Kind: CompMethod, Detail: "bool Contains(string sub)"},
		{Label: "StartsWith", Kind: CompMethod, Detail: "bool StartsWith(string prefix)"},
		{Label: "EndsWith", Kind: CompMethod, Detail: "bool EndsWith(string suffix)"},
		{Label: "Trim", Kind: CompMethod, Detail: "string Trim()"},
		{Label: "ToUpper", Kind: CompMethod, Detail: "string ToUpper()"},
		{Label: "ToLower", Kind: CompMethod, Detail: "string ToLower()"},
		{Label: "Split", Kind: CompMethod, Detail: "List<string> Split(string sep)"},
	},
	"Task": {
		{Label: "Await", Kind: CompMethod, Detail: "T Await()"},
	},
	"Chan": {
		{Label: "Send", Kind: CompMethod, Detail: "void Send(T value)"},
		{Label: "Recv", Kind: CompMethod, Detail: "T? Recv()"},
		{Label: "Close", Kind: CompMethod, Detail: "void Close()"},
	},
	"IoError": {
		{Label: "NotFound", Kind: CompEnumMem, Detail: "IoError.NotFound"},
		{Label: "PermissionDenied", Kind: CompEnumMem, Detail: "IoError.PermissionDenied"},
		{Label: "Failed", Kind: CompEnumMem, Detail: "IoError.Failed"},
	},
	"ParseError": {
		{Label: "InvalidFormat", Kind: CompEnumMem, Detail: "ParseError.InvalidFormat"},
		{Label: "Overflow", Kind: CompEnumMem, Detail: "ParseError.Overflow"},
	},
}

func spanToRange(sp token.Span, length int) Range {
	line := sp.Line - 1
	if line < 0 {
		line = 0
	}
	col := sp.Col - 1
	if col < 0 {
		col = 0
	}
	if length < 1 {
		length = 1
	}
	return Range{
		Start: Position{Line: line, Character: col},
		End:   Position{Line: line, Character: col + length},
	}
}

func (s *Server) analyze(uri, src string) *docAnalysis {
	path := URIToPath(uri)
	res := &docAnalysis{
		uri:        uri,
		path:       path,
		src:        src,
		byName:     make(map[string]symInfo),
		members:    make(map[string][]symInfo),
		varTypes:   make(map[string]string),
		params:     make(map[string]bool),
		localSyms:  make(map[string]symInfo),
		signatures: make(map[string]SignatureInformation),
		absFiles:   make(map[string]string),
	}

	// Register built-in function and method signatures.
	for _, fn := range builtinFuncs {
		res.signatures[fn.label] = buildSigInfo(fn.detail)
	}
	for tName, methods := range builtinTypeMethods {
		for _, m := range methods {
			if m.Kind == CompMethod {
				res.signatures[tName+"."+m.Label] = buildSigInfo(m.Detail)
			}
		}
	}

	// Load entry file + transitive imports using in-memory buffer where open.
	merged, diags := s.loadWithOverlays(path, src, res.absFiles)
	res.diagnostics = append(res.diagnostics, diags...)
	if merged == nil {
		return res
	}
	res.file = merged
	res.allDecls = merged.Decls

	// Index declarations from all loaded modules (for completion, hover, go-to-def).
	for _, decl := range merged.Decls {
		res.indexDecl(decl)
	}

	// Run typechecker only if lexing/parsing had no errors.
	if len(res.diagnostics) == 0 {
		func() {
			defer func() { _ = recover() }()
			_, checkErrs := checker.New().CheckFile(merged)
			for _, e := range checkErrs {
				if e.Span.File == path || e.Span.File == "" {
					res.diagnostics = append(res.diagnostics, Diagnostic{
						Range:    spanToRange(e.Span, 1),
						Severity: 1,
						Source:   "marsh",
						Message:  e.Message,
					})
				}
			}
		}()
	}

	return res
}

func (s *Server) loadWithOverlays(entryPath, entrySrc string, absFiles map[string]string) (*ast.File, []Diagnostic) {
	absEntry, err := filepath.Abs(entryPath)
	if err != nil {
		absEntry = entryPath
	}
	absFiles[entryPath] = absEntry
	rootDir := filepath.Dir(absEntry)
	states := make(map[string]int) // 0=unvisited, 1=visiting, 2=visited
	var decls []ast.Decl
	aliases := make(map[string]map[string]string)
	unqualified := make(map[string][]string)
	var diags []Diagnostic

	var visit func(absPath, displayPath string)
	visit = func(absPath, displayPath string) {
		if states[absPath] != 0 {
			return
		}
		states[absPath] = 1
		absFiles[displayPath] = absPath

		var src string
		if absPath == absEntry {
			src = entrySrc
		} else if openSrc, ok := s.docs[PathToURI(absPath)]; ok {
			src = openSrc
		} else {
			data, err := os.ReadFile(absPath)
			if err != nil {
				return
			}
			src = string(data)
		}

		tokens, lexErrs := lexer.New(displayPath, src).Tokenize()
		if absPath == absEntry {
			for _, e := range lexErrs {
				diags = append(diags, Diagnostic{
					Range:    spanToRange(e.Span, 1),
					Severity: 1,
					Source:   "marsh",
					Message:  e.Message,
				})
			}
		}
		file, parseErrs := parser.New(displayPath, tokens).ParseFile()
		if absPath == absEntry {
			for _, e := range parseErrs {
				diags = append(diags, Diagnostic{
					Range:    spanToRange(e.Span, 1),
					Severity: 1,
					Source:   "marsh",
					Message:  e.Message,
				})
			}
		}

		curDir := filepath.Dir(absPath)
		for _, imp := range file.Imports {
			targetAbs, targetDisplay, ok := resolveModuleFile(rootDir, curDir, imp.Path)
			if !ok {
				if len(imp.Path) > 0 && imp.Path[0] == "std" {
					continue
				}
				if absPath == absEntry {
					diags = append(diags, Diagnostic{
						Range:    spanToRange(imp.Span, len(strings.Join(imp.Path, "."))),
						Severity: 1,
						Source:   "marsh",
						Message:  fmt.Sprintf("cannot find module '%s'", strings.Join(imp.Path, ".")),
					})
				}
				continue
			}
			if imp.Alias != "" {
				if aliases[displayPath] == nil {
					aliases[displayPath] = make(map[string]string)
				}
				aliases[displayPath][imp.Alias] = targetDisplay
			} else {
				unqualified[displayPath] = append(unqualified[displayPath], targetDisplay)
			}
			visit(targetAbs, targetDisplay)
		}

		states[absPath] = 2
		decls = append(decls, file.Decls...)
	}

	visit(absEntry, entryPath)
	return &ast.File{
		Path:        entryPath,
		Decls:       decls,
		Aliases:     aliases,
		Unqualified: unqualified,
	}, diags
}

func resolveModuleFile(rootDir, curDir string, parts []string) (string, string, bool) {
	if len(parts) == 0 {
		return "", "", false
	}
	segs := make([]string, len(parts))
	copy(segs, parts)
	segs[len(segs)-1] += ".mr"
	rel := filepath.Join(segs...)

	candidates := []string{
		filepath.Join(curDir, rel),
		filepath.Join(rootDir, rel),
	}
	if parts[0] == "std" {
		if stdEnv := os.Getenv("MARSH_STD"); stdEnv != "" {
			sub := make([]string, len(parts)-1)
			copy(sub, parts[1:])
			sub[len(sub)-1] += ".mr"
			candidates = append([]string{filepath.Join(stdEnv, filepath.Join(sub...))}, candidates...)
		}
		if exe, err := os.Executable(); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(exe), rel))
		}
		if cwd, err := os.Getwd(); err == nil {
			candidates = append(candidates, filepath.Join(cwd, rel))
		}
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			abs, _ := filepath.Abs(cand)
			return abs, rel, true
		}
	}
	return "", "", false
}

func formatTypeRef(ref *ast.TypeRef) string {
	if ref == nil {
		return ""
	}
	if len(ref.TupleArgs) > 0 {
		parts := make([]string, len(ref.TupleArgs))
		for i, t := range ref.TupleArgs {
			parts[i] = formatTypeRef(t)
		}
		s := "(" + strings.Join(parts, ", ") + ")"
		if ref.Nullable {
			s += "?"
		}
		if ref.ErrType != nil {
			s += "!" + formatTypeRef(ref.ErrType)
		}
		return s
	}
	s := ref.Name
	if ref.Module != "" {
		s = ref.Module + "." + s
	}
	if len(ref.TypeArgs) > 0 {
		parts := make([]string, len(ref.TypeArgs))
		for i, t := range ref.TypeArgs {
			parts[i] = formatTypeRef(t)
		}
		s += "<" + strings.Join(parts, ", ") + ">"
	}
	if ref.Nullable {
		s += "?"
	}
	if ref.ErrType != nil {
		s += "!" + formatTypeRef(ref.ErrType)
	}
	return s
}

func formatParams(params []ast.Param) string {
	parts := make([]string, len(params))
	for i, p := range params {
		prefix := ""
		if p.IsThis {
			prefix = "this "
		}
		parts[i] = fmt.Sprintf("%s%s %s", prefix, formatTypeRef(p.Type), p.Name)
	}
	return strings.Join(parts, ", ")
}

func buildSigInfo(label string) SignatureInformation {
	info := SignatureInformation{Label: label}
	open := strings.IndexByte(label, '(')
	close := strings.LastIndexByte(label, ')')
	if open < 0 || close <= open+1 {
		return info
	}
	raw := label[open+1 : close]
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			info.Parameters = append(info.Parameters, ParameterInformation{Label: p})
		}
	}
	return info
}

func (a *docAnalysis) indexDecl(decl ast.Decl) {
	sp := decl.GetSpan()
	uri := a.declURI(sp.File)
	switch d := decl.(type) {
	case *ast.EnumDecl:
		prefix := "enum "
		if d.IsError {
			prefix = "@error enum "
		}
		info := symInfo{
			Name:     d.Name,
			Detail:   prefix + d.Name,
			Kind:     CompEnum,
			SymKind:  SymEnum,
			Location: Location{URI: uri, Range: spanToRange(sp, len(d.Name))},
		}
		a.symbols = append(a.symbols, info)
		a.byName[d.Name] = info
		for _, v := range d.Variants {
			a.members[d.Name] = append(a.members[d.Name], symInfo{
				Name:      v,
				Detail:    d.Name + "." + v,
				Kind:      CompEnumMem,
				SymKind:   SymField,
				OwnerType: d.Name,
				Location:  info.Location,
			})
		}
	case *ast.InterfaceDecl:
		info := symInfo{
			Name:     d.Name,
			Detail:   "interface " + d.Name,
			Kind:     CompIface,
			SymKind:  SymInterface,
			Location: Location{URI: uri, Range: spanToRange(sp, len(d.Name))},
		}
		a.symbols = append(a.symbols, info)
		a.byName[d.Name] = info
		for _, m := range d.Methods {
			detail := fmt.Sprintf("%s %s(%s)", formatTypeRef(m.ReturnType), m.Name, formatParams(m.Params))
			mi := symInfo{
				Name:      m.Name,
				Detail:    detail,
				Kind:      CompMethod,
				SymKind:   SymMethod,
				OwnerType: d.Name,
				Location:  Location{URI: uri, Range: spanToRange(m.Span, len(m.Name))},
			}
			a.members[d.Name] = append(a.members[d.Name], mi)
			a.signatures[d.Name+"."+m.Name] = buildSigInfo(detail)
		}
	case *ast.ClassDecl:
		kind := CompClass
		symKind := SymClass
		label := "class "
		if d.IsRecord {
			kind = CompStruct
			label = "record "
		}
		info := symInfo{
			Name:     d.Name,
			Detail:   label + d.Name,
			Kind:     kind,
			SymKind:  symKind,
			Location: Location{URI: uri, Range: spanToRange(sp, len(d.Name))},
		}
		a.symbols = append(a.symbols, info)
		a.byName[d.Name] = info
		for _, p := range d.PrimaryParams {
			fi := symInfo{
				Name:      p.Name,
				Detail:    fmt.Sprintf("%s %s", formatTypeRef(p.Type), p.Name),
				Kind:      CompField,
				SymKind:   SymField,
				OwnerType: d.Name,
				Location:  Location{URI: uri, Range: spanToRange(p.Span, len(p.Name))},
			}
			a.members[d.Name] = append(a.members[d.Name], fi)
			a.varTypes[p.Name] = p.Type.Name
		}
		for _, f := range d.Fields {
			fi := symInfo{
				Name:      f.Name,
				Detail:    fmt.Sprintf("%s %s", formatTypeRef(f.Type), f.Name),
				Kind:      CompField,
				SymKind:   SymField,
				OwnerType: d.Name,
				IsStatic:  f.IsStatic,
				Location:  Location{URI: uri, Range: spanToRange(f.Span, len(f.Name))},
			}
			a.members[d.Name] = append(a.members[d.Name], fi)
			a.varTypes[f.Name] = f.Type.Name
		}
		for _, pr := range d.Properties {
			pi := symInfo{
				Name:      pr.Name,
				Detail:    fmt.Sprintf("%s %s", formatTypeRef(pr.Type), pr.Name),
				Kind:      CompProperty,
				SymKind:   SymProperty,
				OwnerType: d.Name,
				Location:  Location{URI: uri, Range: spanToRange(pr.Span, len(pr.Name))},
			}
			a.members[d.Name] = append(a.members[d.Name], pi)
		}
		for _, m := range d.Methods {
			detail := fmt.Sprintf("%s %s(%s)", formatTypeRef(m.ReturnType), m.Name, formatParams(m.Params))
			mi := symInfo{
				Name:      m.Name,
				Detail:    detail,
				Kind:      CompMethod,
				SymKind:   SymMethod,
				OwnerType: d.Name,
				IsStatic:  m.IsStatic,
				Location:  Location{URI: uri, Range: spanToRange(m.Span, len(m.Name))},
			}
			a.members[d.Name] = append(a.members[d.Name], mi)
			a.signatures[d.Name+"."+m.Name] = buildSigInfo(detail)
			for _, p := range m.Params {
				a.params[p.Name] = true
				tStr := formatTypeRef(p.Type)
				if p.Type != nil {
					a.varTypes[p.Name] = p.Type.Name
				}
				if sp.File == a.path || sp.File == "" {
					a.localSyms[p.Name] = symInfo{
						Name:     p.Name,
						Detail:   fmt.Sprintf("%s %s", tStr, p.Name),
						Kind:     CompVariable,
						Location: Location{URI: uri, Range: spanToRange(p.Span, len(p.Name))},
					}
				}
			}
			if sp.File == a.path || sp.File == "" {
				a.indexBlockVars(uri, m.Body)
			}
		}
	case *ast.FuncDecl:
		detail := fmt.Sprintf("%s %s(%s)", formatTypeRef(d.ReturnType), d.Name, formatParams(d.Params))
		info := symInfo{
			Name:     d.Name,
			Detail:   detail,
			Kind:     CompFunction,
			SymKind:  SymFunction,
			Location: Location{URI: uri, Range: spanToRange(sp, len(d.Name))},
		}
		a.symbols = append(a.symbols, info)
		a.byName[d.Name] = info
		a.signatures[d.Name] = buildSigInfo(detail)
		for _, p := range d.Params {
			a.params[p.Name] = true
			tStr := formatTypeRef(p.Type)
			if p.Type != nil {
				a.varTypes[p.Name] = p.Type.Name
			}
			if sp.File == a.path || sp.File == "" {
				a.localSyms[p.Name] = symInfo{
					Name:     p.Name,
					Detail:   fmt.Sprintf("%s %s", tStr, p.Name),
					Kind:     CompVariable,
					Location: Location{URI: uri, Range: spanToRange(p.Span, len(p.Name))},
				}
			}
		}
		if sp.File == a.path || sp.File == "" {
			a.indexBlockVars(uri, d.Body)
		}
	}
}

func (a *docAnalysis) indexBlockVars(uri string, b *ast.BlockStmt) {
	if b == nil {
		return
	}
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *ast.VarDeclStmt:
			tName := ""
			if s.Type != nil {
				tName = s.Type.Name
			} else if n, ok := s.Init.(*ast.NewExpr); ok && n.Type != nil {
				tName = n.Type.Name
			} else if _, ok := s.Init.(*ast.ListLit); ok {
				tName = "List"
			} else if _, ok := s.Init.(*ast.MapLit); ok {
				tName = "Map"
			} else if _, ok := s.Init.(*ast.StringLit); ok {
				tName = "string"
			} else if _, ok := s.Init.(*ast.InterpStringExpr); ok {
				tName = "string"
			} else if _, ok := s.Init.(*ast.IntLit); ok {
				tName = "int"
			} else if _, ok := s.Init.(*ast.FloatLit); ok {
				tName = "float"
			} else if _, ok := s.Init.(*ast.BoolLit); ok {
				tName = "bool"
			} else if _, ok := s.Init.(*ast.CharLit); ok {
				tName = "char"
			} else if _, ok := s.Init.(*ast.SpawnExpr); ok {
				tName = "Task"
			}
			if tName != "" {
				a.varTypes[s.Name] = tName
			}
			detail := "var " + s.Name
			if s.Type != nil {
				detail = formatTypeRef(s.Type) + " " + s.Name
			} else if tName != "" {
				detail = tName + " " + s.Name
			}
			a.localSyms[s.Name] = symInfo{
				Name:     s.Name,
				Detail:   detail,
				Kind:     CompVariable,
				Location: Location{URI: uri, Range: spanToRange(s.Span, len(s.Name))},
			}
		case *ast.BlockStmt:
			a.indexBlockVars(uri, s)
		case *ast.IfStmt:
			a.indexBlockVars(uri, s.Then)
			if blk, ok := s.Else.(*ast.BlockStmt); ok {
				a.indexBlockVars(uri, blk)
			}
		case *ast.WhileStmt:
			a.indexBlockVars(uri, s.Body)
		case *ast.ForStmt:
			a.indexBlockVars(uri, s.Body)
		case *ast.ForEachStmt:
			a.localSyms[s.Name] = symInfo{
				Name:     s.Name,
				Detail:   "var " + s.Name,
				Kind:     CompVariable,
				Location: Location{URI: uri, Range: spanToRange(s.Span, len(s.Name))},
			}
			a.indexBlockVars(uri, s.Body)
		}
	}
}
