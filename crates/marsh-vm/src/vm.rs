use std::collections::HashMap;
use std::sync::{Arc, Mutex};

use crate::bytecode::{ChanState, FieldDefault, Module, ObjectVal, OpCode, TaskState, Value};
use crate::gc_bridge::VmGc;

struct Frame {
    fn_idx: usize,
    pc: usize,
    locals: Vec<Value>,
}

pub struct Vm {
    mod_: Module,
    stack: Vec<Value>,
    frames: Vec<Frame>,
    statics: HashMap<String, Value>,
    pub gc: VmGc,
    pub stdout: Vec<u8>,
    pub stderr: Vec<u8>,
    exited: bool,
    exit_code: i64,
}

impl Vm {
    pub fn new(mod_: Module) -> Self {
        Self {
            mod_,
            stack: Vec::new(),
            frames: Vec::new(),
            statics: HashMap::new(),
            gc: VmGc::new(),
            stdout: Vec::new(),
            stderr: Vec::new(),
            exited: false,
            exit_code: 0,
        }
    }

    pub fn collect_gc(&mut self) -> marsh_gc::GcStats {
        let locals_iter = self.frames.iter().flat_map(|f| f.locals.iter());
        self.gc
            .collect_from_roots(&self.stack, locals_iter, self.statics.values())
    }

    pub fn collect_minor_gc(&mut self) -> marsh_gc::GcStats {
        let locals_iter = self.frames.iter().flat_map(|f| f.locals.iter());
        self.gc
            .collect_minor_from_roots(&self.stack, locals_iter, self.statics.values())
    }

    #[inline]
    fn maybe_collect(&mut self) {
        if self.gc.should_collect() {
            let _ = self.collect_gc();
        } else if self.gc.should_collect_minor() {
            let _ = self.collect_minor_gc();
        }
    }

    pub fn run(&mut self) -> Result<i64, String> {
        let main_idx = self
            .mod_
            .main_index
            .ok_or_else(|| "runtime error: missing 'main' function".to_string())?;
        self.run_func(main_idx)
    }

    pub fn run_func(&mut self, fn_idx: usize) -> Result<i64, String> {
        let local_count = self.mod_.functions[fn_idx].local_count;
        self.frames.push(Frame {
            fn_idx,
            pc: 0,
            locals: vec![Value::Null; local_count],
        });
        let ret = match self.run_loop() {
            Ok(v) => v,
            Err(e) => return Err(self.format_runtime_error(&e)),
        };
        if self.exited {
            return Ok(self.exit_code);
        }
        match ret {
            Value::Int(i) => Ok(i),
            Value::Error(e) => Err(format!("returned error: {}", e)),
            _ => Ok(0),
        }
    }

    fn format_runtime_error(&self, msg: &str) -> String {
        if msg.contains("\nstack trace:") {
            return msg.to_string();
        }
        let mut out = if msg.starts_with("runtime error:") {
            msg.to_string()
        } else {
            format!("runtime error: {}", msg)
        };
        if let Some(top) = self.frames.last() {
            let pc = top.pc.saturating_sub(1);
            let line = self.mod_.functions[top.fn_idx].lines.get(pc).copied().unwrap_or(0);
            if line > 0 {
                out = format!("line {}: {}", line, out);
            }
        }
        if !self.frames.is_empty() {
            out.push_str("\nstack trace:");
            for f in self.frames.iter().rev() {
                let fi = &self.mod_.functions[f.fn_idx];
                let pc = f.pc.saturating_sub(1);
                let line = fi.lines.get(pc).copied().unwrap_or(0);
                if line > 0 {
                    out.push_str(&format!("\n  at {} (line {})", fi.name, line));
                } else {
                    out.push_str(&format!("\n  at {} (pc {})", fi.name, pc));
                }
            }
        }
        out
    }

    fn pop(&mut self) -> Result<Value, String> {
        self.stack
            .pop()
            .ok_or_else(|| "runtime error: stack underflow".to_string())
    }

    fn run_loop(&mut self) -> Result<Value, String> {
        loop {
            let (fn_idx, pc) = {
                let f = self.frames.last().unwrap();
                (f.fn_idx, f.pc)
            };
            let inst = self.mod_.functions[fn_idx].code[pc];
            self.frames.last_mut().unwrap().pc += 1;

            match inst.op {
                OpCode::Const => {
                    let v = self.mod_.functions[fn_idx].constants[inst.a].clone();
                    self.stack.push(v);
                }
                OpCode::Null => self.stack.push(Value::Null),
                OpCode::True => self.stack.push(Value::Bool(true)),
                OpCode::False => self.stack.push(Value::Bool(false)),
                OpCode::Pop => {
                    let _ = self.stack.pop();
                }
                OpCode::Dup => {
                    let v = self.stack.last().cloned().unwrap_or(Value::Null);
                    self.stack.push(v);
                }
                OpCode::LoadLocal => {
                    let v = self.frames.last().unwrap().locals[inst.a].clone();
                    self.stack.push(v);
                }
                OpCode::StoreLocal => {
                    let v = self.pop()?;
                    self.frames.last_mut().unwrap().locals[inst.a] = v;
                }
                OpCode::NewCell => {
                    let v = self.pop()?;
                    let cell = Arc::new(Mutex::new(v));
                    self.gc.track_cell(&cell);
                    self.stack.push(Value::Cell(cell));
                    self.maybe_collect();
                }
                OpCode::GetCell => {
                    let v = match &self.frames.last().unwrap().locals[inst.a] {
                        Value::Cell(c) => c.lock().unwrap().clone(),
                        other => other.clone(),
                    };
                    self.stack.push(v);
                }
                OpCode::SetCell => {
                    let v = self.pop()?;
                    let frame = self.frames.last_mut().unwrap();
                    let barrier = match &frame.locals[inst.a] {
                        Value::Cell(c) => {
                            *c.lock().unwrap() = v.clone();
                            Some((frame.locals[inst.a].clone(), v))
                        }
                        _ => {
                            frame.locals[inst.a] = v;
                            None
                        }
                    };
                    if let Some((owner, val)) = barrier {
                        self.gc.write_barrier(&owner, &val);
                    }
                }
                OpCode::NewObj => {
                    let cls_name = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid class name constant".to_string()),
                    };
                    let argc = inst.b;
                    let mut args = vec![Value::Null; argc];
                    for i in (0..argc).rev() {
                        args[i] = self.pop()?;
                    }
                    let mut fields = HashMap::new();
                    let mut is_record = false;
                    if let Some(ci) = self.mod_.classes.get(&cls_name) {
                        is_record = ci.is_record;
                        for (fname, def) in &ci.field_defaults {
                            let val = match def {
                                FieldDefault::Null => Value::Null,
                                FieldDefault::Bool(b) => Value::Bool(*b),
                                FieldDefault::Int(i) => Value::Int(*i),
                                FieldDefault::Float(f) => Value::Float(*f),
                                FieldDefault::Str(s) => Value::Str(s.clone()),
                                FieldDefault::EmptyList => Value::List(Arc::new(Mutex::new(Vec::new()))),
                                FieldDefault::EmptyMap => Value::Map(Arc::new(Mutex::new(HashMap::new()))),
                            };
                            fields.insert(fname.clone(), val);
                        }
                        for (i, fname) in ci.field_names.iter().enumerate() {
                            if let Some(arg) = args.get(i) {
                                fields.insert(fname.clone(), arg.clone());
                            }
                        }
                    }
                    let obj = Arc::new(Mutex::new(ObjectVal {
                        class_name: cls_name,
                        is_record,
                        fields,
                    }));
                    self.gc.track_object(&obj);
                    self.stack.push(Value::Object(obj));
                    self.maybe_collect();
                }
                OpCode::GetField => {
                    let name = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid field name constant".to_string()),
                    };
                    let obj = self.pop()?;
                    match obj {
                        Value::Object(o) => {
                            let v = o.lock().unwrap().fields.get(&name).cloned().unwrap_or(Value::Null);
                            self.stack.push(v);
                        }
                        _ => self.stack.push(Value::Null),
                    }
                }
                OpCode::SetField => {
                    let name = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid field name constant".to_string()),
                    };
                    let val = self.pop()?;
                    let obj = self.pop()?;
                    if let Value::Object(ref o) = obj {
                        o.lock().unwrap().fields.insert(name, val.clone());
                        self.gc.write_barrier(&obj, &val);
                    }
                }
                OpCode::GetStatic => {
                    let key = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid static field key".to_string()),
                    };
                    let v = self.statics.get(&key).cloned().unwrap_or(Value::Null);
                    self.stack.push(v);
                }
                OpCode::SetStatic => {
                    let key = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid static field key".to_string()),
                    };
                    let val = self.pop()?;
                    self.statics.insert(key, val);
                }
                OpCode::NewList => {
                    let n = inst.a;
                    let mut items = vec![Value::Null; n];
                    for i in (0..n).rev() {
                        items[i] = self.pop()?;
                    }
                    let list = Arc::new(Mutex::new(items));
                    self.gc.track_list(&list);
                    self.stack.push(Value::List(list));
                    self.maybe_collect();
                }
                OpCode::NewMap => {
                    let n = inst.a;
                    let mut m = HashMap::new();
                    for _ in 0..n {
                        let v = self.pop()?;
                        let k = self.pop()?;
                        m.insert(k.map_key(), v);
                    }
                    let map = Arc::new(Mutex::new(m));
                    self.gc.track_map(&map);
                    self.stack.push(Value::Map(map));
                    self.maybe_collect();
                }
                OpCode::NewTuple => {
                    let n = inst.a;
                    let mut items = vec![Value::Null; n];
                    for i in (0..n).rev() {
                        items[i] = self.pop()?;
                    }
                    self.stack.push(Value::Tuple(items));
                }
                OpCode::Coalesce => {
                    let fb = self.pop()?;
                    let lhs = self.pop()?;
                    if matches!(lhs, Value::Null) {
                        self.stack.push(fb);
                    } else {
                        self.stack.push(lhs);
                    }
                }
                OpCode::Slice => {
                    let end_v = self.pop()?;
                    let start_v = self.pop()?;
                    let obj = self.pop()?;
                    let clamp = |len: usize, v: &Value, default: usize| -> usize {
                        match v {
                            Value::Int(i) => {
                                let mut idx = *i;
                                if idx < 0 {
                                    idx += len as i64;
                                }
                                idx.clamp(0, len as i64) as usize
                            }
                            _ => default,
                        }
                    };
                    match obj {
                        Value::List(items) => {
                            let b = items.lock().unwrap();
                            let s = clamp(b.len(), &start_v, 0);
                            let e = clamp(b.len(), &end_v, b.len());
                            let sliced = if s <= e { b[s..e].to_vec() } else { Vec::new() };
                            self.stack.push(Value::List(Arc::new(Mutex::new(sliced))));
                        }
                        Value::Str(str_val) => {
                            let chars: Vec<char> = str_val.chars().collect();
                            let s = clamp(chars.len(), &start_v, 0);
                            let e = clamp(chars.len(), &end_v, chars.len());
                            let sliced: String = if s <= e { chars[s..e].iter().collect() } else { String::new() };
                            self.stack.push(Value::Str(sliced));
                        }
                        _ => self.stack.push(Value::Null),
                    }
                }
                OpCode::GetIndex => {
                    let idx = self.pop()?;
                    let obj = self.pop()?;
                    match (obj, idx) {
                        (Value::List(items), Value::Int(i)) => {
                            let borrow = items.lock().unwrap();
                            let pos = if i < 0 { borrow.len() as i64 + i } else { i } as usize;
                            let v = borrow.get(pos).cloned().unwrap_or(Value::Null);
                            self.stack.push(v);
                        }
                        (Value::Map(m), k) => {
                            let v = m.lock().unwrap().get(&k.map_key()).cloned().unwrap_or(Value::Null);
                            self.stack.push(v);
                        }
                        (Value::Tuple(items), Value::Int(i)) => {
                            let v = items.get(i as usize).cloned().unwrap_or(Value::Null);
                            self.stack.push(v);
                        }
                        (Value::Str(s), Value::Int(i)) => {
                            let chars: Vec<char> = s.chars().collect();
                            let pos = if i < 0 { chars.len() as i64 + i } else { i } as usize;
                            let v = chars.get(pos).copied().map(Value::Char).unwrap_or(Value::Null);
                            self.stack.push(v);
                        }
                        _ => self.stack.push(Value::Null),
                    }
                }
                OpCode::SetIndex => {
                    let val = self.pop()?;
                    let idx = self.pop()?;
                    let obj = self.pop()?;
                    match (obj.clone(), idx) {
                        (Value::List(items), Value::Int(i)) => {
                            let mut borrow = items.lock().unwrap();
                            let pos = if i < 0 { borrow.len() as i64 + i } else { i } as usize;
                            if pos < borrow.len() {
                                borrow[pos] = val.clone();
                                drop(borrow);
                                self.gc.write_barrier(&obj, &val);
                            }
                        }
                        (Value::Map(m), k) => {
                            m.lock().unwrap().insert(k.map_key(), val.clone());
                            self.gc.write_barrier(&obj, &val);
                        }
                        _ => {}
                    }
                }
                OpCode::Add => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => Value::Int(x + y),
                        (Value::Float(x), Value::Float(y)) => Value::Float(x + y),
                        (Value::Int(x), Value::Float(y)) => Value::Float(x as f64 + y),
                        (Value::Float(x), Value::Int(y)) => Value::Float(x + y as f64),
                        (x, y) => Value::Str(format!("{}{}", x, y)),
                    };
                    self.stack.push(res);
                }
                OpCode::Sub => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => Value::Int(x - y),
                        (Value::Float(x), Value::Float(y)) => Value::Float(x - y),
                        (Value::Int(x), Value::Float(y)) => Value::Float(x as f64 - y),
                        (Value::Float(x), Value::Int(y)) => Value::Float(x - y as f64),
                        _ => Value::Int(0),
                    };
                    self.stack.push(res);
                }
                OpCode::Mul => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => Value::Int(x * y),
                        (Value::Float(x), Value::Float(y)) => Value::Float(x * y),
                        (Value::Int(x), Value::Float(y)) => Value::Float(x as f64 * y),
                        (Value::Float(x), Value::Int(y)) => Value::Float(x * y as f64),
                        _ => Value::Int(0),
                    };
                    self.stack.push(res);
                }
                OpCode::Div => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => {
                            if y == 0 {
                                return Err("division by zero".to_string());
                            }
                            Value::Int(x / y)
                        }
                        (Value::Float(x), Value::Float(y)) => Value::Float(x / y),
                        (Value::Int(x), Value::Float(y)) => Value::Float(x as f64 / y),
                        (Value::Float(x), Value::Int(y)) => Value::Float(x / y as f64),
                        _ => Value::Int(0),
                    };
                    self.stack.push(res);
                }
                OpCode::Mod => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    match (a, b) {
                        (Value::Int(x), Value::Int(y)) => {
                            if y == 0 {
                                return Err("modulo by zero".to_string());
                            }
                            self.stack.push(Value::Int(x % y));
                        }
                        _ => self.stack.push(Value::Int(0)),
                    }
                }
                OpCode::Neg => {
                    let v = self.pop()?;
                    match v {
                        Value::Int(x) => self.stack.push(Value::Int(-x)),
                        Value::Float(x) => self.stack.push(Value::Float(-x)),
                        _ => self.stack.push(Value::Null),
                    }
                }
                OpCode::Not => {
                    let v = self.pop()?;
                    self.stack.push(Value::Bool(!v.is_truthy()));
                }
                OpCode::Eq => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    self.stack.push(Value::Bool(a.equals(&b)));
                }
                OpCode::Neq => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    self.stack.push(Value::Bool(!a.equals(&b)));
                }
                OpCode::Lt => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => x < y,
                        (Value::Float(x), Value::Float(y)) => x < y,
                        (Value::Char(x), Value::Char(y)) => x < y,
                        _ => false,
                    };
                    self.stack.push(Value::Bool(res));
                }
                OpCode::Lte => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => x <= y,
                        (Value::Float(x), Value::Float(y)) => x <= y,
                        (Value::Char(x), Value::Char(y)) => x <= y,
                        _ => false,
                    };
                    self.stack.push(Value::Bool(res));
                }
                OpCode::Gt => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => x > y,
                        (Value::Float(x), Value::Float(y)) => x > y,
                        (Value::Char(x), Value::Char(y)) => x > y,
                        _ => false,
                    };
                    self.stack.push(Value::Bool(res));
                }
                OpCode::Gte => {
                    let b = self.pop()?;
                    let a = self.pop()?;
                    let res = match (a, b) {
                        (Value::Int(x), Value::Int(y)) => x >= y,
                        (Value::Float(x), Value::Float(y)) => x >= y,
                        (Value::Char(x), Value::Char(y)) => x >= y,
                        _ => false,
                    };
                    self.stack.push(Value::Bool(res));
                }
                OpCode::IsErr => {
                    let v = self.pop()?;
                    self.stack.push(Value::Bool(matches!(v, Value::Error(_))));
                }
                OpCode::UnwrapErr => {
                    let v = self.pop()?;
                    match v {
                        Value::Error(inner) => self.stack.push(*inner),
                        other => self.stack.push(other),
                    }
                }
                OpCode::MakeErr => {
                    let v = self.pop()?;
                    self.stack.push(Value::Error(Box::new(v)));
                }
                OpCode::Jump => {
                    self.frames.last_mut().unwrap().pc = inst.a;
                }
                OpCode::JumpIfFalse => {
                    let v = self.pop()?;
                    if !v.is_truthy() {
                        self.frames.last_mut().unwrap().pc = inst.a;
                    }
                }
                OpCode::JumpIfTrue => {
                    let v = self.pop()?;
                    if v.is_truthy() {
                        self.frames.last_mut().unwrap().pc = inst.a;
                    }
                }
                OpCode::Call => {
                    let target = inst.a;
                    let argc = inst.b;
                    let local_count = self.mod_.functions[target].local_count;
                    let mut locals = vec![Value::Null; local_count];
                    for i in (0..argc).rev() {
                        let v = self.pop()?;
                        if i < locals.len() {
                            locals[i] = v;
                        }
                    }
                    self.frames.push(Frame {
                        fn_idx: target,
                        pc: 0,
                        locals,
                    });
                }
                OpCode::CallMethod => {
                    let mname = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid method name constant".to_string()),
                    };
                    let argc = inst.b;
                    let mut args = vec![Value::Null; argc];
                    for i in (0..argc).rev() {
                        args[i] = self.pop()?;
                    }
                    let cls_name = match &args[0] {
                        Value::Object(o) => o.lock().unwrap().class_name.clone(),
                        _ => return Err(format!("cannot call method '{}' on non-object", mname)),
                    };
                    let target = self
                        .mod_
                        .classes
                        .get(&cls_name)
                        .and_then(|c| c.methods.get(&mname).copied())
                        .ok_or_else(|| format!("class '{}' has no method '{}'", cls_name, mname))?;
                    let local_count = self.mod_.functions[target].local_count;
                    let mut locals = vec![Value::Null; local_count];
                    for (i, a) in args.into_iter().enumerate() {
                        if i < locals.len() {
                            locals[i] = a;
                        }
                    }
                    self.frames.push(Frame {
                        fn_idx: target,
                        pc: 0,
                        locals,
                    });
                }
                OpCode::CallNative => {
                    let name = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid native name constant".to_string()),
                    };
                    let argc = inst.b;
                    let mut args = vec![Value::Null; argc];
                    for i in (0..argc).rev() {
                        args[i] = self.pop()?;
                    }
                    let res = self.call_native(&name, args)?;
                    if self.exited {
                        return Ok(Value::Null);
                    }
                    self.stack.push(res);
                }
                OpCode::MakeClosure => {
                    let target = inst.a;
                    let cap_count = inst.b;
                    let mut captures = vec![Value::Null; cap_count];
                    for i in (0..cap_count).rev() {
                        captures[i] = self.pop()?;
                    }
                    self.stack.push(Value::Closure {
                        fn_idx: target,
                        captures,
                    });
                }
                OpCode::CallIndirect => {
                    let argc = inst.a;
                    let mut args = vec![Value::Null; argc];
                    for i in (0..argc).rev() {
                        args[i] = self.pop()?;
                    }
                    let callee = self.pop()?;
                    match callee {
                        Value::Closure { fn_idx: target, captures } => {
                            let local_count = self.mod_.functions[target].local_count;
                            let mut locals = vec![Value::Null; local_count];
                            for (i, a) in args.into_iter().enumerate() {
                                if i < locals.len() {
                                    locals[i] = a;
                                }
                            }
                            let cap_start = self.mod_.functions[target].arity;
                            for (i, c) in captures.into_iter().enumerate() {
                                if cap_start + i < locals.len() {
                                    locals[cap_start + i] = c;
                                }
                            }
                            self.frames.push(Frame {
                                fn_idx: target,
                                pc: 0,
                                locals,
                            });
                        }
                        _ => return Err("runtime error: attempted to call non-function value".to_string()),
                    }
                }
                OpCode::NewChan => {
                    let cap = match self.pop()? {
                        Value::Int(i) if i > 0 => i as usize,
                        _ => 0,
                    };
                    self.stack.push(Value::Chan(ChanState::new(cap)));
                }
                OpCode::Spawn => {
                    let target = inst.a;
                    let cap_count = inst.b;
                    let mut captures = vec![Value::Null; cap_count];
                    for i in (0..cap_count).rev() {
                        captures[i] = self.pop()?;
                    }
                    let task = TaskState::new();
                    let task_clone = task.clone();
                    let mod_clone = self.mod_.clone();
                    std::thread::spawn(move || {
                        let mut child = Vm::new(mod_clone);
                        let local_count = child.mod_.functions[target].local_count;
                        let mut locals = vec![Value::Null; local_count];
                        for (i, c) in captures.into_iter().enumerate() {
                            if i < locals.len() {
                                locals[i] = c;
                            }
                        }
                        child.frames.push(Frame {
                            fn_idx: target,
                            pc: 0,
                            locals,
                        });
                        let res = child.run_loop();
                        task_clone.complete(res);
                    });
                    self.stack.push(Value::Task(task));
                }
                OpCode::IsType => {
                    let type_name = match &self.mod_.functions[fn_idx].constants[inst.a] {
                        Value::Str(s) => s.clone(),
                        _ => return Err("invalid type name constant".to_string()),
                    };
                    let val = self.pop()?;
                    let matched = match val {
                        Value::Object(o) => o.lock().unwrap().class_name == type_name,
                        Value::Int(_) => type_name == "int",
                        Value::Float(_) => type_name == "float",
                        Value::Bool(_) => type_name == "bool",
                        Value::Char(_) => type_name == "char",
                        Value::Str(_) => type_name == "string",
                        Value::List(_) => type_name == "List",
                        Value::Map(_) => type_name == "Map",
                        _ => false,
                    };
                    self.stack.push(Value::Bool(matched));
                }
                OpCode::Return => {
                    let ret = self.pop().unwrap_or(Value::Null);
                    self.frames.pop();
                    if self.frames.is_empty() {
                        return Ok(ret);
                    }
                    self.stack.push(ret);
                }
                OpCode::Propagate => {
                    let v = self.pop()?;
                    if matches!(v, Value::Error(_)) {
                        self.frames.pop();
                        if self.frames.is_empty() {
                            return Ok(v);
                        }
                        self.stack.push(v);
                    } else {
                        self.stack.push(v);
                    }
                }
            }
        }
    }

    fn call_native(&mut self, name: &str, args: Vec<Value>) -> Result<Value, String> {
        match name {
            "system.console.writeLine" => {
                let s = format!("{}\n", args.first().map(|v| v.to_string()).unwrap_or_default());
                self.stdout.extend_from_slice(s.as_bytes());
                Ok(Value::Null)
            }
            "system.console.write" => {
                let s = args.first().map(|v| v.to_string()).unwrap_or_default();
                self.stdout.extend_from_slice(s.as_bytes());
                Ok(Value::Null)
            }
            "system.console.errorLine" => {
                let s = format!("{}\n", args.first().map(|v| v.to_string()).unwrap_or_default());
                self.stderr.extend_from_slice(s.as_bytes());
                Ok(Value::Null)
            }
            "system.console.error" => {
                let s = args.first().map(|v| v.to_string()).unwrap_or_default();
                self.stderr.extend_from_slice(s.as_bytes());
                Ok(Value::Null)
            }
            "system.convert.toString" => Ok(Value::Str(args.first().map(|v| v.to_string()).unwrap_or_default())),
            "system.convert.len" => match args.first() {
                Some(Value::Str(s)) => Ok(Value::Int(s.len() as i64)),
                Some(Value::List(l)) => Ok(Value::Int(l.lock().unwrap().len() as i64)),
                Some(Value::Map(m)) => Ok(Value::Int(m.lock().unwrap().len() as i64)),
                _ => Ok(Value::Int(0)),
            },
            "__list_Add" => {
                if let Value::List(l) = &args[0] {
                    l.lock().unwrap().push(args[1].clone());
                }
                Ok(Value::Null)
            }
            "__list_Len" => {
                if let Value::List(l) = &args[0] {
                    return Ok(Value::Int(l.lock().unwrap().len() as i64));
                }
                Ok(Value::Int(0))
            }
            "__list_Pop" => {
                if let Value::List(l) = &args[0] {
                    return Ok(l.lock().unwrap().pop().unwrap_or(Value::Null));
                }
                Ok(Value::Null)
            }
            "__list_Clear" => {
                if let Value::List(l) = &args[0] {
                    l.lock().unwrap().clear();
                }
                Ok(Value::Null)
            }
            "__list_Contains" => {
                if let Value::List(l) = &args[0] {
                    return Ok(Value::Bool(l.lock().unwrap().iter().any(|x| x.equals(&args[1]))));
                }
                Ok(Value::Bool(false))
            }
            "__map_Set" => {
                if let Value::Map(m) = &args[0] {
                    m.lock().unwrap().insert(args[1].map_key(), args[2].clone());
                }
                Ok(Value::Null)
            }
            "__map_Get" => {
                if let Value::Map(m) = &args[0] {
                    return Ok(m.lock().unwrap().get(&args[1].map_key()).cloned().unwrap_or(Value::Null));
                }
                Ok(Value::Null)
            }
            "__map_ContainsKey" => {
                if let Value::Map(m) = &args[0] {
                    return Ok(Value::Bool(m.lock().unwrap().contains_key(&args[1].map_key())));
                }
                Ok(Value::Bool(false))
            }
            "__map_Remove" => {
                if let Value::Map(m) = &args[0] {
                    return Ok(Value::Bool(m.lock().unwrap().remove(&args[1].map_key()).is_some()));
                }
                Ok(Value::Bool(false))
            }
            "__map_Keys" => {
                if let Value::Map(m) = &args[0] {
                    let keys: Vec<Value> = m
                        .lock().unwrap()
                        .keys()
                        .map(|k| {
                            if let Some(s) = k.strip_prefix("s:") {
                                Value::Str(s.to_string())
                            } else if let Some(i) = k.strip_prefix("i:") {
                                Value::Int(i.parse().unwrap_or(0))
                            } else {
                                Value::Str(k.clone())
                            }
                        })
                        .collect();
                    return Ok(Value::List(Arc::new(Mutex::new(keys))));
                }
                Ok(Value::List(Arc::new(Mutex::new(Vec::new()))))
            }
            "system.io.readFile" => {
                let path = args[0].to_string();
                match std::fs::read_to_string(&path) {
                    Ok(s) => Ok(Value::Str(s)),
                    Err(e) => Ok(io_err_value(e)),
                }
            }
            "system.io.writeFile" => {
                let path = args[0].to_string();
                let content = args[1].to_string();
                match std::fs::write(&path, content) {
                    Ok(()) => Ok(Value::Null),
                    Err(e) => Ok(io_err_value(e)),
                }
            }
            "system.io.appendFile" => {
                use std::io::Write;
                let path = args[0].to_string();
                let content = args[1].to_string();
                match std::fs::OpenOptions::new().create(true).append(true).open(&path) {
                    Ok(mut f) => match f.write_all(content.as_bytes()) {
                        Ok(()) => Ok(Value::Null),
                        Err(e) => Ok(io_err_value(e)),
                    },
                    Err(e) => Ok(io_err_value(e)),
                }
            }
            "system.io.fileExists" => Ok(Value::Bool(std::path::Path::new(&args[0].to_string()).exists())),
            "system.io.removeFile" => match std::fs::remove_file(args[0].to_string()) {
                Ok(()) => Ok(Value::Null),
                Err(e) => Ok(io_err_value(e)),
            },
            "system.io.listDir" => match std::fs::read_dir(args[0].to_string()) {
                Ok(rd) => {
                    let mut out = Vec::new();
                    for e in rd.flatten() {
                        out.push(Value::Str(e.file_name().to_string_lossy().to_string()));
                    }
                    Ok(Value::List(Arc::new(Mutex::new(out))))
                }
                Err(e) => Ok(io_err_value(e)),
            },
            "system.io.mkdir" => match std::fs::create_dir_all(args[0].to_string()) {
                Ok(()) => Ok(Value::Null),
                Err(e) => Ok(io_err_value(e)),
            },
            "system.io.isDir" => Ok(Value::Bool(std::path::Path::new(&args[0].to_string()).is_dir())),
            "system.io.pathJoin" => {
                let p = std::path::Path::new(&args[0].to_string()).join(args[1].to_string());
                Ok(Value::Str(p.to_string_lossy().replace('\\', "/")))
            }
            "system.convert.parseInt" => {
                let s = args[0].to_string();
                match s.trim().parse::<i64>() {
                    Ok(n) => Ok(Value::Int(n)),
                    Err(_) => Ok(Value::Error(Box::new(Value::Enum {
                        enum_name: "ParseError".to_string(),
                        variant: "InvalidFormat".to_string(),
                        ordinal: 0,
                    }))),
                }
            }
            "system.convert.parseFloat" => {
                let s = args[0].to_string();
                match s.trim().parse::<f64>() {
                    Ok(f) => Ok(Value::Float(f)),
                    Err(_) => Ok(Value::Error(Box::new(Value::Enum {
                        enum_name: "ParseError".to_string(),
                        variant: "InvalidFormat".to_string(),
                        ordinal: 0,
                    }))),
                }
            }
            "system.environment.args" => {
                let items: Vec<Value> = std::env::args().skip(1).map(Value::Str).collect();
                Ok(Value::List(Arc::new(Mutex::new(items))))
            }
            "system.environment.getEnv" => match std::env::var(args[0].to_string()) {
                Ok(v) => Ok(Value::Str(v)),
                Err(_) => Ok(Value::Null),
            },
            "system.environment.exit" => {
                let code = match args.first() {
                    Some(Value::Int(i)) => *i,
                    _ => 0,
                };
                self.exited = true;
                self.exit_code = code;
                Ok(Value::Null)
            }
            "system.environment.nowMs" | "system.dateTime.nowMs" => {
                let ms = std::time::SystemTime::now()
                    .duration_since(std::time::UNIX_EPOCH)
                    .map(|d| d.as_millis() as i64)
                    .unwrap_or(0);
                Ok(Value::Int(ms))
            }
            "system.environment.sleep" => {
                if let Some(Value::Int(ms)) = args.first() {
                    if *ms > 0 {
                        std::thread::sleep(std::time::Duration::from_millis(*ms as u64));
                    }
                }
                Ok(Value::Null)
            }
            "system.environment.randInt" => {
                let lo = match args.first() {
                    Some(Value::Int(i)) => *i,
                    _ => 0,
                };
                let hi = match args.get(1) {
                    Some(Value::Int(i)) => *i,
                    _ => lo,
                };
                if hi <= lo {
                    return Ok(Value::Int(lo));
                }
                let nanos = std::time::SystemTime::now()
                    .duration_since(std::time::UNIX_EPOCH)
                    .map(|d| d.as_nanos() as u64)
                    .unwrap_or(1);
                let mut x = nanos ^ (nanos << 13);
                x ^= x >> 7;
                x ^= x << 17;
                let span = (hi - lo) as u64;
                Ok(Value::Int(lo + (x % span) as i64))
            }
            "system.text.regularExpressions.isMatch" => Ok(Value::Bool(crate::regex_mod::is_match(
                &args[0].to_string(),
                &args[1].to_string(),
            ))),
            "system.text.regularExpressions.find" => match crate::regex_mod::find(&args[0].to_string(), &args[1].to_string()) {
                Some(s) => Ok(Value::Str(s)),
                None => Ok(Value::Null),
            },
            "system.text.regularExpressions.findAll" => {
                let items = crate::regex_mod::find_all(&args[0].to_string(), &args[1].to_string())
                    .into_iter()
                    .map(Value::Str)
                    .collect();
                Ok(Value::List(Arc::new(Mutex::new(items))))
            }
            "system.text.regularExpressions.replace" => Ok(Value::Str(crate::regex_mod::replace(
                &args[0].to_string(),
                &args[1].to_string(),
                &args[2].to_string(),
            ))),
            "system.text.regularExpressions.split" => {
                let items = crate::regex_mod::split(&args[0].to_string(), &args[1].to_string())
                    .into_iter()
                    .map(Value::Str)
                    .collect();
                Ok(Value::List(Arc::new(Mutex::new(items))))
            }
            "system.security.cryptography.sha256Hex" => Ok(Value::Str(crate::crypto::sha256_hex(args[0].to_string().as_bytes()))),
            "system.security.cryptography.base64Encode" => Ok(Value::Str(crate::crypto::base64_encode(args[0].to_string().as_bytes()))),
            "system.security.cryptography.base64Decode" => Ok(Value::Str(crate::crypto::base64_decode(&args[0].to_string()))),
            "system.net.http.get" => {
                let u = args[0].to_string();
                match crate::http::get(&u) {
                    Ok(body) => Ok(Value::Str(body)),
                    Err(crate::http::HttpErr::InvalidUrl) => Ok(Value::Error(Box::new(Value::Enum {
                        enum_name: "HttpError".to_string(),
                        variant: "InvalidUrl".to_string(),
                        ordinal: 0,
                    }))),
                    Err(crate::http::HttpErr::RequestFailed) => Ok(Value::Error(Box::new(Value::Enum {
                        enum_name: "HttpError".to_string(),
                        variant: "RequestFailed".to_string(),
                        ordinal: 1,
                    }))),
                }
            }
            "system.net.http.post" => {
                let u = args[0].to_string();
                let ct = args.get(1).map(|v| v.to_string()).unwrap_or_default();
                let body = args.get(2).map(|v| v.to_string()).unwrap_or_default();
                match crate::http::post(&u, &ct, &body) {
                    Ok(resp) => Ok(Value::Str(resp)),
                    Err(crate::http::HttpErr::InvalidUrl) => Ok(Value::Error(Box::new(Value::Enum {
                        enum_name: "HttpError".to_string(),
                        variant: "InvalidUrl".to_string(),
                        ordinal: 0,
                    }))),
                    Err(crate::http::HttpErr::RequestFailed) => Ok(Value::Error(Box::new(Value::Enum {
                        enum_name: "HttpError".to_string(),
                        variant: "RequestFailed".to_string(),
                        ordinal: 1,
                    }))),
                }
            }
            "system.console.readLine" => {
                let mut line = String::new();
                match std::io::stdin().read_line(&mut line) {
                    Ok(0) => Ok(Value::Null),
                    Ok(_) => Ok(Value::Str(line.trim_end_matches(&['\r', '\n'][..]).to_string())),
                    Err(_) => Ok(Value::Null),
                }
            }
            "__map_Len" => {
                if let Value::Map(m) = &args[0] {
                    return Ok(Value::Int(m.lock().unwrap().len() as i64));
                }
                Ok(Value::Int(0))
            }
            "__str_Len" => {
                if let Value::Str(s) = &args[0] {
                    return Ok(Value::Int(s.len() as i64));
                }
                Ok(Value::Int(0))
            }
            "__str_Trim" => {
                if let Value::Str(s) = &args[0] {
                    return Ok(Value::Str(s.trim().to_string()));
                }
                Ok(Value::Str(String::new()))
            }
            "__str_ToUpper" => {
                if let Value::Str(s) = &args[0] {
                    return Ok(Value::Str(s.to_uppercase()));
                }
                Ok(Value::Str(String::new()))
            }
            "__str_ToLower" => {
                if let Value::Str(s) = &args[0] {
                    return Ok(Value::Str(s.to_lowercase()));
                }
                Ok(Value::Str(String::new()))
            }
            "__str_Contains" => {
                if let (Value::Str(s), Value::Str(sub)) = (&args[0], &args[1]) {
                    return Ok(Value::Bool(s.contains(sub.as_str())));
                }
                Ok(Value::Bool(false))
            }
            "__str_StartsWith" => {
                if let (Value::Str(s), Value::Str(p)) = (&args[0], &args[1]) {
                    return Ok(Value::Bool(s.starts_with(p.as_str())));
                }
                Ok(Value::Bool(false))
            }
            "__str_EndsWith" => {
                if let (Value::Str(s), Value::Str(p)) = (&args[0], &args[1]) {
                    return Ok(Value::Bool(s.ends_with(p.as_str())));
                }
                Ok(Value::Bool(false))
            }
            "__str_Split" => {
                if let (Value::Str(s), Value::Str(sep)) = (&args[0], &args[1]) {
                    let parts = s.split(sep.as_str()).map(|p| Value::Str(p.to_string())).collect();
                    return Ok(Value::List(Arc::new(Mutex::new(parts))));
                }
                Ok(Value::List(Arc::new(Mutex::new(Vec::new()))))
            }
            "__task_Await" => match args.first() {
                Some(Value::Task(t)) => t.wait(),
                _ => Ok(Value::Null),
            },
            "__chan_Send" => {
                if let Some(Value::Chan(c)) = args.first() {
                    c.send(args.get(1).cloned().unwrap_or(Value::Null));
                }
                Ok(Value::Null)
            }
            "__chan_Recv" => match args.first() {
                Some(Value::Chan(c)) => Ok(c.recv().unwrap_or(Value::Null)),
                _ => Ok(Value::Null),
            },
            "__chan_Close" => {
                if let Some(Value::Chan(c)) = args.first() {
                    c.close();
                }
                Ok(Value::Null)
            }
            other => Err(format!("runtime error: unknown native function '{}'", other)),
        }
    }
}

fn io_err_value(err: std::io::Error) -> Value {
    let (variant, ordinal) = match err.kind() {
        std::io::ErrorKind::NotFound => ("NotFound", 0),
        std::io::ErrorKind::PermissionDenied => ("PermissionDenied", 1),
        _ => ("Failed", 2),
    };
    Value::Error(Box::new(Value::Enum {
        enum_name: "IoError".to_string(),
        variant: variant.to_string(),
        ordinal,
    }))
}
