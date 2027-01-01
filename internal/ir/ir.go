package ir

import (
	"fmt"
	"strings"

	"github.com/marshlang/marsh/internal/token"
)

// TypeKind identifies the category of a resolved Marsh type.
type TypeKind int

const (
	TypeInvalid TypeKind = iota
	TypeVoid
	TypeInt
	TypeFloat
	TypeBool
	TypeChar
	TypeString
	TypeNull
	TypeAny
	TypeEnum
	TypeErrorEnum
	TypeClass
	TypeInterface
	TypeList
	TypeMap
	TypeTuple
	TypeFunc
	TypeTask
	TypeChan
	TypeNullable
	TypeErrorUnion
)

// Type is a resolved static type in Typed IR.
type Type struct {
	Kind     TypeKind
	Name     string
	Elem     *Type   // List<Elem>, Nullable Elem
	Key      *Type   // Map<Key, Val>
	Val      *Type   // Map<Key, Val>, ErrorUnion Val!Err
	Err      *Type   // ErrorUnion Val!Err
	Params   []*Type // Func<Params..., Ret>
	Ret      *Type   // Func<Params..., Ret>
	Tuple    []*Type // (T1, T2, ...)
	IsError  bool
	TypeArgs []*Type
}

// Predefined primitive types.
var (
	Invalid = &Type{Kind: TypeInvalid, Name: "<invalid>"}
	Void    = &Type{Kind: TypeVoid, Name: "void"}
	Int     = &Type{Kind: TypeInt, Name: "int"}
	Float   = &Type{Kind: TypeFloat, Name: "float"}
	Bool    = &Type{Kind: TypeBool, Name: "bool"}
	Char    = &Type{Kind: TypeChar, Name: "char"}
	String  = &Type{Kind: TypeString, Name: "string"}
	Null    = &Type{Kind: TypeNull, Name: "null"}
	Any     = &Type{Kind: TypeAny, Name: "any"}
)

func NewList(elem *Type) *Type {
	return &Type{Kind: TypeList, Name: "List", Elem: elem}
}

func NewMap(key, val *Type) *Type {
	return &Type{Kind: TypeMap, Name: "Map", Key: key, Val: val}
}

func NewFunc(params []*Type, ret *Type) *Type {
	return &Type{Kind: TypeFunc, Name: "Func", Params: params, Ret: ret}
}

func NewTuple(elems []*Type) *Type {
	return &Type{Kind: TypeTuple, Name: "Tuple", Tuple: elems}
}

func NewTask(elem *Type) *Type {
	return &Type{Kind: TypeTask, Name: "Task", Elem: elem}
}

func NewChan(elem *Type) *Type {
	return &Type{Kind: TypeChan, Name: "Chan", Elem: elem}
}

func NewNullable(elem *Type) *Type {
	if elem.Kind == TypeNullable {
		return elem
	}
	return &Type{Kind: TypeNullable, Name: elem.Name + "?", Elem: elem}
}

func NewErrorUnion(val, err *Type) *Type {
	return &Type{Kind: TypeErrorUnion, Name: val.String() + "!" + err.String(), Val: val, Err: err}
}

func (t *Type) String() string {
	if t == nil {
		return "<nil>"
	}
	switch t.Kind {
	case TypeList:
		return fmt.Sprintf("List<%s>", t.Elem.String())
	case TypeMap:
		return fmt.Sprintf("Map<%s, %s>", t.Key.String(), t.Val.String())
	case TypeFunc:
		parts := make([]string, len(t.Params)+1)
		for i, p := range t.Params {
			parts[i] = p.String()
		}
		parts[len(t.Params)] = t.Ret.String()
		return fmt.Sprintf("Func<%s>", strings.Join(parts, ", "))
	case TypeTuple:
		parts := make([]string, len(t.Tuple))
		for i, e := range t.Tuple {
			parts[i] = e.String()
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case TypeTask:
		return fmt.Sprintf("Task<%s>", t.Elem.String())
	case TypeChan:
		return fmt.Sprintf("Chan<%s>", t.Elem.String())
	case TypeNullable:
		return t.Elem.String() + "?"
	case TypeErrorUnion:
		return t.Val.String() + "!" + t.Err.String()
	default:
		if len(t.TypeArgs) > 0 {
			args := make([]string, len(t.TypeArgs))
			for i, a := range t.TypeArgs {
				args[i] = a.String()
			}
			return fmt.Sprintf("%s<%s>", t.Name, strings.Join(args, ", "))
		}
		return t.Name
	}
}

// Equal reports whether two types are identical.
func (t *Type) Equal(other *Type) bool {
	if t == other {
		return true
	}
	if t == nil || other == nil {
		return false
	}
	if t.Kind != other.Kind {
		return false
	}
	switch t.Kind {
	case TypeList, TypeNullable, TypeTask, TypeChan:
		return t.Elem.Equal(other.Elem)
	case TypeMap:
		return t.Key.Equal(other.Key) && t.Val.Equal(other.Val)
	case TypeFunc:
		if len(t.Params) != len(other.Params) || !t.Ret.Equal(other.Ret) {
			return false
		}
		for i := range t.Params {
			if !t.Params[i].Equal(other.Params[i]) {
				return false
			}
		}
		return true
	case TypeTuple:
		if len(t.Tuple) != len(other.Tuple) {
			return false
		}
		for i := range t.Tuple {
			if !t.Tuple[i].Equal(other.Tuple[i]) {
				return false
			}
		}
		return true
	case TypeErrorUnion:
		return t.Val.Equal(other.Val) && t.Err.Equal(other.Err)
	case TypeEnum, TypeErrorEnum, TypeClass, TypeInterface:
		return t.Name == other.Name
	default:
		return true
	}
}

// Program is the root of the Typed IR consumed by backends (Bytecode VM, future NativeAOT).
type Program struct {
	Enums      map[string]*Enum
	Interfaces map[string]*Interface
	Classes    map[string]*Class
	Functions  map[string]*Func
	FuncOrder  []*Func
	ClassOrder []*Class
}

// Enum represents a regular or @error enum.
type Enum struct {
	Name       string
	Module     string
	Visibility int
	IsError    bool
	Variants   map[string]int // variant name -> ordinal
	Order      []string
	Type       *Type
}

// Interface represents a resolved interface contract.
type Interface struct {
	Name       string
	Module     string
	Visibility int
	Methods    map[string]*FuncSig
	Type       *Type
}

// FuncSig is a typed function or method signature.
type FuncSig struct {
	Name       string
	Params     []Param
	ReturnType *Type
	IsNative   bool
}

// Param is a typed parameter.
type Param struct {
	Name    string
	Type    *Type
	Default Expr
}

// Field is a resolved class field.
type Field struct {
	Name       string
	Owner      string
	Type       *Type
	Visibility int // 0=priv, 1=prot, 2=pub
	IsStatic   bool
	Init       Expr
	IsPrimary  bool
}

// Property represents a resolved class auto-property or computed property.
type Property struct {
	Name       string
	Owner      string
	Type       *Type
	HasGet     bool
	GetVis     int
	HasSet     bool
	SetVis     int
	Backing    string // non-empty for auto-properties
}

// Class represents a resolved class definition.
type Class struct {
	Name       string
	Module     string
	Visibility int
	IsAbstract bool
	IsRecord   bool
	Base       *Class
	BaseArgs   []Expr
	Interfaces []*Interface
	Fields     []*Field
	FieldMap   map[string]*Field
	PropMap    map[string]*Property
	PrimaryCnt int
	Methods    map[string]*Method
	MethodList []*Method
	Type       *Type
}

// Method represents a resolved class method.
type Method struct {
	Name       string
	Owner      string
	Visibility int // 0=priv, 1=prot, 2=pub
	IsStatic   bool
	IsAbstract bool
	IsVirtual  bool
	IsOverride bool
	IsExtern   bool
	NativeName string
	Params     []Param
	ReturnType *Type
	Body       *Block
}

// Func represents a resolved top-level function.
type Func struct {
	Name        string
	Module      string
	Visibility  int
	IsExtension bool
	IsTest      bool
	TestName    string
	IsSkip      bool
	SkipReason  string
	Params      []Param
	ReturnType  *Type
	Body        *Block
}

// Stmt is implemented by all Typed IR statements.
type Stmt interface {
	irStmt()
}

type Block struct {
	Stmts []Stmt
}

func (*Block) irStmt() {}

type VarDecl struct {
	Span  token.Span
	Name  string
	Names []string // non-empty for tuple destructuring `var (a, b) = expr;`
	Type  *Type
	Init  Expr
}

func (*VarDecl) irStmt() {}

type Assign struct {
	Span   token.Span
	Target Expr
	Op     token.Type
	Value  Expr
}

func (*Assign) irStmt() {}

type ExprStmt struct {
	Span token.Span
	Expr Expr
}

func (*ExprStmt) irStmt() {}

type If struct {
	Span token.Span
	Cond Expr
	Then *Block
	Else Stmt
}

func (*If) irStmt() {}

type While struct {
	Span token.Span
	Cond Expr
	Body *Block
}

func (*While) irStmt() {}

type For struct {
	Span token.Span
	Init Stmt
	Cond Expr
	Post Stmt
	Body *Block
}

func (*For) irStmt() {}

type ForEach struct {
	Span        token.Span
	Name        string
	ElemType    *Type
	Iterable    Expr
	RangeStart  Expr // non-nil for `foreach var i in start..end`
	RangeEnd    Expr // non-nil for `foreach var i in start..end`
	UseIterator bool // true for custom Iterable (Iter() -> Iterator with T? Next())
	Body        *Block
}

func (*ForEach) irStmt() {}

type Return struct {
	Span  token.Span
	Value Expr
}

func (*Return) irStmt() {}

type Fail struct {
	Span  token.Span
	Value Expr
}

func (*Fail) irStmt() {}

type Defer struct {
	Span token.Span
	Stmt Stmt
}

func (*Defer) irStmt() {}

type Break struct {
	Span token.Span
}

func (*Break) irStmt() {}

type Continue struct {
	Span token.Span
}

func (*Continue) irStmt() {}

// Expr is implemented by all Typed IR expressions.
type Expr interface {
	irExpr()
	ExprType() *Type
	GetSpan() token.Span
}

type baseExpr struct {
	Span token.Span
	Type *Type
}

func (b *baseExpr) ExprType() *Type     { return b.Type }
func (b *baseExpr) GetSpan() token.Span { return b.Span }
func (*baseExpr) irExpr()               {}

type IntLit struct {
	baseExpr
	Value int64
}

type FloatLit struct {
	baseExpr
	Value float64
}

type StringLit struct {
	baseExpr
	Value string
}

type CharLit struct {
	baseExpr
	Value rune
}

type BoolLit struct {
	baseExpr
	Value bool
}

type NullLit struct {
	baseExpr
}

type ThisExpr struct {
	baseExpr
}

type VarRef struct {
	baseExpr
	Name string
}

type FieldRef struct {
	baseExpr
	Object Expr // nil means implicit `this`
	Owner  string
	Name   string
	Safe   bool
}

type StaticFieldRef struct {
	baseExpr
	Owner string
	Name  string
}

type EnumVariant struct {
	baseExpr
	EnumName string
	Variant  string
	Ordinal  int
}

type InterpPart struct {
	IsExpr bool
	Text   string
	Expr   Expr
}

type InterpString struct {
	baseExpr
	Parts []InterpPart
}

type TupleLit struct {
	baseExpr
	Elements []Expr
}

type ListLit struct {
	baseExpr
	Elements []Expr
}

type MapEntry struct {
	Key   Expr
	Value Expr
}

type MapLit struct {
	baseExpr
	Entries []MapEntry
}

type Unary struct {
	baseExpr
	Op   token.Type
	Expr Expr
}

type IncDec struct {
	baseExpr
	Op     token.Type // PLUS_PLUS or MINUS_MINUS
	Target Expr
	Prefix bool
}

type Binary struct {
	baseExpr
	Left  Expr
	Op    token.Type
	Right Expr
}

type IsCheck struct {
	baseExpr
	Expr     Expr
	TypeName string
	BindName string
}

type Call struct {
	baseExpr
	FuncName  string // non-empty for top-level / native function calls
	IsNative  bool
	Indirect  bool   // true when calling a closure/Func value
	Callee    Expr   // non-nil when Indirect is true
	Receiver  Expr   // non-nil for method calls
	Method    string // non-empty for method calls
	BaseClass string // non-empty for non-virtual base.Method() calls
	Safe      bool   // true for `?.` safe method call
	Args      []Expr
}

type Lambda struct {
	baseExpr
	Params   []Param
	Captures []string
	Expr     Expr
	Body     *Block
}

type Spawn struct {
	baseExpr
	Captures []string
	Expr     Expr
	Body     *Block
}

type New struct {
	baseExpr
	ClassName string
	Args      []Expr
}

type Index struct {
	baseExpr
	Object Expr
	Index  Expr
}

type Slice struct {
	baseExpr
	Object Expr
	Start  Expr // nil means 0
	End    Expr // nil means len(obj)
}

type Propagate struct {
	baseExpr
	Expr Expr
}

type Ternary struct {
	baseExpr
	Cond Expr
	Then Expr
	Else Expr
}

type Or struct {
	baseExpr
	Expr     Expr
	Fallback Expr   // for `expr or value`
	ErrName  string // for `expr or err { ... }`
	Handler  *Block // for `expr or err { ... }`
}

type MatchArm struct {
	Span       token.Span
	IsWildcard bool
	Patterns   []Expr
	Guard      Expr
	Expr       Expr
	Block      *Block
}

type Match struct {
	baseExpr
	Subject Expr
	Arms    []MatchArm
}
