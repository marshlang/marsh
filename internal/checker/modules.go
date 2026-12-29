package checker

import (
	"path/filepath"
	"strings"

	"github.com/marshlang/marsh/internal/ast"
	"github.com/marshlang/marsh/internal/ir"
)

func mangleModule(mod string) string {
	s := strings.TrimSuffix(filepath.ToSlash(mod), ".mr")
	return strings.NewReplacer("/", "_", ".", "_", "-", "_", " ", "_").Replace(s)
}

func (c *Checker) allocateSymbolName(mod, name string, exists func(string) bool) string {
	if !exists(name) {
		return name
	}
	return mangleModule(mod) + "__" + name
}

func (c *Checker) resolveAliasTarget(alias string) (string, bool) {
	if m := c.aliases[c.curModule]; m != nil {
		if target, ok := m[alias]; ok {
			return target, true
		}
	}
	return "", false
}

func (c *Checker) lookupEnumScoped(alias, name string) (*ir.Enum, bool) {
	if alias != "" {
		target, ok := c.resolveAliasTarget(alias)
		if !ok {
			return nil, false
		}
		if en, ok := c.modEnums[target][name]; ok {
			return en, true
		}
		return nil, false
	}
	if en, ok := c.modEnums[c.curModule][name]; ok {
		return en, true
	}
	for _, target := range c.unqualified[c.curModule] {
		if en, ok := c.modEnums[target][name]; ok && en.Visibility == int(ast.VisPublic) {
			return en, true
		}
	}
	if en, ok := c.prog.Enums[name]; ok {
		return en, true
	}
	return nil, false
}

func (c *Checker) lookupClassScoped(alias, name string) (*ir.Class, bool) {
	if alias != "" {
		target, ok := c.resolveAliasTarget(alias)
		if !ok {
			return nil, false
		}
		if cls, ok := c.modClasses[target][name]; ok {
			return cls, true
		}
		return nil, false
	}
	if cls, ok := c.modClasses[c.curModule][name]; ok {
		return cls, true
	}
	for _, target := range c.unqualified[c.curModule] {
		if cls, ok := c.modClasses[target][name]; ok && cls.Visibility == int(ast.VisPublic) {
			return cls, true
		}
	}
	if cls, ok := c.prog.Classes[name]; ok {
		return cls, true
	}
	return nil, false
}

func (c *Checker) lookupInterfaceScoped(alias, name string) (*ir.Interface, bool) {
	if alias != "" {
		target, ok := c.resolveAliasTarget(alias)
		if !ok {
			return nil, false
		}
		if iface, ok := c.modInterfaces[target][name]; ok {
			return iface, true
		}
		return nil, false
	}
	if iface, ok := c.modInterfaces[c.curModule][name]; ok {
		return iface, true
	}
	for _, target := range c.unqualified[c.curModule] {
		if iface, ok := c.modInterfaces[target][name]; ok && iface.Visibility == int(ast.VisPublic) {
			return iface, true
		}
	}
	if iface, ok := c.prog.Interfaces[name]; ok {
		return iface, true
	}
	return nil, false
}

func (c *Checker) lookupFuncScoped(alias, name string) (*ir.Func, bool) {
	if alias != "" {
		target, ok := c.resolveAliasTarget(alias)
		if !ok {
			return nil, false
		}
		if fn, ok := c.modFuncs[target][name]; ok {
			return fn, true
		}
		return nil, false
	}
	if fn, ok := c.modFuncs[c.curModule][name]; ok {
		return fn, true
	}
	for _, target := range c.unqualified[c.curModule] {
		if fn, ok := c.modFuncs[target][name]; ok && fn.Visibility == int(ast.VisPublic) {
			return fn, true
		}
	}
	if fn, ok := c.prog.Functions[name]; ok {
		return fn, true
	}
	return nil, false
}
