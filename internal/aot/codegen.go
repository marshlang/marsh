package aot

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/token"
)

// Generator lowers a Typed IR program into standalone C99 source code.
type Generator struct {
	prog       *ir.Program
	out        strings.Builder
	resTypes   map[string]*ir.Type // C typedef name -> TypeErrorUnion
	resOrder   []string
	tmpCounter int
	indent     int
	curRetType *ir.Type
	curClass   *ir.Class
}

// GenerateC compiles a Typed IR program into C99 source code.
func GenerateC(prog *ir.Program) (string, error) {
	g := &Generator{
		prog:     prog,
		resTypes: make(map[string]*ir.Type),
	}
	return g.generate()
}

// BuildNative lowers prog to C99 and compiles it with cc into outPath.
func BuildNative(prog *ir.Program, outPath string) error {
	cSrc, err := GenerateC(prog)
	if err != nil {
		return err
	}
	cc, err := findCC()
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "marsh-aot-*")
	if err != nil {
		return fmt.Errorf("aot error: cannot create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	cFile := filepath.Join(tmpDir, "out.c")
	if err := os.WriteFile(cFile, []byte(cSrc), 0o644); err != nil {
		return fmt.Errorf("aot error: cannot write generated C: %w", err)
	}
	cmd := exec.Command(cc, "-O2", "-std=c99", "-o", outPath, cFile, "-lm")
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("aot error: C compiler failed: %w\n%s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func findCC() (string, error) {
	for _, name := range []string{"cc", "gcc", "clang"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("aot error: no C compiler found (tried cc, gcc, clang)")
}

func (g *Generator) freshTmp(prefix string) string {
	g.tmpCounter++
	return fmt.Sprintf("_%s_%d", prefix, g.tmpCounter)
}

func (g *Generator) writeLine(format string, args ...any) {
	g.out.WriteString(strings.Repeat("    ", g.indent))
	fmt.Fprintf(&g.out, format, args...)
	g.out.WriteByte('\n')
}

func cIdent(name string) string {
	r := strings.NewReplacer(".", "__", "$", "_", "<", "_", ">", "_", ",", "_", " ", "_")
	return "m_" + r.Replace(name)
}

func (g *Generator) resTypeName(t *ir.Type) string {
	valName := "void"
	if t.Val != nil && t.Val.Kind != ir.TypeVoid {
		valName = g.cTypeShort(t.Val)
	}
	name := "marsh_res_" + valName
	if _, ok := g.resTypes[name]; !ok {
		g.resTypes[name] = t
		g.resOrder = append(g.resOrder, name)
	}
	return name
}

func (g *Generator) cTypeShort(t *ir.Type) string {
	if t == nil {
		return "void"
	}
	switch t.Kind {
	case ir.TypeInt:
		return "i64"
	case ir.TypeFloat:
		return "f64"
	case ir.TypeBool:
		return "bool"
	case ir.TypeChar:
		return "char"
	case ir.TypeString:
		return "str"
	case ir.TypeEnum, ir.TypeErrorEnum:
		return "i64"
	case ir.TypeClass:
		return cIdent(t.Name)
	default:
		return "ptr"
	}
}

func (g *Generator) cType(t *ir.Type) string {
	if t == nil || t.Kind == ir.TypeVoid {
		return "void"
	}
	switch t.Kind {
	case ir.TypeInt:
		return "int64_t"
	case ir.TypeFloat:
		return "double"
	case ir.TypeBool:
		return "int"
	case ir.TypeChar:
		return "char"
	case ir.TypeString:
		return "const char*"
	case ir.TypeEnum, ir.TypeErrorEnum:
		return "int64_t"
	case ir.TypeClass:
		return cIdent(t.Name) + "*"
	case ir.TypeErrorUnion:
		return g.resTypeName(t)
	case ir.TypeNullable:
		if t.Elem != nil && (t.Elem.Kind == ir.TypeString || t.Elem.Kind == ir.TypeClass) {
			return g.cType(t.Elem)
		}
		return "void*"
	default:
		return "void*"
	}
}

func (g *Generator) generate() (string, error) {
	// Pre-scan all error union types so typedefs appear before function prototypes.
	for _, fn := range g.prog.FuncOrder {
		if fn.ReturnType != nil && fn.ReturnType.Kind == ir.TypeErrorUnion {
			g.resTypeName(fn.ReturnType)
		}
	}
	for _, cls := range g.prog.ClassOrder {
		for _, m := range cls.MethodList {
			if m.ReturnType != nil && m.ReturnType.Kind == ir.TypeErrorUnion {
				g.resTypeName(m.ReturnType)
			}
		}
	}

	g.out.WriteString(cRuntimeHeader)
	g.out.WriteByte('\n')

	// Emit result structs for error unions T!E.
	for _, name := range g.resOrder {
		t := g.resTypes[name]
		g.out.WriteString("typedef struct { int is_err; int64_t err;")
		if t.Val != nil && t.Val.Kind != ir.TypeVoid {
			fmt.Fprintf(&g.out, " %s val;", g.cType(t.Val))
		}
		fmt.Fprintf(&g.out, " } %s;\n", name)
	}
	if len(g.resOrder) > 0 {
		g.out.WriteByte('\n')
	}

	// Forward-declare class structs.
	for _, cls := range g.prog.ClassOrder {
		if len(cls.Fields) == 0 && len(cls.MethodList) == 0 {
			continue
		}
		cname := cIdent(cls.Name)
		fmt.Fprintf(&g.out, "typedef struct %s %s;\n", cname, cname)
	}
	g.out.WriteByte('\n')

	// Emit class struct definitions and static fields.
	for _, cls := range g.prog.ClassOrder {
		cname := cIdent(cls.Name)
		fmt.Fprintf(&g.out, "struct %s {\n", cname)
		hasField := false
		for cur := cls; cur != nil; cur = cur.Base {
			for _, f := range cur.Fields {
				if f.IsStatic {
					continue
				}
				fmt.Fprintf(&g.out, "    %s %s;\n", g.cType(f.Type), cIdent(f.Name))
				hasField = true
			}
		}
		if !hasField {
			g.out.WriteString("    int _dummy;\n")
		}
		g.out.WriteString("};\n")
		for _, f := range cls.Fields {
			if f.IsStatic {
				fmt.Fprintf(&g.out, "static %s %s__%s;\n", g.cType(f.Type), cname, cIdent(f.Name))
			}
		}
	}
	g.out.WriteByte('\n')

	// Forward-declare all non-extern methods.
	for _, cls := range g.prog.ClassOrder {
		for _, m := range cls.MethodList {
			if m.IsAbstract || m.IsExtern || m.Body == nil {
				continue
			}
			g.writeMethodProto(cls, m)
			g.out.WriteString(";\n")
		}
	}

	// Forward-declare all top-level functions.
	hasMain := false
	for _, fn := range g.prog.FuncOrder {
		if fn.Name == "main" {
			hasMain = true
		}
		g.writeFuncProto(fn)
		g.out.WriteString(";\n")
	}
	g.out.WriteByte('\n')

	// Emit class method bodies.
	for _, cls := range g.prog.ClassOrder {
		for _, m := range cls.MethodList {
			if m.IsAbstract || m.IsExtern || m.Body == nil {
				continue
			}
			g.curClass = cls
			g.curRetType = m.ReturnType
			g.writeMethodProto(cls, m)
			g.out.WriteString(" {\n")
			g.indent = 1
			if err := g.emitBlock(m.Body); err != nil {
				return "", err
			}
			g.indent = 0
			g.out.WriteString("}\n\n")
		}
	}
	g.curClass = nil

	// Emit top-level function bodies.
	for _, fn := range g.prog.FuncOrder {
		g.curRetType = fn.ReturnType
		g.writeFuncProto(fn)
		g.out.WriteString(" {\n")
		g.indent = 1
		if err := g.emitBlock(fn.Body); err != nil {
			return "", err
		}
		g.indent = 0
		g.out.WriteString("}\n\n")
	}

	if !hasMain {
		return "", fmt.Errorf("aot error: missing 'main' function")
	}

	// Emit C entrypoint calling Marsh's `main`.
	g.out.WriteString("int main(void) {\n")
	g.out.WriteString("    return (int)m_main();\n")
	g.out.WriteString("}\n")

	return g.out.String(), nil
}

func (g *Generator) writeFuncProto(fn *ir.Func) {
	ret := g.cType(fn.ReturnType)
	var params []string
	for _, p := range fn.Params {
		params = append(params, fmt.Sprintf("%s %s", g.cType(p.Type), cIdent(p.Name)))
	}
	if len(params) == 0 {
		params = []string{"void"}
	}
	fmt.Fprintf(&g.out, "%s %s(%s)", ret, cIdent(fn.Name), strings.Join(params, ", "))
}

func (g *Generator) writeMethodProto(cls *ir.Class, m *ir.Method) {
	ret := g.cType(m.ReturnType)
	var params []string
	if !m.IsStatic {
		params = append(params, fmt.Sprintf("%s* self", cIdent(cls.Name)))
	}
	for _, p := range m.Params {
		params = append(params, fmt.Sprintf("%s %s", g.cType(p.Type), cIdent(p.Name)))
	}
	if len(params) == 0 {
		params = []string{"void"}
	}
	fmt.Fprintf(&g.out, "%s %s__%s(%s)", ret, cIdent(cls.Name), cIdent(m.Name), strings.Join(params, ", "))
}

func (g *Generator) emitBlock(b *ir.Block) error {
	if b == nil {
		return nil
	}
	for _, st := range b.Stmts {
		if err := g.emitStmt(st); err != nil {
			return err
		}
	}
	return nil
}

func (g *Generator) emitStmt(st ir.Stmt) error {
	switch s := st.(type) {
	case *ir.Block:
		g.writeLine("{")
		g.indent++
		if err := g.emitBlock(s); err != nil {
			return err
		}
		g.indent--
		g.writeLine("}")
		return nil

	case *ir.VarDecl:
		if len(s.Names) > 0 {
			return fmt.Errorf("aot error: tuple destructuring is not yet supported in --native mode")
		}
		ct := g.cType(s.Type)
		if s.Init == nil {
			g.writeLine("%s %s = 0;", ct, cIdent(s.Name))
			return nil
		}
		expr, err := g.emitExpr(s.Init)
		if err != nil {
			return err
		}
		g.writeLine("%s %s = %s;", ct, cIdent(s.Name), expr)
		return nil

	case *ir.Assign:
		tgt, err := g.emitExpr(s.Target)
		if err != nil {
			return err
		}
		val, err := g.emitExpr(s.Value)
		if err != nil {
			return err
		}
		g.writeLine("%s %s %s;", tgt, s.Op.String(), val)
		return nil

	case *ir.ExprStmt:
		expr, err := g.emitExpr(s.Expr)
		if err != nil {
			return err
		}
		g.writeLine("%s;", expr)
		return nil

	case *ir.If:
		cond, err := g.emitExpr(s.Cond)
		if err != nil {
			return err
		}
		g.writeLine("if (%s) {", cond)
		g.indent++
		if err := g.emitBlock(s.Then); err != nil {
			return err
		}
		g.indent--
		if s.Else != nil {
			g.writeLine("} else {")
			g.indent++
			if err := g.emitStmt(s.Else); err != nil {
				return err
			}
			g.indent--
		}
		g.writeLine("}")
		return nil

	case *ir.While:
		cond, err := g.emitExpr(s.Cond)
		if err != nil {
			return err
		}
		g.writeLine("while (%s) {", cond)
		g.indent++
		if err := g.emitBlock(s.Body); err != nil {
			return err
		}
		g.indent--
		g.writeLine("}")
		return nil

	case *ir.For:
		g.writeLine("{")
		g.indent++
		if s.Init != nil {
			if err := g.emitStmt(s.Init); err != nil {
				return err
			}
		}
		cond := "1"
		if s.Cond != nil {
			var err error
			cond, err = g.emitExpr(s.Cond)
			if err != nil {
				return err
			}
		}
		g.writeLine("while (%s) {", cond)
		g.indent++
		if err := g.emitBlock(s.Body); err != nil {
			return err
		}
		if s.Post != nil {
			if err := g.emitStmt(s.Post); err != nil {
				return err
			}
		}
		g.indent--
		g.writeLine("}")
		g.indent--
		g.writeLine("}")
		return nil

	case *ir.ForEach:
		if s.RangeStart == nil || s.RangeEnd == nil {
			return fmt.Errorf("aot error: only range foreach loops are supported in --native mode")
		}
		start, err := g.emitExpr(s.RangeStart)
		if err != nil {
			return err
		}
		end, err := g.emitExpr(s.RangeEnd)
		if err != nil {
			return err
		}
		v := cIdent(s.Name)
		g.writeLine("for (int64_t %s = %s; %s < %s; %s++) {", v, start, v, end, v)
		g.indent++
		if err := g.emitBlock(s.Body); err != nil {
			return err
		}
		g.indent--
		g.writeLine("}")
		return nil

	case *ir.Return:
		if s.Value == nil {
			if g.curRetType != nil && g.curRetType.Kind == ir.TypeErrorUnion {
				rt := g.resTypeName(g.curRetType)
				g.writeLine("return (%s){ .is_err = 0 };", rt)
				return nil
			}
			g.writeLine("return;")
			return nil
		}
		val, err := g.emitExpr(s.Value)
		if err != nil {
			return err
		}
		if g.curRetType != nil && g.curRetType.Kind == ir.TypeErrorUnion &&
			(s.Value.ExprType() == nil || s.Value.ExprType().Kind != ir.TypeErrorUnion) {
			rt := g.resTypeName(g.curRetType)
			g.writeLine("return (%s){ .is_err = 0, .val = %s };", rt, val)
			return nil
		}
		g.writeLine("return %s;", val)
		return nil

	case *ir.Fail:
		val, err := g.emitExpr(s.Value)
		if err != nil {
			return err
		}
		rt := g.resTypeName(g.curRetType)
		g.writeLine("return (%s){ .is_err = 1, .err = (int64_t)(%s) };", rt, val)
		return nil

	case *ir.Break:
		g.writeLine("break;")
		return nil

	case *ir.Continue:
		g.writeLine("continue;")
		return nil

	default:
		return fmt.Errorf("aot error: unsupported statement %T in --native mode", st)
	}
}

func (g *Generator) emitExpr(ex ir.Expr) (string, error) {
	if ex == nil {
		return "0", nil
	}
	switch e := ex.(type) {
	case *ir.IntLit:
		return strconv.FormatInt(e.Value, 10) + "LL", nil
	case *ir.FloatLit:
		return strconv.FormatFloat(e.Value, 'g', -1, 64), nil
	case *ir.BoolLit:
		if e.Value {
			return "1", nil
		}
		return "0", nil
	case *ir.CharLit:
		return fmt.Sprintf("((char)%d)", e.Value), nil
	case *ir.StringLit:
		return strconv.Quote(e.Value), nil
	case *ir.NullLit:
		return "NULL", nil
	case *ir.ThisExpr:
		return "self", nil
	case *ir.VarRef:
		return cIdent(e.Name), nil
	case *ir.EnumVariant:
		return strconv.Itoa(e.Ordinal) + "LL", nil
	case *ir.FieldRef:
		if e.Object == nil {
			return "self->" + cIdent(e.Name), nil
		}
		obj, err := g.emitExpr(e.Object)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s)->%s", obj, cIdent(e.Name)), nil
	case *ir.StaticFieldRef:
		return cIdent(e.Owner) + "__" + cIdent(e.Name), nil
	case *ir.Unary:
		sub, err := g.emitExpr(e.Expr)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s(%s))", e.Op.String(), sub), nil
	case *ir.IncDec:
		tgt, err := g.emitExpr(e.Target)
		if err != nil {
			return "", err
		}
		op := e.Op.String()
		if e.Prefix {
			return fmt.Sprintf("(%s%s)", op, tgt), nil
		}
		return fmt.Sprintf("(%s%s)", tgt, op), nil
	case *ir.Binary:
		left, err := g.emitExpr(e.Left)
		if err != nil {
			return "", err
		}
		right, err := g.emitExpr(e.Right)
		if err != nil {
			return "", err
		}
		if e.Op == token.EQ && e.Left.ExprType() != nil && e.Left.ExprType().Kind == ir.TypeString {
			return fmt.Sprintf("(strcmp(%s, %s) == 0)", left, right), nil
		}
		if e.Op == token.NEQ && e.Left.ExprType() != nil && e.Left.ExprType().Kind == ir.TypeString {
			return fmt.Sprintf("(strcmp(%s, %s) != 0)", left, right), nil
		}
		return fmt.Sprintf("((%s) %s (%s))", left, e.Op.String(), right), nil
	case *ir.Ternary:
		cond, err := g.emitExpr(e.Cond)
		if err != nil {
			return "", err
		}
		thenE, err := g.emitExpr(e.Then)
		if err != nil {
			return "", err
		}
		elseE, err := g.emitExpr(e.Else)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((%s) ? (%s) : (%s))", cond, thenE, elseE), nil
	case *ir.InterpString:
		return g.emitInterpString(e)
	case *ir.New:
		return g.emitNew(e)
	case *ir.Call:
		return g.emitCall(e)
	case *ir.Propagate:
		return g.emitPropagate(e)
	case *ir.Or:
		return g.emitOr(e)
	default:
		return "", fmt.Errorf("aot error: unsupported expression %T in --native mode", ex)
	}
}

func (g *Generator) emitInterpString(e *ir.InterpString) (string, error) {
	var fmtBuf strings.Builder
	var args []string
	for _, p := range e.Parts {
		if !p.IsExpr {
			escaped := strings.ReplaceAll(p.Text, "%", "%%")
			fmtBuf.WriteString(escaped)
			continue
		}
		val, err := g.emitExpr(p.Expr)
		if err != nil {
			return "", err
		}
		t := p.Expr.ExprType()
		switch {
		case t != nil && t.Kind == ir.TypeInt:
			fmtBuf.WriteString("%lld")
			args = append(args, fmt.Sprintf("(long long)(%s)", val))
		case t != nil && t.Kind == ir.TypeFloat:
			fmtBuf.WriteString("%g")
			args = append(args, fmt.Sprintf("(double)(%s)", val))
		case t != nil && t.Kind == ir.TypeBool:
			fmtBuf.WriteString("%s")
			args = append(args, fmt.Sprintf("((%s) ? \"true\" : \"false\")", val))
		case t != nil && t.Kind == ir.TypeChar:
			fmtBuf.WriteString("%c")
			args = append(args, fmt.Sprintf("(char)(%s)", val))
		case t != nil && t.Kind == ir.TypeString:
			fmtBuf.WriteString("%s")
			args = append(args, fmt.Sprintf("(%s)", val))
		default:
			fmtBuf.WriteString("%lld")
			args = append(args, fmt.Sprintf("(long long)(%s)", val))
		}
	}
	tmp := g.freshTmp("str")
	if len(args) == 0 {
		return strconv.Quote(fmtBuf.String()), nil
	}
	g.writeLine("char* %s = marsh_fmt(%s, %s);", tmp, strconv.Quote(fmtBuf.String()), strings.Join(args, ", "))
	return tmp, nil
}

func (g *Generator) emitNew(e *ir.New) (string, error) {
	cls := g.prog.Classes[e.ClassName]
	if cls == nil {
		return "", fmt.Errorf("aot error: unknown class '%s'", e.ClassName)
	}
	cname := cIdent(cls.Name)
	tmp := g.freshTmp("obj")
	g.writeLine("%s* %s = (%s*)calloc(1, sizeof(%s));", cname, tmp, cname, cname)
	for i, arg := range e.Args {
		val, err := g.emitExpr(arg)
		if err != nil {
			return "", err
		}
		if i < len(cls.Fields) {
			g.writeLine("%s->%s = %s;", tmp, cIdent(cls.Fields[i].Name), val)
		}
	}
	return tmp, nil
}

func (g *Generator) emitCall(e *ir.Call) (string, error) {
	if e.Indirect {
		return "", fmt.Errorf("aot error: indirect/closure calls are not yet supported in --native mode")
	}
	if e.IsNative {
		return g.emitNativeCall(e)
	}
	var args []string
	if e.Receiver != nil {
		recv, err := g.emitExpr(e.Receiver)
		if err != nil {
			return "", err
		}
		args = append(args, recv)
	}
	for _, a := range e.Args {
		val, err := g.emitExpr(a)
		if err != nil {
			return "", err
		}
		args = append(args, val)
	}
	if e.Receiver != nil {
		owner := e.BaseClass
		if owner == "" && e.Receiver.ExprType() != nil {
			owner = e.Receiver.ExprType().Name
		}
		return fmt.Sprintf("%s__%s(%s)", cIdent(owner), cIdent(e.Method), strings.Join(args, ", ")), nil
	}
	return fmt.Sprintf("%s(%s)", cIdent(e.FuncName), strings.Join(args, ", ")), nil
}

func (g *Generator) emitNativeCall(e *ir.Call) (string, error) {
	switch e.FuncName {
	case "println", "print", "eprintln", "eprint":
		if len(e.Args) == 0 {
			if e.FuncName == "println" {
				return "puts(\"\")", nil
			}
			return "0", nil
		}
		arg := e.Args[0]
		val, err := g.emitExpr(arg)
		if err != nil {
			return "", err
		}
		stream := "stdout"
		if strings.HasPrefix(e.FuncName, "e") {
			stream = "stderr"
		}
		nl := ""
		if strings.HasSuffix(e.FuncName, "ln") {
			nl = "\\n"
		}
		t := arg.ExprType()
		switch {
		case t != nil && t.Kind == ir.TypeInt:
			return fmt.Sprintf("fprintf(%s, \"%%lld%s\", (long long)(%s))", stream, nl, val), nil
		case t != nil && t.Kind == ir.TypeFloat:
			return fmt.Sprintf("fprintf(%s, \"%%g%s\", (double)(%s))", stream, nl, val), nil
		case t != nil && t.Kind == ir.TypeBool:
			return fmt.Sprintf("fprintf(%s, \"%%s%s\", (%s) ? \"true\" : \"false\")", stream, nl, val), nil
		case t != nil && t.Kind == ir.TypeChar:
			return fmt.Sprintf("fprintf(%s, \"%%c%s\", (char)(%s))", stream, nl, val), nil
		case t != nil && t.Kind == ir.TypeString:
			return fmt.Sprintf("fprintf(%s, \"%%s%s\", %s)", stream, nl, val), nil
		default:
			return fmt.Sprintf("fprintf(%s, \"%%lld%s\", (long long)(%s))", stream, nl, val), nil
		}
	case "exit":
		val, err := g.emitExpr(e.Args[0])
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("exit((int)(%s))", val), nil
	case "len":
		val, err := g.emitExpr(e.Args[0])
		if err != nil {
			return "", err
		}
		if e.Args[0].ExprType() != nil && e.Args[0].ExprType().Kind == ir.TypeString {
			return fmt.Sprintf("(int64_t)strlen(%s)", val), nil
		}
		return "", fmt.Errorf("aot error: len() is currently supported only for strings in --native mode")
	default:
		return "", fmt.Errorf("aot error: native function '%s' is not yet supported in --native mode", e.FuncName)
	}
}

func (g *Generator) emitPropagate(e *ir.Propagate) (string, error) {
	inner, err := g.emitExpr(e.Expr)
	if err != nil {
		return "", err
	}
	resT := g.resTypeName(e.Expr.ExprType())
	retT := g.resTypeName(g.curRetType)
	tmp := g.freshTmp("res")
	g.writeLine("%s %s = %s;", resT, tmp, inner)
	g.writeLine("if (%s.is_err) return (%s){ .is_err = 1, .err = %s.err };", tmp, retT, tmp)
	if e.Expr.ExprType().Val != nil && e.Expr.ExprType().Val.Kind != ir.TypeVoid {
		return tmp + ".val", nil
	}
	return "0", nil
}

func (g *Generator) emitOr(e *ir.Or) (string, error) {
	inner, err := g.emitExpr(e.Expr)
	if err != nil {
		return "", err
	}
	resT := g.resTypeName(e.Expr.ExprType())
	tmp := g.freshTmp("or")
	g.writeLine("%s %s = %s;", resT, tmp, inner)
	if e.Fallback != nil {
		fb, err := g.emitExpr(e.Fallback)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s.is_err ? (%s) : (%s.val))", tmp, fb, tmp), nil
	}
	if e.Handler != nil {
		g.writeLine("if (%s.is_err) {", tmp)
		g.indent++
		if e.ErrName != "" {
			g.writeLine("int64_t %s = %s.err;", cIdent(e.ErrName), tmp)
		}
		if err := g.emitBlock(e.Handler); err != nil {
			return "", err
		}
		g.indent--
		g.writeLine("}")
		if e.Expr.ExprType().Val != nil && e.Expr.ExprType().Val.Kind != ir.TypeVoid {
			return tmp + ".val", nil
		}
		return "0", nil
	}
	return "0", nil
}

const cRuntimeHeader = `#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static char* marsh_fmt(const char* fmt, ...) {
    va_list args, args2;
    va_start(args, fmt);
    va_copy(args2, args);
    int n = vsnprintf(NULL, 0, fmt, args);
    va_end(args);
    char* buf = (char*)malloc((size_t)n + 1);
    if (buf) vsnprintf(buf, (size_t)n + 1, fmt, args2);
    va_end(args2);
    return buf ? buf : "";
}
`
