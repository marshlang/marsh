package bytecode

import (
	"fmt"
	"strings"
)

// OpCode identifies a single VM instruction.
type OpCode byte

const (
	OpConst OpCode = iota
	OpNull
	OpTrue
	OpFalse
	OpPop
	OpDup

	OpLoadLocal
	OpStoreLocal
	OpNewCell
	OpGetCell
	OpSetCell

	OpNewObj
	OpGetField
	OpSetField
	OpGetStatic
	OpSetStatic

	OpNewList
	OpNewMap
	OpNewTuple
	OpGetIndex
	OpSetIndex
	OpSlice

	OpAdd
	OpSub
	OpMul
	OpDiv
	OpMod
	OpNeg
	OpNot
	OpEq
	OpNeq
	OpLt
	OpLte
	OpGt
	OpGte
	OpConcat

	OpJump
	OpJumpIfFalse
	OpJumpIfErr // pops nothing; if top is Err, leaves Err on stack and jumps; else unwraps nothing and continues
	OpJumpIfOk  // if top is NOT Err, jumps over error handler; else leaves Err on stack and falls through

	OpCall
	OpCallMethod
	OpCallNative
	OpMakeClosure
	OpCallIndirect
	OpSpawn
	OpNewChan
	OpReturn
	OpFail
	OpPropagate // if top is Err, returns Err from current frame; else continues
	OpIsType    // pops value, pushes bool whether it matches type name constant A
)

var opNames = map[OpCode]string{
	OpConst:       "CONST",
	OpNull:        "NULL",
	OpTrue:        "TRUE",
	OpFalse:       "FALSE",
	OpPop:         "POP",
	OpDup:         "DUP",
	OpLoadLocal:   "LOAD_LOCAL",
	OpStoreLocal:  "STORE_LOCAL",
	OpNewCell:     "NEW_CELL",
	OpGetCell:     "GET_CELL",
	OpSetCell:     "SET_CELL",
	OpNewObj:      "NEW_OBJ",
	OpGetField:    "GET_FIELD",
	OpSetField:    "SET_FIELD",
	OpGetStatic:   "GET_STATIC",
	OpSetStatic:   "SET_STATIC",
	OpNewList:     "NEW_LIST",
	OpNewMap:      "NEW_MAP",
	OpNewTuple:    "NEW_TUPLE",
	OpGetIndex:    "GET_INDEX",
	OpSetIndex:    "SET_INDEX",
	OpSlice:       "SLICE",
	OpAdd:         "ADD",
	OpSub:         "SUB",
	OpMul:         "MUL",
	OpDiv:         "DIV",
	OpMod:         "MOD",
	OpNeg:         "NEG",
	OpNot:         "NOT",
	OpEq:          "EQ",
	OpNeq:         "NEQ",
	OpLt:          "LT",
	OpLte:         "LTE",
	OpGt:          "GT",
	OpGte:         "GTE",
	OpConcat:      "CONCAT",
	OpJump:        "JUMP",
	OpJumpIfFalse: "JUMP_IF_FALSE",
	OpJumpIfErr:   "JUMP_IF_ERR",
	OpJumpIfOk:    "JUMP_IF_OK",
	OpCall:         "CALL",
	OpCallMethod:   "CALL_METHOD",
	OpCallNative:   "CALL_NATIVE",
	OpMakeClosure:  "MAKE_CLOSURE",
	OpCallIndirect: "CALL_INDIRECT",
	OpSpawn:        "SPAWN",
	OpNewChan:      "NEW_CHAN",
	OpReturn:       "RETURN",
	OpFail:        "FAIL",
	OpPropagate:   "PROPAGATE",
	OpIsType:      "IS_TYPE",
}

func (op OpCode) String() string {
	if s, ok := opNames[op]; ok {
		return s
	}
	return fmt.Sprintf("OP(%d)", op)
}

// ValueKind identifies the runtime value tag.
type ValueKind byte

const (
	ValNull ValueKind = iota
	ValInt
	ValFloat
	ValBool
	ValChar
	ValString
	ValEnum
	ValError
	ValObject
	ValList
	ValMap
	ValTuple
	ValClosure
	ValCell
	ValTask
	ValChan
)

// EnumVal represents a runtime enum or @error enum value.
type EnumVal struct {
	EnumName string
	Variant  string
	Ordinal  int
}

// ObjectVal represents a heap-allocated class or record instance.
type ObjectVal struct {
	ClassName    string
	IsRecord     bool
	RecordFields []string
	Fields       map[string]Value
}

// ListVal is a reference-typed dynamic list backing List<T>.
type ListVal struct {
	Items []Value
}

// ClosureVal represents a first-class function/lambda with captured values.
type ClosureVal struct {
	FuncIndex int
	Captures  []Value
}

// CellVal is a heap-allocated mutable box for variables captured by closures.
type CellVal struct {
	Val Value
}

// TaskVal represents a running spawned goroutine producing a single value.
type TaskVal struct {
	Done chan Value
	Err  chan error
}

func (TaskVal) GobEncode() ([]byte, error)   { return nil, nil }
func (*TaskVal) GobDecode(b []byte) error    { return nil }

// ChanVal represents a typed FIFO channel for communication between tasks.
type ChanVal struct {
	Ch chan Value
}

func (ChanVal) GobEncode() ([]byte, error)   { return nil, nil }
func (*ChanVal) GobDecode(b []byte) error    { return nil }

// Value is a tagged runtime value shared between constants and the VM stack.
type Value struct {
	Kind    ValueKind
	Int     int64
	Float   float64
	Bool    bool
	Char    rune
	Str     string
	Enum    EnumVal
	Obj     *ObjectVal
	List    *ListVal
	Map     map[string]Value
	Tuple   []Value
	Closure *ClosureVal
	Cell    *CellVal
	Task    *TaskVal
	Chan    *ChanVal
}

func NullValue() Value                { return Value{Kind: ValNull} }
func IntValue(v int64) Value          { return Value{Kind: ValInt, Int: v} }
func FloatValue(v float64) Value      { return Value{Kind: ValFloat, Float: v} }
func BoolValue(v bool) Value          { return Value{Kind: ValBool, Bool: v} }
func CharValue(v rune) Value          { return Value{Kind: ValChar, Char: v} }
func StringValue(v string) Value      { return Value{Kind: ValString, Str: v} }
func EnumValue(name, variant string, ord int) Value {
	return Value{Kind: ValEnum, Enum: EnumVal{EnumName: name, Variant: variant, Ordinal: ord}}
}
func ErrorValue(inner Value) Value {
	return Value{Kind: ValError, Enum: inner.Enum, Str: inner.Str, Int: inner.Int}
}

// UnwrapError returns the underlying enum/value wrapped by a ValError.
func (v Value) UnwrapError() Value {
	if v.Kind == ValError {
		return Value{Kind: ValEnum, Enum: v.Enum}
	}
	return v
}

// String formats a runtime value for printing and string interpolation.
func (v Value) String() string {
	switch v.Kind {
	case ValNull:
		return "null"
	case ValInt:
		return fmt.Sprintf("%d", v.Int)
	case ValFloat:
		return fmt.Sprintf("%g", v.Float)
	case ValBool:
		if v.Bool {
			return "true"
		}
		return "false"
	case ValChar:
		return string(v.Char)
	case ValString:
		return v.Str
	case ValEnum:
		return v.Enum.EnumName + "." + v.Enum.Variant
	case ValError:
		return "error(" + v.Enum.EnumName + "." + v.Enum.Variant + ")"
	case ValObject:
		if v.Obj == nil {
			return "null"
		}
		if v.Obj.IsRecord {
			parts := make([]string, len(v.Obj.RecordFields))
			for i, name := range v.Obj.RecordFields {
				parts[i] = fmt.Sprintf("%s = %s", name, v.Obj.Fields[name].String())
			}
			return fmt.Sprintf("%s { %s }", v.Obj.ClassName, strings.Join(parts, ", "))
		}
		return fmt.Sprintf("<%s>", v.Obj.ClassName)
	case ValList:
		if v.List == nil {
			return "[]"
		}
		parts := make([]string, len(v.List.Items))
		for i, el := range v.List.Items {
			parts[i] = el.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case ValMap:
		parts := make([]string, 0, len(v.Map))
		for k, val := range v.Map {
			parts = append(parts, fmt.Sprintf("%s: %s", k, val.String()))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case ValTuple:
		parts := make([]string, len(v.Tuple))
		for i, el := range v.Tuple {
			parts[i] = el.String()
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case ValClosure:
		return fmt.Sprintf("<fn#%d>", v.Closure.FuncIndex)
	case ValCell:
		if v.Cell == nil {
			return "null"
		}
		return v.Cell.Val.String()
	case ValTask:
		return "<task>"
	case ValChan:
		return "<chan>"
	default:
		return "<unknown>"
	}
}

// Instruction is a decoded bytecode instruction with up to two operands.
type Instruction struct {
	Op   OpCode
	A    int
	B    int
	Line int
}

// FuncInfo is a compiled function or method.
type FuncInfo struct {
	Name       string
	Arity      int
	LocalCount int
	IsTest     bool
	TestName   string
	IsSkip     bool
	SkipReason string
	Code       []Instruction
	Constants  []Value
}

// AddConst appends a constant and returns its index.
func (f *FuncInfo) AddConst(v Value) int {
	f.Constants = append(f.Constants, v)
	return len(f.Constants) - 1
}

// Emit appends an instruction and returns its offset.
func (f *FuncInfo) Emit(op OpCode, a, b, line int) int {
	f.Code = append(f.Code, Instruction{Op: op, A: a, B: b, Line: line})
	return len(f.Code) - 1
}

// ClassInfo stores runtime metadata for a compiled class.
type ClassInfo struct {
	Name       string
	BaseName   string
	IsRecord   bool
	Interfaces []string
	Fields     []string
	PrimaryCnt int
	Methods    map[string]int // method name -> module Functions index
}

// Module is the compiled bytecode unit executed by the VM.
type Module struct {
	Functions  []*FuncInfo
	FuncIndex  map[string]int
	Classes    []*ClassInfo
	ClassIndex map[string]int
	MainIndex  int
	InitIndex  int // optional static field initializer function (-1 if none)
}

// Disassemble produces a human-readable dump of the compiled module.
func Disassemble(m *Module) string {
	var b strings.Builder
	for i, fn := range m.Functions {
		fmt.Fprintf(&b, "== [%d] %s (arity=%d, locals=%d) ==\n", i, fn.Name, fn.Arity, fn.LocalCount)
		for pc, ins := range fn.Code {
			fmt.Fprintf(&b, "  %04d  line %-4d  %-14s %d %d", pc, ins.Line, ins.Op, ins.A, ins.B)
			if ins.Op == OpConst && ins.A >= 0 && ins.A < len(fn.Constants) {
				fmt.Fprintf(&b, "  ; %s", fn.Constants[ins.A].String())
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return b.String()
}
