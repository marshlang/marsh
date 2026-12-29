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

func (s *Server) handle(req *Request) bool {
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
				"documentSymbolProvider":     true,
				"documentFormattingProvider": true,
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
	case "textDocument/documentSymbol":
		s.reply(req.ID, s.handleDocumentSymbol(req.Params))
	case "textDocument/formatting":
		s.reply(req.ID, s.handleFormatting(req.Params))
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

	// Dot completion: `receiver.`
	if recv, ok := receiverBeforeDot(src, p.Position); ok {
		return CompletionList{Items: s.dotCompletions(a, recv)}
	}

	items := make([]CompletionItem, 0, len(marshKeywords)+len(marshTypes)+len(builtinFuncs)+len(a.symbols))
	for _, kw := range marshKeywords {
		items = append(items, CompletionItem{Label: kw, Kind: CompKeyword})
	}
	for _, t := range marshTypes {
		items = append(items, CompletionItem{Label: t, Kind: CompClass})
	}
	for _, fn := range builtinFuncs {
		items = append(items, CompletionItem{Label: fn.label, Kind: fn.kind, Detail: fn.detail})
	}
	for _, sym := range a.symbols {
		items = append(items, CompletionItem{Label: sym.Name, Kind: sym.Kind, Detail: sym.Detail})
	}
	return CompletionList{Items: items}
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
	for _, fn := range builtinFuncs {
		if fn.label == word {
			return &Hover{Contents: MarkupContent{Kind: "markdown", Value: "```marsh\n" + fn.detail + "\n```"}}
		}
	}
	if a := s.analyses[p.TextDocument.URI]; a != nil {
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
	word := wordAt(src, p.Position)
	if word == "" {
		return nil
	}
	if a := s.analyses[p.TextDocument.URI]; a != nil {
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
	}
	return nil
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
	start := end
	for start > 0 && isWordChar(rune(line[start-1])) {
		start--
	}
	if start == end {
		return "", false
	}
	return line[start:end], true
}
