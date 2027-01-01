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

// GoGenerator lowers a Typed IR program into standalone Go source code.
type GoGenerator struct {
	prog       *ir.Program
	out        *strings.Builder
	tmpCounter int
	indent     int
	curRetType *ir.Type
	curClass   *ir.Class
}

// GenerateGo compiles a Typed IR program into standalone Go source code.
func GenerateGo(prog *ir.Program) (string, error) {
	g := &GoGenerator{prog: prog, out: &strings.Builder{}}
	return g.generate()
}

// BuildNativeGo lowers prog to Go and compiles it with `go build` into outPath.
func BuildNativeGo(prog *ir.Program, outPath string) error {
	goSrc, err := GenerateGo(prog)
	if err != nil {
		return err
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return fmt.Errorf("aot error: 'go' toolchain not found in PATH")
	}
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		absOut = outPath
	}
	tmpDir, err := os.MkdirTemp("", "marsh-aot-go-*")
	if err != nil {
		return fmt.Errorf("aot error: cannot create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module marshout\n\ngo 1.22\n"), 0o644); err != nil {
		return fmt.Errorf("aot error: cannot write go.mod: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(goSrc), 0o644); err != nil {
		return fmt.Errorf("aot error: cannot write main.go: %w", err)
	}
	cmd := exec.Command(goBin, "build", "-trimpath", "-o", absOut, ".")
	cmd.Dir = tmpDir
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("aot error: go build failed: %w\n%s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (g *GoGenerator) freshTmp(prefix string) string {
	g.tmpCounter++
	return fmt.Sprintf("_%s_%d", prefix, g.tmpCounter)
}

func (g *GoGenerator) writeLine(format string, args ...any) {
	g.out.WriteString(strings.Repeat("\t", g.indent))
	fmt.Fprintf(g.out, format, args...)
	g.out.WriteByte('\n')
}

func goIdent(name string) string {
	r := strings.NewReplacer(".", "__", "$", "_", "<", "_", ">", "_", ",", "_", " ", "_")
	return "m_" + r.Replace(name)
}

func (g *GoGenerator) goType(t *ir.Type) string {
	if t == nil || t.Kind == ir.TypeVoid {
		return ""
	}
	switch t.Kind {
	case ir.TypeInt:
		return "int64"
	case ir.TypeFloat:
		return "float64"
	case ir.TypeBool:
		return "bool"
	case ir.TypeChar:
		return "rune"
	case ir.TypeString:
		return "string"
	case ir.TypeEnum, ir.TypeErrorEnum:
		if t.Name != "" {
			if _, ok := g.prog.Enums[t.Name]; ok {
				return goIdent(t.Name)
			}
		}
		return "int64"
	case ir.TypeClass:
		return "*" + goIdent(t.Name)
	case ir.TypeList:
		return "[]" + g.goTypeOrAny(t.Elem)
	case ir.TypeMap:
		return "map[" + g.goTypeOrAny(t.Key) + "]" + g.goTypeOrAny(t.Val)
	case ir.TypeTuple:
		return "[]any"
	case ir.TypeTask:
		return "*marshTask[" + g.goTypeOrAny(t.Elem) + "]"
	case ir.TypeChan:
		return "*marshChan[" + g.goTypeOrAny(t.Elem) + "]"
	case ir.TypeErrorUnion:
		return "marshRes[" + g.goTypeOrAny(t.Val) + "]"
	case ir.TypeNullable:
		if t.Elem != nil && t.Elem.Kind == ir.TypeClass {
			return "*" + goIdent(t.Elem.Name)
		}
		return "any"
	case ir.TypeFunc:
		var ps []string
		for _, p := range t.Params {
			ps = append(ps, g.goTypeOrAny(p))
		}
		ret := g.goType(t.Ret)
		if ret == "" {
			return fmt.Sprintf("func(%s)", strings.Join(ps, ", "))
		}
		return fmt.Sprintf("func(%s) %s", strings.Join(ps, ", "), ret)
	default:
		return "any"
	}
}

func (g *GoGenerator) goTypeOrAny(t *ir.Type) string {
	if t == nil || t.Kind == ir.TypeVoid {
		return "struct{}"
	}
	return g.goType(t)
}

func (g *GoGenerator) generate() (string, error) {
	g.out.WriteString(goRuntimeHeader)
	g.out.WriteByte('\n')

	// Emit named enum types with String() so formatting matches the VM byte-for-byte.
	for _, en := range g.prog.Enums {
		ename := goIdent(en.Name)
		fmt.Fprintf(g.out, "type %s int64\n", ename)
		fmt.Fprintf(g.out, "func (e %s) String() string {\n\tswitch e {\n", ename)
		for i, v := range en.Order {
			fmt.Fprintf(g.out, "\tcase %d:\n\t\treturn %s\n", i, strconv.Quote(en.Name+"."+v))
		}
		fmt.Fprintf(g.out, "\t}\n\treturn fmt.Sprintf(%s, e)\n}\n\n", strconv.Quote(en.Name+"(%d)"))
	}

	// Emit class structs and static fields.
	for _, cls := range g.prog.ClassOrder {
		cname := goIdent(cls.Name)
		fmt.Fprintf(g.out, "type %s struct {\n", cname)
		for cur := cls; cur != nil; cur = cur.Base {
			for _, f := range cur.Fields {
				if f.IsStatic {
					continue
				}
				fmt.Fprintf(g.out, "\t%s %s\n", goIdent(f.Name), g.goTypeOrAny(f.Type))
			}
		}
		g.out.WriteString("}\n")
		for _, f := range cls.Fields {
			if f.IsStatic {
				fmt.Fprintf(g.out, "var %s__%s %s\n", cname, goIdent(f.Name), g.goTypeOrAny(f.Type))
			}
		}
		g.out.WriteByte('\n')
	}

	// Emit class methods.
	for _, cls := range g.prog.ClassOrder {
		for _, m := range cls.MethodList {
			if m.IsAbstract || m.IsExtern || m.Body == nil {
				continue
			}
			g.curClass = cls
			g.curRetType = m.ReturnType
			g.writeMethodHeader(cls, m)
			g.out.WriteString(" {\n")
			g.indent = 1
			if err := g.emitBlock(m.Body); err != nil {
				return "", err
			}
			if m.ReturnType != nil && m.ReturnType.Kind == ir.TypeErrorUnion && (m.ReturnType.Val == nil || m.ReturnType.Val.Kind == ir.TypeVoid) {
				g.writeLine("return %s{}", g.goType(m.ReturnType))
			}
			g.indent = 0
			g.out.WriteString("}\n\n")
		}
	}
	g.curClass = nil

	// Emit top-level functions.
	hasMain := false
	for _, fn := range g.prog.FuncOrder {
		if fn.Name == "main" {
			hasMain = true
		}
		g.curRetType = fn.ReturnType
		g.writeFuncHeader(fn)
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

	// Emit static field initializers in func init().
	var staticInits []string
	for _, cls := range g.prog.ClassOrder {
		cname := goIdent(cls.Name)
		for _, f := range cls.Fields {
			if !f.IsStatic || f.Init == nil {
				continue
			}
			val, err := g.emitExpr(f.Init)
			if err != nil {
				return "", err
			}
			staticInits = append(staticInits, fmt.Sprintf("\t%s__%s = %s", cname, goIdent(f.Name), val))
		}
	}
	if len(staticInits) > 0 {
		g.out.WriteString("func init() {\n")
		for _, line := range staticInits {
			g.out.WriteString(line + "\n")
		}
		g.out.WriteString("}\n\n")
	}

	g.out.WriteString("func main() {\n\tos.Exit(int(m_main()))\n}\n")
	return g.out.String(), nil
}

func (g *GoGenerator) writeFuncHeader(fn *ir.Func) {
	var params []string
	for _, p := range fn.Params {
		params = append(params, fmt.Sprintf("%s %s", goIdent(p.Name), g.goTypeOrAny(p.Type)))
	}
	ret := g.goType(fn.ReturnType)
	if ret != "" {
		fmt.Fprintf(g.out, "func %s(%s) %s", goIdent(fn.Name), strings.Join(params, ", "), ret)
	} else {
		fmt.Fprintf(g.out, "func %s(%s)", goIdent(fn.Name), strings.Join(params, ", "))
	}
}

func (g *GoGenerator) writeMethodHeader(cls *ir.Class, m *ir.Method) {
	var params []string
	if !m.IsStatic {
		params = append(params, fmt.Sprintf("self *%s", goIdent(cls.Name)))
	}
	for _, p := range m.Params {
		params = append(params, fmt.Sprintf("%s %s", goIdent(p.Name), g.goTypeOrAny(p.Type)))
	}
	ret := g.goType(m.ReturnType)
	if ret != "" {
		fmt.Fprintf(g.out, "func %s__%s(%s) %s", goIdent(cls.Name), goIdent(m.Name), strings.Join(params, ", "), ret)
	} else {
		fmt.Fprintf(g.out, "func %s__%s(%s)", goIdent(cls.Name), goIdent(m.Name), strings.Join(params, ", "))
	}
}

func (g *GoGenerator) emitBlock(b *ir.Block) error {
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

func (g *GoGenerator) emitStmt(st ir.Stmt) error {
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
			tmp := g.freshTmp("tup")
			val, err := g.emitExpr(s.Init)
			if err != nil {
				return err
			}
			g.writeLine("%s := %s", tmp, val)
			tTypes := s.Init.ExprType().Tuple
			for i, n := range s.Names {
				gt := "any"
				if i < len(tTypes) {
					gt = g.goTypeOrAny(tTypes[i])
				}
				g.writeLine("var %s %s = %s[%d].(%s)", goIdent(n), gt, tmp, i, gt)
				g.writeLine("_ = %s", goIdent(n))
			}
			return nil
		}
		name := goIdent(s.Name)
		if s.Init == nil {
			g.writeLine("var %s %s", name, g.goTypeOrAny(s.Type))
			g.writeLine("_ = %s", name)
			return nil
		}
		if ml, ok := s.Init.(*ir.MapLit); ok && len(ml.Entries) == 0 {
			g.writeLine("var %s %s = %s{}", name, g.goTypeOrAny(s.Type), g.goTypeOrAny(s.Type))
			g.writeLine("_ = %s", name)
			return nil
		}
		if ll, ok := s.Init.(*ir.ListLit); ok && len(ll.Elements) == 0 {
			g.writeLine("var %s %s = %s{}", name, g.goTypeOrAny(s.Type), g.goTypeOrAny(s.Type))
			g.writeLine("_ = %s", name)
			return nil
		}
		val, err := g.emitExpr(s.Init)
		if err != nil {
			return err
		}
		g.writeLine("var %s %s = %s", name, g.goTypeOrAny(s.Type), val)
		g.writeLine("_ = %s", name)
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
		g.writeLine("%s %s %s", tgt, s.Op.String(), val)
		return nil

	case *ir.ExprStmt:
		if inc, ok := s.Expr.(*ir.IncDec); ok {
			tgt, err := g.emitExpr(inc.Target)
			if err != nil {
				return err
			}
			g.writeLine("%s%s", tgt, inc.Op.String())
			return nil
		}
		val, err := g.emitExpr(s.Expr)
		if err != nil {
			return err
		}
		if _, isOr := s.Expr.(*ir.Or); isOr {
			g.writeLine("_ = %s", val)
			return nil
		}
		if _, isProp := s.Expr.(*ir.Propagate); isProp {
			g.writeLine("_ = %s", val)
			return nil
		}
		g.writeLine("%s", val)
		return nil

	case *ir.If:
		cond, err := g.emitExpr(s.Cond)
		if err != nil {
			return err
		}
		g.writeLine("if %s {", cond)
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
		g.writeLine("for %s {", cond)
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
		cond := "true"
		if s.Cond != nil {
			var err error
			cond, err = g.emitExpr(s.Cond)
			if err != nil {
				return err
			}
		}
		g.writeLine("for %s {", cond)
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
		v := goIdent(s.Name)
		if s.RangeStart != nil && s.RangeEnd != nil {
			start, err := g.emitExpr(s.RangeStart)
			if err != nil {
				return err
			}
			end, err := g.emitExpr(s.RangeEnd)
			if err != nil {
				return err
			}
			g.writeLine("for %s := int64(%s); %s < int64(%s); %s++ {", v, start, v, end, v)
		} else if s.Iterable.ExprType() != nil && s.Iterable.ExprType().Kind == ir.TypeChan {
			iter, err := g.emitExpr(s.Iterable)
			if err != nil {
				return err
			}
			g.writeLine("for %s := range %s.ch {", v, iter)
		} else {
			iter, err := g.emitExpr(s.Iterable)
			if err != nil {
				return err
			}
			g.writeLine("for _, %s := range %s {", v, iter)
		}
		g.indent++
		g.writeLine("_ = %s", v)
		if err := g.emitBlock(s.Body); err != nil {
			return err
		}
		g.indent--
		g.writeLine("}")
		return nil

	case *ir.Defer:
		g.writeLine("defer func() {")
		g.indent++
		if err := g.emitStmt(s.Stmt); err != nil {
			return err
		}
		g.indent--
		g.writeLine("}()")
		return nil

	case *ir.Return:
		if s.Value == nil {
			if g.curRetType != nil && g.curRetType.Kind == ir.TypeErrorUnion {
				g.writeLine("return %s{}", g.goType(g.curRetType))
				return nil
			}
			g.writeLine("return")
			return nil
		}
		val, err := g.emitExpr(s.Value)
		if err != nil {
			return err
		}
		if g.curRetType != nil && g.curRetType.Kind == ir.TypeErrorUnion &&
			(s.Value.ExprType() == nil || s.Value.ExprType().Kind != ir.TypeErrorUnion) {
			g.writeLine("return %s{val: %s}", g.goType(g.curRetType), val)
			return nil
		}
		g.writeLine("return %s", val)
		return nil

	case *ir.Fail:
		val, err := g.emitExpr(s.Value)
		if err != nil {
			return err
		}
		g.writeLine("return %s{isErr: true, err: %s}", g.goType(g.curRetType), val)
		return nil

	case *ir.Break:
		g.writeLine("break")
		return nil

	case *ir.Continue:
		g.writeLine("continue")
		return nil

	default:
		return fmt.Errorf("aot error: unsupported statement %T in Go backend", st)
	}
}

func (g *GoGenerator) emitExpr(ex ir.Expr) (string, error) {
	if ex == nil {
		return "nil", nil
	}
	switch e := ex.(type) {
	case *ir.IntLit:
		return fmt.Sprintf("int64(%d)", e.Value), nil
	case *ir.FloatLit:
		return strconv.FormatFloat(e.Value, 'g', -1, 64), nil
	case *ir.BoolLit:
		if e.Value {
			return "true", nil
		}
		return "false", nil
	case *ir.CharLit:
		return strconv.QuoteRune(e.Value), nil
	case *ir.StringLit:
		return strconv.Quote(e.Value), nil
	case *ir.NullLit:
		return "nil", nil
	case *ir.ThisExpr:
		return "self", nil
	case *ir.VarRef:
		return goIdent(e.Name), nil
	case *ir.EnumVariant:
		if _, ok := g.prog.Enums[e.EnumName]; ok {
			return fmt.Sprintf("%s(%d)", goIdent(e.EnumName), e.Ordinal), nil
		}
		return fmt.Sprintf("int64(%d)", e.Ordinal), nil
	case *ir.FieldRef:
		objStr := "self"
		if e.Object != nil {
			var err error
			objStr, err = g.emitExpr(e.Object)
			if err != nil {
				return "", err
			}
			// Tuple .ItemN access.
			if e.Object.ExprType() != nil && e.Object.ExprType().Kind == ir.TypeTuple && strings.HasPrefix(e.Name, "Item") {
				idx, err := strconv.Atoi(strings.TrimPrefix(e.Name, "Item"))
				if err == nil && idx >= 1 {
					return fmt.Sprintf("%s[%d].(%s)", objStr, idx-1, g.goTypeOrAny(e.ExprType())), nil
				}
			}
		}
		return fmt.Sprintf("%s.%s", objStr, goIdent(e.Name)), nil
	case *ir.StaticFieldRef:
		return goIdent(e.Owner) + "__" + goIdent(e.Name), nil
	case *ir.TupleLit:
		var items []string
		for _, it := range e.Elements {
			v, err := g.emitExpr(it)
			if err != nil {
				return "", err
			}
			items = append(items, v)
		}
		return fmt.Sprintf("[]any{%s}", strings.Join(items, ", ")), nil
	case *ir.ListLit:
		var items []string
		for _, it := range e.Elements {
			v, err := g.emitExpr(it)
			if err != nil {
				return "", err
			}
			items = append(items, v)
		}
		return fmt.Sprintf("%s{%s}", g.goType(e.ExprType()), strings.Join(items, ", ")), nil
	case *ir.MapLit:
		var pairs []string
		for _, ent := range e.Entries {
			k, err := g.emitExpr(ent.Key)
			if err != nil {
				return "", err
			}
			v, err := g.emitExpr(ent.Value)
			if err != nil {
				return "", err
			}
			pairs = append(pairs, fmt.Sprintf("%s: %s", k, v))
		}
		return fmt.Sprintf("%s{%s}", g.goType(e.ExprType()), strings.Join(pairs, ", ")), nil
	case *ir.Index:
		obj, err := g.emitExpr(e.Object)
		if err != nil {
			return "", err
		}
		idx, err := g.emitExpr(e.Index)
		if err != nil {
			return "", err
		}
		if e.Object.ExprType() != nil && e.Object.ExprType().Kind == ir.TypeList {
			return fmt.Sprintf("%s[marshIdx(len(%s), %s)]", obj, obj, idx), nil
		}
		return fmt.Sprintf("%s[%s]", obj, idx), nil
	case *ir.Slice:
		obj, err := g.emitExpr(e.Object)
		if err != nil {
			return "", err
		}
		start := "int64(0)"
		if e.Start != nil {
			start, err = g.emitExpr(e.Start)
			if err != nil {
				return "", err
			}
		}
		end := fmt.Sprintf("int64(len(%s))", obj)
		if e.End != nil {
			end, err = g.emitExpr(e.End)
			if err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("%s[marshBound(len(%s), %s):marshBound(len(%s), %s)]", obj, obj, start, obj, end), nil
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
		delta := "int64(1)"
		if e.Op == token.MINUS_MINUS {
			delta = "int64(-1)"
		}
		if e.Prefix {
			return fmt.Sprintf("func() int64 { %s += %s; return %s }()", tgt, delta, tgt), nil
		}
		return fmt.Sprintf("func() int64 { _old := %s; %s += %s; return _old }()", tgt, tgt, delta), nil
	case *ir.Binary:
		left, err := g.emitExpr(e.Left)
		if err != nil {
			return "", err
		}
		right, err := g.emitExpr(e.Right)
		if err != nil {
			return "", err
		}
		if e.Op == token.COALESCE {
			return fmt.Sprintf("func() %s { if (%s) != nil { return (%s).(%s) }; return %s }()",
				g.goTypeOrAny(e.ExprType()), left, left, g.goTypeOrAny(e.ExprType()), right), nil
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
		return fmt.Sprintf("func() %s { if %s { return %s }; return %s }()", g.goTypeOrAny(e.ExprType()), cond, thenE, elseE), nil
	case *ir.InterpString:
		return g.emitInterpString(e)
	case *ir.New:
		return g.emitNew(e)
	case *ir.Call:
		return g.emitCall(e)
	case *ir.Lambda:
		return g.emitLambda(e)
	case *ir.Spawn:
		return g.emitSpawn(e)
	case *ir.Match:
		return g.emitMatch(e)
	case *ir.Propagate:
		return g.emitPropagate(e)
	case *ir.Or:
		return g.emitOr(e)
	default:
		return "", fmt.Errorf("aot error: unsupported expression %T in Go backend", ex)
	}
}

func (g *GoGenerator) emitInterpString(e *ir.InterpString) (string, error) {
	var fmtBuf strings.Builder
	var args []string
	for _, p := range e.Parts {
		if !p.IsExpr {
			fmtBuf.WriteString(strings.ReplaceAll(p.Text, "%", "%%"))
			continue
		}
		val, err := g.emitExpr(p.Expr)
		if err != nil {
			return "", err
		}
		fmtBuf.WriteString("%v")
		args = append(args, val)
	}
	if len(args) == 0 {
		return strconv.Quote(fmtBuf.String()), nil
	}
	return fmt.Sprintf("fmt.Sprintf(%s, %s)", strconv.Quote(fmtBuf.String()), strings.Join(args, ", ")), nil
}

func (g *GoGenerator) emitNew(e *ir.New) (string, error) {
	if e.ExprType() != nil && e.ExprType().Kind == ir.TypeChan {
		capExpr := "int64(0)"
		if len(e.Args) > 0 {
			var err error
			capExpr, err = g.emitExpr(e.Args[0])
			if err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("marshNewChan[%s](%s)", g.goTypeOrAny(e.ExprType().Elem), capExpr), nil
	}
	if cls := g.prog.Classes[e.ClassName]; cls != nil {
		var fields []string
		for _, f := range cls.Fields {
			if f.IsStatic || f.Init == nil {
				continue
			}
			if ml, ok := f.Init.(*ir.MapLit); ok && len(ml.Entries) == 0 {
				fields = append(fields, fmt.Sprintf("%s: %s{}", goIdent(f.Name), g.goTypeOrAny(f.Type)))
			} else if ll, ok := f.Init.(*ir.ListLit); ok && len(ll.Elements) == 0 {
				fields = append(fields, fmt.Sprintf("%s: %s{}", goIdent(f.Name), g.goTypeOrAny(f.Type)))
			} else if v, err := g.emitExpr(f.Init); err == nil {
				fields = append(fields, fmt.Sprintf("%s: %s", goIdent(f.Name), v))
			}
		}
		for i, arg := range e.Args {
			val, err := g.emitExpr(arg)
			if err != nil {
				return "", err
			}
			if i < len(cls.Fields) {
				fields = append(fields, fmt.Sprintf("%s: %s", goIdent(cls.Fields[i].Name), val))
			}
		}
		return fmt.Sprintf("&%s{%s}", goIdent(cls.Name), strings.Join(fields, ", ")), nil
	}
	return "", fmt.Errorf("aot error: unknown class '%s'", e.ClassName)
}

func (g *GoGenerator) emitLambda(e *ir.Lambda) (string, error) {
	var ps []string
	for _, p := range e.Params {
		ps = append(ps, fmt.Sprintf("%s %s", goIdent(p.Name), g.goTypeOrAny(p.Type)))
	}
	ret := g.goType(e.ExprType().Ret)
	var b strings.Builder
	if ret != "" {
		fmt.Fprintf(&b, "func(%s) %s {\n", strings.Join(ps, ", "), ret)
	} else {
		fmt.Fprintf(&b, "func(%s) {\n", strings.Join(ps, ", "))
	}
	savedOut := g.out
	savedIndent := g.indent
	var lb strings.Builder
	lb.WriteString(b.String())
	g.out = &lb
	g.indent = savedIndent + 1
	if e.Expr != nil {
		val, err := g.emitExpr(e.Expr)
		if err != nil {
			g.out = savedOut
			g.indent = savedIndent
			return "", err
		}
		if ret != "" {
			g.writeLine("return %s", val)
		} else {
			g.writeLine("%s", val)
		}
	} else {
		if err := g.emitBlock(e.Body); err != nil {
			g.out = savedOut
			g.indent = savedIndent
			return "", err
		}
	}
	g.indent = savedIndent
	g.out.WriteString(strings.Repeat("\t", savedIndent) + "}")
	res := g.out.String()
	g.out = savedOut
	return res, nil
}

func (g *GoGenerator) emitSpawn(e *ir.Spawn) (string, error) {
	elemType := g.goTypeOrAny(e.ExprType().Elem)
	savedOut := g.out
	savedIndent := g.indent
	savedRet := g.curRetType

	var lb strings.Builder
	fmt.Fprintf(&lb, "marshSpawn[%s](func() %s {\n", elemType, elemType)
	g.out = &lb
	g.indent = savedIndent + 1
	if e.Expr != nil {
		val, err := g.emitExpr(e.Expr)
		if err != nil {
			g.out, g.indent, g.curRetType = savedOut, savedIndent, savedRet
			return "", err
		}
		g.writeLine("return %s", val)
	} else {
		g.curRetType = e.ExprType().Elem
		if err := g.emitBlock(e.Body); err != nil {
			g.out, g.indent, g.curRetType = savedOut, savedIndent, savedRet
			return "", err
		}
		if e.ExprType().Elem == nil || e.ExprType().Elem.Kind == ir.TypeVoid {
			g.writeLine("return struct{}{}")
		}
	}
	g.indent = savedIndent
	g.out.WriteString(strings.Repeat("\t", savedIndent) + "})")
	res := g.out.String()
	g.out, g.indent, g.curRetType = savedOut, savedIndent, savedRet
	return res, nil
}

func (g *GoGenerator) emitMatch(e *ir.Match) (string, error) {
	subj, err := g.emitExpr(e.Subject)
	if err != nil {
		return "", err
	}
	ret := g.goTypeOrAny(e.ExprType())
	savedOut := g.out
	savedIndent := g.indent

	var lb strings.Builder
	fmt.Fprintf(&lb, "func() %s {\n", ret)
	g.out = &lb
	g.indent = savedIndent + 1
	tmp := g.freshTmp("match")
	g.writeLine("%s := %s", tmp, subj)

	for _, arm := range e.Arms {
		var cond string
		if arm.IsWildcard {
			cond = "true"
		} else {
			var parts []string
			for _, pat := range arm.Patterns {
				pv, err := g.emitExpr(pat)
				if err != nil {
					g.out, g.indent = savedOut, savedIndent
					return "", err
				}
				parts = append(parts, fmt.Sprintf("%s == %s", tmp, pv))
			}
			cond = strings.Join(parts, " || ")
		}
		if arm.Guard != nil {
			gv, err := g.emitExpr(arm.Guard)
			if err != nil {
				g.out, g.indent = savedOut, savedIndent
				return "", err
			}
			cond = fmt.Sprintf("(%s) && (%s)", cond, gv)
		}
		g.writeLine("if %s {", cond)
		g.indent++
		if arm.Expr != nil {
			ev, err := g.emitExpr(arm.Expr)
			if err != nil {
				g.out, g.indent = savedOut, savedIndent
				return "", err
			}
			g.writeLine("return %s", ev)
		} else {
			if err := g.emitBlock(arm.Block); err != nil {
				g.out, g.indent = savedOut, savedIndent
				return "", err
			}
		}
		g.indent--
		g.writeLine("}")
	}
	g.writeLine("var _zero %s; return _zero", ret)
	g.indent = savedIndent
	g.out.WriteString(strings.Repeat("\t", savedIndent) + "}()")
	res := g.out.String()
	g.out, g.indent = savedOut, savedIndent
	return res, nil
}

func (g *GoGenerator) emitCall(e *ir.Call) (string, error) {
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
	if e.Indirect {
		callee, err := g.emitExpr(e.Callee)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s(%s)", callee, strings.Join(args, ", ")), nil
	}
	if e.Receiver != nil {
		owner := e.BaseClass
		if owner == "" && e.Receiver.ExprType() != nil {
			owner = e.Receiver.ExprType().Name
		}
		return fmt.Sprintf("%s__%s(%s)", goIdent(owner), goIdent(e.Method), strings.Join(args, ", ")), nil
	}
	return fmt.Sprintf("%s(%s)", goIdent(e.FuncName), strings.Join(args, ", ")), nil
}

func (g *GoGenerator) emitNativeCall(e *ir.Call) (string, error) {
	var recv string
	if e.Receiver != nil {
		var err error
		recv, err = g.emitExpr(e.Receiver)
		if err != nil {
			return "", err
		}
	}
	var args []string
	for _, a := range e.Args {
		v, err := g.emitExpr(a)
		if err != nil {
			return "", err
		}
		args = append(args, v)
	}
	switch e.FuncName {
	// Console / IO
	case "println":
		return fmt.Sprintf("fmt.Println(%s)", strings.Join(args, ", ")), nil
	case "print":
		return fmt.Sprintf("fmt.Print(%s)", strings.Join(args, ", ")), nil
	case "eprintln":
		return fmt.Sprintf("fmt.Fprintln(os.Stderr, %s)", strings.Join(args, ", ")), nil
	case "eprint":
		return fmt.Sprintf("fmt.Fprint(os.Stderr, %s)", strings.Join(args, ", ")), nil
	case "readLine":
		return "marshReadLine()", nil
	case "toString":
		return fmt.Sprintf("fmt.Sprint(%s)", strings.Join(args, ", ")), nil
	case "len":
		return fmt.Sprintf("int64(len(%s))", strings.Join(args, ", ")), nil

	// File / FS
	case "readFile":
		return fmt.Sprintf("marshReadFile(%s)", args[0]), nil
	case "writeFile":
		return fmt.Sprintf("marshWriteFile(%s, %s)", args[0], args[1]), nil
	case "appendFile":
		return fmt.Sprintf("marshAppendFile(%s, %s)", args[0], args[1]), nil
	case "fileExists":
		return fmt.Sprintf("marshFileExists(%s)", args[0]), nil
	case "removeFile":
		return fmt.Sprintf("marshRemoveFile(%s)", args[0]), nil
	case "listDir":
		return fmt.Sprintf("marshListDir(%s)", args[0]), nil
	case "mkdir":
		return fmt.Sprintf("marshMkdir(%s)", args[0]), nil
	case "isDir":
		return fmt.Sprintf("marshIsDir(%s)", args[0]), nil
	case "pathJoin":
		return fmt.Sprintf("filepath.ToSlash(filepath.Join(%s, %s))", args[0], args[1]), nil

	// Convert
	case "parseInt":
		return fmt.Sprintf("marshParseInt(%s)", args[0]), nil
	case "parseFloat":
		return fmt.Sprintf("marshParseFloat(%s)", args[0]), nil

	// Environment
	case "args":
		return "os.Args[1:]", nil
	case "getEnv":
		return fmt.Sprintf("marshGetEnv(%s)", args[0]), nil
	case "exit":
		return fmt.Sprintf("os.Exit(int(%s))", args[0]), nil
	case "nowMs":
		return "time.Now().UnixMilli()", nil
	case "sleep":
		return fmt.Sprintf("time.Sleep(time.Duration(%s) * time.Millisecond)", args[0]), nil
	case "randInt":
		return fmt.Sprintf("marshRandInt(%s, %s)", args[0], args[1]), nil

	// Regex
	case "regexIsMatch":
		return fmt.Sprintf("marshRegexIsMatch(%s, %s)", args[0], args[1]), nil
	case "regexFind":
		return fmt.Sprintf("marshRegexFind(%s, %s)", args[0], args[1]), nil
	case "regexFindAll":
		return fmt.Sprintf("marshRegexFindAll(%s, %s)", args[0], args[1]), nil
	case "regexReplace":
		return fmt.Sprintf("marshRegexReplace(%s, %s, %s)", args[0], args[1], args[2]), nil
	case "regexSplit":
		return fmt.Sprintf("marshRegexSplit(%s, %s)", args[0], args[1]), nil

	// HTTP
	case "httpGet":
		return fmt.Sprintf("marshHttpGet(%s)", args[0]), nil
	case "httpPost":
		return fmt.Sprintf("marshHttpPost(%s, %s, %s)", args[0], args[1], args[2]), nil

	// Crypto
	case "sha256Hex":
		return fmt.Sprintf("marshSha256(%s)", args[0]), nil
	case "base64Encode":
		return fmt.Sprintf("base64.StdEncoding.EncodeToString([]byte(%s))", args[0]), nil
	case "base64Decode":
		return fmt.Sprintf("marshBase64Decode(%s)", args[0]), nil

	// Concurrency
	case "__task_Await":
		return fmt.Sprintf("%s.Await()", recv), nil
	case "__chan_Send":
		return fmt.Sprintf("%s.Send(%s)", recv, args[0]), nil
	case "__chan_Recv":
		return fmt.Sprintf("%s.Recv()", recv), nil
	case "__chan_Close":
		return fmt.Sprintf("%s.Close()", recv), nil

	// List<T>
	case "__list_Add":
		return fmt.Sprintf("%s = append(%s, %s)", recv, recv, args[0]), nil
	case "__list_Pop":
		return fmt.Sprintf("marshListPop(&%s)", recv), nil
	case "__list_Len":
		return fmt.Sprintf("int64(len(%s))", recv), nil
	case "__list_Contains":
		return fmt.Sprintf("marshListContains(%s, %s)", recv, args[0]), nil
	case "__list_Clear":
		return fmt.Sprintf("%s = %s[:0]", recv, recv), nil

	// Map<K, V>
	case "__map_Set":
		return fmt.Sprintf("%s[%s] = %s", recv, args[0], args[1]), nil
	case "__map_Get":
		return fmt.Sprintf("marshMapGet(%s, %s)", recv, args[0]), nil
	case "__map_ContainsKey":
		return fmt.Sprintf("marshMapContainsKey(%s, %s)", recv, args[0]), nil
	case "__map_Remove":
		return fmt.Sprintf("marshMapRemove(%s, %s)", recv, args[0]), nil
	case "__map_Len":
		return fmt.Sprintf("int64(len(%s))", recv), nil
	case "__map_Keys":
		return fmt.Sprintf("marshMapKeys(%s)", recv), nil

	// string
	case "__str_Len":
		return fmt.Sprintf("int64(len(%s))", recv), nil
	case "__str_Contains":
		return fmt.Sprintf("strings.Contains(%s, %s)", recv, args[0]), nil
	case "__str_StartsWith":
		return fmt.Sprintf("strings.HasPrefix(%s, %s)", recv, args[0]), nil
	case "__str_EndsWith":
		return fmt.Sprintf("strings.HasSuffix(%s, %s)", recv, args[0]), nil
	case "__str_Trim":
		return fmt.Sprintf("strings.TrimSpace(%s)", recv), nil
	case "__str_ToUpper":
		return fmt.Sprintf("strings.ToUpper(%s)", recv), nil
	case "__str_ToLower":
		return fmt.Sprintf("strings.ToLower(%s)", recv), nil
	case "__str_Split":
		return fmt.Sprintf("strings.Split(%s, %s)", recv, args[0]), nil

	default:
		return "", fmt.Errorf("aot error: native function '%s' is not yet supported in Go backend", e.FuncName)
	}
}

func (g *GoGenerator) emitPropagate(e *ir.Propagate) (string, error) {
	inner, err := g.emitExpr(e.Expr)
	if err != nil {
		return "", err
	}
	tmp := g.freshTmp("res")
	g.writeLine("%s := %s", tmp, inner)
	g.writeLine("if %s.isErr { return %s{isErr: true, err: %s.err} }", tmp, g.goType(g.curRetType), tmp)
	if e.Expr.ExprType().Val != nil && e.Expr.ExprType().Val.Kind != ir.TypeVoid {
		return tmp + ".val", nil
	}
	return "struct{}{}", nil
}

func (g *GoGenerator) emitOr(e *ir.Or) (string, error) {
	inner, err := g.emitExpr(e.Expr)
	if err != nil {
		return "", err
	}
	tmp := g.freshTmp("or")
	g.writeLine("%s := %s", tmp, inner)
	if e.Fallback != nil {
		fb, err := g.emitExpr(e.Fallback)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("func() %s { if %s.isErr { return %s }; return %s.val }()",
			g.goTypeOrAny(e.Expr.ExprType().Val), tmp, fb, tmp), nil
	}
	if e.Handler != nil {
		g.writeLine("if %s.isErr {", tmp)
		g.indent++
		if e.ErrName != "" {
			errType := "any"
			if e.Expr.ExprType() != nil && e.Expr.ExprType().Err != nil {
				errType = g.goTypeOrAny(e.Expr.ExprType().Err)
			}
			if errType != "any" {
				g.writeLine("%s := marshAsErr[%s](%s.err)", goIdent(e.ErrName), errType, tmp)
			} else {
				g.writeLine("%s := %s.err", goIdent(e.ErrName), tmp)
			}
			g.writeLine("_ = %s", goIdent(e.ErrName))
		}
		if err := g.emitBlock(e.Handler); err != nil {
			return "", err
		}
		g.indent--
		g.writeLine("}")
		if e.Expr.ExprType().Val != nil && e.Expr.ExprType().Val.Kind != ir.TypeVoid {
			return tmp + ".val", nil
		}
		return "struct{}{}", nil
	}
	return "struct{}{}", nil
}

const goRuntimeHeader = `package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	_ = bufio.NewReader
	_ = sha256.New
	_ = base64.StdEncoding
	_ = hex.EncodeToString
	_ = errors.Is
	_ = io.ReadAll
	_ = rand.Int64N
	_ = http.Get
	_ = url.ParseRequestURI
	_ = filepath.Join
	_ = regexp.Compile
	_ = strconv.ParseInt
	_ = strings.TrimSpace
	_ = time.Now
	_ = fmt.Sprintf
	_ = os.Exit
)

type marshRes[T any] struct {
	isErr bool
	err   any
	val   T
}

func marshAsErr[T ~int64](v any) T {
	if t, ok := v.(T); ok {
		return t
	}
	if n, ok := v.(int64); ok {
		return T(n)
	}
	var z T
	return z
}

type marshTask[T any] struct {
	ch chan T
}

func marshSpawn[T any](fn func() T) *marshTask[T] {
	t := &marshTask[T]{ch: make(chan T, 1)}
	go func() { t.ch <- fn() }()
	return t
}

func (t *marshTask[T]) Await() T { return <-t.ch }

type marshChan[T any] struct {
	ch chan T
}

func marshNewChan[T any](cap int64) *marshChan[T] {
	if cap < 0 {
		cap = 0
	}
	return &marshChan[T]{ch: make(chan T, int(cap))}
}

func (c *marshChan[T]) Send(v T) { c.ch <- v }
func (c *marshChan[T]) Recv() any {
	v, ok := <-c.ch
	if !ok {
		return nil
	}
	return v
}
func (c *marshChan[T]) Close() { close(c.ch) }

func marshIdx(n int, i int64) int {
	if i < 0 {
		i += int64(n)
	}
	return int(i)
}

func marshBound(n int, i int64) int {
	if i < 0 {
		i += int64(n)
	}
	if i < 0 {
		return 0
	}
	if i > int64(n) {
		return n
	}
	return int(i)
}

func marshListPop[T any](s *[]T) T {
	n := len(*s)
	v := (*s)[n-1]
	*s = (*s)[:n-1]
	return v
}

func marshListContains[T comparable](s []T, target T) bool {
	for _, v := range s {
		if v == target {
			return true
		}
	}
	return false
}

func marshMapGet[K comparable, V any](m map[K]V, k K) any {
	v, ok := m[k]
	if !ok {
		return nil
	}
	return v
}

func marshMapContainsKey[K comparable, V any](m map[K]V, k K) bool {
	_, ok := m[k]
	return ok
}

func marshMapRemove[K comparable, V any](m map[K]V, k K) bool {
	_, ok := m[k]
	if ok {
		delete(m, k)
	}
	return ok
}

func marshMapKeys[K comparable, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func marshReadLine() any {
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && len(line) == 0 {
		return nil
	}
	return strings.TrimRight(line, "\r\n")
}

func marshMapIoErr(err error) int64 {
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if errors.Is(err, os.ErrPermission) {
		return 1
	}
	return 2
}

func marshReadFile(p string) marshRes[string] {
	b, err := os.ReadFile(p)
	if err != nil {
		return marshRes[string]{isErr: true, err: marshMapIoErr(err)}
	}
	return marshRes[string]{val: string(b)}
}

func marshWriteFile(p, content string) marshRes[struct{}] {
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return marshRes[struct{}]{isErr: true, err: marshMapIoErr(err)}
	}
	return marshRes[struct{}]{}
}

func marshAppendFile(p, content string) marshRes[struct{}] {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return marshRes[struct{}]{isErr: true, err: marshMapIoErr(err)}
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		return marshRes[struct{}]{isErr: true, err: marshMapIoErr(err)}
	}
	return marshRes[struct{}]{}
}

func marshFileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func marshRemoveFile(p string) marshRes[struct{}] {
	if err := os.Remove(p); err != nil {
		return marshRes[struct{}]{isErr: true, err: marshMapIoErr(err)}
	}
	return marshRes[struct{}]{}
}

func marshListDir(p string) marshRes[[]string] {
	entries, err := os.ReadDir(p)
	if err != nil {
		return marshRes[[]string]{isErr: true, err: marshMapIoErr(err)}
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return marshRes[[]string]{val: out}
}

func marshMkdir(p string) marshRes[struct{}] {
	if err := os.MkdirAll(p, 0o755); err != nil {
		return marshRes[struct{}]{isErr: true, err: marshMapIoErr(err)}
	}
	return marshRes[struct{}]{}
}

func marshIsDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func marshParseInt(s string) marshRes[int64] {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return marshRes[int64]{isErr: true, err: 1}
		}
		return marshRes[int64]{isErr: true, err: 0}
	}
	return marshRes[int64]{val: n}
}

func marshParseFloat(s string) marshRes[float64] {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return marshRes[float64]{isErr: true, err: 1}
		}
		return marshRes[float64]{isErr: true, err: 0}
	}
	return marshRes[float64]{val: f}
}

func marshGetEnv(name string) any {
	v, ok := os.LookupEnv(name)
	if !ok {
		return nil
	}
	return v
}

func marshRandInt(lo, hi int64) int64 {
	if hi <= lo {
		return lo
	}
	return lo + rand.Int64N(hi-lo)
}

func marshRegexIsMatch(pat, s string) bool {
	re, err := regexp.Compile(pat)
	return err == nil && re.MatchString(s)
}

func marshRegexFind(pat, s string) any {
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil
	}
	loc := re.FindStringIndex(s)
	if loc == nil {
		return nil
	}
	return s[loc[0]:loc[1]]
}

func marshRegexFindAll(pat, s string) []string {
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil
	}
	return re.FindAllString(s, -1)
}

func marshRegexReplace(pat, s, repl string) string {
	re, err := regexp.Compile(pat)
	if err != nil {
		return s
	}
	return re.ReplaceAllString(s, repl)
}

func marshRegexSplit(pat, s string) []string {
	re, err := regexp.Compile(pat)
	if err != nil {
		return []string{s}
	}
	return re.Split(s, -1)
}

func marshHttpGet(u string) marshRes[string] {
	if _, err := url.ParseRequestURI(u); err != nil {
		return marshRes[string]{isErr: true, err: 0}
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(u)
	if err != nil {
		return marshRes[string]{isErr: true, err: 1}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return marshRes[string]{isErr: true, err: 1}
	}
	return marshRes[string]{val: string(body)}
}

func marshHttpPost(u, ct, body string) marshRes[string] {
	if _, err := url.ParseRequestURI(u); err != nil {
		return marshRes[string]{isErr: true, err: 0}
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Post(u, ct, strings.NewReader(body))
	if err != nil {
		return marshRes[string]{isErr: true, err: 1}
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return marshRes[string]{isErr: true, err: 1}
	}
	return marshRes[string]{val: string(respBody)}
}

func marshSha256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func marshBase64Decode(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}
`
