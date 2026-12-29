package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func sendMsg(t *testing.T, buf *bytes.Buffer, msg any) {
	t.Helper()
	if err := WriteMessage(buf, msg); err != nil {
		t.Fatalf("WriteMessage failed: %v", err)
	}
}

func readAllMsgs(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	r := bufio.NewReader(bytes.NewReader(data))
	var out []map[string]any
	for {
		body, err := ReadMessage(r)
		if err != nil {
			break
		}
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		out = append(out, m)
	}
	return out
}

func TestLSPFullLifecycle(t *testing.T) {
	var in, out bytes.Buffer
	uri := PathToURI("/tmp/marsh_lsp_sample.mr")

	// 1. initialize
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{},
	})

	// 2. didOpen with a type error
	badSrc := "int main() {\n    int x = \"oops\";\n    return x;\n}\n"
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri, "text": badSrc},
		},
	})

	// 3. didChange with valid OOP code
	goodSrc := `class User(pub string Name) {
pub string Greet() => $"Hi, {Name}";
}

int main() {
    var u = new User("Ada");
    println(u.Greet());
    return 0;
}
`
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didChange",
		"params": map[string]any{
			"textDocument":   map[string]any{"uri": uri},
			"contentChanges": []map[string]any{{"text": goodSrc}},
		},
	})

	// 4. hover on User
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/hover",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 5, "character": 17},
		},
	})

	// 5. documentSymbol
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "textDocument/documentSymbol",
		"params":  map[string]any{"textDocument": map[string]any{"uri": uri}},
	})

	// 6. formatting
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "textDocument/formatting",
		"params":  map[string]any{"textDocument": map[string]any{"uri": uri}},
	})

	// 7. dot completion on `u.`
	dotSrc := goodSrc + "\n// u."
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didChange",
		"params": map[string]any{
			"textDocument":   map[string]any{"uri": uri},
			"contentChanges": []map[string]any{{"text": dotSrc}},
		},
	})
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "textDocument/completion",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 10, "character": 5},
		},
	})

	// 8. shutdown + exit
	sendMsg(t, &in, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "shutdown"})
	sendMsg(t, &in, map[string]any{"jsonrpc": "2.0", "method": "exit"})

	if err := NewServer(&out).Serve(&in); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	msgs := readAllMsgs(t, out.Bytes())
	if len(msgs) < 7 {
		t.Fatalf("expected at least 7 messages, got %d", len(msgs))
	}

	// Verify first publishDiagnostics reported the type error.
	diagParams := msgs[1]["params"].(map[string]any)
	diags := diagParams["diagnostics"].([]any)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic for badSrc, got %v", diags)
	}

	// Verify second publishDiagnostics cleared diagnostics.
	diagParams2 := msgs[2]["params"].(map[string]any)
	diags2 := diagParams2["diagnostics"].([]any)
	if len(diags2) != 0 {
		t.Fatalf("expected 0 diagnostics for goodSrc, got %v", diags2)
	}

	// Verify hover returned User class info.
	hoverRes := msgs[3]["result"].(map[string]any)
	contents := hoverRes["contents"].(map[string]any)["value"].(string)
	if !strings.Contains(contents, "class User") {
		t.Errorf("expected hover to contain 'class User', got %q", contents)
	}

	// Verify documentSymbol returned User and main.
	syms := msgs[4]["result"].([]any)
	if len(syms) != 2 {
		t.Fatalf("expected 2 document symbols, got %d", len(syms))
	}

	// Verify formatting produced a text edit.
	edits := msgs[5]["result"].([]any)
	if len(edits) != 1 {
		t.Fatalf("expected 1 formatting edit, got %d", len(edits))
	}

	// Verify dot completion on `u.` suggested Greet and Name.
	compMsg := msgs[7]["result"].(map[string]any)
	compItems := compMsg["items"].([]any)
	foundGreet := false
	for _, it := range compItems {
		if it.(map[string]any)["label"] == "Greet" {
			foundGreet = true
		}
	}
	if !foundGreet {
		t.Errorf("expected dot completion on 'u.' to include 'Greet', got %v", compItems)
	}
}
