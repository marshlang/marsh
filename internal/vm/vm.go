package vm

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
	"sync"
	"time"

	"github.com/marshlang/marsh/internal/bytecode"
)

type frame struct {
	fn     *bytecode.FuncInfo
	pc     int
	locals []bytecode.Value
}

// VM executes compiled Marsh bytecode.
type VM struct {
	mod       *bytecode.Module
	stack     []bytecode.Value
	frames    []frame
	globals   map[string]bytecode.Value
	globalsMu *sync.RWMutex
	initDone  bool
	Stdin     io.Reader
	stdinBuf  *bufio.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	Args      []string
	exited    bool
	exitCode  int
}

// New creates a new VM instance for the given compiled module.
func New(mod *bytecode.Module) *VM {
	return &VM{
		mod:       mod,
		globals:   make(map[string]bytecode.Value),
		globalsMu: &sync.RWMutex{},
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
	}
}

func (v *VM) runtimeError(line int, format string, args ...any) error {
	var b strings.Builder
	fmt.Fprintf(&b, "line %d: runtime error: ", line)
	fmt.Fprintf(&b, format, args...)
	if len(v.frames) > 0 {
		b.WriteString("\nstack trace:")
		for i := len(v.frames) - 1; i >= 0; i-- {
			fr := v.frames[i]
			pc := fr.pc - 1
			if pc < 0 {
				pc = 0
			}
			frLine := 0
			if pc < len(fr.fn.Code) {
				frLine = fr.fn.Code[pc].Line
			}
			fmt.Fprintf(&b, "\n  at %s (line %d)", fr.fn.Name, frLine)
		}
	}
	return errors.New(b.String())
}

func (v *VM) push(val bytecode.Value) {
	v.stack = append(v.stack, val)
}

func (v *VM) pop() bytecode.Value {
	top := v.stack[len(v.stack)-1]
	v.stack = v.stack[:len(v.stack)-1]
	return top
}

func (v *VM) peek() bytecode.Value {
	return v.stack[len(v.stack)-1]
}

// Run executes the module's main function and returns the integer exit code.
func (v *VM) Run() (int, error) {
	return v.RunFunc(v.mod.MainIndex)
}

// RunFunc executes the function at fnIdx and returns its integer exit code (0 for non-int returns).
func (v *VM) RunFunc(fnIdx int) (int, error) {
	if fnIdx < 0 || fnIdx >= len(v.mod.Functions) {
		return 1, fmt.Errorf("runtime error: invalid function index %d", fnIdx)
	}

	// Run static field initializers once before entering main / test function.
	if !v.initDone && v.mod.InitIndex >= 0 && v.mod.InitIndex < len(v.mod.Functions) {
		v.initDone = true
		if _, err := v.RunFunc(v.mod.InitIndex); err != nil {
			return 1, err
		}
		v.stack = v.stack[:0]
	}

	mainFn := v.mod.Functions[fnIdx]
	v.frames = append(v.frames, frame{
		fn:     mainFn,
		locals: make([]bytecode.Value, mainFn.LocalCount),
	})

	ret, err := v.runLoop()
	if err != nil {
		return 1, err
	}
	if v.exited {
		return v.exitCode, nil
	}
	if ret.Kind == bytecode.ValError {
		return 1, fmt.Errorf("returned error: %s", ret.String())
	}
	if ret.Kind == bytecode.ValInt {
		return int(ret.Int), nil
	}
	return 0, nil
}

func (v *VM) runLoop() (bytecode.Value, error) {
	for len(v.frames) > 0 {
		fr := &v.frames[len(v.frames)-1]
		if fr.pc >= len(fr.fn.Code) {
			v.frames = v.frames[:len(v.frames)-1]
			v.push(bytecode.NullValue())
			continue
		}
		ins := fr.fn.Code[fr.pc]
		fr.pc++

		switch ins.Op {
		case bytecode.OpConst:
			v.push(fr.fn.Constants[ins.A])
		case bytecode.OpNull:
			v.push(bytecode.NullValue())
		case bytecode.OpTrue:
			v.push(bytecode.BoolValue(true))
		case bytecode.OpFalse:
			v.push(bytecode.BoolValue(false))
		case bytecode.OpPop:
			v.pop()
		case bytecode.OpDup:
			v.push(v.peek())
		case bytecode.OpLoadLocal:
			v.push(fr.locals[ins.A])
		case bytecode.OpStoreLocal:
			fr.locals[ins.A] = v.pop()
		case bytecode.OpNewCell:
			val := v.pop()
			v.push(bytecode.Value{Kind: bytecode.ValCell, Cell: &bytecode.CellVal{Val: val}})
		case bytecode.OpGetCell:
			cell := v.pop()
			if cell.Kind != bytecode.ValCell || cell.Cell == nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "invalid closure cell")
			}
			v.push(cell.Cell.Val)
		case bytecode.OpSetCell:
			val := v.pop()
			cell := v.pop()
			if cell.Kind != bytecode.ValCell || cell.Cell == nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "invalid closure cell")
			}
			cell.Cell.Val = val

		case bytecode.OpNewObj:
			cls := v.mod.Classes[ins.A]
			obj := &bytecode.ObjectVal{
				ClassName: cls.Name,
				IsRecord:  cls.IsRecord,
				Fields:    make(map[string]bytecode.Value, len(cls.Fields)),
			}
			if cls.IsRecord {
				obj.RecordFields = cls.Fields[:cls.PrimaryCnt]
			}
			for i := ins.B - 1; i >= 0; i-- {
				val := v.pop()
				obj.Fields[cls.Fields[i]] = val
			}
			v.push(bytecode.Value{Kind: bytecode.ValObject, Obj: obj})

		case bytecode.OpGetField:
			name := fr.fn.Constants[ins.A].Str
			obj := v.pop()
			if obj.Kind != bytecode.ValObject || obj.Obj == nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "cannot read field '%s' on %s", name, obj.String())
			}
			val, ok := obj.Obj.Fields[name]
			if !ok {
				val = bytecode.NullValue()
			}
			v.push(val)

		case bytecode.OpSetField:
			name := fr.fn.Constants[ins.A].Str
			val := v.pop()
			obj := v.pop()
			if obj.Kind != bytecode.ValObject || obj.Obj == nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "cannot set field '%s' on %s", name, obj.String())
			}
			obj.Obj.Fields[name] = val

		case bytecode.OpGetStatic:
			key := fr.fn.Constants[ins.A].Str
			v.globalsMu.RLock()
			val, ok := v.globals[key]
			v.globalsMu.RUnlock()
			if !ok {
				val = bytecode.NullValue()
			}
			v.push(val)

		case bytecode.OpSetStatic:
			key := fr.fn.Constants[ins.A].Str
			val := v.pop()
			v.globalsMu.Lock()
			v.globals[key] = val
			v.globalsMu.Unlock()

		case bytecode.OpNewList:
			elems := make([]bytecode.Value, ins.A)
			for i := ins.A - 1; i >= 0; i-- {
				elems[i] = v.pop()
			}
			v.push(bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: elems}})

		case bytecode.OpNewMap:
			m := make(map[string]bytecode.Value, ins.A)
			for i := 0; i < ins.A; i++ {
				val := v.pop()
				key := v.pop()
				m[key.String()] = val
			}
			v.push(bytecode.Value{Kind: bytecode.ValMap, Map: m})

		case bytecode.OpNewTuple:
			elems := make([]bytecode.Value, ins.A)
			for i := ins.A - 1; i >= 0; i-- {
				elems[i] = v.pop()
			}
			v.push(bytecode.Value{Kind: bytecode.ValTuple, Tuple: elems})

		case bytecode.OpGetIndex:
			idx := v.pop()
			obj := v.pop()
			switch obj.Kind {
			case bytecode.ValList:
				i := int(idx.Int)
				if obj.List != nil && i < 0 {
					i += len(obj.List.Items)
				}
				if obj.List == nil || i < 0 || i >= len(obj.List.Items) {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "list index %d out of range", int(idx.Int))
				}
				v.push(obj.List.Items[i])
			case bytecode.ValMap:
				val, ok := obj.Map[idx.String()]
				if !ok {
					val = bytecode.NullValue()
				}
				v.push(val)
			case bytecode.ValTuple:
				i := int(idx.Int)
				if i < 0 {
					i += len(obj.Tuple)
				}
				if i < 0 || i >= len(obj.Tuple) {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "tuple index %d out of range", int(idx.Int))
				}
				v.push(obj.Tuple[i])
			case bytecode.ValString:
				rs := []rune(obj.Str)
				i := int(idx.Int)
				if i < 0 {
					i += len(rs)
				}
				if i < 0 || i >= len(rs) {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "string index %d out of range", int(idx.Int))
				}
				v.push(bytecode.CharValue(rs[i]))
			default:
				return bytecode.NullValue(), v.runtimeError(ins.Line, "cannot index into %s", obj.String())
			}

		case bytecode.OpSetIndex:
			val := v.pop()
			idx := v.pop()
			obj := v.pop()
			switch obj.Kind {
			case bytecode.ValList:
				i := int(idx.Int)
				if obj.List != nil && i < 0 {
					i += len(obj.List.Items)
				}
				if obj.List == nil || i < 0 || i >= len(obj.List.Items) {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "list index %d out of range", int(idx.Int))
				}
				obj.List.Items[i] = val
			case bytecode.ValMap:
				obj.Map[idx.String()] = val
			}

		case bytecode.OpSlice:
			endVal := v.pop()
			startVal := v.pop()
			obj := v.pop()
			switch obj.Kind {
			case bytecode.ValList:
				items := obj.List.Items
				lo, hi := 0, len(items)
				if startVal.Kind == bytecode.ValInt {
					lo = int(startVal.Int)
					if lo < 0 {
						lo += len(items)
					}
				}
				if endVal.Kind == bytecode.ValInt {
					hi = int(endVal.Int)
					if hi < 0 {
						hi += len(items)
					}
				}
				if lo < 0 || hi > len(items) || lo > hi {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "list slice [%d..%d] out of range (len=%d)", lo, hi, len(items))
				}
				copied := make([]bytecode.Value, hi-lo)
				copy(copied, items[lo:hi])
				v.push(bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: copied}})
			case bytecode.ValString:
				rs := []rune(obj.Str)
				lo, hi := 0, len(rs)
				if startVal.Kind == bytecode.ValInt {
					lo = int(startVal.Int)
					if lo < 0 {
						lo += len(rs)
					}
				}
				if endVal.Kind == bytecode.ValInt {
					hi = int(endVal.Int)
					if hi < 0 {
						hi += len(rs)
					}
				}
				if lo < 0 || hi > len(rs) || lo > hi {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "string slice [%d..%d] out of range (len=%d)", lo, hi, len(rs))
				}
				v.push(bytecode.StringValue(string(rs[lo:hi])))
			default:
				return bytecode.NullValue(), v.runtimeError(ins.Line, "cannot slice %s", obj.String())
			}

		case bytecode.OpAdd:
			r, l := v.pop(), v.pop()
			if l.Kind == bytecode.ValFloat || r.Kind == bytecode.ValFloat {
				v.push(bytecode.FloatValue(asFloat(l) + asFloat(r)))
			} else {
				v.push(bytecode.IntValue(l.Int + r.Int))
			}
		case bytecode.OpSub:
			r, l := v.pop(), v.pop()
			if l.Kind == bytecode.ValFloat || r.Kind == bytecode.ValFloat {
				v.push(bytecode.FloatValue(asFloat(l) - asFloat(r)))
			} else {
				v.push(bytecode.IntValue(l.Int - r.Int))
			}
		case bytecode.OpMul:
			r, l := v.pop(), v.pop()
			if l.Kind == bytecode.ValFloat || r.Kind == bytecode.ValFloat {
				v.push(bytecode.FloatValue(asFloat(l) * asFloat(r)))
			} else {
				v.push(bytecode.IntValue(l.Int * r.Int))
			}
		case bytecode.OpDiv:
			r, l := v.pop(), v.pop()
			if l.Kind == bytecode.ValFloat || r.Kind == bytecode.ValFloat {
				v.push(bytecode.FloatValue(asFloat(l) / asFloat(r)))
			} else {
				if r.Int == 0 {
					return bytecode.NullValue(), v.runtimeError(ins.Line, "division by zero")
				}
				v.push(bytecode.IntValue(l.Int / r.Int))
			}
		case bytecode.OpMod:
			r, l := v.pop(), v.pop()
			if r.Int == 0 {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "modulo by zero")
			}
			v.push(bytecode.IntValue(l.Int % r.Int))
		case bytecode.OpNeg:
			val := v.pop()
			if val.Kind == bytecode.ValFloat {
				v.push(bytecode.FloatValue(-val.Float))
			} else {
				v.push(bytecode.IntValue(-val.Int))
			}
		case bytecode.OpNot:
			val := v.pop()
			v.push(bytecode.BoolValue(!val.Bool))
		case bytecode.OpConcat:
			r, l := v.pop(), v.pop()
			v.push(bytecode.StringValue(l.String() + r.String()))

		case bytecode.OpEq:
			r, l := v.pop(), v.pop()
			v.push(bytecode.BoolValue(valuesEqual(l, r)))
		case bytecode.OpNeq:
			r, l := v.pop(), v.pop()
			v.push(bytecode.BoolValue(!valuesEqual(l, r)))
		case bytecode.OpLt:
			r, l := v.pop(), v.pop()
			v.push(bytecode.BoolValue(asFloat(l) < asFloat(r)))
		case bytecode.OpLte:
			r, l := v.pop(), v.pop()
			v.push(bytecode.BoolValue(asFloat(l) <= asFloat(r)))
		case bytecode.OpGt:
			r, l := v.pop(), v.pop()
			v.push(bytecode.BoolValue(asFloat(l) > asFloat(r)))
		case bytecode.OpGte:
			r, l := v.pop(), v.pop()
			v.push(bytecode.BoolValue(asFloat(l) >= asFloat(r)))

		case bytecode.OpJump:
			fr.pc = ins.A
		case bytecode.OpJumpIfFalse:
			cond := v.pop()
			if !cond.Bool {
				fr.pc = ins.A
			}
		case bytecode.OpJumpIfOk:
			if v.peek().Kind != bytecode.ValError {
				fr.pc = ins.A
			} else {
				errVal := v.pop()
				v.push(errVal.UnwrapError())
			}

		case bytecode.OpCall:
			fn := v.mod.Functions[ins.A]
			locals := make([]bytecode.Value, fn.LocalCount)
			for i := ins.B - 1; i >= 0; i-- {
				locals[i] = v.pop()
			}
			v.frames = append(v.frames, frame{fn: fn, locals: locals})

		case bytecode.OpCallMethod:
			methodName := fr.fn.Constants[ins.A].Str
			args := make([]bytecode.Value, ins.B)
			for i := ins.B - 1; i >= 0; i-- {
				args[i] = v.pop()
			}
			recv := args[0]
			if recv.Kind != bytecode.ValObject || recv.Obj == nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "cannot call method '%s' on %s", methodName, recv.String())
			}
			fnIdx, ok := v.resolveMethod(recv.Obj.ClassName, methodName)
			if !ok {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "class '%s' has no method '%s'", recv.Obj.ClassName, methodName)
			}
			fn := v.mod.Functions[fnIdx]
			locals := make([]bytecode.Value, fn.LocalCount)
			copy(locals, args)
			v.frames = append(v.frames, frame{fn: fn, locals: locals})

		case bytecode.OpCallNative:
			name := fr.fn.Constants[ins.A].Str
			args := make([]bytecode.Value, ins.B)
			for i := ins.B - 1; i >= 0; i-- {
				args[i] = v.pop()
			}
			res, err := v.callNative(name, args)
			if err != nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "%s", strings.TrimPrefix(err.Error(), "runtime error: "))
			}
			if v.exited {
				return bytecode.NullValue(), nil
			}
			v.push(res)

		case bytecode.OpNewChan:
			capVal := v.pop()
			capacity := 0
			if capVal.Kind == bytecode.ValInt && capVal.Int > 0 {
				capacity = int(capVal.Int)
			}
			v.push(bytecode.Value{
				Kind: bytecode.ValChan,
				Chan: &bytecode.ChanVal{Ch: make(chan bytecode.Value, capacity)},
			})

		case bytecode.OpSpawn:
			captures := make([]bytecode.Value, ins.B)
			for i := ins.B - 1; i >= 0; i-- {
				captures[i] = v.pop()
			}
			task := &bytecode.TaskVal{
				Done: make(chan bytecode.Value, 1),
				Err:  make(chan error, 1),
			}
			fnIdx := ins.A
			child := &VM{
				mod:       v.mod,
				globals:   v.globals,
				globalsMu: v.globalsMu,
				initDone:  true,
				Stdin:     v.Stdin,
				Stdout:    v.Stdout,
				Stderr:    v.Stderr,
				Args:      v.Args,
			}
			go func() {
				fn := child.mod.Functions[fnIdx]
				locals := make([]bytecode.Value, fn.LocalCount)
				copy(locals, captures)
				child.frames = append(child.frames, frame{fn: fn, locals: locals})
				val, err := child.runLoop()
				if err != nil {
					task.Err <- err
				} else {
					task.Done <- val
				}
			}()
			v.push(bytecode.Value{Kind: bytecode.ValTask, Task: task})

		case bytecode.OpMakeClosure:
			captures := make([]bytecode.Value, ins.B)
			for i := ins.B - 1; i >= 0; i-- {
				captures[i] = v.pop()
			}
			v.push(bytecode.Value{
				Kind:    bytecode.ValClosure,
				Closure: &bytecode.ClosureVal{FuncIndex: ins.A, Captures: captures},
			})

		case bytecode.OpCallIndirect:
			args := make([]bytecode.Value, ins.A)
			for i := ins.A - 1; i >= 0; i-- {
				args[i] = v.pop()
			}
			callee := v.pop()
			if callee.Kind != bytecode.ValClosure || callee.Closure == nil {
				return bytecode.NullValue(), v.runtimeError(ins.Line, "cannot call non-function value %s", callee.String())
			}
			fn := v.mod.Functions[callee.Closure.FuncIndex]
			locals := make([]bytecode.Value, fn.LocalCount)
			copy(locals, callee.Closure.Captures)
			copy(locals[len(callee.Closure.Captures):], args)
			v.frames = append(v.frames, frame{fn: fn, locals: locals})

		case bytecode.OpReturn:
			ret := v.pop()
			v.frames = v.frames[:len(v.frames)-1]
			v.push(ret)

		case bytecode.OpFail:
			errInner := v.pop()
			errVal := bytecode.ErrorValue(errInner)
			v.frames = v.frames[:len(v.frames)-1]
			v.push(errVal)

		case bytecode.OpPropagate:
			if v.peek().Kind == bytecode.ValError {
				errVal := v.pop()
				v.frames = v.frames[:len(v.frames)-1]
				v.push(errVal)
			}

		case bytecode.OpIsType:
			targetName := fr.fn.Constants[ins.A].Str
			val := v.pop()
			v.push(bytecode.BoolValue(v.isInstanceOf(val, targetName)))

		default:
			return bytecode.NullValue(), v.runtimeError(ins.Line, "unknown opcode %s", ins.Op)
		}
	}

	if len(v.stack) > 0 {
		return v.pop(), nil
	}
	return bytecode.NullValue(), nil
}

func (v *VM) isInstanceOf(val bytecode.Value, typeName string) bool {
	if typeName == "any" {
		return true
	}
	switch val.Kind {
	case bytecode.ValNull:
		return false
	case bytecode.ValInt:
		return typeName == "int"
	case bytecode.ValFloat:
		return typeName == "float"
	case bytecode.ValBool:
		return typeName == "bool"
	case bytecode.ValChar:
		return typeName == "char"
	case bytecode.ValString:
		return typeName == "string"
	case bytecode.ValList:
		return typeName == "List"
	case bytecode.ValMap:
		return typeName == "Map"
	case bytecode.ValEnum, bytecode.ValError:
		return val.Enum.EnumName == typeName
	case bytecode.ValObject:
		if val.Obj == nil {
			return false
		}
		cur := val.Obj.ClassName
		for cur != "" {
			if cur == typeName {
				return true
			}
			clsIdx, ok := v.mod.ClassIndex[cur]
			if !ok {
				return false
			}
			cls := v.mod.Classes[clsIdx]
			for _, iface := range cls.Interfaces {
				if iface == typeName {
					return true
				}
			}
			cur = cls.BaseName
		}
		return false
	default:
		return false
	}
}

func (v *VM) resolveMethod(className, methodName string) (int, bool) {
	cur := className
	for cur != "" {
		clsIdx, ok := v.mod.ClassIndex[cur]
		if !ok {
			return 0, false
		}
		cls := v.mod.Classes[clsIdx]
		if fnIdx, ok := cls.Methods[methodName]; ok {
			return fnIdx, true
		}
		cur = cls.BaseName
	}
	return 0, false
}

func (v *VM) callNative(name string, args []bytecode.Value) (bytecode.Value, error) {
	switch name {
	case "print":
		if len(args) > 0 {
			fmt.Fprint(v.Stdout, args[0].String())
		}
		return bytecode.NullValue(), nil
	case "println":
		if len(args) > 0 {
			fmt.Fprintln(v.Stdout, args[0].String())
		} else {
			fmt.Fprintln(v.Stdout)
		}
		return bytecode.NullValue(), nil
	case "eprint":
		if len(args) > 0 {
			fmt.Fprint(v.Stderr, args[0].String())
		}
		return bytecode.NullValue(), nil
	case "eprintln":
		if len(args) > 0 {
			fmt.Fprintln(v.Stderr, args[0].String())
		} else {
			fmt.Fprintln(v.Stderr)
		}
		return bytecode.NullValue(), nil
	case "toString":
		if len(args) > 0 {
			return bytecode.StringValue(args[0].String()), nil
		}
		return bytecode.StringValue(""), nil
	case "len":
		if len(args) == 0 {
			return bytecode.IntValue(0), nil
		}
		switch args[0].Kind {
		case bytecode.ValString:
			return bytecode.IntValue(int64(len([]rune(args[0].Str)))), nil
		case bytecode.ValList:
			if args[0].List == nil {
				return bytecode.IntValue(0), nil
			}
			return bytecode.IntValue(int64(len(args[0].List.Items))), nil
		case bytecode.ValMap:
			return bytecode.IntValue(int64(len(args[0].Map))), nil
		default:
			return bytecode.IntValue(0), fmt.Errorf("runtime error: len() not supported on %s", args[0].String())
		}
	// List<T> built-in methods.
	case "__list_Add":
		args[0].List.Items = append(args[0].List.Items, args[1])
		return bytecode.NullValue(), nil
	case "__list_Pop":
		items := args[0].List.Items
		if len(items) == 0 {
			return bytecode.NullValue(), fmt.Errorf("runtime error: cannot Pop() from empty list")
		}
		last := items[len(items)-1]
		args[0].List.Items = items[:len(items)-1]
		return last, nil
	case "__list_Len":
		return bytecode.IntValue(int64(len(args[0].List.Items))), nil
	case "__list_Contains":
		for _, el := range args[0].List.Items {
			if valuesEqual(el, args[1]) {
				return bytecode.BoolValue(true), nil
			}
		}
		return bytecode.BoolValue(false), nil
	case "__list_Clear":
		args[0].List.Items = nil
		return bytecode.NullValue(), nil

	// Map<K, V> built-in methods.
	case "__map_Set":
		args[0].Map[args[1].String()] = args[2]
		return bytecode.NullValue(), nil
	case "__map_Get":
		val, ok := args[0].Map[args[1].String()]
		if !ok {
			return bytecode.NullValue(), nil
		}
		return val, nil
	case "__map_ContainsKey":
		_, ok := args[0].Map[args[1].String()]
		return bytecode.BoolValue(ok), nil
	case "__map_Remove":
		k := args[1].String()
		_, ok := args[0].Map[k]
		delete(args[0].Map, k)
		return bytecode.BoolValue(ok), nil
	case "__map_Len":
		return bytecode.IntValue(int64(len(args[0].Map))), nil
	case "__map_Keys":
		keys := make([]bytecode.Value, 0, len(args[0].Map))
		for k := range args[0].Map {
			keys = append(keys, bytecode.StringValue(k))
		}
		return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: keys}}, nil

	// string built-in methods.
	case "__str_Len":
		return bytecode.IntValue(int64(len([]rune(args[0].Str)))), nil
	case "__str_Contains":
		return bytecode.BoolValue(strings.Contains(args[0].Str, args[1].Str)), nil
	case "__str_StartsWith":
		return bytecode.BoolValue(strings.HasPrefix(args[0].Str, args[1].Str)), nil
	case "__str_EndsWith":
		return bytecode.BoolValue(strings.HasSuffix(args[0].Str, args[1].Str)), nil
	case "__str_Trim":
		return bytecode.StringValue(strings.TrimSpace(args[0].Str)), nil
	case "__str_ToUpper":
		return bytecode.StringValue(strings.ToUpper(args[0].Str)), nil
	case "__str_ToLower":
		return bytecode.StringValue(strings.ToLower(args[0].Str)), nil
	case "__str_Split":
		parts := strings.Split(args[0].Str, args[1].Str)
		items := make([]bytecode.Value, len(parts))
		for i, p := range parts {
			items[i] = bytecode.StringValue(p)
		}
		return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: items}}, nil

	// std.fs file I/O primitives.
	case "readFile":
		data, err := os.ReadFile(args[0].Str)
		if err != nil {
			return mapIoError(err), nil
		}
		return bytecode.StringValue(string(data)), nil
	case "writeFile":
		if err := os.WriteFile(args[0].Str, []byte(args[1].Str), 0o644); err != nil {
			return mapIoError(err), nil
		}
		return bytecode.NullValue(), nil
	case "appendFile":
		f, err := os.OpenFile(args[0].Str, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return mapIoError(err), nil
		}
		_, writeErr := f.WriteString(args[1].Str)
		closeErr := f.Close()
		if writeErr != nil {
			return mapIoError(writeErr), nil
		}
		if closeErr != nil {
			return mapIoError(closeErr), nil
		}
		return bytecode.NullValue(), nil
	case "fileExists":
		_, err := os.Stat(args[0].Str)
		return bytecode.BoolValue(err == nil), nil
	case "removeFile":
		if err := os.Remove(args[0].Str); err != nil {
			return mapIoError(err), nil
		}
		return bytecode.NullValue(), nil

	// Parsing primitives.
	case "parseInt":
		n, err := strconv.ParseInt(strings.TrimSpace(args[0].Str), 10, 64)
		if err != nil {
			return mapParseError(err), nil
		}
		return bytecode.IntValue(n), nil
	case "parseFloat":
		f, err := strconv.ParseFloat(strings.TrimSpace(args[0].Str), 64)
		if err != nil {
			return mapParseError(err), nil
		}
		return bytecode.FloatValue(f), nil

	// CLI / environment / process primitives.
	case "args":
		items := make([]bytecode.Value, len(v.Args))
		for i, a := range v.Args {
			items[i] = bytecode.StringValue(a)
		}
		return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: items}}, nil
	case "getEnv":
		val, ok := os.LookupEnv(args[0].Str)
		if !ok {
			return bytecode.NullValue(), nil
		}
		return bytecode.StringValue(val), nil
	case "exit":
		code := 0
		if len(args) > 0 {
			code = int(args[0].Int)
		}
		v.exited = true
		v.exitCode = code
		return bytecode.NullValue(), nil

	// Interactive input.
	case "readLine":
		if v.stdinBuf == nil {
			r := v.Stdin
			if r == nil {
				r = os.Stdin
			}
			v.stdinBuf = bufio.NewReader(r)
		}
		line, err := v.stdinBuf.ReadString('\n')
		if err != nil && len(line) == 0 {
			return bytecode.NullValue(), nil
		}
		line = strings.TrimRight(line, "\r\n")
		return bytecode.StringValue(line), nil

	// Directory and path helpers (std.fs).
	case "listDir":
		entries, err := os.ReadDir(args[0].Str)
		if err != nil {
			return mapIoError(err), nil
		}
		items := make([]bytecode.Value, len(entries))
		for i, e := range entries {
			items[i] = bytecode.StringValue(e.Name())
		}
		return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: items}}, nil
	case "mkdir":
		if err := os.MkdirAll(args[0].Str, 0o755); err != nil {
			return mapIoError(err), nil
		}
		return bytecode.NullValue(), nil
	case "isDir":
		info, err := os.Stat(args[0].Str)
		return bytecode.BoolValue(err == nil && info.IsDir()), nil
	case "pathJoin":
		return bytecode.StringValue(filepath.ToSlash(filepath.Join(args[0].Str, args[1].Str))), nil

	// Time and random primitives.
	case "nowMs":
		return bytecode.IntValue(time.Now().UnixMilli()), nil
	case "sleep":
		if args[0].Int > 0 {
			time.Sleep(time.Duration(args[0].Int) * time.Millisecond)
		}
		return bytecode.NullValue(), nil
	case "randInt":
		lo, hi := args[0].Int, args[1].Int
		if hi <= lo {
			return bytecode.IntValue(lo), nil
		}
		return bytecode.IntValue(lo + rand.Int64N(hi-lo)), nil

	// Regular expressions (System.Text.RegularExpressions).
	case "regexIsMatch":
		re, err := regexp.Compile(args[0].Str)
		if err != nil {
			return bytecode.BoolValue(false), nil
		}
		return bytecode.BoolValue(re.MatchString(args[1].Str)), nil
	case "regexFind":
		re, err := regexp.Compile(args[0].Str)
		if err != nil {
			return bytecode.NullValue(), nil
		}
		loc := re.FindStringIndex(args[1].Str)
		if loc == nil {
			return bytecode.NullValue(), nil
		}
		return bytecode.StringValue(args[1].Str[loc[0]:loc[1]]), nil
	case "regexFindAll":
		re, err := regexp.Compile(args[0].Str)
		if err != nil {
			return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{}}, nil
		}
		matches := re.FindAllString(args[1].Str, -1)
		items := make([]bytecode.Value, len(matches))
		for i, s := range matches {
			items[i] = bytecode.StringValue(s)
		}
		return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: items}}, nil
	case "regexReplace":
		re, err := regexp.Compile(args[0].Str)
		if err != nil {
			return bytecode.StringValue(args[1].Str), nil
		}
		return bytecode.StringValue(re.ReplaceAllString(args[1].Str, args[2].Str)), nil
	case "regexSplit":
		re, err := regexp.Compile(args[0].Str)
		if err != nil {
			return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: []bytecode.Value{bytecode.StringValue(args[1].Str)}}}, nil
		}
		parts := re.Split(args[1].Str, -1)
		items := make([]bytecode.Value, len(parts))
		for i, s := range parts {
			items[i] = bytecode.StringValue(s)
		}
		return bytecode.Value{Kind: bytecode.ValList, List: &bytecode.ListVal{Items: items}}, nil

	// HTTP client primitives (System.Net.Http).
	case "httpGet":
		if _, err := url.ParseRequestURI(args[0].Str); err != nil {
			return bytecode.ErrorValue(bytecode.EnumValue("HttpError", "InvalidUrl", 0)), nil
		}
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Get(args[0].Str)
		if err != nil {
			return bytecode.ErrorValue(bytecode.EnumValue("HttpError", "RequestFailed", 1)), nil
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return bytecode.ErrorValue(bytecode.EnumValue("HttpError", "RequestFailed", 1)), nil
		}
		return bytecode.StringValue(string(body)), nil
	case "httpPost":
		if _, err := url.ParseRequestURI(args[0].Str); err != nil {
			return bytecode.ErrorValue(bytecode.EnumValue("HttpError", "InvalidUrl", 0)), nil
		}
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Post(args[0].Str, args[1].Str, strings.NewReader(args[2].Str))
		if err != nil {
			return bytecode.ErrorValue(bytecode.EnumValue("HttpError", "RequestFailed", 1)), nil
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return bytecode.ErrorValue(bytecode.EnumValue("HttpError", "RequestFailed", 1)), nil
		}
		return bytecode.StringValue(string(body)), nil

	// Hashing and Base64 primitives (System.Security.Cryptography).
	case "sha256Hex":
		sum := sha256.Sum256([]byte(args[0].Str))
		return bytecode.StringValue(hex.EncodeToString(sum[:])), nil
	case "base64Encode":
		return bytecode.StringValue(base64.StdEncoding.EncodeToString([]byte(args[0].Str))), nil
	case "base64Decode":
		dec, err := base64.StdEncoding.DecodeString(args[0].Str)
		if err != nil {
			return bytecode.StringValue(""), nil
		}
		return bytecode.StringValue(string(dec)), nil

	// Concurrency primitives: Task<T> and Chan<T>.
	case "__task_Await":
		task := args[0].Task
		select {
		case err := <-task.Err:
			return bytecode.NullValue(), err
		case val := <-task.Done:
			return val, nil
		}
	case "__chan_Send":
		args[0].Chan.Ch <- args[1]
		return bytecode.NullValue(), nil
	case "__chan_Recv":
		val, ok := <-args[0].Chan.Ch
		if !ok {
			return bytecode.NullValue(), nil
		}
		return val, nil
	case "__chan_Close":
		close(args[0].Chan.Ch)
		return bytecode.NullValue(), nil

	default:
		return bytecode.NullValue(), fmt.Errorf("runtime error: unknown native function '%s'", name)
	}
}

func mapParseError(err error) bytecode.Value {
	if errors.Is(err, strconv.ErrRange) {
		return bytecode.ErrorValue(bytecode.EnumValue("ParseError", "Overflow", 1))
	}
	return bytecode.ErrorValue(bytecode.EnumValue("ParseError", "InvalidFormat", 0))
}

func mapIoError(err error) bytecode.Value {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return bytecode.ErrorValue(bytecode.EnumValue("IoError", "NotFound", 0))
	case errors.Is(err, os.ErrPermission):
		return bytecode.ErrorValue(bytecode.EnumValue("IoError", "PermissionDenied", 1))
	default:
		return bytecode.ErrorValue(bytecode.EnumValue("IoError", "Failed", 2))
	}
}

func asFloat(v bytecode.Value) float64 {
	if v.Kind == bytecode.ValFloat {
		return v.Float
	}
	return float64(v.Int)
}

func valuesEqual(a, b bytecode.Value) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case bytecode.ValNull:
		return true
	case bytecode.ValInt:
		return a.Int == b.Int
	case bytecode.ValFloat:
		return a.Float == b.Float
	case bytecode.ValBool:
		return a.Bool == b.Bool
	case bytecode.ValChar:
		return a.Char == b.Char
	case bytecode.ValString:
		return a.Str == b.Str
	case bytecode.ValEnum, bytecode.ValError:
		return a.Enum.EnumName == b.Enum.EnumName && a.Enum.Ordinal == b.Enum.Ordinal
	case bytecode.ValObject:
		if a.Obj == b.Obj {
			return true
		}
		if a.Obj == nil || b.Obj == nil {
			return false
		}
		if a.Obj.IsRecord && b.Obj.IsRecord && a.Obj.ClassName == b.Obj.ClassName {
			if len(a.Obj.RecordFields) != len(b.Obj.RecordFields) {
				return false
			}
			for _, name := range a.Obj.RecordFields {
				if !valuesEqual(a.Obj.Fields[name], b.Obj.Fields[name]) {
					return false
				}
			}
			return true
		}
		return false
	case bytecode.ValTuple:
		if len(a.Tuple) != len(b.Tuple) {
			return false
		}
		for i := range a.Tuple {
			if !valuesEqual(a.Tuple[i], b.Tuple[i]) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
