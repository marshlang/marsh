package checker

import (
	"fmt"
	"strings"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/token"
)

// Error describes a semantic/type error with its source location.
type Error struct {
	Span    token.Span
	Message string
}

func (e Error) Error() string {
	return fmt.Sprintf("%s: type error: %s", e.Span, e.Message)
}

type scope struct {
	parent *scope
	vars   map[string]*ir.Type
}

func newScope(parent *scope) *scope {
	return &scope{parent: parent, vars: make(map[string]*ir.Type)}
}

func (s *scope) define(name string, t *ir.Type) bool {
	if _, exists := s.vars[name]; exists {
		return false
	}
	s.vars[name] = t
	return true
}

func (s *scope) lookup(name string) (*ir.Type, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if t, ok := cur.vars[name]; ok {
			return t, true
		}
	}
	return nil, false
}

type captureCtx struct {
	scope    *scope
	captures []string
	seen     map[string]bool
}

// Checker validates an AST and lowers it into Typed IR.
type Checker struct {
	prog         *ir.Program
	natives      map[string]*ir.FuncSig
	errors       []Error
	curModule    string
	curClass     *ir.Class
	curRetType   *ir.Type
	loopDepth    int
	captureStack   []*captureCtx
	typeParamEnv   map[string]*ir.Type
	aliases        map[string]map[string]string
	unqualified    map[string][]string
	modEnums       map[string]map[string]*ir.Enum
	modInterfaces  map[string]map[string]*ir.Interface
	modClasses     map[string]map[string]*ir.Class
	modFuncs       map[string]map[string]*ir.Func
	classASTs      map[string]*ast.ClassDecl
	ifaceASTs      map[string]*ast.InterfaceDecl
	funcASTs       map[string]*ast.FuncDecl
	genericClasses map[string]*ast.ClassDecl
	genericIfaces  map[string]*ast.InterfaceDecl
	genericFuncs   map[string]*ast.FuncDecl
}

// New creates a new typechecker instance with built-in stdlib primitives registered.
func New() *Checker {
	c := &Checker{
		prog: &ir.Program{
			Enums:      make(map[string]*ir.Enum),
			Interfaces: make(map[string]*ir.Interface),
			Classes:    make(map[string]*ir.Class),
			Functions:  make(map[string]*ir.Func),
		},
		natives:        make(map[string]*ir.FuncSig),
		modEnums:       make(map[string]map[string]*ir.Enum),
		modInterfaces:  make(map[string]map[string]*ir.Interface),
		modClasses:     make(map[string]map[string]*ir.Class),
		modFuncs:       make(map[string]map[string]*ir.Func),
		classASTs:      make(map[string]*ast.ClassDecl),
		ifaceASTs:      make(map[string]*ast.InterfaceDecl),
		funcASTs:       make(map[string]*ast.FuncDecl),
		genericClasses: make(map[string]*ast.ClassDecl),
		genericIfaces:  make(map[string]*ast.InterfaceDecl),
		genericFuncs:   make(map[string]*ast.FuncDecl),
	}
	c.registerNatives()
	return c
}

func (c *Checker) registerNatives() {
	c.natives["print"] = &ir.FuncSig{
		Name:       "print",
		Params:     []ir.Param{{Name: "value", Type: ir.Any}},
		ReturnType: ir.Void,
		IsNative:   true,
	}
	c.natives["println"] = &ir.FuncSig{
		Name:       "println",
		Params:     []ir.Param{{Name: "value", Type: ir.Any}},
		ReturnType: ir.Void,
		IsNative:   true,
	}
	c.natives["eprint"] = &ir.FuncSig{
		Name:       "eprint",
		Params:     []ir.Param{{Name: "value", Type: ir.Any}},
		ReturnType: ir.Void,
		IsNative:   true,
	}
	c.natives["eprintln"] = &ir.FuncSig{
		Name:       "eprintln",
		Params:     []ir.Param{{Name: "value", Type: ir.Any}},
		ReturnType: ir.Void,
		IsNative:   true,
	}
	c.natives["toString"] = &ir.FuncSig{
		Name:       "toString",
		Params:     []ir.Param{{Name: "value", Type: ir.Any}},
		ReturnType: ir.String,
		IsNative:   true,
	}
	c.natives["len"] = &ir.FuncSig{
		Name:       "len",
		Params:     []ir.Param{{Name: "value", Type: ir.Any}},
		ReturnType: ir.Int,
		IsNative:   true,
	}

	// Built-in std.fs error enum and file I/O primitives.
	ioErrVariants := []string{"NotFound", "PermissionDenied", "Failed"}
	ioErrMap := make(map[string]int, len(ioErrVariants))
	for i, v := range ioErrVariants {
		ioErrMap[v] = i
	}
	ioErrType := &ir.Type{Kind: ir.TypeErrorEnum, Name: "IoError", IsError: true}
	c.prog.Enums["IoError"] = &ir.Enum{
		Name:       "IoError",
		Visibility: int(ast.VisPublic),
		IsError:    true,
		Variants:   ioErrMap,
		Order:      ioErrVariants,
		Type:       ioErrType,
	}

	c.natives["readFile"] = &ir.FuncSig{
		Name:       "readFile",
		Params:     []ir.Param{{Name: "path", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.String, ioErrType),
		IsNative:   true,
	}
	c.natives["writeFile"] = &ir.FuncSig{
		Name:       "writeFile",
		Params:     []ir.Param{{Name: "path", Type: ir.String}, {Name: "content", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.Void, ioErrType),
		IsNative:   true,
	}
	c.natives["appendFile"] = &ir.FuncSig{
		Name:       "appendFile",
		Params:     []ir.Param{{Name: "path", Type: ir.String}, {Name: "content", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.Void, ioErrType),
		IsNative:   true,
	}
	c.natives["fileExists"] = &ir.FuncSig{
		Name:       "fileExists",
		Params:     []ir.Param{{Name: "path", Type: ir.String}},
		ReturnType: ir.Bool,
		IsNative:   true,
	}
	c.natives["removeFile"] = &ir.FuncSig{
		Name:       "removeFile",
		Params:     []ir.Param{{Name: "path", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.Void, ioErrType),
		IsNative:   true,
	}

	// Built-in parsing error enum and conversion primitives.
	parseErrVariants := []string{"InvalidFormat", "Overflow"}
	parseErrMap := make(map[string]int, len(parseErrVariants))
	for i, v := range parseErrVariants {
		parseErrMap[v] = i
	}
	parseErrType := &ir.Type{Kind: ir.TypeErrorEnum, Name: "ParseError", IsError: true}
	c.prog.Enums["ParseError"] = &ir.Enum{
		Name:       "ParseError",
		Visibility: int(ast.VisPublic),
		IsError:    true,
		Variants:   parseErrMap,
		Order:      parseErrVariants,
		Type:       parseErrType,
	}

	c.natives["parseInt"] = &ir.FuncSig{
		Name:       "parseInt",
		Params:     []ir.Param{{Name: "s", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.Int, parseErrType),
		IsNative:   true,
	}
	c.natives["parseFloat"] = &ir.FuncSig{
		Name:       "parseFloat",
		Params:     []ir.Param{{Name: "s", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.Float, parseErrType),
		IsNative:   true,
	}

	// Built-in CLI / environment / process primitives.
	c.natives["args"] = &ir.FuncSig{
		Name:       "args",
		Params:     nil,
		ReturnType: ir.NewList(ir.String),
		IsNative:   true,
	}
	c.natives["getEnv"] = &ir.FuncSig{
		Name:       "getEnv",
		Params:     []ir.Param{{Name: "name", Type: ir.String}},
		ReturnType: ir.NewNullable(ir.String),
		IsNative:   true,
	}
	c.natives["exit"] = &ir.FuncSig{
		Name:       "exit",
		Params:     []ir.Param{{Name: "code", Type: ir.Int}},
		ReturnType: ir.Void,
		IsNative:   true,
	}

	// Interactive input.
	c.natives["readLine"] = &ir.FuncSig{
		Name:       "readLine",
		Params:     nil,
		ReturnType: ir.NewNullable(ir.String),
		IsNative:   true,
	}

	// Directory and path helpers (std.fs).
	c.natives["listDir"] = &ir.FuncSig{
		Name:       "listDir",
		Params:     []ir.Param{{Name: "path", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.NewList(ir.String), ioErrType),
		IsNative:   true,
	}
	c.natives["mkdir"] = &ir.FuncSig{
		Name:       "mkdir",
		Params:     []ir.Param{{Name: "path", Type: ir.String}},
		ReturnType: ir.NewErrorUnion(ir.Void, ioErrType),
		IsNative:   true,
	}
	c.natives["isDir"] = &ir.FuncSig{
		Name:       "isDir",
		Params:     []ir.Param{{Name: "path", Type: ir.String}},
		ReturnType: ir.Bool,
		IsNative:   true,
	}
	c.natives["pathJoin"] = &ir.FuncSig{
		Name:       "pathJoin",
		Params:     []ir.Param{{Name: "a", Type: ir.String}, {Name: "b", Type: ir.String}},
		ReturnType: ir.String,
		IsNative:   true,
	}

	// Time and random primitives.
	c.natives["nowMs"] = &ir.FuncSig{
		Name:       "nowMs",
		Params:     nil,
		ReturnType: ir.Int,
		IsNative:   true,
	}
	c.natives["sleep"] = &ir.FuncSig{
		Name:       "sleep",
		Params:     []ir.Param{{Name: "ms", Type: ir.Int}},
		ReturnType: ir.Void,
		IsNative:   true,
	}
	c.natives["randInt"] = &ir.FuncSig{
		Name:       "randInt",
		Params:     []ir.Param{{Name: "min", Type: ir.Int}, {Name: "max", Type: ir.Int}},
		ReturnType: ir.Int,
		IsNative:   true,
	}
}

func (c *Checker) addError(span token.Span, format string, args ...any) {
	c.errors = append(c.errors, Error{
		Span:    span,
		Message: fmt.Sprintf(format, args...),
	})
}

// CheckFile typechecks a parsed file and returns the resulting Typed IR program.
func (c *Checker) CheckFile(file *ast.File) (*ir.Program, []Error) {
	c.aliases = file.Aliases
	c.unqualified = file.Unqualified
	// Pass 1: register top-level type and function names.
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.EnumDecl:
			c.registerEnum(d)
		case *ast.InterfaceDecl:
			c.registerInterface(d)
		case *ast.ClassDecl:
			c.registerClass(d)
		case *ast.FuncDecl:
			c.registerFunc(d)
		}
	}

	// Pass 2: resolve interface methods, class hierarchies, fields, and method signatures.
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.InterfaceDecl); ok && len(d.TypeParams) == 0 {
			c.resolveInterface(d)
		}
	}
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.ClassDecl); ok && len(d.TypeParams) == 0 {
			c.resolveClassHeader(d)
		}
	}
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.ClassDecl); ok && len(d.TypeParams) == 0 {
			c.validateClassHierarchy(d)
		}
	}
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && len(d.TypeParams) == 0 {
			c.resolveFuncHeader(d)
		}
	}

	// Pass 3: typecheck class field initializers, method bodies, and function bodies.
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.ClassDecl); ok && len(d.TypeParams) == 0 {
			c.checkClassBody(d)
		}
	}
	for _, decl := range file.Decls {
		if d, ok := decl.(*ast.FuncDecl); ok && len(d.TypeParams) == 0 {
			c.checkFuncBody(d)
		}
	}

	return c.prog, c.errors
}

func (c *Checker) registerEnum(d *ast.EnumDecl) {
	mod := d.Span.File
	if c.modEnums[mod] == nil {
		c.modEnums[mod] = make(map[string]*ir.Enum)
	}
	if _, exists := c.modEnums[mod][d.Name]; exists {
		c.addError(d.Span, "duplicate enum '%s'", d.Name)
		return
	}
	irName := c.allocateSymbolName(mod, d.Name, func(n string) bool {
		_, ok := c.prog.Enums[n]
		return ok
	})
	kind := ir.TypeEnum
	if d.IsError {
		kind = ir.TypeErrorEnum
	}
	variants := make(map[string]int, len(d.Variants))
	for i, v := range d.Variants {
		if _, dup := variants[v]; dup {
			c.addError(d.Span, "duplicate variant '%s' in enum '%s'", v, d.Name)
			continue
		}
		variants[v] = i
	}
	en := &ir.Enum{
		Name:       irName,
		Module:     mod,
		Visibility: int(d.Visibility),
		IsError:    d.IsError,
		Variants:   variants,
		Order:      d.Variants,
		Type:       &ir.Type{Kind: kind, Name: irName, IsError: d.IsError},
	}
	c.prog.Enums[irName] = en
	c.modEnums[mod][d.Name] = en
}

func (c *Checker) registerInterface(d *ast.InterfaceDecl) {
	if len(d.TypeParams) > 0 {
		if _, exists := c.genericIfaces[d.Name]; exists {
			c.addError(d.Span, "duplicate interface '%s'", d.Name)
			return
		}
		c.genericIfaces[d.Name] = d
		return
	}
	mod := d.Span.File
	if c.modInterfaces[mod] == nil {
		c.modInterfaces[mod] = make(map[string]*ir.Interface)
	}
	if _, exists := c.modInterfaces[mod][d.Name]; exists {
		c.addError(d.Span, "duplicate interface '%s'", d.Name)
		return
	}
	irName := c.allocateSymbolName(mod, d.Name, func(n string) bool {
		_, ok := c.prog.Interfaces[n]
		return ok
	})
	iface := &ir.Interface{
		Name:       irName,
		Module:     mod,
		Visibility: int(d.Visibility),
		Methods:    make(map[string]*ir.FuncSig),
		Type:       &ir.Type{Kind: ir.TypeInterface, Name: irName},
	}
	c.prog.Interfaces[irName] = iface
	c.modInterfaces[mod][d.Name] = iface
	c.ifaceASTs[irName] = d
}

func (c *Checker) registerClass(d *ast.ClassDecl) {
	if len(d.TypeParams) > 0 {
		if _, exists := c.genericClasses[d.Name]; exists {
			c.addError(d.Span, "duplicate class '%s'", d.Name)
			return
		}
		c.genericClasses[d.Name] = d
		return
	}
	mod := d.Span.File
	if c.modClasses[mod] == nil {
		c.modClasses[mod] = make(map[string]*ir.Class)
	}
	if _, exists := c.modClasses[mod][d.Name]; exists {
		c.addError(d.Span, "duplicate class '%s'", d.Name)
		return
	}
	irName := c.allocateSymbolName(mod, d.Name, func(n string) bool {
		_, ok := c.prog.Classes[n]
		return ok
	})
	cls := &ir.Class{
		Name:       irName,
		Module:     mod,
		Visibility: int(d.Visibility),
		IsAbstract: d.IsAbstract,
		IsRecord:   d.IsRecord,
		FieldMap:   make(map[string]*ir.Field),
		PropMap:    make(map[string]*ir.Property),
		Methods:    make(map[string]*ir.Method),
		Type:       &ir.Type{Kind: ir.TypeClass, Name: irName},
	}
	c.prog.Classes[irName] = cls
	c.prog.ClassOrder = append(c.prog.ClassOrder, cls)
	c.modClasses[mod][d.Name] = cls
	c.classASTs[irName] = d
}

func (c *Checker) registerFunc(d *ast.FuncDecl) {
	if len(d.TypeParams) > 0 {
		if _, exists := c.genericFuncs[d.Name]; exists {
			c.addError(d.Span, "duplicate function '%s'", d.Name)
			return
		}
		c.genericFuncs[d.Name] = d
		return
	}
	mod := d.Span.File
	if c.modFuncs[mod] == nil {
		c.modFuncs[mod] = make(map[string]*ir.Func)
	}
	if _, exists := c.modFuncs[mod][d.Name]; exists {
		c.addError(d.Span, "duplicate function '%s'", d.Name)
		return
	}
	irName := c.allocateSymbolName(mod, d.Name, func(n string) bool {
		_, ok := c.prog.Functions[n]
		return ok
	})
	fn := &ir.Func{
		Name:        irName,
		Module:      mod,
		Visibility:  int(d.Visibility),
		IsExtension: len(d.Params) > 0 && d.Params[0].IsThis,
	}
	c.prog.Functions[irName] = fn
	c.prog.FuncOrder = append(c.prog.FuncOrder, fn)
	c.modFuncs[mod][d.Name] = fn
	c.funcASTs[irName] = d
}

func (c *Checker) resolveType(ref *ast.TypeRef) *ir.Type {
	if ref == nil {
		return ir.Invalid
	}

	var base *ir.Type
	if len(ref.TupleArgs) > 0 {
		elems := make([]*ir.Type, len(ref.TupleArgs))
		for i, a := range ref.TupleArgs {
			elems[i] = c.resolveType(a)
		}
		base = ir.NewTuple(elems)
	} else if c.typeParamEnv != nil {
		if sub, ok := c.typeParamEnv[ref.Name]; ok {
			base = sub
		}
	}
	if base == nil {
		switch ref.Name {
		case "int":
			base = ir.Int
		case "float":
			base = ir.Float
		case "bool":
			base = ir.Bool
		case "char":
			base = ir.Char
		case "string":
			base = ir.String
		case "void":
			base = ir.Void
		case "any":
			base = ir.Any
		case "List":
			if len(ref.TypeArgs) != 1 {
				c.addError(ref.Span, "List requires exactly 1 type argument")
				return ir.Invalid
			}
			base = ir.NewList(c.resolveType(ref.TypeArgs[0]))
		case "Map":
			if len(ref.TypeArgs) != 2 {
				c.addError(ref.Span, "Map requires exactly 2 type arguments")
				return ir.Invalid
			}
			base = ir.NewMap(c.resolveType(ref.TypeArgs[0]), c.resolveType(ref.TypeArgs[1]))
		case "Task":
			if len(ref.TypeArgs) != 1 {
				c.addError(ref.Span, "Task requires exactly 1 type argument")
				return ir.Invalid
			}
			base = ir.NewTask(c.resolveType(ref.TypeArgs[0]))
		case "Chan":
			if len(ref.TypeArgs) != 1 {
				c.addError(ref.Span, "Chan requires exactly 1 type argument")
				return ir.Invalid
			}
			base = ir.NewChan(c.resolveType(ref.TypeArgs[0]))
		case "Func":
			if len(ref.TypeArgs) < 1 {
				c.addError(ref.Span, "Func requires at least 1 type argument (return type)")
				return ir.Invalid
			}
			paramTypes := make([]*ir.Type, len(ref.TypeArgs)-1)
			for i := 0; i < len(ref.TypeArgs)-1; i++ {
				paramTypes[i] = c.resolveType(ref.TypeArgs[i])
			}
			retType := c.resolveType(ref.TypeArgs[len(ref.TypeArgs)-1])
			base = ir.NewFunc(paramTypes, retType)
		default:
			if cls, ok := c.lookupClassScoped(ref.Module, ref.Name); ok {
				if ref.Module != "" && !c.canAccessModule(cls.Module, cls.Visibility) {
					c.addError(ref.Span, "class '%s' is private to module '%s'", ref.Name, cls.Module)
				}
				base = cls.Type
			} else if tmpl, ok := c.genericClasses[ref.Name]; ok && ref.Module == "" {
				tArgs := make([]*ir.Type, len(ref.TypeArgs))
				for i, a := range ref.TypeArgs {
					tArgs[i] = c.resolveType(a)
				}
				base = c.instantiateClass(tmpl, tArgs, ref.Span).Type
			} else if iface, ok := c.lookupInterfaceScoped(ref.Module, ref.Name); ok {
				if ref.Module != "" && !c.canAccessModule(iface.Module, iface.Visibility) {
					c.addError(ref.Span, "interface '%s' is private to module '%s'", ref.Name, iface.Module)
				}
				base = iface.Type
			} else if tmpl, ok := c.genericIfaces[ref.Name]; ok && ref.Module == "" {
				tArgs := make([]*ir.Type, len(ref.TypeArgs))
				for i, a := range ref.TypeArgs {
					tArgs[i] = c.resolveType(a)
				}
				base = c.instantiateInterface(tmpl, tArgs, ref.Span).Type
			} else if en, ok := c.lookupEnumScoped(ref.Module, ref.Name); ok {
				if ref.Module != "" && !c.canAccessModule(en.Module, en.Visibility) {
					c.addError(ref.Span, "enum '%s' is private to module '%s'", ref.Name, en.Module)
				}
				base = en.Type
			} else {
				if ref.Module != "" {
					c.addError(ref.Span, "unknown type '%s.%s'", ref.Module, ref.Name)
				} else {
					c.addError(ref.Span, "unknown type '%s'", ref.Name)
				}
				return ir.Invalid
			}
		}
	}

	if ref.Nullable {
		base = ir.NewNullable(base)
	}
	if ref.ErrType != nil {
		errT := c.resolveType(ref.ErrType)
		if errT.Kind != ir.TypeErrorEnum && errT.Kind != ir.TypeInvalid {
			c.addError(ref.ErrType.Span, "error type '%s' must be declared with @error enum", errT)
		}
		base = ir.NewErrorUnion(base, errT)
	}
	return base
}

func (c *Checker) resolveInterface(d *ast.InterfaceDecl) {
	c.curModule = d.Span.File
	iface := c.modInterfaces[d.Span.File][d.Name]
	for _, m := range d.Methods {
		params := make([]ir.Param, len(m.Params))
		for i, p := range m.Params {
			params[i] = ir.Param{Name: p.Name, Type: c.resolveType(p.Type)}
		}
		iface.Methods[m.Name] = &ir.FuncSig{
			Name:       m.Name,
			Params:     params,
			ReturnType: c.resolveType(m.ReturnType),
		}
	}
}

func (c *Checker) resolveClassHeader(d *ast.ClassDecl) {
	c.curModule = d.Span.File
	cls := c.modClasses[d.Span.File][d.Name]

	// Resolve base class and interfaces (including generic bases like Iterable<T>).
	for _, b := range d.Bases {
		if len(b.TypeArgs) > 0 {
			bt := c.resolveType(b)
			if bt.Kind == ir.TypeClass {
				if cls.Base != nil {
					c.addError(b.Span, "class '%s' cannot inherit from multiple classes", cls.Name)
					continue
				}
				cls.Base = c.prog.Classes[bt.Name]
			} else if bt.Kind == ir.TypeInterface {
				cls.Interfaces = append(cls.Interfaces, c.prog.Interfaces[bt.Name])
			}
			continue
		}
		if baseCls, ok := c.lookupClassScoped(b.Module, b.Name); ok {
			if cls.Base != nil {
				c.addError(b.Span, "class '%s' cannot inherit from multiple classes", cls.Name)
				continue
			}
			cls.Base = baseCls
		} else if iface, ok := c.lookupInterfaceScoped(b.Module, b.Name); ok {
			cls.Interfaces = append(cls.Interfaces, iface)
		} else {
			c.addError(b.Span, "unknown base type or interface '%s'", b.Name)
		}
	}

	// Primary constructor parameters become fields.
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
		if _, dup := cls.FieldMap[f.Name]; dup {
			c.addError(p.Span, "duplicate field '%s' in class '%s'", f.Name, cls.Name)
			continue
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
			IsStatic:   fd.IsStatic,
		}
		if _, dup := cls.FieldMap[f.Name]; dup {
			c.addError(fd.Span, "duplicate field '%s' in class '%s'", f.Name, cls.Name)
			continue
		}
		cls.Fields = append(cls.Fields, f)
		cls.FieldMap[f.Name] = f
	}

	// Properties (auto-properties and expression-bodied computed properties).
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
			bf := &ir.Field{
				Name:       backing,
				Owner:      cls.Name,
				Type:       t,
				Visibility: int(ast.VisPrivate),
			}
			cls.Fields = append(cls.Fields, bf)
			cls.FieldMap[backing] = bf
		}
		cls.PropMap[pd.Name] = prop
	}

	// Method signatures.
	for _, md := range d.Methods {
		if _, dup := cls.Methods[md.Name]; dup {
			c.addError(md.Span, "duplicate method '%s' in class '%s'", md.Name, cls.Name)
			continue
		}
		params := c.resolveParams(md.Params)
		m := &ir.Method{
			Name:       md.Name,
			Owner:      cls.Name,
			Visibility: int(md.Visibility),
			IsStatic:   md.IsStatic,
			IsAbstract: md.IsAbstract,
			IsVirtual:  md.IsVirtual,
			IsOverride: md.IsOverride,
			Params:     params,
			ReturnType: c.resolveType(md.ReturnType),
		}
		cls.Methods[m.Name] = m
		cls.MethodList = append(cls.MethodList, m)
	}
}

func (c *Checker) validateClassHierarchy(d *ast.ClassDecl) {
	cls := c.modClasses[d.Span.File][d.Name]

	// Check override validity.
	for _, m := range cls.MethodList {
		if m.IsOverride {
			baseMethod := c.lookupMethodInHierarchy(cls.Base, m.Name)
			if baseMethod == nil {
				c.addError(d.Span, "method '%s.%s' marked override, but no base method found", cls.Name, m.Name)
				continue
			}
			if !baseMethod.IsVirtual && !baseMethod.IsAbstract {
				c.addError(d.Span, "cannot override non-virtual method '%s.%s'", baseMethod.Owner, m.Name)
			}
		}
	}

	// Check abstract method rules.
	for _, m := range cls.MethodList {
		if m.IsAbstract && !cls.IsAbstract {
			c.addError(d.Span, "non-abstract class '%s' cannot contain abstract method '%s'", cls.Name, m.Name)
		}
	}
	if !cls.IsAbstract {
		for cur := cls.Base; cur != nil; cur = cur.Base {
			for _, m := range cur.MethodList {
				if !m.IsAbstract {
					continue
				}
				impl := c.lookupMethodInHierarchy(cls, m.Name)
				if impl == nil || impl.IsAbstract {
					c.addError(d.Span, "class '%s' must implement abstract method '%s.%s'", cls.Name, cur.Name, m.Name)
				}
			}
		}
	}

	// Check interface conformance.
	for _, iface := range cls.Interfaces {
		for mName, sig := range iface.Methods {
			impl := c.lookupMethodInHierarchy(cls, mName)
			if impl == nil {
				c.addError(d.Span, "class '%s' does not implement interface method '%s.%s'", cls.Name, iface.Name, mName)
				continue
			}
			if len(impl.Params) != len(sig.Params) {
				c.addError(d.Span, "method '%s.%s' has %d params, interface '%s' expects %d", cls.Name, mName, len(impl.Params), iface.Name, len(sig.Params))
				continue
			}
			for i := range sig.Params {
				if !impl.Params[i].Type.Equal(sig.Params[i].Type) {
					c.addError(d.Span, "method '%s.%s' param %d has type '%s', interface '%s' expects '%s'", cls.Name, mName, i+1, impl.Params[i].Type, iface.Name, sig.Params[i].Type)
				}
			}
			if !impl.ReturnType.Equal(sig.ReturnType) {
				c.addError(d.Span, "method '%s.%s' returns '%s', interface '%s' expects '%s'", cls.Name, mName, impl.ReturnType, iface.Name, sig.ReturnType)
			}
		}
	}
}

func (c *Checker) resolveFuncHeader(d *ast.FuncDecl) {
	c.curModule = d.Span.File
	fn := c.modFuncs[d.Span.File][d.Name]
	fn.Params = c.resolveParams(d.Params)
	fn.ReturnType = c.resolveType(d.ReturnType)
}

func (c *Checker) resolveParams(astParams []ast.Param) []ir.Param {
	params := make([]ir.Param, len(astParams))
	sawDefault := false
	for i, p := range astParams {
		pt := c.resolveType(p.Type)
		var defExpr ir.Expr
		if p.Default != nil {
			sawDefault = true
			defExpr = c.checkExprExpected(p.Default, newScope(nil), pt)
			if !c.isAssignableExpr(pt, defExpr) {
				c.addError(p.Default.GetSpan(), "default value for parameter '%s' has type '%s', expected '%s'", p.Name, defExpr.ExprType(), pt)
			}
		} else if sawDefault {
			c.addError(p.Span, "parameter '%s' without default value cannot follow a parameter with a default value", p.Name)
		}
		params[i] = ir.Param{Name: p.Name, Type: pt, Default: defExpr}
	}
	return params
}

func (c *Checker) checkClassBody(d *ast.ClassDecl) {
	cls := c.modClasses[d.Span.File][d.Name]
	c.curModule = d.Span.File
	c.curClass = cls

	// Check base constructor arguments: `class Dog(string n) : Animal(n)`.
	if len(d.BaseArgs) > 0 {
		if cls.Base == nil {
			c.addError(d.Span, "class '%s' specifies base constructor arguments without a base class", cls.Name)
		} else {
			baseSc := newScope(nil)
			for i := 0; i < cls.PrimaryCnt; i++ {
				baseSc.define(cls.Fields[i].Name, cls.Fields[i].Type)
			}
			if len(d.BaseArgs) != cls.Base.PrimaryCnt {
				c.addError(d.Span, "base class '%s' constructor expects %d args, got %d", cls.Base.Name, cls.Base.PrimaryCnt, len(d.BaseArgs))
			} else {
				cls.BaseArgs = make([]ir.Expr, len(d.BaseArgs))
				for i, a := range d.BaseArgs {
					irArg := c.checkExpr(a, baseSc)
					if !c.isAssignableExpr(cls.Base.Fields[i].Type, irArg) {
						c.addError(a.GetSpan(), "base constructor arg %d for '%s': expected '%s', got '%s'", i+1, cls.Base.Name, cls.Base.Fields[i].Type, irArg.ExprType())
					}
					cls.BaseArgs[i] = irArg
				}
			}
		}
	}

	// Check explicit field initializers.
	for _, fd := range d.Fields {
		if fd.Init == nil {
			continue
		}
		f := cls.FieldMap[fd.Name]
		initExpr := c.checkExpr(fd.Init, newScope(nil))
		if !c.isAssignableExpr(f.Type, initExpr) {
			c.addError(fd.Init.GetSpan(), "cannot assign '%s' to field '%s' of type '%s'", initExpr.ExprType(), f.Name, f.Type)
		}
		f.Init = initExpr
	}

	// Check property initializers and synthesize getter methods.
	for _, pd := range d.Properties {
		prop := cls.PropMap[pd.Name]
		if pd.Computed != nil {
			expr := c.checkExpr(pd.Computed, newScope(nil))
			if !c.isAssignableExpr(prop.Type, expr) {
				c.addError(pd.Computed.GetSpan(), "computed property '%s' returns '%s', expected '%s'", prop.Name, expr.ExprType(), prop.Type)
			}
			getter := &ir.Method{
				Name:       "get_" + prop.Name,
				Owner:      cls.Name,
				Visibility: prop.GetVis,
				ReturnType: prop.Type,
				Body: &ir.Block{
					Stmts: []ir.Stmt{&ir.Return{Span: pd.Span, Value: expr}},
				},
			}
			cls.Methods[getter.Name] = getter
			cls.MethodList = append(cls.MethodList, getter)
			continue
		}
		if pd.Init != nil {
			bf := cls.FieldMap[prop.Backing]
			initExpr := c.checkExpr(pd.Init, newScope(nil))
			if !c.isAssignableExpr(bf.Type, initExpr) {
				c.addError(pd.Init.GetSpan(), "cannot assign '%s' to property '%s' of type '%s'", initExpr.ExprType(), prop.Name, prop.Type)
			}
			bf.Init = initExpr
		}
		ref := &ir.FieldRef{Owner: cls.Name, Name: prop.Backing}
		ref.Span, ref.Type = pd.Span, prop.Type
		getter := &ir.Method{
			Name:       "get_" + prop.Name,
			Owner:      cls.Name,
			Visibility: prop.GetVis,
			ReturnType: prop.Type,
			Body: &ir.Block{
				Stmts: []ir.Stmt{&ir.Return{Span: pd.Span, Value: ref}},
			},
		}
		cls.Methods[getter.Name] = getter
		cls.MethodList = append(cls.MethodList, getter)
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

	c.curClass = nil
	c.curRetType = nil
}

func (c *Checker) checkFuncBody(d *ast.FuncDecl) {
	fn := c.modFuncs[d.Span.File][d.Name]
	c.curModule = d.Span.File
	c.curClass = nil
	c.curRetType = fn.ReturnType
	sc := newScope(nil)
	for _, p := range fn.Params {
		sc.define(p.Name, p.Type)
	}
	fn.Body = c.checkBlock(d.Body, sc)
	c.curRetType = nil
}

func (c *Checker) checkBlock(b *ast.BlockStmt, parent *scope) *ir.Block {
	sc := newScope(parent)
	out := &ir.Block{}
	for _, st := range b.Stmts {
		if irSt := c.checkStmt(st, sc); irSt != nil {
			out.Stmts = append(out.Stmts, irSt)
		}
	}
	return out
}

func (c *Checker) checkStmt(s ast.Stmt, sc *scope) ir.Stmt {
	switch st := s.(type) {
	case *ast.BlockStmt:
		return c.checkBlock(st, sc)
	case *ast.VarDeclStmt:
		if len(st.Names) > 0 {
			initExpr := c.checkExpr(st.Init, sc)
			it := initExpr.ExprType()
			if it.Kind != ir.TypeTuple {
				if it.Kind != ir.TypeInvalid {
					c.addError(st.Init.GetSpan(), "cannot destructure non-tuple type '%s'", it)
				}
				for _, name := range st.Names {
					sc.define(name, ir.Invalid)
				}
				return &ir.VarDecl{Span: st.Span, Names: st.Names, Type: it, Init: initExpr}
			}
			if len(st.Names) != len(it.Tuple) {
				c.addError(st.Span, "tuple has %d elements, cannot destructure into %d variables", len(it.Tuple), len(st.Names))
			}
			for i, name := range st.Names {
				elemT := ir.Invalid
				if i < len(it.Tuple) {
					elemT = it.Tuple[i]
				}
				if name != "_" && !sc.define(name, elemT) {
					c.addError(st.Span, "variable '%s' is already declared in this scope", name)
				}
			}
			return &ir.VarDecl{Span: st.Span, Names: st.Names, Type: it, Init: initExpr}
		}
		var initExpr ir.Expr
		var t *ir.Type
		if st.Type != nil {
			t = c.resolveType(st.Type)
			if st.Init != nil {
				initExpr = c.checkExprExpected(st.Init, sc, t)
				if !c.isAssignableExpr(t, initExpr) {
					c.addError(st.Init.GetSpan(), "cannot assign '%s' to variable '%s' of type '%s'", initExpr.ExprType(), st.Name, t)
				}
			}
		} else {
			if st.Init != nil {
				initExpr = c.checkExpr(st.Init, sc)
			}
			if initExpr == nil {
				c.addError(st.Span, "cannot infer type for '%s' without initializer", st.Name)
				t = ir.Invalid
			} else {
				t = initExpr.ExprType()
				if t.Kind == ir.TypeNull {
					c.addError(st.Span, "cannot infer type of '%s' from null", st.Name)
					t = ir.Invalid
				}
			}
		}
		if !sc.define(st.Name, t) {
			c.addError(st.Span, "variable '%s' is already declared in this scope", st.Name)
		}
		return &ir.VarDecl{Span: st.Span, Name: st.Name, Type: t, Init: initExpr}
	case *ast.AssignStmt:
		target := c.checkAssignTarget(st.Target, sc)
		val := c.checkExpr(st.Value, sc)
		if !c.isAssignableExpr(target.ExprType(), val) && st.Op == token.ASSIGN {
			c.addError(st.Span, "cannot assign '%s' to '%s'", val.ExprType(), target.ExprType())
		}
		return &ir.Assign{Span: st.Span, Target: target, Op: st.Op, Value: val}
	case *ast.ExprStmt:
		if orEx, ok := st.Expr.(*ast.OrExpr); ok && orEx.Handler != nil {
			return &ir.ExprStmt{Span: st.Span, Expr: c.checkOrExpr(orEx, sc, true)}
		}
		if matchEx, ok := st.Expr.(*ast.MatchExpr); ok {
			return &ir.ExprStmt{Span: st.Span, Expr: c.checkMatchExpr(matchEx, sc, true)}
		}
		return &ir.ExprStmt{Span: st.Span, Expr: c.checkExpr(st.Expr, sc)}
	case *ast.IfStmt:
		cond := c.checkExpr(st.Cond, sc)
		if cond.ExprType().Kind != ir.TypeBool && cond.ExprType().Kind != ir.TypeInvalid {
			c.addError(st.Cond.GetSpan(), "if condition must be bool, got '%s'", cond.ExprType())
		}
		thenScope, elseScope := c.narrowNullScopes(st.Cond, sc)
		if isEx, ok := cond.(*ir.IsCheck); ok && isEx.BindName != "" {
			if targetT := c.resolveType(st.Cond.(*ast.IsExpr).Type); targetT.Kind != ir.TypeInvalid {
				patScope := newScope(thenScope)
				patScope.define(isEx.BindName, targetT)
				thenScope = patScope
			}
		}
		thenBlk := c.checkBlock(st.Then, thenScope)
		var elseSt ir.Stmt
		if st.Else != nil {
			elseSt = c.checkStmt(st.Else, elseScope)
		}
		return &ir.If{Span: st.Span, Cond: cond, Then: thenBlk, Else: elseSt}
	case *ast.WhileStmt:
		cond := c.checkExpr(st.Cond, sc)
		if cond.ExprType().Kind != ir.TypeBool && cond.ExprType().Kind != ir.TypeInvalid {
			c.addError(st.Cond.GetSpan(), "while condition must be bool, got '%s'", cond.ExprType())
		}
		c.loopDepth++
		body := c.checkBlock(st.Body, sc)
		c.loopDepth--
		return &ir.While{Span: st.Span, Cond: cond, Body: body}
	case *ast.ForStmt:
		forSc := newScope(sc)
		var init ir.Stmt
		if st.Init != nil {
			init = c.checkStmt(st.Init, forSc)
		}
		var cond ir.Expr
		if st.Cond != nil {
			cond = c.checkExpr(st.Cond, forSc)
			if cond.ExprType().Kind != ir.TypeBool && cond.ExprType().Kind != ir.TypeInvalid {
				c.addError(st.Cond.GetSpan(), "for condition must be bool, got '%s'", cond.ExprType())
			}
		}
		var post ir.Stmt
		if st.Post != nil {
			post = c.checkStmt(st.Post, forSc)
		}
		c.loopDepth++
		body := c.checkBlock(st.Body, forSc)
		c.loopDepth--
		return &ir.For{Span: st.Span, Init: init, Cond: cond, Post: post, Body: body}
	case *ast.ForEachStmt:
		if rng, ok := st.Iterable.(*ast.RangeExpr); ok {
			startExpr := c.checkExpr(rng.Start, sc)
			endExpr := c.checkExpr(rng.End, sc)
			if startExpr.ExprType().Kind != ir.TypeInt && startExpr.ExprType().Kind != ir.TypeInvalid {
				c.addError(rng.Start.GetSpan(), "range start must be int, got '%s'", startExpr.ExprType())
			}
			if endExpr.ExprType().Kind != ir.TypeInt && endExpr.ExprType().Kind != ir.TypeInvalid {
				c.addError(rng.End.GetSpan(), "range end must be int, got '%s'", endExpr.ExprType())
			}
			feScope := newScope(sc)
			feScope.define(st.Name, ir.Int)
			c.loopDepth++
			body := c.checkBlock(st.Body, feScope)
			c.loopDepth--
			return &ir.ForEach{Span: st.Span, Name: st.Name, ElemType: ir.Int, RangeStart: startExpr, RangeEnd: endExpr, Body: body}
		}
		iter := c.checkExpr(st.Iterable, sc)
		var elemT *ir.Type
		switch iter.ExprType().Kind {
		case ir.TypeList:
			elemT = iter.ExprType().Elem
		case ir.TypeString:
			elemT = ir.Char
		case ir.TypeMap:
			elemT = iter.ExprType().Key
		case ir.TypeChan:
			elemT = iter.ExprType().Elem
		case ir.TypeClass, ir.TypeInterface:
			if elem, ok := c.resolveIterableElemType(iter.ExprType()); ok {
				feScope := newScope(sc)
				feScope.define(st.Name, elem)
				c.loopDepth++
				body := c.checkBlock(st.Body, feScope)
				c.loopDepth--
				return &ir.ForEach{Span: st.Span, Name: st.Name, ElemType: elem, Iterable: iter, UseIterator: true, Body: body}
			}
			c.addError(st.Iterable.GetSpan(), "type '%s' is not iterable (expected Iter() returning an iterator with Next() -> T?)", iter.ExprType())
			elemT = ir.Invalid
		case ir.TypeInvalid:
			elemT = ir.Invalid
		default:
			c.addError(st.Iterable.GetSpan(), "cannot iterate over type '%s' in foreach", iter.ExprType())
			elemT = ir.Invalid
		}
		feScope := newScope(sc)
		feScope.define(st.Name, elemT)
		c.loopDepth++
		body := c.checkBlock(st.Body, feScope)
		c.loopDepth--
		return &ir.ForEach{Span: st.Span, Name: st.Name, ElemType: elemT, Iterable: iter, Body: body}
	case *ast.ReturnStmt:
		expected := c.curRetType
		if expected != nil && expected.Kind == ir.TypeErrorUnion {
			expected = expected.Val
		}
		if st.Value == nil {
			if expected != nil && expected.Kind != ir.TypeVoid && expected.Kind != ir.TypeInvalid {
				c.addError(st.Span, "expected return value of type '%s'", expected)
			}
			return &ir.Return{Span: st.Span}
		}
		val := c.checkExprExpected(st.Value, sc, expected)
		if expected != nil && !c.isAssignableExpr(expected, val) {
			if c.curRetType == nil || c.curRetType.Kind != ir.TypeErrorUnion || !c.isAssignable(c.curRetType, val.ExprType()) {
				c.addError(st.Span, "cannot return '%s', expected '%s'", val.ExprType(), expected)
			}
		}
		return &ir.Return{Span: st.Span, Value: val}
	case *ast.FailStmt:
		if c.curRetType == nil || c.curRetType.Kind != ir.TypeErrorUnion {
			c.addError(st.Span, "'fail' can only be used in functions returning an error union T!E")
			return &ir.Fail{Span: st.Span, Value: c.checkExpr(st.Value, sc)}
		}
		val := c.checkExpr(st.Value, sc)
		if !c.isAssignable(c.curRetType.Err, val.ExprType()) {
			c.addError(st.Span, "cannot fail with '%s', expected error type '%s'", val.ExprType(), c.curRetType.Err)
		}
		return &ir.Fail{Span: st.Span, Value: val}
	case *ast.DeferStmt:
		return &ir.Defer{Span: st.Span, Stmt: c.checkStmt(st.Stmt, sc)}
	case *ast.BreakStmt:
		if c.loopDepth == 0 {
			c.addError(st.Span, "'break' outside of loop")
		}
		return &ir.Break{Span: st.Span}
	case *ast.ContinueStmt:
		if c.loopDepth == 0 {
			c.addError(st.Span, "'continue' outside of loop")
		}
		return &ir.Continue{Span: st.Span}
	default:
		return nil
	}
}

func (c *Checker) checkExpr(e ast.Expr, sc *scope) ir.Expr {
	switch ex := e.(type) {
	case *ast.IntLit:
		r := &ir.IntLit{Value: ex.Value}
		r.Span, r.Type = ex.Span, ir.Int
		return r
	case *ast.FloatLit:
		r := &ir.FloatLit{Value: ex.Value}
		r.Span, r.Type = ex.Span, ir.Float
		return r
	case *ast.StringLit:
		r := &ir.StringLit{Value: ex.Value}
		r.Span, r.Type = ex.Span, ir.String
		return r
	case *ast.CharLit:
		r := &ir.CharLit{Value: ex.Value}
		r.Span, r.Type = ex.Span, ir.Char
		return r
	case *ast.BoolLit:
		r := &ir.BoolLit{Value: ex.Value}
		r.Span, r.Type = ex.Span, ir.Bool
		return r
	case *ast.NullLit:
		r := &ir.NullLit{}
		r.Span, r.Type = ex.Span, ir.Null
		return r
	case *ast.ThisExpr:
		if c.curClass == nil {
			c.addError(ex.Span, "'this' cannot be used outside of a class method")
			r := &ir.ThisExpr{}
			r.Span, r.Type = ex.Span, ir.Invalid
			return r
		}
		r := &ir.ThisExpr{}
		r.Span, r.Type = ex.Span, c.curClass.Type
		return r
	case *ast.IdentExpr:
		if t, ok := sc.lookup(ex.Name); ok {
			c.recordCaptureIfOuter(ex.Name, sc)
			r := &ir.VarRef{Name: ex.Name}
			r.Span, r.Type = ex.Span, t
			return r
		}
		if c.curClass != nil {
			if f := c.lookupFieldInHierarchy(c.curClass, ex.Name); f != nil {
				if f.IsStatic {
					r := &ir.StaticFieldRef{Owner: f.Owner, Name: f.Name}
					r.Span, r.Type = ex.Span, f.Type
					return r
				}
				r := &ir.FieldRef{Owner: f.Owner, Name: f.Name}
				r.Span, r.Type = ex.Span, f.Type
				return r
			}
			if p := c.lookupPropInHierarchy(c.curClass, ex.Name); p != nil {
				thisExpr := &ir.ThisExpr{}
				thisExpr.Span, thisExpr.Type = ex.Span, c.curClass.Type
				r := &ir.Call{Receiver: thisExpr, Method: "get_" + p.Name}
				r.Span, r.Type = ex.Span, p.Type
				return r
			}
		}
		c.addError(ex.Span, "undefined identifier '%s'", ex.Name)
		r := &ir.VarRef{Name: ex.Name}
		r.Span, r.Type = ex.Span, ir.Invalid
		return r
	case *ast.InterpStringExpr:
		out := &ir.InterpString{}
		out.Span, out.Type = ex.Span, ir.String
		for _, p := range ex.Parts {
			if p.IsExpr {
				out.Parts = append(out.Parts, ir.InterpPart{
					IsExpr: true,
					Expr:   c.checkExpr(p.Expr, sc),
				})
			} else {
				out.Parts = append(out.Parts, ir.InterpPart{Text: p.Text})
			}
		}
		return out
	case *ast.TupleLit:
		out := &ir.TupleLit{}
		out.Span = ex.Span
		elemTypes := make([]*ir.Type, len(ex.Elements))
		for i, el := range ex.Elements {
			checked := c.checkExpr(el, sc)
			out.Elements = append(out.Elements, checked)
			elemTypes[i] = checked.ExprType()
		}
		out.Type = ir.NewTuple(elemTypes)
		return out
	case *ast.ListLit:
		out := &ir.ListLit{}
		out.Span = ex.Span
		var elemT *ir.Type = ir.Any
		for i, el := range ex.Elements {
			checked := c.checkExpr(el, sc)
			out.Elements = append(out.Elements, checked)
			if i == 0 {
				elemT = checked.ExprType()
			}
		}
		out.Type = ir.NewList(elemT)
		return out
	case *ast.MapLit:
		out := &ir.MapLit{}
		out.Span = ex.Span
		var keyT, valT *ir.Type = ir.Any, ir.Any
		for i, ent := range ex.Entries {
			k := c.checkExpr(ent.Key, sc)
			v := c.checkExpr(ent.Value, sc)
			out.Entries = append(out.Entries, ir.MapEntry{Key: k, Value: v})
			if i == 0 {
				keyT, valT = k.ExprType(), v.ExprType()
			}
		}
		out.Type = ir.NewMap(keyT, valT)
		return out
	case *ast.UnaryExpr:
		inner := c.checkExpr(ex.Expr, sc)
		out := &ir.Unary{Op: ex.Op, Expr: inner}
		out.Span = ex.Span
		switch ex.Op {
		case token.MINUS:
			if inner.ExprType().Kind != ir.TypeInt && inner.ExprType().Kind != ir.TypeFloat && inner.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Span, "unary '-' requires int or float, got '%s'", inner.ExprType())
			}
			out.Type = inner.ExprType()
		case token.BANG:
			if inner.ExprType().Kind != ir.TypeBool && inner.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Span, "unary '!' requires bool, got '%s'", inner.ExprType())
			}
			out.Type = ir.Bool
		}
		return out
	case *ast.IncDecExpr:
		target := c.checkAssignTarget(ex.Target, sc)
		switch target.(type) {
		case *ir.VarRef, *ir.FieldRef, *ir.StaticFieldRef, *ir.Index:
		default:
			c.addError(ex.Span, "operator '%s' requires an assignable variable, field, or index", ex.Op)
		}
		t := target.ExprType()
		if t.Kind != ir.TypeInt && t.Kind != ir.TypeFloat && t.Kind != ir.TypeInvalid {
			c.addError(ex.Span, "operator '%s' requires int or float, got '%s'", ex.Op, t)
		}
		out := &ir.IncDec{Op: ex.Op, Target: target, Prefix: ex.Prefix}
		out.Span, out.Type = ex.Span, t
		return out
	case *ast.BinaryExpr:
		left := c.checkExpr(ex.Left, sc)
		right := c.checkExpr(ex.Right, sc)
		out := &ir.Binary{Left: left, Op: ex.Op, Right: right}
		out.Span = ex.Span
		if ex.Op == token.COALESCE {
			lt := left.ExprType()
			if lt.Kind == ir.TypeNullable {
				if !c.isAssignableExpr(lt.Elem, right) {
					c.addError(ex.Span, "operator '??' right operand '%s' is not assignable to '%s'", right.ExprType(), lt.Elem)
				}
				out.Type = lt.Elem
				return out
			}
			if lt.Kind == ir.TypeNull {
				out.Type = right.ExprType()
				return out
			}
			c.addError(ex.Span, "operator '??' requires a nullable left operand T?, got '%s'", lt)
			out.Type = ir.Invalid
			return out
		}
		out.Type = c.checkBinaryType(ex.Span, ex.Op, left.ExprType(), right.ExprType())
		return out
	case *ast.IsExpr:
		inner := c.checkExpr(ex.Expr, sc)
		targetT := c.resolveType(ex.Type)
		out := &ir.IsCheck{Expr: inner, TypeName: targetT.Name, BindName: ex.BindName}
		out.Span, out.Type = ex.Span, ir.Bool
		return out
	case *ast.MemberExpr:
		// Check enum variant access: EnumName.Variant or alias.EnumName.Variant
		if innerMem, ok := ex.Object.(*ast.MemberExpr); ok {
			if aliasIdent, ok := innerMem.Object.(*ast.IdentExpr); ok {
				if _, inScope := sc.lookup(aliasIdent.Name); !inScope {
					if en, ok := c.lookupEnumScoped(aliasIdent.Name, innerMem.Name); ok {
						if !c.canAccessModule(en.Module, en.Visibility) {
							c.addError(ex.Span, "enum '%s' is private to module '%s'", innerMem.Name, en.Module)
						}
						ord, ok := en.Variants[ex.Name]
						if !ok {
							c.addError(ex.Span, "enum '%s' has no variant '%s'", en.Name, ex.Name)
							r := &ir.EnumVariant{EnumName: en.Name, Variant: ex.Name}
							r.Span, r.Type = ex.Span, ir.Invalid
							return r
						}
						r := &ir.EnumVariant{EnumName: en.Name, Variant: ex.Name, Ordinal: ord}
						r.Span, r.Type = ex.Span, en.Type
						return r
					}
				}
			}
		}
		if ident, ok := ex.Object.(*ast.IdentExpr); ok {
			if _, inScope := sc.lookup(ident.Name); !inScope {
				if cls, ok := c.lookupClassScoped("", ident.Name); ok {
					if f := c.lookupFieldInHierarchy(cls, ex.Name); f != nil && f.IsStatic {
						if !c.canAccess(f.Owner, f.Visibility) {
							c.addError(ex.Span, "static field '%s.%s' is not accessible", cls.Name, f.Name)
						}
						r := &ir.StaticFieldRef{Owner: f.Owner, Name: f.Name}
						r.Span, r.Type = ex.Span, f.Type
						return r
					}
					c.addError(ex.Span, "class '%s' has no static field '%s'", cls.Name, ex.Name)
					r := &ir.StaticFieldRef{Owner: cls.Name, Name: ex.Name}
					r.Span, r.Type = ex.Span, ir.Invalid
					return r
				}
				if en, ok := c.lookupEnumScoped("", ident.Name); ok {
					if !c.canAccessModule(en.Module, en.Visibility) {
						c.addError(ex.Span, "enum '%s' is private to module '%s'", en.Name, en.Module)
					}
					ord, ok := en.Variants[ex.Name]
					if !ok {
						c.addError(ex.Span, "enum '%s' has no variant '%s'", en.Name, ex.Name)
						r := &ir.EnumVariant{EnumName: en.Name, Variant: ex.Name}
						r.Span, r.Type = ex.Span, ir.Invalid
						return r
					}
					r := &ir.EnumVariant{EnumName: en.Name, Variant: ex.Name, Ordinal: ord}
					r.Span, r.Type = ex.Span, en.Type
					return r
				}
			}
		}
		obj := c.checkExpr(ex.Object, sc)
		objType := obj.ExprType()
		if ex.Safe && objType.Kind == ir.TypeNullable {
			objType = objType.Elem
		}
		if objType.Kind == ir.TypeTuple && strings.HasPrefix(ex.Name, "Item") {
			idx := 0
			if _, err := fmt.Sscanf(ex.Name, "Item%d", &idx); err == nil && idx >= 1 && idx <= len(objType.Tuple) {
				idxLit := &ir.IntLit{Value: int64(idx - 1)}
				idxLit.Span, idxLit.Type = ex.Span, ir.Int
				r := &ir.Index{Object: obj, Index: idxLit}
				r.Span, r.Type = ex.Span, objType.Tuple[idx-1]
				return r
			}
			c.addError(ex.Span, "tuple '%s' has no element '%s'", objType, ex.Name)
			r := &ir.FieldRef{Object: obj, Name: ex.Name}
			r.Span, r.Type = ex.Span, ir.Invalid
			return r
		}
		if objType.Kind == ir.TypeClass {
			cls := c.prog.Classes[objType.Name]
			if f := c.lookupFieldInHierarchy(cls, ex.Name); f != nil {
				if !c.canAccess(cls.Name, f.Visibility) {
					c.addError(ex.Span, "field '%s.%s' is not accessible", cls.Name, f.Name)
				}
				ft := f.Type
				if ex.Safe {
					ft = ir.NewNullable(ft)
				}
				r := &ir.FieldRef{Object: obj, Owner: f.Owner, Name: f.Name, Safe: ex.Safe}
				r.Span, r.Type = ex.Span, ft
				return r
			}
			if p := c.lookupPropInHierarchy(cls, ex.Name); p != nil {
				if !p.HasGet || !c.canAccess(p.Owner, p.GetVis) {
					c.addError(ex.Span, "property '%s.%s' getter is not accessible", cls.Name, p.Name)
				}
				pt := p.Type
				if ex.Safe {
					pt = ir.NewNullable(pt)
				}
				r := &ir.Call{Receiver: obj, Method: "get_" + p.Name, Safe: ex.Safe}
				r.Span, r.Type = ex.Span, pt
				return r
			}
			c.addError(ex.Span, "class '%s' has no field or property '%s'", cls.Name, ex.Name)
			r := &ir.FieldRef{Object: obj, Name: ex.Name}
			r.Span, r.Type = ex.Span, ir.Invalid
			return r
		}
		c.addError(ex.Span, "cannot access member '%s' on type '%s'", ex.Name, obj.ExprType())
		r := &ir.FieldRef{Object: obj, Name: ex.Name}
		r.Span, r.Type = ex.Span, ir.Invalid
		return r
	case *ast.CallExpr:
		return c.checkCall(ex, sc)
	case *ast.NewExpr:
		resolvedT := c.resolveType(ex.Type)
		if resolvedT.Kind == ir.TypeChan {
			args := make([]ir.Expr, len(ex.Args))
			for i, a := range ex.Args {
				args[i] = c.checkExpr(a, sc)
			}
			if len(args) > 1 {
				c.addError(ex.Span, "Chan constructor accepts 0 or 1 capacity argument, got %d", len(args))
			} else if len(args) == 1 && args[0].ExprType().Kind != ir.TypeInt && args[0].ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Args[0].GetSpan(), "Chan capacity must be int, got '%s'", args[0].ExprType())
			}
			r := &ir.New{ClassName: "Chan", Args: args}
			r.Span, r.Type = ex.Span, resolvedT
			return r
		}
		cls, ok := c.prog.Classes[resolvedT.Name]
		if !ok {
			if resolvedT.Kind != ir.TypeInvalid {
				c.addError(ex.Span, "unknown class '%s'", ex.Type.Name)
			}
			r := &ir.New{ClassName: ex.Type.Name}
			r.Span, r.Type = ex.Span, ir.Invalid
			return r
		}
		if cls.IsAbstract {
			c.addError(ex.Span, "cannot instantiate abstract class '%s'", cls.Name)
		}
		if !c.canAccessModule(cls.Module, cls.Visibility) {
			c.addError(ex.Span, "class '%s' is private to module '%s'", cls.Name, cls.Module)
		}
		args := make([]ir.Expr, len(ex.Args))
		for i, a := range ex.Args {
			args[i] = c.checkExpr(a, sc)
		}
		if len(args) != cls.PrimaryCnt {
			c.addError(ex.Span, "class '%s' constructor expects %d args, got %d", cls.Name, cls.PrimaryCnt, len(args))
		} else {
			for i := 0; i < cls.PrimaryCnt; i++ {
				if !c.isAssignable(cls.Fields[i].Type, args[i].ExprType()) {
					c.addError(ex.Args[i].GetSpan(), "constructor arg %d for '%s': expected '%s', got '%s'", i+1, cls.Name, cls.Fields[i].Type, args[i].ExprType())
				}
			}
		}
		r := &ir.New{ClassName: cls.Name, Args: args}
		r.Span, r.Type = ex.Span, cls.Type
		return r
	case *ast.IndexExpr:
		obj := c.checkExpr(ex.Object, sc)
		idx := c.checkExpr(ex.Index, sc)
		r := &ir.Index{Object: obj, Index: idx}
		r.Span = ex.Span
		switch obj.ExprType().Kind {
		case ir.TypeList:
			if idx.ExprType().Kind != ir.TypeInt && idx.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Index.GetSpan(), "list index must be int, got '%s'", idx.ExprType())
			}
			r.Type = obj.ExprType().Elem
		case ir.TypeMap:
			if !c.isAssignable(obj.ExprType().Key, idx.ExprType()) {
				c.addError(ex.Index.GetSpan(), "map key must be '%s', got '%s'", obj.ExprType().Key, idx.ExprType())
			}
			r.Type = obj.ExprType().Val
		case ir.TypeString:
			r.Type = ir.Char
		default:
			c.addError(ex.Span, "cannot index into type '%s'", obj.ExprType())
			r.Type = ir.Invalid
		}
		return r
	case *ast.SliceExpr:
		obj := c.checkExpr(ex.Object, sc)
		var startExpr, endExpr ir.Expr
		if ex.Start != nil {
			startExpr = c.checkExpr(ex.Start, sc)
			if startExpr.ExprType().Kind != ir.TypeInt && startExpr.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Start.GetSpan(), "slice start must be int, got '%s'", startExpr.ExprType())
			}
		}
		if ex.End != nil {
			endExpr = c.checkExpr(ex.End, sc)
			if endExpr.ExprType().Kind != ir.TypeInt && endExpr.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.End.GetSpan(), "slice end must be int, got '%s'", endExpr.ExprType())
			}
		}
		r := &ir.Slice{Object: obj, Start: startExpr, End: endExpr}
		r.Span = ex.Span
		switch obj.ExprType().Kind {
		case ir.TypeList, ir.TypeString:
			r.Type = obj.ExprType()
		default:
			c.addError(ex.Span, "cannot slice type '%s'", obj.ExprType())
			r.Type = ir.Invalid
		}
		return r
	case *ast.PropagateExpr:
		inner := c.checkExpr(ex.Expr, sc)
		r := &ir.Propagate{Expr: inner}
		r.Span = ex.Span
		if inner.ExprType().Kind != ir.TypeErrorUnion {
			if inner.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Span, "'?' operator requires error union type T!E, got '%s'", inner.ExprType())
			}
			r.Type = ir.Invalid
			return r
		}
		if c.curRetType == nil || c.curRetType.Kind != ir.TypeErrorUnion {
			c.addError(ex.Span, "'?' can only be used inside a function returning an error union")
		} else if !c.curRetType.Err.Equal(inner.ExprType().Err) {
			c.addError(ex.Span, "cannot propagate error '%s' from function returning error '%s'", inner.ExprType().Err, c.curRetType.Err)
		}
		r.Type = inner.ExprType().Val
		return r
	case *ast.TernaryExpr:
		cond := c.checkExpr(ex.Cond, sc)
		if cond.ExprType().Kind != ir.TypeBool && cond.ExprType().Kind != ir.TypeInvalid {
			c.addError(ex.Cond.GetSpan(), "ternary condition must be bool, got '%s'", cond.ExprType())
		}
		thenExpr := c.checkExpr(ex.Then, sc)
		elseExpr := c.checkExpr(ex.Else, sc)
		if !c.isAssignable(thenExpr.ExprType(), elseExpr.ExprType()) && !c.isAssignable(elseExpr.ExprType(), thenExpr.ExprType()) {
			c.addError(ex.Span, "ternary branches have incompatible types '%s' and '%s'", thenExpr.ExprType(), elseExpr.ExprType())
		}
		out := &ir.Ternary{Cond: cond, Then: thenExpr, Else: elseExpr}
		out.Span, out.Type = ex.Span, thenExpr.ExprType()
		return out
	case *ast.OrExpr:
		return c.checkOrExpr(ex, sc, false)
	case *ast.MatchExpr:
		return c.checkMatchExpr(ex, sc, false)
	case *ast.LambdaExpr:
		return c.checkLambda(ex, sc, nil)
	case *ast.SpawnExpr:
		return c.checkSpawn(ex, sc)
	default:
		r := &ir.NullLit{}
		r.Type = ir.Invalid
		return r
	}
}

func (c *Checker) checkCall(ex *ast.CallExpr, sc *scope) ir.Expr {
	// Direct top-level or indirect Func<...> call with expected-type inference for lambdas.
	if ident, ok := ex.Callee.(*ast.IdentExpr); ok {
		if t, inScope := sc.lookup(ident.Name); inScope && t.Kind == ir.TypeFunc {
			c.recordCaptureIfOuter(ident.Name, sc)
			calleeRef := &ir.VarRef{Name: ident.Name}
			calleeRef.Span, calleeRef.Type = ident.Span, t
			typedArgs := c.checkCallArgsWithExpected(ex.Args, sc, t.Params, ident.Name)
			r := &ir.Call{Indirect: true, Callee: calleeRef, Args: typedArgs}
			r.Span, r.Type = ex.Span, t.Ret
			return r
		}
		if c.curClass != nil {
			if m := c.lookupMethodInHierarchy(c.curClass, ident.Name); m != nil {
				if m.IsStatic {
					typedArgs := c.checkCallArgsWithParamsNamed(ex.Args, ex.ArgNames, sc, m.Params, m.Owner+"."+m.Name)
					r := &ir.Call{FuncName: m.Owner + "." + m.Name, Args: typedArgs}
					r.Span, r.Type = ex.Span, m.ReturnType
					return r
				}
				thisExpr := &ir.ThisExpr{}
				thisExpr.Span, thisExpr.Type = ex.Span, c.curClass.Type
				typedArgs := c.checkCallArgsWithExpected(ex.Args, sc, paramTypesOf(m.Params), m.Name)
				r := &ir.Call{Receiver: thisExpr, Method: m.Name, Args: typedArgs}
				r.Span, r.Type = ex.Span, m.ReturnType
				return r
			}
		}
		if fn, ok := c.lookupFuncScoped("", ident.Name); ok {
			if !c.canAccessModule(fn.Module, fn.Visibility) {
				c.addError(ex.Span, "function '%s' is private to module '%s'", ident.Name, fn.Module)
			}
			typedArgs := c.checkCallArgsWithParamsNamed(ex.Args, ex.ArgNames, sc, fn.Params, ident.Name)
			r := &ir.Call{FuncName: fn.Name, Args: typedArgs}
			r.Span, r.Type = ex.Span, fn.ReturnType
			return r
		}
		if tmpl, ok := c.genericFuncs[ident.Name]; ok {
			if !c.canAccessModule(tmpl.Span.File, int(tmpl.Visibility)) {
				c.addError(ex.Span, "function '%s' is private to module '%s'", tmpl.Name, tmpl.Span.File)
			}
			var tArgs []*ir.Type
			if len(ex.TypeArgs) > 0 {
				tArgs = make([]*ir.Type, len(ex.TypeArgs))
				for i, ta := range ex.TypeArgs {
					tArgs[i] = c.resolveType(ta)
				}
			} else {
				tArgs = c.inferTypeArgs(tmpl, ex.Args, sc)
			}
			fn := c.instantiateFunc(tmpl, tArgs, ex.Span)
			typedArgs := c.checkCallArgsWithParamsNamed(ex.Args, ex.ArgNames, sc, fn.Params, tmpl.Name)
			r := &ir.Call{FuncName: fn.Name, Args: typedArgs}
			r.Span, r.Type = ex.Span, fn.ReturnType
			return r
		}
		if nat, ok := c.natives[ident.Name]; ok {
			typedArgs := c.checkCallArgsWithExpected(ex.Args, sc, paramTypesOf(nat.Params), nat.Name)
			r := &ir.Call{FuncName: nat.Name, IsNative: true, Args: typedArgs}
			r.Span, r.Type = ex.Span, nat.ReturnType
			return r
		}
		c.addError(ex.Span, "undefined function '%s'", ident.Name)
		r := &ir.Call{FuncName: ident.Name}
		r.Span, r.Type = ex.Span, ir.Invalid
		return r
	}

	// Qualified module function call: alias.Func(args) or static method call: ClassName.Method(args)
	if mem, ok := ex.Callee.(*ast.MemberExpr); ok {
		if aliasIdent, ok := mem.Object.(*ast.IdentExpr); ok {
			if _, inScope := sc.lookup(aliasIdent.Name); !inScope {
				if cls, ok := c.lookupClassScoped("", aliasIdent.Name); ok {
					m := c.lookupMethodInHierarchy(cls, mem.Name)
					if m == nil || !m.IsStatic {
						c.addError(ex.Span, "class '%s' has no static method '%s'", cls.Name, mem.Name)
						r := &ir.Call{FuncName: cls.Name + "." + mem.Name}
						r.Span, r.Type = ex.Span, ir.Invalid
						return r
					}
					if !c.canAccess(m.Owner, m.Visibility) {
						c.addError(ex.Span, "static method '%s.%s' is not accessible", m.Owner, m.Name)
					}
					typedArgs := c.checkCallArgsWithParamsNamed(ex.Args, ex.ArgNames, sc, m.Params, m.Owner+"."+m.Name)
					r := &ir.Call{FuncName: m.Owner + "." + m.Name, Args: typedArgs}
					r.Span, r.Type = ex.Span, m.ReturnType
					return r
				}
				if _, isAlias := c.resolveAliasTarget(aliasIdent.Name); isAlias {
					if fn, ok := c.lookupFuncScoped(aliasIdent.Name, mem.Name); ok {
						if !c.canAccessModule(fn.Module, fn.Visibility) {
							c.addError(ex.Span, "function '%s' is private to module '%s'", mem.Name, fn.Module)
						}
						typedArgs := c.checkCallArgsWithParamsNamed(ex.Args, ex.ArgNames, sc, fn.Params, aliasIdent.Name+"."+mem.Name)
						r := &ir.Call{FuncName: fn.Name, Args: typedArgs}
						r.Span, r.Type = ex.Span, fn.ReturnType
						return r
					}
					c.addError(ex.Span, "module alias '%s' has no function '%s'", aliasIdent.Name, mem.Name)
					r := &ir.Call{FuncName: mem.Name}
					r.Span, r.Type = ex.Span, ir.Invalid
					return r
				}
			}
		}
	}

	// Extension method check before pre-evaluating args (so untyped lambdas get inferred).
	if mem, ok := ex.Callee.(*ast.MemberExpr); ok {
		if _, isBase := mem.Object.(*ast.BaseExpr); !isBase {
			if extCall, handled := c.tryResolveExtensionCall(ex, mem, sc); handled {
				return extCall
			}
		}
	}

	args := make([]ir.Expr, len(ex.Args))
	for i, a := range ex.Args {
		args[i] = c.checkExpr(a, sc)
	}

	// Method call: obj.Method(args) or base.Method(args)
	if mem, ok := ex.Callee.(*ast.MemberExpr); ok {
		if _, isBase := mem.Object.(*ast.BaseExpr); isBase {
			if c.curClass == nil || c.curClass.Base == nil {
				c.addError(mem.Object.GetSpan(), "'base' can only be used inside a subclass method")
				r := &ir.Call{Method: mem.Name, Args: args}
				r.Span, r.Type = ex.Span, ir.Invalid
				return r
			}
			m := c.lookupMethodInHierarchy(c.curClass.Base, mem.Name)
			if m == nil {
				c.addError(ex.Span, "base class '%s' has no method '%s'", c.curClass.Base.Name, mem.Name)
				r := &ir.Call{Method: mem.Name, Args: args}
				r.Span, r.Type = ex.Span, ir.Invalid
				return r
			}
			if !c.canAccess(m.Owner, m.Visibility) {
				c.addError(ex.Span, "method '%s.%s' is not accessible", m.Owner, m.Name)
			}
			c.checkArgTypes(ex.Args, args, m.Params, m.Owner+"."+m.Name)
			thisExpr := &ir.ThisExpr{}
			thisExpr.Span, thisExpr.Type = mem.Object.GetSpan(), c.curClass.Type
			r := &ir.Call{Receiver: thisExpr, Method: mem.Name, BaseClass: m.Owner, Args: args}
			r.Span, r.Type = ex.Span, m.ReturnType
			return r
		}
		obj := c.checkExpr(mem.Object, sc)
		objType := obj.ExprType()
		if mem.Safe && objType.Kind == ir.TypeNullable {
			objType = objType.Elem
		}
		r := &ir.Call{Receiver: obj, Method: mem.Name, Safe: mem.Safe, Args: args}
		r.Span = ex.Span
		switch objType.Kind {
		case ir.TypeClass:
			cls := c.prog.Classes[objType.Name]
			m := c.lookupMethodInHierarchy(cls, mem.Name)
			if m == nil {
				c.addError(ex.Span, "class '%s' has no method '%s'", cls.Name, mem.Name)
				r.Type = ir.Invalid
				return r
			}
			if !c.canAccess(cls.Name, m.Visibility) {
				c.addError(ex.Span, "method '%s.%s' is not accessible", cls.Name, m.Name)
			}
			r.Args = c.checkCallArgsWithParamsNamed(ex.Args, ex.ArgNames, sc, m.Params, cls.Name+"."+m.Name)
			if mem.Safe {
				r.Type = ir.NewNullable(m.ReturnType)
			} else {
				r.Type = m.ReturnType
			}
			return r
		case ir.TypeInterface:
			iface := c.prog.Interfaces[objType.Name]
			sig, ok := iface.Methods[mem.Name]
			if !ok {
				c.addError(ex.Span, "interface '%s' has no method '%s'", iface.Name, mem.Name)
				r.Type = ir.Invalid
				return r
			}
			c.checkArgTypes(ex.Args, args, sig.Params, iface.Name+"."+sig.Name)
			if mem.Safe {
				r.Type = ir.NewNullable(sig.ReturnType)
			} else {
				r.Type = sig.ReturnType
			}
			return r
		case ir.TypeList:
			call := c.checkListMethod(ex, obj, objType, mem.Name, args)
			if mem.Safe {
				if cIR, ok := call.(*ir.Call); ok {
					cIR.Safe = true
					cIR.Type = ir.NewNullable(cIR.Type)
				}
			}
			return call
		case ir.TypeMap:
			call := c.checkMapMethod(ex, obj, objType, mem.Name, args)
			if mem.Safe {
				if cIR, ok := call.(*ir.Call); ok {
					cIR.Safe = true
					cIR.Type = ir.NewNullable(cIR.Type)
				}
			}
			return call
		case ir.TypeString:
			call := c.checkStringMethod(ex, obj, mem.Name, args)
			if mem.Safe {
				if cIR, ok := call.(*ir.Call); ok {
					cIR.Safe = true
					cIR.Type = ir.NewNullable(cIR.Type)
				}
			}
			return call
		case ir.TypeTask:
			elemT := objType.Elem
			r := &ir.Call{Receiver: obj, FuncName: "__task_" + mem.Name, Method: mem.Name, IsNative: true, Args: args}
			r.Span = ex.Span
			if mem.Name == "Await" {
				c.checkArgTypes(ex.Args, args, nil, "Task.Await")
				r.Type = elemT
			} else {
				c.addError(ex.Span, "type '%s' has no method '%s'", objType, mem.Name)
				r.Type = ir.Invalid
			}
			return r
		case ir.TypeChan:
			elemT := objType.Elem
			r := &ir.Call{Receiver: obj, FuncName: "__chan_" + mem.Name, Method: mem.Name, IsNative: true, Args: args}
			r.Span = ex.Span
			switch mem.Name {
			case "Send":
				c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "value", Type: elemT}}, "Chan.Send")
				r.Type = ir.Void
			case "Recv":
				c.checkArgTypes(ex.Args, args, nil, "Chan.Recv")
				r.Type = ir.NewNullable(elemT)
			case "Close":
				c.checkArgTypes(ex.Args, args, nil, "Chan.Close")
				r.Type = ir.Void
			default:
				c.addError(ex.Span, "type '%s' has no method '%s'", objType, mem.Name)
				r.Type = ir.Invalid
			}
			return r
		default:
			if obj.ExprType().Kind != ir.TypeInvalid {
				c.addError(ex.Span, "cannot call method '%s' on type '%s'", mem.Name, obj.ExprType())
			}
			r.Type = ir.Invalid
			return r
		}
	}

	// Expression is not callable if we reach here.
	c.addError(ex.Span, "expression is not callable")
	r := &ir.Call{Args: args}
	r.Span, r.Type = ex.Span, ir.Invalid
	return r
}

func (c *Checker) checkExprExpected(e ast.Expr, sc *scope, expected *ir.Type) ir.Expr {
	if lam, ok := e.(*ast.LambdaExpr); ok {
		return c.checkLambda(lam, sc, expected)
	}
	return c.checkExpr(e, sc)
}

func (c *Checker) checkSpawn(ex *ast.SpawnExpr, sc *scope) ir.Expr {
	spawnScope := newScope(sc)
	ctx := &captureCtx{scope: spawnScope, seen: make(map[string]bool)}
	c.captureStack = append(c.captureStack, ctx)

	savedRet := c.curRetType
	savedLoop := c.loopDepth
	c.curRetType = nil
	c.loopDepth = 0

	var irExpr ir.Expr
	var irBody *ir.Block
	resultType := ir.Void

	if ex.Expr != nil {
		irExpr = c.checkExpr(ex.Expr, spawnScope)
		resultType = irExpr.ExprType()
	} else if ex.Body != nil {
		irBody = c.checkBlock(ex.Body, spawnScope)
		if rt := findFirstReturnType(irBody); rt != nil {
			resultType = rt
		}
	}

	c.curRetType = savedRet
	c.loopDepth = savedLoop
	c.captureStack = c.captureStack[:len(c.captureStack)-1]

	for _, name := range ctx.captures {
		c.recordCaptureIfOuter(name, sc)
	}

	out := &ir.Spawn{
		Captures: ctx.captures,
		Expr:     irExpr,
		Body:     irBody,
	}
	out.Span = ex.Span
	out.Type = ir.NewTask(resultType)
	return out
}

func findFirstReturnType(b *ir.Block) *ir.Type {
	if b == nil {
		return nil
	}
	for _, st := range b.Stmts {
		switch s := st.(type) {
		case *ir.Return:
			if s.Value != nil {
				return s.Value.ExprType()
			}
			return ir.Void
		case *ir.Block:
			if t := findFirstReturnType(s); t != nil {
				return t
			}
		case *ir.If:
			if t := findFirstReturnType(s.Then); t != nil {
				return t
			}
			if elseBlk, ok := s.Else.(*ir.Block); ok {
				if t := findFirstReturnType(elseBlk); t != nil {
					return t
				}
			}
		}
	}
	return nil
}

func (c *Checker) checkLambda(ex *ast.LambdaExpr, sc *scope, expected *ir.Type) ir.Expr {
	var expParams []*ir.Type
	var expRet *ir.Type
	if expected != nil && expected.Kind == ir.TypeFunc {
		expParams = expected.Params
		expRet = expected.Ret
	}

	lamScope := newScope(sc)
	params := make([]ir.Param, len(ex.Params))
	paramTypes := make([]*ir.Type, len(ex.Params))
	for i, p := range ex.Params {
		var pt *ir.Type
		if p.Type != nil {
			pt = c.resolveType(p.Type)
		} else if i < len(expParams) {
			pt = expParams[i]
		} else {
			c.addError(p.Span, "cannot infer type for lambda parameter '%s'", p.Name)
			pt = ir.Invalid
		}
		params[i] = ir.Param{Name: p.Name, Type: pt}
		paramTypes[i] = pt
		lamScope.define(p.Name, pt)
	}

	ctx := &captureCtx{scope: lamScope, seen: make(map[string]bool)}
	c.captureStack = append(c.captureStack, ctx)

	savedRet := c.curRetType
	savedLoop := c.loopDepth
	c.curRetType = expRet
	c.loopDepth = 0

	var irExpr ir.Expr
	var irBody *ir.Block
	var retType *ir.Type = ir.Void

	if ex.Expr != nil {
		irExpr = c.checkExprExpected(ex.Expr, lamScope, expRet)
		retType = irExpr.ExprType()
	} else if ex.Body != nil {
		irBody = c.checkBlock(ex.Body, lamScope)
		if expRet != nil {
			retType = expRet
		}
	}

	c.curRetType = savedRet
	c.loopDepth = savedLoop
	c.captureStack = c.captureStack[:len(c.captureStack)-1]

	// Propagate captures to any enclosing lambda if not defined there either.
	for _, name := range ctx.captures {
		c.recordCaptureIfOuter(name, sc)
	}

	out := &ir.Lambda{
		Params:   params,
		Captures: ctx.captures,
		Expr:     irExpr,
		Body:     irBody,
	}
	out.Span = ex.Span
	out.Type = ir.NewFunc(paramTypes, retType)
	return out
}

func (c *Checker) recordCaptureIfOuter(name string, curScope *scope) {
	if len(c.captureStack) == 0 {
		return
	}
	top := c.captureStack[len(c.captureStack)-1]
	// Walk from curScope up to top.scope; if found before leaving the lambda, it's local to the lambda.
	for s := curScope; s != nil; s = s.parent {
		if _, ok := s.vars[name]; ok {
			return
		}
		if s == top.scope {
			break
		}
	}
	if !top.seen[name] {
		top.seen[name] = true
		top.captures = append(top.captures, name)
	}
}

func hasNamedArgs(names []string) bool {
	for _, n := range names {
		if n != "" {
			return true
		}
	}
	return false
}

func (c *Checker) checkCallArgsWithParamsNamed(astArgs []ast.Expr, argNames []string, sc *scope, params []ir.Param, callee string) []ir.Expr {
	if !hasNamedArgs(argNames) {
		return c.checkCallArgsWithParams(astArgs, sc, params, callee)
	}
	out := make([]ir.Expr, len(params))
	filled := make([]bool, len(params))
	sawNamed := false
	posIdx := 0

	for i, arg := range astArgs {
		name := ""
		if i < len(argNames) {
			name = argNames[i]
		}
		var targetIdx int
		if name == "" {
			if sawNamed {
				c.addError(arg.GetSpan(), "positional argument cannot follow named arguments in call to '%s'", callee)
				continue
			}
			if posIdx >= len(params) {
				c.addError(arg.GetSpan(), "too many arguments to '%s'", callee)
				continue
			}
			targetIdx = posIdx
			posIdx++
		} else {
			sawNamed = true
			targetIdx = -1
			for j, p := range params {
				if p.Name == name {
					targetIdx = j
					break
				}
			}
			if targetIdx == -1 {
				c.addError(arg.GetSpan(), "unknown named argument '%s' in call to '%s'", name, callee)
				continue
			}
		}
		if filled[targetIdx] {
			c.addError(arg.GetSpan(), "duplicate argument for parameter '%s' in call to '%s'", params[targetIdx].Name, callee)
			continue
		}
		val := c.checkExprExpected(arg, sc, params[targetIdx].Type)
		if !c.isAssignableExpr(params[targetIdx].Type, val) {
			c.addError(arg.GetSpan(), "argument '%s' to '%s': expected '%s', got '%s'", params[targetIdx].Name, callee, params[targetIdx].Type, val.ExprType())
		}
		out[targetIdx] = val
		filled[targetIdx] = true
	}

	for j, p := range params {
		if filled[j] {
			continue
		}
		if p.Default != nil {
			out[j] = p.Default
		} else {
			var sp token.Span
			if len(astArgs) > 0 {
				sp = astArgs[0].GetSpan()
			}
			c.addError(sp, "missing required argument '%s' in call to '%s'", p.Name, callee)
		}
	}
	return out
}

func (c *Checker) checkCallArgsWithParams(astArgs []ast.Expr, sc *scope, params []ir.Param, callee string) []ir.Expr {
	minArgs := len(params)
	for i, p := range params {
		if p.Default != nil {
			minArgs = i
			break
		}
	}
	if len(astArgs) < minArgs || len(astArgs) > len(params) {
		var span token.Span
		if len(astArgs) > 0 {
			span = astArgs[0].GetSpan()
		}
		if minArgs == len(params) {
			c.addError(span, "'%s' expects %d arguments, got %d", callee, len(params), len(astArgs))
		} else {
			c.addError(span, "'%s' expects %d to %d arguments, got %d", callee, minArgs, len(params), len(astArgs))
		}
		out := make([]ir.Expr, len(astArgs))
		for i, a := range astArgs {
			out[i] = c.checkExpr(a, sc)
		}
		return out
	}
	out := make([]ir.Expr, len(params))
	for i := 0; i < len(astArgs); i++ {
		out[i] = c.checkExprExpected(astArgs[i], sc, params[i].Type)
		if !c.isAssignableExpr(params[i].Type, out[i]) {
			c.addError(astArgs[i].GetSpan(), "argument %d to '%s': expected '%s', got '%s'", i+1, callee, params[i].Type, out[i].ExprType())
		}
	}
	for i := len(astArgs); i < len(params); i++ {
		out[i] = params[i].Default
	}
	return out
}

func (c *Checker) checkCallArgsWithExpected(astArgs []ast.Expr, sc *scope, paramTypes []*ir.Type, callee string) []ir.Expr {
	if len(astArgs) != len(paramTypes) {
		var span token.Span
		if len(astArgs) > 0 {
			span = astArgs[0].GetSpan()
		}
		c.addError(span, "'%s' expects %d arguments, got %d", callee, len(paramTypes), len(astArgs))
		out := make([]ir.Expr, len(astArgs))
		for i, a := range astArgs {
			out[i] = c.checkExpr(a, sc)
		}
		return out
	}
	out := make([]ir.Expr, len(astArgs))
	for i, a := range astArgs {
		out[i] = c.checkExprExpected(a, sc, paramTypes[i])
		if !c.isAssignable(paramTypes[i], out[i].ExprType()) {
			c.addError(a.GetSpan(), "argument %d to '%s': expected '%s', got '%s'", i+1, callee, paramTypes[i], out[i].ExprType())
		}
	}
	return out
}

func paramTypesOf(params []ir.Param) []*ir.Type {
	out := make([]*ir.Type, len(params))
	for i, p := range params {
		out[i] = p.Type
	}
	return out
}

func (c *Checker) checkArgTypes(astArgs []ast.Expr, irArgs []ir.Expr, params []ir.Param, callee string) {
	if len(irArgs) != len(params) {
		var span token.Span
		if len(astArgs) > 0 {
			span = astArgs[0].GetSpan()
		}
		c.addError(span, "'%s' expects %d arguments, got %d", callee, len(params), len(irArgs))
		return
	}
	for i := range params {
		if !c.isAssignable(params[i].Type, irArgs[i].ExprType()) {
			c.addError(astArgs[i].GetSpan(), "argument %d to '%s': expected '%s', got '%s'", i+1, callee, params[i].Type, irArgs[i].ExprType())
		}
	}
}

func (c *Checker) checkBinaryType(span token.Span, op token.Type, l, r *ir.Type) *ir.Type {
	if l.Kind == ir.TypeInvalid || r.Kind == ir.TypeInvalid {
		return ir.Invalid
	}
	switch op {
	case token.PLUS:
		if l.Kind == ir.TypeString || r.Kind == ir.TypeString {
			return ir.String
		}
		if l.Kind == ir.TypeInt && r.Kind == ir.TypeInt {
			return ir.Int
		}
		if (l.Kind == ir.TypeFloat || l.Kind == ir.TypeInt) && (r.Kind == ir.TypeFloat || r.Kind == ir.TypeInt) {
			return ir.Float
		}
		c.addError(span, "operator '+' not supported for '%s' and '%s'", l, r)
		return ir.Invalid
	case token.MINUS, token.STAR, token.SLASH, token.PERCENT:
		if l.Kind == ir.TypeInt && r.Kind == ir.TypeInt {
			return ir.Int
		}
		if (l.Kind == ir.TypeFloat || l.Kind == ir.TypeInt) && (r.Kind == ir.TypeFloat || r.Kind == ir.TypeInt) {
			return ir.Float
		}
		c.addError(span, "arithmetic operator '%s' not supported for '%s' and '%s'", op, l, r)
		return ir.Invalid
	case token.EQ, token.NEQ:
		return ir.Bool
	case token.LT, token.LTE, token.GT, token.GTE:
		return ir.Bool
	case token.AND, token.OR_OP:
		if l.Kind != ir.TypeBool || r.Kind != ir.TypeBool {
			c.addError(span, "logical operator '%s' requires bool operands, got '%s' and '%s'", op, l, r)
		}
		return ir.Bool
	case token.COALESCE:
		if l.Kind == ir.TypeNullable {
			if !c.isAssignable(l.Elem, r) {
				c.addError(span, "operator '??' right operand '%s' is not assignable to '%s'", r, l.Elem)
			}
			return l.Elem
		}
		if l.Kind == ir.TypeNull {
			return r
		}
		c.addError(span, "operator '??' requires a nullable left operand T?, got '%s'", l)
		return ir.Invalid
	default:
		return ir.Invalid
	}
}

func (c *Checker) isAssignableExpr(target *ir.Type, expr ir.Expr) bool {
	if target.Kind == ir.TypeList {
		if l, ok := expr.(*ir.ListLit); ok && len(l.Elements) == 0 {
			return true
		}
	}
	if target.Kind == ir.TypeMap {
		if m, ok := expr.(*ir.MapLit); ok && len(m.Entries) == 0 {
			return true
		}
	}
	return c.isAssignable(target, expr.ExprType())
}

func (c *Checker) isAssignable(target, value *ir.Type) bool {
	if target.Kind == ir.TypeInvalid || value.Kind == ir.TypeInvalid {
		return true
	}
	if target.Kind == ir.TypeAny {
		return true
	}
	if target.Equal(value) {
		return true
	}
	if target.Kind == ir.TypeNullable {
		if value.Kind == ir.TypeNull {
			return true
		}
		return c.isAssignable(target.Elem, value)
	}
	// Subtype polymorphism: class -> base class or implemented interface.
	if value.Kind == ir.TypeClass {
		cls := c.prog.Classes[value.Name]
		if target.Kind == ir.TypeClass {
			for cur := cls.Base; cur != nil; cur = cur.Base {
				if cur.Name == target.Name {
					return true
				}
			}
		}
		if target.Kind == ir.TypeInterface {
			for cur := cls; cur != nil; cur = cur.Base {
				for _, iface := range cur.Interfaces {
					if iface.Name == target.Name {
						return true
					}
				}
			}
		}
	}
	return false
}

func (c *Checker) narrowNullScopes(cond ast.Expr, sc *scope) (*scope, *scope) {
	bin, ok := cond.(*ast.BinaryExpr)
	if !ok || (bin.Op != token.NEQ && bin.Op != token.EQ) {
		return sc, sc
	}
	var varName string
	if id, ok := bin.Left.(*ast.IdentExpr); ok {
		if _, isNull := bin.Right.(*ast.NullLit); isNull {
			varName = id.Name
		}
	} else if id, ok := bin.Right.(*ast.IdentExpr); ok {
		if _, isNull := bin.Left.(*ast.NullLit); isNull {
			varName = id.Name
		}
	}
	if varName == "" {
		return sc, sc
	}
	t, ok := sc.lookup(varName)
	if !ok || t.Kind != ir.TypeNullable {
		return sc, sc
	}
	narrowed := newScope(sc)
	narrowed.define(varName, t.Elem)
	if bin.Op == token.NEQ {
		return narrowed, sc
	}
	return sc, narrowed
}

func (c *Checker) canAccessModule(ownerModule string, vis int) bool {
	if vis == int(ast.VisPublic) {
		return true
	}
	return ownerModule == "" || ownerModule == c.curModule
}

func (c *Checker) canAccess(owner string, vis int) bool {
	if vis == int(ast.VisPublic) {
		return true
	}
	if c.curClass == nil {
		return false
	}
	if c.curClass.Name == owner {
		return true
	}
	if vis == int(ast.VisProtected) {
		for cur := c.curClass.Base; cur != nil; cur = cur.Base {
			if cur.Name == owner {
				return true
			}
		}
	}
	return false
}

func (c *Checker) checkAssignTarget(target ast.Expr, sc *scope) ir.Expr {
	if ident, ok := target.(*ast.IdentExpr); ok {
		if _, inScope := sc.lookup(ident.Name); !inScope && c.curClass != nil {
			if c.lookupFieldInHierarchy(c.curClass, ident.Name) == nil {
				if p := c.lookupPropInHierarchy(c.curClass, ident.Name); p != nil {
					if !p.HasSet || p.Backing == "" {
						c.addError(ident.Span, "property '%s.%s' is read-only", p.Owner, p.Name)
					} else if !c.canAccess(p.Owner, p.SetVis) {
						c.addError(ident.Span, "property '%s.%s' setter is not accessible", p.Owner, p.Name)
					}
					r := &ir.FieldRef{Owner: p.Owner, Name: p.Backing}
					r.Span, r.Type = ident.Span, p.Type
					return r
				}
			}
		}
	}
	if mem, ok := target.(*ast.MemberExpr); ok {
		if ident, ok := mem.Object.(*ast.IdentExpr); ok {
			if _, inScope := sc.lookup(ident.Name); !inScope {
				if cls, ok := c.lookupClassScoped("", ident.Name); ok {
					if f := c.lookupFieldInHierarchy(cls, mem.Name); f != nil && f.IsStatic {
						if !c.canAccess(f.Owner, f.Visibility) {
							c.addError(mem.Span, "static field '%s.%s' is not accessible", cls.Name, f.Name)
						}
						r := &ir.StaticFieldRef{Owner: f.Owner, Name: f.Name}
						r.Span, r.Type = mem.Span, f.Type
						return r
					}
					c.addError(mem.Span, "class '%s' has no static field '%s'", cls.Name, mem.Name)
					r := &ir.StaticFieldRef{Owner: cls.Name, Name: mem.Name}
					r.Span, r.Type = mem.Span, ir.Invalid
					return r
				}
			}
		}
		obj := c.checkExpr(mem.Object, sc)
		if obj.ExprType().Kind == ir.TypeClass {
			cls := c.prog.Classes[obj.ExprType().Name]
			if c.lookupFieldInHierarchy(cls, mem.Name) == nil {
				if p := c.lookupPropInHierarchy(cls, mem.Name); p != nil {
					if !p.HasSet || p.Backing == "" {
						c.addError(mem.Span, "property '%s.%s' is read-only", p.Owner, p.Name)
					} else if !c.canAccess(p.Owner, p.SetVis) {
						c.addError(mem.Span, "property '%s.%s' setter is not accessible", p.Owner, p.Name)
					}
					r := &ir.FieldRef{Object: obj, Owner: p.Owner, Name: p.Backing}
					r.Span, r.Type = mem.Span, p.Type
					return r
				}
			}
		}
	}
	return c.checkExpr(target, sc)
}

func (c *Checker) lookupPropInHierarchy(cls *ir.Class, name string) *ir.Property {
	for cur := cls; cur != nil; cur = cur.Base {
		if p, ok := cur.PropMap[name]; ok {
			return p
		}
	}
	return nil
}

func (c *Checker) lookupFieldInHierarchy(cls *ir.Class, name string) *ir.Field {
	for cur := cls; cur != nil; cur = cur.Base {
		if f, ok := cur.FieldMap[name]; ok {
			return f
		}
	}
	return nil
}

func (c *Checker) checkMatchExpr(ex *ast.MatchExpr, sc *scope, isStmt bool) ir.Expr {
	subj := c.checkExpr(ex.Subject, sc)
	out := &ir.Match{Subject: subj}
	out.Span = ex.Span

	hasWildcard := false
	coveredVariants := make(map[string]bool)
	var resultType *ir.Type

	for _, arm := range ex.Arms {
		irArm := ir.MatchArm{Span: arm.Span, IsWildcard: arm.IsWildcard}
		if arm.IsWildcard {
			if arm.Guard == nil {
				hasWildcard = true
			}
		} else {
			for _, patAST := range arm.Patterns {
				pat := c.checkExpr(patAST, sc)
				irArm.Patterns = append(irArm.Patterns, pat)
				if subj.ExprType().Kind != ir.TypeInvalid && pat.ExprType().Kind != ir.TypeInvalid {
					if !c.isAssignable(subj.ExprType(), pat.ExprType()) && !c.isAssignable(pat.ExprType(), subj.ExprType()) {
						c.addError(patAST.GetSpan(), "match pattern type '%s' does not match subject type '%s'", pat.ExprType(), subj.ExprType())
					}
				}
				if arm.Guard == nil {
					if ev, ok := pat.(*ir.EnumVariant); ok {
						coveredVariants[ev.Variant] = true
					}
				}
			}
		}
		if arm.Guard != nil {
			guard := c.checkExpr(arm.Guard, sc)
			if guard.ExprType().Kind != ir.TypeBool && guard.ExprType().Kind != ir.TypeInvalid {
				c.addError(arm.Guard.GetSpan(), "match guard must be bool, got '%s'", guard.ExprType())
			}
			irArm.Guard = guard
		}

		if arm.Block != nil {
			irArm.Block = c.checkBlock(arm.Block, sc)
		} else if arm.Expr != nil {
			armExpr := c.checkExpr(arm.Expr, sc)
			irArm.Expr = armExpr
			if !isStmt {
				if resultType == nil {
					resultType = armExpr.ExprType()
				} else if !c.isAssignable(resultType, armExpr.ExprType()) {
					c.addError(arm.Expr.GetSpan(), "match arm type '%s' does not match expected '%s'", armExpr.ExprType(), resultType)
				}
			}
		}
		out.Arms = append(out.Arms, irArm)
	}

	// Exhaustiveness check for enums and @error enums.
	subjKind := subj.ExprType().Kind
	if !hasWildcard && (subjKind == ir.TypeEnum || subjKind == ir.TypeErrorEnum) {
		if en, ok := c.prog.Enums[subj.ExprType().Name]; ok {
			var missing []string
			for _, v := range en.Order {
				if !coveredVariants[v] {
					missing = append(missing, v)
				}
			}
			if len(missing) > 0 {
				c.addError(ex.Span, "match on '%s' is not exhaustive; missing: %s", en.Name, strings.Join(missing, ", "))
			}
		}
	}

	if isStmt || resultType == nil {
		out.Type = ir.Void
	} else {
		out.Type = resultType
	}
	return out
}

func (c *Checker) checkOrExpr(ex *ast.OrExpr, sc *scope, discard bool) ir.Expr {
	inner := c.checkExpr(ex.Expr, sc)
	r := &ir.Or{Expr: inner, ErrName: ex.ErrName}
	r.Span = ex.Span
	if inner.ExprType().Kind != ir.TypeErrorUnion {
		if inner.ExprType().Kind != ir.TypeInvalid {
			c.addError(ex.Span, "'or' requires error union type T!E, got '%s'", inner.ExprType())
		}
		r.Type = ir.Invalid
		return r
	}
	r.Type = inner.ExprType().Val
	if ex.Fallback != nil {
		fb := c.checkExpr(ex.Fallback, sc)
		if !c.isAssignableExpr(r.Type, fb) {
			c.addError(ex.Fallback.GetSpan(), "'or' fallback has type '%s', expected '%s'", fb.ExprType(), r.Type)
		}
		r.Fallback = fb
	} else if ex.Handler != nil {
		hScope := newScope(sc)
		hScope.define(ex.ErrName, inner.ExprType().Err)
		r.Handler = c.checkBlock(ex.Handler, hScope)
		if !discard && r.Type.Kind != ir.TypeVoid && r.Type.Kind != ir.TypeInvalid && !blockAlwaysTerminates(r.Handler) {
			c.addError(ex.Span, "'or %s' handler for non-void type '%s' must return or fail on all paths", ex.ErrName, r.Type)
		}
	}
	return r
}

func blockAlwaysTerminates(b *ir.Block) bool {
	if b == nil {
		return false
	}
	for _, st := range b.Stmts {
		if stmtAlwaysTerminates(st) {
			return true
		}
	}
	return false
}

func stmtAlwaysTerminates(s ir.Stmt) bool {
	switch st := s.(type) {
	case *ir.Return, *ir.Fail:
		return true
	case *ir.Block:
		return blockAlwaysTerminates(st)
	case *ir.If:
		if st.Else == nil {
			return false
		}
		return blockAlwaysTerminates(st.Then) && stmtAlwaysTerminates(st.Else)
	default:
		return false
	}
}

func (c *Checker) resolveIterableElemType(t *ir.Type) (*ir.Type, bool) {
	var iterRet *ir.Type
	switch t.Kind {
	case ir.TypeClass:
		cls := c.prog.Classes[t.Name]
		m := c.lookupMethodInHierarchy(cls, "Iter")
		if m == nil || len(m.Params) != 0 {
			return nil, false
		}
		iterRet = m.ReturnType
	case ir.TypeInterface:
		iface := c.prog.Interfaces[t.Name]
		sig, ok := iface.Methods["Iter"]
		if !ok || len(sig.Params) != 0 {
			return nil, false
		}
		iterRet = sig.ReturnType
	default:
		return nil, false
	}

	var nextRet *ir.Type
	switch iterRet.Kind {
	case ir.TypeClass:
		cls := c.prog.Classes[iterRet.Name]
		m := c.lookupMethodInHierarchy(cls, "Next")
		if m == nil || len(m.Params) != 0 {
			return nil, false
		}
		nextRet = m.ReturnType
	case ir.TypeInterface:
		iface := c.prog.Interfaces[iterRet.Name]
		sig, ok := iface.Methods["Next"]
		if !ok || len(sig.Params) != 0 {
			return nil, false
		}
		nextRet = sig.ReturnType
	default:
		return nil, false
	}

	if nextRet.Kind == ir.TypeNullable {
		return nextRet.Elem, true
	}
	return nextRet, true
}

func (c *Checker) lookupMethodInHierarchy(cls *ir.Class, name string) *ir.Method {
	for cur := cls; cur != nil; cur = cur.Base {
		if m, ok := cur.Methods[name]; ok {
			return m
		}
	}
	return nil
}

func (c *Checker) checkListMethod(ex *ast.CallExpr, obj ir.Expr, listType *ir.Type, name string, args []ir.Expr) ir.Expr {
	elemT := listType.Elem
	r := &ir.Call{Receiver: obj, FuncName: "__list_" + name, Method: name, IsNative: true, Args: args}
	r.Span = ex.Span
	switch name {
	case "Add":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "value", Type: elemT}}, "List.Add")
		r.Type = ir.Void
	case "Pop":
		c.checkArgTypes(ex.Args, args, nil, "List.Pop")
		r.Type = elemT
	case "Len":
		c.checkArgTypes(ex.Args, args, nil, "List.Len")
		r.Type = ir.Int
	case "Contains":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "value", Type: elemT}}, "List.Contains")
		r.Type = ir.Bool
	case "Clear":
		c.checkArgTypes(ex.Args, args, nil, "List.Clear")
		r.Type = ir.Void
	default:
		c.addError(ex.Span, "type '%s' has no method '%s'", listType, name)
		r.Type = ir.Invalid
	}
	return r
}

func (c *Checker) checkMapMethod(ex *ast.CallExpr, obj ir.Expr, mapType *ir.Type, name string, args []ir.Expr) ir.Expr {
	keyT := mapType.Key
	valT := mapType.Val
	r := &ir.Call{Receiver: obj, FuncName: "__map_" + name, Method: name, IsNative: true, Args: args}
	r.Span = ex.Span
	switch name {
	case "Set":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "key", Type: keyT}, {Name: "value", Type: valT}}, "Map.Set")
		r.Type = ir.Void
	case "Get":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "key", Type: keyT}}, "Map.Get")
		r.Type = ir.NewNullable(valT)
	case "ContainsKey":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "key", Type: keyT}}, "Map.ContainsKey")
		r.Type = ir.Bool
	case "Remove":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "key", Type: keyT}}, "Map.Remove")
		r.Type = ir.Bool
	case "Len":
		c.checkArgTypes(ex.Args, args, nil, "Map.Len")
		r.Type = ir.Int
	case "Keys":
		c.checkArgTypes(ex.Args, args, nil, "Map.Keys")
		r.Type = ir.NewList(keyT)
	default:
		c.addError(ex.Span, "type '%s' has no method '%s'", mapType, name)
		r.Type = ir.Invalid
	}
	return r
}

func (c *Checker) checkStringMethod(ex *ast.CallExpr, obj ir.Expr, name string, args []ir.Expr) ir.Expr {
	r := &ir.Call{Receiver: obj, FuncName: "__str_" + name, Method: name, IsNative: true, Args: args}
	r.Span = ex.Span
	switch name {
	case "Len":
		c.checkArgTypes(ex.Args, args, nil, "string.Len")
		r.Type = ir.Int
	case "Contains":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "sub", Type: ir.String}}, "string.Contains")
		r.Type = ir.Bool
	case "StartsWith":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "prefix", Type: ir.String}}, "string.StartsWith")
		r.Type = ir.Bool
	case "EndsWith":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "suffix", Type: ir.String}}, "string.EndsWith")
		r.Type = ir.Bool
	case "Trim":
		c.checkArgTypes(ex.Args, args, nil, "string.Trim")
		r.Type = ir.String
	case "ToUpper":
		c.checkArgTypes(ex.Args, args, nil, "string.ToUpper")
		r.Type = ir.String
	case "ToLower":
		c.checkArgTypes(ex.Args, args, nil, "string.ToLower")
		r.Type = ir.String
	case "Split":
		c.checkArgTypes(ex.Args, args, []ir.Param{{Name: "sep", Type: ir.String}}, "string.Split")
		r.Type = ir.NewList(ir.String)
	default:
		c.addError(ex.Span, "type 'string' has no method '%s'", name)
		r.Type = ir.Invalid
	}
	return r
}
