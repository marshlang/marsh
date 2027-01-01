package ast

import "github.com/marshlang/marsh/internal/token"

// Visibility represents member or declaration access level.
type Visibility int

const (
	VisPrivate Visibility = iota
	VisProtected
	VisPublic
)

func (v Visibility) String() string {
	switch v {
	case VisPublic:
		return "pub"
	case VisProtected:
		return "prot"
	default:
		return "priv"
	}
}

// File is the root AST node for a single .mr source file.
type File struct {
	Path        string
	Imports     []*ImportDecl
	Decls       []Decl
	Aliases     map[string]map[string]string // file -> alias -> target module file
	Unqualified map[string][]string          // file -> target module files imported without alias
}

// ImportDecl represents `import a.b.c [as alias];`.
type ImportDecl struct {
	Span  token.Span
	Path  []string
	Alias string
}

// Decl is implemented by all top-level declarations.
type Decl interface {
	declNode()
	GetSpan() token.Span
}

// TypeRef represents a syntactic type annotation.
type TypeRef struct {
	Span      token.Span
	Module    string     // optional module alias prefix, e.g. `ui` in `ui.Point`
	Name      string
	TypeArgs  []*TypeRef
	TupleArgs []*TypeRef // non-empty for tuple type `(T1, T2, ...)`
	Nullable  bool       // T?
	ErrType   *TypeRef   // T!E
}

// Param represents a function, method, or primary constructor parameter.
type Param struct {
	Span       token.Span
	HasVis     bool
	Visibility Visibility
	IsThis     bool // true for extension method receiver parameter (`this Type name`)
	Type       *TypeRef
	Name       string
	Default    Expr // optional default argument value
}

// EnumDecl represents `[@error] [pub|priv|prot] enum Name { A, B }`.
type EnumDecl struct {
	Span       token.Span
	IsError    bool
	Visibility Visibility
	Name       string
	Variants   []string
}

func (*EnumDecl) declNode()           {}
func (d *EnumDecl) GetSpan() token.Span { return d.Span }

// InterfaceMethod represents a method signature inside an interface.
type InterfaceMethod struct {
	Span       token.Span
	ReturnType *TypeRef
	Name       string
	Params     []Param
}

// InterfaceDecl represents `[pub|priv|prot] interface Name [<T>] [: Bases] { ... }`.
type InterfaceDecl struct {
	Span       token.Span
	Visibility Visibility
	Name       string
	TypeParams []string
	Bases      []*TypeRef
	Methods    []*InterfaceMethod
}

func (*InterfaceDecl) declNode()           {}
func (d *InterfaceDecl) GetSpan() token.Span { return d.Span }

// FieldDecl represents a class field declaration.
type FieldDecl struct {
	Span       token.Span
	Visibility Visibility
	IsStatic   bool
	Type       *TypeRef
	Name       string
	Init       Expr
}

// MethodDecl represents a method inside a class.
type MethodDecl struct {
	Span       token.Span
	Visibility Visibility
	IsStatic   bool
	IsAbstract bool
	IsVirtual  bool
	IsOverride bool
	IsExtern   bool
	NativeName string // optional binding name from @native("...")
	ReturnType *TypeRef
	Name       string
	TypeParams []string
	Params     []Param
	Body       *BlockStmt // nil for abstract or extern methods
}

// PropertyDecl represents an auto-property (`pub int Count { get; priv set; } = 0;`)
// or an expression-bodied computed property (`pub string FullName => ...;`).
type PropertyDecl struct {
	Span       token.Span
	Visibility Visibility
	Type       *TypeRef
	Name       string
	HasGet     bool
	GetVis     Visibility
	HasSet     bool
	SetVis     Visibility
	Init       Expr // optional initializer for auto-property
	Computed   Expr // non-nil for `=> expr;` computed property
}

// ClassDecl represents `[pub|priv|prot] [abstract] class Name [<T>] [(params)] [: Bases] { ... }`.
type ClassDecl struct {
	Span          token.Span
	Visibility    Visibility
	IsAbstract    bool
	IsRecord      bool
	Name          string
	TypeParams    []string
	PrimaryParams []Param
	Bases         []*TypeRef
	BaseArgs      []Expr
	Fields        []*FieldDecl
	Properties    []*PropertyDecl
	Methods       []*MethodDecl
}

func (*ClassDecl) declNode()           {}
func (d *ClassDecl) GetSpan() token.Span { return d.Span }

// FuncDecl represents a top-level function declaration.
type FuncDecl struct {
	Span       token.Span
	Visibility Visibility
	IsTest     bool
	TestName   string
	IsSkip     bool
	SkipReason string
	ReturnType *TypeRef
	Name       string
	TypeParams []string
	Params     []Param
	Body       *BlockStmt
}

func (*FuncDecl) declNode()           {}
func (d *FuncDecl) GetSpan() token.Span { return d.Span }

// Stmt is implemented by all statement nodes.
type Stmt interface {
	stmtNode()
	GetSpan() token.Span
}

// BlockStmt represents `{ stmt* }`.
type BlockStmt struct {
	Span  token.Span
	Stmts []Stmt
}

func (*BlockStmt) stmtNode()           {}
func (s *BlockStmt) GetSpan() token.Span { return s.Span }

// VarDeclStmt represents `var name = expr;` or `Type name [= expr];` or `var (a, b) = expr;`.
type VarDeclStmt struct {
	Span  token.Span
	Type  *TypeRef // nil for `var`
	Name  string
	Names []string // non-empty for tuple destructuring `var (a, b) = expr;`
	Init  Expr
}

func (*VarDeclStmt) stmtNode()           {}
func (s *VarDeclStmt) GetSpan() token.Span { return s.Span }

// AssignStmt represents `target op= value;`.
type AssignStmt struct {
	Span   token.Span
	Target Expr
	Op     token.Type // ASSIGN, PLUS_EQ, MINUS_EQ, STAR_EQ, SLASH_EQ, PERCENT_EQ
	Value  Expr
}

func (*AssignStmt) stmtNode()           {}
func (s *AssignStmt) GetSpan() token.Span { return s.Span }

// ExprStmt evaluates an expression and discards its result.
type ExprStmt struct {
	Span token.Span
	Expr Expr
}

func (*ExprStmt) stmtNode()           {}
func (s *ExprStmt) GetSpan() token.Span { return s.Span }

// IfStmt represents `if cond { ... } else ...`.
type IfStmt struct {
	Span token.Span
	Cond Expr
	Then *BlockStmt
	Else Stmt // *IfStmt, *BlockStmt, or nil
}

func (*IfStmt) stmtNode()           {}
func (s *IfStmt) GetSpan() token.Span { return s.Span }

// WhileStmt represents `while cond { ... }`.
type WhileStmt struct {
	Span token.Span
	Cond Expr
	Body *BlockStmt
}

func (*WhileStmt) stmtNode()           {}
func (s *WhileStmt) GetSpan() token.Span { return s.Span }

// ForStmt represents `for init; cond; post { ... }`.
type ForStmt struct {
	Span token.Span
	Init Stmt
	Cond Expr
	Post Stmt
	Body *BlockStmt
}

func (*ForStmt) stmtNode()           {}
func (s *ForStmt) GetSpan() token.Span { return s.Span }

// ForEachStmt represents `foreach var name in iterable { ... }`.
type ForEachStmt struct {
	Span     token.Span
	Name     string
	Iterable Expr
	Body     *BlockStmt
}

func (*ForEachStmt) stmtNode()           {}
func (s *ForEachStmt) GetSpan() token.Span { return s.Span }

// ReturnStmt represents `return [expr];`.
type ReturnStmt struct {
	Span  token.Span
	Value Expr
}

func (*ReturnStmt) stmtNode()           {}
func (s *ReturnStmt) GetSpan() token.Span { return s.Span }

// FailStmt represents `fail expr;`.
type FailStmt struct {
	Span  token.Span
	Value Expr
}

func (*FailStmt) stmtNode()           {}
func (s *FailStmt) GetSpan() token.Span { return s.Span }

// DeferStmt represents `defer expr;` or `defer { ... }`.
type DeferStmt struct {
	Span token.Span
	Stmt Stmt
}

func (*DeferStmt) stmtNode()           {}
func (s *DeferStmt) GetSpan() token.Span { return s.Span }

// BreakStmt represents `break;`.
type BreakStmt struct {
	Span token.Span
}

func (*BreakStmt) stmtNode()           {}
func (s *BreakStmt) GetSpan() token.Span { return s.Span }

// ContinueStmt represents `continue;`.
type ContinueStmt struct {
	Span token.Span
}

func (*ContinueStmt) stmtNode()           {}
func (s *ContinueStmt) GetSpan() token.Span { return s.Span }

// Expr is implemented by all expression nodes.
type Expr interface {
	exprNode()
	GetSpan() token.Span
}

type IntLit struct {
	Span  token.Span
	Value int64
}

func (*IntLit) exprNode()           {}
func (e *IntLit) GetSpan() token.Span { return e.Span }

type FloatLit struct {
	Span  token.Span
	Value float64
}

func (*FloatLit) exprNode()           {}
func (e *FloatLit) GetSpan() token.Span { return e.Span }

type StringLit struct {
	Span  token.Span
	Value string
}

func (*StringLit) exprNode()           {}
func (e *StringLit) GetSpan() token.Span { return e.Span }

type CharLit struct {
	Span  token.Span
	Value rune
}

func (*CharLit) exprNode()           {}
func (e *CharLit) GetSpan() token.Span { return e.Span }

type BoolLit struct {
	Span  token.Span
	Value bool
}

func (*BoolLit) exprNode()           {}
func (e *BoolLit) GetSpan() token.Span { return e.Span }

type NullLit struct {
	Span token.Span
}

func (*NullLit) exprNode()           {}
func (e *NullLit) GetSpan() token.Span { return e.Span }

type ThisExpr struct {
	Span token.Span
}

func (*ThisExpr) exprNode()           {}
func (e *ThisExpr) GetSpan() token.Span { return e.Span }

type BaseExpr struct {
	Span token.Span
}

func (*BaseExpr) exprNode()           {}
func (e *BaseExpr) GetSpan() token.Span { return e.Span }

type IdentExpr struct {
	Span token.Span
	Name string
}

func (*IdentExpr) exprNode()           {}
func (e *IdentExpr) GetSpan() token.Span { return e.Span }

// InterpPart is either a literal string segment or an interpolated expression.
type InterpPart struct {
	IsExpr bool
	Text   string
	Expr   Expr
}

// InterpStringExpr represents `$"Hello, {name}!"`.
type InterpStringExpr struct {
	Span  token.Span
	Parts []InterpPart
}

func (*InterpStringExpr) exprNode()           {}
func (e *InterpStringExpr) GetSpan() token.Span { return e.Span }

// TupleLit represents `(e1, e2, ...)`.
type TupleLit struct {
	Span     token.Span
	Elements []Expr
}

func (*TupleLit) exprNode()           {}
func (e *TupleLit) GetSpan() token.Span { return e.Span }

// ListLit represents `[e1, e2, ...]`.
type ListLit struct {
	Span     token.Span
	Elements []Expr
}

func (*ListLit) exprNode()           {}
func (e *ListLit) GetSpan() token.Span { return e.Span }

// MapEntry is a single key: value pair in a MapLit.
type MapEntry struct {
	Key   Expr
	Value Expr
}

// MapLit represents `{k1: v1, k2: v2}`.
type MapLit struct {
	Span    token.Span
	Entries []MapEntry
}

func (*MapLit) exprNode()           {}
func (e *MapLit) GetSpan() token.Span { return e.Span }

type UnaryExpr struct {
	Span token.Span
	Op   token.Type
	Expr Expr
}

func (*UnaryExpr) exprNode()           {}
func (e *UnaryExpr) GetSpan() token.Span { return e.Span }

// IncDecExpr represents prefix (++x, --x) or postfix (x++, x--) increment/decrement.
type IncDecExpr struct {
	Span   token.Span
	Op     token.Type // PLUS_PLUS or MINUS_MINUS
	Target Expr
	Prefix bool
}

func (*IncDecExpr) exprNode()           {}
func (e *IncDecExpr) GetSpan() token.Span { return e.Span }

type BinaryExpr struct {
	Span  token.Span
	Left  Expr
	Op    token.Type
	Right Expr
}

func (*BinaryExpr) exprNode()           {}
func (e *BinaryExpr) GetSpan() token.Span { return e.Span }

// IsExpr represents a runtime type check `expr is TypeName` or pattern binding `expr is TypeName name`.
type IsExpr struct {
	Span     token.Span
	Expr     Expr
	Type     *TypeRef
	BindName string
}

func (*IsExpr) exprNode()           {}
func (e *IsExpr) GetSpan() token.Span { return e.Span }

type CallExpr struct {
	Span     token.Span
	Callee   Expr
	TypeArgs []*TypeRef
	Args     []Expr
	ArgNames []string // parallel to Args; empty string for positional args
}

func (*CallExpr) exprNode()           {}
func (e *CallExpr) GetSpan() token.Span { return e.Span }

type MemberExpr struct {
	Span   token.Span
	Object Expr
	Name   string
	Safe   bool // true for `?.`
}

func (*MemberExpr) exprNode()           {}
func (e *MemberExpr) GetSpan() token.Span { return e.Span }

type IndexExpr struct {
	Span   token.Span
	Object Expr
	Index  Expr
}

func (*IndexExpr) exprNode()           {}
func (e *IndexExpr) GetSpan() token.Span { return e.Span }

// SliceExpr represents `obj[start..end]` (either bound may be nil).
type SliceExpr struct {
	Span   token.Span
	Object Expr
	Start  Expr
	End    Expr
}

func (*SliceExpr) exprNode()           {}
func (e *SliceExpr) GetSpan() token.Span { return e.Span }

// RangeExpr represents `start..end` (half-open integer range).
type RangeExpr struct {
	Span  token.Span
	Start Expr
	End   Expr
}

func (*RangeExpr) exprNode()           {}
func (e *RangeExpr) GetSpan() token.Span { return e.Span }

type NewExpr struct {
	Span token.Span
	Type *TypeRef
	Args []Expr
}

func (*NewExpr) exprNode()           {}
func (e *NewExpr) GetSpan() token.Span { return e.Span }

// PropagateExpr represents `expr?`.
type PropagateExpr struct {
	Span token.Span
	Expr Expr
}

func (*PropagateExpr) exprNode()           {}
func (e *PropagateExpr) GetSpan() token.Span { return e.Span }

// TernaryExpr represents `cond ? thenExpr : elseExpr`.
type TernaryExpr struct {
	Span token.Span
	Cond Expr
	Then Expr
	Else Expr
}

func (*TernaryExpr) exprNode()           {}
func (e *TernaryExpr) GetSpan() token.Span { return e.Span }

// OrExpr represents `expr or fallback` or `expr or err { ... }`.
type OrExpr struct {
	Span     token.Span
	Expr     Expr
	Fallback Expr       // non-nil for `expr or value`
	ErrName  string     // non-empty for `expr or err { ... }`
	Handler  *BlockStmt // non-nil for `expr or err { ... }`
}

func (*OrExpr) exprNode()           {}
func (e *OrExpr) GetSpan() token.Span { return e.Span }

// MatchArm represents one branch `pattern[, pattern2...] [when guard] => expr | { block }`.
type MatchArm struct {
	Span       token.Span
	IsWildcard bool
	Patterns   []Expr     // empty when IsWildcard is true
	Guard      Expr       // optional `when cond` guard
	Expr       Expr       // non-nil for expression arm
	Block      *BlockStmt // non-nil for block arm
}

// MatchExpr represents `match subject { arm, ... }`.
type MatchExpr struct {
	Span    token.Span
	Subject Expr
	Arms    []MatchArm
}

func (*MatchExpr) exprNode()           {}
func (e *MatchExpr) GetSpan() token.Span { return e.Span }

// LambdaExpr represents `x => expr`, `(int a, int b) => expr`, or `(x) => { ... }`.
type LambdaExpr struct {
	Span   token.Span
	Params []Param
	Expr   Expr       // non-nil for expression-bodied lambda
	Body   *BlockStmt // non-nil for block-bodied lambda
}

func (*LambdaExpr) exprNode()           {}
func (e *LambdaExpr) GetSpan() token.Span { return e.Span }

// SpawnExpr represents `spawn { ... }` or `spawn expr`.
type SpawnExpr struct {
	Span token.Span
	Expr Expr
	Body *BlockStmt
}

func (*SpawnExpr) exprNode()           {}
func (e *SpawnExpr) GetSpan() token.Span { return e.Span }
