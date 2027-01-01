use std::collections::{HashMap, HashSet};

use marsh_core::ir::*;
use marsh_frontend::TokenKind;

use crate::bytecode::{ClassInfo, FieldDefault, FuncInfo, Module, OpCode, Value};

pub fn compile(prog: &Program) -> Result<Module, String> {
    let mut mod_ = Module {
        functions: Vec::new(),
        func_index: HashMap::new(),
        classes: HashMap::new(),
        main_index: None,
    };

    // Reserve class method slots.
    for cls_name in &prog.class_order {
        let cls = &prog.classes[cls_name];
        let mut field_names = Vec::new();
        let mut field_defaults = Vec::new();
        let mut cur = Some(cls_name.as_str());
        while let Some(cn) = cur {
            if let Some(c) = prog.classes.get(cn) {
                for f in &c.fields {
                    if !f.is_static && !field_names.contains(&f.name) {
                        field_names.push(f.name.clone());
                        let def = match &f.init {
                            Some(e) => match &e.kind {
                                ExprKind::Int(i) => FieldDefault::Int(*i),
                                ExprKind::Float(fl) => FieldDefault::Float(*fl),
                                ExprKind::Bool(b) => FieldDefault::Bool(*b),
                                ExprKind::String(s) => FieldDefault::Str(s.clone()),
                                ExprKind::List(_) => FieldDefault::EmptyList,
                                ExprKind::Map(_) => FieldDefault::EmptyMap,
                                _ => FieldDefault::Null,
                            },
                            None => FieldDefault::Null,
                        };
                        field_defaults.push((f.name.clone(), def));
                    }
                }
                cur = c.base.as_deref();
            } else {
                break;
            }
        }
        let mut methods = HashMap::new();
        for m in &cls.methods {
            if m.is_abstract || m.is_extern {
                continue;
            }
            let full_name = format!("{}.{}", cls.name, m.name);
            let idx = mod_.functions.len();
            let arity = if m.is_static {
                m.params.len()
            } else {
                m.params.len() + 1
            };
            mod_.functions.push(FuncInfo {
                name: full_name.clone(),
                arity,
                local_count: 0,
                is_test: false,
                test_name: None,
                is_skip: false,
                skip_reason: None,
                code: Vec::new(),
                lines: Vec::new(),
                constants: Vec::new(),
            });
            mod_.func_index.insert(full_name, idx);
            methods.insert(m.name.clone(), idx);
        }
        mod_.classes.insert(
            cls.name.clone(),
            ClassInfo {
                name: cls.name.clone(),
                is_record: cls.is_record,
                field_names,
                field_defaults,
                methods,
            },
        );
    }

    // Reserve top-level function slots.
    for fn_name in &prog.func_order {
        let fn_def = &prog.functions[fn_name];
        let idx = mod_.functions.len();
        mod_.functions.push(FuncInfo {
            name: fn_def.name.clone(),
            arity: fn_def.params.len(),
            local_count: 0,
            is_test: fn_def.is_test,
            test_name: fn_def.test_name.clone(),
            is_skip: fn_def.is_skip,
            skip_reason: fn_def.skip_reason.clone(),
            code: Vec::new(),
            lines: Vec::new(),
            constants: Vec::new(),
        });
        mod_.func_index.insert(fn_def.name.clone(), idx);
        if fn_def.name == "main" {
            mod_.main_index = Some(idx);
        }
    }

    // Compile class methods.
    for cls_name in &prog.class_order {
        let cls = &prog.classes[cls_name];
        for m in &cls.methods {
            if m.is_abstract || m.is_extern {
                continue;
            }
            if let Some(ref body) = m.body {
                let fn_idx = mod_.classes[cls_name].methods[&m.name];
                let mut c = FnCompiler::new(&mod_.func_index, mod_.functions.len(), !m.is_static);
                if !m.is_static {
                    c.add_local("this");
                }
                for p in &m.params {
                    c.add_local(&p.name);
                }
                collect_captured_vars_in_block(body, &mut c.cell_locals);
                let mut fi = std::mem::replace(
                    &mut mod_.functions[fn_idx],
                    FuncInfo {
                        name: String::new(),
                        arity: 0,
                        local_count: 0,
                        is_test: false,
                        test_name: None,
                        is_skip: false,
                        skip_reason: None,
                        code: Vec::new(),
                lines: Vec::new(),
                        constants: Vec::new(),
                    },
                );
                c.wrap_param_cells(&mut fi, &HashSet::new());
                c.compile_block(&mut fi, body)?;
                c.emit_defers(&mut fi)?;
                fi.emit(OpCode::Null, 0, 0);
                fi.emit(OpCode::Return, 0, 0);
                fi.local_count = c.next_local;
                mod_.functions[fn_idx] = fi;
                mod_.functions.extend(c.extra_funcs);
            }
        }
    }

    // Compile top-level functions.
    for fn_name in &prog.func_order {
        let fn_def = &prog.functions[fn_name];
        let fn_idx = mod_.func_index[fn_name];
        let mut c = FnCompiler::new(&mod_.func_index, mod_.functions.len(), false);
        for p in &fn_def.params {
            c.add_local(&p.name);
        }
        collect_captured_vars_in_block(&fn_def.body, &mut c.cell_locals);
        let mut fi = std::mem::replace(
            &mut mod_.functions[fn_idx],
            FuncInfo {
                name: String::new(),
                arity: 0,
                local_count: 0,
                is_test: false,
                test_name: None,
                is_skip: false,
                skip_reason: None,
                code: Vec::new(),
                lines: Vec::new(),
                constants: Vec::new(),
            },
        );
        c.wrap_param_cells(&mut fi, &HashSet::new());
        c.compile_block(&mut fi, &fn_def.body)?;
        c.emit_defers(&mut fi)?;
        fi.emit(OpCode::Null, 0, 0);
        fi.emit(OpCode::Return, 0, 0);
        fi.local_count = c.next_local;
        mod_.functions[fn_idx] = fi;
        mod_.functions.extend(c.extra_funcs);
    }

    Ok(mod_)
}

struct FnCompiler<'a> {
    func_index: &'a HashMap<String, usize>,
    base_func_count: usize,
    extra_funcs: Vec<FuncInfo>,
    locals: HashMap<String, usize>,
    cell_locals: HashSet<String>,
    next_local: usize,
    in_method: bool,
    tmp_id: usize,
    defers: Vec<Stmt>,
}

impl<'a> FnCompiler<'a> {
    fn new(func_index: &'a HashMap<String, usize>, base_func_count: usize, in_method: bool) -> Self {
        Self {
            func_index,
            base_func_count,
            extra_funcs: Vec::new(),
            locals: HashMap::new(),
            cell_locals: HashSet::new(),
            next_local: 0,
            in_method,
            tmp_id: 0,
            defers: Vec::new(),
        }
    }

    fn emit_load_local(&self, fi: &mut FuncInfo, name: &str, slot: usize) {
        if self.cell_locals.contains(name) {
            fi.emit(OpCode::GetCell, slot, 0);
        } else {
            fi.emit(OpCode::LoadLocal, slot, 0);
        }
    }

    fn emit_store_local(&self, fi: &mut FuncInfo, name: &str, slot: usize) {
        if self.cell_locals.contains(name) {
            fi.emit(OpCode::SetCell, slot, 0);
        } else {
            fi.emit(OpCode::StoreLocal, slot, 0);
        }
    }

    fn emit_init_local(&self, fi: &mut FuncInfo, name: &str, slot: usize) {
        if self.cell_locals.contains(name) {
            fi.emit(OpCode::NewCell, 0, 0);
        }
        fi.emit(OpCode::StoreLocal, slot, 0);
    }

    fn wrap_param_cells(&self, fi: &mut FuncInfo, already_cells: &HashSet<String>) {
        let mut names: Vec<(&String, &usize)> = self.locals.iter().collect();
        names.sort_by_key(|(_, &slot)| slot);
        for (name, &slot) in names {
            if self.cell_locals.contains(name) && !already_cells.contains(name) {
                fi.emit(OpCode::LoadLocal, slot, 0);
                fi.emit(OpCode::NewCell, 0, 0);
                fi.emit(OpCode::StoreLocal, slot, 0);
            }
        }
    }

    fn emit_defers(&mut self, fi: &mut FuncInfo) -> Result<(), String> {
        let saved = std::mem::take(&mut self.defers);
        for st in saved.iter().rev() {
            self.compile_stmt(fi, st)?;
        }
        self.defers = saved;
        Ok(())
    }

    fn add_local(&mut self, name: &str) -> usize {
        let slot = self.next_local;
        self.next_local += 1;
        self.locals.insert(name.to_string(), slot);
        slot
    }

    fn fresh_temp(&mut self) -> usize {
        self.tmp_id += 1;
        let slot = self.next_local;
        self.next_local += 1;
        slot
    }

    fn compile_block(&mut self, fi: &mut FuncInfo, block: &Block) -> Result<(), String> {
        for st in &block.stmts {
            self.compile_stmt(fi, st)?;
        }
        Ok(())
    }

    fn compile_stmt(&mut self, fi: &mut FuncInfo, st: &Stmt) -> Result<(), String> {
        match st {
            Stmt::Block(b) => self.compile_block(fi, b),
            Stmt::VarDecl { name, names, init, .. } => {
                if !names.is_empty() {
                    if let Some(ref e) = init {
                        self.compile_expr(fi, e)?;
                    } else {
                        fi.emit(OpCode::Null, 0, 0);
                    }
                    let tup_slot = self.fresh_temp();
                    fi.emit(OpCode::StoreLocal, tup_slot, 0);
                    for (i, n) in names.iter().enumerate() {
                        fi.emit(OpCode::LoadLocal, tup_slot, 0);
                        let ic = fi.add_const(Value::Int(i as i64));
                        fi.emit(OpCode::Const, ic, 0);
                        fi.emit(OpCode::GetIndex, 0, 0);
                        let slot = self.add_local(n);
                        self.emit_init_local(fi, n, slot);
                    }
                    return Ok(());
                }
                if let Some(ref e) = init {
                    self.compile_expr(fi, e)?;
                } else {
                    fi.emit(OpCode::Null, 0, 0);
                }
                let slot = self.add_local(name);
                self.emit_init_local(fi, name, slot);
                Ok(())
            }
            Stmt::Assign { target, op, value } => {
                if *op == TokenKind::Assign {
                    self.compile_assign_target(fi, target, value)
                } else {
                    self.compile_expr(fi, target)?;
                    self.compile_expr(fi, value)?;
                    let bin_op = match op {
                        TokenKind::PlusEq => OpCode::Add,
                        TokenKind::MinusEq => OpCode::Sub,
                        TokenKind::StarEq => OpCode::Mul,
                        TokenKind::SlashEq => OpCode::Div,
                        TokenKind::PercentEq => OpCode::Mod,
                        _ => OpCode::Add,
                    };
                    fi.emit(bin_op, 0, 0);
                    let tmp = self.fresh_temp();
                    fi.emit(OpCode::StoreLocal, tmp, 0);
                    self.store_target_from_slot(fi, target, tmp)
                }
            }
            Stmt::Expr(e) => {
                self.compile_expr(fi, e)?;
                fi.emit(OpCode::Pop, 0, 0);
                Ok(())
            }
            Stmt::If { cond, then_block, else_stmt } => {
                self.compile_expr(fi, cond)?;
                let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                self.compile_block(fi, then_block)?;
                if let Some(ref es) = else_stmt {
                    let je = fi.emit(OpCode::Jump, 0, 0);
                    fi.patch(jf, fi.code.len());
                    self.compile_stmt(fi, es)?;
                    fi.patch(je, fi.code.len());
                } else {
                    fi.patch(jf, fi.code.len());
                }
                Ok(())
            }
            Stmt::While { cond, body } => {
                let start = fi.code.len();
                self.compile_expr(fi, cond)?;
                let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                self.compile_block(fi, body)?;
                fi.emit(OpCode::Jump, start, 0);
                fi.patch(jf, fi.code.len());
                Ok(())
            }
            Stmt::For { init, cond, post, body } => {
                if let Some(ref i) = init {
                    self.compile_stmt(fi, i)?;
                }
                let start = fi.code.len();
                let mut jf = None;
                if let Some(ref c) = cond {
                    self.compile_expr(fi, c)?;
                    jf = Some(fi.emit(OpCode::JumpIfFalse, 0, 0));
                }
                self.compile_block(fi, body)?;
                if let Some(ref p) = post {
                    self.compile_stmt(fi, p)?;
                }
                fi.emit(OpCode::Jump, start, 0);
                if let Some(j) = jf {
                    fi.patch(j, fi.code.len());
                }
                Ok(())
            }
            Stmt::ForEach { name, names, iterable, range_start, range_end, body, .. } => {
                if let (Some(rs), Some(re)) = (range_start, range_end) {
                    self.compile_expr(fi, rs)?;
                    let idx_slot = self.add_local(name);
                    fi.emit(OpCode::StoreLocal, idx_slot, 0);
                    self.compile_expr(fi, re)?;
                    let end_slot = self.fresh_temp();
                    fi.emit(OpCode::StoreLocal, end_slot, 0);
                    let start = fi.code.len();
                    fi.emit(OpCode::LoadLocal, idx_slot, 0);
                    fi.emit(OpCode::LoadLocal, end_slot, 0);
                    fi.emit(OpCode::Lt, 0, 0);
                    let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                    self.compile_block(fi, body)?;
                    fi.emit(OpCode::LoadLocal, idx_slot, 0);
                    let one = fi.add_const(Value::Int(1));
                    fi.emit(OpCode::Const, one, 0);
                    fi.emit(OpCode::Add, 0, 0);
                    fi.emit(OpCode::StoreLocal, idx_slot, 0);
                    fi.emit(OpCode::Jump, start, 0);
                    fi.patch(jf, fi.code.len());
                    return Ok(());
                }
                if let Some(it) = iterable {
                    if matches!(it.ty, Type::Map(_, _)) && names.len() == 2 {
                        self.compile_expr(fi, it)?;
                        let map_slot = self.fresh_temp();
                        fi.emit(OpCode::StoreLocal, map_slot, 0);
                        fi.emit(OpCode::LoadLocal, map_slot, 0);
                        let keys_name = fi.add_const(Value::Str("__map_Keys".to_string()));
                        fi.emit(OpCode::CallNative, keys_name, 1);
                        let keys_slot = self.fresh_temp();
                        fi.emit(OpCode::StoreLocal, keys_slot, 0);
                        let idx_slot = self.fresh_temp();
                        let zero = fi.add_const(Value::Int(0));
                        fi.emit(OpCode::Const, zero, 0);
                        fi.emit(OpCode::StoreLocal, idx_slot, 0);
                        let k_slot = self.add_local(&names[0]);
                        let v_slot = self.add_local(&names[1]);
                        let start = fi.code.len();
                        fi.emit(OpCode::LoadLocal, idx_slot, 0);
                        fi.emit(OpCode::LoadLocal, keys_slot, 0);
                        let len_name = fi.add_const(Value::Str("system.convert.len".to_string()));
                        fi.emit(OpCode::CallNative, len_name, 1);
                        fi.emit(OpCode::Lt, 0, 0);
                        let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                        fi.emit(OpCode::LoadLocal, keys_slot, 0);
                        fi.emit(OpCode::LoadLocal, idx_slot, 0);
                        fi.emit(OpCode::GetIndex, 0, 0);
                        self.emit_init_local(fi, &names[0], k_slot);
                        fi.emit(OpCode::LoadLocal, map_slot, 0);
                        self.emit_load_local(fi, &names[0], k_slot);
                        fi.emit(OpCode::GetIndex, 0, 0);
                        self.emit_init_local(fi, &names[1], v_slot);
                        self.compile_block(fi, body)?;
                        fi.emit(OpCode::LoadLocal, idx_slot, 0);
                        let one = fi.add_const(Value::Int(1));
                        fi.emit(OpCode::Const, one, 0);
                        fi.emit(OpCode::Add, 0, 0);
                        fi.emit(OpCode::StoreLocal, idx_slot, 0);
                        fi.emit(OpCode::Jump, start, 0);
                        fi.patch(jf, fi.code.len());
                        return Ok(());
                    }
                    if matches!(it.ty, Type::Chan(_)) {
                        self.compile_expr(fi, it)?;
                        let ch_slot = self.fresh_temp();
                        fi.emit(OpCode::StoreLocal, ch_slot, 0);
                        let item_slot = if names.is_empty() {
                            self.add_local(name)
                        } else {
                            self.fresh_temp()
                        };
                        let name_slots: Vec<(String, usize)> = names
                            .iter()
                            .map(|n| (n.clone(), self.add_local(n)))
                            .collect();
                        let start = fi.code.len();
                        fi.emit(OpCode::LoadLocal, ch_slot, 0);
                        let recv_name = fi.add_const(Value::Str("__chan_Recv".to_string()));
                        fi.emit(OpCode::CallNative, recv_name, 1);
                        fi.emit(OpCode::StoreLocal, item_slot, 0);
                        fi.emit(OpCode::LoadLocal, item_slot, 0);
                        fi.emit(OpCode::Null, 0, 0);
                        fi.emit(OpCode::Neq, 0, 0);
                        let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                        for (i, (n, s)) in name_slots.iter().enumerate() {
                            fi.emit(OpCode::LoadLocal, item_slot, 0);
                            let ic = fi.add_const(Value::Int(i as i64));
                            fi.emit(OpCode::Const, ic, 0);
                            fi.emit(OpCode::GetIndex, 0, 0);
                            self.emit_init_local(fi, n, *s);
                        }
                        self.compile_block(fi, body)?;
                        fi.emit(OpCode::Jump, start, 0);
                        fi.patch(jf, fi.code.len());
                        return Ok(());
                    }
                    self.compile_expr(fi, it)?;
                    let list_slot = self.fresh_temp();
                    fi.emit(OpCode::StoreLocal, list_slot, 0);
                    let idx_slot = self.fresh_temp();
                    let zero = fi.add_const(Value::Int(0));
                    fi.emit(OpCode::Const, zero, 0);
                    fi.emit(OpCode::StoreLocal, idx_slot, 0);
                    let item_slot = if names.is_empty() {
                        self.add_local(name)
                    } else {
                        self.fresh_temp()
                    };
                    let name_slots: Vec<(String, usize)> = names
                        .iter()
                        .map(|n| (n.clone(), self.add_local(n)))
                        .collect();
                    let start = fi.code.len();
                    fi.emit(OpCode::LoadLocal, idx_slot, 0);
                    fi.emit(OpCode::LoadLocal, list_slot, 0);
                    let len_name = fi.add_const(Value::Str("system.convert.len".to_string()));
                    fi.emit(OpCode::CallNative, len_name, 1);
                    fi.emit(OpCode::Lt, 0, 0);
                    let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                    fi.emit(OpCode::LoadLocal, list_slot, 0);
                    fi.emit(OpCode::LoadLocal, idx_slot, 0);
                    fi.emit(OpCode::GetIndex, 0, 0);
                    fi.emit(OpCode::StoreLocal, item_slot, 0);
                    for (i, (n, s)) in name_slots.iter().enumerate() {
                        fi.emit(OpCode::LoadLocal, item_slot, 0);
                        let ic = fi.add_const(Value::Int(i as i64));
                        fi.emit(OpCode::Const, ic, 0);
                        fi.emit(OpCode::GetIndex, 0, 0);
                        self.emit_init_local(fi, n, *s);
                    }
                    self.compile_block(fi, body)?;
                    fi.emit(OpCode::LoadLocal, idx_slot, 0);
                    let one = fi.add_const(Value::Int(1));
                    fi.emit(OpCode::Const, one, 0);
                    fi.emit(OpCode::Add, 0, 0);
                    fi.emit(OpCode::StoreLocal, idx_slot, 0);
                    fi.emit(OpCode::Jump, start, 0);
                    fi.patch(jf, fi.code.len());
                }
                Ok(())
            }
            Stmt::Return(v) => {
                if let Some(ref e) = v {
                    self.compile_expr(fi, e)?;
                } else {
                    fi.emit(OpCode::Null, 0, 0);
                }
                if !self.defers.is_empty() {
                    let ret_slot = self.fresh_temp();
                    fi.emit(OpCode::StoreLocal, ret_slot, 0);
                    self.emit_defers(fi)?;
                    fi.emit(OpCode::LoadLocal, ret_slot, 0);
                }
                fi.emit(OpCode::Return, 0, 0);
                Ok(())
            }
            Stmt::Fail(v) => {
                self.compile_expr(fi, v)?;
                fi.emit(OpCode::MakeErr, 0, 0);
                if !self.defers.is_empty() {
                    let ret_slot = self.fresh_temp();
                    fi.emit(OpCode::StoreLocal, ret_slot, 0);
                    self.emit_defers(fi)?;
                    fi.emit(OpCode::LoadLocal, ret_slot, 0);
                }
                fi.emit(OpCode::Return, 0, 0);
                Ok(())
            }
            Stmt::Defer(inner) => {
                self.defers.push((**inner).clone());
                Ok(())
            }
            Stmt::Break | Stmt::Continue => Ok(()),
        }
    }

    fn compile_assign_target(&mut self, fi: &mut FuncInfo, target: &Expr, value: &Expr) -> Result<(), String> {
        match &target.kind {
            ExprKind::VarRef(name) => {
                self.compile_expr(fi, value)?;
                if let Some(&slot) = self.locals.get(name) {
                    self.emit_store_local(fi, name, slot);
                } else {
                    fi.emit(OpCode::Pop, 0, 0);
                }
                Ok(())
            }
            ExprKind::FieldRef { object, name, .. } => {
                if let Some(ref obj) = object {
                    self.compile_expr(fi, obj)?;
                } else if self.in_method {
                    fi.emit(OpCode::LoadLocal, 0, 0);
                }
                self.compile_expr(fi, value)?;
                let cname = fi.add_const(Value::Str(name.clone()));
                fi.emit(OpCode::SetField, cname, 0);
                Ok(())
            }
            ExprKind::StaticFieldRef { owner, name } => {
                self.compile_expr(fi, value)?;
                let key = fi.add_const(Value::Str(format!("{}.{}", owner, name)));
                fi.emit(OpCode::SetStatic, key, 0);
                Ok(())
            }
            ExprKind::Index { object, index } => {
                self.compile_expr(fi, object)?;
                self.compile_expr(fi, index)?;
                self.compile_expr(fi, value)?;
                fi.emit(OpCode::SetIndex, 0, 0);
                Ok(())
            }
            _ => Err("unsupported assignment target".to_string()),
        }
    }

    fn store_target_from_slot(&mut self, fi: &mut FuncInfo, target: &Expr, slot: usize) -> Result<(), String> {
        match &target.kind {
            ExprKind::VarRef(name) => {
                fi.emit(OpCode::LoadLocal, slot, 0);
                if let Some(&dst) = self.locals.get(name) {
                    self.emit_store_local(fi, name, dst);
                } else {
                    fi.emit(OpCode::Pop, 0, 0);
                }
                Ok(())
            }
            ExprKind::FieldRef { object, name, .. } => {
                if let Some(ref obj) = object {
                    self.compile_expr(fi, obj)?;
                } else if self.in_method {
                    fi.emit(OpCode::LoadLocal, 0, 0);
                }
                fi.emit(OpCode::LoadLocal, slot, 0);
                let cname = fi.add_const(Value::Str(name.clone()));
                fi.emit(OpCode::SetField, cname, 0);
                Ok(())
            }
            _ => Ok(()),
        }
    }

    fn compile_expr(&mut self, fi: &mut FuncInfo, ex: &Expr) -> Result<(), String> {
        let start = fi.lines.len();
        let line = ex.span.line;
        self.compile_expr_inner(fi, ex)?;
        if line > 0 {
            for l in &mut fi.lines[start..] {
                if *l == 0 {
                    *l = line;
                }
            }
        }
        Ok(())
    }

    fn compile_expr_inner(&mut self, fi: &mut FuncInfo, ex: &Expr) -> Result<(), String> {
        match &ex.kind {
            ExprKind::Int(v) => {
                let c = fi.add_const(Value::Int(*v));
                fi.emit(OpCode::Const, c, 0);
            }
            ExprKind::Float(v) => {
                let c = fi.add_const(Value::Float(*v));
                fi.emit(OpCode::Const, c, 0);
            }
            ExprKind::String(s) => {
                let c = fi.add_const(Value::Str(s.clone()));
                fi.emit(OpCode::Const, c, 0);
            }
            ExprKind::Char(ch) => {
                let c = fi.add_const(Value::Char(*ch));
                fi.emit(OpCode::Const, c, 0);
            }
            ExprKind::Bool(true) => {
                fi.emit(OpCode::True, 0, 0);
            }
            ExprKind::Bool(false) => {
                fi.emit(OpCode::False, 0, 0);
            }
            ExprKind::Null => {
                fi.emit(OpCode::Null, 0, 0);
            }
            ExprKind::This => {
                fi.emit(OpCode::LoadLocal, 0, 0);
            }
            ExprKind::VarRef(name) => {
                if let Some(&slot) = self.locals.get(name) {
                    self.emit_load_local(fi, name, slot);
                } else {
                    fi.emit(OpCode::Null, 0, 0);
                }
            }
            ExprKind::EnumVariant { enum_name, variant, ordinal } => {
                let c = fi.add_const(Value::Enum {
                    enum_name: enum_name.clone(),
                    variant: variant.clone(),
                    ordinal: *ordinal,
                });
                fi.emit(OpCode::Const, c, 0);
            }
            ExprKind::FieldRef { object, name, .. } => {
                if let Some(ref obj) = object {
                    self.compile_expr(fi, obj)?;
                } else if self.in_method {
                    fi.emit(OpCode::LoadLocal, 0, 0);
                }
                let cname = fi.add_const(Value::Str(name.clone()));
                fi.emit(OpCode::GetField, cname, 0);
            }
            ExprKind::StaticFieldRef { owner, name } => {
                let key = fi.add_const(Value::Str(format!("{}.{}", owner, name)));
                fi.emit(OpCode::GetStatic, key, 0);
            }
            ExprKind::InterpString(parts) => {
                let mut count = 0;
                for p in parts {
                    match p {
                        InterpPart::Text(t) => {
                            let c = fi.add_const(Value::Str(t.clone()));
                            fi.emit(OpCode::Const, c, 0);
                        }
                        InterpPart::Expr(e) => {
                            self.compile_expr(fi, e)?;
                        }
                    }
                    count += 1;
                    if count > 1 {
                        fi.emit(OpCode::Add, 0, 0);
                    }
                }
                if count == 0 {
                    let c = fi.add_const(Value::Str(String::new()));
                    fi.emit(OpCode::Const, c, 0);
                }
            }
            ExprKind::List(elems) => {
                for e in elems {
                    self.compile_expr(fi, e)?;
                }
                fi.emit(OpCode::NewList, elems.len(), 0);
            }
            ExprKind::Map(entries) => {
                for (k, v) in entries {
                    self.compile_expr(fi, k)?;
                    self.compile_expr(fi, v)?;
                }
                fi.emit(OpCode::NewMap, entries.len(), 0);
            }
            ExprKind::Tuple(elems) => {
                for e in elems {
                    self.compile_expr(fi, e)?;
                }
                fi.emit(OpCode::NewTuple, elems.len(), 0);
            }
            ExprKind::Slice { object, start, end } => {
                self.compile_expr(fi, object)?;
                if let Some(ref s) = start {
                    self.compile_expr(fi, s)?;
                } else {
                    fi.emit(OpCode::Null, 0, 0);
                }
                if let Some(ref e) = end {
                    self.compile_expr(fi, e)?;
                } else {
                    fi.emit(OpCode::Null, 0, 0);
                }
                fi.emit(OpCode::Slice, 0, 0);
            }
            ExprKind::Match { subject, arms } => {
                self.compile_expr(fi, subject)?;
                let subj_slot = self.fresh_temp();
                fi.emit(OpCode::StoreLocal, subj_slot, 0);
                let mut end_jumps = Vec::new();
                for arm in arms {
                    let mut next_arm_jumps = Vec::new();
                    if !arm.is_wildcard {
                        let mut hit_jumps = Vec::new();
                        for pat in &arm.patterns {
                            fi.emit(OpCode::LoadLocal, subj_slot, 0);
                            self.compile_expr(fi, pat)?;
                            fi.emit(OpCode::Eq, 0, 0);
                            hit_jumps.push(fi.emit(OpCode::JumpIfTrue, 0, 0));
                        }
                        next_arm_jumps.push(fi.emit(OpCode::Jump, 0, 0));
                        let arm_body = fi.code.len();
                        for hj in hit_jumps {
                            fi.patch(hj, arm_body);
                        }
                    }
                    if let Some(ref g) = arm.guard {
                        self.compile_expr(fi, g)?;
                        next_arm_jumps.push(fi.emit(OpCode::JumpIfFalse, 0, 0));
                    }
                    if let Some(ref e) = arm.expr {
                        self.compile_expr(fi, e)?;
                    } else if let Some(ref b) = arm.block {
                        self.compile_block(fi, b)?;
                        fi.emit(OpCode::Null, 0, 0);
                    }
                    end_jumps.push(fi.emit(OpCode::Jump, 0, 0));
                    let after = fi.code.len();
                    for nj in next_arm_jumps {
                        fi.patch(nj, after);
                    }
                }
                fi.emit(OpCode::Null, 0, 0);
                let done = fi.code.len();
                for ej in end_jumps {
                    fi.patch(ej, done);
                }
            }
            ExprKind::Unary { op, expr } => {
                self.compile_expr(fi, expr)?;
                match op {
                    TokenKind::Minus => fi.emit(OpCode::Neg, 0, 0),
                    TokenKind::Bang => fi.emit(OpCode::Not, 0, 0),
                    _ => 0,
                };
            }
            ExprKind::IncDec { op, target, prefix } => {
                self.compile_expr(fi, target)?;
                let old_slot = self.fresh_temp();
                fi.emit(OpCode::Dup, 0, 0);
                fi.emit(OpCode::StoreLocal, old_slot, 0);
                let one = fi.add_const(Value::Int(1));
                fi.emit(OpCode::Const, one, 0);
                if *op == TokenKind::PlusPlus {
                    fi.emit(OpCode::Add, 0, 0);
                } else {
                    fi.emit(OpCode::Sub, 0, 0);
                }
                let new_slot = self.fresh_temp();
                fi.emit(OpCode::StoreLocal, new_slot, 0);
                self.store_target_from_slot(fi, target, new_slot)?;
                if *prefix {
                    fi.emit(OpCode::LoadLocal, new_slot, 0);
                } else {
                    fi.emit(OpCode::LoadLocal, old_slot, 0);
                }
            }
            ExprKind::Binary { left, op, right } => {
                if *op == TokenKind::And {
                    if *op == TokenKind::Coalesce {
                    self.compile_expr(fi, left)?;
                    self.compile_expr(fi, right)?;
                    fi.emit(OpCode::Coalesce, 0, 0);
                    return Ok(());
                }
                self.compile_expr(fi, left)?;
                    let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                    self.compile_expr(fi, right)?;
                    let je = fi.emit(OpCode::Jump, 0, 0);
                    fi.patch(jf, fi.code.len());
                    fi.emit(OpCode::False, 0, 0);
                    fi.patch(je, fi.code.len());
                    return Ok(());
                }
                if *op == TokenKind::OrOp {
                    if *op == TokenKind::Coalesce {
                    self.compile_expr(fi, left)?;
                    self.compile_expr(fi, right)?;
                    fi.emit(OpCode::Coalesce, 0, 0);
                    return Ok(());
                }
                self.compile_expr(fi, left)?;
                    let jt = fi.emit(OpCode::JumpIfTrue, 0, 0);
                    self.compile_expr(fi, right)?;
                    let je = fi.emit(OpCode::Jump, 0, 0);
                    fi.patch(jt, fi.code.len());
                    fi.emit(OpCode::True, 0, 0);
                    fi.patch(je, fi.code.len());
                    return Ok(());
                }
                if *op == TokenKind::Coalesce {
                    self.compile_expr(fi, left)?;
                    self.compile_expr(fi, right)?;
                    fi.emit(OpCode::Coalesce, 0, 0);
                    return Ok(());
                }
                self.compile_expr(fi, left)?;
                self.compile_expr(fi, right)?;
                let code = match op {
                    TokenKind::Plus => OpCode::Add,
                    TokenKind::Minus => OpCode::Sub,
                    TokenKind::Star => OpCode::Mul,
                    TokenKind::Slash => OpCode::Div,
                    TokenKind::Percent => OpCode::Mod,
                    TokenKind::Eq => OpCode::Eq,
                    TokenKind::Neq => OpCode::Neq,
                    TokenKind::Lt => OpCode::Lt,
                    TokenKind::Lte => OpCode::Lte,
                    TokenKind::Gt => OpCode::Gt,
                    TokenKind::Gte => OpCode::Gte,
                    _ => OpCode::Add,
                };
                fi.emit(code, 0, 0);
            }
            ExprKind::Ternary { cond, then_expr, else_expr } => {
                self.compile_expr(fi, cond)?;
                let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                self.compile_expr(fi, then_expr)?;
                let je = fi.emit(OpCode::Jump, 0, 0);
                fi.patch(jf, fi.code.len());
                self.compile_expr(fi, else_expr)?;
                fi.patch(je, fi.code.len());
            }
            ExprKind::Index { object, index } => {
                self.compile_expr(fi, object)?;
                self.compile_expr(fi, index)?;
                fi.emit(OpCode::GetIndex, 0, 0);
            }
            ExprKind::New { class_name, args } => {
                if class_name == "Chan" {
                    if let Some(cap) = args.first() {
                        self.compile_expr(fi, cap)?;
                    } else {
                        let z = fi.add_const(Value::Int(0));
                        fi.emit(OpCode::Const, z, 0);
                    }
                    fi.emit(OpCode::NewChan, 0, 0);
                    return Ok(());
                }
                for a in args {
                    self.compile_expr(fi, a)?;
                }
                let cn = fi.add_const(Value::Str(class_name.clone()));
                fi.emit(OpCode::NewObj, cn, args.len());
            }
            ExprKind::Call { func_name, is_native, indirect, callee, receiver, method, args, .. } => {
                if *indirect {
                    if let Some(ref c_expr) = callee {
                        self.compile_expr(fi, c_expr)?;
                    }
                    for a in args {
                        self.compile_expr(fi, a)?;
                    }
                    fi.emit(OpCode::CallIndirect, args.len(), 0);
                    return Ok(());
                }
                if *is_native {
                    let mut argc = 0;
                    if let Some(ref recv) = receiver {
                        self.compile_expr(fi, recv)?;
                        argc += 1;
                    }
                    for a in args {
                        self.compile_expr(fi, a)?;
                        argc += 1;
                    }
                    let n = func_name.clone().unwrap_or_default();
                    let nc = fi.add_const(Value::Str(n));
                    fi.emit(OpCode::CallNative, nc, argc);
                    return Ok(());
                }
                if let Some(ref recv) = receiver {
                    self.compile_expr(fi, recv)?;
                    for a in args {
                        self.compile_expr(fi, a)?;
                    }
                    let mname = method.clone().unwrap_or_default();
                    let mc = fi.add_const(Value::Str(mname));
                    fi.emit(OpCode::CallMethod, mc, args.len() + 1);
                    return Ok(());
                }
                if let Some(ref fname) = func_name {
                    for a in args {
                        self.compile_expr(fi, a)?;
                    }
                    if let Some(&idx) = self.func_index.get(fname) {
                        fi.emit(OpCode::Call, idx, args.len());
                    } else {
                        fi.emit(OpCode::Null, 0, 0);
                    }
                }
            }
            ExprKind::Lambda { params, expr, body, .. } => {
                let mut bound = HashSet::new();
                for p in params {
                    bound.insert(p.name.clone());
                }
                let mut free = HashSet::new();
                if let Some(ref e) = expr {
                    collect_free_vars_expr(e, &mut bound, &mut free);
                } else if let Some(ref b) = body {
                    collect_free_vars_block(b, &mut bound, &mut free);
                }
                let mut cap_names: Vec<String> = free
                    .into_iter()
                    .filter(|n| self.locals.contains_key(n))
                    .collect();
                cap_names.sort();

                let mut lc = FnCompiler::new(self.func_index, self.base_func_count + self.extra_funcs.len() + 1, false);
                for p in params {
                    lc.add_local(&p.name);
                }
                let mut already_cells = HashSet::new();
                for cap in &cap_names {
                    lc.add_local(cap);
                    lc.cell_locals.insert(cap.clone());
                    already_cells.insert(cap.clone());
                }
                if let Some(ref e) = expr {
                    collect_captured_vars_in_expr(e, &mut lc.cell_locals);
                } else if let Some(ref b) = body {
                    collect_captured_vars_in_block(b, &mut lc.cell_locals);
                }
                let mut lfi = FuncInfo {
                    name: format!("<lambda_{}>", self.extra_funcs.len()),
                    arity: params.len(),
                    local_count: 0,
                    is_test: false,
                    test_name: None,
                    is_skip: false,
                    skip_reason: None,
                    code: Vec::new(),
                lines: Vec::new(),
                    constants: Vec::new(),
                };
                lc.wrap_param_cells(&mut lfi, &already_cells);
                if let Some(ref e) = expr {
                    lc.compile_expr(&mut lfi, e)?;
                    lfi.emit(OpCode::Return, 0, 0);
                } else if let Some(ref b) = body {
                    lc.compile_block(&mut lfi, b)?;
                    lc.emit_defers(&mut lfi)?;
                    lfi.emit(OpCode::Null, 0, 0);
                    lfi.emit(OpCode::Return, 0, 0);
                } else {
                    lfi.emit(OpCode::Null, 0, 0);
                    lfi.emit(OpCode::Return, 0, 0);
                }
                lfi.local_count = lc.next_local;
                let fn_idx = self.base_func_count + self.extra_funcs.len();
                self.extra_funcs.push(lfi);
                self.extra_funcs.extend(lc.extra_funcs);
                for cap in &cap_names {
                    if let Some(&slot) = self.locals.get(cap) {
                        fi.emit(OpCode::LoadLocal, slot, 0);
                    } else {
                        fi.emit(OpCode::Null, 0, 0);
                    }
                }
                fi.emit(OpCode::MakeClosure, fn_idx, cap_names.len());
            }
            ExprKind::Spawn { expr, body, .. } => {
                // Capture all currently-in-scope local variables so spawn blocks work like closures.
                let mut cap_names: Vec<String> = self.locals.keys().cloned().collect();
                cap_names.sort();
                let mut sc = FnCompiler::new(
                    self.func_index,
                    self.base_func_count + self.extra_funcs.len() + 1,
                    false,
                );
                for cap in &cap_names {
                    sc.add_local(cap);
                }
                let mut sfi = FuncInfo {
                    name: format!("<spawn_{}>", self.extra_funcs.len()),
                    arity: 0,
                    local_count: 0,
                    is_test: false,
                    test_name: None,
                    is_skip: false,
                    skip_reason: None,
                    code: Vec::new(),
                lines: Vec::new(),
                    constants: Vec::new(),
                };
                if let Some(ref e) = expr {
                    sc.compile_expr(&mut sfi, e)?;
                    sfi.emit(OpCode::Return, 0, 0);
                } else if let Some(ref b) = body {
                    sc.compile_block(&mut sfi, b)?;
                    sc.emit_defers(&mut sfi)?;
                    sfi.emit(OpCode::Null, 0, 0);
                    sfi.emit(OpCode::Return, 0, 0);
                } else {
                    sfi.emit(OpCode::Null, 0, 0);
                    sfi.emit(OpCode::Return, 0, 0);
                }
                sfi.local_count = sc.next_local;
                let fn_idx = self.base_func_count + self.extra_funcs.len();
                self.extra_funcs.push(sfi);
                self.extra_funcs.extend(sc.extra_funcs);
                for cap in &cap_names {
                    let slot = self.locals[cap];
                    self.emit_load_local(fi, cap, slot);
                }
                fi.emit(OpCode::Spawn, fn_idx, cap_names.len());
            }
            ExprKind::IsCheck { expr, type_name, bind } => {
                self.compile_expr(fi, expr)?;
                let tmp = self.fresh_temp();
                fi.emit(OpCode::StoreLocal, tmp, 0);
                fi.emit(OpCode::LoadLocal, tmp, 0);
                let tc = fi.add_const(Value::Str(type_name.clone()));
                fi.emit(OpCode::IsType, tc, 0);
                if let Some(b) = bind {
                    let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                    fi.emit(OpCode::LoadLocal, tmp, 0);
                    let bslot = self.add_local(b);
                    self.emit_init_local(fi, b, bslot);
                    fi.emit(OpCode::True, 0, 0);
                    let je = fi.emit(OpCode::Jump, 0, 0);
                    fi.patch(jf, fi.code.len());
                    fi.emit(OpCode::False, 0, 0);
                    fi.patch(je, fi.code.len());
                }
            }
            ExprKind::Propagate(inner) => {
                self.compile_expr(fi, inner)?;
                fi.emit(OpCode::Propagate, 0, 0);
            }
            ExprKind::Or { expr, fallback, err_name, handler } => {
                self.compile_expr(fi, expr)?;
                let tmp = self.fresh_temp();
                fi.emit(OpCode::StoreLocal, tmp, 0);
                fi.emit(OpCode::LoadLocal, tmp, 0);
                fi.emit(OpCode::IsErr, 0, 0);
                let jf = fi.emit(OpCode::JumpIfFalse, 0, 0);
                if let Some(ref fb) = fallback {
                    self.compile_expr(fi, fb)?;
                } else if let Some(ref h) = handler {
                    if let Some(ref en) = err_name {
                        fi.emit(OpCode::LoadLocal, tmp, 0);
                        fi.emit(OpCode::UnwrapErr, 0, 0);
                        let es = self.add_local(en);
                        self.emit_init_local(fi, en, es);
                    }
                    self.compile_block(fi, h)?;
                    fi.emit(OpCode::Null, 0, 0);
                } else {
                    fi.emit(OpCode::Null, 0, 0);
                }
                let je = fi.emit(OpCode::Jump, 0, 0);
                fi.patch(jf, fi.code.len());
                fi.emit(OpCode::LoadLocal, tmp, 0);
                fi.patch(je, fi.code.len());
            }
        }
        Ok(())
    }
}

fn collect_free_vars_block(block: &Block, bound: &mut HashSet<String>, free: &mut HashSet<String>) {
    let mut local_bound = bound.clone();
    for st in &block.stmts {
        collect_free_vars_stmt(st, &mut local_bound, free);
    }
}

fn collect_free_vars_stmt(st: &Stmt, bound: &mut HashSet<String>, free: &mut HashSet<String>) {
    match st {
        Stmt::Block(b) => collect_free_vars_block(b, bound, free),
        Stmt::VarDecl { name, names, init, .. } => {
            if let Some(ref e) = init {
                collect_free_vars_expr(e, bound, free);
            }
            if !names.is_empty() {
                for n in names {
                    bound.insert(n.clone());
                }
            } else {
                bound.insert(name.clone());
            }
        }
        Stmt::Assign { target, value, .. } => {
            collect_free_vars_expr(target, bound, free);
            collect_free_vars_expr(value, bound, free);
        }
        Stmt::Expr(e) => collect_free_vars_expr(e, bound, free),
        Stmt::If { cond, then_block, else_stmt } => {
            collect_free_vars_expr(cond, bound, free);
            collect_free_vars_block(then_block, bound, free);
            if let Some(ref es) = else_stmt {
                collect_free_vars_stmt(es, bound, free);
            }
        }
        Stmt::While { cond, body } => {
            collect_free_vars_expr(cond, bound, free);
            collect_free_vars_block(body, bound, free);
        }
        Stmt::For { init, cond, post, body } => {
            let mut fbound = bound.clone();
            if let Some(ref i) = init {
                collect_free_vars_stmt(i, &mut fbound, free);
            }
            if let Some(ref c) = cond {
                collect_free_vars_expr(c, &mut fbound, free);
            }
            if let Some(ref p) = post {
                collect_free_vars_stmt(p, &mut fbound, free);
            }
            collect_free_vars_block(body, &mut fbound, free);
        }
        Stmt::ForEach { name, names, iterable, range_start, range_end, body, .. } => {
            if let Some(ref it) = iterable {
                collect_free_vars_expr(it, bound, free);
            }
            if let Some(ref rs) = range_start {
                collect_free_vars_expr(rs, bound, free);
            }
            if let Some(ref re) = range_end {
                collect_free_vars_expr(re, bound, free);
            }
            let mut fbound = bound.clone();
            if !names.is_empty() {
                for n in names {
                    fbound.insert(n.clone());
                }
            } else {
                fbound.insert(name.clone());
            }
            collect_free_vars_block(body, &mut fbound, free);
        }
        Stmt::Return(Some(e)) | Stmt::Fail(e) => collect_free_vars_expr(e, bound, free),
        Stmt::Defer(inner) => collect_free_vars_stmt(inner, bound, free),
        Stmt::Return(None) | Stmt::Break | Stmt::Continue => {}
    }
}

fn collect_free_vars_expr(ex: &Expr, bound: &mut HashSet<String>, free: &mut HashSet<String>) {
    match &ex.kind {
        ExprKind::VarRef(name) => {
            if !bound.contains(name) {
                free.insert(name.clone());
            }
        }
        ExprKind::FieldRef { object: Some(o), .. } => collect_free_vars_expr(o, bound, free),
        ExprKind::Index { object, index } => {
            collect_free_vars_expr(object, bound, free);
            collect_free_vars_expr(index, bound, free);
        }
        ExprKind::Slice { object, start, end } => {
            collect_free_vars_expr(object, bound, free);
            if let Some(ref s) = start {
                collect_free_vars_expr(s, bound, free);
            }
            if let Some(ref e) = end {
                collect_free_vars_expr(e, bound, free);
            }
        }
        ExprKind::Unary { expr, .. } => collect_free_vars_expr(expr, bound, free),
        ExprKind::IncDec { target, .. } => collect_free_vars_expr(target, bound, free),
        ExprKind::Binary { left, right, .. } => {
            collect_free_vars_expr(left, bound, free);
            collect_free_vars_expr(right, bound, free);
        }
        ExprKind::Ternary { cond, then_expr, else_expr } => {
            collect_free_vars_expr(cond, bound, free);
            collect_free_vars_expr(then_expr, bound, free);
            collect_free_vars_expr(else_expr, bound, free);
        }
        ExprKind::InterpString(parts) => {
            for p in parts {
                if let InterpPart::Expr(e) = p {
                    collect_free_vars_expr(e, bound, free);
                }
            }
        }
        ExprKind::List(elems) | ExprKind::Tuple(elems) => {
            for e in elems {
                collect_free_vars_expr(e, bound, free);
            }
        }
        ExprKind::Map(entries) => {
            for (k, v) in entries {
                collect_free_vars_expr(k, bound, free);
                collect_free_vars_expr(v, bound, free);
            }
        }
        ExprKind::New { args, .. } => {
            for a in args {
                collect_free_vars_expr(a, bound, free);
            }
        }
        ExprKind::Call { callee, receiver, args, .. } => {
            if let Some(ref c) = callee {
                collect_free_vars_expr(c, bound, free);
            }
            if let Some(ref r) = receiver {
                collect_free_vars_expr(r, bound, free);
            }
            for a in args {
                collect_free_vars_expr(a, bound, free);
            }
        }
        ExprKind::Match { subject, arms } => {
            collect_free_vars_expr(subject, bound, free);
            for arm in arms {
                for p in &arm.patterns {
                    collect_free_vars_expr(p, bound, free);
                }
                if let Some(ref g) = arm.guard {
                    collect_free_vars_expr(g, bound, free);
                }
                if let Some(ref e) = arm.expr {
                    collect_free_vars_expr(e, bound, free);
                }
                if let Some(ref b) = arm.block {
                    collect_free_vars_block(b, bound, free);
                }
            }
        }
        ExprKind::Lambda { params, expr, body, .. } => {
            let mut lbound = bound.clone();
            for p in params {
                lbound.insert(p.name.clone());
            }
            if let Some(ref e) = expr {
                collect_free_vars_expr(e, &mut lbound, free);
            } else if let Some(ref b) = body {
                collect_free_vars_block(b, &mut lbound, free);
            }
        }
        ExprKind::Spawn { expr, body, .. } => {
            if let Some(ref e) = expr {
                collect_free_vars_expr(e, bound, free);
            } else if let Some(ref b) = body {
                collect_free_vars_block(b, bound, free);
            }
        }
        ExprKind::IsCheck { expr, bind, .. } => {
            collect_free_vars_expr(expr, bound, free);
            if let Some(ref b) = bind {
                bound.insert(b.clone());
            }
        }
        ExprKind::Propagate(inner) => collect_free_vars_expr(inner, bound, free),
        ExprKind::Or { expr, fallback, err_name, handler } => {
            collect_free_vars_expr(expr, bound, free);
            if let Some(ref fb) = fallback {
                collect_free_vars_expr(fb, bound, free);
            }
            if let Some(ref h) = handler {
                let mut hbound = bound.clone();
                if let Some(ref en) = err_name {
                    hbound.insert(en.clone());
                }
                collect_free_vars_block(h, &mut hbound, free);
            }
        }
        ExprKind::Int(_)
        | ExprKind::Float(_)
        | ExprKind::String(_)
        | ExprKind::Char(_)
        | ExprKind::Bool(_)
        | ExprKind::Null
        | ExprKind::This
        | ExprKind::FieldRef { object: None, .. }
        | ExprKind::StaticFieldRef { .. }
        | ExprKind::EnumVariant { .. } => {}
    }
}

fn collect_captured_vars_in_block(block: &Block, out: &mut HashSet<String>) {
    for st in &block.stmts {
        collect_captured_vars_in_stmt(st, out);
    }
}

fn collect_captured_vars_in_stmt(st: &Stmt, out: &mut HashSet<String>) {
    match st {
        Stmt::Block(b) => collect_captured_vars_in_block(b, out),
        Stmt::VarDecl { init: Some(e), .. } | Stmt::Expr(e) | Stmt::Return(Some(e)) | Stmt::Fail(e) => {
            collect_captured_vars_in_expr(e, out);
        }
        Stmt::Assign { target, value, .. } => {
            collect_captured_vars_in_expr(target, out);
            collect_captured_vars_in_expr(value, out);
        }
        Stmt::If { cond, then_block, else_stmt } => {
            collect_captured_vars_in_expr(cond, out);
            collect_captured_vars_in_block(then_block, out);
            if let Some(ref es) = else_stmt {
                collect_captured_vars_in_stmt(es, out);
            }
        }
        Stmt::While { cond, body } => {
            collect_captured_vars_in_expr(cond, out);
            collect_captured_vars_in_block(body, out);
        }
        Stmt::For { init, cond, post, body } => {
            if let Some(ref i) = init {
                collect_captured_vars_in_stmt(i, out);
            }
            if let Some(ref c) = cond {
                collect_captured_vars_in_expr(c, out);
            }
            if let Some(ref p) = post {
                collect_captured_vars_in_stmt(p, out);
            }
            collect_captured_vars_in_block(body, out);
        }
        Stmt::ForEach { iterable, range_start, range_end, body, .. } => {
            if let Some(ref it) = iterable {
                collect_captured_vars_in_expr(it, out);
            }
            if let Some(ref rs) = range_start {
                collect_captured_vars_in_expr(rs, out);
            }
            if let Some(ref re) = range_end {
                collect_captured_vars_in_expr(re, out);
            }
            collect_captured_vars_in_block(body, out);
        }
        Stmt::Defer(inner) => collect_captured_vars_in_stmt(inner, out),
        Stmt::VarDecl { init: None, .. } | Stmt::Return(None) | Stmt::Break | Stmt::Continue => {}
    }
}

fn collect_captured_vars_in_expr(ex: &Expr, out: &mut HashSet<String>) {
    match &ex.kind {
        ExprKind::Lambda { params, expr, body, .. } => {
            let mut bound = HashSet::new();
            for p in params {
                bound.insert(p.name.clone());
            }
            if let Some(ref e) = expr {
                collect_free_vars_expr(e, &mut bound, out);
            } else if let Some(ref b) = body {
                collect_free_vars_block(b, &mut bound, out);
            }
        }
        ExprKind::FieldRef { object: Some(o), .. }
        | ExprKind::Unary { expr: o, .. }
        | ExprKind::IncDec { target: o, .. }
        | ExprKind::Propagate(o)
        | ExprKind::IsCheck { expr: o, .. } => collect_captured_vars_in_expr(o, out),
        ExprKind::Index { object, index } => {
            collect_captured_vars_in_expr(object, out);
            collect_captured_vars_in_expr(index, out);
        }
        ExprKind::Slice { object, start, end } => {
            collect_captured_vars_in_expr(object, out);
            if let Some(ref s) = start {
                collect_captured_vars_in_expr(s, out);
            }
            if let Some(ref e) = end {
                collect_captured_vars_in_expr(e, out);
            }
        }
        ExprKind::Binary { left, right, .. } => {
            collect_captured_vars_in_expr(left, out);
            collect_captured_vars_in_expr(right, out);
        }
        ExprKind::Ternary { cond, then_expr, else_expr } => {
            collect_captured_vars_in_expr(cond, out);
            collect_captured_vars_in_expr(then_expr, out);
            collect_captured_vars_in_expr(else_expr, out);
        }
        ExprKind::InterpString(parts) => {
            for p in parts {
                if let InterpPart::Expr(e) = p {
                    collect_captured_vars_in_expr(e, out);
                }
            }
        }
        ExprKind::List(elems) | ExprKind::Tuple(elems) => {
            for e in elems {
                collect_captured_vars_in_expr(e, out);
            }
        }
        ExprKind::Map(entries) => {
            for (k, v) in entries {
                collect_captured_vars_in_expr(k, out);
                collect_captured_vars_in_expr(v, out);
            }
        }
        ExprKind::New { args, .. } => {
            for a in args {
                collect_captured_vars_in_expr(a, out);
            }
        }
        ExprKind::Call { callee, receiver, args, .. } => {
            if let Some(ref c) = callee {
                collect_captured_vars_in_expr(c, out);
            }
            if let Some(ref r) = receiver {
                collect_captured_vars_in_expr(r, out);
            }
            for a in args {
                collect_captured_vars_in_expr(a, out);
            }
        }
        ExprKind::Match { subject, arms } => {
            collect_captured_vars_in_expr(subject, out);
            for arm in arms {
                for p in &arm.patterns {
                    collect_captured_vars_in_expr(p, out);
                }
                if let Some(ref g) = arm.guard {
                    collect_captured_vars_in_expr(g, out);
                }
                if let Some(ref e) = arm.expr {
                    collect_captured_vars_in_expr(e, out);
                }
                if let Some(ref b) = arm.block {
                    collect_captured_vars_in_block(b, out);
                }
            }
        }
        ExprKind::Spawn { expr, body, .. } => {
            if let Some(ref e) = expr {
                collect_captured_vars_in_expr(e, out);
            } else if let Some(ref b) = body {
                collect_captured_vars_in_block(b, out);
            }
        }
        ExprKind::Or { expr, fallback, handler, .. } => {
            collect_captured_vars_in_expr(expr, out);
            if let Some(ref fb) = fallback {
                collect_captured_vars_in_expr(fb, out);
            }
            if let Some(ref h) = handler {
                collect_captured_vars_in_block(h, out);
            }
        }
        ExprKind::Int(_)
        | ExprKind::Float(_)
        | ExprKind::String(_)
        | ExprKind::Char(_)
        | ExprKind::Bool(_)
        | ExprKind::Null
        | ExprKind::This
        | ExprKind::VarRef(_)
        | ExprKind::FieldRef { object: None, .. }
        | ExprKind::StaticFieldRef { .. }
        | ExprKind::EnumVariant { .. } => {}
    }
}
