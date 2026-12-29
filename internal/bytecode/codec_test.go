package bytecode

import (
	"strings"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	mod := &Module{
		FuncIndex:  map[string]int{"main": 0},
		ClassIndex: map[string]int{},
		MainIndex:  0,
		Functions: []*FuncInfo{
			{
				Name:       "main",
				Arity:      0,
				LocalCount: 0,
				Constants:  []Value{IntValue(42)},
				Code: []Instruction{
					{Op: OpConst, A: 0, B: 0, Line: 1},
					{Op: OpReturn, A: 0, B: 0, Line: 1},
				},
			},
		},
	}

	data, err := Encode(mod)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	decoded, err := Decode(data)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if decoded.MainIndex != 0 || len(decoded.Functions) != 1 {
		t.Fatalf("unexpected decoded module: %+v", decoded)
	}
	if decoded.Functions[0].Constants[0].Int != 42 {
		t.Errorf("got constant %v, want 42", decoded.Functions[0].Constants[0])
	}
	if Disassemble(decoded) != Disassemble(mod) {
		t.Errorf("disassembly mismatch after round-trip")
	}
}

func TestDecodeRejectsBadHeader(t *testing.T) {
	if _, err := Decode([]byte("NOPE!")); err == nil || !strings.Contains(err.Error(), "invalid .mrb header") {
		t.Fatalf("expected invalid header error, got: %v", err)
	}
	if _, err := Decode([]byte{'M', 'R', 'S', 'H', 99}); err == nil || !strings.Contains(err.Error(), "unsupported .mrb version") {
		t.Fatalf("expected unsupported version error, got: %v", err)
	}
}
