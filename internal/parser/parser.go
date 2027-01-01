package parser

import (
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/token"
)

// Error describes a syntax error with its source location.
type Error struct {
	Span    token.Span
	Message string
}

func (e Error) Error() string {
	return fmt.Sprintf("%s: parse error: %s", e.Span, e.Message)
}

// Parser performs recursive-descent parsing of Marsh token streams.
type Parser struct {
	file   string
	tokens []token.Token
	pos    int
	errors []Error
}

// New creates a new Parser for the given tokens.
func New(file string, tokens []token.Token) *Parser {
	return &Parser{
		file:   file,
		tokens: tokens,
	}
}

// ParseFile parses a complete Marsh source file.
func (p *Parser) ParseFile() (*ast.File, []Error) {
	file := &ast.File{Path: p.file}
	for p.peek().Type == token.USE {
		if imp := p.parseImport(); imp != nil {
			file.Imports = append(file.Imports, imp)
		}
	}
	for !p.atEnd() {
		decl := p.parseDecl()
		if decl != nil {
			file.Decls = append(file.Decls, decl)
		} else {
			p.synchronize()
		}
	}
	return file, p.errors
}

func (p *Parser) peek() token.Token {
	if p.pos >= len(p.tokens) {
		return token.Token{Type: token.EOF}
	}
	return p.tokens[p.pos]
}

func (p *Parser) peekAt(offset int) token.Token {
	idx := p.pos + offset
	if idx >= len(p.tokens) {
		return token.Token{Type: token.EOF}
	}
	return p.tokens[idx]
}

func (p *Parser) atEnd() bool {
	return p.peek().Type == token.EOF
}

func (p *Parser) advance() token.Token {
	tok := p.peek()
	if !p.atEnd() {
		p.pos++
	}
	return tok
}

func (p *Parser) match(types ...token.Type) bool {
	cur := p.peek().Type
	for _, t := range types {
		if cur == t {
			p.advance()
			return true
		}
	}
	return false
}

func (p *Parser) expect(t token.Type, msg string) (token.Token, bool) {
	tok := p.peek()
	if tok.Type == t {
		p.advance()
		return tok, true
	}
	p.addError(tok.Span, "%s (got %s)", msg, tok.Type)
	return tok, false
}

func (p *Parser) addError(span token.Span, format string, args ...any) {
	p.errors = append(p.errors, Error{
		Span:    span,
		Message: fmt.Sprintf(format, args...),
	})
}

func (p *Parser) synchronize() {
	for !p.atEnd() {
		switch p.peek().Type {
		case token.SEMICOLON:
			p.advance()
			return
		case token.CLASS, token.INTERFACE, token.ENUM, token.PUB, token.PRIV, token.PROT, token.AT:
			return
		}
		p.advance()
	}
}

func (p *Parser) parseImport() *ast.ImportDecl {
	start := p.advance().Span // use
	nameTok, ok := p.expect(token.IDENT, "expected module name after 'use'")
	if !ok {
		return nil
	}
	path := []string{nameTok.Literal}
	for p.match(token.DOT) {
		part, ok := p.expect(token.IDENT, "expected identifier after '.' in use path")
		if !ok {
			return nil
		}
		path = append(path, part.Literal)
	}
	alias := ""
	if p.match(token.AS) {
		aliasTok, ok := p.expect(token.IDENT, "expected alias name after 'as'")
		if !ok {
			return nil
		}
		alias = aliasTok.Literal
	}
	p.expect(token.SEMICOLON, "expected ';' after use declaration")
	return &ast.ImportDecl{Span: start, Path: path, Alias: alias}
}

func (p *Parser) parseVisibility() (ast.Visibility, bool) {
	switch p.peek().Type {
	case token.PUB:
		p.advance()
		return ast.VisPublic, true
	case token.PROT:
		p.advance()
		return ast.VisProtected, true
	case token.PRIV:
		p.advance()
		return ast.VisPrivate, true
	default:
		return ast.VisPrivate, false
	}
}

func (p *Parser) parseDecl() ast.Decl {
	startSpan := p.peek().Span
	isError := false
	isTest := false
	testName := ""
	isSkip := false
	skipReason := ""
	for p.match(token.AT) {
		attr, ok := p.expect(token.IDENT, "expected attribute name after '@'")
		if !ok {
			return nil
		}
		switch attr.Literal {
		case "error":
			isError = true
		case "test":
			isTest = true
			if p.match(token.LPAREN) {
				if s, ok := p.expect(token.STRING, "expected string literal inside @test(...)"); ok {
					testName = s.Literal
				}
				p.expect(token.RPAREN, "expected ')' after @test argument")
			}
		case "skip":
			isSkip = true
			if p.match(token.LPAREN) {
				if s, ok := p.expect(token.STRING, "expected string literal inside @skip(...)"); ok {
					skipReason = s.Literal
				}
				p.expect(token.RPAREN, "expected ')' after @skip argument")
			}
		default:
			p.addError(attr.Span, "unknown attribute '@%s'", attr.Literal)
			return nil
		}
	}

	vis, _ := p.parseVisibility()

	if isError {
		if p.peek().Type != token.ENUM {
			p.addError(p.peek().Span, "'@error' can only be applied to an enum declaration")
			return nil
		}
		return p.parseEnumDecl(startSpan, vis, true)
	}

	if isTest || isSkip {
		fn := p.parseFuncDecl(startSpan, vis)
		if fn != nil {
			fn.IsTest = isTest
			fn.TestName = testName
			fn.IsSkip = isSkip
			fn.SkipReason = skipReason
		}
		return fn
	}

	switch p.peek().Type {
	case token.ENUM:
		return p.parseEnumDecl(startSpan, vis, false)
	case token.INTERFACE:
		return p.parseInterfaceDecl(startSpan, vis)
	case token.ABSTRACT:
		p.advance()
		return p.parseClassDecl(startSpan, vis, true)
	case token.CLASS:
		return p.parseClassDecl(startSpan, vis, false)
	case token.RECORD:
		return p.parseRecordDecl(startSpan, vis)
	case token.USE:
		p.addError(p.peek().Span, "'use' imports must appear at the top of the file")
		p.synchronize()
		return nil
	default:
		return p.parseFuncDecl(startSpan, vis)
	}
}

func (p *Parser) parseEnumDecl(start token.Span, vis ast.Visibility, isError bool) *ast.EnumDecl {
	p.advance() // enum
	nameTok, ok := p.expect(token.IDENT, "expected enum name")
	if !ok {
		return nil
	}
	if _, ok := p.expect(token.LBRACE, "expected '{' after enum name"); !ok {
		return nil
	}
	var variants []string
	for !p.atEnd() && p.peek().Type != token.RBRACE {
		vTok, ok := p.expect(token.IDENT, "expected enum variant name")
		if !ok {
			break
		}
		variants = append(variants, vTok.Literal)
		if !p.match(token.COMMA) {
			break
		}
	}
	p.expect(token.RBRACE, "expected '}' to close enum declaration")
	return &ast.EnumDecl{
		Span:       start,
		IsError:    isError,
		Visibility: vis,
		Name:       nameTok.Literal,
		Variants:   variants,
	}
}

func (p *Parser) parseTypeParams() []string {
	if !p.match(token.LT) {
		return nil
	}
	var params []string
	for {
		tok, ok := p.expect(token.IDENT, "expected type parameter name")
		if !ok {
			break
		}
		params = append(params, tok.Literal)
		if !p.match(token.COMMA) {
			break
		}
	}
	p.expect(token.GT, "expected '>' after type parameters")
	return params
}

func (p *Parser) parseInterfaceDecl(start token.Span, vis ast.Visibility) *ast.InterfaceDecl {
	p.advance() // interface
	nameTok, ok := p.expect(token.IDENT, "expected interface name")
	if !ok {
		return nil
	}
	typeParams := p.parseTypeParams()
	var bases []*ast.TypeRef
	if p.match(token.COLON) {
		for {
			b := p.parseTypeRef()
			if b == nil {
				break
			}
			bases = append(bases, b)
			if !p.match(token.COMMA) {
				break
			}
		}
	}
	if _, ok := p.expect(token.LBRACE, "expected '{' to open interface body"); !ok {
		return nil
	}
	var methods []*ast.InterfaceMethod
	for !p.atEnd() && p.peek().Type != token.RBRACE {
		mSpan := p.peek().Span
		retType := p.parseTypeRef()
		if retType == nil {
			break
		}
		mName, ok := p.expect(token.IDENT, "expected method name in interface")
		if !ok {
			break
		}
		params := p.parseParamList(false)
		p.expect(token.SEMICOLON, "expected ';' after interface method signature")
		methods = append(methods, &ast.InterfaceMethod{
			Span:       mSpan,
			ReturnType: retType,
			Name:       mName.Literal,
			Params:     params,
		})
	}
	p.expect(token.RBRACE, "expected '}' to close interface body")
	return &ast.InterfaceDecl{
		Span:       start,
		Visibility: vis,
		Name:       nameTok.Literal,
		TypeParams: typeParams,
		Bases:      bases,
		Methods:    methods,
	}
}

func (p *Parser) parseRecordDecl(start token.Span, vis ast.Visibility) *ast.ClassDecl {
	p.advance() // record
	nameTok, ok := p.expect(token.IDENT, "expected record name")
	if !ok {
		return nil
	}
	typeParams := p.parseTypeParams()
	var primaryParams []ast.Param
	if p.peek().Type == token.LPAREN {
		primaryParams = p.parseParamList(true)
		// Record positional parameters are public by default (C#-style).
		for i := range primaryParams {
			if !primaryParams[i].HasVis {
				primaryParams[i].HasVis = true
				primaryParams[i].Visibility = ast.VisPublic
			}
		}
	}
	cls := &ast.ClassDecl{
		Span:          start,
		Visibility:    vis,
		IsRecord:      true,
		Name:          nameTok.Literal,
		TypeParams:    typeParams,
		PrimaryParams: primaryParams,
	}
	if p.match(token.SEMICOLON) {
		return cls
	}
	if p.match(token.LBRACE) {
		p.expect(token.RBRACE, "expected '}' to close record body")
	}
	return cls
}

func (p *Parser) parseClassDecl(start token.Span, vis ast.Visibility, isAbstract bool) *ast.ClassDecl {
	if _, ok := p.expect(token.CLASS, "expected 'class'"); !ok {
		return nil
	}
	nameTok, ok := p.expect(token.IDENT, "expected class name")
	if !ok {
		return nil
	}
	typeParams := p.parseTypeParams()
	var primaryParams []ast.Param
	if p.peek().Type == token.LPAREN {
		primaryParams = p.parseParamList(true)
	}
	var bases []*ast.TypeRef
	var baseArgs []ast.Expr
	if p.match(token.COLON) {
		for {
			b := p.parseTypeRef()
			if b == nil {
				break
			}
			bases = append(bases, b)
			if p.match(token.LPAREN) {
				baseArgs = p.parseArgList()
			}
			if !p.match(token.COMMA) {
				break
			}
		}
	}
	if _, ok := p.expect(token.LBRACE, "expected '{' to open class body"); !ok {
		return nil
	}

	cls := &ast.ClassDecl{
		Span:          start,
		Visibility:    vis,
		IsAbstract:    isAbstract,
		Name:          nameTok.Literal,
		TypeParams:    typeParams,
		PrimaryParams: primaryParams,
		Bases:         bases,
		BaseArgs:      baseArgs,
	}

	for !p.atEnd() && p.peek().Type != token.RBRACE {
		mSpan := p.peek().Span
		nativeName := ""
		if p.match(token.AT) {
			attrTok, ok := p.expect(token.IDENT, "expected attribute name after '@'")
			if !ok {
				p.synchronize()
				continue
			}
			if attrTok.Literal != "native" {
				p.addError(attrTok.Span, "unknown member attribute '@%s'", attrTok.Literal)
			}
			if p.match(token.LPAREN) {
				strTok, ok := p.expect(token.STRING, "expected string literal inside @native(...)")
				if ok {
					nativeName = strTok.Literal
				}
				p.expect(token.RPAREN, "expected ')' after @native argument")
			}
		}
		mVis, _ := p.parseVisibility()
		mStatic := p.match(token.STATIC)
		mExtern := p.match(token.EXTERN)
		mAbstract := p.match(token.ABSTRACT)
		mVirtual := p.match(token.VIRTUAL)
		mOverride := p.match(token.OVERRIDE)
		if !mExtern && p.match(token.EXTERN) {
			mExtern = true
		}

		memberType := p.parseTypeRef()
		if memberType == nil {
			p.synchronize()
			continue
		}
		memberName, ok := p.expect(token.IDENT, "expected member name")
		if !ok {
			p.synchronize()
			continue
		}

		// Method if followed by `<` or `(`.
		if p.peek().Type == token.LT || p.peek().Type == token.LPAREN {
			mTypeParams := p.parseTypeParams()
			params := p.parseParamList(false)
			var body *ast.BlockStmt
			if mAbstract {
				p.expect(token.SEMICOLON, "expected ';' after abstract method declaration")
			} else if mExtern {
				if nativeName == "" {
					nativeName = memberName.Literal
				}
				p.expect(token.SEMICOLON, "expected ';' after extern method declaration")
			} else {
				body = p.parseFuncBody(memberType)
			}
			cls.Methods = append(cls.Methods, &ast.MethodDecl{
				Span:       mSpan,
				Visibility: mVis,
				IsStatic:   mStatic,
				IsAbstract: mAbstract,
				IsVirtual:  mVirtual,
				IsOverride: mOverride,
				IsExtern:   mExtern,
				NativeName: nativeName,
				ReturnType: memberType,
				Name:       memberName.Literal,
				TypeParams: mTypeParams,
				Params:     params,
				Body:       body,
			})
			continue
		}

		// Expression-bodied computed property: `pub string FullName => expr;`
		if p.match(token.FAT_ARROW) {
			expr := p.parseExpr()
			p.expect(token.SEMICOLON, "expected ';' after computed property")
			cls.Properties = append(cls.Properties, &ast.PropertyDecl{
				Span:       mSpan,
				Visibility: mVis,
				Type:       memberType,
				Name:       memberName.Literal,
				HasGet:     true,
				GetVis:     mVis,
				Computed:   expr,
			})
			continue
		}

		// Auto-property: `pub int Count { get; priv set; } [= expr];`
		if p.match(token.LBRACE) {
			prop := &ast.PropertyDecl{
				Span:       mSpan,
				Visibility: mVis,
				Type:       memberType,
				Name:       memberName.Literal,
				GetVis:     mVis,
				SetVis:     mVis,
			}
			for !p.atEnd() && p.peek().Type != token.RBRACE {
				accVis, hasAccVis := p.parseVisibility()
				accTok, ok := p.expect(token.IDENT, "expected 'get' or 'set' in property declaration")
				if !ok {
					break
				}
				switch accTok.Literal {
				case "get":
					prop.HasGet = true
					if hasAccVis {
						prop.GetVis = accVis
					}
				case "set":
					prop.HasSet = true
					if hasAccVis {
						prop.SetVis = accVis
					}
				default:
					p.addError(accTok.Span, "expected 'get' or 'set' in property, got '%s'", accTok.Literal)
				}
				p.expect(token.SEMICOLON, "expected ';' after property accessor")
			}
			p.expect(token.RBRACE, "expected '}' to close property declaration")
			if p.match(token.ASSIGN) {
				prop.Init = p.parseExpr()
			}
			p.match(token.SEMICOLON) // optional ';' after auto-property initializer
			cls.Properties = append(cls.Properties, prop)
			continue
		}

		// Field declaration.
		if mAbstract || mVirtual || mOverride {
			p.addError(mSpan, "fields cannot be marked abstract, virtual, or override")
		}
		var init ast.Expr
		if p.match(token.ASSIGN) {
			init = p.parseExpr()
		}
		p.expect(token.SEMICOLON, "expected ';' after field declaration")
		cls.Fields = append(cls.Fields, &ast.FieldDecl{
			Span:       mSpan,
			Visibility: mVis,
			IsStatic:   mStatic,
			Type:       memberType,
			Name:       memberName.Literal,
			Init:       init,
		})
	}

	p.expect(token.RBRACE, "expected '}' to close class body")
	return cls
}

func (p *Parser) parseFuncDecl(start token.Span, vis ast.Visibility) *ast.FuncDecl {
	retType := p.parseTypeRef()
	if retType == nil {
		return nil
	}
	nameTok, ok := p.expect(token.IDENT, "expected function name")
	if !ok {
		return nil
	}
	typeParams := p.parseTypeParams()
	params := p.parseParamList(false)
	body := p.parseFuncBody(retType)
	return &ast.FuncDecl{
		Span:       start,
		Visibility: vis,
		ReturnType: retType,
		Name:       nameTok.Literal,
		TypeParams: typeParams,
		Params:     params,
		Body:       body,
	}
}

func (p *Parser) parseFuncBody(retType *ast.TypeRef) *ast.BlockStmt {
	if p.match(token.FAT_ARROW) {
		arrowSpan := p.peekAt(-1).Span
		expr := p.parseExpr()
		p.expect(token.SEMICOLON, "expected ';' after expression body")
		if retType != nil && retType.Name == "void" && retType.ErrType == nil {
			return &ast.BlockStmt{
				Span:  arrowSpan,
				Stmts: []ast.Stmt{&ast.ExprStmt{Span: arrowSpan, Expr: expr}},
			}
		}
		return &ast.BlockStmt{
			Span:  arrowSpan,
			Stmts: []ast.Stmt{&ast.ReturnStmt{Span: arrowSpan, Value: expr}},
		}
	}
	return p.parseBlock()
}

func (p *Parser) parseParamList(allowVisibility bool) []ast.Param {
	if _, ok := p.expect(token.LPAREN, "expected '('"); !ok {
		return nil
	}
	var params []ast.Param
	if p.peek().Type != token.RPAREN {
		for {
			span := p.peek().Span
			var vis ast.Visibility
			var hasVis bool
			if allowVisibility {
				vis, hasVis = p.parseVisibility()
			}
			isThis := p.match(token.THIS)
			t := p.parseTypeRef()
			if t == nil {
				break
			}
			nameTok, ok := p.expect(token.IDENT, "expected parameter name")
			if !ok {
				break
			}
			var def ast.Expr
			if p.match(token.ASSIGN) {
				def = p.parseExpr()
			}
			params = append(params, ast.Param{
				Span:       span,
				HasVis:     hasVis,
				Visibility: vis,
				IsThis:     isThis,
				Type:       t,
				Name:       nameTok.Literal,
				Default:    def,
			})
			if !p.match(token.COMMA) {
				break
			}
		}
	}
	p.expect(token.RPAREN, "expected ')' after parameter list")
	return params
}

func (p *Parser) parseTypeRef() *ast.TypeRef {
	tok := p.peek()
	if tok.Type == token.LPAREN {
		p.advance() // (
		var elems []*ast.TypeRef
		for {
			t := p.parseTypeRef()
			if t == nil {
				break
			}
			elems = append(elems, t)
			if !p.match(token.COMMA) {
				break
			}
		}
		p.expect(token.RPAREN, "expected ')' to close tuple type")
		ref := &ast.TypeRef{Span: tok.Span, Name: "Tuple", TupleArgs: elems}
		if p.match(token.QUESTION) {
			ref.Nullable = true
		}
		if p.match(token.BANG) {
			ref.ErrType = p.parseTypeRef()
		}
		return ref
	}
	if tok.Type != token.IDENT {
		p.addError(tok.Span, "expected type name (got %s)", tok.Type)
		return nil
	}
	p.advance()
	ref := &ast.TypeRef{
		Span: tok.Span,
		Name: tok.Literal,
	}

	// Qualified module type reference: `alias.TypeName`.
	if p.peek().Type == token.DOT && p.peekAt(1).Type == token.IDENT {
		p.advance() // .
		typeTok := p.advance()
		ref.Module = ref.Name
		ref.Name = typeTok.Literal
	}

	if p.match(token.LT) {
		for {
			arg := p.parseTypeRef()
			if arg == nil {
				break
			}
			ref.TypeArgs = append(ref.TypeArgs, arg)
			if !p.match(token.COMMA) {
				break
			}
		}
		p.expect(token.GT, "expected '>' after generic type arguments")
	}

	if p.match(token.QUESTION) {
		ref.Nullable = true
	}

	if p.match(token.BANG) {
		ref.ErrType = p.parseTypeRef()
	}

	return ref
}

func (p *Parser) parseBlock() *ast.BlockStmt {
	openTok, ok := p.expect(token.LBRACE, "expected '{'")
	if !ok {
		return &ast.BlockStmt{Span: openTok.Span}
	}
	block := &ast.BlockStmt{Span: openTok.Span}
	for !p.atEnd() && p.peek().Type != token.RBRACE {
		stmt := p.parseStmt()
		if stmt != nil {
			block.Stmts = append(block.Stmts, stmt)
		}
	}
	p.expect(token.RBRACE, "expected '}'")
	return block
}

func (p *Parser) parseStmt() ast.Stmt {
	switch p.peek().Type {
	case token.LBRACE:
		return p.parseBlock()
	case token.VAR:
		return p.parseVarDecl(true)
	case token.IF:
		return p.parseIfStmt()
	case token.WHILE:
		return p.parseWhileStmt()
	case token.FOR:
		return p.parseForStmt()
	case token.FOREACH:
		return p.parseForEachStmt()
	case token.MATCH:
		m := p.parseMatchExpr()
		p.match(token.SEMICOLON) // optional ';' after statement-level match
		return &ast.ExprStmt{Span: m.Span, Expr: m}
	case token.RETURN:
		return p.parseReturnStmt()
	case token.FAIL:
		return p.parseFailStmt()
	case token.DEFER:
		tok := p.advance()
		var inner ast.Stmt
		if p.peek().Type == token.LBRACE {
			inner = p.parseBlock()
		} else {
			inner = p.parseExprOrAssignStmt(true)
		}
		return &ast.DeferStmt{Span: tok.Span, Stmt: inner}
	case token.BREAK:
		tok := p.advance()
		p.expect(token.SEMICOLON, "expected ';' after 'break'")
		return &ast.BreakStmt{Span: tok.Span}
	case token.CONTINUE:
		tok := p.advance()
		p.expect(token.SEMICOLON, "expected ';' after 'continue'")
		return &ast.ContinueStmt{Span: tok.Span}
	}

	if p.looksLikeTypedVarDecl() {
		return p.parseTypedVarDecl(true)
	}

	return p.parseExprOrAssignStmt(true)
}

func (p *Parser) looksLikeTypedVarDecl() bool {
	if p.peek().Type != token.IDENT && p.peek().Type != token.LPAREN {
		return false
	}
	// Save and speculatively scan a type ref followed by an identifier.
	savePos := p.pos
	saveErrs := len(p.errors)
	_ = p.parseTypeRef()
	ok := p.peek().Type == token.IDENT
	p.pos = savePos
	p.errors = p.errors[:saveErrs]
	return ok
}

func (p *Parser) parseVarDecl(expectSemi bool) *ast.VarDeclStmt {
	tok := p.advance() // var
	if p.match(token.LPAREN) {
		var names []string
		for {
			nTok, ok := p.expect(token.IDENT, "expected variable name in tuple destructuring")
			if !ok {
				break
			}
			names = append(names, nTok.Literal)
			if !p.match(token.COMMA) {
				break
			}
		}
		p.expect(token.RPAREN, "expected ')' after destructured variable names")
		if _, ok := p.expect(token.ASSIGN, "expected '=' in 'var' declaration"); !ok {
			return nil
		}
		init := p.parseExpr()
		if expectSemi {
			p.expect(token.SEMICOLON, "expected ';' after variable declaration")
		}
		return &ast.VarDeclStmt{
			Span:  tok.Span,
			Names: names,
			Init:  init,
		}
	}
	nameTok, ok := p.expect(token.IDENT, "expected variable name after 'var'")
	if !ok {
		return nil
	}
	if _, ok := p.expect(token.ASSIGN, "expected '=' in 'var' declaration"); !ok {
		return nil
	}
	init := p.parseExpr()
	if expectSemi {
		p.expect(token.SEMICOLON, "expected ';' after variable declaration")
	}
	return &ast.VarDeclStmt{
		Span: tok.Span,
		Name: nameTok.Literal,
		Init: init,
	}
}

func (p *Parser) parseTypedVarDecl(expectSemi bool) *ast.VarDeclStmt {
	span := p.peek().Span
	t := p.parseTypeRef()
	if t == nil {
		return nil
	}
	nameTok, ok := p.expect(token.IDENT, "expected variable name")
	if !ok {
		return nil
	}
	var init ast.Expr
	if p.match(token.ASSIGN) {
		init = p.parseExpr()
	}
	if expectSemi {
		p.expect(token.SEMICOLON, "expected ';' after variable declaration")
	}
	return &ast.VarDeclStmt{
		Span: span,
		Type: t,
		Name: nameTok.Literal,
		Init: init,
	}
}

func (p *Parser) parseIfStmt() *ast.IfStmt {
	tok := p.advance() // if
	cond := p.parseExpr()
	thenBlock := p.parseBlock()
	var elseStmt ast.Stmt
	if p.match(token.ELSE) {
		if p.peek().Type == token.IF {
			elseStmt = p.parseIfStmt()
		} else {
			elseStmt = p.parseBlock()
		}
	}
	return &ast.IfStmt{
		Span: tok.Span,
		Cond: cond,
		Then: thenBlock,
		Else: elseStmt,
	}
}

func (p *Parser) parseWhileStmt() *ast.WhileStmt {
	tok := p.advance() // while
	cond := p.parseExpr()
	body := p.parseBlock()
	return &ast.WhileStmt{
		Span: tok.Span,
		Cond: cond,
		Body: body,
	}
}

func (p *Parser) parseForStmt() *ast.ForStmt {
	tok := p.advance() // for
	var init ast.Stmt
	if !p.match(token.SEMICOLON) {
		switch {
		case p.peek().Type == token.VAR:
			init = p.parseVarDecl(false)
		case p.looksLikeTypedVarDecl():
			init = p.parseTypedVarDecl(false)
		default:
			init = p.parseExprOrAssignStmt(false)
		}
		p.expect(token.SEMICOLON, "expected ';' after for initializer")
	}

	var cond ast.Expr
	if !p.match(token.SEMICOLON) {
		cond = p.parseExpr()
		p.expect(token.SEMICOLON, "expected ';' after for condition")
	}

	var post ast.Stmt
	if p.peek().Type != token.LBRACE {
		post = p.parseExprOrAssignStmt(false)
	}

	body := p.parseBlock()
	return &ast.ForStmt{
		Span: tok.Span,
		Init: init,
		Cond: cond,
		Post: post,
		Body: body,
	}
}

func (p *Parser) parseForEachStmt() *ast.ForEachStmt {
	tok := p.advance() // foreach
	p.match(token.VAR) // optional `var`
	nameTok, ok := p.expect(token.IDENT, "expected loop variable name after 'foreach'")
	if !ok {
		return nil
	}
	p.expect(token.IN, "expected 'in' in foreach statement")
	iter := p.parseExpr()
	if p.match(token.DOT_DOT) {
		end := p.parseExpr()
		iter = &ast.RangeExpr{Span: iter.GetSpan(), Start: iter, End: end}
	}
	body := p.parseBlock()
	return &ast.ForEachStmt{
		Span:     tok.Span,
		Name:     nameTok.Literal,
		Iterable: iter,
		Body:     body,
	}
}

func (p *Parser) parseReturnStmt() *ast.ReturnStmt {
	tok := p.advance() // return
	var val ast.Expr
	if p.peek().Type != token.SEMICOLON {
		val = p.parseExpr()
	}
	p.expect(token.SEMICOLON, "expected ';' after return statement")
	return &ast.ReturnStmt{Span: tok.Span, Value: val}
}

func (p *Parser) parseFailStmt() *ast.FailStmt {
	tok := p.advance() // fail
	val := p.parseExpr()
	p.expect(token.SEMICOLON, "expected ';' after fail statement")
	return &ast.FailStmt{Span: tok.Span, Value: val}
}

func (p *Parser) parseExprOrAssignStmt(expectSemi bool) ast.Stmt {
	span := p.peek().Span
	expr := p.parseExpr()
	if expr == nil {
		p.advance()
		return nil
	}
	switch op := p.peek().Type; op {
	case token.ASSIGN, token.PLUS_EQ, token.MINUS_EQ, token.STAR_EQ, token.SLASH_EQ, token.PERCENT_EQ:
		p.advance()
		val := p.parseExpr()
		if expectSemi {
			p.expect(token.SEMICOLON, "expected ';' after assignment")
		}
		return &ast.AssignStmt{Span: span, Target: expr, Op: op, Value: val}
	}
	if expectSemi {
		p.expect(token.SEMICOLON, "expected ';' after expression")
	}
	return &ast.ExprStmt{Span: span, Expr: expr}
}

func (p *Parser) parseExpr() ast.Expr {
	return p.parseOrExpr()
}

func (p *Parser) parseOrExpr() ast.Expr {
	expr := p.parseNullCoalesce()
	if expr == nil {
		return nil
	}
	if p.match(token.OR) {
		orSpan := p.peekAt(-1).Span
		// `expr or err { ... }`
		if p.peek().Type == token.IDENT && p.peekAt(1).Type == token.LBRACE {
			errTok := p.advance()
			handler := p.parseBlock()
			return &ast.OrExpr{
				Span:    orSpan,
				Expr:    expr,
				ErrName: errTok.Literal,
				Handler: handler,
			}
		}
		// `expr or fallback`
		fallback := p.parseOrExpr()
		return &ast.OrExpr{
			Span:     orSpan,
			Expr:     expr,
			Fallback: fallback,
		}
	}
	return expr
}

func (p *Parser) parseNullCoalesce() ast.Expr {
	left := p.parseTernary()
	if p.match(token.COALESCE) {
		op := p.peekAt(-1)
		right := p.parseNullCoalesce()
		return &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
	}
	return left
}

func (p *Parser) parseTernary() ast.Expr {
	cond := p.parseLogicalOr()
	if p.peek().Type == token.QUESTION && p.looksLikeTernary() {
		tok := p.advance() // ?
		thenExpr := p.parseExpr()
		p.expect(token.COLON, "expected ':' in ternary expression")
		elseExpr := p.parseTernary()
		return &ast.TernaryExpr{Span: tok.Span, Cond: cond, Then: thenExpr, Else: elseExpr}
	}
	return cond
}

func (p *Parser) looksLikeTernary() bool {
	depth := 0
	for i := p.pos + 1; i < len(p.tokens); i++ {
		switch p.tokens[i].Type {
		case token.LPAREN, token.LBRACKET, token.LBRACE:
			depth++
		case token.RPAREN, token.RBRACKET, token.RBRACE:
			if depth == 0 {
				return false
			}
			depth--
		case token.COLON:
			if depth == 0 {
				return true
			}
		case token.SEMICOLON, token.COMMA, token.EOF:
			if depth == 0 {
				return false
			}
		}
	}
	return false
}

func (p *Parser) parseLogicalOr() ast.Expr {
	left := p.parseLogicalAnd()
	for p.match(token.OR_OP) {
		op := p.peekAt(-1)
		right := p.parseLogicalAnd()
		left = &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
	}
	return left
}

func (p *Parser) parseLogicalAnd() ast.Expr {
	left := p.parseEquality()
	for p.match(token.AND) {
		op := p.peekAt(-1)
		right := p.parseEquality()
		left = &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
	}
	return left
}

func (p *Parser) parseEquality() ast.Expr {
	left := p.parseComparison()
	for p.match(token.EQ, token.NEQ) {
		op := p.peekAt(-1)
		right := p.parseComparison()
		left = &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
	}
	return left
}

func (p *Parser) parseComparison() ast.Expr {
	left := p.parseAdditive()
	for {
		if p.match(token.LT, token.LTE, token.GT, token.GTE) {
			op := p.peekAt(-1)
			right := p.parseAdditive()
			left = &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
			continue
		}
		if p.match(token.IS) {
			tok := p.peekAt(-1)
			t := p.parseTypeRef()
			bindName := ""
			if p.peek().Type == token.IDENT {
				bindName = p.advance().Literal
			}
			left = &ast.IsExpr{Span: tok.Span, Expr: left, Type: t, BindName: bindName}
			continue
		}
		break
	}
	return left
}

func (p *Parser) parseAdditive() ast.Expr {
	left := p.parseMultiplicative()
	for p.match(token.PLUS, token.MINUS) {
		op := p.peekAt(-1)
		right := p.parseMultiplicative()
		left = &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
	}
	return left
}

func (p *Parser) parseMultiplicative() ast.Expr {
	left := p.parseUnary()
	for p.match(token.STAR, token.SLASH, token.PERCENT) {
		op := p.peekAt(-1)
		right := p.parseUnary()
		left = &ast.BinaryExpr{Span: op.Span, Left: left, Op: op.Type, Right: right}
	}
	return left
}

func (p *Parser) parseUnary() ast.Expr {
	if p.match(token.MINUS, token.BANG) {
		op := p.peekAt(-1)
		expr := p.parseUnary()
		return &ast.UnaryExpr{Span: op.Span, Op: op.Type, Expr: expr}
	}
	if p.match(token.PLUS_PLUS, token.MINUS_MINUS) {
		op := p.peekAt(-1)
		target := p.parsePostfix()
		return &ast.IncDecExpr{Span: op.Span, Op: op.Type, Target: target, Prefix: true}
	}
	return p.parsePostfix()
}

func (p *Parser) parsePostfix() ast.Expr {
	expr := p.parsePrimary()
	if expr == nil {
		return nil
	}
	for {
		switch p.peek().Type {
		case token.LT:
			if tArgs := p.tryParseCallTypeArgs(); tArgs != nil {
				tok := p.advance() // (
				args, names := p.parseNamedArgList()
				expr = &ast.CallExpr{Span: tok.Span, Callee: expr, TypeArgs: tArgs, Args: args, ArgNames: names}
				continue
			}
			return expr
		case token.LPAREN:
			tok := p.advance()
			args, names := p.parseNamedArgList()
			expr = &ast.CallExpr{Span: tok.Span, Callee: expr, Args: args, ArgNames: names}
		case token.DOT:
			tok := p.advance()
			nameTok, ok := p.expect(token.IDENT, "expected member name after '.'")
			if !ok {
				return expr
			}
			expr = &ast.MemberExpr{Span: tok.Span, Object: expr, Name: nameTok.Literal}
		case token.SAFE_DOT:
			tok := p.advance()
			nameTok, ok := p.expect(token.IDENT, "expected member name after '?.'")
			if !ok {
				return expr
			}
			expr = &ast.MemberExpr{Span: tok.Span, Object: expr, Name: nameTok.Literal, Safe: true}
		case token.LBRACKET:
			tok := p.advance()
			if p.match(token.DOT_DOT) {
				var end ast.Expr
				if p.peek().Type != token.RBRACKET {
					end = p.parseExpr()
				}
				p.expect(token.RBRACKET, "expected ']' after slice expression")
				expr = &ast.SliceExpr{Span: tok.Span, Object: expr, End: end}
				continue
			}
			idx := p.parseExpr()
			if p.match(token.DOT_DOT) {
				var end ast.Expr
				if p.peek().Type != token.RBRACKET {
					end = p.parseExpr()
				}
				p.expect(token.RBRACKET, "expected ']' after slice expression")
				expr = &ast.SliceExpr{Span: tok.Span, Object: expr, Start: idx, End: end}
				continue
			}
			p.expect(token.RBRACKET, "expected ']' after index expression")
			expr = &ast.IndexExpr{Span: tok.Span, Object: expr, Index: idx}
		case token.QUESTION:
			if p.looksLikeTernary() {
				return expr
			}
			tok := p.advance()
			expr = &ast.PropagateExpr{Span: tok.Span, Expr: expr}
		case token.PLUS_PLUS, token.MINUS_MINUS:
			tok := p.advance()
			expr = &ast.IncDecExpr{Span: tok.Span, Op: tok.Type, Target: expr, Prefix: false}
		default:
			return expr
		}
	}
}

func (p *Parser) tryParseCallTypeArgs() []*ast.TypeRef {
	savePos := p.pos
	saveErrs := len(p.errors)
	p.advance() // <
	var args []*ast.TypeRef
	for {
		t := p.parseTypeRef()
		if t == nil {
			p.pos = savePos
			p.errors = p.errors[:saveErrs]
			return nil
		}
		args = append(args, t)
		if !p.match(token.COMMA) {
			break
		}
	}
	if !p.match(token.GT) || p.peek().Type != token.LPAREN {
		p.pos = savePos
		p.errors = p.errors[:saveErrs]
		return nil
	}
	return args
}

func (p *Parser) parseNamedArgList() ([]ast.Expr, []string) {
	var args []ast.Expr
	var names []string
	if p.peek().Type != token.RPAREN {
		for {
			name := ""
			if p.peek().Type == token.IDENT && p.peekAt(1).Type == token.COLON {
				name = p.advance().Literal
				p.advance() // :
			}
			args = append(args, p.parseExpr())
			names = append(names, name)
			if !p.match(token.COMMA) {
				break
			}
		}
	}
	p.expect(token.RPAREN, "expected ')' after arguments")
	return args, names
}

func (p *Parser) parseArgList() []ast.Expr {
	var args []ast.Expr
	if p.peek().Type != token.RPAREN {
		for {
			args = append(args, p.parseExpr())
			if !p.match(token.COMMA) {
				break
			}
		}
	}
	p.expect(token.RPAREN, "expected ')' after arguments")
	return args
}

func (p *Parser) parsePrimary() ast.Expr {
	tok := p.peek()
	switch tok.Type {
	case token.INT:
		p.advance()
		val, err := strconv.ParseInt(tok.Literal, 10, 64)
		if err != nil {
			p.addError(tok.Span, "invalid integer literal %q", tok.Literal)
		}
		return &ast.IntLit{Span: tok.Span, Value: val}
	case token.FLOAT:
		p.advance()
		val, err := strconv.ParseFloat(tok.Literal, 64)
		if err != nil {
			p.addError(tok.Span, "invalid float literal %q", tok.Literal)
		}
		return &ast.FloatLit{Span: tok.Span, Value: val}
	case token.STRING:
		p.advance()
		return &ast.StringLit{Span: tok.Span, Value: tok.Literal}
	case token.CHAR:
		p.advance()
		r, _ := utf8.DecodeRuneInString(tok.Literal)
		return &ast.CharLit{Span: tok.Span, Value: r}
	case token.TRUE:
		p.advance()
		return &ast.BoolLit{Span: tok.Span, Value: true}
	case token.FALSE:
		p.advance()
		return &ast.BoolLit{Span: tok.Span, Value: false}
	case token.NULL:
		p.advance()
		return &ast.NullLit{Span: tok.Span}
	case token.THIS:
		p.advance()
		return &ast.ThisExpr{Span: tok.Span}
	case token.BASE:
		p.advance()
		return &ast.BaseExpr{Span: tok.Span}
	case token.IDENT:
		if p.peekAt(1).Type == token.FAT_ARROW {
			nameTok := p.advance()
			p.advance() // =>
			return p.parseLambdaBody(nameTok.Span, []ast.Param{{Span: nameTok.Span, Name: nameTok.Literal}})
		}
		p.advance()
		return &ast.IdentExpr{Span: tok.Span, Name: tok.Literal}
	case token.INTERP_BEGIN:
		return p.parseInterpString()
	case token.LPAREN:
		if lambda := p.tryParseLambda(); lambda != nil {
			return lambda
		}
		p.advance()
		expr := p.parseExpr()
		if p.match(token.COMMA) {
			elems := []ast.Expr{expr}
			for {
				elems = append(elems, p.parseExpr())
				if !p.match(token.COMMA) {
					break
				}
			}
			p.expect(token.RPAREN, "expected ')' to close tuple literal")
			return &ast.TupleLit{Span: tok.Span, Elements: elems}
		}
		p.expect(token.RPAREN, "expected ')'")
		return expr
	case token.NEW:
		return p.parseNewExpr()
	case token.SPAWN:
		tok := p.advance()
		if p.peek().Type == token.LBRACE {
			return &ast.SpawnExpr{Span: tok.Span, Body: p.parseBlock()}
		}
		return &ast.SpawnExpr{Span: tok.Span, Expr: p.parseExpr()}
	case token.MATCH:
		return p.parseMatchExpr()
	case token.LBRACKET:
		return p.parseListLit()
	case token.LBRACE:
		return p.parseMapLit()
	default:
		p.addError(tok.Span, "unexpected token %s", tok.Type)
		return nil
	}
}

func (p *Parser) tryParseLambda() *ast.LambdaExpr {
	savePos := p.pos
	saveErrs := len(p.errors)
	start := p.advance().Span // (

	var params []ast.Param
	if p.peek().Type != token.RPAREN {
		for {
			pSpan := p.peek().Span
			if p.peek().Type != token.IDENT {
				p.pos = savePos
				p.errors = p.errors[:saveErrs]
				return nil
			}
			// Typed parameter: `Type name`
			if p.peekAt(1).Type == token.IDENT || p.peekAt(1).Type == token.LT || p.peekAt(1).Type == token.QUESTION || p.peekAt(1).Type == token.BANG {
				t := p.parseTypeRef()
				if t == nil || p.peek().Type != token.IDENT {
					p.pos = savePos
					p.errors = p.errors[:saveErrs]
					return nil
				}
				nameTok := p.advance()
				params = append(params, ast.Param{Span: pSpan, Type: t, Name: nameTok.Literal})
			} else {
				nameTok := p.advance()
				params = append(params, ast.Param{Span: pSpan, Name: nameTok.Literal})
			}
			if !p.match(token.COMMA) {
				break
			}
		}
	}
	if !p.match(token.RPAREN) || !p.match(token.FAT_ARROW) {
		p.pos = savePos
		p.errors = p.errors[:saveErrs]
		return nil
	}
	return p.parseLambdaBody(start, params)
}

func (p *Parser) parseLambdaBody(start token.Span, params []ast.Param) *ast.LambdaExpr {
	if p.peek().Type == token.LBRACE {
		return &ast.LambdaExpr{Span: start, Params: params, Body: p.parseBlock()}
	}
	return &ast.LambdaExpr{Span: start, Params: params, Expr: p.parseExpr()}
}

func (p *Parser) parseInterpString() *ast.InterpStringExpr {
	start := p.advance().Span // INTERP_BEGIN
	expr := &ast.InterpStringExpr{Span: start}
	for !p.atEnd() && p.peek().Type != token.INTERP_END {
		if p.peek().Type == token.INTERP_TEXT {
			t := p.advance()
			if t.Literal != "" {
				expr.Parts = append(expr.Parts, ast.InterpPart{Text: t.Literal})
			}
			continue
		}
		if p.match(token.LBRACE) {
			inner := p.parseExpr()
			p.expect(token.RBRACE, "expected '}' to close interpolated expression")
			expr.Parts = append(expr.Parts, ast.InterpPart{IsExpr: true, Expr: inner})
			continue
		}
		p.addError(p.peek().Span, "unexpected token %s in interpolated string", p.peek().Type)
		break
	}
	p.expect(token.INTERP_END, "expected closing '\"' for interpolated string")
	return expr
}

func (p *Parser) parseNewExpr() *ast.NewExpr {
	start := p.advance().Span // new
	t := p.parseTypeRef()
	if _, ok := p.expect(token.LPAREN, "expected '(' after type in 'new' expression"); !ok {
		return &ast.NewExpr{Span: start, Type: t}
	}
	args := p.parseArgList()
	return &ast.NewExpr{Span: start, Type: t, Args: args}
}

func (p *Parser) parseMatchExpr() *ast.MatchExpr {
	start := p.advance().Span // match
	subject := p.parseExpr()
	if _, ok := p.expect(token.LBRACE, "expected '{' to open match expression"); !ok {
		return &ast.MatchExpr{Span: start, Subject: subject}
	}
	var arms []ast.MatchArm
	for !p.atEnd() && p.peek().Type != token.RBRACE {
		armSpan := p.peek().Span
		arm := ast.MatchArm{Span: armSpan}
		if p.peek().Type == token.IDENT && p.peek().Literal == "_" && (p.peekAt(1).Type == token.FAT_ARROW || p.peekAt(1).Type == token.WHEN) {
			p.advance()
			arm.IsWildcard = true
		} else {
			for {
				arm.Patterns = append(arm.Patterns, p.parseExpr())
				if !p.match(token.COMMA) {
					break
				}
			}
		}
		if p.match(token.WHEN) {
			arm.Guard = p.parseExpr()
		}
		p.expect(token.FAT_ARROW, "expected '=>' after match pattern")
		if p.peek().Type == token.LBRACE {
			arm.Block = p.parseBlock()
		} else {
			arm.Expr = p.parseExpr()
		}
		arms = append(arms, arm)
		p.match(token.COMMA) // optional comma between arms
	}
	p.expect(token.RBRACE, "expected '}' to close match expression")
	return &ast.MatchExpr{Span: start, Subject: subject, Arms: arms}
}

func (p *Parser) parseListLit() *ast.ListLit {
	start := p.advance().Span // [
	var elems []ast.Expr
	if p.peek().Type != token.RBRACKET {
		for {
			elems = append(elems, p.parseExpr())
			if !p.match(token.COMMA) {
				break
			}
			if p.peek().Type == token.RBRACKET {
				break
			}
		}
	}
	p.expect(token.RBRACKET, "expected ']' to close list literal")
	return &ast.ListLit{Span: start, Elements: elems}
}

func (p *Parser) parseMapLit() *ast.MapLit {
	start := p.advance().Span // {
	var entries []ast.MapEntry
	if p.peek().Type != token.RBRACE {
		for {
			k := p.parseExpr()
			p.expect(token.COLON, "expected ':' after map key")
			v := p.parseExpr()
			entries = append(entries, ast.MapEntry{Key: k, Value: v})
			if !p.match(token.COMMA) {
				break
			}
			if p.peek().Type == token.RBRACE {
				break
			}
		}
	}
	p.expect(token.RBRACE, "expected '}' to close map literal")
	return &ast.MapLit{Span: start, Entries: entries}
}
