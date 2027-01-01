package lsp

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"unicode"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/fmtmr"
)

// Server implements the Marsh Language Server Protocol (marshd) over stdio.
type Server struct {
	docs     map[string]string
	analyses map[string]*docAnalysis
	out      io.Writer
	shutdown bool
}

// NewServer creates a new LSP server writing responses to out.
func NewServer(out io.Writer) *Server {
	return &Server{
		docs:     make(map[string]string),
		analyses: make(map[string]*docAnalysis),
		out:      out,
	}
}

// Serve reads JSON-RPC messages from r until EOF or exit.
func (s *Server) Serve(r io.Reader) error {
	br := bufio.NewReader(r)
	for {
		body, err := ReadMessage(br)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		var req Request
		if err := json.Unmarshal(body, &req); err != nil {
			continue
		}
		if s.handle(&req) {
			return nil
		}
	}
}

func (s *Server) handle(req *Request) (exit bool) {
	defer func() {
		if r := recover(); r != nil {
			if len(req.ID) > 0 {
				s.reply(req.ID, nil)
			}
			exit = false
		}
	}()
	switch req.Method {
	case "initialize":
		s.reply(req.ID, map[string]any{
			"capabilities": map[string]any{
				"textDocumentSync": 1, // Full sync
				"completionProvider": map[string]any{
					"triggerCharacters": []string{".", ":"},
				},
				"hoverProvider":              true,
				"definitionProvider":         true,
				"referencesProvider":         true,
				"renameProvider":             true,
				"documentSymbolProvider":     true,
				"documentFormattingProvider": true,
				"signatureHelpProvider": map[string]any{
					"triggerCharacters": []string{"(", ","},
				},
				"semanticTokensProvider": map[string]any{
					"legend": map[string]any{
						"tokenTypes":     semanticTokenTypes,
						"tokenModifiers": semanticTokenModifiers,
					},
					"full": true,
				},
			},
			"serverInfo": map[string]any{
				"name":    "marshd",
				"version": "0.1.0-dev",
			},
		})
	case "initialized":
		// Notification; no response.
	case "shutdown":
		s.shutdown = true
		s.reply(req.ID, nil)
	case "exit":
		return true
	case "textDocument/didOpen":
		var p struct {
			TextDocument struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			s.docs[p.TextDocument.URI] = p.TextDocument.Text
			s.publishDiagnostics(p.TextDocument.URI, p.TextDocument.Text)
		}
	case "textDocument/didChange":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
			ContentChanges []struct {
				Text string `json:"text"`
			} `json:"contentChanges"`
		}
		if json.Unmarshal(req.Params, &p) == nil && len(p.ContentChanges) > 0 {
			text := p.ContentChanges[len(p.ContentChanges)-1].Text
			s.docs[p.TextDocument.URI] = text
			s.publishDiagnostics(p.TextDocument.URI, text)
		}
	case "textDocument/didSave":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			if text, ok := s.docs[p.TextDocument.URI]; ok {
				s.publishDiagnostics(p.TextDocument.URI, text)
			}
		}
	case "textDocument/didClose":
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		}
		if json.Unmarshal(req.Params, &p) == nil {
			delete(s.docs, p.TextDocument.URI)
			delete(s.analyses, p.TextDocument.URI)
			_ = WriteMessage(s.out, Notification{
				JSONRPC: "2.0",
				Method:  "textDocument/publishDiagnostics",
				Params: map[string]any{
					"uri":         p.TextDocument.URI,
					"diagnostics": []Diagnostic{},
				},
			})
		}
	case "textDocument/completion":
		s.reply(req.ID, s.handleCompletion(req.Params))
	case "textDocument/hover":
		s.reply(req.ID, s.handleHover(req.Params))
	case "textDocument/definition":
		s.reply(req.ID, s.handleDefinition(req.Params))
	case "textDocument/references":
		s.reply(req.ID, s.handleReferences(req.Params))
	case "textDocument/rename":
		s.reply(req.ID, s.handleRename(req.Params))
	case "textDocument/documentSymbol":
		s.reply(req.ID, s.handleDocumentSymbol(req.Params))
	case "textDocument/formatting":
		s.reply(req.ID, s.handleFormatting(req.Params))
	case "textDocument/signatureHelp":
		s.reply(req.ID, s.handleSignatureHelp(req.Params))
	case "textDocument/semanticTokens/full":
		s.reply(req.ID, s.handleSemanticTokensFull(req.Params))
	default:
		if len(req.ID) > 0 {
			s.reply(req.ID, nil)
		}
	}
	return false
}

func (s *Server) reply(id json.RawMessage, result any) {
	if len(id) == 0 {
		return
	}
	_ = WriteMessage(s.out, Response{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (s *Server) publishDiagnostics(uri, text string) {
	a := s.analyze(uri, text)
	s.analyses[uri] = a
	diags := a.diagnostics
	if diags == nil {
		diags = []Diagnostic{}
	}
	_ = WriteMessage(s.out, Notification{
		JSONRPC: "2.0",
		Method:  "textDocument/publishDiagnostics",
		Params: map[string]any{
			"uri":         uri,
			"diagnostics": diags,
		},
	})
}

func (s *Server) handleCompletion(params json.RawMessage) CompletionList {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
	}
	if json.Unmarshal(params, &p) != nil {
		return CompletionList{Items: []CompletionItem{}}
	}
	src := s.docs[p.TextDocument.URI]
	a := s.analyses[p.TextDocument.URI]
	if a == nil {
		a = s.analyze(p.TextDocument.URI, src)
		s.analyses[p.TextDocument.URI] = a
	}

	// `use ` module completion.
	line := lineAt(src, p.Position.Line)
	prefix := line
	if p.Position.Character < len(line) {
		prefix = line[:p.Position.Character]
	}
	if strings.HasPrefix(strings.TrimSpace(prefix), "use ") {
		items := make([]CompletionItem, 0, len(stdModules))
		for _, mod := range stdModules {
			items = append(items, CompletionItem{Label: mod, Kind: CompModule, Detail: "standard library module"})
		}
		return CompletionList{Items: items}
	}

	// Dot or safe-dot completion: `receiver.` or `receiver?.`
	if recv, ok := receiverBeforeDot(src, p.Position); ok {
		return CompletionList{Items: s.dotCompletions(a, recv)}
	}

	items := make([]CompletionItem, 0, len(marshKeywords)+len(marshTypes)+len(a.symbols)+len(a.localSyms)+len(marshSnippets))
	for _, sn := range marshSnippets {
		items = append(items, sn)
	}
	for _, kw := range marshKeywords {
		items = append(items, CompletionItem{Label: kw, Kind: CompKeyword})
	}
	for _, t := range marshTypes {
		items = append(items, CompletionItem{Label: t, Kind: CompClass})
	}
	for _, sym := range a.symbols {
		items = append(items, CompletionItem{Label: sym.Name, Kind: sym.Kind, Detail: sym.Detail})
	}
	for _, sym := range a.localSyms {
		items = append(items, CompletionItem{Label: sym.Name, Kind: sym.Kind, Detail: sym.Detail})
	}
	return CompletionList{Items: items}
}

var marshSnippets = []CompletionItem{
	{Label: "if", Kind: CompSnippet, Detail: "if statement", InsertText: "if (${1:cond}) {\n\t$0\n}", InsertTextFormat: InsertSnippet},
	{Label: "foreach", Kind: CompSnippet, Detail: "foreach loop", InsertText: "foreach (var ${1:item} in ${2:items}) {\n\t$0\n}", InsertTextFormat: InsertSnippet},
	{Label: "forrange", Kind: CompSnippet, Detail: "range loop", InsertText: "foreach (var ${1:i} in ${2:0}..${3:n}) {\n\t$0\n}", InsertTextFormat: InsertSnippet},
	{Label: "match", Kind: CompSnippet, Detail: "match expression", InsertText: "match (${1:expr}) {\n\t${2:pattern} => ${3:value},\n\t_ => $0,\n}", InsertTextFormat: InsertSnippet},
	{Label: "class", Kind: CompSnippet, Detail: "class declaration", InsertText: "class ${1:Name} {\n\t$0\n}", InsertTextFormat: InsertSnippet},
	{Label: "record", Kind: CompSnippet, Detail: "record declaration", InsertText: "record ${1:Name}(${2:int x});", InsertTextFormat: InsertSnippet},
	{Label: "defer", Kind: CompSnippet, Detail: "defer block", InsertText: "defer {\n\t$0\n}", InsertTextFormat: InsertSnippet},
}

func (s *Server) dotCompletions(a *docAnalysis, recv string) []CompletionItem {
	var items []CompletionItem
	if bt, ok := builtinTypeMethods[recv]; ok {
		items = append(items, bt...)
	}
	if mems, ok := a.members[recv]; ok {
		for _, m := range mems {
			items = append(items, CompletionItem{Label: m.Name, Kind: m.Kind, Detail: m.Detail})
		}
		return items
	}
	if tName, ok := a.varTypes[recv]; ok {
		if bt, ok := builtinTypeMethods[tName]; ok {
			items = append(items, bt...)
		}
		if mems, ok := a.members[tName]; ok {
			for _, m := range mems {
				if !m.IsStatic {
					items = append(items, CompletionItem{Label: m.Name, Kind: m.Kind, Detail: m.Detail})
				}
			}
		}
	}
	return items
}

func (s *Server) handleHover(params json.RawMessage) *Hover {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	src := s.docs[p.TextDocument.URI]
	word := wordAt(src, p.Position)
	if word == "" {
		return nil
	}
	a := s.analyses[p.TextDocument.URI]
	if a != nil {
		// Receiver-aware hover: `recv.member`
		if recv, ok := receiverForWordAt(src, p.Position); ok {
			if tName := a.resolveReceiverType(recv); tName != "" {
				if mems, ok := a.members[tName]; ok {
					for _, m := range mems {
						if m.Name == word {
							return &Hover{Contents: MarkupContent{Kind: "markdown", Value: "```marsh\n" + m.Detail + "\n```"}}
						}
					}
				}
				if bt, ok := builtinTypeMethods[tName]; ok {
					for _, m := range bt {
						if m.Label == word {
							return &Hover{Contents: MarkupContent{Kind: "markdown", Value: "```marsh\n" + m.Detail + "\n```"}}
						}
					}
				}
			}
		}
	}
	if a != nil {
		if sym, ok := a.localSyms[word]; ok {
			return &Hover{Contents: MarkupContent{Kind: "markdown", Value: "```marsh\n" + sym.Detail + "\n```"}}
		}
		if sym, ok := a.byName[word]; ok {
			return &Hover{Contents: MarkupContent{Kind: "markdown", Value: "```marsh\n" + sym.Detail + "\n```"}}
		}
	}
	return nil
}

func (s *Server) handleDefinition(params json.RawMessage) *Location {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	src := s.docs[p.TextDocument.URI]
	a := s.analyses[p.TextDocument.URI]
	if a == nil {
		return nil
	}
	// Go-to-definition on `use System.Console;` -> jump to target file.
	for _, imp := range a.imports {
		if imp.TargetURI != "" && imp.Span.Line-1 == p.Position.Line {
			return &Location{URI: imp.TargetURI, Range: Range{}}
		}
	}
	word := wordAt(src, p.Position)
	if word == "" {
		return nil
	}
	// Receiver-aware definition: `recv.member`
	if recv, ok := receiverForWordAt(src, p.Position); ok {
		if tName := a.resolveReceiverType(recv); tName != "" {
			if mems, ok := a.members[tName]; ok {
				for _, m := range mems {
					if m.Name == word {
						loc := m.Location
						return &loc
					}
				}
			}
		}
	}
	if sym, ok := a.localSyms[word]; ok {
		loc := sym.Location
		return &loc
	}
	if sym, ok := a.byName[word]; ok {
		loc := sym.Location
		return &loc
	}
	for _, mems := range a.members {
		for _, m := range mems {
			if m.Name == word {
				loc := m.Location
				return &loc
			}
		}
	}
	return nil
}

func (s *Server) handleReferences(params json.RawMessage) []Location {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
	}
	if json.Unmarshal(params, &p) != nil {
		return []Location{}
	}
	src := s.docs[p.TextDocument.URI]
	word := wordAt(src, p.Position)
	if word == "" {
		return []Location{}
	}
	var out []Location
	seen := make(map[string]bool)
	for uri, docSrc := range s.docs {
		seen[uri] = true
		for _, rng := range findIdentLocations(uri, URIToPath(uri), docSrc, word) {
			out = append(out, Location{URI: uri, Range: rng})
		}
	}
	if !seen[p.TextDocument.URI] {
		for _, rng := range findIdentLocations(p.TextDocument.URI, URIToPath(p.TextDocument.URI), src, word) {
			out = append(out, Location{URI: p.TextDocument.URI, Range: rng})
		}
	}
	return out
}

func (s *Server) handleRename(params json.RawMessage) *WorkspaceEdit {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
		NewName  string   `json:"newName"`
	}
	if json.Unmarshal(params, &p) != nil || !isValidIdent(p.NewName) {
		return nil
	}
	src := s.docs[p.TextDocument.URI]
	oldName := wordAt(src, p.Position)
	if oldName == "" {
		return nil
	}
	changes := make(map[string][]TextEdit)
	for uri, docSrc := range s.docs {
		ranges := findIdentLocations(uri, URIToPath(uri), docSrc, oldName)
		if len(ranges) == 0 {
			continue
		}
		edits := make([]TextEdit, 0, len(ranges))
		for _, rng := range ranges {
			edits = append(edits, TextEdit{Range: rng, NewText: p.NewName})
		}
		changes[uri] = edits
	}
	if len(changes) == 0 {
		return nil
	}
	return &WorkspaceEdit{Changes: changes}
}

func (s *Server) handleSignatureHelp(params json.RawMessage) *SignatureHelp {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	src := s.docs[p.TextDocument.URI]
	a := s.analyses[p.TextDocument.URI]
	if a == nil {
		a = s.analyze(p.TextDocument.URI, src)
		s.analyses[p.TextDocument.URI] = a
	}
	recv, name, activeParam, ok := callContextAt(src, p.Position)
	if !ok {
		return nil
	}
	var sig SignatureInformation
	var found bool
	if recv != "" {
		if tName := a.resolveReceiverType(recv); tName != "" {
			sig, found = a.signatures[tName+"."+name]
		}
	}
	if !found {
		sig, found = a.signatures[name]
	}
	if !found {
		return nil
	}
	if len(sig.Parameters) > 0 && activeParam >= len(sig.Parameters) {
		activeParam = len(sig.Parameters) - 1
	}
	return &SignatureHelp{
		Signatures:      []SignatureInformation{sig},
		ActiveSignature: 0,
		ActiveParameter: activeParam,
	}
}

func (s *Server) handleSemanticTokensFull(params json.RawMessage) SemanticTokens {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if json.Unmarshal(params, &p) != nil {
		return SemanticTokens{Data: []int{}}
	}
	src := s.docs[p.TextDocument.URI]
	a := s.analyses[p.TextDocument.URI]
	if a == nil {
		a = s.analyze(p.TextDocument.URI, src)
		s.analyses[p.TextDocument.URI] = a
	}
	return buildSemanticTokens(URIToPath(p.TextDocument.URI), src, a)
}

func (s *Server) handleDocumentSymbol(params json.RawMessage) []DocumentSymbol {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if json.Unmarshal(params, &p) != nil {
		return []DocumentSymbol{}
	}
	a := s.analyses[p.TextDocument.URI]
	if a == nil {
		return []DocumentSymbol{}
	}
	path := URIToPath(p.TextDocument.URI)
	var out []DocumentSymbol
	for _, decl := range a.allDecls {
		if decl.GetSpan().File != path {
			continue
		}
		sp := decl.GetSpan()
		switch d := decl.(type) {
		case *ast.ClassDecl:
			rng := spanToRange(sp, len(d.Name))
			sym := DocumentSymbol{Name: d.Name, Kind: SymClass, Range: rng, SelectionRange: rng}
			for _, f := range d.Fields {
				fr := spanToRange(f.Span, len(f.Name))
				sym.Children = append(sym.Children, DocumentSymbol{Name: f.Name, Kind: SymField, Range: fr, SelectionRange: fr})
			}
			for _, pr := range d.Properties {
				prr := spanToRange(pr.Span, len(pr.Name))
				sym.Children = append(sym.Children, DocumentSymbol{Name: pr.Name, Kind: SymProperty, Range: prr, SelectionRange: prr})
			}
			for _, m := range d.Methods {
				mr := spanToRange(m.Span, len(m.Name))
				sym.Children = append(sym.Children, DocumentSymbol{Name: m.Name, Kind: SymMethod, Range: mr, SelectionRange: mr})
			}
			out = append(out, sym)
		case *ast.InterfaceDecl:
			rng := spanToRange(sp, len(d.Name))
			sym := DocumentSymbol{Name: d.Name, Kind: SymInterface, Range: rng, SelectionRange: rng}
			for _, m := range d.Methods {
				mr := spanToRange(m.Span, len(m.Name))
				sym.Children = append(sym.Children, DocumentSymbol{Name: m.Name, Kind: SymMethod, Range: mr, SelectionRange: mr})
			}
			out = append(out, sym)
		case *ast.EnumDecl:
			rng := spanToRange(sp, len(d.Name))
			out = append(out, DocumentSymbol{Name: d.Name, Kind: SymEnum, Range: rng, SelectionRange: rng})
		case *ast.FuncDecl:
			rng := spanToRange(sp, len(d.Name))
			out = append(out, DocumentSymbol{Name: d.Name, Kind: SymFunction, Range: rng, SelectionRange: rng})
		}
	}
	return out
}

func (s *Server) handleFormatting(params json.RawMessage) []TextEdit {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if json.Unmarshal(params, &p) != nil {
		return []TextEdit{}
	}
	src, ok := s.docs[p.TextDocument.URI]
	if !ok {
		return []TextEdit{}
	}
	formatted := fmtmr.Format(src)
	if formatted == src {
		return []TextEdit{}
	}
	lines := strings.Split(src, "\n")
	endLine := len(lines) - 1
	if endLine < 0 {
		endLine = 0
	}
	endChar := len(lines[endLine])
	return []TextEdit{
		{
			Range: Range{
				Start: Position{Line: 0, Character: 0},
				End:   Position{Line: endLine, Character: endChar},
			},
			NewText: formatted,
		},
	}
}

func lineAt(src string, line int) string {
	lines := strings.Split(src, "\n")
	if line < 0 || line >= len(lines) {
		return ""
	}
	return lines[line]
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func wordAt(src string, pos Position) string {
	line := lineAt(src, pos.Line)
	if pos.Character < 0 || pos.Character > len(line) {
		return ""
	}
	start := pos.Character
	for start > 0 && isWordChar(rune(line[start-1])) {
		start--
	}
	end := pos.Character
	for end < len(line) && isWordChar(rune(line[end])) {
		end++
	}
	return line[start:end]
}

func receiverBeforeDot(src string, pos Position) (string, bool) {
	line := lineAt(src, pos.Line)
	col := pos.Character
	if col > len(line) {
		col = len(line)
	}
	if col == 0 || line[col-1] != '.' {
		return "", false
	}
	end := col - 1
	if end > 0 && line[end-1] == '?' {
		end--
	}
	start := end
	for start > 0 && isWordChar(rune(line[start-1])) {
		start--
	}
	if start == end {
		return "", false
	}
	return line[start:end], true
}

func receiverForWordAt(src string, pos Position) (string, bool) {
	line := lineAt(src, pos.Line)
	if pos.Character < 0 || pos.Character > len(line) {
		return "", false
	}
	start := pos.Character
	for start > 0 && isWordChar(rune(line[start-1])) {
		start--
	}
	if start == 0 || line[start-1] != '.' {
		return "", false
	}
	end := start - 1
	if end > 0 && line[end-1] == '?' {
		end--
	}
	rStart := end
	for rStart > 0 && isWordChar(rune(line[rStart-1])) {
		rStart--
	}
	if rStart == end {
		return "", false
	}
	return line[rStart:end], true
}

// callContextAt walks backward on the current line to find the enclosing
// call expression `callee(` or `recv.callee(` and the 0-based active parameter index.
func callContextAt(src string, pos Position) (recv, name string, activeParam int, ok bool) {
	line := lineAt(src, pos.Line)
	col := pos.Character
	if col > len(line) {
		col = len(line)
	}
	depth := 0
	commas := 0
	openIdx := -1
	for i := col - 1; i >= 0; i-- {
		switch line[i] {
		case ')':
			depth++
		case '(':
			if depth == 0 {
				openIdx = i
			} else {
				depth--
			}
		case ',':
			if depth == 0 {
				commas++
			}
		}
		if openIdx >= 0 {
			break
		}
	}
	if openIdx <= 0 {
		return "", "", 0, false
	}
	end := openIdx
	for end > 0 && line[end-1] == ' ' {
		end--
	}
	start := end
	for start > 0 && isWordChar(rune(line[start-1])) {
		start--
	}
	if start == end {
		return "", "", 0, false
	}
	name = line[start:end]
	if start > 0 && line[start-1] == '.' {
		rEnd := start - 1
		if rEnd > 0 && line[rEnd-1] == '?' {
			rEnd--
		}
		rStart := rEnd
		for rStart > 0 && isWordChar(rune(line[rStart-1])) {
			rStart--
		}
		if rStart < rEnd {
			recv = line[rStart:rEnd]
		}
	}
	return recv, name, commas, true
}
