package checker

import (
	"strings"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/token"
)

func mangleName(base string, typeArgs []*ir.Type) string {
	parts := make([]string, len(typeArgs))
	for i, t := range typeArgs {
		s := t.String()
		s = strings.NewReplacer("<", "_", ">", "", ", ", "_", "?", "_opt", "!", "_err_").Replace(s)
		parts[i] = s
	}
	return base + "__" + strings.Join(parts, "_")
}

func makeTypeEnv(params []string, args []*ir.Type) map[string]*ir.Type {
	env := make(map[string]*ir.Type, len(params))
	for i, name := range params {
		if i < len(args) {
			env[name] = args[i]
		} else {
			env[name] = ir.Invalid
		}
	}
	return env
}

func (c *Checker) instantiateInterface(d *ast.InterfaceDecl, typeArgs []*ir.Type, span token.Span) *ir.Interface {
	if len(typeArgs) != len(d.TypeParams) {
		c.addError(span, "interface '%s' expects %d type arguments, got %d", d.Name, len(d.TypeParams), len(typeArgs))
		return &ir.Interface{Name: d.Name, Methods: make(map[string]*ir.FuncSig), Type: ir.Invalid}
	}
	name := mangleName(d.Name, typeArgs)
	if existing, ok := c.prog.Interfaces[name]; ok {
		return existing
	}

	iface := &ir.Interface{
		Name:       name,
		Module:     d.Span.File,
		Visibility: int(d.Visibility),
		Methods:    make(map[string]*ir.FuncSig),
		Type:       &ir.Type{Kind: ir.TypeInterface, Name: name},
	}
	c.prog.Interfaces[name] = iface

	savedEnv := c.typeParamEnv
	c.typeParamEnv = makeTypeEnv(d.TypeParams, typeArgs)
	for _, m := range d.Methods {
		iface.Methods[m.Name] = &ir.FuncSig{
			Name:       m.Name,
			Params:     c.resolveParams(m.Params),
			ReturnType: c.resolveType(m.ReturnType),
		}
	}
	c.typeParamEnv = savedEnv
	return iface
}

func (c *Checker) instantiateClass(d *ast.ClassDecl, typeArgs []*ir.Type, span token.Span) *ir.Class {
	if len(typeArgs) != len(d.TypeParams) {
		c.addError(span, "class '%s' expects %d type arguments, got %d", d.Name, len(d.TypeParams), len(typeArgs))
		return &ir.Class{Name: d.Name, FieldMap: make(map[string]*ir.Field), PropMap: make(map[string]*ir.Property), Methods: make(map[string]*ir.Method), Type: ir.Invalid}
	}
	name := mangleName(d.Name, typeArgs)
	if existing, ok := c.prog.Classes[name]; ok {
		return existing
	}

	cls := &ir.Class{
		Name:       name,
		Module:     d.Span.File,
		Visibility: int(d.Visibility),
		IsAbstract: d.IsAbstract,
		IsRecord:   d.IsRecord,
		FieldMap:   make(map[string]*ir.Field),
		PropMap:    make(map[string]*ir.Property),
		Methods:    make(map[string]*ir.Method),
		Type:       &ir.Type{Kind: ir.TypeClass, Name: name},
	}
	c.prog.Classes[name] = cls
	c.prog.ClassOrder = append(c.prog.ClassOrder, cls)

	savedEnv := c.typeParamEnv
	savedMod := c.curModule
	savedClass := c.curClass
	savedRet := c.curRetType

	c.typeParamEnv = makeTypeEnv(d.TypeParams, typeArgs)
	c.curModule = d.Span.File
	c.curClass = cls

	// Resolve base class and interfaces.
	for _, b := range d.Bases {
		bt := c.resolveType(b)
		if bt.Kind == ir.TypeClass {
			cls.Base = c.prog.Classes[bt.Name]
		} else if bt.Kind == ir.TypeInterface {
			cls.Interfaces = append(cls.Interfaces, c.prog.Interfaces[bt.Name])
		}
	}

	// Primary constructor params.
	for _, p := range d.PrimaryParams {
		vis := int(ast.VisPrivate)
		if p.HasVis {
			vis = int(p.Visibility)
		}
		f := &ir.Field{
			Name:       p.Name,
			Owner:      cls.Name,
			Type:       c.resolveType(p.Type),
			Visibility: vis,
			IsPrimary:  true,
		}
		cls.Fields = append(cls.Fields, f)
		cls.FieldMap[f.Name] = f
		cls.PrimaryCnt++
	}

	// Explicit fields.
	for _, fd := range d.Fields {
		f := &ir.Field{
			Name:       fd.Name,
			Owner:      cls.Name,
			Type:       c.resolveType(fd.Type),
			Visibility: int(fd.Visibility),
		}
		if fd.Init != nil {
			initExpr := c.checkExprExpected(fd.Init, newScope(nil), f.Type)
			if !c.isAssignableExpr(f.Type, initExpr) {
				c.addError(fd.Init.GetSpan(), "cannot assign '%s' to field '%s' of type '%s'", initExpr.ExprType(), f.Name, f.Type)
			}
			f.Init = initExpr
		}
		cls.Fields = append(cls.Fields, f)
		cls.FieldMap[f.Name] = f
	}

	// Properties.
	for _, pd := range d.Properties {
		t := c.resolveType(pd.Type)
		prop := &ir.Property{
			Name:   pd.Name,
			Owner:  cls.Name,
			Type:   t,
			HasGet: pd.HasGet,
			GetVis: int(pd.GetVis),
			HasSet: pd.HasSet,
			SetVis: int(pd.SetVis),
		}
		if pd.Computed == nil {
			backing := "__prop_" + pd.Name
			prop.Backing = backing
			bf := &ir.Field{Name: backing, Owner: cls.Name, Type: t, Visibility: int(ast.VisPrivate)}
			if pd.Init != nil {
				initExpr := c.checkExprExpected(pd.Init, newScope(nil), t)
				bf.Init = initExpr
			}
			cls.Fields = append(cls.Fields, bf)
			cls.FieldMap[backing] = bf
			ref := &ir.FieldRef{Owner: cls.Name, Name: backing}
			ref.Span, ref.Type = pd.Span, t
			getter := &ir.Method{
				Name: "get_" + prop.Name, Owner: cls.Name, Visibility: prop.GetVis, ReturnType: t,
				Body: &ir.Block{Stmts: []ir.Stmt{&ir.Return{Span: pd.Span, Value: ref}}},
			}
			cls.Methods[getter.Name] = getter
			cls.MethodList = append(cls.MethodList, getter)
		} else {
			expr := c.checkExprExpected(pd.Computed, newScope(nil), t)
			getter := &ir.Method{
				Name: "get_" + prop.Name, Owner: cls.Name, Visibility: prop.GetVis, ReturnType: t,
				Body: &ir.Block{Stmts: []ir.Stmt{&ir.Return{Span: pd.Span, Value: expr}}},
			}
			cls.Methods[getter.Name] = getter
			cls.MethodList = append(cls.MethodList, getter)
		}
		cls.PropMap[pd.Name] = prop
	}

	// Register method signatures first (for self-recursion / mutual calls).
	for _, md := range d.Methods {
		m := &ir.Method{
			Name:       md.Name,
			Owner:      cls.Name,
			Visibility: int(md.Visibility),
			IsAbstract: md.IsAbstract,
			IsVirtual:  md.IsVirtual,
			IsOverride: md.IsOverride,
			Params:     c.resolveParams(md.Params),
			ReturnType: c.resolveType(md.ReturnType),
		}
		cls.Methods[m.Name] = m
		cls.MethodList = append(cls.MethodList, m)
	}

	// Check method bodies.
	for _, md := range d.Methods {
		if md.Body == nil {
			continue
		}
		m := cls.Methods[md.Name]
		c.curRetType = m.ReturnType
		sc := newScope(nil)
		for _, p := range m.Params {
			sc.define(p.Name, p.Type)
		}
		m.Body = c.checkBlock(md.Body, sc)
	}

	c.typeParamEnv = savedEnv
	c.curModule = savedMod
	c.curClass = savedClass
	c.curRetType = savedRet
	return cls
}

func (c *Checker) instantiateFunc(d *ast.FuncDecl, typeArgs []*ir.Type, span token.Span) *ir.Func {
	if len(typeArgs) != len(d.TypeParams) {
		c.addError(span, "function '%s' expects %d type arguments, got %d", d.Name, len(d.TypeParams), len(typeArgs))
		return &ir.Func{Name: d.Name, ReturnType: ir.Invalid}
	}
	name := mangleName(d.Name, typeArgs)
	if existing, ok := c.prog.Functions[name]; ok {
		return existing
	}

	fn := &ir.Func{
		Name:       name,
		Module:     d.Span.File,
		Visibility: int(d.Visibility),
	}
	c.prog.Functions[name] = fn
	c.prog.FuncOrder = append(c.prog.FuncOrder, fn)

	savedEnv := c.typeParamEnv
	savedMod := c.curModule
	savedClass := c.curClass
	savedRet := c.curRetType

	c.typeParamEnv = makeTypeEnv(d.TypeParams, typeArgs)
	c.curModule = d.Span.File
	c.curClass = nil

	fn.Params = c.resolveParams(d.Params)
	fn.ReturnType = c.resolveType(d.ReturnType)
	c.curRetType = fn.ReturnType

	sc := newScope(nil)
	for _, p := range fn.Params {
		sc.define(p.Name, p.Type)
	}
	fn.Body = c.checkBlock(d.Body, sc)

	c.typeParamEnv = savedEnv
	c.curModule = savedMod
	c.curClass = savedClass
	c.curRetType = savedRet
	return fn
}

func (c *Checker) lookupGenericMethod(cls *ir.Class, name string) (*ir.Class, *ast.MethodDecl) {
	for cur := cls; cur != nil; cur = cur.Base {
		if ms, ok := c.genericMethods[cur.Name]; ok {
			if md, ok := ms[name]; ok {
				return cur, md
			}
		}
	}
	return nil, nil
}

func (c *Checker) instantiateMethod(owner *ir.Class, md *ast.MethodDecl, typeArgs []*ir.Type, span token.Span) *ir.Method {
	if len(typeArgs) != len(md.TypeParams) {
		c.addError(span, "method '%s.%s' expects %d type arguments, got %d", owner.Name, md.Name, len(md.TypeParams), len(typeArgs))
		return &ir.Method{Name: md.Name, Owner: owner.Name, ReturnType: ir.Invalid}
	}
	name := mangleName(md.Name, typeArgs)
	if existing, ok := owner.Methods[name]; ok {
		return existing
	}

	m := &ir.Method{
		Name:       name,
		Owner:      owner.Name,
		Visibility: int(md.Visibility),
		IsStatic:   md.IsStatic,
		IsAbstract: md.IsAbstract,
		IsVirtual:  md.IsVirtual,
		IsOverride: md.IsOverride,
		IsExtern:   md.IsExtern,
		NativeName: md.NativeName,
	}
	owner.Methods[name] = m
	owner.MethodList = append(owner.MethodList, m)

	savedEnv := c.typeParamEnv
	savedMod := c.curModule
	savedClass := c.curClass
	savedRet := c.curRetType

	c.typeParamEnv = makeTypeEnv(md.TypeParams, typeArgs)
	c.curModule = md.Span.File
	c.curClass = owner

	m.Params = c.resolveParams(md.Params)
	m.ReturnType = c.resolveType(md.ReturnType)
	c.curRetType = m.ReturnType

	if md.Body != nil {
		sc := newScope(nil)
		for _, p := range m.Params {
			sc.define(p.Name, p.Type)
		}
		m.Body = c.checkBlock(md.Body, sc)
	}

	c.typeParamEnv = savedEnv
	c.curModule = savedMod
	c.curClass = savedClass
	c.curRetType = savedRet
	return m
}

func (c *Checker) inferMethodTypeArgs(md *ast.MethodDecl, astArgs []ast.Expr, sc *scope) []*ir.Type {
	fake := &ast.FuncDecl{
		Name:       md.Name,
		TypeParams: md.TypeParams,
		Params:     md.Params,
		ReturnType: md.ReturnType,
	}
	return c.inferTypeArgs(fake, astArgs, sc)
}

func (c *Checker) inferTypeArgs(d *ast.FuncDecl, astArgs []ast.Expr, sc *scope) []*ir.Type {
	paramSet := make(map[string]bool, len(d.TypeParams))
	for _, tp := range d.TypeParams {
		paramSet[tp] = true
	}
	inferred := make(map[string]*ir.Type, len(d.TypeParams))

	for i := 0; i < len(astArgs) && i < len(d.Params); i++ {
		if _, isLam := astArgs[i].(*ast.LambdaExpr); isLam {
			continue
		}
		argExpr := c.checkExpr(astArgs[i], sc)
		unifyTypeRef(d.Params[i].Type, argExpr.ExprType(), paramSet, inferred)
	}

	// Second pass for lambda args once parameter types are partially inferred.
	for i := 0; i < len(astArgs) && i < len(d.Params); i++ {
		lam, isLam := astArgs[i].(*ast.LambdaExpr)
		if !isLam {
			continue
		}
		pat := d.Params[i].Type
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
			c.addError(d.Span, "cannot infer type argument '%s' for function '%s'", tp, d.Name)
			out[i] = ir.Invalid
		}
	}
	return out
}

func (c *Checker) resolveTypeIfConcrete(ref *ast.TypeRef, paramSet map[string]bool) *ir.Type {
	if paramSet[ref.Name] {
		return ir.Any
	}
	return c.resolveType(ref)
}

func unifyTypeRef(pat *ast.TypeRef, actual *ir.Type, paramSet map[string]bool, out map[string]*ir.Type) {
	if pat == nil || actual == nil || actual.Kind == ir.TypeInvalid {
		return
	}
	if paramSet[pat.Name] {
		if _, exists := out[pat.Name]; !exists {
			out[pat.Name] = actual
		}
		return
	}
	if pat.Name == "List" && len(pat.TypeArgs) == 1 && actual.Kind == ir.TypeList {
		unifyTypeRef(pat.TypeArgs[0], actual.Elem, paramSet, out)
		return
	}
	if pat.Name == "Map" && len(pat.TypeArgs) == 2 && actual.Kind == ir.TypeMap {
		unifyTypeRef(pat.TypeArgs[0], actual.Key, paramSet, out)
		unifyTypeRef(pat.TypeArgs[1], actual.Val, paramSet, out)
		return
	}
	if pat.Name == "Func" && actual.Kind == ir.TypeFunc && len(pat.TypeArgs) == len(actual.Params)+1 {
		for i, p := range actual.Params {
			unifyTypeRef(pat.TypeArgs[i], p, paramSet, out)
		}
		unifyTypeRef(pat.TypeArgs[len(actual.Params)], actual.Ret, paramSet, out)
	}
}
