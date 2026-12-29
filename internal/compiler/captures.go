package compiler

import "github.com/marshlang/marsh/internal/ir"

func collectCapturedNames(body *ir.Block, expr ir.Expr) map[string]bool {
	out := make(map[string]bool)
	if body != nil {
		walkBlockCaptures(body, out)
	}
	if expr != nil {
		walkExprCaptures(expr, out)
	}
	return out
}

func walkBlockCaptures(b *ir.Block, out map[string]bool) {
	if b == nil {
		return
	}
	for _, st := range b.Stmts {
		walkStmtCaptures(st, out)
	}
}

func walkStmtCaptures(s ir.Stmt, out map[string]bool) {
	switch st := s.(type) {
	case *ir.Block:
		walkBlockCaptures(st, out)
	case *ir.VarDecl:
		walkExprCaptures(st.Init, out)
	case *ir.Assign:
		walkExprCaptures(st.Target, out)
		walkExprCaptures(st.Value, out)
	case *ir.ExprStmt:
		walkExprCaptures(st.Expr, out)
	case *ir.If:
		walkExprCaptures(st.Cond, out)
		walkBlockCaptures(st.Then, out)
		walkStmtCaptures(st.Else, out)
	case *ir.While:
		walkExprCaptures(st.Cond, out)
		walkBlockCaptures(st.Body, out)
	case *ir.For:
		walkStmtCaptures(st.Init, out)
		walkExprCaptures(st.Cond, out)
		walkStmtCaptures(st.Post, out)
		walkBlockCaptures(st.Body, out)
	case *ir.ForEach:
		walkExprCaptures(st.Iterable, out)
		walkExprCaptures(st.RangeStart, out)
		walkExprCaptures(st.RangeEnd, out)
		walkBlockCaptures(st.Body, out)
	case *ir.Return:
		walkExprCaptures(st.Value, out)
	case *ir.Fail:
		walkExprCaptures(st.Value, out)
	case *ir.Defer:
		walkStmtCaptures(st.Stmt, out)
	}
}

func walkExprCaptures(e ir.Expr, out map[string]bool) {
	if e == nil {
		return
	}
	switch ex := e.(type) {
	case *ir.Lambda:
		for _, name := range ex.Captures {
			out[name] = true
		}
	case *ir.Spawn:
		for _, name := range ex.Captures {
			out[name] = true
		}
	case *ir.FieldRef:
		walkExprCaptures(ex.Object, out)
	case *ir.InterpString:
		for _, p := range ex.Parts {
			if p.IsExpr {
				walkExprCaptures(p.Expr, out)
			}
		}
	case *ir.TupleLit:
		for _, el := range ex.Elements {
			walkExprCaptures(el, out)
		}
	case *ir.ListLit:
		for _, el := range ex.Elements {
			walkExprCaptures(el, out)
		}
	case *ir.MapLit:
		for _, ent := range ex.Entries {
			walkExprCaptures(ent.Key, out)
			walkExprCaptures(ent.Value, out)
		}
	case *ir.Unary:
		walkExprCaptures(ex.Expr, out)
	case *ir.IncDec:
		walkExprCaptures(ex.Target, out)
	case *ir.Binary:
		walkExprCaptures(ex.Left, out)
		walkExprCaptures(ex.Right, out)
	case *ir.IsCheck:
		walkExprCaptures(ex.Expr, out)
	case *ir.Call:
		walkExprCaptures(ex.Callee, out)
		walkExprCaptures(ex.Receiver, out)
		for _, a := range ex.Args {
			walkExprCaptures(a, out)
		}
	case *ir.New:
		for _, a := range ex.Args {
			walkExprCaptures(a, out)
		}
	case *ir.Index:
		walkExprCaptures(ex.Object, out)
		walkExprCaptures(ex.Index, out)
	case *ir.Slice:
		walkExprCaptures(ex.Object, out)
		walkExprCaptures(ex.Start, out)
		walkExprCaptures(ex.End, out)
	case *ir.Propagate:
		walkExprCaptures(ex.Expr, out)
	case *ir.Ternary:
		walkExprCaptures(ex.Cond, out)
		walkExprCaptures(ex.Then, out)
		walkExprCaptures(ex.Else, out)
	case *ir.Or:
		walkExprCaptures(ex.Expr, out)
		walkExprCaptures(ex.Fallback, out)
		walkBlockCaptures(ex.Handler, out)
	case *ir.Match:
		walkExprCaptures(ex.Subject, out)
		for _, arm := range ex.Arms {
			for _, p := range arm.Patterns {
				walkExprCaptures(p, out)
			}
			walkExprCaptures(arm.Guard, out)
			walkExprCaptures(arm.Expr, out)
			walkBlockCaptures(arm.Block, out)
		}
	}
}
