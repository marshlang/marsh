use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};

use marsh_frontend::ast::{Decl, ImportDecl};
use marsh_frontend::{Lexer, Parser, Span};

#[derive(Debug, Clone)]
pub struct LoadedProgram {
    pub entry_path: String,
    pub decls: Vec<Decl>,
    pub aliases: HashMap<String, HashMap<String, String>>,
    pub unqualified: HashMap<String, Vec<String>>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum VisitState {
    Visiting,
    Visited,
}

struct Loader<'a> {
    root_dir: PathBuf,
    std_dir: Option<PathBuf>,
    overlays: &'a HashMap<PathBuf, String>,
    states: HashMap<PathBuf, VisitState>,
    stack: Vec<PathBuf>,
    decls: Vec<Decl>,
    aliases: HashMap<String, HashMap<String, String>>,
    unqualified: HashMap<String, Vec<String>>,
}

/// Loads `entry_path` and all transitively imported `.mr` files (including `System.*`
/// and directory package imports like `use System;`) in topological order.
pub fn load_file(entry_path: &Path, std_dir: Option<&Path>) -> Result<LoadedProgram, String> {
    let empty = HashMap::new();
    load_file_with_overlays(entry_path, std_dir, &empty)
}

/// Like `load_file`, but prefers in-memory contents from `overlays` (keyed by
/// canonical or exact path) over reading files from disk.
pub fn load_file_with_overlays(
    entry_path: &Path,
    std_dir: Option<&Path>,
    overlays: &HashMap<PathBuf, String>,
) -> Result<LoadedProgram, String> {
    let abs_entry = fs::canonicalize(entry_path).unwrap_or_else(|_| entry_path.to_path_buf());
    if !overlays.contains_key(&abs_entry) && !overlays.contains_key(entry_path) && !abs_entry.is_file() {
        return Err(format!("error: cannot resolve '{}'", entry_path.display()));
    }
    let root_dir = abs_entry
        .parent()
        .unwrap_or_else(|| Path::new("."))
        .to_path_buf();
    let display_entry = entry_path.to_string_lossy().to_string();

    let mut loader = Loader {
        root_dir,
        std_dir: std_dir.map(|p| p.to_path_buf()),
        overlays,
        states: HashMap::new(),
        stack: Vec::new(),
        decls: Vec::new(),
        aliases: HashMap::new(),
        unqualified: HashMap::new(),
    };
    loader.visit(&abs_entry, &display_entry)?;

    Ok(LoadedProgram {
        entry_path: display_entry,
        decls: loader.decls,
        aliases: loader.aliases,
        unqualified: loader.unqualified,
    })
}

impl<'a> Loader<'a> {
    fn visit(&mut self, abs_path: &Path, display_path: &str) -> Result<(), String> {
        match self.states.get(abs_path) {
            Some(VisitState::Visited) => return Ok(()),
            Some(VisitState::Visiting) => {
                let mut parts = Vec::new();
                let mut started = false;
                for p in &self.stack {
                    if p == abs_path {
                        started = true;
                    }
                    if started {
                        parts.push(
                            p.file_name()
                                .unwrap_or_default()
                                .to_string_lossy()
                                .to_string(),
                        );
                    }
                }
                parts.push(
                    abs_path
                        .file_name()
                        .unwrap_or_default()
                        .to_string_lossy()
                        .to_string(),
                );
                return Err(format!(
                    "import error: cyclic import detected: {}",
                    parts.join(" -> ")
                ));
            }
            None => {}
        }

        let src = if let Some(text) = self.overlays.get(abs_path) {
            text.clone()
        } else {
            fs::read_to_string(abs_path)
                .map_err(|e| format!("error: cannot read '{}': {}", display_path, e))?
        };

        let (tokens, lex_errs) = Lexer::new(display_path, &src).tokenize();
        if !lex_errs.is_empty() {
            let msgs: Vec<String> = lex_errs.iter().map(|e| e.to_string()).collect();
            return Err(msgs.join("\n"));
        }

        let (file, parse_errs) = Parser::new(display_path, tokens).parse_file();
        if !parse_errs.is_empty() {
            let msgs: Vec<String> = parse_errs.iter().map(|e| e.to_string()).collect();
            return Err(msgs.join("\n"));
        }

        self.states.insert(abs_path.to_path_buf(), VisitState::Visiting);
        self.stack.push(abs_path.to_path_buf());

        let cur_dir = abs_path.parent().unwrap_or_else(|| Path::new(".")).to_path_buf();
        for imp in &file.imports {
            let targets = self.resolve_import_targets(&cur_dir, imp)?;
            for (target_abs, target_display) in targets {
                if let Some(alias) = &imp.alias {
                    self.aliases
                        .entry(display_path.to_string())
                        .or_default()
                        .insert(alias.clone(), target_display.clone());
                } else {
                    self.unqualified
                        .entry(display_path.to_string())
                        .or_default()
                        .push(target_display.clone());
                }
                self.visit(&target_abs, &target_display)?;
            }
        }

        self.stack.pop();
        self.states.insert(abs_path.to_path_buf(), VisitState::Visited);
        self.decls.extend(file.decls);
        Ok(())
    }

    fn resolve_import_targets(
        &self,
        cur_dir: &Path,
        imp: &ImportDecl,
    ) -> Result<Vec<(PathBuf, String)>, String> {
        if imp.path.is_empty() {
            return Err(format_import_err(&imp.span, "empty import path"));
        }
        let mut rel_path = PathBuf::new();
        for seg in &imp.path {
            rel_path.push(seg);
        }
        let mut file_rel = rel_path.clone();
        if let Some(last) = imp.path.last() {
            file_rel.set_file_name(format!("{}.mr", last));
        }

        let mut roots = vec![cur_dir.to_path_buf(), self.root_dir.clone()];
        if imp.path[0] == "System" {
            if let Some(std_dir) = &self.std_dir {
                roots.insert(0, std_dir.clone());
            }
            if let Ok(std_env) = std::env::var("MARSH_STD") {
                if !std_env.is_empty() {
                    roots.insert(0, PathBuf::from(std_env));
                }
            }
            if let Ok(cwd) = std::env::current_dir() {
                roots.push(cwd.join("std"));
            }
            if let Ok(exe) = std::env::current_exe() {
                if let Some(dir) = exe.parent() {
                    roots.push(dir.join("std"));
                }
            }
        }

        // 1. Exact file match: `Foo/Bar.mr`
        for root in &roots {
            let cand = root.join(&file_rel);
            let abs = fs::canonicalize(&cand).unwrap_or_else(|_| cand.clone());
            if self.overlays.contains_key(&abs) || self.overlays.contains_key(&cand) || cand.is_file() {
                return Ok(vec![(abs, file_rel.to_string_lossy().to_string())]);
            }
        }

        // 2. Directory package match: `Foo/*.mr` (e.g. `use System;`)
        for root in &roots {
            let dir_cand = root.join(&rel_path);
            if !dir_cand.is_dir() {
                continue;
            }
            let Ok(entries) = fs::read_dir(&dir_cand) else {
                continue;
            };
            let mut files: Vec<(PathBuf, String)> = Vec::new();
            for entry in entries.flatten() {
                let p = entry.path();
                if p.is_file() && p.extension().and_then(|s| s.to_str()) == Some("mr") {
                    let name = entry.file_name();
                    let display = rel_path.join(name).to_string_lossy().to_string();
                    let abs = fs::canonicalize(&p).unwrap_or(p);
                    files.push((abs, display));
                }
            }
            files.sort_by(|a, b| a.1.cmp(&b.1));
            if !files.is_empty() {
                return Ok(files);
            }
        }

        Err(format_import_err(
            &imp.span,
            &format!(
                "cannot find module '{}' (looked for '{}')",
                imp.path.join("."),
                file_rel.display()
            ),
        ))
    }
}

fn format_import_err(span: &Span, msg: &str) -> String {
    format!("{}: import error: {}", span, msg)
}
