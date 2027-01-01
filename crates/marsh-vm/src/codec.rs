use std::collections::HashMap;

use crate::bytecode::{ClassInfo, FieldDefault, FuncInfo, Instruction, Module, OpCode, Value};

const MAGIC: &[u8; 8] = b"MARSHBC\x01";

struct Writer {
    buf: Vec<u8>,
}

impl Writer {
    fn new() -> Self {
        Self { buf: Vec::new() }
    }

    fn u8(&mut self, v: u8) {
        self.buf.push(v);
    }

    fn bool(&mut self, v: bool) {
        self.u8(if v { 1 } else { 0 });
    }

    fn u32(&mut self, v: u32) {
        self.buf.extend_from_slice(&v.to_le_bytes());
    }

    fn u64(&mut self, v: u64) {
        self.buf.extend_from_slice(&v.to_le_bytes());
    }

    fn i64(&mut self, v: i64) {
        self.buf.extend_from_slice(&v.to_le_bytes());
    }

    fn f64(&mut self, v: f64) {
        self.buf.extend_from_slice(&v.to_le_bytes());
    }

    fn str(&mut self, s: &str) {
        let bytes = s.as_bytes();
        self.u32(bytes.len() as u32);
        self.buf.extend_from_slice(bytes);
    }

    fn opt_str(&mut self, s: &Option<String>) {
        match s {
            Some(val) => {
                self.bool(true);
                self.str(val);
            }
            None => self.bool(false),
        }
    }
}

struct Reader<'a> {
    data: &'a [u8],
    pos: usize,
}

impl<'a> Reader<'a> {
    fn new(data: &'a [u8]) -> Self {
        Self { data, pos: 0 }
    }

    fn read_bytes(&mut self, n: usize) -> Result<&'a [u8], String> {
        if self.pos + n > self.data.len() {
            return Err("bytecode decode error: unexpected end of input".to_string());
        }
        let s = &self.data[self.pos..self.pos + n];
        self.pos += n;
        Ok(s)
    }

    fn u8(&mut self) -> Result<u8, String> {
        Ok(self.read_bytes(1)?[0])
    }

    fn bool(&mut self) -> Result<bool, String> {
        match self.u8()? {
            0 => Ok(false),
            1 => Ok(true),
            b => Err(format!("bytecode decode error: invalid bool byte {}", b)),
        }
    }

    fn u32(&mut self) -> Result<u32, String> {
        let b: [u8; 4] = self.read_bytes(4)?.try_into().unwrap();
        Ok(u32::from_le_bytes(b))
    }

    fn u64(&mut self) -> Result<u64, String> {
        let b: [u8; 8] = self.read_bytes(8)?.try_into().unwrap();
        Ok(u64::from_le_bytes(b))
    }

    fn i64(&mut self) -> Result<i64, String> {
        let b: [u8; 8] = self.read_bytes(8)?.try_into().unwrap();
        Ok(i64::from_le_bytes(b))
    }

    fn f64(&mut self) -> Result<f64, String> {
        let b: [u8; 8] = self.read_bytes(8)?.try_into().unwrap();
        Ok(f64::from_le_bytes(b))
    }

    fn str(&mut self) -> Result<String, String> {
        let len = self.u32()? as usize;
        let bytes = self.read_bytes(len)?;
        std::str::from_utf8(bytes)
            .map(|s| s.to_string())
            .map_err(|_| "bytecode decode error: invalid UTF-8 string".to_string())
    }

    fn opt_str(&mut self) -> Result<Option<String>, String> {
        if self.bool()? {
            Ok(Some(self.str()?))
        } else {
            Ok(None)
        }
    }
}

fn opcode_to_u8(op: OpCode) -> u8 {
    match op {
        OpCode::Const => 0,
        OpCode::Null => 1,
        OpCode::True => 2,
        OpCode::False => 3,
        OpCode::Pop => 4,
        OpCode::Dup => 5,
        OpCode::LoadLocal => 6,
        OpCode::StoreLocal => 7,
        OpCode::NewCell => 8,
        OpCode::GetCell => 9,
        OpCode::SetCell => 10,
        OpCode::NewObj => 11,
        OpCode::GetField => 12,
        OpCode::SetField => 13,
        OpCode::GetStatic => 14,
        OpCode::SetStatic => 15,
        OpCode::NewList => 16,
        OpCode::NewMap => 17,
        OpCode::NewTuple => 18,
        OpCode::GetIndex => 19,
        OpCode::SetIndex => 20,
        OpCode::Slice => 21,
        OpCode::Coalesce => 22,
        OpCode::Add => 23,
        OpCode::Sub => 24,
        OpCode::Mul => 25,
        OpCode::Div => 26,
        OpCode::Mod => 27,
        OpCode::Neg => 28,
        OpCode::Not => 29,
        OpCode::Eq => 30,
        OpCode::Neq => 31,
        OpCode::Lt => 32,
        OpCode::Lte => 33,
        OpCode::Gt => 34,
        OpCode::Gte => 35,
        OpCode::IsErr => 36,
        OpCode::UnwrapErr => 37,
        OpCode::MakeErr => 38,
        OpCode::Jump => 39,
        OpCode::JumpIfFalse => 40,
        OpCode::JumpIfTrue => 41,
        OpCode::Call => 42,
        OpCode::CallMethod => 43,
        OpCode::CallNative => 44,
        OpCode::MakeClosure => 45,
        OpCode::CallIndirect => 46,
        OpCode::Spawn => 47,
        OpCode::NewChan => 48,
        OpCode::IsType => 49,
        OpCode::Return => 50,
        OpCode::Propagate => 51,
    }
}

fn opcode_from_u8(b: u8) -> Result<OpCode, String> {
    Ok(match b {
        0 => OpCode::Const,
        1 => OpCode::Null,
        2 => OpCode::True,
        3 => OpCode::False,
        4 => OpCode::Pop,
        5 => OpCode::Dup,
        6 => OpCode::LoadLocal,
        7 => OpCode::StoreLocal,
        8 => OpCode::NewCell,
        9 => OpCode::GetCell,
        10 => OpCode::SetCell,
        11 => OpCode::NewObj,
        12 => OpCode::GetField,
        13 => OpCode::SetField,
        14 => OpCode::GetStatic,
        15 => OpCode::SetStatic,
        16 => OpCode::NewList,
        17 => OpCode::NewMap,
        18 => OpCode::NewTuple,
        19 => OpCode::GetIndex,
        20 => OpCode::SetIndex,
        21 => OpCode::Slice,
        22 => OpCode::Coalesce,
        23 => OpCode::Add,
        24 => OpCode::Sub,
        25 => OpCode::Mul,
        26 => OpCode::Div,
        27 => OpCode::Mod,
        28 => OpCode::Neg,
        29 => OpCode::Not,
        30 => OpCode::Eq,
        31 => OpCode::Neq,
        32 => OpCode::Lt,
        33 => OpCode::Lte,
        34 => OpCode::Gt,
        35 => OpCode::Gte,
        36 => OpCode::IsErr,
        37 => OpCode::UnwrapErr,
        38 => OpCode::MakeErr,
        39 => OpCode::Jump,
        40 => OpCode::JumpIfFalse,
        41 => OpCode::JumpIfTrue,
        42 => OpCode::Call,
        43 => OpCode::CallMethod,
        44 => OpCode::CallNative,
        45 => OpCode::MakeClosure,
        46 => OpCode::CallIndirect,
        47 => OpCode::Spawn,
        48 => OpCode::NewChan,
        49 => OpCode::IsType,
        50 => OpCode::Return,
        51 => OpCode::Propagate,
        other => return Err(format!("bytecode decode error: unknown opcode {}", other)),
    })
}

pub fn encode(mod_: &Module) -> Result<Vec<u8>, String> {
    let mut w = Writer::new();
    w.buf.extend_from_slice(MAGIC);

    match mod_.main_index {
        Some(idx) => {
            w.bool(true);
            w.u64(idx as u64);
        }
        None => w.bool(false),
    }

    w.u32(mod_.functions.len() as u32);
    for f in &mod_.functions {
        w.str(&f.name);
        w.u32(f.arity as u32);
        w.u32(f.local_count as u32);
        w.bool(f.is_test);
        w.opt_str(&f.test_name);
        w.bool(f.is_skip);
        w.opt_str(&f.skip_reason);

        w.u32(f.code.len() as u32);
        for (idx, inst) in f.code.iter().enumerate() {
            w.u8(opcode_to_u8(inst.op));
            w.u64(inst.a as u64);
            w.u64(inst.b as u64);
            w.u32(f.lines.get(idx).copied().unwrap_or(0) as u32);
        }

        w.u32(f.constants.len() as u32);
        for c in &f.constants {
            match c {
                Value::Null => w.u8(0),
                Value::Bool(b) => {
                    w.u8(1);
                    w.bool(*b);
                }
                Value::Int(i) => {
                    w.u8(2);
                    w.i64(*i);
                }
                Value::Float(fl) => {
                    w.u8(3);
                    w.f64(*fl);
                }
                Value::Char(ch) => {
                    w.u8(4);
                    w.u32(*ch as u32);
                }
                Value::Str(s) => {
                    w.u8(5);
                    w.str(s);
                }
                Value::Enum {
                    enum_name,
                    variant,
                    ordinal,
                } => {
                    w.u8(6);
                    w.str(enum_name);
                    w.str(variant);
                    w.u64(*ordinal as u64);
                }
                other => {
                    return Err(format!(
                        "bytecode encode error: unsupported constant value '{}'",
                        other
                    ));
                }
            }
        }
    }

    let mut fn_keys: Vec<&String> = mod_.func_index.keys().collect();
    fn_keys.sort();
    w.u32(fn_keys.len() as u32);
    for k in fn_keys {
        w.str(k);
        w.u64(mod_.func_index[k] as u64);
    }

    let mut cls_keys: Vec<&String> = mod_.classes.keys().collect();
    cls_keys.sort();
    w.u32(cls_keys.len() as u32);
    for k in cls_keys {
        let ci = &mod_.classes[k];
        w.str(&ci.name);
        w.bool(ci.is_record);
        w.u32(ci.field_names.len() as u32);
        for fn_name in &ci.field_names {
            w.str(fn_name);
        }
        w.u32(ci.field_defaults.len() as u32);
        for (fname, def) in &ci.field_defaults {
            w.str(fname);
            match def {
                FieldDefault::Null => w.u8(0),
                FieldDefault::Bool(b) => {
                    w.u8(1);
                    w.bool(*b);
                }
                FieldDefault::Int(i) => {
                    w.u8(2);
                    w.i64(*i);
                }
                FieldDefault::Float(fl) => {
                    w.u8(3);
                    w.f64(*fl);
                }
                FieldDefault::Str(s) => {
                    w.u8(4);
                    w.str(s);
                }
                FieldDefault::EmptyList => w.u8(5),
                FieldDefault::EmptyMap => w.u8(6),
            }
        }
        let mut mkeys: Vec<&String> = ci.methods.keys().collect();
        mkeys.sort();
        w.u32(mkeys.len() as u32);
        for mk in mkeys {
            w.str(mk);
            w.u64(ci.methods[mk] as u64);
        }
    }

    Ok(w.buf)
}

pub fn decode(data: &[u8]) -> Result<Module, String> {
    let mut r = Reader::new(data);
    let magic = r.read_bytes(8)?;
    if magic != MAGIC {
        return Err("bytecode decode error: invalid magic header or version".to_string());
    }

    let main_index = if r.bool()? {
        Some(r.u64()? as usize)
    } else {
        None
    };

    let fn_count = r.u32()? as usize;
    let mut functions = Vec::with_capacity(fn_count);
    for _ in 0..fn_count {
        let name = r.str()?;
        let arity = r.u32()? as usize;
        let local_count = r.u32()? as usize;
        let is_test = r.bool()?;
        let test_name = r.opt_str()?;
        let is_skip = r.bool()?;
        let skip_reason = r.opt_str()?;

        let code_len = r.u32()? as usize;
        let mut code = Vec::with_capacity(code_len);
        let mut lines = Vec::with_capacity(code_len);
        for _ in 0..code_len {
            let op = opcode_from_u8(r.u8()?)?;
            let a = r.u64()? as usize;
            let b = r.u64()? as usize;
            let line = r.u32()? as usize;
            code.push(Instruction::new(op, a, b));
            lines.push(line);
        }

        let const_len = r.u32()? as usize;
        let mut constants = Vec::with_capacity(const_len);
        for _ in 0..const_len {
            let tag = r.u8()?;
            let v = match tag {
                0 => Value::Null,
                1 => Value::Bool(r.bool()?),
                2 => Value::Int(r.i64()?),
                3 => Value::Float(r.f64()?),
                4 => {
                    let cp = r.u32()?;
                    let ch = char::from_u32(cp)
                        .ok_or_else(|| "bytecode decode error: invalid char".to_string())?;
                    Value::Char(ch)
                }
                5 => Value::Str(r.str()?),
                6 => Value::Enum {
                    enum_name: r.str()?,
                    variant: r.str()?,
                    ordinal: r.u64()? as usize,
                },
                other => return Err(format!("bytecode decode error: unknown const tag {}", other)),
            };
            constants.push(v);
        }

        functions.push(FuncInfo {
            name,
            arity,
            local_count,
            is_test,
            test_name,
            is_skip,
            skip_reason,
            code,
            lines,
            constants,
        });
    }

    let fn_idx_count = r.u32()? as usize;
    let mut func_index = HashMap::with_capacity(fn_idx_count);
    for _ in 0..fn_idx_count {
        let k = r.str()?;
        let v = r.u64()? as usize;
        func_index.insert(k, v);
    }

    let cls_count = r.u32()? as usize;
    let mut classes = HashMap::with_capacity(cls_count);
    for _ in 0..cls_count {
        let name = r.str()?;
        let is_record = r.bool()?;
        let field_count = r.u32()? as usize;
        let mut field_names = Vec::with_capacity(field_count);
        for _ in 0..field_count {
            field_names.push(r.str()?);
        }
        let def_count = r.u32()? as usize;
        let mut field_defaults = Vec::with_capacity(def_count);
        for _ in 0..def_count {
            let fname = r.str()?;
            let def = match r.u8()? {
                0 => FieldDefault::Null,
                1 => FieldDefault::Bool(r.bool()?),
                2 => FieldDefault::Int(r.i64()?),
                3 => FieldDefault::Float(r.f64()?),
                4 => FieldDefault::Str(r.str()?),
                5 => FieldDefault::EmptyList,
                6 => FieldDefault::EmptyMap,
                other => {
                    return Err(format!(
                        "bytecode decode error: unknown field default tag {}",
                        other
                    ))
                }
            };
            field_defaults.push((fname, def));
        }
        let method_count = r.u32()? as usize;
        let mut methods = HashMap::with_capacity(method_count);
        for _ in 0..method_count {
            let mk = r.str()?;
            let mv = r.u64()? as usize;
            methods.insert(mk, mv);
        }
        classes.insert(
            name.clone(),
            ClassInfo {
                name,
                is_record,
                field_names,
                field_defaults,
                methods,
            },
        );
    }

    Ok(Module {
        functions,
        func_index,
        classes,
        main_index,
    })
}
