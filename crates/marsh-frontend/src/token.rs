use std::fmt;

/// Source location with 1-based line and column and 0-based byte offset.
#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct Span {
    pub file: String,
    pub line: usize,
    pub col: usize,
    pub offset: usize,
}

impl Span {
    pub fn new(file: impl Into<String>, line: usize, col: usize, offset: usize) -> Self {
        Self {
            file: file.into(),
            line,
            col,
            offset,
        }
    }
}

impl fmt::Display for Span {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        if self.file.is_empty() {
            write!(f, "{}:{}", self.line, self.col)
        } else {
            write!(f, "{}:{}:{}", self.file, self.line, self.col)
        }
    }
}

/// Lexical token kinds matching the Go reference implementation.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum TokenKind {
    Illegal,
    Eof,

    // Identifiers and literals.
    Ident,
    Int,
    Float,
    String,
    Char,

    // Interpolated string tokens: $"text {expr} more"
    InterpBegin,
    InterpText,
    InterpEnd,

    // Keywords.
    Pub,
    Priv,
    Prot,
    Class,
    Record,
    Interface,
    Enum,
    Abstract,
    Virtual,
    Override,
    Static,
    Readonly,
    Extern,
    New,
    Var,
    If,
    Else,
    While,
    For,
    Foreach,
    In,
    Is,
    Match,
    When,
    Return,
    Fail,
    Defer,
    Spawn,
    Or,
    Use,
    As,
    True,
    False,
    Null,
    This,
    Base,
    Break,
    Continue,

    // Operators.
    Plus,
    Minus,
    PlusPlus,
    MinusMinus,
    Star,
    Slash,
    Percent,
    Assign,
    FatArrow,
    PlusEq,
    MinusEq,
    StarEq,
    SlashEq,
    PercentEq,
    Eq,
    Neq,
    Lt,
    Lte,
    Gt,
    Gte,
    And,
    OrOp,
    Bang,
    Question,
    Coalesce,
    SafeDot,

    // Delimiters.
    Colon,
    Semicolon,
    Comma,
    Dot,
    DotDot,
    At,
    LParen,
    RParen,
    LBrace,
    RBrace,
    LBracket,
    RBracket,
}

impl TokenKind {
    pub fn lookup_ident(ident: &str) -> TokenKind {
        match ident {
            "pub" => TokenKind::Pub,
            "priv" => TokenKind::Priv,
            "prot" => TokenKind::Prot,
            "class" => TokenKind::Class,
            "record" => TokenKind::Record,
            "interface" => TokenKind::Interface,
            "enum" => TokenKind::Enum,
            "abstract" => TokenKind::Abstract,
            "virtual" => TokenKind::Virtual,
            "override" => TokenKind::Override,
            "static" => TokenKind::Static,
            "readonly" => TokenKind::Readonly,
            "extern" => TokenKind::Extern,
            "new" => TokenKind::New,
            "var" => TokenKind::Var,
            "if" => TokenKind::If,
            "else" => TokenKind::Else,
            "while" => TokenKind::While,
            "for" => TokenKind::For,
            "foreach" => TokenKind::Foreach,
            "in" => TokenKind::In,
            "is" => TokenKind::Is,
            "match" => TokenKind::Match,
            "when" => TokenKind::When,
            "return" => TokenKind::Return,
            "fail" => TokenKind::Fail,
            "defer" => TokenKind::Defer,
            "spawn" => TokenKind::Spawn,
            "or" => TokenKind::Or,
            "use" => TokenKind::Use,
            "as" => TokenKind::As,
            "true" => TokenKind::True,
            "false" => TokenKind::False,
            "null" => TokenKind::Null,
            "this" => TokenKind::This,
            "base" => TokenKind::Base,
            "break" => TokenKind::Break,
            "continue" => TokenKind::Continue,
            _ => TokenKind::Ident,
        }
    }

    pub fn is_keyword(self) -> bool {
        matches!(
            self,
            TokenKind::Pub
                | TokenKind::Priv
                | TokenKind::Prot
                | TokenKind::Class
                | TokenKind::Record
                | TokenKind::Interface
                | TokenKind::Enum
                | TokenKind::Abstract
                | TokenKind::Virtual
                | TokenKind::Override
                | TokenKind::Static
                | TokenKind::Readonly
                | TokenKind::Extern
                | TokenKind::New
                | TokenKind::Var
                | TokenKind::If
                | TokenKind::Else
                | TokenKind::While
                | TokenKind::For
                | TokenKind::Foreach
                | TokenKind::In
                | TokenKind::Is
                | TokenKind::Match
                | TokenKind::When
                | TokenKind::Return
                | TokenKind::Fail
                | TokenKind::Defer
                | TokenKind::Spawn
                | TokenKind::Or
                | TokenKind::Use
                | TokenKind::As
                | TokenKind::True
                | TokenKind::False
                | TokenKind::Null
                | TokenKind::This
                | TokenKind::Base
                | TokenKind::Break
                | TokenKind::Continue
        )
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Token {
    pub kind: TokenKind,
    pub literal: String,
    pub span: Span,
}

impl Token {
    pub fn new(kind: TokenKind, literal: impl Into<String>, span: Span) -> Self {
        Self {
            kind,
            literal: literal.into(),
            span,
        }
    }
}
