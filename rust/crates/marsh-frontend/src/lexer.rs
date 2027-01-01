use crate::token::{Span, Token, TokenKind};

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct LexError {
    pub span: Span,
    pub message: String,
}

impl std::fmt::Display for LexError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}: lex error: {}", self.span, self.message)
    }
}

#[derive(Debug, Clone)]
enum InterpMode {
    Text,
    Expr { brace_depth: usize },
}

pub struct Lexer<'a> {
    file: String,
    src: &'a str,
    bytes: &'a [u8],
    pos: usize,
    line: usize,
    col: usize,
    errors: Vec<LexError>,
    interp_stack: Vec<InterpMode>,
}

impl<'a> Lexer<'a> {
    pub fn new(file: impl Into<String>, src: &'a str) -> Self {
        Self {
            file: file.into(),
            src,
            bytes: src.as_bytes(),
            pos: 0,
            line: 1,
            col: 1,
            errors: Vec::new(),
            interp_stack: Vec::new(),
        }
    }

    pub fn tokenize(mut self) -> (Vec<Token>, Vec<LexError>) {
        let mut tokens = Vec::new();
        loop {
            let tok = self.next_token();
            let is_eof = tok.kind == TokenKind::Eof;
            tokens.push(tok);
            if is_eof {
                break;
            }
        }
        (tokens, self.errors)
    }

    fn span(&self) -> Span {
        Span::new(self.file.clone(), self.line, self.col, self.pos)
    }

    fn peek(&self) -> u8 {
        if self.pos >= self.bytes.len() {
            0
        } else {
            self.bytes[self.pos]
        }
    }

    fn peek_at(&self, offset: usize) -> u8 {
        let idx = self.pos + offset;
        if idx >= self.bytes.len() {
            0
        } else {
            self.bytes[idx]
        }
    }

    fn advance(&mut self) -> u8 {
        if self.pos >= self.bytes.len() {
            return 0;
        }
        let b = self.bytes[self.pos];
        self.pos += 1;
        if b == b'\n' {
            self.line += 1;
            self.col = 1;
        } else {
            self.col += 1;
        }
        b
    }

    fn add_error(&mut self, span: Span, msg: impl Into<String>) {
        self.errors.push(LexError {
            span,
            message: msg.into(),
        });
    }

    fn skip_whitespace_and_comments(&mut self) {
        loop {
            let c = self.peek();
            if c == b' ' || c == b'\t' || c == b'\r' || c == b'\n' {
                self.advance();
                continue;
            }
            if c == b'/' && self.peek_at(1) == b'/' {
                while self.pos < self.bytes.len() && self.peek() != b'\n' {
                    self.advance();
                }
                continue;
            }
            if c == b'/' && self.peek_at(1) == b'*' {
                let start = self.span();
                self.advance();
                self.advance();
                let mut closed = false;
                while self.pos < self.bytes.len() {
                    if self.peek() == b'*' && self.peek_at(1) == b'/' {
                        self.advance();
                        self.advance();
                        closed = true;
                        break;
                    }
                    self.advance();
                }
                if !closed {
                    self.add_error(start, "unterminated block comment");
                }
                continue;
            }
            break;
        }
    }

    fn next_token(&mut self) -> Token {
        if let Some(InterpMode::Text) = self.interp_stack.last().cloned() {
            return self.lex_interp_text();
        }

        self.skip_whitespace_and_comments();
        let start = self.span();

        if self.pos >= self.bytes.len() {
            return Token::new(TokenKind::Eof, "", start);
        }

        let c = self.peek();

        // Interpolated string start: $"..."
        if c == b'$' && self.peek_at(1) == b'"' {
            self.advance();
            self.advance();
            self.interp_stack.push(InterpMode::Text);
            return Token::new(TokenKind::InterpBegin, "$\"", start);
        }

        // Raw multiline string: """..."""
        if c == b'"' && self.peek_at(1) == b'"' && self.peek_at(2) == b'"' {
            return self.lex_raw_string(start);
        }

        // Regular string literal.
        if c == b'"' {
            return self.lex_string(start);
        }

        // Character literal.
        if c == b'\'' {
            return self.lex_char(start);
        }

        // Number literal.
        if c.is_ascii_digit() {
            return self.lex_number(start);
        }

        // Identifier or keyword.
        if c.is_ascii_alphabetic() || c == b'_' {
            return self.lex_ident(start);
        }

        // Handle braces inside interpolated string expressions.
        if c == b'{' {
            if let Some(InterpMode::Expr { brace_depth }) = self.interp_stack.last_mut() {
                *brace_depth += 1;
            }
            self.advance();
            return Token::new(TokenKind::LBrace, "{", start);
        }
        if c == b'}' {
            if let Some(InterpMode::Expr { brace_depth }) = self.interp_stack.last_mut() {
                if *brace_depth == 0 {
                    *self.interp_stack.last_mut().unwrap() = InterpMode::Text;
                } else {
                    *brace_depth -= 1;
                }
            }
            self.advance();
            return Token::new(TokenKind::RBrace, "}", start);
        }

        self.advance();
        match c {
            b'+' => {
                if self.peek() == b'+' {
                    self.advance();
                    Token::new(TokenKind::PlusPlus, "++", start)
                } else if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::PlusEq, "+=", start)
                } else {
                    Token::new(TokenKind::Plus, "+", start)
                }
            }
            b'-' => {
                if self.peek() == b'-' {
                    self.advance();
                    Token::new(TokenKind::MinusMinus, "--", start)
                } else if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::MinusEq, "-=", start)
                } else {
                    Token::new(TokenKind::Minus, "-", start)
                }
            }
            b'*' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::StarEq, "*=", start)
                } else {
                    Token::new(TokenKind::Star, "*", start)
                }
            }
            b'/' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::SlashEq, "/=", start)
                } else {
                    Token::new(TokenKind::Slash, "/", start)
                }
            }
            b'%' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::PercentEq, "%=", start)
                } else {
                    Token::new(TokenKind::Percent, "%", start)
                }
            }
            b'=' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::Eq, "==", start)
                } else if self.peek() == b'>' {
                    self.advance();
                    Token::new(TokenKind::FatArrow, "=>", start)
                } else {
                    Token::new(TokenKind::Assign, "=", start)
                }
            }
            b'!' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::Neq, "!=", start)
                } else {
                    Token::new(TokenKind::Bang, "!", start)
                }
            }
            b'<' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::Lte, "<=", start)
                } else {
                    Token::new(TokenKind::Lt, "<", start)
                }
            }
            b'>' => {
                if self.peek() == b'=' {
                    self.advance();
                    Token::new(TokenKind::Gte, ">=", start)
                } else {
                    Token::new(TokenKind::Gt, ">", start)
                }
            }
            b'&' if self.peek() == b'&' => {
                self.advance();
                Token::new(TokenKind::And, "&&", start)
            }
            b'|' if self.peek() == b'|' => {
                self.advance();
                Token::new(TokenKind::OrOp, "||", start)
            }
            b'?' => {
                if self.peek() == b'?' {
                    self.advance();
                    Token::new(TokenKind::Coalesce, "??", start)
                } else if self.peek() == b'.' {
                    self.advance();
                    Token::new(TokenKind::SafeDot, "?.", start)
                } else {
                    Token::new(TokenKind::Question, "?", start)
                }
            }
            b'.' => {
                if self.peek() == b'.' {
                    self.advance();
                    Token::new(TokenKind::DotDot, "..", start)
                } else {
                    Token::new(TokenKind::Dot, ".", start)
                }
            }
            b':' => Token::new(TokenKind::Colon, ":", start),
            b';' => Token::new(TokenKind::Semicolon, ";", start),
            b',' => Token::new(TokenKind::Comma, ",", start),
            b'@' => Token::new(TokenKind::At, "@", start),
            b'(' => Token::new(TokenKind::LParen, "(", start),
            b')' => Token::new(TokenKind::RParen, ")", start),
            b'[' => Token::new(TokenKind::LBracket, "[", start),
            b']' => Token::new(TokenKind::RBracket, "]", start),
            _ => {
                let ch = self.src[start.offset..self.pos].to_string();
                self.add_error(start.clone(), format!("unexpected character '{}'", ch));
                Token::new(TokenKind::Illegal, ch, start)
            }
        }
    }

    fn lex_ident(&mut self, start: Span) -> Token {
        while self.pos < self.bytes.len() {
            let b = self.peek();
            if b.is_ascii_alphanumeric() || b == b'_' {
                self.advance();
            } else {
                break;
            }
        }
        let lit = &self.src[start.offset..self.pos];
        let kind = TokenKind::lookup_ident(lit);
        Token::new(kind, lit, start)
    }

    fn lex_number(&mut self, start: Span) -> Token {
        let mut is_float = false;
        while self.peek().is_ascii_digit() {
            self.advance();
        }
        if self.peek() == b'.' && self.peek_at(1).is_ascii_digit() {
            is_float = true;
            self.advance();
            while self.peek().is_ascii_digit() {
                self.advance();
            }
        }
        let lit = &self.src[start.offset..self.pos];
        let kind = if is_float {
            TokenKind::Float
        } else {
            TokenKind::Int
        };
        Token::new(kind, lit, start)
    }

    fn lex_escape(&mut self, start: &Span) -> char {
        self.advance(); // consume '\\'
        if self.pos >= self.bytes.len() {
            self.add_error(start.clone(), "unterminated escape sequence");
            return '\0';
        }
        match self.advance() {
            b'n' => '\n',
            b'r' => '\r',
            b't' => '\t',
            b'\\' => '\\',
            b'"' => '"',
            b'\'' => '\'',
            b'{' => '{',
            b'}' => '}',
            b'0' => '\0',
            other => {
                self.add_error(
                    start.clone(),
                    format!("unknown escape sequence '\\{}'", other as char),
                );
                other as char
            }
        }
    }

    fn lex_string(&mut self, start: Span) -> Token {
        self.advance(); // opening '"'
        let mut out = String::new();
        while self.pos < self.bytes.len() {
            let b = self.peek();
            if b == b'"' {
                self.advance();
                return Token::new(TokenKind::String, out, start);
            }
            if b == b'\n' {
                break;
            }
            if b == b'\\' {
                out.push(self.lex_escape(&start));
            } else {
                let ch = self.src[self.pos..].chars().next().unwrap();
                for _ in 0..ch.len_utf8() {
                    self.advance();
                }
                out.push(ch);
            }
        }
        self.add_error(start.clone(), "unterminated string literal");
        Token::new(TokenKind::String, out, start)
    }

    fn lex_raw_string(&mut self, start: Span) -> Token {
        self.advance();
        self.advance();
        self.advance();
        if self.peek() == b'\r' && self.peek_at(1) == b'\n' {
            self.advance();
            self.advance();
        } else if self.peek() == b'\n' {
            self.advance();
        }
        let mut out = String::new();
        while self.pos < self.bytes.len() {
            if self.peek() == b'"' && self.peek_at(1) == b'"' && self.peek_at(2) == b'"' {
                self.advance();
                self.advance();
                self.advance();
                return Token::new(TokenKind::String, out, start);
            }
            let ch = self.src[self.pos..].chars().next().unwrap();
            for _ in 0..ch.len_utf8() {
                self.advance();
            }
            out.push(ch);
        }
        self.add_error(start.clone(), "unterminated raw string literal");
        Token::new(TokenKind::String, out, start)
    }

    fn lex_char(&mut self, start: Span) -> Token {
        self.advance(); // opening '\''
        if self.pos >= self.bytes.len() {
            self.add_error(start.clone(), "unterminated char literal");
            return Token::new(TokenKind::Char, "", start);
        }
        let ch = if self.peek() == b'\\' {
            self.lex_escape(&start)
        } else {
            let c = self.src[self.pos..].chars().next().unwrap();
            for _ in 0..c.len_utf8() {
                self.advance();
            }
            c
        };
        if self.peek() == b'\'' {
            self.advance();
        } else {
            self.add_error(start.clone(), "unterminated char literal");
        }
        Token::new(TokenKind::Char, ch.to_string(), start)
    }

    fn lex_interp_text(&mut self) -> Token {
        let start = self.span();
        let mut out = String::new();
        while self.pos < self.bytes.len() {
            let b = self.peek();
            if b == b'"' {
                if !out.is_empty() {
                    return Token::new(TokenKind::InterpText, out, start);
                }
                self.advance();
                self.interp_stack.pop();
                return Token::new(TokenKind::InterpEnd, "\"", start);
            }
            if b == b'{' {
                if self.peek_at(1) == b'{' {
                    self.advance();
                    self.advance();
                    out.push('{');
                    continue;
                }
                if !out.is_empty() {
                    return Token::new(TokenKind::InterpText, out, start);
                }
                self.advance();
                *self.interp_stack.last_mut().unwrap() = InterpMode::Expr { brace_depth: 0 };
                return Token::new(TokenKind::LBrace, "{", start);
            }
            if b == b'}' && self.peek_at(1) == b'}' {
                self.advance();
                self.advance();
                out.push('}');
                continue;
            }
            if b == b'\\' {
                out.push(self.lex_escape(&start));
            } else {
                let ch = self.src[self.pos..].chars().next().unwrap();
                for _ in 0..ch.len_utf8() {
                    self.advance();
                }
                out.push(ch);
            }
        }
        self.interp_stack.pop();
        self.add_error(start.clone(), "unterminated interpolated string");
        Token::new(TokenKind::InterpEnd, "", start)
    }
}
