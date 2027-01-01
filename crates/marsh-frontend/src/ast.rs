use crate::token::{Span, TokenKind};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Visibility {
    Private,
    Protected,
    Public,
}

#[derive(Debug, Clone)]
pub struct File {
    pub path: String,
    pub imports: Vec<ImportDecl>,
    pub decls: Vec<Decl>,
}

#[derive(Debug, Clone)]
pub struct ImportDecl {
    pub span: Span,
    pub path: Vec<String>,
    pub alias: Option<String>,
}

#[derive(Debug, Clone)]
pub struct TypeRef {
    pub span: Span,
    pub module: Option<String>,
    pub name: String,
    pub type_args: Vec<TypeRef>,
    pub tuple_args: Vec<TypeRef>,
    pub nullable: bool,
    pub err_type: Option<Box<TypeRef>>,
}

#[derive(Debug, Clone)]
pub struct Param {
    pub span: Span,
    pub is_this: bool,
    pub visibility: Option<Visibility>,
    pub ty: TypeRef,
    pub name: String,
    pub default: Option<Expr>,
}

#[derive(Debug, Clone)]
pub enum Decl {
    Enum(EnumDecl),
    Interface(InterfaceDecl),
    Class(ClassDecl),
    Func(FuncDecl),
}

#[derive(Debug, Clone)]
pub struct EnumDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub is_error: bool,
    pub name: String,
    pub variants: Vec<String>,
}

#[derive(Debug, Clone)]
pub struct InterfaceMethod {
    pub span: Span,
    pub return_type: TypeRef,
    pub name: String,
    pub params: Vec<Param>,
}

#[derive(Debug, Clone)]
pub struct InterfaceDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub name: String,
    pub type_params: Vec<String>,
    pub bases: Vec<TypeRef>,
    pub methods: Vec<InterfaceMethod>,
}

#[derive(Debug, Clone)]
pub struct FieldDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub is_static: bool,
    pub is_readonly: bool,
    pub ty: TypeRef,
    pub name: String,
    pub init: Option<Expr>,
}

#[derive(Debug, Clone)]
pub struct PropertyDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub ty: TypeRef,
    pub name: String,
    pub has_get: bool,
    pub get_vis: Visibility,
    pub has_set: bool,
    pub set_vis: Visibility,
    pub init: Option<Expr>,
    pub computed: Option<Expr>,
}

#[derive(Debug, Clone)]
pub struct MethodDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub is_static: bool,
    pub is_abstract: bool,
    pub is_virtual: bool,
    pub is_override: bool,
    pub is_extern: bool,
    pub native_name: Option<String>,
    pub return_type: TypeRef,
    pub name: String,
    pub type_params: Vec<String>,
    pub params: Vec<Param>,
    pub body: Option<Block>,
}

#[derive(Debug, Clone)]
pub struct ClassDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub is_abstract: bool,
    pub is_record: bool,
    pub name: String,
    pub type_params: Vec<String>,
    pub primary_params: Vec<Param>,
    pub bases: Vec<TypeRef>,
    pub base_args: Vec<Expr>,
    pub fields: Vec<FieldDecl>,
    pub properties: Vec<PropertyDecl>,
    pub methods: Vec<MethodDecl>,
}

#[derive(Debug, Clone)]
pub struct FuncDecl {
    pub span: Span,
    pub visibility: Visibility,
    pub is_test: bool,
    pub test_name: Option<String>,
    pub is_skip: bool,
    pub skip_reason: Option<String>,
    pub return_type: TypeRef,
    pub name: String,
    pub type_params: Vec<String>,
    pub params: Vec<Param>,
    pub body: Block,
}

#[derive(Debug, Clone)]
pub struct Block {
    pub span: Span,
    pub stmts: Vec<Stmt>,
}

#[derive(Debug, Clone)]
pub enum Stmt {
    Block(Block),
    VarDecl {
        span: Span,
        ty: Option<TypeRef>,
        name: String,
        names: Vec<String>,
        init: Option<Expr>,
    },
    Assign {
        span: Span,
        target: Expr,
        op: TokenKind,
        value: Expr,
    },
    Expr {
        span: Span,
        expr: Expr,
    },
    If {
        span: Span,
        cond: Expr,
        then_block: Block,
        else_stmt: Option<Box<Stmt>>,
    },
    While {
        span: Span,
        cond: Expr,
        body: Block,
    },
    For {
        span: Span,
        init: Option<Box<Stmt>>,
        cond: Option<Expr>,
        post: Option<Box<Stmt>>,
        body: Block,
    },
    ForEach {
        span: Span,
        name: String,
        names: Vec<String>,
        iterable: Expr,
        body: Block,
    },
    Return {
        span: Span,
        value: Option<Expr>,
    },
    Fail {
        span: Span,
        value: Expr,
    },
    Defer {
        span: Span,
        stmt: Box<Stmt>,
    },
    Break(Span),
    Continue(Span),
}

#[derive(Debug, Clone)]
pub enum InterpPart {
    Text(String),
    Expr(Expr),
}

#[derive(Debug, Clone)]
pub struct MatchArm {
    pub span: Span,
    pub is_wildcard: bool,
    pub patterns: Vec<Expr>,
    pub guard: Option<Expr>,
    pub expr: Option<Expr>,
    pub block: Option<Block>,
}

#[derive(Debug, Clone)]
pub struct CallArg {
    pub name: Option<String>,
    pub value: Expr,
}

#[derive(Debug, Clone)]
pub enum Expr {
    Int { span: Span, value: i64 },
    Float { span: Span, value: f64 },
    String { span: Span, value: String },
    Char { span: Span, value: char },
    Bool { span: Span, value: bool },
    Null(Span),
    This(Span),
    Base(Span),
    Ident { span: Span, name: String },
    InterpString { span: Span, parts: Vec<InterpPart> },
    List { span: Span, elements: Vec<Expr> },
    Map { span: Span, entries: Vec<(Expr, Expr)> },
    Tuple { span: Span, elements: Vec<Expr> },
    Unary { span: Span, op: TokenKind, expr: Box<Expr> },
    IncDec { span: Span, op: TokenKind, target: Box<Expr>, prefix: bool },
    Binary { span: Span, left: Box<Expr>, op: TokenKind, right: Box<Expr> },
    Range { span: Span, start: Box<Expr>, end: Box<Expr> },
    IsCheck { span: Span, expr: Box<Expr>, ty: TypeRef, bind: Option<String> },
    Ternary { span: Span, cond: Box<Expr>, then_expr: Box<Expr>, else_expr: Box<Expr> },
    Member { span: Span, object: Box<Expr>, name: String, safe: bool },
    Index { span: Span, object: Box<Expr>, index: Box<Expr> },
    Slice { span: Span, object: Box<Expr>, start: Option<Box<Expr>>, end: Option<Box<Expr>> },
    Call { span: Span, callee: Box<Expr>, type_args: Vec<TypeRef>, args: Vec<CallArg> },
    New { span: Span, ty: TypeRef, args: Vec<CallArg> },
    Lambda { span: Span, params: Vec<Param>, expr: Option<Box<Expr>>, body: Option<Block> },
    Spawn { span: Span, expr: Option<Box<Expr>>, body: Option<Block> },
    Propagate { span: Span, expr: Box<Expr> },
    Or {
        span: Span,
        expr: Box<Expr>,
        fallback: Option<Box<Expr>>,
        err_name: Option<String>,
        handler: Option<Block>,
    },
    Match { span: Span, subject: Box<Expr>, arms: Vec<MatchArm> },
}

impl Expr {
    pub fn span(&self) -> &Span {
        match self {
            Expr::Int { span, .. }
            | Expr::Float { span, .. }
            | Expr::String { span, .. }
            | Expr::Char { span, .. }
            | Expr::Bool { span, .. }
            | Expr::Null(span)
            | Expr::This(span)
            | Expr::Base(span)
            | Expr::Ident { span, .. }
            | Expr::InterpString { span, .. }
            | Expr::List { span, .. }
            | Expr::Map { span, .. }
            | Expr::Tuple { span, .. }
            | Expr::Unary { span, .. }
            | Expr::IncDec { span, .. }
            | Expr::Binary { span, .. }
            | Expr::Range { span, .. }
            | Expr::IsCheck { span, .. }
            | Expr::Ternary { span, .. }
            | Expr::Member { span, .. }
            | Expr::Index { span, .. }
            | Expr::Slice { span, .. }
            | Expr::Call { span, .. }
            | Expr::New { span, .. }
            | Expr::Lambda { span, .. }
            | Expr::Spawn { span, .. }
            | Expr::Propagate { span, .. }
            | Expr::Or { span, .. }
            | Expr::Match { span, .. } => span,
        }
    }
}
