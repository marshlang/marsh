use std::collections::HashMap;
use std::fmt;

use marsh_frontend::ast::Visibility;
use marsh_frontend::{Span, TokenKind};

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Type {
    Invalid,
    Void,
    Int,
    Float,
    Bool,
    Char,
    String,
    Any,
    Null,
    Enum(String),
    ErrorEnum(String),
    Interface(String),
    Class(String),
    List(Box<Type>),
    Map(Box<Type>, Box<Type>),
    Tuple(Vec<Type>),
    Nullable(Box<Type>),
    ErrorUnion { value: Box<Type>, err: Box<Type> },
    Func { params: Vec<Type>, ret: Box<Type> },
    Task(Box<Type>),
    Chan(Box<Type>),
}

impl Type {
    pub fn is_numeric(&self) -> bool {
        matches!(self, Type::Int | Type::Float)
    }

    pub fn is_invalid(&self) -> bool {
        matches!(self, Type::Invalid)
    }

    pub fn is_error_union(&self) -> bool {
        matches!(self, Type::ErrorUnion { .. })
    }
}

impl fmt::Display for Type {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Type::Invalid => write!(f, "<invalid>"),
            Type::Void => write!(f, "void"),
            Type::Int => write!(f, "int"),
            Type::Float => write!(f, "float"),
            Type::Bool => write!(f, "bool"),
            Type::Char => write!(f, "char"),
            Type::String => write!(f, "string"),
            Type::Any => write!(f, "any"),
            Type::Null => write!(f, "null"),
            Type::Enum(n) | Type::ErrorEnum(n) | Type::Interface(n) | Type::Class(n) => {
                write!(f, "{}", n)
            }
            Type::List(e) => write!(f, "List<{}>", e),
            Type::Map(k, v) => write!(f, "Map<{}, {}>", k, v),
            Type::Tuple(elems) => {
                let parts: Vec<String> = elems.iter().map(|t| t.to_string()).collect();
                write!(f, "({})", parts.join(", "))
            }
            Type::Nullable(e) => write!(f, "{}?", e),
            Type::ErrorUnion { value, err } => write!(f, "{}!{}", value, err),
            Type::Func { params, ret } => {
                let mut parts: Vec<String> = params.iter().map(|t| t.to_string()).collect();
                parts.push(ret.to_string());
                write!(f, "Func<{}>", parts.join(", "))
            }
            Type::Task(e) => write!(f, "Task<{}>", e),
            Type::Chan(e) => write!(f, "Chan<{}>", e),
        }
    }
}

#[derive(Debug, Clone)]
pub struct Param {
    pub name: String,
    pub ty: Type,
    pub is_this: bool,
}

#[derive(Debug, Clone)]
pub struct EnumDef {
    pub name: String,
    pub visibility: Visibility,
    pub is_error: bool,
    pub variants: HashMap<String, usize>,
    pub order: Vec<String>,
}

#[derive(Debug, Clone)]
pub struct MethodSig {
    pub name: String,
    pub params: Vec<Param>,
    pub return_type: Type,
}

#[derive(Debug, Clone)]
pub struct InterfaceDef {
    pub name: String,
    pub visibility: Visibility,
    pub methods: HashMap<String, MethodSig>,
}

#[derive(Debug, Clone)]
pub struct FieldDef {
    pub name: String,
    pub owner: String,
    pub ty: Type,
    pub visibility: Visibility,
    pub is_static: bool,
    pub is_readonly: bool,
    pub init: Option<Expr>,
}

#[derive(Debug, Clone)]
pub struct MethodDef {
    pub name: String,
    pub owner: String,
    pub visibility: Visibility,
    pub is_static: bool,
    pub is_abstract: bool,
    pub is_virtual: bool,
    pub is_override: bool,
    pub is_extern: bool,
    pub native_name: Option<String>,
    pub params: Vec<Param>,
    pub return_type: Type,
    pub body: Option<Block>,
}

#[derive(Debug, Clone)]
pub struct ClassDef {
    pub name: String,
    pub visibility: Visibility,
    pub is_abstract: bool,
    pub is_record: bool,
    pub base: Option<String>,
    pub interfaces: Vec<String>,
    pub fields: Vec<FieldDef>,
    pub methods: Vec<MethodDef>,
}

#[derive(Debug, Clone)]
pub struct FuncDef {
    pub name: String,
    pub module: String,
    pub visibility: Visibility,
    pub is_test: bool,
    pub test_name: Option<String>,
    pub is_skip: bool,
    pub skip_reason: Option<String>,
    pub params: Vec<Param>,
    pub return_type: Type,
    pub body: Block,
}

#[derive(Debug, Clone, Default)]
pub struct Program {
    pub enums: HashMap<String, EnumDef>,
    pub interfaces: HashMap<String, InterfaceDef>,
    pub classes: HashMap<String, ClassDef>,
    pub class_order: Vec<String>,
    pub functions: HashMap<String, FuncDef>,
    pub func_order: Vec<String>,
}

#[derive(Debug, Clone)]
pub struct Block {
    pub stmts: Vec<Stmt>,
}

#[derive(Debug, Clone)]
pub enum Stmt {
    Block(Block),
    VarDecl {
        name: String,
        names: Vec<String>,
        ty: Type,
        init: Option<Expr>,
    },
    Assign {
        target: Expr,
        op: TokenKind,
        value: Expr,
    },
    Expr(Expr),
    If {
        cond: Expr,
        then_block: Block,
        else_stmt: Option<Box<Stmt>>,
    },
    While {
        cond: Expr,
        body: Block,
    },
    For {
        init: Option<Box<Stmt>>,
        cond: Option<Expr>,
        post: Option<Box<Stmt>>,
        body: Block,
    },
    ForEach {
        name: String,
        names: Vec<String>,
        elem_type: Type,
        iterable: Option<Expr>,
        range_start: Option<Expr>,
        range_end: Option<Expr>,
        body: Block,
    },
    Return(Option<Expr>),
    Fail(Expr),
    Defer(Box<Stmt>),
    Break,
    Continue,
}

#[derive(Debug, Clone)]
pub enum InterpPart {
    Text(String),
    Expr(Expr),
}

#[derive(Debug, Clone)]
pub struct MatchArm {
    pub is_wildcard: bool,
    pub patterns: Vec<Expr>,
    pub guard: Option<Expr>,
    pub expr: Option<Expr>,
    pub block: Option<Block>,
}

#[derive(Debug, Clone)]
pub struct Expr {
    pub span: Span,
    pub ty: Type,
    pub kind: ExprKind,
}

#[derive(Debug, Clone)]
pub enum ExprKind {
    Int(i64),
    Float(f64),
    String(String),
    Char(char),
    Bool(bool),
    Null,
    This,
    VarRef(String),
    EnumVariant {
        enum_name: String,
        variant: String,
        ordinal: usize,
    },
    FieldRef {
        object: Option<Box<Expr>>,
        owner: String,
        name: String,
        safe: bool,
    },
    StaticFieldRef {
        owner: String,
        name: String,
    },
    InterpString(Vec<InterpPart>),
    List(Vec<Expr>),
    Map(Vec<(Expr, Expr)>),
    Tuple(Vec<Expr>),
    Unary {
        op: TokenKind,
        expr: Box<Expr>,
    },
    IncDec {
        op: TokenKind,
        target: Box<Expr>,
        prefix: bool,
    },
    Binary {
        left: Box<Expr>,
        op: TokenKind,
        right: Box<Expr>,
    },
    Ternary {
        cond: Box<Expr>,
        then_expr: Box<Expr>,
        else_expr: Box<Expr>,
    },
    Index {
        object: Box<Expr>,
        index: Box<Expr>,
    },
    Slice {
        object: Box<Expr>,
        start: Option<Box<Expr>>,
        end: Option<Box<Expr>>,
    },
    Call {
        func_name: Option<String>,
        is_native: bool,
        indirect: bool,
        callee: Option<Box<Expr>>,
        receiver: Option<Box<Expr>>,
        method: Option<String>,
        safe: bool,
        args: Vec<Expr>,
    },
    Lambda {
        params: Vec<Param>,
        captures: Vec<String>,
        expr: Option<Box<Expr>>,
        body: Option<Block>,
    },
    Spawn {
        captures: Vec<String>,
        expr: Option<Box<Expr>>,
        body: Option<Block>,
    },
    New {
        class_name: String,
        args: Vec<Expr>,
    },
    Propagate(Box<Expr>),
    Or {
        expr: Box<Expr>,
        fallback: Option<Box<Expr>>,
        err_name: Option<String>,
        handler: Option<Block>,
    },
    Match {
        subject: Box<Expr>,
        arms: Vec<MatchArm>,
    },
    IsCheck {
        expr: Box<Expr>,
        type_name: String,
        bind: Option<String>,
    },
}
