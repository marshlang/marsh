//! Native AOT backend for Marsh using Cranelift (`cranelift-object`).
//!
//! Phase 1 lowers top-level functions over `int`, `bool`, `float`, and static
//! `string` literals (plus `if`/`else`, `while`, `for`, recursion, and
//! `Console.WriteLine` runtime calls) directly to a native object file and
//! links a standalone executable via the system C compiler (`cc`).

use std::collections::HashMap;
use std::fs;
use std::path::Path;
use std::process::Command;

use cranelift_codegen::ir::condcodes::{FloatCC, IntCC};
use cranelift_codegen::ir::{types, AbiParam, InstBuilder, UserFuncName};
use cranelift_codegen::settings::{self, Configurable};
use cranelift_codegen::Context;
use cranelift_frontend::{FunctionBuilder, FunctionBuilderContext, Variable};
use cranelift_module::{DataDescription, DataId, FuncId, Linkage, Module};
use cranelift_object::{ObjectBuilder, ObjectModule};
use marsh_core::ir::{Block, Expr, ExprKind, FuncDef, Program, Stmt, Type};
use marsh_frontend::TokenKind;

const RUNTIME_C: &str = r#"
#include <stdio.h>
#include <stdint.h>

void marsh_rt_println_int(int64_t v) {
    printf("%lld\n", (long long)v);
}

void marsh_rt_println_bool(int64_t v) {
    puts(v ? "true" : "false");
}

void marsh_rt_println_str(const char* s) {
    puts(s ? s : "null");
}

void marsh_rt_println_float(double v) {
    printf("%g\n", v);
}
"#;

/// Compiles a type-checked Marsh `Program` into raw native object bytes (`.o`).
pub fn compile_to_object(prog: &Program) -> Result<Vec<u8>, String> {
    let mut flag_builder = settings::builder();
    flag_builder
        .set("use_colocated_libcalls", "false")
        .map_err(|e| e.to_string())?;
    flag_builder
        .set("is_pic", "true")
        .map_err(|e| e.to_string())?;
    let isa_builder = cranelift_codegen::isa::lookup(target_lexicon::Triple::host())
        .map_err(|e| format!("cranelift isa error: {}", e))?;
    let isa = isa_builder
        .finish(settings::Flags::new(flag_builder))
        .map_err(|e| format!("cranelift flags error: {}", e))?;

    let obj_builder = ObjectBuilder::new(
        isa,
        "marsh_aot",
        cranelift_module::default_libcall_names(),
    )
    .map_err(|e| format!("cranelift object builder error: {}", e))?;
    let mut module = ObjectModule::new(obj_builder);

    let rt_println_int = declare_rt_fn(&mut module, "marsh_rt_println_int", types::I64)?;
    let rt_println_bool = declare_rt_fn(&mut module, "marsh_rt_println_bool", types::I64)?;
    let rt_println_str = declare_rt_fn(&mut module, "marsh_rt_println_str", types::I64)?;
    let rt_println_float = declare_rt_fn(&mut module, "marsh_rt_println_float", types::F64)?;

    let mut compiler = AotCompiler {
        module: &mut module,
        funcs: HashMap::new(),
        func_defs: HashMap::new(),
        strings: HashMap::new(),
        rt_println_int,
        rt_println_bool,
        rt_println_str,
        rt_println_float,
    };

    // Declare all user top-level functions first (supports forward calls & recursion).
    for name in &prog.func_order {
        let fd = &prog.functions[name];
        let mut sig = compiler.module.make_signature();
        for p in &fd.params {
            sig.params.push(AbiParam::new(cl_type(&p.ty)));
        }
        let ret_ty = cl_ret_type(&fd.return_type);
        if let Some(rt) = ret_ty {
            sig.returns.push(AbiParam::new(rt));
        }
        let fid = compiler
            .module
            .declare_function(name, Linkage::Export, &sig)
            .map_err(|e| format!("declare '{}': {}", name, e))?;
        compiler.funcs.insert(name.clone(), fid);
        compiler.func_defs.insert(name.clone(), fd.clone());
    }

    // Define each function body.
    for name in &prog.func_order {
        let fd = prog.functions[name].clone();
        compiler.compile_func(name, &fd)?;
    }

    let product = module.finish();
    product
        .emit()
        .map_err(|e| format!("cranelift emit error: {}", e))
}

/// Compiles a Marsh `Program` to a standalone native executable at `out_path`.
pub fn build_executable(prog: &Program, out_path: &Path) -> Result<(), String> {
    let obj_bytes = compile_to_object(prog)?;
    let tmp_dir = std::env::temp_dir();
    let pid = std::process::id();
    let obj_path = tmp_dir.join(format!("marsh_aot_{}.o", pid));
    let rt_path = tmp_dir.join(format!("marsh_aot_rt_{}.c", pid));

    fs::write(&obj_path, &obj_bytes)
        .map_err(|e| format!("cannot write object file '{}': {}", obj_path.display(), e))?;
    fs::write(&rt_path, RUNTIME_C)
        .map_err(|e| format!("cannot write runtime shim '{}': {}", rt_path.display(), e))?;

    let status = Command::new("cc")
        .arg(&obj_path)
        .arg(&rt_path)
        .arg("-o")
        .arg(out_path)
        .status()
        .map_err(|e| format!("failed to invoke system linker 'cc': {}", e))?;

    let _ = fs::remove_file(&obj_path);
    let _ = fs::remove_file(&rt_path);

    if !status.success() {
        return Err(format!("linker 'cc' exited with status {}", status));
    }
    Ok(())
}

fn declare_rt_fn(
    module: &mut ObjectModule,
    name: &str,
    arg_ty: cranelift_codegen::ir::Type,
) -> Result<FuncId, String> {
    let mut sig = module.make_signature();
    sig.params.push(AbiParam::new(arg_ty));
    module
        .declare_function(name, Linkage::Import, &sig)
        .map_err(|e| format!("declare runtime '{}': {}", name, e))
}

fn cl_type(ty: &Type) -> cranelift_codegen::ir::Type {
    match ty {
        Type::Float => types::F64,
        _ => types::I64,
    }
}

fn cl_ret_type(ty: &Type) -> Option<cranelift_codegen::ir::Type> {
    match ty {
        Type::Void => None,
        Type::Float => Some(types::F64),
        _ => Some(types::I64),
    }
}

struct AotCompiler<'a> {
    module: &'a mut ObjectModule,
    funcs: HashMap<String, FuncId>,
    func_defs: HashMap<String, FuncDef>,
    strings: HashMap<String, DataId>,
    rt_println_int: FuncId,
    rt_println_bool: FuncId,
    rt_println_str: FuncId,
    rt_println_float: FuncId,
}

impl<'a> AotCompiler<'a> {
    fn intern_string(&mut self, s: &str) -> Result<DataId, String> {
        if let Some(&id) = self.strings.get(s) {
            return Ok(id);
        }
        let name = format!("__marsh_str_{}", self.strings.len());
        let id = self
            .module
            .declare_data(&name, Linkage::Local, false, false)
            .map_err(|e| format!("declare data: {}", e))?;
        let mut desc = DataDescription::new();
        let mut bytes = s.as_bytes().to_vec();
        bytes.push(0); // NUL-terminated for C puts
        desc.define(bytes.into_boxed_slice());
        self.module
            .define_data(id, &desc)
            .map_err(|e| format!("define data: {}", e))?;
        self.strings.insert(s.to_string(), id);
        Ok(id)
    }

    fn compile_func(&mut self, name: &str, fd: &FuncDef) -> Result<(), String> {
        let fid = self.funcs[name];
        let mut ctx = Context::new();
        ctx.func.name = UserFuncName::user(0, fid.as_u32());
        for p in &fd.params {
            ctx.func.signature.params.push(AbiParam::new(cl_type(&p.ty)));
        }
        let ret_ty = cl_ret_type(&fd.return_type);
        if let Some(rt) = ret_ty {
            ctx.func.signature.returns.push(AbiParam::new(rt));
        }

        let mut fbc = FunctionBuilderContext::new();
        let mut builder = FunctionBuilder::new(&mut ctx.func, &mut fbc);

        let entry = builder.create_block();
        builder.append_block_params_for_function_params(entry);
        builder.switch_to_block(entry);
        builder.seal_block(entry);

        let mut vars: HashMap<String, (Variable, cranelift_codegen::ir::Type)> = HashMap::new();
        for (i, p) in fd.params.iter().enumerate() {
            let ct = cl_type(&p.ty);
            let var = builder.declare_var(ct);
            let val = builder.block_params(entry)[i];
            builder.def_var(var, val);
            vars.insert(p.name.clone(), (var, ct));
        }

        let terminated = self.compile_block(&mut builder, &mut vars, &fd.body, ret_ty)?;
        if !terminated {
            if let Some(rt) = ret_ty {
                let z = if rt == types::F64 {
                    builder.ins().f64const(0.0)
                } else {
                    builder.ins().iconst(rt, 0)
                };
                builder.ins().return_(&[z]);
            } else {
                builder.ins().return_(&[]);
            }
        }

        builder.finalize(self.module.isa().frontend_config());
        self.module
            .define_function(fid, &mut ctx)
            .map_err(|e| format!("define '{}': {}", name, e))?;
        Ok(())
    }

    fn compile_block(
        &mut self,
        b: &mut FunctionBuilder,
        vars: &mut HashMap<String, (Variable, cranelift_codegen::ir::Type)>,
        block: &Block,
        ret_ty: Option<cranelift_codegen::ir::Type>,
    ) -> Result<bool, String> {
        let mut terminated = false;
        for st in &block.stmts {
            if terminated {
                break;
            }
            terminated = self.compile_stmt(b, vars, st, ret_ty)?;
        }
        Ok(terminated)
    }

    fn compile_stmt(
        &mut self,
        b: &mut FunctionBuilder,
        vars: &mut HashMap<String, (Variable, cranelift_codegen::ir::Type)>,
        st: &Stmt,
        ret_ty: Option<cranelift_codegen::ir::Type>,
    ) -> Result<bool, String> {
        match st {
            Stmt::Block(blk) => self.compile_block(b, vars, blk, ret_ty),
            Stmt::VarDecl { name, init, ty, .. } => {
                let ct = cl_type(ty);
                let val = if let Some(ref e) = init {
                    self.compile_expr(b, vars, e)?
                } else if ct == types::F64 {
                    b.ins().f64const(0.0)
                } else {
                    b.ins().iconst(ct, 0)
                };
                let var = b.declare_var(ct);
                b.def_var(var, val);
                vars.insert(name.clone(), (var, ct));
                Ok(false)
            }
            Stmt::Assign { target, op, value } => {
                let ExprKind::VarRef(name) = &target.kind else {
                    return Err("AOT Phase 1 supports variable assignments only".to_string());
                };
                let (var, ct) = *vars
                    .get(name)
                    .ok_or_else(|| format!("unknown variable '{}'", name))?;
                let rhs = self.compile_expr(b, vars, value)?;
                let new_val = if *op == TokenKind::Assign {
                    rhs
                } else {
                    let lhs = b.use_var(var);
                    let bin = match op {
                        TokenKind::PlusEq => TokenKind::Plus,
                        TokenKind::MinusEq => TokenKind::Minus,
                        TokenKind::StarEq => TokenKind::Star,
                        TokenKind::SlashEq => TokenKind::Slash,
                        TokenKind::PercentEq => TokenKind::Percent,
                        _ => TokenKind::Plus,
                    };
                    emit_binary(b, bin, lhs, rhs, ct)
                };
                b.def_var(var, new_val);
                Ok(false)
            }
            Stmt::Expr(e) => {
                let _ = self.compile_expr(b, vars, e)?;
                Ok(false)
            }
            Stmt::Return(val) => {
                if let Some(rt) = ret_ty {
                    let v = if let Some(ref e) = val {
                        self.compile_expr(b, vars, e)?
                    } else if rt == types::F64 {
                        b.ins().f64const(0.0)
                    } else {
                        b.ins().iconst(rt, 0)
                    };
                    b.ins().return_(&[v]);
                } else {
                    b.ins().return_(&[]);
                }
                Ok(true)
            }
            Stmt::If { cond, then_block, else_stmt } => {
                let c = self.compile_expr(b, vars, cond)?;
                let then_bb = b.create_block();
                let else_bb = b.create_block();
                let merge_bb = b.create_block();
                b.ins().brif(c, then_bb, &[], else_bb, &[]);

                b.switch_to_block(then_bb);
                b.seal_block(then_bb);
                let then_term = self.compile_block(b, vars, then_block, ret_ty)?;
                if !then_term {
                    b.ins().jump(merge_bb, &[]);
                }

                b.switch_to_block(else_bb);
                b.seal_block(else_bb);
                let else_term = if let Some(ref es) = else_stmt {
                    self.compile_stmt(b, vars, es, ret_ty)?
                } else {
                    false
                };
                if !else_term {
                    b.ins().jump(merge_bb, &[]);
                }

                b.switch_to_block(merge_bb);
                b.seal_block(merge_bb);
                Ok(then_term && else_term)
            }
            Stmt::While { cond, body } => {
                let header_bb = b.create_block();
                let body_bb = b.create_block();
                let exit_bb = b.create_block();
                b.ins().jump(header_bb, &[]);

                b.switch_to_block(header_bb);
                let c = self.compile_expr(b, vars, cond)?;
                b.ins().brif(c, body_bb, &[], exit_bb, &[]);

                b.switch_to_block(body_bb);
                b.seal_block(body_bb);
                let term = self.compile_block(b, vars, body, ret_ty)?;
                if !term {
                    b.ins().jump(header_bb, &[]);
                }
                b.seal_block(header_bb);

                b.switch_to_block(exit_bb);
                b.seal_block(exit_bb);
                Ok(false)
            }
            Stmt::For { init, cond, post, body } => {
                if let Some(ref i) = init {
                    self.compile_stmt(b, vars, i, ret_ty)?;
                }
                let header_bb = b.create_block();
                let body_bb = b.create_block();
                let exit_bb = b.create_block();
                b.ins().jump(header_bb, &[]);

                b.switch_to_block(header_bb);
                if let Some(ref c_expr) = cond {
                    let c = self.compile_expr(b, vars, c_expr)?;
                    b.ins().brif(c, body_bb, &[], exit_bb, &[]);
                } else {
                    b.ins().jump(body_bb, &[]);
                }

                b.switch_to_block(body_bb);
                b.seal_block(body_bb);
                let term = self.compile_block(b, vars, body, ret_ty)?;
                if !term {
                    if let Some(ref p) = post {
                        self.compile_stmt(b, vars, p, ret_ty)?;
                    }
                    b.ins().jump(header_bb, &[]);
                }
                b.seal_block(header_bb);

                b.switch_to_block(exit_bb);
                b.seal_block(exit_bb);
                Ok(false)
            }
            other => Err(format!("AOT Phase 1 does not yet support statement: {:?}", other)),
        }
    }

    fn compile_expr(
        &mut self,
        b: &mut FunctionBuilder,
        vars: &mut HashMap<String, (Variable, cranelift_codegen::ir::Type)>,
        ex: &Expr,
    ) -> Result<cranelift_codegen::ir::Value, String> {
        match &ex.kind {
            ExprKind::Int(v) => Ok(b.ins().iconst(types::I64, *v)),
            ExprKind::Bool(v) => Ok(b.ins().iconst(types::I64, if *v { 1 } else { 0 })),
            ExprKind::Float(v) => Ok(b.ins().f64const(*v)),
            ExprKind::Char(c) => Ok(b.ins().iconst(types::I64, *c as i64)),
            ExprKind::Null => Ok(b.ins().iconst(types::I64, 0)),
            ExprKind::String(s) => {
                let id = self.intern_string(s)?;
                let gv = self.module.declare_data_in_func(id, b.func);
                Ok(b.ins().symbol_value(types::I64, gv))
            }
            ExprKind::VarRef(name) => {
                let (var, _) = *vars
                    .get(name)
                    .ok_or_else(|| format!("unknown variable '{}'", name))?;
                Ok(b.use_var(var))
            }
            ExprKind::Unary { op, expr } => {
                let v = self.compile_expr(b, vars, expr)?;
                match op {
                    TokenKind::Minus => {
                        if ex.ty == Type::Float {
                            Ok(b.ins().fneg(v))
                        } else {
                            Ok(b.ins().ineg(v))
                        }
                    }
                    TokenKind::Bang => {
                        let cmp = b.ins().icmp_imm_s(IntCC::Equal, v, 0);
                        Ok(b.ins().uextend(types::I64, cmp))
                    }
                    _ => Ok(v),
                }
            }
            ExprKind::IncDec { op, target, prefix } => {
                let ExprKind::VarRef(name) = &target.kind else {
                    return Err("AOT Phase 1 supports ++/-- on variables only".to_string());
                };
                let (var, _) = *vars
                    .get(name)
                    .ok_or_else(|| format!("unknown variable '{}'", name))?;
                let old = b.use_var(var);
                let new_val = if *op == TokenKind::PlusPlus {
                    b.ins().iadd_imm_s(old, 1)
                } else {
                    b.ins().iadd_imm_s(old, -1)
                };
                b.def_var(var, new_val);
                Ok(if *prefix { new_val } else { old })
            }
            ExprKind::Binary { left, op, right } => {
                let l = self.compile_expr(b, vars, left)?;
                let r = self.compile_expr(b, vars, right)?;
                let ct = cl_type(&left.ty);
                Ok(emit_binary(b, *op, l, r, ct))
            }
            ExprKind::Call {
                func_name,
                is_native,
                args,
                ..
            } => {
                let fname = func_name.as_deref().unwrap_or("");
                if *is_native && fname == "system.console.writeLine" {
                    if let Some(arg) = args.first() {
                        let val = self.compile_expr(b, vars, arg)?;
                        let rt_id = match arg.ty {
                            Type::String => self.rt_println_str,
                            Type::Bool => self.rt_println_bool,
                            Type::Float => self.rt_println_float,
                            _ => self.rt_println_int,
                        };
                        let callee = self.module.declare_func_in_func(rt_id, b.func);
                        b.ins().call(callee, &[val]);
                    }
                    return Ok(b.ins().iconst(types::I64, 0));
                }
                let fid = *self
                    .funcs
                    .get(fname)
                    .ok_or_else(|| format!("AOT Phase 1: unsupported call '{}'", fname))?;
                let mut arg_vals = Vec::with_capacity(args.len());
                for a in args {
                    arg_vals.push(self.compile_expr(b, vars, a)?);
                }
                let callee = self.module.declare_func_in_func(fid, b.func);
                let call = b.ins().call(callee, &arg_vals);
                let results = b.inst_results(call);
                if let Some(&res) = results.first() {
                    Ok(res)
                } else {
                    Ok(b.ins().iconst(types::I64, 0))
                }
            }
            ExprKind::Ternary {
                cond,
                then_expr,
                else_expr,
            } => {
                let c = self.compile_expr(b, vars, cond)?;
                let ct = cl_type(&ex.ty);
                let then_bb = b.create_block();
                let else_bb = b.create_block();
                let merge_bb = b.create_block();
                b.append_block_param(merge_bb, ct);
                b.ins().brif(c, then_bb, &[], else_bb, &[]);

                b.switch_to_block(then_bb);
                b.seal_block(then_bb);
                let tv = self.compile_expr(b, vars, then_expr)?;
                b.ins().jump(merge_bb, &[tv.into()]);

                b.switch_to_block(else_bb);
                b.seal_block(else_bb);
                let ev = self.compile_expr(b, vars, else_expr)?;
                b.ins().jump(merge_bb, &[ev.into()]);

                b.switch_to_block(merge_bb);
                b.seal_block(merge_bb);
                Ok(b.block_params(merge_bb)[0])
            }
            other => Err(format!("AOT Phase 1 does not yet support expr: {:?}", other)),
        }
    }
}

fn emit_binary(
    b: &mut FunctionBuilder,
    op: TokenKind,
    l: cranelift_codegen::ir::Value,
    r: cranelift_codegen::ir::Value,
    ct: cranelift_codegen::ir::Type,
) -> cranelift_codegen::ir::Value {
    if ct == types::F64 {
        return match op {
            TokenKind::Plus => b.ins().fadd(l, r),
            TokenKind::Minus => b.ins().fsub(l, r),
            TokenKind::Star => b.ins().fmul(l, r),
            TokenKind::Slash => b.ins().fdiv(l, r),
            TokenKind::Eq => {
                let c = b.ins().fcmp(FloatCC::Equal, l, r);
                b.ins().uextend(types::I64, c)
            }
            TokenKind::Neq => {
                let c = b.ins().fcmp(FloatCC::NotEqual, l, r);
                b.ins().uextend(types::I64, c)
            }
            TokenKind::Lt => {
                let c = b.ins().fcmp(FloatCC::LessThan, l, r);
                b.ins().uextend(types::I64, c)
            }
            TokenKind::Lte => {
                let c = b.ins().fcmp(FloatCC::LessThanOrEqual, l, r);
                b.ins().uextend(types::I64, c)
            }
            TokenKind::Gt => {
                let c = b.ins().fcmp(FloatCC::GreaterThan, l, r);
                b.ins().uextend(types::I64, c)
            }
            TokenKind::Gte => {
                let c = b.ins().fcmp(FloatCC::GreaterThanOrEqual, l, r);
                b.ins().uextend(types::I64, c)
            }
            _ => b.ins().fadd(l, r),
        };
    }

    match op {
        TokenKind::Plus => b.ins().iadd(l, r),
        TokenKind::Minus => b.ins().isub(l, r),
        TokenKind::Star => b.ins().imul(l, r),
        TokenKind::Slash => b.ins().sdiv(l, r),
        TokenKind::Percent => b.ins().srem(l, r),
        TokenKind::And => b.ins().band(l, r),
        TokenKind::OrOp => b.ins().bor(l, r),
        TokenKind::Eq => {
            let c = b.ins().icmp(IntCC::Equal, l, r);
            b.ins().uextend(types::I64, c)
        }
        TokenKind::Neq => {
            let c = b.ins().icmp(IntCC::NotEqual, l, r);
            b.ins().uextend(types::I64, c)
        }
        TokenKind::Lt => {
            let c = b.ins().icmp(IntCC::SignedLessThan, l, r);
            b.ins().uextend(types::I64, c)
        }
        TokenKind::Lte => {
            let c = b.ins().icmp(IntCC::SignedLessThanOrEqual, l, r);
            b.ins().uextend(types::I64, c)
        }
        TokenKind::Gt => {
            let c = b.ins().icmp(IntCC::SignedGreaterThan, l, r);
            b.ins().uextend(types::I64, c)
        }
        TokenKind::Gte => {
            let c = b.ins().icmp(IntCC::SignedGreaterThanOrEqual, l, r);
            b.ins().uextend(types::I64, c)
        }
        _ => b.ins().iadd(l, r),
    }
}
