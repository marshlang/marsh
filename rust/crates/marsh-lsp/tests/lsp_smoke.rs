use std::io::Cursor;

use marsh_lsp::json::Json;
use marsh_lsp::rpc::{read_message, write_message};
use marsh_lsp::Server;

fn send(buf: &mut Vec<u8>, msg: Json) {
    write_message(buf, &msg).unwrap();
}

#[test]
fn lsp_full_lifecycle_smoke() {
    let mut input = Vec::new();
    let uri = "file:///tmp/marsh_lsp_smoke.mr";
    let src = "\
int Add(int a, int b) {
    return a + b;
}

int main() {
    var x = Add(1, 2);
    return x;
}
";

    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(1)),
            ("method", Json::Str("initialize".to_string())),
            ("params", Json::obj()),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("method", Json::Str("textDocument/didOpen".to_string())),
            (
                "params",
                Json::from_pairs([(
                    "textDocument",
                    Json::from_pairs([
                        ("uri", Json::Str(uri.to_string())),
                        ("text", Json::Str(src.to_string())),
                    ]),
                )]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(2)),
            ("method", Json::Str("textDocument/documentSymbol".to_string())),
            (
                "params",
                Json::from_pairs([(
                    "textDocument",
                    Json::from_pairs([("uri", Json::Str(uri.to_string()))]),
                )]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(3)),
            ("method", Json::Str("textDocument/hover".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("textDocument", Json::from_pairs([("uri", Json::Str(uri.to_string()))])),
                    ("position", Json::from_pairs([("line", Json::int(5)), ("character", Json::int(13))])),
                ]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(4)),
            ("method", Json::Str("textDocument/definition".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("textDocument", Json::from_pairs([("uri", Json::Str(uri.to_string()))])),
                    ("position", Json::from_pairs([("line", Json::int(5)), ("character", Json::int(13))])),
                ]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(5)),
            ("method", Json::Str("textDocument/signatureHelp".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("textDocument", Json::from_pairs([("uri", Json::Str(uri.to_string()))])),
                    ("position", Json::from_pairs([("line", Json::int(5)), ("character", Json::int(19))])),
                ]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(6)),
            ("method", Json::Str("textDocument/semanticTokens/full".to_string())),
            (
                "params",
                Json::from_pairs([(
                    "textDocument",
                    Json::from_pairs([("uri", Json::Str(uri.to_string()))]),
                )]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(7)),
            ("method", Json::Str("textDocument/references".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("textDocument", Json::from_pairs([("uri", Json::Str(uri.to_string()))])),
                    ("position", Json::from_pairs([("line", Json::int(5)), ("character", Json::int(13))])),
                ]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(8)),
            ("method", Json::Str("textDocument/rename".to_string())),
            (
                "params",
                Json::from_pairs([
                    ("textDocument", Json::from_pairs([("uri", Json::Str(uri.to_string()))])),
                    ("position", Json::from_pairs([("line", Json::int(5)), ("character", Json::int(13))])),
                    ("newName", Json::Str("Sum".to_string())),
                ]),
            ),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("id", Json::int(9)),
            ("method", Json::Str("shutdown".to_string())),
            ("params", Json::Null),
        ]),
    );
    send(
        &mut input,
        Json::from_pairs([
            ("jsonrpc", Json::Str("2.0".to_string())),
            ("method", Json::Str("exit".to_string())),
        ]),
    );

    let mut reader = Cursor::new(input);
    let mut output = Vec::new();
    let mut server = Server::new();
    server.serve(&mut reader, &mut output).unwrap();
    assert!(server.shutdown_requested());

    let mut out_reader = Cursor::new(output);
    let mut msgs = Vec::new();
    while let Some(m) = read_message(&mut out_reader).unwrap() {
        msgs.push(m);
    }

    // 1. initialize
    assert_eq!(msgs[0].get("id").and_then(|v| v.as_i64()), Some(1));
    assert!(msgs[0].get("result").and_then(|r| r.get("capabilities")).is_some());

    // 2. publishDiagnostics (clean file -> 0 diagnostics)
    assert_eq!(msgs[1].get("method").and_then(|v| v.as_str()), Some("textDocument/publishDiagnostics"));
    assert_eq!(msgs[1].get("params").unwrap().get("diagnostics").unwrap().as_arr().unwrap().len(), 0);

    // 3. documentSymbol (Add + main)
    let syms = msgs[2].get("result").unwrap().as_arr().unwrap();
    assert_eq!(syms.len(), 2);

    // 4. hover on Add
    let hover = msgs[3].get("result").unwrap().get("contents").unwrap().get("value").unwrap().as_str().unwrap();
    assert!(hover.contains("int Add(int a, int b)"));

    // 5. definition of Add
    let def_line = msgs[4].get("result").unwrap().get("range").unwrap().get("start").unwrap().get("line").unwrap().as_i64();
    assert_eq!(def_line, Some(0));

    // 6. signatureHelp on Add(1, |
    let active_param = msgs[5].get("result").unwrap().get("activeParameter").and_then(|v| v.as_i64());
    assert_eq!(active_param, Some(1));

    // 7. semanticTokens non-empty and multiple of 5
    let sem = msgs[6].get("result").unwrap().get("data").unwrap().as_arr().unwrap();
    assert!(!sem.is_empty());
    assert_eq!(sem.len() % 5, 0);

    // 8. references to Add (2 occurrences)
    let refs = msgs[7].get("result").unwrap().as_arr().unwrap();
    assert_eq!(refs.len(), 2);

    // 9. rename Add -> Sum (2 edits)
    let edits = msgs[8].get("result").unwrap().get("changes").unwrap().get(uri).unwrap().as_arr().unwrap();
    assert_eq!(edits.len(), 2);

    // 10. shutdown ack
    assert_eq!(msgs[9].get("id").and_then(|v| v.as_i64()), Some(9));
}
