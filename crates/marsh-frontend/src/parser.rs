use crate::ast::*;
use crate::token::{Span, Token, TokenKind};

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ParseError {
    pub span: Span,
    pub message: String,
}

impl std::fmt::Display for ParseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}: parse error: {}", self.span, self.message)
    }
}

pub struct Parser {
    file: String,
    tokens: Vec<Token>,
    pos: usize,
    errors: Vec<ParseError>,
}

impl Parser {
    pub fn new(file: impl Into<String>, tokens: Vec<Token>) -> Self {
        Self {
            file: file.into(),
            tokens,
            pos: 0,
            errors: Vec::new(),
        }
    }

    pub fn parse_file(mut self) -> (File, Vec<ParseError>) {
        let mut imports = Vec::new();
        while self.peek().kind == TokenKind::Use {
            if let Some(imp) = self.parse_import() {
                imports.push(imp);
            } else {
                self.synchronize();
            }
        }
        let mut decls = Vec::new();
        while !self.at_end() {
            if let Some(d) = self.parse_decl() {
                decls.push(d);
            } else {
                self.synchronize();
            }
        }
        (
            File {
                path: self.file,
                imports,
                decls,
            },
            self.errors,
        )
    }

    fn at_end(&self) -> bool {
        self.peek().kind == TokenKind::Eof
    }

    fn peek(&self) -> &Token {
        self.tokens
            .get(self.pos)
            .unwrap_or_else(|| self.tokens.last().unwrap())
    }

    fn peek_at(&self, offset: usize) -> &Token {
        self.tokens
            .get(self.pos + offset)
            .unwrap_or_else(|| self.tokens.last().unwrap())
    }

    fn advance(&mut self) -> Token {
        let tok = self.peek().clone();
        if !self.at_end() {
            self.pos += 1;
        }
        tok
    }

    fn check(&self, kind: TokenKind) -> bool {
        self.peek().kind == kind
    }

    fn match_tok(&mut self, kind: TokenKind) -> bool {
        if self.check(kind) {
            self.advance();
            true
        } else {
            false
        }
    }

    fn expect(&mut self, kind: TokenKind, msg: &str) -> Option<Token> {
        if self.check(kind) {
            Some(self.advance())
        } else {
            let sp = self.peek().span.clone();
            let got = self.peek().literal.clone();
            self.add_error(sp, format!("{} (got '{}')", msg, got));
            None
        }
    }

    fn add_error(&mut self, span: Span, msg: impl Into<String>) {
        self.errors.push(ParseError {
            span,
            message: msg.into(),
        });
    }

    fn synchronize(&mut self) {
        if self.at_end() {
            return;
        }
        self.advance();
        while !self.at_end() {
            match self.peek().kind {
                TokenKind::Semicolon => {
                    self.advance();
                    return;
                }
                TokenKind::RBrace
                | TokenKind::Pub
                | TokenKind::Priv
                | TokenKind::Prot
                | TokenKind::Class
                | TokenKind::Record
                | TokenKind::Interface
                | TokenKind::Enum
                | TokenKind::At => return,
                _ => {
                    self.advance();
                }
            }
        }
    }

    fn parse_visibility(&mut self) -> (Visibility, bool) {
        match self.peek().kind {
            TokenKind::Pub => {
                self.advance();
                (Visibility::Public, true)
            }
            TokenKind::Prot => {
                self.advance();
                (Visibility::Protected, true)
            }
            TokenKind::Priv => {
                self.advance();
                (Visibility::Private, true)
            }
            _ => (Visibility::Private, false),
        }
    }

    fn parse_import(&mut self) -> Option<ImportDecl> {
        let start = self.advance().span; // use
        let first = self.expect(TokenKind::Ident, "expected module name after 'use'")?;
        let mut path = vec![first.literal];
        while self.match_tok(TokenKind::Dot) {
            let seg = self.expect(TokenKind::Ident, "expected module segment after '.'")?;
            path.push(seg.literal);
        }
        let alias = if self.match_tok(TokenKind::As) {
            Some(self.expect(TokenKind::Ident, "expected alias after 'as'")?.literal)
        } else {
            None
        };
        self.expect(TokenKind::Semicolon, "expected ';' after 'use' statement");
        Some(ImportDecl {
            span: start,
            path,
            alias,
        })
    }

    fn parse_decl(&mut self) -> Option<Decl> {
        let start = self.peek().span.clone();
        let mut is_error = false;
        let mut is_test = false;
        let mut test_name = None;
        let mut is_skip = false;
        let mut skip_reason = None;

        while self.match_tok(TokenKind::At) {
            let attr = self.expect(TokenKind::Ident, "expected attribute name after '@'")?;
            match attr.literal.as_str() {
                "error" => is_error = true,
                "test" => {
                    is_test = true;
                    if self.match_tok(TokenKind::LParen) {
                        if let Some(s) =
                            self.expect(TokenKind::String, "expected string literal inside @test(...)")
                        {
                            test_name = Some(s.literal);
                        }
                        self.expect(TokenKind::RParen, "expected ')' after @test argument");
                    }
                }
                "skip" => {
                    is_skip = true;
                    if self.match_tok(TokenKind::LParen) {
                        if let Some(s) =
                            self.expect(TokenKind::String, "expected string literal inside @skip(...)")
                        {
                            skip_reason = Some(s.literal);
                        }
                        self.expect(TokenKind::RParen, "expected ')' after @skip argument");
                    }
                }
                other => {
                    self.add_error(attr.span, format!("unknown attribute '@{}'", other));
                    return None;
                }
            }
        }

        let (vis, _) = self.parse_visibility();

        if is_error {
            if !self.check(TokenKind::Enum) {
                self.add_error(
                    self.peek().span.clone(),
                    "'@error' can only be applied to an enum declaration",
                );
                return None;
            }
            return self.parse_enum_decl(start, vis, true).map(Decl::Enum);
        }

        if is_test || is_skip {
            let mut f = self.parse_func_decl(start, vis)?;
            f.is_test = is_test;
            f.test_name = test_name;
            f.is_skip = is_skip;
            f.skip_reason = skip_reason;
            return Some(Decl::Func(f));
        }

        match self.peek().kind {
            TokenKind::Enum => self.parse_enum_decl(start, vis, false).map(Decl::Enum),
            TokenKind::Interface => self.parse_interface_decl(start, vis).map(Decl::Interface),
            TokenKind::Abstract => {
                self.advance();
                self.parse_class_decl(start, vis, true).map(Decl::Class)
            }
            TokenKind::Class => self.parse_class_decl(start, vis, false).map(Decl::Class),
            TokenKind::Record => self.parse_record_decl(start, vis).map(Decl::Class),
            TokenKind::Use => {
                self.add_error(
                    self.peek().span.clone(),
                    "'use' imports must appear at the top of the file",
                );
                None
            }
            _ => self.parse_func_decl(start, vis).map(Decl::Func),
        }
    }

    fn parse_enum_decl(&mut self, start: Span, vis: Visibility, is_error: bool) -> Option<EnumDecl> {
        self.advance(); // enum
        let name = self.expect(TokenKind::Ident, "expected enum name")?.literal;
        self.expect(TokenKind::LBrace, "expected '{' after enum name")?;
        let mut variants = Vec::new();
        while !self.at_end() && !self.check(TokenKind::RBrace) {
            let v = self.expect(TokenKind::Ident, "expected enum variant name")?;
            variants.push(v.literal);
            if !self.match_tok(TokenKind::Comma) {
                break;
            }
        }
        self.expect(TokenKind::RBrace, "expected '}' to close enum");
        Some(EnumDecl {
            span: start,
            visibility: vis,
            is_error,
            name,
            variants,
        })
    }

    fn parse_type_params(&mut self) -> Vec<String> {
        if !self.match_tok(TokenKind::Lt) {
            return Vec::new();
        }
        let mut params = Vec::new();
        while !self.at_end() && !self.check(TokenKind::Gt) {
            if let Some(id) = self.expect(TokenKind::Ident, "expected type parameter name") {
                params.push(id.literal);
            }
            if !self.match_tok(TokenKind::Comma) {
                break;
            }
        }
        self.expect(TokenKind::Gt, "expected '>' to close type parameters");
        params
    }

    fn parse_type_ref(&mut self) -> Option<TypeRef> {
        let start = self.peek().span.clone();
        // Tuple type: (T1, T2, ...)
        if self.match_tok(TokenKind::LParen) {
            let mut tuple_args = Vec::new();
            while !self.at_end() && !self.check(TokenKind::RParen) {
                tuple_args.push(self.parse_type_ref()?);
                if !self.match_tok(TokenKind::Comma) {
                    break;
                }
            }
            self.expect(TokenKind::RParen, "expected ')' to close tuple type");
            let nullable = self.match_tok(TokenKind::Question);
            let err_type = if self.match_tok(TokenKind::Bang) {
                Some(Box::new(self.parse_type_ref()?))
            } else {
                None
            };
            return Some(TypeRef {
                span: start,
                module: None,
                name: String::new(),
                type_args: Vec::new(),
                tuple_args,
                nullable,
                err_type,
            });
        }

        let first = self.expect(TokenKind::Ident, "expected type name")?;
        let (module, name) = if self.match_tok(TokenKind::Dot) {
            let second = self.expect(TokenKind::Ident, "expected type name after '.'")?;
            (Some(first.literal), second.literal)
        } else {
            (None, first.literal)
        };

        let mut type_args = Vec::new();
        if self.match_tok(TokenKind::Lt) {
            while !self.at_end() && !self.check(TokenKind::Gt) {
                type_args.push(self.parse_type_ref()?);
                if !self.match_tok(TokenKind::Comma) {
                    break;
                }
            }
            self.expect(TokenKind::Gt, "expected '>' to close type arguments");
        }

        let nullable = self.match_tok(TokenKind::Question);
        let err_type = if self.match_tok(TokenKind::Bang) {
            Some(Box::new(self.parse_type_ref()?))
        } else {
            None
        };

        Some(TypeRef {
            span: start,
            module,
            name,
            type_args,
            tuple_args: Vec::new(),
            nullable,
            err_type,
        })
    }

    fn parse_param_list(&mut self, allow_vis: bool) -> Vec<Param> {
        let mut params = Vec::new();
        if self.expect(TokenKind::LParen, "expected '('").is_none() {
            return params;
        }
        while !self.at_end() && !self.check(TokenKind::RParen) {
            let sp = self.peek().span.clone();
            let is_this = self.match_tok(TokenKind::This);
            let vis = if allow_vis {
                let (v, has) = self.parse_visibility();
                if has { Some(v) } else { None }
            } else {
                None
            };
            let ty = match self.parse_type_ref() {
                Some(t) => t,
                None => break,
            };
            let name = match self.expect(TokenKind::Ident, "expected parameter name") {
                Some(tok) => tok.literal,
                None => break,
            };
            let default = if self.match_tok(TokenKind::Assign) {
                self.parse_expr()
            } else {
                None
            };
            params.push(Param {
                span: sp,
                is_this,
                visibility: vis,
                ty,
                name,
                default,
            });
            if !self.match_tok(TokenKind::Comma) {
                break;
            }
        }
        self.expect(TokenKind::RParen, "expected ')' to close parameter list");
        params
    }

    fn parse_interface_decl(&mut self, start: Span, vis: Visibility) -> Option<InterfaceDecl> {
        self.advance(); // interface
        let name = self.expect(TokenKind::Ident, "expected interface name")?.literal;
        let type_params = self.parse_type_params();
        let mut bases = Vec::new();
        if self.match_tok(TokenKind::Colon) {
            loop {
                bases.push(self.parse_type_ref()?);
                if !self.match_tok(TokenKind::Comma) {
                    break;
                }
            }
        }
        self.expect(TokenKind::LBrace, "expected '{' to open interface body")?;
        let mut methods = Vec::new();
        while !self.at_end() && !self.check(TokenKind::RBrace) {
            let mspan = self.peek().span.clone();
            let ret = self.parse_type_ref()?;
            let mname = self.expect(TokenKind::Ident, "expected method name")?.literal;
            let params = self.parse_param_list(false);
            self.expect(TokenKind::Semicolon, "expected ';' after interface method");
            methods.push(InterfaceMethod {
                span: mspan,
                return_type: ret,
                name: mname,
                params,
            });
        }
        self.expect(TokenKind::RBrace, "expected '}' to close interface body");
        Some(InterfaceDecl {
            span: start,
            visibility: vis,
            name,
            type_params,
            bases,
            methods,
        })
    }

    fn parse_record_decl(&mut self, start: Span, vis: Visibility) -> Option<ClassDecl> {
        self.advance(); // record
        let name = self.expect(TokenKind::Ident, "expected record name")?.literal;
        let type_params = self.parse_type_params();
        let primary_params = if self.check(TokenKind::LParen) {
            self.parse_param_list(true)
        } else {
            Vec::new()
        };
        let mut cls = ClassDecl {
            span: start,
            visibility: vis,
            is_abstract: false,
            is_record: true,
            name,
            type_params,
            primary_params,
            bases: Vec::new(),
            base_args: Vec::new(),
            fields: Vec::new(),
            properties: Vec::new(),
            methods: Vec::new(),
        };
        if self.match_tok(TokenKind::Semicolon) {
            return Some(cls);
        }
        if self.match_tok(TokenKind::LBrace) {
            self.parse_class_members(&mut cls);
            self.expect(TokenKind::RBrace, "expected '}' to close record body");
        }
        Some(cls)
    }

    fn parse_class_decl(&mut self, start: Span, vis: Visibility, is_abstract: bool) -> Option<ClassDecl> {
        self.expect(TokenKind::Class, "expected 'class'")?;
        let name = self.expect(TokenKind::Ident, "expected class name")?.literal;
        let type_params = self.parse_type_params();
        let primary_params = if self.check(TokenKind::LParen) {
            self.parse_param_list(true)
        } else {
            Vec::new()
        };
        let mut bases = Vec::new();
        let mut base_args = Vec::new();
        if self.match_tok(TokenKind::Colon) {
            loop {
                let b = self.parse_type_ref()?;
                bases.push(b);
                if bases.len() == 1 && self.match_tok(TokenKind::LParen) {
                    while !self.at_end() && !self.check(TokenKind::RParen) {
                        if let Some(a) = self.parse_expr() {
                            base_args.push(a);
                        }
                        if !self.match_tok(TokenKind::Comma) {
                            break;
                        }
                    }
                    self.expect(TokenKind::RParen, "expected ')' after base constructor args");
                }
                if !self.match_tok(TokenKind::Comma) {
                    break;
                }
            }
        }
        self.expect(TokenKind::LBrace, "expected '{' to open class body")?;
        let mut cls = ClassDecl {
            span: start,
            visibility: vis,
            is_abstract,
            is_record: false,
            name,
            type_params,
            primary_params,
            bases,
            base_args,
            fields: Vec::new(),
            properties: Vec::new(),
            methods: Vec::new(),
        };
        self.parse_class_members(&mut cls);
        self.expect(TokenKind::RBrace, "expected '}' to close class body");
        Some(cls)
    }

    fn parse_class_members(&mut self, cls: &mut ClassDecl) {
        while !self.at_end() && !self.check(TokenKind::RBrace) {
            let mut mspan = self.peek().span.clone();
            let mut native_name = None;
            if self.match_tok(TokenKind::At) {
                if let Some(attr) = self.expect(TokenKind::Ident, "expected attribute name after '@'") {
                    if attr.literal != "native" {
                        self.add_error(attr.span, format!("unknown member attribute '@{}'", attr.literal));
                    }
                    if self.match_tok(TokenKind::LParen) {
                        if let Some(s) =
                            self.expect(TokenKind::String, "expected string literal inside @native(...)")
                        {
                            native_name = Some(s.literal);
                        }
                        self.expect(TokenKind::RParen, "expected ')' after @native argument");
                    }
                }
                mspan = self.peek().span.clone();
            }
            let (mvis, _) = self.parse_visibility();
            let is_static = self.match_tok(TokenKind::Static);
            let is_readonly = self.match_tok(TokenKind::Readonly);
            let mut is_extern = self.match_tok(TokenKind::Extern);
            let is_abstract = self.match_tok(TokenKind::Abstract);
            let is_virtual = self.match_tok(TokenKind::Virtual);
            let is_override = self.match_tok(TokenKind::Override);
            if !is_extern && self.match_tok(TokenKind::Extern) {
                is_extern = true;
            }

            let member_type = match self.parse_type_ref() {
                Some(t) => t,
                None => {
                    self.synchronize();
                    continue;
                }
            };
            let member_name = match self.expect(TokenKind::Ident, "expected member name") {
                Some(tok) => tok.literal,
                None => {
                    self.synchronize();
                    continue;
                }
            };

            // Method
            if self.check(TokenKind::Lt) || self.check(TokenKind::LParen) {
                let type_params = self.parse_type_params();
                let params = self.parse_param_list(false);
                let body = if is_abstract {
                    self.expect(TokenKind::Semicolon, "expected ';' after abstract method");
                    None
                } else if is_extern {
                    if native_name.is_none() {
                        native_name = Some(member_name.clone());
                    }
                    self.expect(TokenKind::Semicolon, "expected ';' after extern method");
                    None
                } else {
                    self.parse_func_body(&member_type)
                };
                cls.methods.push(MethodDecl {
                    span: mspan,
                    visibility: mvis,
                    is_static,
                    is_abstract,
                    is_virtual,
                    is_override,
                    is_extern,
                    native_name,
                    return_type: member_type,
                    name: member_name,
                    type_params,
                    params,
                    body,
                });
                continue;
            }

            // Computed property
            if self.match_tok(TokenKind::FatArrow) {
                let expr = self.parse_expr();
                self.expect(TokenKind::Semicolon, "expected ';' after computed property");
                cls.properties.push(PropertyDecl {
                    span: mspan,
                    visibility: mvis,
                    ty: member_type,
                    name: member_name,
                    has_get: true,
                    get_vis: mvis,
                    has_set: false,
                    set_vis: mvis,
                    init: None,
                    computed: expr,
                });
                continue;
            }

            // Auto-property
            if self.match_tok(TokenKind::LBrace) {
                let mut prop = PropertyDecl {
                    span: mspan,
                    visibility: mvis,
                    ty: member_type,
                    name: member_name,
                    has_get: false,
                    get_vis: mvis,
                    has_set: false,
                    set_vis: mvis,
                    init: None,
                    computed: None,
                };
                while !self.at_end() && !self.check(TokenKind::RBrace) {
                    let (avis, has_avis) = self.parse_visibility();
                    let acc = match self.expect(TokenKind::Ident, "expected 'get' or 'set'") {
                        Some(tok) => tok,
                        None => break,
                    };
                    match acc.literal.as_str() {
                        "get" => {
                            prop.has_get = true;
                            if has_avis {
                                prop.get_vis = avis;
                            }
                        }
                        "set" => {
                            prop.has_set = true;
                            if has_avis {
                                prop.set_vis = avis;
                            }
                        }
                        other => self.add_error(acc.span, format!("expected 'get' or 'set', got '{}'", other)),
                    }
                    self.expect(TokenKind::Semicolon, "expected ';' after accessor");
                }
                self.expect(TokenKind::RBrace, "expected '}' to close property");
                if self.match_tok(TokenKind::Assign) {
                    prop.init = self.parse_expr();
                }
                self.match_tok(TokenKind::Semicolon);
                cls.properties.push(prop);
                continue;
            }

            // Field
            let init = if self.match_tok(TokenKind::Assign) {
                self.parse_expr()
            } else {
                None
            };
            self.expect(TokenKind::Semicolon, "expected ';' after field declaration");
            cls.fields.push(FieldDecl {
                span: mspan,
                visibility: mvis,
                is_static,
                is_readonly,
                ty: member_type,
                name: member_name,
                init,
            });
        }
    }

    fn parse_func_decl(&mut self, start: Span, vis: Visibility) -> Option<FuncDecl> {
        let ret = self.parse_type_ref()?;
        let name = self.expect(TokenKind::Ident, "expected function name")?.literal;
        let type_params = self.parse_type_params();
        let params = self.parse_param_list(false);
        let body = self.parse_func_body(&ret)?;
        Some(FuncDecl {
            span: start,
            visibility: vis,
            is_test: false,
            test_name: None,
            is_skip: false,
            skip_reason: None,
            return_type: ret,
            name,
            type_params,
            params,
            body,
        })
    }

    fn parse_func_body(&mut self, ret: &TypeRef) -> Option<Block> {
        if self.match_tok(TokenKind::FatArrow) {
            let sp = self.peek().span.clone();
            let expr = self.parse_expr()?;
            self.expect(TokenKind::Semicolon, "expected ';' after expression body");
            let stmt = if ret.name == "void" && ret.err_type.is_none() && ret.tuple_args.is_empty() {
                Stmt::Expr { span: sp.clone(), expr }
            } else {
                Stmt::Return { span: sp.clone(), value: Some(expr) }
            };
            return Some(Block { span: sp, stmts: vec![stmt] });
        }
        self.parse_block()
    }

    fn parse_block(&mut self) -> Option<Block> {
        let start = self.expect(TokenKind::LBrace, "expected '{'")?.span;
        let mut stmts = Vec::new();
        while !self.at_end() && !self.check(TokenKind::RBrace) {
            if let Some(st) = self.parse_stmt() {
                stmts.push(st);
            } else {
                self.synchronize();
            }
        }
        self.expect(TokenKind::RBrace, "expected '}'");
        Some(Block { span: start, stmts })
    }

    fn parse_stmt(&mut self) -> Option<Stmt> {
        let sp = self.peek().span.clone();
        match self.peek().kind {
            TokenKind::LBrace => self.parse_block().map(Stmt::Block),
            TokenKind::If => self.parse_if(),
            TokenKind::While => {
                self.advance();
                let cond = self.parse_expr()?;
                let body = self.parse_block()?;
                Some(Stmt::While { span: sp, cond, body })
            }
            TokenKind::For => self.parse_for(),
            TokenKind::Foreach => self.parse_foreach(),
            TokenKind::Return => {
                self.advance();
                let value = if self.check(TokenKind::Semicolon) {
                    None
                } else {
                    self.parse_expr()
                };
                self.expect(TokenKind::Semicolon, "expected ';' after return");
                Some(Stmt::Return { span: sp, value })
            }
            TokenKind::Fail => {
                self.advance();
                let value = self.parse_expr()?;
                self.expect(TokenKind::Semicolon, "expected ';' after fail");
                Some(Stmt::Fail { span: sp, value })
            }
            TokenKind::Defer => {
                self.advance();
                let inner = self.parse_stmt()?;
                Some(Stmt::Defer { span: sp, stmt: Box::new(inner) })
            }
            TokenKind::Break => {
                self.advance();
                self.expect(TokenKind::Semicolon, "expected ';' after break");
                Some(Stmt::Break(sp))
            }
            TokenKind::Continue => {
                self.advance();
                self.expect(TokenKind::Semicolon, "expected ';' after continue");
                Some(Stmt::Continue(sp))
            }
            TokenKind::Var => self.parse_var_decl(true),
            _ => {
                if self.looks_like_typed_var_decl() {
                    return self.parse_var_decl(true);
                }
                let expr = self.parse_expr()?;
                if matches!(
                    self.peek().kind,
                    TokenKind::Assign
                        | TokenKind::PlusEq
                        | TokenKind::MinusEq
                        | TokenKind::StarEq
                        | TokenKind::SlashEq
                        | TokenKind::PercentEq
                ) {
                    let op = self.advance().kind;
                    let value = self.parse_expr()?;
                    self.expect(TokenKind::Semicolon, "expected ';' after assignment");
                    return Some(Stmt::Assign { span: sp, target: expr, op, value });
                }
                self.expect(TokenKind::Semicolon, "expected ';' after expression");
                Some(Stmt::Expr { span: sp, expr })
            }
        }
    }

    fn looks_like_typed_var_decl(&self) -> bool {
        let mut i = self.pos;
        let kind_at = |idx: usize| self.tokens.get(idx).map(|t| t.kind).unwrap_or(TokenKind::Eof);

        if kind_at(i) == TokenKind::LParen {
            let mut depth = 1usize;
            i += 1;
            while depth > 0 && kind_at(i) != TokenKind::Eof {
                match kind_at(i) {
                    TokenKind::LParen => depth += 1,
                    TokenKind::RParen => depth -= 1,
                    _ => {}
                }
                i += 1;
            }
            if kind_at(i) == TokenKind::Question {
                i += 1;
            }
            return kind_at(i) == TokenKind::Ident;
        }
        if kind_at(i) != TokenKind::Ident {
            return false;
        }
        i += 1;
        if kind_at(i) == TokenKind::Dot && kind_at(i + 1) == TokenKind::Ident {
            i += 2;
        }
        if kind_at(i) == TokenKind::Lt {
            let mut depth = 1usize;
            i += 1;
            while depth > 0 && kind_at(i) != TokenKind::Eof {
                match kind_at(i) {
                    TokenKind::Lt => depth += 1,
                    TokenKind::Gt => depth -= 1,
                    TokenKind::Ident | TokenKind::Comma | TokenKind::Question | TokenKind::Dot => {}
                    _ => return false,
                }
                i += 1;
            }
        }
        if kind_at(i) == TokenKind::Question {
            i += 1;
        }
        if kind_at(i) == TokenKind::Bang {
            i += 1;
            if kind_at(i) != TokenKind::Ident {
                return false;
            }
            i += 1;
        }
        kind_at(i) == TokenKind::Ident
    }

    fn parse_var_decl(&mut self, expect_semi: bool) -> Option<Stmt> {
        let sp = self.peek().span.clone();
        if self.match_tok(TokenKind::Var) {
            if self.match_tok(TokenKind::LParen) {
                let mut names = Vec::new();
                while !self.at_end() && !self.check(TokenKind::RParen) {
                    names.push(self.expect(TokenKind::Ident, "expected identifier")?.literal);
                    if !self.match_tok(TokenKind::Comma) {
                        break;
                    }
                }
                self.expect(TokenKind::RParen, "expected ')'");
                self.expect(TokenKind::Assign, "expected '='");
                let init = self.parse_expr()?;
                if expect_semi {
                    self.expect(TokenKind::Semicolon, "expected ';'");
                }
                return Some(Stmt::VarDecl {
                    span: sp,
                    ty: None,
                    name: String::new(),
                    names,
                    init: Some(init),
                });
            }
            let name = self.expect(TokenKind::Ident, "expected variable name")?.literal;
            let init = if self.match_tok(TokenKind::Assign) {
                self.parse_expr()
            } else {
                None
            };
            if expect_semi {
                self.expect(TokenKind::Semicolon, "expected ';' after variable declaration");
            }
            return Some(Stmt::VarDecl {
                span: sp,
                ty: None,
                name,
                names: Vec::new(),
                init,
            });
        }
        let ty = self.parse_type_ref()?;
        let name = self.expect(TokenKind::Ident, "expected variable name")?.literal;
        let init = if self.match_tok(TokenKind::Assign) {
            self.parse_expr()
        } else {
            None
        };
        if expect_semi {
            self.expect(TokenKind::Semicolon, "expected ';' after variable declaration");
        }
        Some(Stmt::VarDecl {
            span: sp,
            ty: Some(ty),
            name,
            names: Vec::new(),
            init,
        })
    }

    fn parse_if(&mut self) -> Option<Stmt> {
        let sp = self.advance().span; // if
        let cond = self.parse_expr()?;
        let then_block = self.parse_block()?;
        let else_stmt = if self.match_tok(TokenKind::Else) {
            if self.check(TokenKind::If) {
                self.parse_if().map(Box::new)
            } else {
                self.parse_block().map(|b| Box::new(Stmt::Block(b)))
            }
        } else {
            None
        };
        Some(Stmt::If {
            span: sp,
            cond,
            then_block,
            else_stmt,
        })
    }

    fn parse_for(&mut self) -> Option<Stmt> {
        let sp = self.advance().span; // for
        let init = if self.check(TokenKind::Semicolon) {
            self.advance();
            None
        } else if self.check(TokenKind::Var) || self.looks_like_typed_var_decl() {
            self.parse_var_decl(true).map(Box::new)
        } else {
            let e = self.parse_expr()?;
            self.expect(TokenKind::Semicolon, "expected ';'");
            Some(Box::new(Stmt::Expr { span: sp.clone(), expr: e }))
        };
        let cond = if self.check(TokenKind::Semicolon) {
            None
        } else {
            self.parse_expr()
        };
        self.expect(TokenKind::Semicolon, "expected ';'");
        let post = if self.check(TokenKind::LBrace) {
            None
        } else {
            let e = self.parse_expr()?;
            if matches!(
                self.peek().kind,
                TokenKind::Assign
                    | TokenKind::PlusEq
                    | TokenKind::MinusEq
                    | TokenKind::StarEq
                    | TokenKind::SlashEq
                    | TokenKind::PercentEq
            ) {
                let op = self.advance().kind;
                let v = self.parse_expr()?;
                Some(Box::new(Stmt::Assign { span: sp.clone(), target: e, op, value: v }))
            } else {
                Some(Box::new(Stmt::Expr { span: sp.clone(), expr: e }))
            }
        };
        let body = self.parse_block()?;
        Some(Stmt::For { span: sp, init, cond, post, body })
    }

    fn parse_foreach(&mut self) -> Option<Stmt> {
        let sp = self.advance().span; // foreach
        self.match_tok(TokenKind::Var);
        let (name, names) = if self.match_tok(TokenKind::LParen) {
            let mut list = Vec::new();
            while !self.at_end() && !self.check(TokenKind::RParen) {
                let n = self.expect(TokenKind::Ident, "expected loop variable name")?.literal;
                list.push(n);
                if !self.match_tok(TokenKind::Comma) {
                    break;
                }
            }
            self.expect(TokenKind::RParen, "expected ')' after foreach destructuring variables");
            (String::new(), list)
        } else {
            let n = self.expect(TokenKind::Ident, "expected loop variable name")?.literal;
            (n, Vec::new())
        };
        self.expect(TokenKind::In, "expected 'in' in foreach");
        let iterable = self.parse_expr()?;
        let body = self.parse_block()?;
        Some(Stmt::ForEach { span: sp, name, names, iterable, body })
    }

    pub fn parse_expr(&mut self) -> Option<Expr> {
        self.parse_or()
    }

    fn parse_or(&mut self) -> Option<Expr> {
        let mut expr = self.parse_ternary()?;
        while self.match_tok(TokenKind::Or) {
            let sp = expr.span().clone();
            if self.check(TokenKind::Ident) && self.peek_at(1).kind == TokenKind::LBrace {
                let err_name = self.advance().literal;
                let handler = self.parse_block()?;
                expr = Expr::Or {
                    span: sp,
                    expr: Box::new(expr),
                    fallback: None,
                    err_name: Some(err_name),
                    handler: Some(handler),
                };
            } else {
                let fb = self.parse_ternary()?;
                expr = Expr::Or {
                    span: sp,
                    expr: Box::new(expr),
                    fallback: Some(Box::new(fb)),
                    err_name: None,
                    handler: None,
                };
            }
        }
        Some(expr)
    }

    fn parse_ternary(&mut self) -> Option<Expr> {
        let cond = self.parse_coalesce()?;
        if self.check(TokenKind::Question) && self.looks_like_ternary() {
            let sp = self.advance().span;
            let then_expr = self.parse_expr()?;
            self.expect(TokenKind::Colon, "expected ':' in ternary expression");
            let else_expr = self.parse_ternary()?;
            return Some(Expr::Ternary {
                span: sp,
                cond: Box::new(cond),
                then_expr: Box::new(then_expr),
                else_expr: Box::new(else_expr),
            });
        }
        Some(cond)
    }

    fn looks_like_ternary(&self) -> bool {
        let mut depth = 0usize;
        let mut i = self.pos + 1;
        while i < self.tokens.len() {
            match self.tokens[i].kind {
                TokenKind::LParen | TokenKind::LBracket | TokenKind::LBrace => depth += 1,
                TokenKind::RParen | TokenKind::RBracket | TokenKind::RBrace => {
                    if depth == 0 {
                        return false;
                    }
                    depth -= 1;
                }
                TokenKind::Colon if depth == 0 => return true,
                TokenKind::Semicolon | TokenKind::Comma if depth == 0 => return false,
                TokenKind::Eof => return false,
                _ => {}
            }
            i += 1;
        }
        false
    }

    fn parse_coalesce(&mut self) -> Option<Expr> {
        let mut left = self.parse_binary(1)?;
        while self.match_tok(TokenKind::Coalesce) {
            let sp = left.span().clone();
            let right = self.parse_binary(1)?;
            left = Expr::Binary {
                span: sp,
                left: Box::new(left),
                op: TokenKind::Coalesce,
                right: Box::new(right),
            };
        }
        Some(left)
    }

    fn parse_binary(&mut self, min_prec: u8) -> Option<Expr> {
        let mut left = self.parse_unary()?;
        loop {
            if self.peek().kind == TokenKind::Is && 4 >= min_prec {
                let sp = self.advance().span;
                let ty = self.parse_type_ref()?;
                let bind = if self.check(TokenKind::Ident)
                    && !matches!(self.peek().literal.as_str(), "and" | "or")
                {
                    Some(self.advance().literal)
                } else {
                    None
                };
                left = Expr::IsCheck {
                    span: sp,
                    expr: Box::new(left),
                    ty,
                    bind,
                };
                continue;
            }
            if self.peek().kind == TokenKind::DotDot && 2 >= min_prec {
                let sp = self.advance().span;
                let end = self.parse_binary(3)?;
                left = Expr::Range {
                    span: sp,
                    start: Box::new(left),
                    end: Box::new(end),
                };
                continue;
            }
            let prec = match self.peek().kind {
                TokenKind::OrOp => 1,
                TokenKind::And => 2,
                TokenKind::Eq | TokenKind::Neq => 3,
                TokenKind::Lt | TokenKind::Lte | TokenKind::Gt | TokenKind::Gte => 4,
                TokenKind::Plus | TokenKind::Minus => 6,
                TokenKind::Star | TokenKind::Slash | TokenKind::Percent => 7,
                _ => 0,
            };
            if prec == 0 || prec < min_prec {
                break;
            }
            let op = self.advance().kind;
            let sp = left.span().clone();
            let right = self.parse_binary(prec + 1)?;
            left = Expr::Binary {
                span: sp,
                left: Box::new(left),
                op,
                right: Box::new(right),
            };
        }
        Some(left)
    }

    fn parse_unary(&mut self) -> Option<Expr> {
        let sp = self.peek().span.clone();
        match self.peek().kind {
            TokenKind::Bang | TokenKind::Minus => {
                let op = self.advance().kind;
                let expr = self.parse_unary()?;
                Some(Expr::Unary { span: sp, op, expr: Box::new(expr) })
            }
            TokenKind::PlusPlus | TokenKind::MinusMinus => {
                let op = self.advance().kind;
                let target = self.parse_unary()?;
                Some(Expr::IncDec { span: sp, op, target: Box::new(target), prefix: true })
            }
            _ => self.parse_postfix(),
        }
    }

    fn parse_postfix(&mut self) -> Option<Expr> {
        let mut expr = self.parse_primary()?;
        loop {
            let sp = self.peek().span.clone();
            match self.peek().kind {
                TokenKind::Dot => {
                    self.advance();
                    let name = self.expect(TokenKind::Ident, "expected member name")?.literal;
                    expr = Expr::Member { span: sp, object: Box::new(expr), name, safe: false };
                }
                TokenKind::SafeDot => {
                    self.advance();
                    let name = self.expect(TokenKind::Ident, "expected member name")?.literal;
                    expr = Expr::Member { span: sp, object: Box::new(expr), name, safe: true };
                }
                TokenKind::LBracket => {
                    self.advance();
                    if self.match_tok(TokenKind::DotDot) {
                        let end = if self.check(TokenKind::RBracket) {
                            None
                        } else {
                            self.parse_expr().map(Box::new)
                        };
                        self.expect(TokenKind::RBracket, "expected ']'");
                        expr = Expr::Slice { span: sp, object: Box::new(expr), start: None, end };
                    } else {
                        let first = self.parse_expr()?;
                        if let Expr::Range { start, end, .. } = first {
                            self.expect(TokenKind::RBracket, "expected ']'");
                            expr = Expr::Slice {
                                span: sp,
                                object: Box::new(expr),
                                start: Some(start),
                                end: Some(end),
                            };
                        } else if self.match_tok(TokenKind::DotDot) {
                            let end = if self.check(TokenKind::RBracket) {
                                None
                            } else {
                                self.parse_expr().map(Box::new)
                            };
                            self.expect(TokenKind::RBracket, "expected ']'");
                            expr = Expr::Slice {
                                span: sp,
                                object: Box::new(expr),
                                start: Some(Box::new(first)),
                                end,
                            };
                        } else {
                            self.expect(TokenKind::RBracket, "expected ']'");
                            expr = Expr::Index {
                                span: sp,
                                object: Box::new(expr),
                                index: Box::new(first),
                            };
                        }
                    }
                }
                TokenKind::Lt if self.looks_like_call_type_args() => {
                    let mut type_args = Vec::new();
                    self.advance(); // '<'
                    while !self.at_end() && !self.check(TokenKind::Gt) {
                        type_args.push(self.parse_type_ref()?);
                        if !self.match_tok(TokenKind::Comma) {
                            break;
                        }
                    }
                    self.expect(TokenKind::Gt, "expected '>'");
                    let args = self.parse_call_args();
                    expr = Expr::Call { span: sp, callee: Box::new(expr), type_args, args };
                }
                TokenKind::LParen => {
                    let args = self.parse_call_args();
                    expr = Expr::Call { span: sp, callee: Box::new(expr), type_args: Vec::new(), args };
                }
                TokenKind::Question if !self.looks_like_ternary() => {
                    self.advance();
                    expr = Expr::Propagate { span: sp, expr: Box::new(expr) };
                }
                TokenKind::PlusPlus | TokenKind::MinusMinus => {
                    let op = self.advance().kind;
                    expr = Expr::IncDec { span: sp, op, target: Box::new(expr), prefix: false };
                }
                _ => break,
            }
        }
        Some(expr)
    }

    fn looks_like_call_type_args(&self) -> bool {
        let mut depth = 0usize;
        let mut i = self.pos;
        while i < self.tokens.len() {
            match self.tokens[i].kind {
                TokenKind::Lt => depth += 1,
                TokenKind::Gt => {
                    depth -= 1;
                    if depth == 0 {
                        return self.tokens.get(i + 1).map(|t| t.kind) == Some(TokenKind::LParen);
                    }
                }
                TokenKind::Ident | TokenKind::Comma | TokenKind::Question | TokenKind::Dot => {}
                _ => return false,
            }
            i += 1;
        }
        false
    }

    fn parse_call_args(&mut self) -> Vec<CallArg> {
        let mut args = Vec::new();
        if self.expect(TokenKind::LParen, "expected '('").is_none() {
            return args;
        }
        while !self.at_end() && !self.check(TokenKind::RParen) {
            let name = if self.check(TokenKind::Ident) && self.peek_at(1).kind == TokenKind::Colon {
                let n = self.advance().literal;
                self.advance(); // ':'
                Some(n)
            } else {
                None
            };
            if let Some(value) = self.parse_expr() {
                args.push(CallArg { name, value });
            }
            if !self.match_tok(TokenKind::Comma) {
                break;
            }
        }
        self.expect(TokenKind::RParen, "expected ')'");
        args
    }

    fn parse_primary(&mut self) -> Option<Expr> {
        let tok = self.peek().clone();
        let sp = tok.span.clone();
        match tok.kind {
            TokenKind::Int => {
                self.advance();
                let value = tok.literal.parse::<i64>().unwrap_or(0);
                Some(Expr::Int { span: sp, value })
            }
            TokenKind::Float => {
                self.advance();
                let value = tok.literal.parse::<f64>().unwrap_or(0.0);
                Some(Expr::Float { span: sp, value })
            }
            TokenKind::String => {
                self.advance();
                Some(Expr::String { span: sp, value: tok.literal })
            }
            TokenKind::Char => {
                self.advance();
                let value = tok.literal.chars().next().unwrap_or('\0');
                Some(Expr::Char { span: sp, value })
            }
            TokenKind::True => {
                self.advance();
                Some(Expr::Bool { span: sp, value: true })
            }
            TokenKind::False => {
                self.advance();
                Some(Expr::Bool { span: sp, value: false })
            }
            TokenKind::Null => {
                self.advance();
                Some(Expr::Null(sp))
            }
            TokenKind::This => {
                self.advance();
                Some(Expr::This(sp))
            }
            TokenKind::Base => {
                self.advance();
                Some(Expr::Base(sp))
            }
            TokenKind::InterpBegin => self.parse_interp_string(),
            TokenKind::New => {
                self.advance();
                let ty = self.parse_type_ref()?;
                let args = self.parse_call_args();
                Some(Expr::New { span: sp, ty, args })
            }
            TokenKind::Spawn => self.parse_spawn(),
            TokenKind::Match => self.parse_match(),
            TokenKind::LBracket => {
                self.advance();
                let mut elements = Vec::new();
                while !self.at_end() && !self.check(TokenKind::RBracket) {
                    elements.push(self.parse_expr()?);
                    if !self.match_tok(TokenKind::Comma) {
                        break;
                    }
                }
                self.expect(TokenKind::RBracket, "expected ']'");
                Some(Expr::List { span: sp, elements })
            }
            TokenKind::LBrace => {
                self.advance();
                let mut entries = Vec::new();
                while !self.at_end() && !self.check(TokenKind::RBrace) {
                    let k = self.parse_expr()?;
                    self.expect(TokenKind::Colon, "expected ':' in map literal");
                    let v = self.parse_expr()?;
                    entries.push((k, v));
                    if !self.match_tok(TokenKind::Comma) {
                        break;
                    }
                }
                self.expect(TokenKind::RBrace, "expected '}'");
                Some(Expr::Map { span: sp, entries })
            }
            TokenKind::Ident => {
                if self.peek_at(1).kind == TokenKind::FatArrow {
                    let name = self.advance().literal;
                    self.advance(); // '=>'
                    let param = Param {
                        span: sp.clone(),
                        is_this: false,
                        visibility: None,
                        ty: TypeRef {
                            span: sp.clone(),
                            module: None,
                            name: String::new(),
                            type_args: Vec::new(),
                            tuple_args: Vec::new(),
                            nullable: false,
                            err_type: None,
                        },
                        name,
                        default: None,
                    };
                    return self.parse_lambda_body(sp, vec![param]);
                }
                self.advance();
                Some(Expr::Ident { span: sp, name: tok.literal })
            }
            TokenKind::LParen => {
                if self.looks_like_lambda_params() {
                    let params = self.parse_lambda_params();
                    self.expect(TokenKind::FatArrow, "expected '=>' in lambda");
                    return self.parse_lambda_body(sp, params);
                }
                self.advance(); // '('
                let first = self.parse_expr()?;
                if self.match_tok(TokenKind::Comma) {
                    let mut elements = vec![first];
                    while !self.at_end() && !self.check(TokenKind::RParen) {
                        elements.push(self.parse_expr()?);
                        if !self.match_tok(TokenKind::Comma) {
                            break;
                        }
                    }
                    self.expect(TokenKind::RParen, "expected ')'");
                    return Some(Expr::Tuple { span: sp, elements });
                }
                self.expect(TokenKind::RParen, "expected ')'");
                Some(first)
            }
            _ => {
                self.add_error(sp, format!("unexpected token '{}'", tok.literal));
                self.advance();
                None
            }
        }
    }

    fn looks_like_lambda_params(&self) -> bool {
        let mut depth = 0usize;
        let mut i = self.pos;
        while i < self.tokens.len() {
            match self.tokens[i].kind {
                TokenKind::LParen => depth += 1,
                TokenKind::RParen => {
                    depth -= 1;
                    if depth == 0 {
                        return self.tokens.get(i + 1).map(|t| t.kind) == Some(TokenKind::FatArrow);
                    }
                }
                TokenKind::Eof => return false,
                _ => {}
            }
            i += 1;
        }
        false
    }

    fn parse_lambda_params(&mut self) -> Vec<Param> {
        let mut params = Vec::new();
        self.advance(); // '('
        while !self.at_end() && !self.check(TokenKind::RParen) {
            let sp = self.peek().span.clone();
            if self.check(TokenKind::Ident)
                && matches!(self.peek_at(1).kind, TokenKind::Comma | TokenKind::RParen)
            {
                let name = self.advance().literal;
                params.push(Param {
                    span: sp.clone(),
                    is_this: false,
                    visibility: None,
                    ty: TypeRef {
                        span: sp,
                        module: None,
                        name: String::new(),
                        type_args: Vec::new(),
                        tuple_args: Vec::new(),
                        nullable: false,
                        err_type: None,
                    },
                    name,
                    default: None,
                });
            } else if let Some(ty) = self.parse_type_ref() {
                if let Some(name) = self.expect(TokenKind::Ident, "expected lambda parameter name") {
                    params.push(Param {
                        span: sp,
                        is_this: false,
                        visibility: None,
                        ty,
                        name: name.literal,
                        default: None,
                    });
                }
            }
            if !self.match_tok(TokenKind::Comma) {
                break;
            }
        }
        self.expect(TokenKind::RParen, "expected ')'");
        params
    }

    fn parse_lambda_body(&mut self, sp: Span, params: Vec<Param>) -> Option<Expr> {
        if self.check(TokenKind::LBrace) {
            let body = self.parse_block()?;
            Some(Expr::Lambda { span: sp, params, expr: None, body: Some(body) })
        } else {
            let expr = self.parse_expr()?;
            Some(Expr::Lambda { span: sp, params, expr: Some(Box::new(expr)), body: None })
        }
    }

    fn parse_interp_string(&mut self) -> Option<Expr> {
        let sp = self.advance().span; // $"
        let mut parts = Vec::new();
        while !self.at_end() && !self.check(TokenKind::InterpEnd) {
            if self.check(TokenKind::InterpText) {
                parts.push(InterpPart::Text(self.advance().literal));
            } else if self.match_tok(TokenKind::LBrace) {
                parts.push(InterpPart::Expr(self.parse_expr()?));
                self.expect(TokenKind::RBrace, "expected '}' in interpolated string");
            } else {
                break;
            }
        }
        self.expect(TokenKind::InterpEnd, "expected closing '\"' for interpolated string");
        Some(Expr::InterpString { span: sp, parts })
    }

    fn parse_spawn(&mut self) -> Option<Expr> {
        let sp = self.advance().span; // spawn
        if self.check(TokenKind::LBrace) {
            let body = self.parse_block()?;
            Some(Expr::Spawn { span: sp, expr: None, body: Some(body) })
        } else {
            let expr = self.parse_expr()?;
            Some(Expr::Spawn { span: sp, expr: Some(Box::new(expr)), body: None })
        }
    }

    fn parse_match(&mut self) -> Option<Expr> {
        let sp = self.advance().span; // match
        let subject = self.parse_expr()?;
        self.expect(TokenKind::LBrace, "expected '{' in match expression")?;
        let mut arms = Vec::new();
        while !self.at_end() && !self.check(TokenKind::RBrace) {
            let arm_sp = self.peek().span.clone();
            let is_wildcard = if self.check(TokenKind::Ident) && self.peek().literal == "_" {
                self.advance();
                true
            } else {
                false
            };
            let mut patterns = Vec::new();
            if !is_wildcard {
                loop {
                    patterns.push(self.parse_expr()?);
                    if !self.match_tok(TokenKind::Comma) {
                        break;
                    }
                }
            }
            let guard = if self.match_tok(TokenKind::When) {
                self.parse_expr()
            } else {
                None
            };
            self.expect(TokenKind::FatArrow, "expected '=>' in match arm");
            let (expr, block) = if self.check(TokenKind::LBrace) {
                (None, self.parse_block())
            } else {
                (self.parse_expr(), None)
            };
            self.match_tok(TokenKind::Comma);
            arms.push(MatchArm {
                span: arm_sp,
                is_wildcard,
                patterns,
                guard,
                expr,
                block,
            });
        }
        self.expect(TokenKind::RBrace, "expected '}' to close match");
        Some(Expr::Match {
            span: sp,
            subject: Box::new(subject),
            arms,
        })
    }
}
