use std::collections::{HashMap, VecDeque};
use std::fmt;
use std::sync::{Arc, Condvar, Mutex};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum OpCode {
    Const,
    Null,
    True,
    False,
    Pop,
    Dup,
    LoadLocal,
    StoreLocal,
    NewCell,
    GetCell,
    SetCell,
    NewObj,
    GetField,
    SetField,
    GetStatic,
    SetStatic,
    NewList,
    NewMap,
    NewTuple,
    GetIndex,
    SetIndex,
    Slice,
    Coalesce,
    Add,
    Sub,
    Mul,
    Div,
    Mod,
    Neg,
    Not,
    Eq,
    Neq,
    Lt,
    Lte,
    Gt,
    Gte,
    IsErr,
    UnwrapErr,
    MakeErr,
    Jump,
    JumpIfFalse,
    JumpIfTrue,
    Call,
    CallMethod,
    CallNative,
    MakeClosure,
    CallIndirect,
    Spawn,
    NewChan,
    IsType,
    Return,
    Propagate,
}

#[derive(Debug, Clone, Copy)]
pub struct Instruction {
    pub op: OpCode,
    pub a: usize,
    pub b: usize,
}

impl Instruction {
    pub fn new(op: OpCode, a: usize, b: usize) -> Self {
        Self { op, a, b }
    }
}

#[derive(Debug, Clone)]
pub struct ObjectVal {
    pub class_name: String,
    pub is_record: bool,
    pub fields: HashMap<String, Value>,
}

#[derive(Debug)]
pub struct TaskState {
    res: Mutex<Option<Result<Value, String>>>,
    cvar: Condvar,
}

impl TaskState {
    pub fn new() -> Arc<Self> {
        Arc::new(Self {
            res: Mutex::new(None),
            cvar: Condvar::new(),
        })
    }

    pub fn complete(&self, r: Result<Value, String>) {
        let mut guard = self.res.lock().unwrap();
        *guard = Some(r);
        self.cvar.notify_all();
    }

    pub fn wait(&self) -> Result<Value, String> {
        let mut guard = self.res.lock().unwrap();
        while guard.is_none() {
            guard = self.cvar.wait(guard).unwrap();
        }
        guard.as_ref().unwrap().clone()
    }
}

#[derive(Debug)]
struct ChanInner {
    queue: VecDeque<Value>,
    closed: bool,
}

#[derive(Debug)]
pub struct ChanState {
    inner: Mutex<ChanInner>,
    cvar: Condvar,
    cap: usize,
}

impl ChanState {
    pub fn new(cap: usize) -> Arc<Self> {
        Arc::new(Self {
            inner: Mutex::new(ChanInner {
                queue: VecDeque::new(),
                closed: false,
            }),
            cvar: Condvar::new(),
            cap,
        })
    }

    pub fn send(&self, v: Value) {
        let mut guard = self.inner.lock().unwrap();
        if self.cap > 0 {
            while guard.queue.len() >= self.cap && !guard.closed {
                guard = self.cvar.wait(guard).unwrap();
            }
        }
        if !guard.closed {
            guard.queue.push_back(v);
            self.cvar.notify_all();
        }
    }

    pub fn recv(&self) -> Option<Value> {
        let mut guard = self.inner.lock().unwrap();
        loop {
            if let Some(v) = guard.queue.pop_front() {
                self.cvar.notify_all();
                return Some(v);
            }
            if guard.closed {
                return None;
            }
            guard = self.cvar.wait(guard).unwrap();
        }
    }

    pub fn close(&self) {
        let mut guard = self.inner.lock().unwrap();
        guard.closed = true;
        self.cvar.notify_all();
    }
}

#[derive(Debug, Clone)]
pub enum Value {
    Null,
    Bool(bool),
    Int(i64),
    Float(f64),
    Char(char),
    Str(String),
    Enum {
        enum_name: String,
        variant: String,
        ordinal: usize,
    },
    Error(Box<Value>),
    Object(Arc<Mutex<ObjectVal>>),
    List(Arc<Mutex<Vec<Value>>>),
    Map(Arc<Mutex<HashMap<String, Value>>>),
    Tuple(Vec<Value>),
    Closure {
        fn_idx: usize,
        captures: Vec<Value>,
    },
    Task(Arc<TaskState>),
    Chan(Arc<ChanState>),
    Cell(Arc<Mutex<Value>>),
}

impl Value {
    pub fn map_key(&self) -> String {
        match self {
            Value::Str(s) => format!("s:{}", s),
            Value::Int(i) => format!("i:{}", i),
            Value::Bool(b) => format!("b:{}", b),
            Value::Char(c) => format!("c:{}", c),
            other => format!("o:{}", other),
        }
    }

    pub fn is_truthy(&self) -> bool {
        match self {
            Value::Bool(b) => *b,
            Value::Null => false,
            Value::Int(i) => *i != 0,
            _ => true,
        }
    }

    pub fn equals(&self, other: &Value) -> bool {
        match (self, other) {
            (Value::Null, Value::Null) => true,
            (Value::Bool(a), Value::Bool(b)) => a == b,
            (Value::Int(a), Value::Int(b)) => a == b,
            (Value::Float(a), Value::Float(b)) => a == b,
            (Value::Int(a), Value::Float(b)) => (*a as f64) == *b,
            (Value::Float(a), Value::Int(b)) => *a == (*b as f64),
            (Value::Char(a), Value::Char(b)) => a == b,
            (Value::Str(a), Value::Str(b)) => a == b,
            (
                Value::Enum { enum_name: ea, ordinal: oa, .. },
                Value::Enum { enum_name: eb, ordinal: ob, .. },
            ) => ea == eb && oa == ob,
            (Value::Error(a), Value::Error(b)) => a.equals(b),
            (Value::Error(a), b) => a.equals(b),
            (a, Value::Error(b)) => a.equals(b),
            (Value::Object(a), Value::Object(b)) => {
                if Arc::ptr_eq(a, b) {
                    return true;
                }
                let ab = a.lock().unwrap();
                let bb = b.lock().unwrap();
                if ab.is_record && bb.is_record && ab.class_name == bb.class_name {
                    if ab.fields.len() != bb.fields.len() {
                        return false;
                    }
                    return ab.fields.iter().all(|(k, v)| {
                        bb.fields.get(k).map(|bv| v.equals(bv)).unwrap_or(false)
                    });
                }
                false
            }
            _ => false,
        }
    }
}

impl fmt::Display for Value {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Value::Null => write!(f, "null"),
            Value::Bool(b) => write!(f, "{}", b),
            Value::Int(i) => write!(f, "{}", i),
            Value::Float(fl) => write!(f, "{}", fl),
            Value::Char(c) => write!(f, "{}", c),
            Value::Str(s) => write!(f, "{}", s),
            Value::Enum { enum_name, variant, .. } => write!(f, "{}.{}", enum_name, variant),
            Value::Error(inner) => write!(f, "{}", inner),
            Value::Object(o) => write!(f, "<{}>", o.lock().unwrap().class_name),
            Value::List(items) => {
                let parts: Vec<String> = items.lock().unwrap().iter().map(|v| v.to_string()).collect();
                write!(f, "[{}]", parts.join(", "))
            }
            Value::Map(m) => write!(f, "<Map len={}>", m.lock().unwrap().len()),
            Value::Tuple(items) => {
                let parts: Vec<String> = items.iter().map(|v| v.to_string()).collect();
                write!(f, "({})", parts.join(", "))
            }
            Value::Closure { fn_idx, .. } => write!(f, "<closure #{}>", fn_idx),
            Value::Task(_) => write!(f, "<Task>"),
            Value::Chan(_) => write!(f, "<Chan>"),
            Value::Cell(c) => write!(f, "{}", c.lock().unwrap()),
        }
    }
}

#[derive(Debug, Clone)]
pub struct FuncInfo {
    pub name: String,
    pub arity: usize,
    pub local_count: usize,
    pub is_test: bool,
    pub test_name: Option<String>,
    pub is_skip: bool,
    pub skip_reason: Option<String>,
    pub code: Vec<Instruction>,
    pub lines: Vec<usize>,
    pub constants: Vec<Value>,
}

impl FuncInfo {
    pub fn add_const(&mut self, v: Value) -> usize {
        let idx = self.constants.len();
        self.constants.push(v);
        idx
    }

    pub fn emit(&mut self, op: OpCode, a: usize, b: usize) -> usize {
        self.emit_line(op, a, b, 0)
    }

    pub fn emit_line(&mut self, op: OpCode, a: usize, b: usize, line: usize) -> usize {
        let idx = self.code.len();
        self.code.push(Instruction::new(op, a, b));
        self.lines.push(line);
        idx
    }

    pub fn patch(&mut self, idx: usize, target: usize) {
        self.code[idx].a = target;
    }
}

#[derive(Debug, Clone)]
pub enum FieldDefault {
    Null,
    Bool(bool),
    Int(i64),
    Float(f64),
    Str(String),
    EmptyList,
    EmptyMap,
}

#[derive(Debug, Clone)]
pub struct ClassInfo {
    pub name: String,
    pub is_record: bool,
    pub field_names: Vec<String>,
    pub field_defaults: Vec<(String, FieldDefault)>,
    pub methods: HashMap<String, usize>,
}

#[derive(Debug, Clone)]
pub struct Module {
    pub functions: Vec<FuncInfo>,
    pub func_index: HashMap<String, usize>,
    pub classes: HashMap<String, ClassInfo>,
    pub main_index: Option<usize>,
}
