use std::collections::HashMap;
use std::io::{BufRead, Write};

use crate::analysis::{
    analyze_with_overlays, call_site_at, diag_to_json, encode_semantic_tokens, find_ident_ranges,
    format_source, is_valid_ident, path_to_uri, receiver_before_dot, word_at, Analysis, SymKind,
    Symbol, TOKEN_TYPES,
};
use crate::json::Json;
use crate::rpc::{read_message, write_message};

const KEYWORDS: &[&str] = &[
    "use", "as", "class", "record", "interface", "enum", "error", "pub", "priv", "static",
    "readonly", "abstract", "virtual", "override", "extern", "new", "this", "base", "get", "set", "var",
    "if", "else", "while", "for", "foreach", "in", "return", "fail", "or", "defer", "break",
    "continue", "match", "is", "spawn", "true", "false", "null", "void", "bool", "int", "float",
    "char", "string", "any",
];

pub struct Server {
    docs: HashMap<String, String>,
    analyses: HashMap<String, Analysis>,
    shutdown_requested: bool,
}

impl Default for Server {
    fn default() -> Self {
        Self::new()
    }
}

impl Server {
    pub fn new() -> Self {
        Self {
            docs: HashMap::new(),
            analyses: HashMap::new(),
            shutdown_requested: false,
        }
    }

    pub fn serve<R: BufRead, W: Write>(&mut self, reader: &mut R, writer: &mut W) -> Result<(), String> {
        while let Some(msg) = read_message(reader)? {
            let method = msg.get("method").and_then(|v| v.as_str()).unwrap_or("");
            let id = msg.get("id").cloned();
            let params = msg.get("params").cloned().unwrap_or(Json::Null);

            if method == "exit" {
                break;
            }

            match method {
                "initialize" => {
                    let result = self.capabilities();
                    if let Some(id) = id {
                        send_result(writer, id, result)?;
                    }
                }
                "initialized" => {}
                "shutdown" => {
                    self.shutdown_requested = true;
                    if let Some(id) = id {
                        send_result(writer, id, Json::Null)?;
                    }
                }
                "textDocument/didOpen" => {
                    if let Some(td) = params.get("textDocument") {
                        let uri = td.get("uri").and_then(|v| v.as_str()).unwrap_or("").to_string();
                        let text = td.get("text").and_then(|v| v.as_str()).unwrap_or("").to_string();
                        if !uri.is_empty() {
                            self.docs.insert(uri.clone(), text.clone());
                            let analysis = analyze_with_overlays(&uri, &text, &self.docs);
                            self.publish_diagnostics(writer, &uri, &analysis)?;
                            self.analyses.insert(uri, analysis);
                        }
                    }
                }
                "textDocument/didChange" => {
                    let uri = params
                        .get("textDocument")
                        .and_then(|td| td.get("uri"))
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string();
                    if let Some(changes) = params.get("contentChanges").and_then(|v| v.as_arr()) {
                        if let Some(last) = changes.last() {
                            if let Some(text) = last.get("text").and_then(|v| v.as_str()) {
                                let text = text.to_string();
                                self.docs.insert(uri.clone(), text.clone());
                                let analysis = analyze_with_overlays(&uri, &text, &self.docs);
                                self.publish_diagnostics(writer, &uri, &analysis)?;
                                self.analyses.insert(uri, analysis);
                            }
                        }
                    }
                }
                "textDocument/didSave" => {
                    let uri = params
                        .get("textDocument")
                        .and_then(|td| td.get("uri"))
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string();
                    if let Some(text) = self.docs.get(&uri).cloned() {
                        let analysis = analyze_with_overlays(&uri, &text, &self.docs);
                        self.publish_diagnostics(writer, &uri, &analysis)?;
                        self.analyses.insert(uri, analysis);
                    }
                }
                "textDocument/didClose" => {
                    let uri = params
                        .get("textDocument")
                        .and_then(|td| td.get("uri"))
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string();
                    self.docs.remove(&uri);
                    self.analyses.remove(&uri);
                    self.publish_empty_diagnostics(writer, &uri)?;
                }
                "textDocument/completion" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_completion(&params))?;
                    }
                }
                "textDocument/hover" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_hover(&params))?;
                    }
                }
                "textDocument/definition" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_definition(&params))?;
                    }
                }
                "textDocument/references" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_references(&params))?;
                    }
                }
                "textDocument/rename" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_rename(&params))?;
                    }
                }
                "textDocument/documentSymbol" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_document_symbol(&params))?;
                    }
                }
                "textDocument/formatting" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_formatting(&params))?;
                    }
                }
                "textDocument/signatureHelp" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_signature_help(&params))?;
                    }
                }
                "textDocument/semanticTokens/full" => {
                    if let Some(id) = id {
                        send_result(writer, id, self.handle_semantic_tokens(&params))?;
                    }
                }
                _ => {
                    if let Some(id) = id {
                        send_result(writer, id, Json::Null)?;
                    }
                }
            }
        }
        Ok(())
    }

    pub fn shutdown_requested(&self) -> bool {
        self.shutdown_requested
    }

    fn capabilities(&self) -> Json {
        let token_types: Vec<Json> = TOKEN_TYPES.iter().map(|s| Json::Str((*s).to_string())).collect();
        Json::from_pairs([
            (
                "capabilities",
                Json::from_pairs([
                    ("textDocumentSync", Json::int(1)), // Full
                    ("hoverProvider", Json::Bool(true)),
                    ("definitionProvider", Json::Bool(true)),
                    ("referencesProvider", Json::Bool(true)),
                    ("renameProvider", Json::Bool(true)),
                    ("documentSymbolProvider", Json::Bool(true)),
                    ("documentFormattingProvider", Json::Bool(true)),
                    (
                        "completionProvider",
                        Json::from_pairs([(
                            "triggerCharacters",
                            Json::Arr(vec![Json::Str(".".to_string())]),
                        )]),
                    ),
                    (
                        "signatureHelpProvider",
                        Json::from_pairs([(
                            "triggerCharacters",
                            Json::Arr(vec![Json::Str("(".to_string()), Json::Str(",".to_string())]),
                        )]),
                    ),
                    (
                        "semanticTokensProvider",
                        Json::from_pairs([
                            ("full", Json::Bool(true)),
                            (
                                "legend",
                                Json::from_pairs([
                                    ("tokenTypes", Json::Arr(token_types)),
                                    ("tokenModifiers", Json::Arr(Vec::new())),
                                ]),
                            ),
                        ]),
                    ),
                ]),
            ),
            (
                "serverInfo",
                Json::from_pairs([
                    ("name", Json::Str("marshd".to_string())),
                    ("version", Json::Str("0.1.0-rs".to_string())),
                ]),
            ),
        ])
    }

    fn publish_diagnostics<W: Write>(&self, writer: &mut W, uri: &str, analysis: &Analysis) -> Result<(), String> {
        let diags: Vec<Json> = analysis.diagnostics.iter().map(diag_to_json).collect();
        let notif = Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("method", Json::Str("textDocument/publishDiagnostics".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("uri", Json::Str(uri.to_string())),
                    ("diagnostics", Json::Arr(diags)),
                ]),
            ),
        ]);
        write_message(writer, &notif)
    }

    fn publish_empty_diagnostics<W: Write>(&self, writer: &mut W, uri: &str) -> Result<(), String> {
        let notif = Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("method", Json::Str("textDocument/publishDiagnostics".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("uri", Json::Str(uri.to_string())),
                    ("diagnostics", Json::Arr(Vec::new())),
                ]),
            ),
        ]);
        write_message(writer, &notif)
    }

    fn doc_pos<'a>(&self, params: &'a Json) -> Option<(&'a str, usize, usize)> {
        let uri = params.get("textDocument")?.get("uri")?.as_str()?;
        let pos = params.get("position")?;
        let line = pos.get("line")?.as_i64()? as usize;
        let col = pos.get("character")?.as_i64()? as usize;
        Some((uri, line, col))
    }

    fn handle_completion(&self, params: &Json) -> Json {
        let Some((uri, line, col)) = self.doc_pos(params) else {
            return completion_list(Vec::new());
        };
        let text = self.docs.get(uri).map(|s| s.as_str()).unwrap_or("");
        let analysis = self.analyses.get(uri);
        let mut items = Vec::new();

        if let Some(recv) = receiver_before_dot(text, line, col) {
            if let Some(a) = analysis {
                let owner = a.resolve_receiver_type(&recv);
                for sym in &a.symbols {
                    if sym.owner.as_deref() == Some(owner.as_str()) {
                        items.push(completion_item(sym));
                    }
                }
            }
            return completion_list(items);
        }

        if let Some(a) = analysis {
            for sym in &a.local_vars {
                items.push(completion_item(sym));
            }
            for sym in &a.symbols {
                if sym.owner.is_none() {
                    items.push(completion_item(sym));
                }
            }
        }
        for kw in KEYWORDS {
            items.push(Json::from_pairs([
                ("label", Json::Str((*kw).to_string())),
                ("kind", Json::int(14)), // Keyword
            ]));
        }
        completion_list(items)
    }

    fn find_symbol<'a>(&'a self, uri: &str, name: &str, recv: Option<&str>) -> Option<&'a Symbol> {
        let a = self.analyses.get(uri)?;
        if let Some(raw_owner) = recv {
            let owner = a.resolve_receiver_type(raw_owner);
            if let Some(s) = a
                .symbols
                .iter()
                .find(|s| s.owner.as_deref() == Some(owner.as_str()) && s.name == name)
            {
                return Some(s);
            }
        }
        a.local_vars
            .iter()
            .find(|s| s.name == name)
            .or_else(|| a.local_symbols.iter().find(|s| s.name == name))
            .or_else(|| a.symbols.iter().find(|s| s.owner.is_none() && s.name == name))
            .or_else(|| a.symbols.iter().find(|s| s.name == name))
    }

    fn handle_hover(&self, params: &Json) -> Json {
        let Some((uri, line, col)) = self.doc_pos(params) else {
            return Json::Null;
        };
        let Some(text) = self.docs.get(uri) else {
            return Json::Null;
        };
        let Some(word) = word_at(text, line, col) else {
            return Json::Null;
        };
        let recv = receiver_before_dot(text, line, col);
        let Some(sym) = self.find_symbol(uri, &word, recv.as_deref()) else {
            return Json::Null;
        };
        Json::from_pairs([(
            "contents",
            Json::from_pairs([
                ("kind", Json::Str("markdown".to_string())),
                ("value", Json::Str(format!("```marsh\n{}\n```", sym.detail))),
            ]),
        )])
    }

    fn handle_definition(&self, params: &Json) -> Json {
        let Some((uri, line, col)) = self.doc_pos(params) else {
            return Json::Null;
        };
        let Some(text) = self.docs.get(uri) else {
            return Json::Null;
        };
        // Check if cursor is on a `use ...;` import line.
        if let Some(a) = self.analyses.get(uri) {
            for imp in &a.imports {
                if imp.line.saturating_sub(1) == line {
                    if let Some(tf) = imp.target_files.first() {
                        return Json::from_pairs([
                            ("uri", Json::Str(path_to_uri(tf))),
                            (
                                "range",
                                Json::from_pairs([
                                    ("start", Json::from_pairs([("line", Json::int(0)), ("character", Json::int(0))])),
                                    ("end", Json::from_pairs([("line", Json::int(0)), ("character", Json::int(0))])),
                                ]),
                            ),
                        ]);
                    }
                }
            }
        }
        let Some(word) = word_at(text, line, col) else {
            return Json::Null;
        };
        let recv = receiver_before_dot(text, line, col);
        let Some(sym) = self.find_symbol(uri, &word, recv.as_deref()) else {
            return Json::Null;
        };
        let target_uri = if std::path::Path::new(&sym.file).is_relative() {
            if let Some(cur_path) = crate::analysis::uri_to_path(uri) {
                if let Some(parent) = cur_path.parent() {
                    let cand = format!("file://{}", parent.join(&sym.file).to_string_lossy());
                    if self.docs.contains_key(&cand) {
                        cand
                    } else {
                        path_to_uri(&sym.file)
                    }
                } else {
                    path_to_uri(&sym.file)
                }
            } else {
                path_to_uri(&sym.file)
            }
        } else {
            path_to_uri(&sym.file)
        };
        let l = sym.line.saturating_sub(1) as i64;
        let c = sym.col.saturating_sub(1) as i64;
        Json::from_pairs([
            ("uri", Json::Str(target_uri)),
            (
                "range",
                Json::from_pairs([
                    ("start", Json::from_pairs([("line", Json::int(l)), ("character", Json::int(c))])),
                    ("end", Json::from_pairs([("line", Json::int(l)), ("character", Json::int(c + sym.name.len() as i64))])),
                ]),
            ),
        ])
    }

    fn handle_references(&self, params: &Json) -> Json {
        let Some((uri, line, col)) = self.doc_pos(params) else {
            return Json::Arr(Vec::new());
        };
        let Some(text) = self.docs.get(uri) else {
            return Json::Arr(Vec::new());
        };
        let Some(word) = word_at(text, line, col) else {
            return Json::Arr(Vec::new());
        };
        let locs: Vec<Json> = find_ident_ranges(text, &word)
            .into_iter()
            .map(|(l, s, e)| {
                Json::from_pairs([
                    ("uri", Json::Str(uri.to_string())),
                    (
                        "range",
                        Json::from_pairs([
                            ("start", Json::from_pairs([("line", Json::int(l as i64)), ("character", Json::int(s as i64))])),
                            ("end", Json::from_pairs([("line", Json::int(l as i64)), ("character", Json::int(e as i64))])),
                        ]),
                    ),
                ])
            })
            .collect();
        Json::Arr(locs)
    }

    fn handle_rename(&self, params: &Json) -> Json {
        let Some((uri, line, col)) = self.doc_pos(params) else {
            return Json::Null;
        };
        let Some(new_name) = params.get("newName").and_then(|v| v.as_str()) else {
            return Json::Null;
        };
        if !is_valid_ident(new_name) {
            return Json::Null;
        }
        let Some(text) = self.docs.get(uri) else {
            return Json::Null;
        };
        let Some(word) = word_at(text, line, col) else {
            return Json::Null;
        };
        let edits: Vec<Json> = find_ident_ranges(text, &word)
            .into_iter()
            .map(|(l, s, e)| {
                Json::from_pairs([
                    (
                        "range",
                        Json::from_pairs([
                            ("start", Json::from_pairs([("line", Json::int(l as i64)), ("character", Json::int(s as i64))])),
                            ("end", Json::from_pairs([("line", Json::int(l as i64)), ("character", Json::int(e as i64))])),
                        ]),
                    ),
                    ("newText", Json::Str(new_name.to_string())),
                ])
            })
            .collect();
        Json::from_pairs([(
            "changes",
            Json::from_pairs([(uri, Json::Arr(edits))]),
        )])
    }

    fn handle_document_symbol(&self, params: &Json) -> Json {
        let Some(uri) = params
            .get("textDocument")
            .and_then(|td| td.get("uri"))
            .and_then(|v| v.as_str())
        else {
            return Json::Arr(Vec::new());
        };
        let Some(analysis) = self.analyses.get(uri) else {
            return Json::Arr(Vec::new());
        };
        let syms: Vec<Json> = analysis.local_symbols.iter().map(sym_to_doc_json).collect();
        Json::Arr(syms)
    }

    fn handle_formatting(&self, params: &Json) -> Json {
        let Some(uri) = params
            .get("textDocument")
            .and_then(|td| td.get("uri"))
            .and_then(|v| v.as_str())
        else {
            return Json::Arr(Vec::new());
        };
        let Some(text) = self.docs.get(uri) else {
            return Json::Arr(Vec::new());
        };
        let formatted = format_source(text);
        let line_count = text.lines().count() as i64;
        Json::Arr(vec![Json::from_pairs([
            (
                "range",
                Json::from_pairs([
                    ("start", Json::from_pairs([("line", Json::int(0)), ("character", Json::int(0))])),
                    ("end", Json::from_pairs([("line", Json::int(line_count + 1)), ("character", Json::int(0))])),
                ]),
            ),
            ("newText", Json::Str(formatted)),
        ])])
    }

    fn handle_signature_help(&self, params: &Json) -> Json {
        let Some((uri, line, col)) = self.doc_pos(params) else {
            return Json::Null;
        };
        let Some(text) = self.docs.get(uri) else {
            return Json::Null;
        };
        let Some((recv, callee, active_param)) = call_site_at(text, line, col) else {
            return Json::Null;
        };
        let Some(a) = self.analyses.get(uri) else {
            return Json::Null;
        };
        let resolved_owner = recv.as_deref().map(|r| a.resolve_receiver_type(r));
        let sym = if let Some(ref owner) = resolved_owner {
            a.symbols
                .iter()
                .find(|s| s.owner.as_deref() == Some(owner.as_str()) && s.name == callee)
        } else {
            None
        }
        .or_else(|| a.symbols.iter().find(|s| s.name == callee && !s.params.is_empty()))
        .or_else(|| a.symbols.iter().find(|s| s.name == callee));
        let Some(sym) = sym else {
            return Json::Null;
        };
        let pjson: Vec<Json> = sym
            .params
            .iter()
            .map(|p| Json::from_pairs([("label", Json::Str(p.clone()))]))
            .collect();
        Json::from_pairs([
            (
                "signatures",
                Json::Arr(vec![Json::from_pairs([
                    ("label", Json::Str(sym.detail.clone())),
                    ("parameters", Json::Arr(pjson)),
                ])]),
            ),
            ("activeSignature", Json::int(0)),
            ("activeParameter", Json::int(active_param as i64)),
        ])
    }

    fn handle_semantic_tokens(&self, params: &Json) -> Json {
        let Some(uri) = params
            .get("textDocument")
            .and_then(|td| td.get("uri"))
            .and_then(|v| v.as_str())
        else {
            return Json::from_pairs([("data", Json::Arr(Vec::new()))]);
        };
        let (Some(text), Some(analysis)) = (self.docs.get(uri), self.analyses.get(uri)) else {
            return Json::from_pairs([("data", Json::Arr(Vec::new()))]);
        };
        let data: Vec<Json> = encode_semantic_tokens(text, analysis)
            .into_iter()
            .map(Json::int)
            .collect();
        Json::from_pairs([("data", Json::Arr(data))])
    }
}

fn sym_to_doc_json(s: &Symbol) -> Json {
    let l = s.line.saturating_sub(1) as i64;
    let c = s.col.saturating_sub(1) as i64;
    let range = Json::from_pairs([
        ("start", Json::from_pairs([("line", Json::int(l)), ("character", Json::int(c))])),
        ("end", Json::from_pairs([("line", Json::int(l)), ("character", Json::int(c + s.name.len() as i64))])),
    ]);
    let children: Vec<Json> = s.children.iter().map(sym_to_doc_json).collect();
    Json::from_pairs([
        ("name", Json::Str(s.name.clone())),
        ("detail", Json::Str(s.detail.clone())),
        ("kind", Json::int(s.kind.lsp_symbol_kind())),
        ("range", range.clone()),
        ("selectionRange", range),
        ("children", Json::Arr(children)),
    ])
}

fn completion_list(items: Vec<Json>) -> Json {
    Json::from_pairs([
        ("isIncomplete", Json::Bool(false)),
        ("items", Json::Arr(items)),
    ])
}

fn completion_item(sym: &Symbol) -> Json {
    let mut item = Json::from_pairs([
        ("label", Json::Str(sym.name.clone())),
        ("kind", Json::int(sym.kind.lsp_completion_kind())),
        ("detail", Json::Str(sym.detail.clone())),
    ]);
    if matches!(sym.kind, SymKind::Function | SymKind::Method) && !sym.param_names.is_empty() {
        let placeholders: Vec<String> = sym
            .param_names
            .iter()
            .enumerate()
            .map(|(i, n)| format!("${{{}:{}}}", i + 1, n))
            .collect();
        item.insert(
            "insertText",
            Json::Str(format!("{}({})", sym.name, placeholders.join(", "))),
        );
        item.insert("insertTextFormat", Json::int(2)); // Snippet
    }
    item
}

fn send_result<W: Write>(writer: &mut W, id: Json, result: Json) -> Result<(), String> {
    let resp = Json::from_pairs([
        ("jsonrpc", Json::Str("2.0".to_string())),
        ("id", id),
        ("result", result),
    ]);
    write_message(writer, &resp)
}
