package compiler

import (
	"fmt"

	"github.com/marshlang/marsh/internal/bytecode"
	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/token"
)

type local struct {
	name   string
	depth  int
	isCell bool
}

type loopCtx struct {
	breakPatches    []int
	continueTarget  int
	continuePatches []int
}

// Compiler lowers Typed IR into Marsh bytecode.
type Compiler struct {
	mod       *bytecode.Module
	prog      *ir.Program
	fn        *bytecode.FuncInfo
	locals    []local
	depth     int
	inMethod  bool
	loops     []loopCtx
	captured  map[string]bool
	defers    []ir.Stmt
	inDefer   bool
}

// Compile lowers a typechecked IR program into an executable bytecode module requiring main().
func Compile(prog *ir.Program) (*bytecode.Module, error) {
	return compile(prog, true)
}

// CompileNoMain lowers a typechecked IR program without requiring a main() function.
func CompileNoMain(prog *ir.Program) (*bytecode.Module, error) {
	return compile(prog, false)
}

func compile(prog *ir.Program, requireMain bool) (*bytecode.Module, error) {
	c := &Compiler{
		prog: prog,
		mod: &bytecode.Module{
			FuncIndex:  make(map[string]int),
			ClassIndex: make(map[string]int),
			MainIndex:  -1,
			InitIndex:  -1,
		},
	}

	// Register class metadata and reserve method slots.
	for _, cls := range prog.ClassOrder {
		ci := &bytecode.ClassInfo{
			Name:       cls.Name,
			IsRecord:   cls.IsRecord,
			PrimaryCnt: cls.PrimaryCnt,
			Methods:    make(map[string]int),
		}
		if cls.Base != nil {
			ci.BaseName = cls.Base.Name
		}
		for _, iface := range cls.Interfaces {
			ci.Interfaces = append(ci.Interfaces, iface.Name)
		}
		for _, f := range cls.Fields {
			ci.Fields = append(ci.Fields, f.Name)
		}
		c.mod.ClassIndex[cls.Name] = len(c.mod.Classes)
		c.mod.Classes = append(c.mod.Classes, ci)

		for _, m := range cls.MethodList {
			if m.IsAbstract || m.IsExtern {
				continue
			}
			fullName := cls.Name + "." + m.Name
			idx := len(c.mod.Functions)
			arity := len(m.Params)
			if !m.IsStatic {
				arity++ // +1 for implicit `this`
			}
			fi := &bytecode.FuncInfo{
				Name:  fullName,
				Arity: arity,
			}
			c.mod.Functions = append(c.mod.Functions, fi)
			c.mod.FuncIndex[fullName] = idx
			ci.Methods[m.Name] = idx
		}
	}

	// Reserve top-level function slots.
	for _, fn := range prog.FuncOrder {
		idx := len(c.mod.Functions)
		fi := &bytecode.FuncInfo{
			Name:       fn.Name,
			Arity:      len(fn.Params),
			IsTest:     fn.IsTest,
			TestName:   fn.TestName,
			IsSkip:     fn.IsSkip,
			SkipReason: fn.SkipReason,
		}
		c.mod.Functions = append(c.mod.Functions, fi)
		c.mod.FuncIndex[fn.Name] = idx
		if fn.Name == "main" {
			c.mod.MainIndex = idx
		}
	}

	// Compile class methods.
	for _, cls := range prog.ClassOrder {
		ci := c.mod.Classes[c.mod.ClassIndex[cls.Name]]
		for _, m := range cls.MethodList {
			if m.IsAbstract || m.IsExtern || m.Body == nil {
				continue
			}
			fi := c.mod.Functions[ci.Methods[m.Name]]
			c.compileMethod(fi, m)
		}
	}

	// Compile top-level functions.
	for _, fn := range prog.FuncOrder {
		fi := c.mod.Functions[c.mod.FuncIndex[fn.Name]]
		c.compileFunc(fi, fn)
	}

	// Compile static field initializers if any exist.
	c.compileStaticInits(prog)

	if requireMain && c.mod.MainIndex == -1 {
		return nil, fmt.Errorf("compile error: missing 'main' function")
	}

	return c.mod, nil
}

func (c *Compiler) compileMethod(fi *bytecode.FuncInfo, m *ir.Method) {
	c.fn = fi
	c.locals = nil
	c.depth = 0
	c.inMethod = true
	c.loops = nil
	c.defers = nil
	c.captured = collectCapturedNames(m.Body, nil)

	if !m.IsStatic {
		c.addLocal("this")
	}
	for _, p := range m.Params {
		slot := c.addLocal(p.Name)
		if c.captured[p.Name] {
			c.locals[slot].isCell = true
			fi.Emit(bytecode.OpLoadLocal, slot, 0, 0)
			fi.Emit(bytecode.OpNewCell, 0, 0, 0)
			fi.Emit(bytecode.OpStoreLocal, slot, 0, 0)
		}
	}
	c.compileBlock(m.Body)
	c.emitDefers(0)
	fi.Emit(bytecode.OpNull, 0, 0, 0)
	fi.Emit(bytecode.OpReturn, 0, 0, 0)
	fi.LocalCount = len(c.locals)
}

func (c *Compiler) compileFunc(fi *bytecode.FuncInfo, fn *ir.Func) {
	c.fn = fi
	c.locals = nil
	c.depth = 0
	c.inMethod = false
	c.loops = nil
	c.defers = nil
	c.captured = collectCapturedNames(fn.Body, nil)

	for _, p := range fn.Params {
		slot := c.addLocal(p.Name)
		if c.captured[p.Name] {
			c.locals[slot].isCell = true
			fi.Emit(bytecode.OpLoadLocal, slot, 0, 0)
			fi.Emit(bytecode.OpNewCell, 0, 0, 0)
			fi.Emit(bytecode.OpStoreLocal, slot, 0, 0)
		}
	}
	c.compileBlock(fn.Body)
	c.emitDefers(0)
	fi.Emit(bytecode.OpNull, 0, 0, 0)
	fi.Emit(bytecode.OpReturn, 0, 0, 0)
	fi.LocalCount = len(c.locals)
}

func (c *Compiler) addLocal(name string) int {
	slot := len(c.locals)
	c.locals = append(c.locals, local{name: name, depth: c.depth})
	return slot
}

func (c *Compiler) resolveLocal(name string) (int, bool) {
	for i := len(c.locals) - 1; i >= 0; i-- {
		if c.locals[i].name == name {
			return i, true
		}
	}
	return -1, false
}

func (c *Compiler) beginScope() { c.depth++ }

func (c *Compiler) endScope() {
	c.depth--
	// Keep slots allocated so LocalCount covers peak usage, just hide names from later scopes.
	for i := len(c.locals) - 1; i >= 0 && c.locals[i].depth > c.depth; i-- {
		c.locals[i].name = ""
	}
}

func (c *Compiler) compileBlock(b *ir.Block) {
	c.beginScope()
	for _, st := range b.Stmts {
		c.compileStmt(st)
	}
	c.endScope()
}

func (c *Compiler) compileStmt(s ir.Stmt) {
	switch st := s.(type) {
	case *ir.Block:
		c.compileBlock(st)
	case *ir.VarDecl:
		if len(st.Names) > 0 {
			tmpSlot := c.addLocal("")
			c.compileExpr(st.Init)
			c.fn.Emit(bytecode.OpStoreLocal, tmpSlot, 0, st.Span.Line)
			for i, name := range st.Names {
				if name == "_" {
					continue
				}
				c.fn.Emit(bytecode.OpLoadLocal, tmpSlot, 0, st.Span.Line)
				idxConst := c.fn.AddConst(bytecode.IntValue(int64(i)))
				c.fn.Emit(bytecode.OpConst, idxConst, 0, st.Span.Line)
				c.fn.Emit(bytecode.OpGetIndex, 0, 0, st.Span.Line)
				slot := c.addLocal(name)
				if c.captured[name] {
					c.locals[slot].isCell = true
					c.fn.Emit(bytecode.OpNewCell, 0, 0, st.Span.Line)
				}
				c.fn.Emit(bytecode.OpStoreLocal, slot, 0, st.Span.Line)
			}
			return
		}
		if st.Init != nil {
			c.compileExpr(st.Init)
		} else {
			c.fn.Emit(bytecode.OpNull, 0, 0, st.Span.Line)
		}
		slot := c.addLocal(st.Name)
		if c.captured[st.Name] {
			c.locals[slot].isCell = true
			c.fn.Emit(bytecode.OpNewCell, 0, 0, st.Span.Line)
		}
		c.fn.Emit(bytecode.OpStoreLocal, slot, 0, st.Span.Line)
	case *ir.Assign:
		c.compileAssign(st)
	case *ir.ExprStmt:
		c.compileExpr(st.Expr)
		c.fn.Emit(bytecode.OpPop, 0, 0, st.Span.Line)
	case *ir.If:
		c.compileExpr(st.Cond)
		jumpElse := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, st.Span.Line)
		c.compileBlock(st.Then)
		if st.Else != nil {
			jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, st.Span.Line)
			c.fn.Code[jumpElse].A = len(c.fn.Code)
			c.compileStmt(st.Else)
			c.fn.Code[jumpEnd].A = len(c.fn.Code)
		} else {
			c.fn.Code[jumpElse].A = len(c.fn.Code)
		}
	case *ir.While:
		start := len(c.fn.Code)
		c.loops = append(c.loops, loopCtx{continueTarget: start})
		c.compileExpr(st.Cond)
		jumpEnd := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, st.Span.Line)
		c.compileBlock(st.Body)
		c.fn.Emit(bytecode.OpJump, start, 0, st.Span.Line)
		end := len(c.fn.Code)
		c.fn.Code[jumpEnd].A = end
		loop := c.loops[len(c.loops)-1]
		c.loops = c.loops[:len(c.loops)-1]
		for _, p := range loop.breakPatches {
			c.fn.Code[p].A = end
		}
	case *ir.For:
		c.beginScope()
		if st.Init != nil {
			c.compileStmt(st.Init)
		}
		condPos := len(c.fn.Code)
		jumpEnd := -1
		if st.Cond != nil {
			c.compileExpr(st.Cond)
			jumpEnd = c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, st.Span.Line)
		}
		c.loops = append(c.loops, loopCtx{continueTarget: -1})
		c.compileBlock(st.Body)
		postPos := len(c.fn.Code)
		if st.Post != nil {
			c.compileStmt(st.Post)
		}
		c.fn.Emit(bytecode.OpJump, condPos, 0, st.Span.Line)
		end := len(c.fn.Code)
		if jumpEnd != -1 {
			c.fn.Code[jumpEnd].A = end
		}
		loop := c.loops[len(c.loops)-1]
		c.loops = c.loops[:len(c.loops)-1]
		for _, p := range loop.breakPatches {
			c.fn.Code[p].A = end
		}
		for _, p := range loop.continuePatches {
			c.fn.Code[p].A = postPos
		}
		c.endScope()
	case *ir.ForEach:
		line := st.Span.Line
		c.beginScope()
		if st.RangeStart != nil && st.RangeEnd != nil {
			idxSlot := c.addLocal(st.Name)
			c.compileExpr(st.RangeStart)
			c.fn.Emit(bytecode.OpStoreLocal, idxSlot, 0, line)

			endSlot := c.addLocal("")
			c.compileExpr(st.RangeEnd)
			c.fn.Emit(bytecode.OpStoreLocal, endSlot, 0, line)

			condPos := len(c.fn.Code)
			c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
			c.fn.Emit(bytecode.OpLoadLocal, endSlot, 0, line)
			c.fn.Emit(bytecode.OpLt, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)

			c.loops = append(c.loops, loopCtx{continueTarget: -1})
			c.compileBlock(st.Body)

			postPos := len(c.fn.Code)
			oneIdx := c.fn.AddConst(bytecode.IntValue(1))
			c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
			c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
			c.fn.Emit(bytecode.OpAdd, 0, 0, line)
			c.fn.Emit(bytecode.OpStoreLocal, idxSlot, 0, line)
			c.fn.Emit(bytecode.OpJump, condPos, 0, line)

			end := len(c.fn.Code)
			c.fn.Code[jumpEnd].A = end
			loop := c.loops[len(c.loops)-1]
			c.loops = c.loops[:len(c.loops)-1]
			for _, p := range loop.breakPatches {
				c.fn.Code[p].A = end
			}
			for _, p := range loop.continuePatches {
				c.fn.Code[p].A = postPos
			}
			c.endScope()
			return
		}
		if st.UseIterator {
			itSlot := c.addLocal("")
			c.compileExpr(st.Iterable)
			iterIdx := c.fn.AddConst(bytecode.StringValue("Iter"))
			c.fn.Emit(bytecode.OpCallMethod, iterIdx, 1, line)
			c.fn.Emit(bytecode.OpStoreLocal, itSlot, 0, line)

			condPos := len(c.fn.Code)
			elemSlot := c.addLocal(st.Name)
			nextIdx := c.fn.AddConst(bytecode.StringValue("Next"))
			c.fn.Emit(bytecode.OpLoadLocal, itSlot, 0, line)
			c.fn.Emit(bytecode.OpCallMethod, nextIdx, 1, line)
			c.fn.Emit(bytecode.OpStoreLocal, elemSlot, 0, line)

			c.fn.Emit(bytecode.OpLoadLocal, elemSlot, 0, line)
			c.fn.Emit(bytecode.OpNull, 0, 0, line)
			c.fn.Emit(bytecode.OpEq, 0, 0, line)
			jumpBody := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
			c.fn.Code[jumpBody].A = len(c.fn.Code)

			c.loops = append(c.loops, loopCtx{continueTarget: condPos})
			c.compileBlock(st.Body)
			c.fn.Emit(bytecode.OpJump, condPos, 0, line)

			end := len(c.fn.Code)
			c.fn.Code[jumpEnd].A = end
			loop := c.loops[len(c.loops)-1]
			c.loops = c.loops[:len(c.loops)-1]
			for _, p := range loop.breakPatches {
				c.fn.Code[p].A = end
			}
			c.endScope()
			return
		}
		if st.Iterable.ExprType().Kind == ir.TypeChan {
			condPos := len(c.fn.Code)
			elemSlot := c.addLocal(st.Name)
			recvIdx := c.fn.AddConst(bytecode.StringValue("__chan_Recv"))
			c.compileExpr(st.Iterable)
			c.fn.Emit(bytecode.OpCallNative, recvIdx, 1, line)
			c.fn.Emit(bytecode.OpStoreLocal, elemSlot, 0, line)

			c.fn.Emit(bytecode.OpLoadLocal, elemSlot, 0, line)
			c.fn.Emit(bytecode.OpNull, 0, 0, line)
			c.fn.Emit(bytecode.OpEq, 0, 0, line)
			jumpBody := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
			c.fn.Code[jumpBody].A = len(c.fn.Code)

			c.loops = append(c.loops, loopCtx{continueTarget: condPos})
			c.compileBlock(st.Body)
			c.fn.Emit(bytecode.OpJump, condPos, 0, line)

			end := len(c.fn.Code)
			c.fn.Code[jumpEnd].A = end
			loop := c.loops[len(c.loops)-1]
			c.loops = c.loops[:len(c.loops)-1]
			for _, p := range loop.breakPatches {
				c.fn.Code[p].A = end
			}
			c.endScope()
			return
		}
		iterSlot := c.addLocal("")
		c.compileExpr(st.Iterable)
		if st.Iterable.ExprType().Kind == ir.TypeMap {
			keysIdx := c.fn.AddConst(bytecode.StringValue("__map_Keys"))
			c.fn.Emit(bytecode.OpCallNative, keysIdx, 1, line)
		}
		c.fn.Emit(bytecode.OpStoreLocal, iterSlot, 0, line)

		idxSlot := c.addLocal("")
		zeroIdx := c.fn.AddConst(bytecode.IntValue(0))
		c.fn.Emit(bytecode.OpConst, zeroIdx, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, idxSlot, 0, line)

		lenSlot := c.addLocal("")
		lenFnIdx := c.fn.AddConst(bytecode.StringValue("len"))
		c.fn.Emit(bytecode.OpLoadLocal, iterSlot, 0, line)
		c.fn.Emit(bytecode.OpCallNative, lenFnIdx, 1, line)
		c.fn.Emit(bytecode.OpStoreLocal, lenSlot, 0, line)

		condPos := len(c.fn.Code)
		c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, lenSlot, 0, line)
		c.fn.Emit(bytecode.OpLt, 0, 0, line)
		jumpEnd := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)

		elemSlot := c.addLocal(st.Name)
		c.fn.Emit(bytecode.OpLoadLocal, iterSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpGetIndex, 0, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, elemSlot, 0, line)

		c.loops = append(c.loops, loopCtx{continueTarget: -1})
		c.compileBlock(st.Body)

		postPos := len(c.fn.Code)
		oneIdx := c.fn.AddConst(bytecode.IntValue(1))
		c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
		c.fn.Emit(bytecode.OpAdd, 0, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpJump, condPos, 0, line)

		end := len(c.fn.Code)
		c.fn.Code[jumpEnd].A = end
		loop := c.loops[len(c.loops)-1]
		c.loops = c.loops[:len(c.loops)-1]
		for _, p := range loop.breakPatches {
			c.fn.Code[p].A = end
		}
		for _, p := range loop.continuePatches {
			c.fn.Code[p].A = postPos
		}
		c.endScope()
	case *ir.Return:
		if len(c.defers) > 0 && !c.inDefer {
			if st.Value != nil {
				retSlot := c.addLocal("")
				c.compileExpr(st.Value)
				c.fn.Emit(bytecode.OpStoreLocal, retSlot, 0, st.Span.Line)
				c.emitDefers(st.Span.Line)
				c.fn.Emit(bytecode.OpLoadLocal, retSlot, 0, st.Span.Line)
			} else {
				c.emitDefers(st.Span.Line)
				c.fn.Emit(bytecode.OpNull, 0, 0, st.Span.Line)
			}
			c.fn.Emit(bytecode.OpReturn, 0, 0, st.Span.Line)
			return
		}
		if st.Value != nil {
			c.compileExpr(st.Value)
		} else {
			c.fn.Emit(bytecode.OpNull, 0, 0, st.Span.Line)
		}
		c.fn.Emit(bytecode.OpReturn, 0, 0, st.Span.Line)
	case *ir.Fail:
		if len(c.defers) > 0 && !c.inDefer {
			errSlot := c.addLocal("")
			c.compileExpr(st.Value)
			c.fn.Emit(bytecode.OpStoreLocal, errSlot, 0, st.Span.Line)
			c.emitDefers(st.Span.Line)
			c.fn.Emit(bytecode.OpLoadLocal, errSlot, 0, st.Span.Line)
			c.fn.Emit(bytecode.OpFail, 0, 0, st.Span.Line)
			return
		}
		c.compileExpr(st.Value)
		c.fn.Emit(bytecode.OpFail, 0, 0, st.Span.Line)
	case *ir.Defer:
		if st.Stmt != nil {
			c.defers = append(c.defers, st.Stmt)
		}
	case *ir.Break:
		if len(c.loops) > 0 {
			patch := c.fn.Emit(bytecode.OpJump, 0, 0, st.Span.Line)
			c.loops[len(c.loops)-1].breakPatches = append(c.loops[len(c.loops)-1].breakPatches, patch)
		}
	case *ir.Continue:
		if len(c.loops) > 0 {
			loop := &c.loops[len(c.loops)-1]
			if loop.continueTarget >= 0 {
				c.fn.Emit(bytecode.OpJump, loop.continueTarget, 0, st.Span.Line)
			} else {
				patch := c.fn.Emit(bytecode.OpJump, 0, 0, st.Span.Line)
				loop.continuePatches = append(loop.continuePatches, patch)
			}
		}
	}
}

func (c *Compiler) compileCompoundOp(op token.Type, line int) {
	switch op {
	case token.PLUS_EQ:
		c.fn.Emit(bytecode.OpAdd, 0, 0, line)
	case token.MINUS_EQ:
		c.fn.Emit(bytecode.OpSub, 0, 0, line)
	case token.STAR_EQ:
		c.fn.Emit(bytecode.OpMul, 0, 0, line)
	case token.SLASH_EQ:
		c.fn.Emit(bytecode.OpDiv, 0, 0, line)
	case token.PERCENT_EQ:
		c.fn.Emit(bytecode.OpMod, 0, 0, line)
	}
}

func (c *Compiler) compileAssign(st *ir.Assign) {
	line := st.Span.Line
	switch tgt := st.Target.(type) {
	case *ir.VarRef:
		slot, ok := c.resolveLocal(tgt.Name)
		if !ok {
			return
		}
		if c.locals[slot].isCell {
			c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
			if st.Op == token.ASSIGN {
				c.compileExpr(st.Value)
			} else {
				c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
				c.fn.Emit(bytecode.OpGetCell, 0, 0, line)
				c.compileExpr(st.Value)
				c.compileCompoundOp(st.Op, line)
			}
			c.fn.Emit(bytecode.OpSetCell, 0, 0, line)
			return
		}
		if st.Op == token.ASSIGN {
			c.compileExpr(st.Value)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
			c.compileExpr(st.Value)
			c.compileCompoundOp(st.Op, line)
		}
		c.fn.Emit(bytecode.OpStoreLocal, slot, 0, line)
	case *ir.StaticFieldRef:
		keyIdx := c.fn.AddConst(bytecode.StringValue(tgt.Owner + "." + tgt.Name))
		if st.Op == token.ASSIGN {
			c.compileExpr(st.Value)
		} else {
			c.fn.Emit(bytecode.OpGetStatic, keyIdx, 0, line)
			c.compileExpr(st.Value)
			c.compileCompoundOp(st.Op, line)
		}
		c.fn.Emit(bytecode.OpSetStatic, keyIdx, 0, line)
	case *ir.FieldRef:
		if tgt.Object != nil {
			c.compileExpr(tgt.Object)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, 0, 0, line) // implicit `this`
		}
		nameIdx := c.fn.AddConst(bytecode.StringValue(tgt.Name))
		if st.Op == token.ASSIGN {
			c.compileExpr(st.Value)
		} else {
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.fn.Emit(bytecode.OpGetField, nameIdx, 0, line)
			c.compileExpr(st.Value)
			c.compileCompoundOp(st.Op, line)
		}
		c.fn.Emit(bytecode.OpSetField, nameIdx, 0, line)
	case *ir.Index:
		c.compileExpr(tgt.Object)
		c.compileExpr(tgt.Index)
		c.compileExpr(st.Value)
		c.fn.Emit(bytecode.OpSetIndex, 0, 0, line)
	}
}

func (c *Compiler) compileExpr(e ir.Expr) {
	line := e.GetSpan().Line
	switch ex := e.(type) {
	case *ir.IntLit:
		idx := c.fn.AddConst(bytecode.IntValue(ex.Value))
		c.fn.Emit(bytecode.OpConst, idx, 0, line)
	case *ir.FloatLit:
		idx := c.fn.AddConst(bytecode.FloatValue(ex.Value))
		c.fn.Emit(bytecode.OpConst, idx, 0, line)
	case *ir.StringLit:
		idx := c.fn.AddConst(bytecode.StringValue(ex.Value))
		c.fn.Emit(bytecode.OpConst, idx, 0, line)
	case *ir.CharLit:
		idx := c.fn.AddConst(bytecode.CharValue(ex.Value))
		c.fn.Emit(bytecode.OpConst, idx, 0, line)
	case *ir.BoolLit:
		if ex.Value {
			c.fn.Emit(bytecode.OpTrue, 0, 0, line)
		} else {
			c.fn.Emit(bytecode.OpFalse, 0, 0, line)
		}
	case *ir.NullLit:
		c.fn.Emit(bytecode.OpNull, 0, 0, line)
	case *ir.ThisExpr:
		c.fn.Emit(bytecode.OpLoadLocal, 0, 0, line)
	case *ir.VarRef:
		slot, _ := c.resolveLocal(ex.Name)
		c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
		if slot >= 0 && slot < len(c.locals) && c.locals[slot].isCell {
			c.fn.Emit(bytecode.OpGetCell, 0, 0, line)
		}
	case *ir.StaticFieldRef:
		keyIdx := c.fn.AddConst(bytecode.StringValue(ex.Owner + "." + ex.Name))
		c.fn.Emit(bytecode.OpGetStatic, keyIdx, 0, line)
	case *ir.FieldRef:
		if ex.Object != nil {
			c.compileExpr(ex.Object)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, 0, 0, line) // implicit `this`
		}
		nameIdx := c.fn.AddConst(bytecode.StringValue(ex.Name))
		if ex.Safe {
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.fn.Emit(bytecode.OpNull, 0, 0, line)
			c.fn.Emit(bytecode.OpEq, 0, 0, line)
			jumpAccess := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
			c.fn.Code[jumpAccess].A = len(c.fn.Code)
			c.fn.Emit(bytecode.OpGetField, nameIdx, 0, line)
			c.fn.Code[jumpEnd].A = len(c.fn.Code)
			return
		}
		c.fn.Emit(bytecode.OpGetField, nameIdx, 0, line)
	case *ir.EnumVariant:
		idx := c.fn.AddConst(bytecode.EnumValue(ex.EnumName, ex.Variant, ex.Ordinal))
		c.fn.Emit(bytecode.OpConst, idx, 0, line)
	case *ir.InterpString:
		if len(ex.Parts) == 0 {
			idx := c.fn.AddConst(bytecode.StringValue(""))
			c.fn.Emit(bytecode.OpConst, idx, 0, line)
			return
		}
		for i, part := range ex.Parts {
			if part.IsExpr {
				c.compileExpr(part.Expr)
			} else {
				idx := c.fn.AddConst(bytecode.StringValue(part.Text))
				c.fn.Emit(bytecode.OpConst, idx, 0, line)
			}
			if i > 0 {
				c.fn.Emit(bytecode.OpConcat, 0, 0, line)
			}
		}
	case *ir.TupleLit:
		for _, el := range ex.Elements {
			c.compileExpr(el)
		}
		c.fn.Emit(bytecode.OpNewTuple, len(ex.Elements), 0, line)
	case *ir.ListLit:
		for _, el := range ex.Elements {
			c.compileExpr(el)
		}
		c.fn.Emit(bytecode.OpNewList, len(ex.Elements), 0, line)
	case *ir.MapLit:
		for _, ent := range ex.Entries {
			c.compileExpr(ent.Key)
			c.compileExpr(ent.Value)
		}
		c.fn.Emit(bytecode.OpNewMap, len(ex.Entries), 0, line)
	case *ir.Unary:
		c.compileExpr(ex.Expr)
		switch ex.Op {
		case token.MINUS:
			c.fn.Emit(bytecode.OpNeg, 0, 0, line)
		case token.BANG:
			c.fn.Emit(bytecode.OpNot, 0, 0, line)
		}
	case *ir.IncDec:
		c.compileIncDec(ex)
	case *ir.Binary:
		if ex.Op == token.AND {
			c.compileExpr(ex.Left)
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
			c.fn.Emit(bytecode.OpPop, 0, 0, line)
			c.compileExpr(ex.Right)
			c.fn.Code[jumpEnd].A = len(c.fn.Code)
			return
		}
		if ex.Op == token.OR_OP {
			c.compileExpr(ex.Left)
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			jumpRight := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
			c.fn.Code[jumpRight].A = len(c.fn.Code)
			c.fn.Emit(bytecode.OpPop, 0, 0, line)
			c.compileExpr(ex.Right)
			c.fn.Code[jumpEnd].A = len(c.fn.Code)
			return
		}
		if ex.Op == token.COALESCE {
			c.compileExpr(ex.Left)
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.fn.Emit(bytecode.OpNull, 0, 0, line)
			c.fn.Emit(bytecode.OpEq, 0, 0, line)
			jumpEnd := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
			c.fn.Emit(bytecode.OpPop, 0, 0, line)
			c.compileExpr(ex.Right)
			c.fn.Code[jumpEnd].A = len(c.fn.Code)
			return
		}
		c.compileExpr(ex.Left)
		c.compileExpr(ex.Right)
		switch ex.Op {
		case token.PLUS:
			if ex.ExprType().Kind == ir.TypeString {
				c.fn.Emit(bytecode.OpConcat, 0, 0, line)
			} else {
				c.fn.Emit(bytecode.OpAdd, 0, 0, line)
			}
		case token.MINUS:
			c.fn.Emit(bytecode.OpSub, 0, 0, line)
		case token.STAR:
			c.fn.Emit(bytecode.OpMul, 0, 0, line)
		case token.SLASH:
			c.fn.Emit(bytecode.OpDiv, 0, 0, line)
		case token.PERCENT:
			c.fn.Emit(bytecode.OpMod, 0, 0, line)
		case token.EQ:
			c.fn.Emit(bytecode.OpEq, 0, 0, line)
		case token.NEQ:
			c.fn.Emit(bytecode.OpNeq, 0, 0, line)
		case token.LT:
			c.fn.Emit(bytecode.OpLt, 0, 0, line)
		case token.LTE:
			c.fn.Emit(bytecode.OpLte, 0, 0, line)
		case token.GT:
			c.fn.Emit(bytecode.OpGt, 0, 0, line)
		case token.GTE:
			c.fn.Emit(bytecode.OpGte, 0, 0, line)
		}
	case *ir.Call:
		if ex.Indirect {
			c.compileExpr(ex.Callee)
			for _, a := range ex.Args {
				c.compileExpr(a)
			}
			c.fn.Emit(bytecode.OpCallIndirect, len(ex.Args), 0, line)
			return
		}
		if ex.IsNative {
			argc := len(ex.Args)
			if ex.Receiver != nil {
				c.compileExpr(ex.Receiver)
				if ex.Safe {
					c.fn.Emit(bytecode.OpDup, 0, 0, line)
					c.fn.Emit(bytecode.OpNull, 0, 0, line)
					c.fn.Emit(bytecode.OpEq, 0, 0, line)
					jumpCall := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
					jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
					c.fn.Code[jumpCall].A = len(c.fn.Code)
					for _, a := range ex.Args {
						c.compileExpr(a)
					}
					nameIdx := c.fn.AddConst(bytecode.StringValue(ex.FuncName))
					c.fn.Emit(bytecode.OpCallNative, nameIdx, len(ex.Args)+1, line)
					c.fn.Code[jumpEnd].A = len(c.fn.Code)
					return
				}
				argc++
			}
			for _, a := range ex.Args {
				c.compileExpr(a)
			}
			nameIdx := c.fn.AddConst(bytecode.StringValue(ex.FuncName))
			c.fn.Emit(bytecode.OpCallNative, nameIdx, argc, line)
			return
		}
		if ex.Receiver != nil {
			c.compileExpr(ex.Receiver)
			if ex.Safe {
				c.fn.Emit(bytecode.OpDup, 0, 0, line)
				c.fn.Emit(bytecode.OpNull, 0, 0, line)
				c.fn.Emit(bytecode.OpEq, 0, 0, line)
				jumpCall := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
				jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
				c.fn.Code[jumpCall].A = len(c.fn.Code)
				for _, a := range ex.Args {
					c.compileExpr(a)
				}
				nameIdx := c.fn.AddConst(bytecode.StringValue(ex.Method))
				c.fn.Emit(bytecode.OpCallMethod, nameIdx, len(ex.Args)+1, line)
				c.fn.Code[jumpEnd].A = len(c.fn.Code)
				return
			}
			for _, a := range ex.Args {
				c.compileExpr(a)
			}
			if ex.BaseClass != "" {
				fnIdx := c.mod.FuncIndex[ex.BaseClass+"."+ex.Method]
				c.fn.Emit(bytecode.OpCall, fnIdx, len(ex.Args)+1, line)
				return
			}
			nameIdx := c.fn.AddConst(bytecode.StringValue(ex.Method))
			c.fn.Emit(bytecode.OpCallMethod, nameIdx, len(ex.Args)+1, line)
			return
		}
		for _, a := range ex.Args {
			c.compileExpr(a)
		}
		fnIdx := c.mod.FuncIndex[ex.FuncName]
		c.fn.Emit(bytecode.OpCall, fnIdx, len(ex.Args), line)
	case *ir.New:
		if ex.ClassName == "Chan" {
			if len(ex.Args) == 1 {
				c.compileExpr(ex.Args[0])
			} else {
				zeroIdx := c.fn.AddConst(bytecode.IntValue(0))
				c.fn.Emit(bytecode.OpConst, zeroIdx, 0, line)
			}
			c.fn.Emit(bytecode.OpNewChan, 0, 0, line)
			return
		}
		for _, a := range ex.Args {
			c.compileExpr(a)
		}
		clsIdx := c.mod.ClassIndex[ex.ClassName]
		c.fn.Emit(bytecode.OpNewObj, clsIdx, len(ex.Args), line)
		c.emitBaseConstructorArgs(ex.ClassName, line)
		c.emitFieldInitializers(ex.ClassName, line)
	case *ir.Index:
		c.compileExpr(ex.Object)
		c.compileExpr(ex.Index)
		c.fn.Emit(bytecode.OpGetIndex, 0, 0, line)
	case *ir.Slice:
		c.compileExpr(ex.Object)
		if ex.Start != nil {
			c.compileExpr(ex.Start)
		} else {
			c.fn.Emit(bytecode.OpNull, 0, 0, line)
		}
		if ex.End != nil {
			c.compileExpr(ex.End)
		} else {
			c.fn.Emit(bytecode.OpNull, 0, 0, line)
		}
		c.fn.Emit(bytecode.OpSlice, 0, 0, line)
	case *ir.Propagate:
		c.compileExpr(ex.Expr)
		if len(c.defers) > 0 && !c.inDefer {
			jumpOk := c.fn.Emit(bytecode.OpJumpIfOk, 0, 0, line)
			errSlot := c.addLocal("")
			c.fn.Emit(bytecode.OpStoreLocal, errSlot, 0, line)
			c.emitDefers(line)
			c.fn.Emit(bytecode.OpLoadLocal, errSlot, 0, line)
			c.fn.Emit(bytecode.OpFail, 0, 0, line)
			c.fn.Code[jumpOk].A = len(c.fn.Code)
			return
		}
		c.fn.Emit(bytecode.OpPropagate, 0, 0, line)
	case *ir.Ternary:
		c.compileExpr(ex.Cond)
		jumpElse := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, line)
		c.compileExpr(ex.Then)
		jumpEnd := c.fn.Emit(bytecode.OpJump, 0, 0, line)
		c.fn.Code[jumpElse].A = len(c.fn.Code)
		c.compileExpr(ex.Else)
		c.fn.Code[jumpEnd].A = len(c.fn.Code)
	case *ir.Or:
		c.compileExpr(ex.Expr)
		jumpOk := c.fn.Emit(bytecode.OpJumpIfOk, 0, 0, line)
		if ex.Fallback != nil {
			c.fn.Emit(bytecode.OpPop, 0, 0, line) // discard error
			c.compileExpr(ex.Fallback)
		} else if ex.Handler != nil {
			c.beginScope()
			errSlot := c.addLocal(ex.ErrName)
			c.fn.Emit(bytecode.OpStoreLocal, errSlot, 0, line)
			c.compileBlock(ex.Handler)
			c.fn.Emit(bytecode.OpNull, 0, 0, line) // value if handler falls through
			c.endScope()
		}
		c.fn.Code[jumpOk].A = len(c.fn.Code)
	case *ir.Match:
		subjSlot := c.addLocal("")
		c.compileExpr(ex.Subject)
		c.fn.Emit(bytecode.OpStoreLocal, subjSlot, 0, line)
		var endJumps []int
		for _, arm := range ex.Arms {
			var failJumps []int
			if !arm.IsWildcard {
				var matchJumps []int
				for i, pat := range arm.Patterns {
					c.fn.Emit(bytecode.OpLoadLocal, subjSlot, 0, arm.Span.Line)
					c.compileExpr(pat)
					c.fn.Emit(bytecode.OpEq, 0, 0, arm.Span.Line)
					if i < len(arm.Patterns)-1 {
						// If false, continue checking next pattern; if true, jump to guard/body.
						skipJump := c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, arm.Span.Line)
						matchJumps = append(matchJumps, c.fn.Emit(bytecode.OpJump, 0, 0, arm.Span.Line))
						c.fn.Code[skipJump].A = len(c.fn.Code)
					} else {
						failJumps = append(failJumps, c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, arm.Span.Line))
					}
				}
				matchedAt := len(c.fn.Code)
				for _, j := range matchJumps {
					c.fn.Code[j].A = matchedAt
				}
			}
			if arm.Guard != nil {
				c.compileExpr(arm.Guard)
				failJumps = append(failJumps, c.fn.Emit(bytecode.OpJumpIfFalse, 0, 0, arm.Span.Line))
			}
			if arm.Block != nil {
				c.compileBlock(arm.Block)
				c.fn.Emit(bytecode.OpNull, 0, 0, arm.Span.Line)
			} else if arm.Expr != nil {
				c.compileExpr(arm.Expr)
			} else {
				c.fn.Emit(bytecode.OpNull, 0, 0, arm.Span.Line)
			}
			endJumps = append(endJumps, c.fn.Emit(bytecode.OpJump, 0, 0, arm.Span.Line))
			nextAt := len(c.fn.Code)
			for _, j := range failJumps {
				c.fn.Code[j].A = nextAt
			}
		}
		// Fallback value if no arm matched.
		c.fn.Emit(bytecode.OpNull, 0, 0, line)
		end := len(c.fn.Code)
		for _, j := range endJumps {
			c.fn.Code[j].A = end
		}
	case *ir.Lambda:
		c.compileLambda(ex)
	case *ir.Spawn:
		c.compileSpawn(ex)
	case *ir.IsCheck:
		c.compileExpr(ex.Expr)
		if ex.BindName != "" {
			slot := c.addLocal(ex.BindName)
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.fn.Emit(bytecode.OpStoreLocal, slot, 0, line)
		}
		nameIdx := c.fn.AddConst(bytecode.StringValue(ex.TypeName))
		c.fn.Emit(bytecode.OpIsType, nameIdx, 0, line)
	}
}

func (c *Compiler) compileSpawn(ex *ir.Spawn) {
	line := ex.Span.Line
	fnIdx := len(c.mod.Functions)
	spFi := &bytecode.FuncInfo{
		Name:  fmt.Sprintf("<spawn#%d>", fnIdx),
		Arity: len(ex.Captures),
	}
	c.mod.Functions = append(c.mod.Functions, spFi)

	savedFn := c.fn
	savedLocals := c.locals
	savedDepth := c.depth
	savedInMethod := c.inMethod
	savedLoops := c.loops
	savedCaptured := c.captured
	savedDefers := c.defers

	c.fn = spFi
	c.locals = nil
	c.depth = 0
	c.inMethod = false
	c.loops = nil
	c.defers = nil
	c.captured = collectCapturedNames(ex.Body, ex.Expr)

	for _, capName := range ex.Captures {
		slot := c.addLocal(capName)
		c.locals[slot].isCell = true
	}
	if ex.Expr != nil {
		c.compileExpr(ex.Expr)
		spFi.Emit(bytecode.OpReturn, 0, 0, line)
	} else if ex.Body != nil {
		c.compileBlock(ex.Body)
		c.emitDefers(line)
		spFi.Emit(bytecode.OpNull, 0, 0, line)
		spFi.Emit(bytecode.OpReturn, 0, 0, line)
	} else {
		spFi.Emit(bytecode.OpNull, 0, 0, line)
		spFi.Emit(bytecode.OpReturn, 0, 0, line)
	}
	spFi.LocalCount = len(c.locals)

	c.fn = savedFn
	c.locals = savedLocals
	c.depth = savedDepth
	c.inMethod = savedInMethod
	c.loops = savedLoops
	c.captured = savedCaptured
	c.defers = savedDefers

	for _, capName := range ex.Captures {
		slot, _ := c.resolveLocal(capName)
		c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
	}
	c.fn.Emit(bytecode.OpSpawn, fnIdx, len(ex.Captures), line)
}

func (c *Compiler) compileLambda(ex *ir.Lambda) {
	line := ex.Span.Line
	fnIdx := len(c.mod.Functions)
	lamFi := &bytecode.FuncInfo{
		Name:  fmt.Sprintf("<lambda#%d>", fnIdx),
		Arity: len(ex.Params) + len(ex.Captures),
	}
	c.mod.Functions = append(c.mod.Functions, lamFi)

	// Save enclosing compiler state.
	savedFn := c.fn
	savedLocals := c.locals
	savedDepth := c.depth
	savedInMethod := c.inMethod
	savedLoops := c.loops
	savedCaptured := c.captured
	savedDefers := c.defers

	c.fn = lamFi
	c.locals = nil
	c.depth = 0
	c.inMethod = false
	c.loops = nil
	c.defers = nil
	c.captured = collectCapturedNames(ex.Body, ex.Expr)

	for _, capName := range ex.Captures {
		slot := c.addLocal(capName)
		c.locals[slot].isCell = true
	}
	for _, p := range ex.Params {
		slot := c.addLocal(p.Name)
		if c.captured[p.Name] {
			c.locals[slot].isCell = true
			lamFi.Emit(bytecode.OpLoadLocal, slot, 0, line)
			lamFi.Emit(bytecode.OpNewCell, 0, 0, line)
			lamFi.Emit(bytecode.OpStoreLocal, slot, 0, line)
		}
	}
	if ex.Expr != nil {
		c.compileExpr(ex.Expr)
		lamFi.Emit(bytecode.OpReturn, 0, 0, line)
	} else if ex.Body != nil {
		c.compileBlock(ex.Body)
		lamFi.Emit(bytecode.OpNull, 0, 0, line)
		lamFi.Emit(bytecode.OpReturn, 0, 0, line)
	} else {
		lamFi.Emit(bytecode.OpNull, 0, 0, line)
		lamFi.Emit(bytecode.OpReturn, 0, 0, line)
	}
	lamFi.LocalCount = len(c.locals)

	// Restore enclosing compiler state.
	c.fn = savedFn
	c.locals = savedLocals
	c.depth = savedDepth
	c.inMethod = savedInMethod
	c.loops = savedLoops
	c.captured = savedCaptured
	c.defers = savedDefers

	// Push captured cell references onto the enclosing frame's stack, then build the closure.
	for _, capName := range ex.Captures {
		slot, _ := c.resolveLocal(capName)
		c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
	}
	c.fn.Emit(bytecode.OpMakeClosure, fnIdx, len(ex.Captures), line)
}

func (c *Compiler) compileIncDec(ex *ir.IncDec) {
	line := ex.Span.Line
	stepOp := bytecode.OpAdd
	if ex.Op == token.MINUS_MINUS {
		stepOp = bytecode.OpSub
	}
	oneVal := bytecode.IntValue(1)
	if ex.Type.Kind == ir.TypeFloat {
		oneVal = bytecode.FloatValue(1.0)
	}
	oneIdx := c.fn.AddConst(oneVal)

	switch tgt := ex.Target.(type) {
	case *ir.VarRef:
		slot, ok := c.resolveLocal(tgt.Name)
		if !ok {
			return
		}
		if c.locals[slot].isCell {
			oldSlot := c.addLocal("")
			newSlot := c.addLocal("")
			c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
			c.fn.Emit(bytecode.OpGetCell, 0, 0, line)
			c.fn.Emit(bytecode.OpStoreLocal, oldSlot, 0, line)
			c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
			c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
			c.fn.Emit(stepOp, 0, 0, line)
			c.fn.Emit(bytecode.OpStoreLocal, newSlot, 0, line)
			c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
			c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
			c.fn.Emit(bytecode.OpSetCell, 0, 0, line)
			if ex.Prefix {
				c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
			} else {
				c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
			}
			return
		}
		if ex.Prefix {
			c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
			c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
			c.fn.Emit(stepOp, 0, 0, line)
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.fn.Emit(bytecode.OpStoreLocal, slot, 0, line)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, slot, 0, line)
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
			c.fn.Emit(stepOp, 0, 0, line)
			c.fn.Emit(bytecode.OpStoreLocal, slot, 0, line)
		}
	case *ir.StaticFieldRef:
		keyIdx := c.fn.AddConst(bytecode.StringValue(tgt.Owner + "." + tgt.Name))
		oldSlot := c.addLocal("")
		newSlot := c.addLocal("")
		c.fn.Emit(bytecode.OpGetStatic, keyIdx, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, oldSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
		c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
		c.fn.Emit(stepOp, 0, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, newSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
		c.fn.Emit(bytecode.OpSetStatic, keyIdx, 0, line)
		if ex.Prefix {
			c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
		}
	case *ir.FieldRef:
		objSlot := c.addLocal("")
		oldSlot := c.addLocal("")
		newSlot := c.addLocal("")
		if tgt.Object != nil {
			c.compileExpr(tgt.Object)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, 0, 0, line)
		}
		c.fn.Emit(bytecode.OpStoreLocal, objSlot, 0, line)
		nameIdx := c.fn.AddConst(bytecode.StringValue(tgt.Name))
		c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
		c.fn.Emit(bytecode.OpGetField, nameIdx, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, oldSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
		c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
		c.fn.Emit(stepOp, 0, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, newSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
		c.fn.Emit(bytecode.OpSetField, nameIdx, 0, line)
		if ex.Prefix {
			c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
		}
	case *ir.Index:
		objSlot := c.addLocal("")
		idxSlot := c.addLocal("")
		oldSlot := c.addLocal("")
		newSlot := c.addLocal("")
		c.compileExpr(tgt.Object)
		c.fn.Emit(bytecode.OpStoreLocal, objSlot, 0, line)
		c.compileExpr(tgt.Index)
		c.fn.Emit(bytecode.OpStoreLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpGetIndex, 0, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, oldSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
		c.fn.Emit(bytecode.OpConst, oneIdx, 0, line)
		c.fn.Emit(stepOp, 0, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, newSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, idxSlot, 0, line)
		c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
		c.fn.Emit(bytecode.OpSetIndex, 0, 0, line)
		if ex.Prefix {
			c.fn.Emit(bytecode.OpLoadLocal, newSlot, 0, line)
		} else {
			c.fn.Emit(bytecode.OpLoadLocal, oldSlot, 0, line)
		}
	}
}

func (c *Compiler) emitBaseConstructorArgs(className string, line int) {
	cls := c.prog.Classes[className]
	if cls == nil || cls.Base == nil || len(cls.BaseArgs) == 0 {
		return
	}
	objSlot := c.addLocal("")
	c.fn.Emit(bytecode.OpStoreLocal, objSlot, 0, line)

	// Compile base constructor args reading the subclass's primary fields from objSlot.
	savedLocals := c.locals
	for i := 0; i < cls.PrimaryCnt; i++ {
		fName := cls.Fields[i].Name
		tmp := c.addLocal(fName)
		nameIdx := c.fn.AddConst(bytecode.StringValue(fName))
		c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
		c.fn.Emit(bytecode.OpGetField, nameIdx, 0, line)
		c.fn.Emit(bytecode.OpStoreLocal, tmp, 0, line)
	}
	for i, arg := range cls.BaseArgs {
		nameIdx := c.fn.AddConst(bytecode.StringValue(cls.Base.Fields[i].Name))
		c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
		c.compileExpr(arg)
		c.fn.Emit(bytecode.OpSetField, nameIdx, 0, line)
	}
	// Restore local names so the temp primary-param aliases don't shadow caller variables.
	for i := len(savedLocals); i < len(c.locals); i++ {
		c.locals[i].name = ""
	}
	c.fn.Emit(bytecode.OpLoadLocal, objSlot, 0, line)
}

func (c *Compiler) emitDefers(line int) {
	if len(c.defers) == 0 || c.inDefer {
		return
	}
	c.inDefer = true
	saved := c.defers
	for i := len(saved) - 1; i >= 0; i-- {
		c.compileStmt(saved[i])
	}
	c.inDefer = false
}

func (c *Compiler) compileStaticInits(prog *ir.Program) {
	var statics []*ir.Field
	for _, cls := range prog.ClassOrder {
		for _, f := range cls.Fields {
			if f.IsStatic && f.Init != nil {
				statics = append(statics, f)
			}
		}
	}
	if len(statics) == 0 {
		return
	}
	fi := &bytecode.FuncInfo{Name: "<init>", Arity: 0}
	c.mod.InitIndex = len(c.mod.Functions)
	c.mod.Functions = append(c.mod.Functions, fi)

	c.fn = fi
	c.locals = nil
	c.depth = 0
	c.inMethod = false
	c.loops = nil
	c.captured = nil
	for _, f := range statics {
		c.compileExpr(f.Init)
		keyIdx := fi.AddConst(bytecode.StringValue(f.Owner + "." + f.Name))
		fi.Emit(bytecode.OpSetStatic, keyIdx, 0, 0)
	}
	fi.Emit(bytecode.OpNull, 0, 0, 0)
	fi.Emit(bytecode.OpReturn, 0, 0, 0)
	fi.LocalCount = len(c.locals)
}

func (c *Compiler) emitFieldInitializers(className string, line int) {
	cls := c.prog.Classes[className]
	if cls == nil {
		return
	}
	var chain []*ir.Class
	for cur := cls; cur != nil; cur = cur.Base {
		chain = append(chain, cur)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, f := range chain[i].Fields {
			if f.IsStatic || f.Init == nil {
				continue
			}
			c.fn.Emit(bytecode.OpDup, 0, 0, line)
			c.compileExpr(f.Init)
			nameIdx := c.fn.AddConst(bytecode.StringValue(f.Name))
			c.fn.Emit(bytecode.OpSetField, nameIdx, 0, line)
		}
	}
}
