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
	t.Setenv("MARSH_STD", "../../std")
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
	goodSrc := `use System.Console;

class User(pub string Name) {
pub string Greet() => $"Hi, {Name}";
}

int main() {
    var u = new User("Ada");
    Console.WriteLine(u.Greet());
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
			"position":     map[string]any{"line": 7, "character": 17},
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
			"position":     map[string]any{"line": 12, "character": 5},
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

func TestLSPSemanticTokensAndNavigation(t *testing.T) {
	t.Setenv("MARSH_STD", "../../std")
	var in, out bytes.Buffer
	uri := PathToURI("/tmp/marsh_lsp_nav.mr")

	src := `class User(pub string Name) {
    pub string Greet(string prefix) => $"{prefix}, {Name}";
}

int main() {
    var u = new User("Ada");
    Console.WriteLine(u.Greet("Hi"));
    // use 
    // u?.
    // u.Greet("Hi", 
    return 0;
}
`
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri, "text": src},
		},
	})
	// 1: semanticTokens/full
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "textDocument/semanticTokens/full",
		"params":  map[string]any{"textDocument": map[string]any{"uri": uri}},
	})
	// 2: definition on `Greet` in `u.Greet("Hi")` (line 6, char 25)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/definition",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 6, "character": 25},
		},
	})
	// 3: definition on local var `u` (line 6, char 22)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "textDocument/definition",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 6, "character": 22},
		},
	})
	// 4: hover on `u.Greet` (line 6, char 25)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "textDocument/hover",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 6, "character": 25},
		},
	})
	// 5: completion after `use ` (line 7, char 11)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "textDocument/completion",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 7, "character": 11},
		},
	})
	// 6: completion after `u?.` (line 8, char 10)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "textDocument/completion",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 8, "character": 10},
		},
	})
	// 7: signatureHelp inside `u.Greet("Hi", ` (line 9, char 21)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "textDocument/signatureHelp",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 9, "character": 21},
		},
	})
	sendMsg(t, &in, map[string]any{"jsonrpc": "2.0", "method": "exit"})

	if err := NewServer(&out).Serve(&in); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}
	msgs := readAllMsgs(t, out.Bytes())
	if len(msgs) < 8 {
		t.Fatalf("expected 8 messages, got %d", len(msgs))
	}

	// Semantic tokens must be non-empty and a multiple of 5.
	semData := msgs[1]["result"].(map[string]any)["data"].([]any)
	if len(semData) == 0 || len(semData)%5 != 0 {
		t.Fatalf("expected non-empty semantic token 5-tuples, got len=%d", len(semData))
	}

	// Definition on u.Greet should jump to line 1.
	defGreet := msgs[2]["result"].(map[string]any)
	greetLine := int(defGreet["range"].(map[string]any)["start"].(map[string]any)["line"].(float64))
	if greetLine != 1 {
		t.Errorf("expected definition of u.Greet on line 1, got %d", greetLine)
	}

	// Definition on local var u should jump to line 5.
	defU := msgs[3]["result"].(map[string]any)
	uLine := int(defU["range"].(map[string]any)["start"].(map[string]any)["line"].(float64))
	if uLine != 5 {
		t.Errorf("expected definition of local var u on line 5, got %d", uLine)
	}

	// Hover on u.Greet should show method signature.
	hoverGreet := msgs[4]["result"].(map[string]any)["contents"].(map[string]any)["value"].(string)
	if !strings.Contains(hoverGreet, "Greet(string prefix)") {
		t.Errorf("expected hover to contain 'Greet(string prefix)', got %q", hoverGreet)
	}

	// Completion after `u?.` should include Greet.
	safeItems := msgs[6]["result"].(map[string]any)["items"].([]any)
	foundGreet := false
	for _, it := range safeItems {
		if it.(map[string]any)["label"] == "Greet" {
			foundGreet = true
		}
	}
	if !foundGreet {
		t.Errorf("expected safe-dot completion on 'u?.' to include 'Greet', got %v", safeItems)
	}

	// Signature help inside u.Greet("Hi", should return Greet signature.
	sigRes := msgs[7]["result"].(map[string]any)
	sigs := sigRes["signatures"].([]any)
	if len(sigs) != 1 || !strings.Contains(sigs[0].(map[string]any)["label"].(string), "Greet(string prefix)") {
		t.Errorf("expected Greet signatureHelp, got %v", sigRes)
	}
}

func TestLSPRefactoringWarningsAndImportDef(t *testing.T) {
	t.Setenv("MARSH_STD", "../../std")
	var in, out bytes.Buffer
	uri := PathToURI("/tmp/marsh_lsp_refactor.mr")

	src := `use System.Console;
use System.Math;

int add(int a, int b) {
    var unusedVar = 99;
    return a + b;
}

int main() {
    var total = add(1, 2);
    Console.WriteLine(total);
    return 0;
}
`
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri, "text": src},
		},
	})
	// 1: go-to-definition on `use System.Console;` (line 0, char 12)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "textDocument/definition",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 0, "character": 12},
		},
	})
	// 2: references on `add` (line 3, char 5)
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/references",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 3, "character": 5},
		},
	})
	// 3: rename `add` -> `sum`
	sendMsg(t, &in, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "textDocument/rename",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 3, "character": 5},
			"newName":      "sum",
		},
	})
	sendMsg(t, &in, map[string]any{"jsonrpc": "2.0", "method": "exit"})

	if err := NewServer(&out).Serve(&in); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}
	msgs := readAllMsgs(t, out.Bytes())
	if len(msgs) < 4 {
		t.Fatalf("expected 4 messages, got %d", len(msgs))
	}

	// Verify warnings for unusedVar and unused import System.Math.
	diags := msgs[0]["params"].(map[string]any)["diagnostics"].([]any)
	foundUnusedVar := false
	foundUnusedImp := false
	for _, d := range diags {
		dm := d.(map[string]any)
		msg := dm["message"].(string)
		if strings.Contains(msg, "unused variable 'unusedVar'") && dm["severity"].(float64) == 2 {
			foundUnusedVar = true
		}
		if strings.Contains(msg, "unused import 'System.Math'") && dm["severity"].(float64) == 2 {
			foundUnusedImp = true
		}
	}
	if !foundUnusedVar || !foundUnusedImp {
		t.Errorf("expected unusedVar and unused System.Math warnings, got %v", diags)
	}

	// Verify go-to-def on `use System.Console;` jumps to System/Console.mr.
	defURI := msgs[1]["result"].(map[string]any)["uri"].(string)
	if !strings.HasSuffix(defURI, "System/Console.mr") {
		t.Errorf("expected import definition to end with System/Console.mr, got %q", defURI)
	}

	// Verify references found both declaration and call site.
	refs := msgs[2]["result"].([]any)
	if len(refs) != 2 {
		t.Errorf("expected 2 references for 'add', got %d: %v", len(refs), refs)
	}

	// Verify rename produced 2 text edits replacing 'add' with 'sum'.
	changes := msgs[3]["result"].(map[string]any)["changes"].(map[string]any)
	edits := changes[uri].([]any)
	if len(edits) != 2 || edits[0].(map[string]any)["newText"] != "sum" {
		t.Errorf("expected 2 rename edits to 'sum', got %v", edits)
	}
}
