use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};

use marsh_core::{load_file, Checker};
use marsh_frontend::ast::{Block, Decl, Expr, ImportDecl, Param, Stmt, TypeRef};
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
    "macro",
];

#[derive(Debug, Clone)]
pub struct Symbol {
    pub name: String,
    pub owner: Option<String>,
    pub kind: SymKind,
    pub detail: String,
    pub params: Vec<String>,
    pub param_names: Vec<String>,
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
    Variable,
    Parameter,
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
            SymKind::Variable => 13,
            SymKind::Parameter => 13,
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
            SymKind::Variable => 6,
            SymKind::Parameter => 6,
        }
    }
}

#[derive(Debug, Clone)]
pub struct ImportEntry {
    pub path: String,
    pub alias: Option<String>,
    pub line: usize, // 1-based
    pub col: usize,  // 1-based
    pub target_files: Vec<String>,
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
    pub local_symbols: Vec<Symbol>, // top-level symbols declared in active file
    pub local_vars: Vec<Symbol>,    // local variables & parameters in active file
    pub var_types: HashMap<String, String>,
    pub imports: Vec<ImportEntry>,
    pub is_type_name: HashSet<String>,
}

impl Analysis {
    pub fn resolve_receiver_type(&self, recv: &str) -> String {
        if self.is_type_name.contains(recv) {
            return recv.to_string();
        }
        if let Some(ty) = self.var_types.get(recv) {
            // Strip generic args like List<Note> -> List.
            let base = ty.split('<').next().unwrap_or(ty).trim_end_matches('?');
            if !base.is_empty() {
                return base.to_string();
            }
        }
        recv.to_string()
    }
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
    let p = Path::new(path);
    if let Ok(abs) = fs::canonicalize(p) {
        return format!("file://{}", abs.to_string_lossy());
    }
    if p.is_relative() {
        if let Some(std_dir) = find_std_dir() {
            let cand = std_dir.join(p);
            if let Ok(abs) = fs::canonicalize(&cand) {
                return format!("file://{}", abs.to_string_lossy());
            }
        }
    }
    format!("file://{}", path)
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

fn fmt_params(params: &[Param]) -> (Vec<String>, Vec<String>) {
    let labels = params
        .iter()
        .map(|p| {
            let prefix = if p.is_this { "this " } else { "" };
            format!("{}{} {}", prefix, fmt_type(&p.ty), p.name)
        })
        .collect();
    let names = params.iter().map(|p| p.name.clone()).collect();
    (labels, names)
}

fn infer_init_type(expr: &Expr) -> Option<String> {
    match expr {
        Expr::New { ty, .. } => Some(fmt_type(ty)),
        Expr::Int { .. } => Some("int".to_string()),
        Expr::Float { .. } => Some("float".to_string()),
        Expr::String { .. } | Expr::InterpString { .. } => Some("string".to_string()),
        Expr::Char { .. } => Some("char".to_string()),
        Expr::Bool { .. } => Some("bool".to_string()),
        Expr::List { .. } => Some("List".to_string()),
        Expr::Map { .. } => Some("Map".to_string()),
        _ => None,
    }
}

fn index_block_vars(
    b: &Block,
    file: &str,
    local_vars: &mut Vec<Symbol>,
    var_types: &mut HashMap<String, String>,
    raw_var_decls: &mut Vec<(String, Span)>,
) {
    for st in &b.stmts {
        match st {
            Stmt::VarDecl { span, ty, name, init, .. } => {
                let mut ty_str = ty.as_ref().map(fmt_type).unwrap_or_default();
                if ty_str.is_empty() || ty_str == "var" {
                    if let Some(ref e) = init {
                        if let Some(inf) = infer_init_type(e) {
                            ty_str = inf;
                        }
                    }
                }
                if ty_str.is_empty() {
                    ty_str = "var".to_string();
                }
                var_types.insert(name.clone(), ty_str.clone());
                raw_var_decls.push((name.clone(), span.clone()));
                local_vars.push(Symbol {
                    name: name.clone(),
                    owner: None,
                    kind: SymKind::Variable,
                    detail: format!("{} {}", ty_str, name),
                    params: Vec::new(),
                    param_names: Vec::new(),
                    file: file.to_string(),
                    line: span.line,
                    col: span.col,
                    children: Vec::new(),
                });
            }
            Stmt::Block(inner) => index_block_vars(inner, file, local_vars, var_types, raw_var_decls),
            Stmt::If { then_block, else_stmt, .. } => {
                index_block_vars(then_block, file, local_vars, var_types, raw_var_decls);
                if let Some(es) = else_stmt {
                    if let Stmt::Block(eb) = es.as_ref() {
                        index_block_vars(eb, file, local_vars, var_types, raw_var_decls);
                    }
                }
            }
            Stmt::While { body, .. } | Stmt::For { body, .. } | Stmt::ForEach { body, .. } => {
                index_block_vars(body, file, local_vars, var_types, raw_var_decls);
            }
            _ => {}
        }
    }
}

fn collect_decl_symbol(
    decl: &Decl,
    active_file: &str,
    all: &mut Vec<Symbol>,
    local: &mut Vec<Symbol>,
    type_names: &mut HashSet<String>,
) {
    let sym = match decl {
        Decl::Func(f) => {
            let (params, param_names) = fmt_params(&f.params);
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
                param_names,
                file: f.span.file.clone(),
                line: f.span.line,
                col: f.span.col,
                children: Vec::new(),
            }
        }
        Decl::Enum(e) => {
            type_names.insert(e.name.clone());
            let mut children = Vec::new();
            for v in &e.variants {
                children.push(Symbol {
                    name: v.clone(),
                    owner: Some(e.name.clone()),
                    kind: SymKind::EnumMember,
                    detail: format!("{}.{}", e.name, v),
                    params: Vec::new(),
                    param_names: Vec::new(),
                    file: e.span.file.clone(),
                    line: e.span.line,
                    col: e.span.col,
                    children: Vec::new(),
                });
            }
            let kw = if e.is_error { "error enum" } else { "enum" };
            Symbol {
                name: e.name.clone(),
                owner: None,
                kind: SymKind::Enum,
                detail: format!("{} {}", kw, e.name),
                params: Vec::new(),
                param_names: Vec::new(),
                file: e.span.file.clone(),
                line: e.span.line,
                col: e.span.col,
                children,
            }
        }
        Decl::Interface(it) => {
            type_names.insert(it.name.clone());
            let mut children = Vec::new();
            for m in &it.methods {
                let (params, param_names) = fmt_params(&m.params);
                children.push(Symbol {
                    name: m.name.clone(),
                    owner: Some(it.name.clone()),
                    kind: SymKind::Method,
                    detail: format!("{} {}({})", fmt_type(&m.return_type), m.name, params.join(", ")),
                    params,
                    param_names,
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
                param_names: Vec::new(),
                file: it.span.file.clone(),
                line: it.span.line,
                col: it.span.col,
                children,
            }
        }
        Decl::Class(c) => {
            type_names.insert(c.name.clone());
            let mut children = Vec::new();
            for f in &c.fields {
                children.push(Symbol {
                    name: f.name.clone(),
                    owner: Some(c.name.clone()),
                    kind: SymKind::Field,
                    detail: format!("{} {}", fmt_type(&f.ty), f.name),
                    params: Vec::new(),
                    param_names: Vec::new(),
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
                    param_names: Vec::new(),
                    file: p.span.file.clone(),
                    line: p.span.line,
                    col: p.span.col,
                    children: Vec::new(),
                });
            }
            for m in &c.methods {
                let (params, param_names) = fmt_params(&m.params);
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
                    param_names,
                    file: m.span.file.clone(),
                    line: m.span.line,
                    col: m.span.col,
                    children: Vec::new(),
                });
            }
            let (params, param_names) = fmt_params(&c.primary_params);
            let kind = if c.is_record { SymKind::Record } else { SymKind::Class };
            let kw = if c.is_record { "record" } else { "class" };
            Symbol {
                name: c.name.clone(),
                owner: None,
                kind,
                detail: format!("{} {}", kw, c.name),
                params,
                param_names,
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

fn resolve_import_files(imp: &ImportDecl, entry_dir: Option<&Path>, std_dir: Option<&Path>) -> Vec<String> {
    let rel = imp.path.join("/");
    let mut bases = Vec::new();
    if let Some(d) = entry_dir {
        bases.push(d.to_path_buf());
    }
    if let Some(s) = std_dir {
        bases.push(s.to_path_buf());
    }
    let mut out = Vec::new();
    for base in bases {
        let file_cand = base.join(format!("{}.mr", rel));
        if file_cand.is_file() {
            if let Ok(c) = fs::canonicalize(&file_cand) {
                out.push(c.to_string_lossy().to_string());
                return out;
            }
        }
        let dir_cand = base.join(&rel);
        if dir_cand.is_dir() {
            if let Ok(entries) = fs::read_dir(&dir_cand) {
                let mut files: Vec<String> = entries
                    .flatten()
                    .map(|e| e.path())
                    .filter(|p| p.extension().and_then(|x| x.to_str()) == Some("mr"))
                    .filter_map(|p| fs::canonicalize(p).ok())
                    .map(|p| p.to_string_lossy().to_string())
                    .collect();
                files.sort();
                if !files.is_empty() {
                    return files;
                }
            }
        }
    }
    out
}

fn collect_unused_warnings(
    file_name: &str,
    src: &str,
    raw_var_decls: &[(String, Span)],
    imports: &[ImportEntry],
    all_decls: &[Decl],
) -> Vec<Diagnostic> {
    let lexer = Lexer::new(file_name, src);
    let (tokens, _) = lexer.tokenize();
    let mut counts: HashMap<String, usize> = HashMap::new();
    let mut non_import_idents: HashSet<String> = HashSet::new();

    let mut in_use = false;
    for tok in tokens {
        if tok.kind == TokenKind::Use {
            in_use = true;
            continue;
        }
        if tok.kind == TokenKind::Semicolon {
            in_use = false;
            continue;
        }
        if tok.kind == TokenKind::Ident {
            *counts.entry(tok.literal.clone()).or_insert(0) += 1;
            if !in_use {
                non_import_idents.insert(tok.literal);
            }
        }
    }

    let mut diags = Vec::new();

    // 1. Unused local variables.
    for (name, span) in raw_var_decls {
        if name == "_" || name.starts_with('_') {
            continue;
        }
        if counts.get(name).copied().unwrap_or(0) <= 1 {
            let line = span.line.saturating_sub(1);
            let col = span.col.saturating_sub(1);
            diags.push(Diagnostic {
                line,
                col,
                end_col: col + name.len(),
                severity: 2,
                message: format!("unused variable '{}'", name),
            });
        }
    }

    // 2. Unused imports.
    let mut file_symbols: Vec<(String, String)> = Vec::new();
    for d in all_decls {
        let (f, name) = match d {
            Decl::Class(c) => (&c.span.file, &c.name),
            Decl::Interface(i) => (&i.span.file, &i.name),
            Decl::Enum(e) => (&e.span.file, &e.name),
            Decl::Func(fn_) => (&fn_.span.file, &fn_.name),
        };
        let key = fs::canonicalize(f)
            .map(|p| p.to_string_lossy().to_string())
            .unwrap_or_else(|_| f.clone());
        file_symbols.push((key, name.clone()));
    }

    for imp in imports {
        if imp.target_files.is_empty() {
            continue;
        }
        let mut used = false;
        if let Some(ref alias) = imp.alias {
            if non_import_idents.contains(alias) {
                used = true;
            }
        }
        if !used {
            for tf in &imp.target_files {
                let tf_norm = tf.replace('\\', "/");
                for (sym_file, sym_name) in &file_symbols {
                    let sf_norm = sym_file.replace('\\', "/");
                    let same_file = sf_norm == tf_norm
                        || tf_norm.ends_with(&format!("/{}", sf_norm))
                        || sf_norm.ends_with(&format!("/{}", tf_norm));
                    if same_file && non_import_idents.contains(sym_name) {
                        used = true;
                        break;
                    }
                }
                if used {
                    break;
                }
            }
        }
        if !used {
            let line = imp.line.saturating_sub(1);
            let src_line = src.lines().nth(line).unwrap_or("");
            let (col, end_col) = if let Some(pos) = src_line.find(&imp.path) {
                (pos, pos + imp.path.len())
            } else {
                let c = imp.col.saturating_sub(1);
                (c, c + imp.path.len())
            };
            diags.push(Diagnostic {
                line,
                col,
                end_col,
                severity: 2,
                message: format!("unused import '{}'", imp.path),
            });
        }
    }

    diags
}

fn parse_error_to_diag(msg: &str, file: &str) -> Diagnostic {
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
    let mut local_vars = Vec::new();
    let mut var_types = HashMap::new();
    let mut raw_var_decls = Vec::new();
    let mut type_names = HashSet::new();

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

    // Index local variables & parameters from entry file AST.
    for d in &file_ast.decls {
        match d {
            Decl::Func(f) => {
                for p in &f.params {
                    let ts = fmt_type(&p.ty);
                    var_types.insert(p.name.clone(), ts.clone());
                    local_vars.push(Symbol {
                        name: p.name.clone(),
                        owner: None,
                        kind: SymKind::Parameter,
                        detail: format!("{} {}", ts, p.name),
                        params: Vec::new(),
                        param_names: Vec::new(),
                        file: file_name.clone(),
                        line: p.span.line,
                        col: p.span.col,
                        children: Vec::new(),
                    });
                }
                index_block_vars(&f.body, &file_name, &mut local_vars, &mut var_types, &mut raw_var_decls);
            }
            Decl::Class(c) => {
                for m in &c.methods {
                    for p in &m.params {
                        let ts = fmt_type(&p.ty);
                        var_types.insert(p.name.clone(), ts.clone());
                        local_vars.push(Symbol {
                            name: p.name.clone(),
                            owner: None,
                            kind: SymKind::Parameter,
                            detail: format!("{} {}", ts, p.name),
                            params: Vec::new(),
                            param_names: Vec::new(),
                            file: file_name.clone(),
                            line: p.span.line,
                            col: p.span.col,
                            children: Vec::new(),
                        });
                    }
                    if let Some(ref body) = m.body {
                        index_block_vars(body, &file_name, &mut local_vars, &mut var_types, &mut raw_var_decls);
                    }
                }
            }
            _ => {}
        }
    }

    let std_dir = find_std_dir();
    let entry_dir = path.as_ref().and_then(|p| p.parent());
    let imports: Vec<ImportEntry> = file_ast
        .imports
        .iter()
        .map(|imp| ImportEntry {
            path: imp.path.join("."),
            alias: imp.alias.clone(),
            line: imp.span.line,
            col: imp.span.col,
            target_files: resolve_import_files(imp, entry_dir, std_dir.as_deref()),
        })
        .collect();

    // Multi-file load + typecheck via temp sibling file so unsaved edits resolve imports.
    let mut loaded_opt = None;
    if let Some(ref real_path) = path {
        if let Some(parent) = real_path.parent() {
            let tmp_path = parent.join(format!(".marshd_tmp_{}.mr", std::process::id()));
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
            collect_decl_symbol(d, &file_name, &mut symbols, &mut local_symbols, &mut type_names);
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
        // Only emit unused warnings when there are no parse errors (avoid noise while typing).
        if diagnostics.iter().all(|d| d.severity != 1) {
            diagnostics.extend(collect_unused_warnings(
                &file_name,
                text,
                &raw_var_decls,
                &imports,
                &loaded.decls,
            ));
        }
    } else {
        for d in &file_ast.decls {
            collect_decl_symbol(d, &file_name, &mut symbols, &mut local_symbols, &mut type_names);
        }
    }

    Analysis {
        diagnostics,
        symbols,
        local_symbols,
        local_vars,
        var_types,
        imports,
        is_type_name: type_names,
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

pub fn call_site_at(text: &str, line: usize, character: usize) -> Option<(Option<String>, String, usize)> {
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
    let name: String = chars[start..end].iter().collect();

    let mut recv = None;
    let mut rpos = start;
    while rpos > 0 && chars[rpos - 1].is_whitespace() {
        rpos -= 1;
    }
    if rpos > 0 && chars[rpos - 1] == '.' {
        let rend = rpos - 1;
        let mut rstart = rend;
        while rstart > 0 && is_ident_char(chars[rstart - 1]) {
            rstart -= 1;
        }
        if rstart < rend {
            recv = Some(chars[rstart..rend].iter().collect());
        }
    }
    Some((recv, name, commas))
}

/// Token-based identifier search so comments and string literals are never matched.
pub fn find_ident_ranges(text: &str, name: &str) -> Vec<(usize, usize, usize)> {
    if name.is_empty() {
        return Vec::new();
    }
    let lexer = Lexer::new("<nav>", text);
    let (tokens, _) = lexer.tokenize();
    let len = name.chars().count();
    let mut out = Vec::new();
    for tok in tokens {
        if tok.kind == TokenKind::Ident && tok.literal == name {
            let l = tok.span.line.saturating_sub(1);
            let s = tok.span.col.saturating_sub(1);
            out.push((l, s, s + len));
        }
    }
    out
}

pub fn is_valid_ident(s: &str) -> bool {
    let mut chars = s.chars();
    let Some(first) = chars.next() else {
        return false;
    };
    if !first.is_alphabetic() && first != '_' {
        return false;
    }
    chars.all(is_ident_char)
}

fn scan_comment_tokens(src: &str) -> Vec<(usize, usize, usize, i64)> {
    let mut out = Vec::new();
    let bytes = src.as_bytes();
    let mut line = 0usize;
    let mut col = 0usize;
    let mut i = 0usize;
    while i < bytes.len() {
        let b = bytes[i];
        if b == b'"' {
            i += 1;
            col += 1;
            while i < bytes.len() {
                if bytes[i] == b'\\' && i + 1 < bytes.len() {
                    i += 2;
                    col += 2;
                    continue;
                }
                if bytes[i] == b'\n' {
                    line += 1;
                    col = 0;
                    i += 1;
                    continue;
                }
                let ch = bytes[i];
                i += 1;
                col += 1;
                if ch == b'"' {
                    break;
                }
            }
            continue;
        }
        if b == b'/' && i + 1 < bytes.len() && bytes[i + 1] == b'/' {
            let start_col = col;
            let mut len = 0usize;
            while i < bytes.len() && bytes[i] != b'\n' {
                i += 1;
                col += 1;
                len += 1;
            }
            out.push((line, start_col, len, 14)); // comment
            continue;
        }
        if b == b'/' && i + 1 < bytes.len() && bytes[i + 1] == b'*' {
            let mut seg_line = line;
            let mut seg_col = col;
            let mut seg_len = 2usize;
            i += 2;
            col += 2;
            while i < bytes.len() {
                if bytes[i] == b'*' && i + 1 < bytes.len() && bytes[i + 1] == b'/' {
                    seg_len += 2;
                    i += 2;
                    col += 2;
                    break;
                }
                if bytes[i] == b'\n' {
                    if seg_len > 0 {
                        out.push((seg_line, seg_col, seg_len, 14));
                    }
                    line += 1;
                    col = 0;
                    seg_line = line;
                    seg_col = 0;
                    seg_len = 0;
                    i += 1;
                    continue;
                }
                i += 1;
                col += 1;
                seg_len += 1;
            }
            if seg_len > 0 {
                out.push((seg_line, seg_col, seg_len, 14));
            }
            continue;
        }
        if b == b'\n' {
            line += 1;
            col = 0;
        } else {
            col += 1;
        }
        i += 1;
    }
    out
}

pub fn encode_semantic_tokens(text: &str, analysis: &Analysis) -> Vec<i64> {
    let class_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| matches!(s.kind, SymKind::Class | SymKind::Record))
        .map(|s| s.name.as_str())
        .collect();
    let iface_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| s.kind == SymKind::Interface)
        .map(|s| s.name.as_str())
        .collect();
    let enum_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| s.kind == SymKind::Enum)
        .map(|s| s.name.as_str())
        .collect();
    let enum_members: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| s.kind == SymKind::EnumMember)
        .map(|s| s.name.as_str())
        .collect();
    let fn_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| s.kind == SymKind::Function)
        .map(|s| s.name.as_str())
        .collect();
    let method_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| s.kind == SymKind::Method)
        .map(|s| s.name.as_str())
        .collect();
    let prop_names: HashSet<&str> = analysis
        .symbols
        .iter()
        .filter(|s| matches!(s.kind, SymKind::Field | SymKind::Property))
        .map(|s| s.name.as_str())
        .collect();
    let param_names: HashSet<&str> = analysis
        .local_vars
        .iter()
        .filter(|s| s.kind == SymKind::Parameter)
        .map(|s| s.name.as_str())
        .collect();

    let mut raw = scan_comment_tokens(text);
    let lexer = Lexer::new("<semantic>", text);
    let (tokens, _) = lexer.tokenize();

    let mut in_use = false;
    let mut in_attr = false;
    for (idx, tok) in tokens.iter().enumerate() {
        if tok.kind == TokenKind::Eof || tok.literal.is_empty() {
            continue;
        }
        if tok.kind == TokenKind::Use {
            in_use = true;
        } else if tok.kind == TokenKind::Semicolon {
            in_use = false;
            in_attr = false;
        } else if tok.kind == TokenKind::At {
            in_attr = true;
        } else if in_attr && !matches!(tok.kind, TokenKind::Ident) {
            in_attr = false;
        }

        let next_kind = tokens.get(idx + 1).map(|t| t.kind);
        let prev_kind = idx.checked_sub(1).and_then(|i| tokens.get(i)).map(|t| t.kind);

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
            TokenKind::At => Some(16), // macro
            TokenKind::Ident => {
                if in_use {
                    Some(0) // namespace
                } else if in_attr {
                    Some(16) // macro
                } else if class_names.contains(tok.literal.as_str()) {
                    Some(2) // class
                } else if iface_names.contains(tok.literal.as_str()) {
                    Some(4) // interface
                } else if enum_names.contains(tok.literal.as_str()) {
                    Some(3) // enum
                } else if is_builtin_type_name(&tok.literal) {
                    Some(1) // type
                } else if prev_kind == Some(TokenKind::Dot) {
                    if next_kind == Some(TokenKind::LParen) || method_names.contains(tok.literal.as_str()) {
                        Some(6) // method
                    } else if enum_members.contains(tok.literal.as_str()) {
                        Some(10) // enumMember
                    } else {
                        Some(7) // property
                    }
                } else if fn_names.contains(tok.literal.as_str()) {
                    Some(5) // function
                } else if method_names.contains(tok.literal.as_str()) || next_kind == Some(TokenKind::LParen) {
                    Some(6) // method
                } else if prop_names.contains(tok.literal.as_str()) {
                    Some(7) // property
                } else if param_names.contains(tok.literal.as_str()) {
                    Some(8) // parameter
                } else {
                    Some(9) // variable
                }
            }
            k if is_keyword(k) => Some(11), // keyword
            k if is_operator(k) => Some(15), // operator
            _ => None,
        };
        if let Some(tt) = ttype {
            raw.push((line, col, len, tt));
        }
    }

    raw.sort_by_key(|t| (t.0, t.1));
    let mut data = Vec::with_capacity(raw.len() * 5);
    let mut prev_line = 0usize;
    let mut prev_col = 0usize;
    for (line, col, len, tt) in raw {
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

fn is_operator(k: TokenKind) -> bool {
    matches!(
        k,
        TokenKind::Plus
            | TokenKind::Minus
            | TokenKind::PlusPlus
            | TokenKind::MinusMinus
            | TokenKind::Star
            | TokenKind::Slash
            | TokenKind::Percent
            | TokenKind::Assign
            | TokenKind::FatArrow
            | TokenKind::PlusEq
            | TokenKind::MinusEq
            | TokenKind::StarEq
            | TokenKind::SlashEq
            | TokenKind::PercentEq
            | TokenKind::Eq
            | TokenKind::Neq
            | TokenKind::Lt
            | TokenKind::Lte
            | TokenKind::Gt
            | TokenKind::Gte
            | TokenKind::And
            | TokenKind::OrOp
            | TokenKind::Bang
            | TokenKind::Question
            | TokenKind::Coalesce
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
