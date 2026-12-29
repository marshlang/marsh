package checker

import (
	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/ir"
)

func (c *Checker) tryResolveExtensionCall(ex *ast.CallExpr, mem *ast.MemberExpr, sc *scope) (ir.Expr, bool) {
	// Skip static class / alias calls handled earlier or enum access.
	obj := c.checkExpr(mem.Object, sc)
	objType := obj.ExprType()
	if objType.Kind == ir.TypeInvalid {
		return nil, false
	}

	// Don't shadow real class/interface/built-in methods.
	switch objType.Kind {
	case ir.TypeClass:
		if c.lookupMethodInHierarchy(c.prog.Classes[objType.Name], mem.Name) != nil {
			return nil, false
		}
	case ir.TypeInterface:
		if _, ok := c.prog.Interfaces[objType.Name].Methods[mem.Name]; ok {
			return nil, false
		}
	case ir.TypeList:
		switch mem.Name {
		case "Add", "Pop", "Len", "Contains", "Clear":
			return nil, false
		}
	case ir.TypeMap:
		switch mem.Name {
		case "Set", "Get", "ContainsKey", "Remove", "Len", "Keys":
			return nil, false
		}
	case ir.TypeString:
		switch mem.Name {
		case "Len", "Contains", "StartsWith", "EndsWith", "Trim", "ToUpper", "ToLower", "Split":
			return nil, false
		}
	}

	// Concrete extension function: `pub int Double(this int x)`
	if fn, ok := c.lookupFuncScoped("", mem.Name); ok && fn.IsExtension && len(fn.Params) > 0 {
		if c.isAssignable(fn.Params[0].Type, objType) {
			if !c.canAccessModule(fn.Module, fn.Visibility) {
				c.addError(ex.Span, "extension method '%s' is private to module '%s'", mem.Name, fn.Module)
			}
			tailArgs := c.checkCallArgsWithParams(ex.Args, sc, fn.Params[1:], mem.Name)
			allArgs := append([]ir.Expr{obj}, tailArgs...)
			r := &ir.Call{FuncName: fn.Name, Args: allArgs}
			r.Span, r.Type = ex.Span, fn.ReturnType
			return r, true
		}
	}

	// Generic extension function: `pub List<R> Select<T, R>(this List<T> items, Func<T, R> mapper)`
	if tmpl, ok := c.genericFuncs[mem.Name]; ok && len(tmpl.Params) > 0 && tmpl.Params[0].IsThis {
		if !c.canAccessModule(tmpl.Span.File, int(tmpl.Visibility)) {
			c.addError(ex.Span, "extension method '%s' is private to module '%s'", tmpl.Name, tmpl.Span.File)
		}
		tArgs := c.inferExtensionTypeArgs(tmpl, objType, ex.Args, sc)
		fn := c.instantiateFunc(tmpl, tArgs, ex.Span)
		tailArgs := c.checkCallArgsWithParams(ex.Args, sc, fn.Params[1:], tmpl.Name)
		allArgs := append([]ir.Expr{obj}, tailArgs...)
		r := &ir.Call{FuncName: fn.Name, Args: allArgs}
		r.Span, r.Type = ex.Span, fn.ReturnType
		return r, true
	}

	return nil, false
}

func (c *Checker) inferExtensionTypeArgs(d *ast.FuncDecl, recvType *ir.Type, astArgs []ast.Expr, sc *scope) []*ir.Type {
	paramSet := make(map[string]bool, len(d.TypeParams))
	for _, tp := range d.TypeParams {
		paramSet[tp] = true
	}
	inferred := make(map[string]*ir.Type, len(d.TypeParams))

	// First unify the `this` receiver parameter.
	unifyTypeRef(d.Params[0].Type, recvType, paramSet, inferred)

	// Then unify non-lambda arguments.
	for i := 0; i < len(astArgs) && i+1 < len(d.Params); i++ {
		if _, isLam := astArgs[i].(*ast.LambdaExpr); isLam {
			continue
		}
		argExpr := c.checkExpr(astArgs[i], sc)
		unifyTypeRef(d.Params[i+1].Type, argExpr.ExprType(), paramSet, inferred)
	}

	// Finally unify lambda arguments with expected types.
	for i := 0; i < len(astArgs) && i+1 < len(d.Params); i++ {
		lam, isLam := astArgs[i].(*ast.LambdaExpr)
		if !isLam {
			continue
		}
		pat := d.Params[i+1].Type
		if pat.Name == "Func" && len(pat.TypeArgs) >= 1 {
			expParams := make([]*ir.Type, len(pat.TypeArgs)-1)
			for j := range expParams {
				if sub, ok := inferred[pat.TypeArgs[j].Name]; ok {
					expParams[j] = sub
				} else {
					expParams[j] = c.resolveTypeIfConcrete(pat.TypeArgs[j], paramSet)
				}
			}
			var expFunc *ir.Type
			if sub, ok := inferred[pat.TypeArgs[len(pat.TypeArgs)-1].Name]; ok {
				expFunc = ir.NewFunc(expParams, sub)
			} else {
				expFunc = ir.NewFunc(expParams, ir.Any)
			}
			lamIR := c.checkLambda(lam, sc, expFunc)
			unifyTypeRef(pat, lamIR.ExprType(), paramSet, inferred)
		}
	}

	out := make([]*ir.Type, len(d.TypeParams))
	for i, tp := range d.TypeParams {
		if t, ok := inferred[tp]; ok {
			out[i] = t
		} else {
			c.addError(d.Span, "cannot infer type argument '%s' for extension method '%s'", tp, d.Name)
			out[i] = ir.Invalid
		}
	}
	return out
}
