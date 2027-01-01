use std::fs;
use std::path::{Path, PathBuf};

use marsh_frontend::{Lexer, Parser};

fn collect_mr_files(dir: &Path, out: &mut Vec<PathBuf>) {
    let Ok(entries) = fs::read_dir(dir) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        if path.is_dir() {
            collect_mr_files(&path, out);
        } else if path.extension().and_then(|s| s.to_str()) == Some("mr") {
            out.push(path);
        }
    }
}

#[test]
fn parses_all_repo_mr_files_cleanly() {
    let repo_root = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../..");
    let mut files = Vec::new();
    for sub in ["std", "examples", "tests"] {
        collect_mr_files(&repo_root.join(sub), &mut files);
    }
    files.sort();
    assert!(!files.is_empty(), "expected to find .mr files in repo");

    let mut failures = Vec::new();
    for path in &files {
        let src = fs::read_to_string(path).unwrap();
        let display = path.strip_prefix(&repo_root).unwrap_or(path).display().to_string();
        let (tokens, lex_errs) = Lexer::new(&display, &src).tokenize();
        if !lex_errs.is_empty() {
            for e in lex_errs {
                failures.push(e.to_string());
            }
            continue;
        }
        let (_file, parse_errs) = Parser::new(&display, tokens).parse_file();
        for e in parse_errs {
            failures.push(e.to_string());
        }
    }

    assert!(
        failures.is_empty(),
        "failed to parse {} error(s) across {} files:\n{}",
        failures.len(),
        files.len(),
        failures.join("\n")
    );
}
