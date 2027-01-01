use std::collections::HashSet;
use std::fs;
use std::path::PathBuf;

use marsh_core::{load_file, Checker};
use marsh_frontend::ast::{Decl, Param, TypeRef};
use marsh_frontend::{Lexer, Parser, Span, TokenKind};

use crate::json::Json;

pub const TOKEN_TYPES: &[&str] = &[
    "namespace",
    "type",
    "class",
    "enum",
    "interface",
    "function",
    "method",
    "property",
    "parameter",
    "variable",
    "enumMember",
    "keyword",
    "string",
    "number",
    "comment",
    "operator",
];

#[derive(Debug, Clone)]
pub struct Symbol {
    pub name: String,
    pub owner: Option<String>,
    pub kind: SymKind,
    pub detail: String,
    pub params: Vec<String>,
    pub file: String,
    pub line: usize, // 1-based
    pub col: usize,  // 1-based
    pub children: Vec<Symbol>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum SymKind {
    Function,
    Class,
    Record,
    Interface,
    Enum,
    EnumMember,
    Method,
    Field,
    Property,
}

impl SymKind {
    pub fn lsp_symbol_kind(self) -> i64 {
        match self {
            SymKind::Function => 12,
            SymKind::Class => 5,
            SymKind::Record => 23,
            SymKind::Interface => 11,
            SymKind::Enum => 10,
            SymKind::EnumMember => 22,
            SymKind::Method => 6,
            SymKind::Field => 8,
            SymKind::Property => 7,
        }
    }

    pub fn lsp_completion_kind(self) -> i64 {
        match self {
            SymKind::Function => 3,
            SymKind::Class => 7,
            SymKind::Record => 22,
            SymKind::Interface => 8,
            SymKind::Enum => 13,
            SymKind::EnumMember => 20,
            SymKind::Method => 2,
            SymKind::Field => 5,
            SymKind::Property => 10,
        }
    }
}

#[derive(Debug, Clone)]
pub struct Diagnostic {
    pub line: usize, // 0-based
    pub col: usize,  // 0-based
    pub end_col: usize,
    pub severity: i64, // 1 = error, 2 = warning
    pub message: String,
}

#[derive(Debug, Clone)]
pub struct Analysis {
    pub diagnostics: Vec<Diagnostic>,
    pub symbols: Vec<Symbol>,       // all symbols (including imports)
    pub local_symbols: Vec<Symbol>, // symbols declared in the active file
}

pub fn find_std_dir() -> Option<PathBuf> {
    if let Ok(env) = std::env::var("MARSH_STD") {
        let p = PathBuf::from(env);
        if p.is_dir() {
            return Some(p);
        }
    }
    if let Ok(cwd) = std::env::current_dir() {
        let p = cwd.join("std");
        if p.is_dir() {
            return Some(p);
        }
    }
    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            let p = dir.join("std");
            if p.is_dir() {
                return Some(p);
            }
            if let Some(p2) = dir.parent().and_then(|d| d.parent()).map(|d| d.join("std")) {
                if p2.is_dir() {
                    return Some(p2);
                }
            }
        }
    }
    None
}

pub fn uri_to_path(uri: &str) -> Option<PathBuf> {
    let rest = uri.strip_prefix("file://")?;
    let mut decoded = String::with_capacity(rest.len());
    let bytes = rest.as_bytes();
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let Ok(hex) = std::str::from_utf8(&bytes[i + 1..i + 3]) {
                if let Ok(val) = u8::from_str_radix(hex, 16) {
                    decoded.push(val as char);
                    i += 3;
                    continue;
                }
            }
        }
        decoded.push(bytes[i] as char);
        i += 1;
    }
    Some(PathBuf::from(decoded))
}

pub fn path_to_uri(path: &str) -> String {
    if path.starts_with("file://") {
        return path.to_string();
    }
    let abs = fs::canonicalize(path)
        .map(|p| p.to_string_lossy().to_string())
        .unwrap_or_else(|_| path.to_string());
    format!("file://{}", abs)
}

fn fmt_type(ty: &TypeRef) -> String {
    if !ty.tuple_args.is_empty() {
        let parts: Vec<String> = ty.tuple_args.iter().map(fmt_type).collect();
        let mut s = format!("({})", parts.join(", "));
        if ty.nullable {
            s.push('?');
        }
        return s;
    }
    let mut s = if ty.name.is_empty() {
        "var".to_string()
    } else {
        ty.name.clone()
    };
    if !ty.type_args.is_empty() {
        let args: Vec<String> = ty.type_args.iter().map(fmt_type).collect();
        s.push('<');
        s.push_str(&args.join(", "));
        s.push('>');
    }
    if ty.nullable {
        s.push('?');
    }
    if let Some(ref e) = ty.err_type {
        s.push('!');
        s.push_str(&fmt_type(e));
    }
    s
}

fn fmt_params(params: &[Param]) -> Vec<String> {
    params
        .iter()
        .map(|p| {
            let prefix = if p.is_this { "this " } else { "" };
            format!("{}{} {}", prefix, fmt_type(&p.ty), p.name)
        })
        .collect()
}

fn collect_decl_symbol(decl: &Decl, active_file: &str, all: &mut Vec<Symbol>, local: &mut Vec<Symbol>) {
    let sym = match decl {
        Decl::Func(f) => {
            let params = fmt_params(&f.params);
            let tps = if f.type_params.is_empty() {
                String::new()
            } else {
                format!("<{}>", f.type_params.join(", "))
            };
            Symbol {
                name: f.name.clone(),
                owner: None,
                kind: SymKind::Function,
                detail: format!("{} {}{}({})", fmt_type(&f.return_type), f.name, tps, params.join(", ")),
                params,
                file: f.span.file.clone(),
                line: f.span.line,
                col: f.span.col,
                children: Vec::new(),
            }
        }
        Decl::Enum(e) => {
            let mut children = Vec::new();
            for v in &e.variants {
                let s = Symbol {
                    name: v.clone(),
                    owner: Some(e.name.clone()),
                    kind: SymKind::EnumMember,
                    detail: format!("{}.{}", e.name, v),
                    params: Vec::new(),
                    file: e.span.file.clone(),
                    line: e.span.line,
                    col: e.span.col,
                    children: Vec::new(),
                };
                children.push(s);
            }
            let kw = if e.is_error { "error enum" } else { "enum" };
            Symbol {
                name: e.name.clone(),
                owner: None,
                kind: SymKind::Enum,
                detail: format!("{} {}", kw, e.name),
                params: Vec::new(),
                file: e.span.file.clone(),
                line: e.span.line,
                col: e.span.col,
                children,
            }
        }
        Decl::Interface(it) => {
            let mut children = Vec::new();
            for m in &it.methods {
                let params = fmt_params(&m.params);
                children.push(Symbol {
                    name: m.name.clone(),
                    owner: Some(it.name.clone()),
                    kind: SymKind::Method,
                    detail: format!("{} {}({})", fmt_type(&m.return_type), m.name, params.join(", ")),
                    params,
                    file: m.span.file.clone(),
                    line: m.span.line,
                    col: m.span.col,
                    children: Vec::new(),
                });
            }
            Symbol {
                name: it.name.clone(),
                owner: None,
                kind: SymKind::Interface,
                detail: format!("interface {}", it.name),
                params: Vec::new(),
                file: it.span.file.clone(),
                line: it.span.line,
                col: it.span.col,
                children,
            }
        }
        Decl::Class(c) => {
            let mut children = Vec::new();
            for f in &c.fields {
                children.push(Symbol {
                    name: f.name.clone(),
                    owner: Some(c.name.clone()),
                    kind: SymKind::Field,
                    detail: format!("{} {}", fmt_type(&f.ty), f.name),
                    params: Vec::new(),
                    file: f.span.file.clone(),
                    line: f.span.line,
                    col: f.span.col,
                    children: Vec::new(),
                });
            }
            for p in &c.properties {
                children.push(Symbol {
                    name: p.name.clone(),
                    owner: Some(c.name.clone()),
                    kind: SymKind::Property,
                    detail: format!("{} {}", fmt_type(&p.ty), p.name),
                    params: Vec::new(),
                    file: p.span.file.clone(),
                    line: p.span.line,
                    col: p.span.col,
                    children: Vec::new(),
                });
            }
            for m in &c.methods {
                let params = fmt_params(&m.params);
                let tps = if m.type_params.is_empty() {
                    String::new()
                } else {
                    format!("<{}>", m.type_params.join(", "))
                };
                children.push(Symbol {
                    name: m.name.clone(),
                    owner: Some(c.name.clone()),
                    kind: SymKind::Method,
                    detail: format!(
                        "{} {}.{}{ }({})",
                        fmt_type(&m.return_type),
                        c.name,
                        m.name,
                        tps,
                        params.join(", ")
                    ),
                    params,
                    file: m.span.file.clone(),
                    line: m.span.line,
                    col: m.span.col,
                    children: Vec::new(),
                });
            }
            let kind = if c.is_record { SymKind::Record } else { SymKind::Class };
            let kw = if c.is_record { "record" } else { "class" };
            Symbol {
                name: c.name.clone(),
                owner: None,
                kind,
                detail: format!("{} {}", kw, c.name),
                params: fmt_params(&c.primary_params),
                file: c.span.file.clone(),
                line: c.span.line,
                col: c.span.col,
                children,
            }
        }
    };

    let is_local = sym.file == active_file
        || fs::canonicalize(&sym.file).ok() == fs::canonicalize(active_file).ok();
    for ch in &sym.children {
        all.push(ch.clone());
    }
    if is_local {
        local.push(sym.clone());
    }
    all.push(sym);
}

fn parse_error_to_diag(msg: &str, file: &str) -> Diagnostic {
    // Expected format: "<file>:<line>:<col>: <message>"
    if let Some(rest) = msg.strip_prefix(file).and_then(|s| s.strip_prefix(':')) {
        let mut parts = rest.splitn(3, ':');
        if let (Some(l), Some(c), Some(m)) = (parts.next(), parts.next(), parts.next()) {
            if let (Ok(line), Ok(col)) = (l.parse::<usize>(), c.parse::<usize>()) {
                return Diagnostic {
                    line: line.saturating_sub(1),
                    col: col.saturating_sub(1),
                    end_col: col.saturating_sub(1) + 1,
                    severity: 1,
                    message: m.trim().to_string(),
                };
            }
        }
    }
    Diagnostic {
        line: 0,
        col: 0,
        end_col: 1,
        severity: 1,
        message: msg.to_string(),
    }
}

pub fn analyze(uri: &str, text: &str) -> Analysis {
    let path = uri_to_path(uri);
    let file_name = path
        .as_ref()
        .map(|p| p.to_string_lossy().to_string())
        .unwrap_or_else(|| uri.to_string());

    let mut diagnostics = Vec::new();
    let mut symbols = Vec::new();
    let mut local_symbols = Vec::new();

    // Parse current buffer directly for fast, accurate local diagnostics & symbols.
    let lexer = Lexer::new(&file_name, text);
    let (tokens, lex_errs) = lexer.tokenize();
    for e in lex_errs {
        diagnostics.push(parse_error_to_diag(&e.to_string(), &file_name));
    }
    let parser = Parser::new(&file_name, tokens);
    let (file_ast, parse_errs) = parser.parse_file();
    for e in parse_errs {
        diagnostics.push(parse_error_to_diag(&e.to_string(), &file_name));
    }

    // Try full multi-file load + typecheck using a temp sibling file so unsaved edits resolve imports.
    let std_dir = find_std_dir();
    let mut loaded_opt = None;
    if let Some(ref real_path) = path {
        if let Some(parent) = real_path.parent() {
            let tmp_path = parent.join(format!(
                ".marshd_tmp_{}.mr",
                std::process::id()
            ));
            if fs::write(&tmp_path, text).is_ok() {
                if let Ok(mut loaded) = load_file(&tmp_path, std_dir.as_deref()) {
                    let tmp_str = tmp_path.to_string_lossy().to_string();
                    for d in &mut loaded.decls {
                        remap_decl_file(d, &tmp_str, &file_name);
                    }
                    loaded.entry_path = file_name.clone();
                    loaded_opt = Some(loaded);
                }
                let _ = fs::remove_file(&tmp_path);
            }
        }
    }

    if let Some(loaded) = loaded_opt {
        for d in &loaded.decls {
            collect_decl_symbol(d, &file_name, &mut symbols, &mut local_symbols);
        }
        let (_, check_errs) = Checker::new().check_program(&loaded);
        for err in check_errs {
            let is_this_file = err.span.file == file_name || err.span.file.is_empty();
            if is_this_file {
                let line = err.span.line.saturating_sub(1);
                let col = err.span.col.saturating_sub(1);
                diagnostics.push(Diagnostic {
                    line,
                    col,
                    end_col: col + 1,
                    severity: 1,
                    message: err.message,
                });
            }
        }
    } else {
        for d in &file_ast.decls {
            collect_decl_symbol(d, &file_name, &mut symbols, &mut local_symbols);
        }
    }

    Analysis {
        diagnostics,
        symbols,
        local_symbols,
    }
}

fn remap_span(span: &mut Span, from: &str, to: &str) {
    if span.file == from {
        span.file = to.to_string();
    }
}

fn remap_decl_file(decl: &mut Decl, from: &str, to: &str) {
    match decl {
        Decl::Func(f) => remap_span(&mut f.span, from, to),
        Decl::Enum(e) => remap_span(&mut e.span, from, to),
        Decl::Interface(i) => {
            remap_span(&mut i.span, from, to);
            for m in &mut i.methods {
                remap_span(&mut m.span, from, to);
            }
        }
        Decl::Class(c) => {
            remap_span(&mut c.span, from, to);
            for f in &mut c.fields {
                remap_span(&mut f.span, from, to);
            }
            for p in &mut c.properties {
                remap_span(&mut p.span, from, to);
            }
            for m in &mut c.methods {
                remap_span(&mut m.span, from, to);
            }
        }
    }
}

pub fn word_at(text: &str, line: usize, character: usize) -> Option<String> {
    let ln = text.lines().nth(line)?;
    let chars: Vec<char> = ln.chars().collect();
    if chars.is_empty() {
        return None;
    }
    let mut pos = character.min(chars.len());
    if pos == chars.len() || !is_ident_char(chars[pos]) {
        if pos > 0 && is_ident_char(chars[pos - 1]) {
            pos -= 1;
        } else {
            return None;
        }
    }
    let mut start = pos;
    while start > 0 && is_ident_char(chars[start - 1]) {
        start -= 1;
    }
    let mut end = pos + 1;
    while end < chars.len() && is_ident_char(chars[end]) {
        end += 1;
    }
    Some(chars[start..end].iter().collect())
}

pub fn receiver_before_dot(text: &str, line: usize, character: usize) -> Option<String> {
    let ln = text.lines().nth(line)?;
    let chars: Vec<char> = ln.chars().collect();
    let mut pos = character.min(chars.len());
    while pos > 0 && is_ident_char(chars[pos - 1]) {
        pos -= 1;
    }
    if pos == 0 || chars[pos - 1] != '.' {
        return None;
    }
    let end = pos - 1;
    let mut start = end;
    while start > 0 && is_ident_char(chars[start - 1]) {
        start -= 1;
    }
    if start == end {
        return None;
    }
    Some(chars[start..end].iter().collect())
}

pub fn call_site_at(text: &str, line: usize, character: usize) -> Option<(String, usize)> {
    let mut lines: Vec<&str> = text.lines().collect();
    if line >= lines.len() {
        return None;
    }
    lines.truncate(line + 1);
    let last: String = lines[line].chars().take(character).collect();
    let mut prefix = lines[..line].join("\n");
    if line > 0 {
        prefix.push('\n');
    }
    prefix.push_str(&last);

    let chars: Vec<char> = prefix.chars().collect();
    let mut depth = 0i32;
    let mut commas = 0usize;
    let mut open_idx = None;
    let mut i = chars.len();
    while i > 0 {
        i -= 1;
        match chars[i] {
            ')' => depth += 1,
            '(' => {
                if depth == 0 {
                    open_idx = Some(i);
                    break;
                }
                depth -= 1;
            }
            ',' if depth == 0 => commas += 1,
            _ => {}
        }
    }
    let mut end = open_idx?;
    while end > 0 && chars[end - 1].is_whitespace() {
        end -= 1;
    }
    let mut start = end;
    while start > 0 && is_ident_char(chars[start - 1]) {
        start -= 1;
    }
    if start == end {
        return None;
    }
    Some((chars[start..end].iter().collect(), commas))
}

pub fn find_ident_ranges(text: &str, name: &str) -> Vec<(usize, usize, usize)> {
    let mut out = Vec::new();
    if name.is_empty() {
        return out;
    }
    let target: Vec<char> = name.chars().collect();
    for (line_idx, ln) in text.lines().enumerate() {
        let chars: Vec<char> = ln.chars().collect();
        let mut i = 0;
        while i + target.len() <= chars.len() {
            if chars[i..i + target.len()] == target[..] {
                let left_ok = i == 0 || !is_ident_char(chars[i - 1]);
                let right_ok = i + target.len() == chars.len()
                    || !is_ident_char(chars[i + target.len()]);
                if left_ok && right_ok {
                    out.push((line_idx, i, i + target.len()));
                    i += target.len();
                    continue;
                }
            }
            i += 1;
        }
    }
    out
}

pub fn encode_semantic_tokens(text: &str, analysis: &Analysis) -> Vec<i64> {
    let type_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| matches!(s.kind, SymKind::Class | SymKind::Record | SymKind::Interface | SymKind::Enum))
        .map(|s| s.name.as_str())
        .collect();
    let fn_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| matches!(s.kind, SymKind::Function | SymKind::Method))
        .map(|s| s.name.as_str())
        .collect();

    let lexer = Lexer::new("<semantic>", text);
    let (tokens, _) = lexer.tokenize();

    let mut data = Vec::new();
    let mut prev_line = 0usize;
    let mut prev_col = 0usize;

    for tok in tokens {
        if tok.kind == TokenKind::Eof || tok.literal.is_empty() {
            continue;
        }
        let line = tok.span.line.saturating_sub(1);
        let col = tok.span.col.saturating_sub(1);
        let len = tok.literal.chars().count();
        let ttype: Option<i64> = match tok.kind {
            TokenKind::Int | TokenKind::Float => Some(13), // number
            TokenKind::String
            | TokenKind::Char
            | TokenKind::InterpBegin
            | TokenKind::InterpText
            | TokenKind::InterpEnd => Some(12), // string
            TokenKind::Ident => {
                if type_names.contains(tok.literal.as_str()) {
                    Some(2) // class
                } else if fn_names.contains(tok.literal.as_str()) {
                    Some(5) // function
                } else if is_builtin_type_name(&tok.literal) {
                    Some(1) // type
                } else {
                    Some(9) // variable
                }
            }
            k if is_keyword(k) => Some(11), // keyword
            _ => None,
        };
        if let Some(tt) = ttype {
            let delta_line = line.saturating_sub(prev_line);
            let delta_col = if delta_line == 0 {
                col.saturating_sub(prev_col)
            } else {
                col
            };
            data.push(delta_line as i64);
            data.push(delta_col as i64);
            data.push(len as i64);
            data.push(tt);
            data.push(0);
            prev_line = line;
            prev_col = col;
        }
    }
    data
}

pub fn format_source(src: &str) -> String {
    let mut out = String::new();
    let mut indent: usize = 0;
    for raw in src.lines() {
        let line = raw.trim();
        if line.is_empty() {
            out.push('\n');
            continue;
        }
        if line.starts_with('}') && indent > 0 {
            indent -= 1;
        }
        for _ in 0..indent {
            out.push_str("    ");
        }
        out.push_str(line);
        out.push('\n');
        let opens = line.chars().filter(|&c| c == '{').count();
        let closes = line.chars().filter(|&c| c == '}').count();
        if opens > closes {
            indent += opens - closes;
        } else if closes > opens && !line.starts_with('}') {
            indent = indent.saturating_sub(closes - opens);
        }
    }
    out
}

fn is_ident_char(c: char) -> bool {
    c.is_alphanumeric() || c == '_'
}

fn is_builtin_type_name(s: &str) -> bool {
    matches!(
        s,
        "void" | "bool" | "int" | "float" | "char" | "string" | "any" | "List" | "Map" | "Task" | "Chan" | "Func"
    )
}

fn is_keyword(k: TokenKind) -> bool {
    matches!(
        k,
        TokenKind::Use
            | TokenKind::As
            | TokenKind::Class
            | TokenKind::Record
            | TokenKind::Interface
            | TokenKind::Enum
            | TokenKind::Pub
            | TokenKind::Priv
            | TokenKind::Prot
            | TokenKind::Static
            | TokenKind::Abstract
            | TokenKind::Virtual
            | TokenKind::Override
            | TokenKind::Extern
            | TokenKind::New
            | TokenKind::This
            | TokenKind::Base
            | TokenKind::Var
            | TokenKind::If
            | TokenKind::Else
            | TokenKind::While
            | TokenKind::For
            | TokenKind::Foreach
            | TokenKind::In
            | TokenKind::Return
            | TokenKind::Fail
            | TokenKind::Or
            | TokenKind::Defer
            | TokenKind::Break
            | TokenKind::Continue
            | TokenKind::Match
            | TokenKind::When
            | TokenKind::Is
            | TokenKind::Spawn
            | TokenKind::True
            | TokenKind::False
            | TokenKind::Null
    )
}

pub fn diag_to_json(d: &Diagnostic) -> Json {
    Json::from_pairs([
        (
            "range",
            Json::from_pairs([
                (
                    "start",
                    Json::from_pairs([("line", Json::int(d.line as i64)), ("character", Json::int(d.col as i64))]),
                ),
                (
                    "end",
                    Json::from_pairs([("line", Json::int(d.line as i64)), ("character", Json::int(d.end_col as i64))]),
                ),
            ]),
        ),
        ("severity", Json::int(d.severity)),
        ("source", Json::Str("marshd".to_string())),
        ("message", Json::Str(d.message.clone())),
    ])
}
