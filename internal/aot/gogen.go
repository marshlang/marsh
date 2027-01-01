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
		return "int64"
	case ir.TypeClass:
		return "*" + goIdent(t.Name)
	case ir.TypeList:
		return "[]" + g.goTypeOrAny(t.Elem)
	case ir.TypeMap:
		return "map[" + g.goTypeOrAny(t.Key) + "]" + g.goTypeOrAny(t.Val)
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
			return fmt.Errorf("aot error: tuple destructuring is not yet supported in Go backend")
		}
		name := goIdent(s.Name)
		if s.Init == nil {
			g.writeLine("var %s %s", name, g.goTypeOrAny(s.Type))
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
		g.writeLine("return %s{isErr: true, err: int64(%s)}", g.goType(g.curRetType), val)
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
		return fmt.Sprintf("int64(%d)", e.Ordinal), nil
	case *ir.FieldRef:
		if e.Object == nil {
			return "self." + goIdent(e.Name), nil
		}
		obj, err := g.emitExpr(e.Object)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s.%s", obj, goIdent(e.Name)), nil
	case *ir.StaticFieldRef:
		return goIdent(e.Owner) + "__" + goIdent(e.Name), nil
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
		return fmt.Sprintf("%s[%s]", obj, idx), nil
	case *ir.Unary:
		sub, err := g.emitExpr(e.Expr)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s(%s))", e.Op.String(), sub), nil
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
	cls := g.prog.Classes[e.ClassName]
	if cls == nil {
		return "", fmt.Errorf("aot error: unknown class '%s'", e.ClassName)
	}
	var fields []string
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
	var args []string
	for _, a := range e.Args {
		v, err := g.emitExpr(a)
		if err != nil {
			return "", err
		}
		args = append(args, v)
	}
	switch e.FuncName {
	case "println":
		return fmt.Sprintf("fmt.Println(%s)", strings.Join(args, ", ")), nil
	case "print":
		return fmt.Sprintf("fmt.Print(%s)", strings.Join(args, ", ")), nil
	case "eprintln":
		return fmt.Sprintf("fmt.Fprintln(os.Stderr, %s)", strings.Join(args, ", ")), nil
	case "eprint":
		return fmt.Sprintf("fmt.Fprint(os.Stderr, %s)", strings.Join(args, ", ")), nil
	case "toString":
		return fmt.Sprintf("fmt.Sprint(%s)", strings.Join(args, ", ")), nil
	case "len":
		return fmt.Sprintf("int64(len(%s))", strings.Join(args, ", ")), nil
	case "exit":
		return fmt.Sprintf("os.Exit(int(%s))", args[0]), nil
	case "sha256Hex":
		return fmt.Sprintf("marshSha256(%s)", args[0]), nil
	case "base64Encode":
		return fmt.Sprintf("base64.StdEncoding.EncodeToString([]byte(%s))", args[0]), nil
	case "base64Decode":
		return fmt.Sprintf("marshBase64Decode(%s)", args[0]), nil
	case "nowMs":
		return "time.Now().UnixMilli()", nil
	case "sleep":
		return fmt.Sprintf("time.Sleep(time.Duration(%s) * time.Millisecond)", args[0]), nil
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
			g.writeLine("%s := %s.err", goIdent(e.ErrName), tmp)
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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"time"
)

var _ = sha256.New
var _ = base64.StdEncoding
var _ = hex.EncodeToString
var _ = fmt.Sprintf
var _ = os.Exit
var _ = time.Now

type marshRes[T any] struct {
	isErr bool
	err   int64
	val   T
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
