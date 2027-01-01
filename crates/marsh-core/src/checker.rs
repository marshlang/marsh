use std::collections::HashMap;

use marsh_frontend::ast::{self, Decl, Visibility};
use marsh_frontend::{Span, TokenKind};

use crate::generics::{make_type_env, mangle_name, unify_type_ref};
use crate::ir::*;
use crate::loader::LoadedProgram;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CheckError {
    pub span: Span,
    pub message: String,
}

impl std::fmt::Display for CheckError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}: type error: {}", self.span, self.message)
    }
}

struct Scope {
    vars: HashMap<String, Type>,
    parent: Option<Box<Scope>>,
}

impl Scope {
    fn new() -> Self {
        Self {
            vars: HashMap::new(),
            parent: None,
        }
    }

    fn child(parent: Scope) -> Self {
        Self {
            vars: HashMap::new(),
            parent: Some(Box::new(parent)),
        }
    }

    fn into_parent(self) -> Scope {
        *self.parent.unwrap()
    }

    fn define(&mut self, name: impl Into<String>, ty: Type) {
        self.vars.insert(name.into(), ty);
    }

    fn lookup(&self, name: &str) -> Option<&Type> {
        if let Some(t) = self.vars.get(name) {
            Some(t)
        } else if let Some(p) = &self.parent {
            p.lookup(name)
        } else {
            None
        }
    }
}

pub struct Checker {
    prog: Program,
    errors: Vec<CheckError>,
    cur_class: Option<String>,
    cur_ret_type: Type,
    type_param_env: HashMap<String, Type>,
    class_asts: Vec<ast::ClassDecl>,
    func_asts: Vec<ast::FuncDecl>,
    generic_funcs: HashMap<String, ast::FuncDecl>,
    generic_methods: HashMap<String, HashMap<String, ast::MethodDecl>>,
}

impl Default for Checker {
    fn default() -> Self {
        Self::new()
    }
}

impl Checker {
    pub fn new() -> Self {
        Self {
            prog: Program::default(),
            errors: Vec::new(),
            cur_class: None,
            cur_ret_type: Type::Void,
            type_param_env: HashMap::new(),
            class_asts: Vec::new(),
            func_asts: Vec::new(),
            generic_funcs: HashMap::new(),
            generic_methods: HashMap::new(),
        }
    }

    fn add_error(&mut self, span: &Span, msg: impl Into<String>) {
        self.errors.push(CheckError {
            span: span.clone(),
            message: msg.into(),
        });
    }

    pub fn check_program(mut self, loaded: &LoadedProgram) -> (Program, Vec<CheckError>) {
        // Pass 1: register top-level type & function declarations.
        for decl in &loaded.decls {
            match decl {
                Decl::Enum(d) => self.register_enum(d),
                Decl::Interface(d) => self.register_interface(d),
                Decl::Class(d) => self.register_class(d),
                Decl::Func(d) => self.register_func(d),
            }
        }

        // Pass 2: resolve interface methods, class fields & method signatures.
        let mut iface_asts = Vec::new();
        for decl in &loaded.decls {
            if let Decl::Interface(d) = decl {
                iface_asts.push(d.clone());
            }
        }
        for d in &iface_asts {
            let mut methods = HashMap::new();
            for m in &d.methods {
                let params = self.resolve_params(&m.params);
                let ret = self.resolve_type(&m.return_type);
                methods.insert(
                    m.name.clone(),
                    MethodSig {
                        name: m.name.clone(),
                        params,
                        return_type: ret,
                    },
                );
            }
            if let Some(iface) = self.prog.interfaces.get_mut(&d.name) {
                iface.methods = methods;
            }
        }

        let class_asts = self.class_asts.clone();
        for d in &class_asts {
            self.resolve_class_header(d);
        }

        let func_asts = self.func_asts.clone();
        for d in &func_asts {
            if !d.type_params.is_empty() {
                continue;
            }
            let params = self.resolve_params(&d.params);
            let ret = self.resolve_type(&d.return_type);
            if let Some(fn_def) = self.prog.functions.get_mut(&d.name) {
                fn_def.params = params;
                fn_def.return_type = ret;
            }
        }

        // Pass 3: check class method bodies and top-level function bodies.
        for d in &class_asts {
            if !d.type_params.is_empty() {
                continue;
            }
            self.cur_class = Some(d.name.clone());
            let mut checked_methods = Vec::new();
            for md in &d.methods {
                if !md.type_params.is_empty() {
                    continue;
                }
                let params = self.resolve_params(&md.params);
                let ret = self.resolve_type(&md.return_type);
                self.cur_ret_type = ret.clone();
                let body = md.body.as_ref().map(|b| {
                    let mut sc = Scope::new();
                    for p in &params {
                        sc.define(p.name.clone(), p.ty.clone());
                    }
                    self.check_block(b, &mut sc)
                });
                checked_methods.push((md.name.clone(), body));
            }
            if let Some(cls) = self.prog.classes.get_mut(&d.name) {
                for (mname, body) in checked_methods {
                    if let Some(m) = cls.methods.iter_mut().find(|m| m.name == mname) {
                        m.body = body;
                    }
                }
            }
        }
        self.cur_class = None;

        for d in &func_asts {
            if !d.type_params.is_empty() {
                continue;
            }
            let params = self.resolve_params(&d.params);
            let ret = self.resolve_type(&d.return_type);
            self.cur_ret_type = ret;
            let mut sc = Scope::new();
            for p in &params {
                sc.define(p.name.clone(), p.ty.clone());
            }
            let body = self.check_block(&d.body, &mut sc);
            if let Some(fn_def) = self.prog.functions.get_mut(&d.name) {
                fn_def.body = body;
            }
        }

        (self.prog, self.errors)
    }

    fn register_enum(&mut self, d: &ast::EnumDecl) {
        if self.prog.enums.contains_key(&d.name) {
            self.add_error(&d.span, format!("duplicate enum '{}'", d.name));
            return;
        }
        let mut variants = HashMap::new();
        for (i, v) in d.variants.iter().enumerate() {
            variants.insert(v.clone(), i);
        }
        self.prog.enums.insert(
            d.name.clone(),
            EnumDef {
                name: d.name.clone(),
                visibility: d.visibility,
                is_error: d.is_error,
                variants,
                order: d.variants.clone(),
            },
        );
    }

    fn register_interface(&mut self, d: &ast::InterfaceDecl) {
        if self.prog.interfaces.contains_key(&d.name) {
            self.add_error(&d.span, format!("duplicate interface '{}'", d.name));
            return;
        }
        self.prog.interfaces.insert(
            d.name.clone(),
            InterfaceDef {
                name: d.name.clone(),
                visibility: d.visibility,
                methods: HashMap::new(),
            },
        );
    }

    fn register_class(&mut self, d: &ast::ClassDecl) {
        if self.prog.classes.contains_key(&d.name) {
            self.add_error(&d.span, format!("duplicate class '{}'", d.name));
            return;
        }
        self.prog.classes.insert(
            d.name.clone(),
            ClassDef {
                name: d.name.clone(),
                visibility: d.visibility,
                is_abstract: d.is_abstract,
                is_record: d.is_record,
                base: None,
                interfaces: Vec::new(),
                fields: Vec::new(),
                methods: Vec::new(),
            },
        );
        self.prog.class_order.push(d.name.clone());
        self.class_asts.push(d.clone());
    }

    fn register_func(&mut self, d: &ast::FuncDecl) {
        if !d.type_params.is_empty() {
            self.generic_funcs.insert(d.name.clone(), d.clone());
            return;
        }
        if self.prog.functions.contains_key(&d.name) {
            return;
        }
        self.prog.functions.insert(
            d.name.clone(),
            FuncDef {
                name: d.name.clone(),
                module: d.span.file.clone(),
                visibility: d.visibility,
                is_test: d.is_test,
                test_name: d.test_name.clone(),
                is_skip: d.is_skip,
                skip_reason: d.skip_reason.clone(),
                params: Vec::new(),
                return_type: Type::Void,
                body: Block { stmts: Vec::new() },
            },
        );
        self.prog.func_order.push(d.name.clone());
        self.func_asts.push(d.clone());
    }

    fn resolve_class_header(&mut self, d: &ast::ClassDecl) {
        if !d.type_params.is_empty() {
            return;
        }
        let mut base = None;
        let mut interfaces = Vec::new();
        for b in &d.bases {
            if self.prog.interfaces.contains_key(&b.name) {
                interfaces.push(b.name.clone());
            } else if self.prog.classes.contains_key(&b.name) {
                base = Some(b.name.clone());
            }
        }

        let mut fields = Vec::new();
        for p in &d.primary_params {
            let ty = self.resolve_type(&p.ty);
            fields.push(FieldDef {
                name: p.name.clone(),
                owner: d.name.clone(),
                ty,
                visibility: p.visibility.unwrap_or(Visibility::Public),
                is_static: false,
                is_readonly: d.is_record,
                init: None,
            });
        }
        for f in &d.fields {
            let ty = self.resolve_type(&f.ty);
            let mut sc = Scope::new();
            let init = f.init.as_ref().map(|e| self.check_expr(e, &mut sc));
            fields.push(FieldDef {
                name: f.name.clone(),
                owner: d.name.clone(),
                ty,
                visibility: f.visibility,
                is_static: f.is_static,
                is_readonly: f.is_readonly,
                init,
            });
        }
        for pr in &d.properties {
            let ty = self.resolve_type(&pr.ty);
            if pr.computed.is_none() {
                let mut sc = Scope::new();
                let init = pr.init.as_ref().map(|e| self.check_expr(e, &mut sc));
                fields.push(FieldDef {
                    name: pr.name.clone(),
                    owner: d.name.clone(),
                    ty,
                    visibility: pr.visibility,
                    is_static: false,
                    is_readonly: false,
                    init,
                });
            }
        }

        let mut methods = Vec::new();
        for md in &d.methods {
            if !md.type_params.is_empty() {
                self.generic_methods
                    .entry(d.name.clone())
                    .or_default()
                    .insert(md.name.clone(), md.clone());
                continue;
            }
            let params = self.resolve_params(&md.params);
            let ret = self.resolve_type(&md.return_type);
            methods.push(MethodDef {
                name: md.name.clone(),
                owner: d.name.clone(),
                visibility: md.visibility,
                is_static: md.is_static,
                is_abstract: md.is_abstract,
                is_virtual: md.is_virtual,
                is_override: md.is_override,
                is_extern: md.is_extern,
                native_name: md.native_name.clone(),
                params,
                return_type: ret,
                body: None,
            });
        }

        if let Some(cls) = self.prog.classes.get_mut(&d.name) {
            cls.base = base;
            cls.interfaces = interfaces;
            cls.fields = fields;
            cls.methods = methods;
        }
    }

    fn resolve_params(&mut self, params: &[ast::Param]) -> Vec<Param> {
        params
            .iter()
            .map(|p| Param {
                name: p.name.clone(),
                ty: self.resolve_type(&p.ty),
                is_this: p.is_this,
            })
            .collect()
    }

    fn resolve_type(&mut self, r: &ast::TypeRef) -> Type {
        if !r.tuple_args.is_empty() {
            let elems: Vec<Type> = r.tuple_args.iter().map(|t| self.resolve_type(t)).collect();
            let mut ty = Type::Tuple(elems);
            if r.nullable {
                ty = Type::Nullable(Box::new(ty));
            }
            if let Some(e) = &r.err_type {
                let et = self.resolve_type(e);
                ty = Type::ErrorUnion { value: Box::new(ty), err: Box::new(et) };
            }
            return ty;
        }

        let mut base = match r.name.as_str() {
            "void" => Type::Void,
            "int" => Type::Int,
            "float" => Type::Float,
            "bool" => Type::Bool,
            "char" => Type::Char,
            "string" => Type::String,
            "any" => Type::Any,
            "List" => {
                let elem = r.type_args.first().map(|t| self.resolve_type(t)).unwrap_or(Type::Any);
                Type::List(Box::new(elem))
            }
            "Map" => {
                let k = r.type_args.first().map(|t| self.resolve_type(t)).unwrap_or(Type::Any);
                let v = r.type_args.get(1).map(|t| self.resolve_type(t)).unwrap_or(Type::Any);
                Type::Map(Box::new(k), Box::new(v))
            }
            "Task" => {
                let elem = r.type_args.first().map(|t| self.resolve_type(t)).unwrap_or(Type::Void);
                Type::Task(Box::new(elem))
            }
            "Chan" => {
                let elem = r.type_args.first().map(|t| self.resolve_type(t)).unwrap_or(Type::Any);
                Type::Chan(Box::new(elem))
            }
            "Func" => {
                let mut resolved: Vec<Type> = r.type_args.iter().map(|t| self.resolve_type(t)).collect();
                let ret = resolved.pop().unwrap_or(Type::Void);
                Type::Func { params: resolved, ret: Box::new(ret) }
            }
            name => {
                if let Some(tp) = self.type_param_env.get(name) {
                    tp.clone()
                } else if let Some(e) = self.prog.enums.get(name) {
                    if e.is_error {
                        Type::ErrorEnum(name.to_string())
                    } else {
                        Type::Enum(name.to_string())
                    }
                } else if self.prog.interfaces.contains_key(name) {
                    Type::Interface(name.to_string())
                } else if self.prog.classes.contains_key(name) {
                    Type::Class(name.to_string())
                } else {
                    self.add_error(&r.span, format!("unknown type '{}'", name));
                    Type::Invalid
                }
            }
        };

        if r.nullable {
            base = Type::Nullable(Box::new(base));
        }
        if let Some(e) = &r.err_type {
            let et = self.resolve_type(e);
            base = Type::ErrorUnion { value: Box::new(base), err: Box::new(et) };
        }
        base
    }

    fn is_assignable(&self, target: &Type, value: &Type) -> bool {
        if target == value || target.is_invalid() || value.is_invalid() {
            return true;
        }
        if matches!(target, Type::Any) {
            return true;
        }
        if let (Type::List(_), Type::List(ve)) = (target, value) {
            if matches!(**ve, Type::Any) {
                return true;
            }
        }
        if let (Type::Map(_, _), Type::Map(vk, vv)) = (target, value) {
            if matches!(**vk, Type::Any) && matches!(**vv, Type::Any) {
                return true;
            }
        }
        if let Type::Nullable(elem) = target {
            if matches!(value, Type::Null) || self.is_assignable(elem, value) {
                return true;
            }
        }
        if let Type::ErrorUnion { value: tv, .. } = target {
            if self.is_assignable(tv, value) {
                return true;
            }
        }
        if let (Type::Class(c_name), Type::Interface(i_name)) = (value, target) {
            if let Some(cls) = self.prog.classes.get(c_name) {
                if cls.interfaces.contains(i_name) {
                    return true;
                }
            }
        }
        matches!((target, value), (Type::Float, Type::Int))
    }

    fn check_block(&mut self, b: &ast::Block, sc: &mut Scope) -> Block {
        let stmts = b.stmts.iter().map(|s| self.check_stmt(s, sc)).collect();
        Block { stmts }
    }

    fn check_stmt(&mut self, st: &ast::Stmt, sc: &mut Scope) -> Stmt {
        match st {
            ast::Stmt::Block(b) => {
                let mut inner = Scope::child(std::mem::replace(sc, Scope::new()));
                let blk = self.check_block(b, &mut inner);
                *sc = inner.into_parent();
                Stmt::Block(blk)
            }
            ast::Stmt::VarDecl { span, ty, name, names, init } => {
                let init_ir = init.as_ref().map(|e| self.check_expr(e, sc));
                if !names.is_empty() {
                    let elem_types = match init_ir.as_ref().map(|e| &e.ty) {
                        Some(Type::Tuple(ts)) => ts.clone(),
                        _ => Vec::new(),
                    };
                    for (i, n) in names.iter().enumerate() {
                        let t = elem_types.get(i).cloned().unwrap_or(Type::Any);
                        sc.define(n.clone(), t);
                    }
                    return Stmt::VarDecl {
                        name: String::new(),
                        names: names.clone(),
                        ty: Type::Void,
                        init: init_ir,
                    };
                }
                let final_ty = if let Some(tr) = ty {
                    let declared = self.resolve_type(tr);
                    if let Some(ref ie) = init_ir {
                        if !self.is_assignable(&declared, &ie.ty) {
                            self.add_error(
                                span,
                                format!("cannot assign '{}' to '{}'", ie.ty, declared),
                            );
                        }
                    }
                    declared
                } else if let Some(ref ie) = init_ir {
                    ie.ty.clone()
                } else {
                    Type::Any
                };
                sc.define(name.clone(), final_ty.clone());
                Stmt::VarDecl {
                    name: name.clone(),
                    names: Vec::new(),
                    ty: final_ty,
                    init: init_ir,
                }
            }
            ast::Stmt::Assign { target, op, value, .. } => {
                let t = self.check_expr(target, sc);
                let v = self.check_expr(value, sc);
                match &t.kind {
                    ExprKind::FieldRef { object, name, .. } => {
                        let owner = match object {
                            Some(obj) => match &obj.ty {
                                Type::Class(cn) => Some(cn.clone()),
                                _ => None,
                            },
                            None => self.cur_class.clone(),
                        };
                        if let Some(cn) = owner {
                            if self.lookup_field(&cn, name).map(|f| f.is_readonly).unwrap_or(false) {
                                self.add_error(
                                    &t.span,
                                    format!("cannot assign to readonly field '{}.{}'", cn, name),
                                );
                            }
                        }
                    }
                    ExprKind::StaticFieldRef { owner, name } => {
                        if self.lookup_field(owner, name).map(|f| f.is_readonly).unwrap_or(false) {
                            self.add_error(
                                &t.span,
                                format!("cannot assign to readonly field '{}.{}'", owner, name),
                            );
                        }
                    }
                    _ => {}
                }
                Stmt::Assign { target: t, op: *op, value: v }
            }
            ast::Stmt::Expr { expr, .. } => Stmt::Expr(self.check_expr(expr, sc)),
            ast::Stmt::If { cond, then_block, else_stmt, .. } => {
                let c = self.check_expr(cond, sc);
                let t = self.check_block(then_block, sc);
                let e = else_stmt.as_ref().map(|s| Box::new(self.check_stmt(s, sc)));
                Stmt::If { cond: c, then_block: t, else_stmt: e }
            }
            ast::Stmt::While { cond, body, .. } => {
                let c = self.check_expr(cond, sc);
                let b = self.check_block(body, sc);
                Stmt::While { cond: c, body: b }
            }
            ast::Stmt::For { init, cond, post, body, .. } => {
                let i = init.as_ref().map(|s| Box::new(self.check_stmt(s, sc)));
                let c = cond.as_ref().map(|e| self.check_expr(e, sc));
                let p = post.as_ref().map(|s| Box::new(self.check_stmt(s, sc)));
                let b = self.check_block(body, sc);
                Stmt::For { init: i, cond: c, post: p, body: b }
            }
            ast::Stmt::ForEach { name, names, iterable, body, .. } => {
                if let ast::Expr::Range { start, end, .. } = iterable {
                    let s = self.check_expr(start, sc);
                    let e = self.check_expr(end, sc);
                    sc.define(name.clone(), Type::Int);
                    let b = self.check_block(body, sc);
                    return Stmt::ForEach {
                        name: name.clone(),
                        names: Vec::new(),
                        elem_type: Type::Int,
                        iterable: None,
                        range_start: Some(s),
                        range_end: Some(e),
                        body: b,
                    };
                }
                let it = self.check_expr(iterable, sc);
                let elem_ty = match &it.ty {
                    Type::List(e) | Type::Chan(e) => (**e).clone(),
                    Type::String => Type::Char,
                    _ => Type::Any,
                };
                if !names.is_empty() {
                    match &it.ty {
                        Type::Map(k, v) if names.len() == 2 => {
                            sc.define(names[0].clone(), (**k).clone());
                            sc.define(names[1].clone(), (**v).clone());
                        }
                        Type::List(e) | Type::Chan(e) => {
                            if let Type::Tuple(ref ts) = **e {
                                for (i, n) in names.iter().enumerate() {
                                    let t = ts.get(i).cloned().unwrap_or(Type::Any);
                                    sc.define(n.clone(), t);
                                }
                            } else {
                                for n in names {
                                    sc.define(n.clone(), Type::Any);
                                }
                            }
                        }
                        _ => {
                            for n in names {
                                sc.define(n.clone(), Type::Any);
                            }
                        }
                    }
                } else {
                    sc.define(name.clone(), elem_ty.clone());
                }
                let b = self.check_block(body, sc);
                Stmt::ForEach {
                    name: name.clone(),
                    names: names.clone(),
                    elem_type: elem_ty,
                    iterable: Some(it),
                    range_start: None,
                    range_end: None,
                    body: b,
                }
            }
            ast::Stmt::Return { span, value } => {
                let v = value.as_ref().map(|e| self.check_expr(e, sc));
                if let Some(ref expr) = v {
                    if !self.is_assignable(&self.cur_ret_type, &expr.ty) {
                        self.add_error(
                            span,
                            format!(
                                "cannot return '{}' from function returning '{}'",
                                expr.ty, self.cur_ret_type
                            ),
                        );
                    }
                }
                Stmt::Return(v)
            }
            ast::Stmt::Fail { span, value } => {
                let v = self.check_expr(value, sc);
                if !self.cur_ret_type.is_error_union() {
                    self.add_error(
                        span,
                        "'fail' can only be used in functions returning an error union T!E",
                    );
                }
                Stmt::Fail(v)
            }
            ast::Stmt::Defer { stmt, .. } => Stmt::Defer(Box::new(self.check_stmt(stmt, sc))),
            ast::Stmt::Break(_) => Stmt::Break,
            ast::Stmt::Continue(_) => Stmt::Continue,
        }
    }

    fn lookup_field(&self, cls_name: &str, name: &str) -> Option<FieldDef> {
        let mut cur = Some(cls_name.to_string());
        while let Some(cn) = cur {
            if let Some(cls) = self.prog.classes.get(&cn) {
                if let Some(f) = cls.fields.iter().find(|f| f.name == name) {
                    return Some(f.clone());
                }
                cur = cls.base.clone();
            } else {
                break;
            }
        }
        None
    }

    fn lookup_method(&self, cls_name: &str, name: &str) -> Option<MethodDef> {
        let mut cur = Some(cls_name.to_string());
        while let Some(cn) = cur {
            if let Some(cls) = self.prog.classes.get(&cn) {
                if let Some(m) = cls.methods.iter().find(|m| m.name == name) {
                    return Some(m.clone());
                }
                cur = cls.base.clone();
            } else {
                break;
            }
        }
        None
    }

    fn check_expr(&mut self, ex: &ast::Expr, sc: &mut Scope) -> Expr {
        let sp = ex.span().clone();
        match ex {
            ast::Expr::Int { value, .. } => Expr { span: sp, ty: Type::Int, kind: ExprKind::Int(*value) },
            ast::Expr::Float { value, .. } => Expr { span: sp, ty: Type::Float, kind: ExprKind::Float(*value) },
            ast::Expr::String { value, .. } => Expr { span: sp, ty: Type::String, kind: ExprKind::String(value.clone()) },
            ast::Expr::Char { value, .. } => Expr { span: sp, ty: Type::Char, kind: ExprKind::Char(*value) },
            ast::Expr::Bool { value, .. } => Expr { span: sp, ty: Type::Bool, kind: ExprKind::Bool(*value) },
            ast::Expr::Null(_) => Expr { span: sp, ty: Type::Null, kind: ExprKind::Null },
            ast::Expr::This(_) => {
                let ty = self.cur_class.clone().map(Type::Class).unwrap_or(Type::Invalid);
                Expr { span: sp, ty, kind: ExprKind::This }
            }
            ast::Expr::Ident { name, .. } => {
                if let Some(t) = sc.lookup(name) {
                    return Expr { span: sp, ty: t.clone(), kind: ExprKind::VarRef(name.clone()) };
                }
                if let Some(ref cn) = self.cur_class.clone() {
                    if let Some(pr) = self
                        .class_asts
                        .iter()
                        .find(|c| c.name == *cn)
                        .and_then(|c| c.properties.iter().find(|p| p.name == *name && p.computed.is_some()))
                        .cloned()
                    {
                        if let Some(ref comp_expr) = pr.computed {
                            return self.check_expr(comp_expr, sc);
                        }
                    }
                    if let Some(f) = self.lookup_field(cn, name) {
                        if f.is_static {
                            return Expr {
                                span: sp,
                                ty: f.ty,
                                kind: ExprKind::StaticFieldRef { owner: f.owner, name: f.name },
                            };
                        }
                        return Expr {
                            span: sp,
                            ty: f.ty,
                            kind: ExprKind::FieldRef { object: None, owner: f.owner, name: f.name, safe: false },
                        };
                    }
                }
                self.add_error(&sp, format!("undefined identifier '{}'", name));
                Expr { span: sp, ty: Type::Invalid, kind: ExprKind::VarRef(name.clone()) }
            }
            ast::Expr::InterpString { parts, .. } => {
                let ir_parts = parts
                    .iter()
                    .map(|p| match p {
                        ast::InterpPart::Text(t) => InterpPart::Text(t.clone()),
                        ast::InterpPart::Expr(e) => InterpPart::Expr(self.check_expr(e, sc)),
                    })
                    .collect();
                Expr { span: sp, ty: Type::String, kind: ExprKind::InterpString(ir_parts) }
            }
            ast::Expr::List { elements, .. } => {
                let elems: Vec<Expr> = elements.iter().map(|e| self.check_expr(e, sc)).collect();
                let elem_ty = elems.first().map(|e| e.ty.clone()).unwrap_or(Type::Any);
                Expr { span: sp, ty: Type::List(Box::new(elem_ty)), kind: ExprKind::List(elems) }
            }
            ast::Expr::Map { entries, .. } => {
                let pairs: Vec<(Expr, Expr)> = entries
                    .iter()
                    .map(|(k, v)| (self.check_expr(k, sc), self.check_expr(v, sc)))
                    .collect();
                let (kt, vt) = pairs
                    .first()
                    .map(|(k, v)| (k.ty.clone(), v.ty.clone()))
                    .unwrap_or((Type::Any, Type::Any));
                Expr { span: sp, ty: Type::Map(Box::new(kt), Box::new(vt)), kind: ExprKind::Map(pairs) }
            }
            ast::Expr::Tuple { elements, .. } => {
                let elems: Vec<Expr> = elements.iter().map(|e| self.check_expr(e, sc)).collect();
                let ts = elems.iter().map(|e| e.ty.clone()).collect();
                Expr { span: sp, ty: Type::Tuple(ts), kind: ExprKind::Tuple(elems) }
            }
            ast::Expr::Unary { op, expr, .. } => {
                let e = self.check_expr(expr, sc);
                let ty = if *op == TokenKind::Bang { Type::Bool } else { e.ty.clone() };
                Expr { span: sp, ty, kind: ExprKind::Unary { op: *op, expr: Box::new(e) } }
            }
            ast::Expr::IncDec { op, target, prefix, .. } => {
                let t = self.check_expr(target, sc);
                Expr {
                    span: sp,
                    ty: t.ty.clone(),
                    kind: ExprKind::IncDec { op: *op, target: Box::new(t), prefix: *prefix },
                }
            }
            ast::Expr::Binary { left, op, right, .. } => {
                let l = self.check_expr(left, sc);
                let r = self.check_expr(right, sc);
                let ty = match op {
                    TokenKind::Eq
                    | TokenKind::Neq
                    | TokenKind::Lt
                    | TokenKind::Lte
                    | TokenKind::Gt
                    | TokenKind::Gte
                    | TokenKind::And
                    | TokenKind::OrOp => Type::Bool,
                    TokenKind::Coalesce => r.ty.clone(),
                    _ => l.ty.clone(),
                };
                Expr { span: sp, ty, kind: ExprKind::Binary { left: Box::new(l), op: *op, right: Box::new(r) } }
            }
            ast::Expr::Ternary { cond, then_expr, else_expr, .. } => {
                let c = self.check_expr(cond, sc);
                let t = self.check_expr(then_expr, sc);
                let e = self.check_expr(else_expr, sc);
                Expr {
                    span: sp,
                    ty: t.ty.clone(),
                    kind: ExprKind::Ternary { cond: Box::new(c), then_expr: Box::new(t), else_expr: Box::new(e) },
                }
            }
            ast::Expr::Member { object, name, safe, .. } => {
                if let ast::Expr::Ident { name: obj_name, .. } = object.as_ref() {
                    if sc.lookup(obj_name).is_none() {
                        if let Some(en) = self.prog.enums.get(obj_name) {
                            if let Some(&ord) = en.variants.get(name) {
                                let ty = if en.is_error {
                                    Type::ErrorEnum(en.name.clone())
                                } else {
                                    Type::Enum(en.name.clone())
                                };
                                return Expr {
                                    span: sp,
                                    ty,
                                    kind: ExprKind::EnumVariant {
                                        enum_name: en.name.clone(),
                                        variant: name.clone(),
                                        ordinal: ord,
                                    },
                                };
                            }
                        }
                        if let Some(f) = self.lookup_field(obj_name, name) {
                            if f.is_static {
                                return Expr {
                                    span: sp,
                                    ty: f.ty,
                                    kind: ExprKind::StaticFieldRef { owner: f.owner, name: f.name },
                                };
                            }
                        }
                    }
                }
                let obj = self.check_expr(object, sc);
                let obj_ty = match &obj.ty {
                    Type::Nullable(inner) if *safe => (**inner).clone(),
                    other => other.clone(),
                };
                let ty = match obj_ty {
                    Type::Class(ref cn) => self
                        .lookup_field(cn, name)
                        .map(|f| f.ty)
                        .unwrap_or(Type::Invalid),
                    Type::Tuple(ref ts) if name.starts_with("Item") => {
                        let idx = name[4..].parse::<usize>().unwrap_or(0);
                        ts.get(idx.saturating_sub(1)).cloned().unwrap_or(Type::Invalid)
                    }
                    _ => Type::Any,
                };
                let final_ty = if *safe { Type::Nullable(Box::new(ty)) } else { ty };
                Expr {
                    span: sp,
                    ty: final_ty,
                    kind: ExprKind::FieldRef {
                        object: Some(Box::new(obj)),
                        owner: String::new(),
                        name: name.clone(),
                        safe: *safe,
                    },
                }
            }
            ast::Expr::Index { object, index, .. } => {
                let obj = self.check_expr(object, sc);
                let idx = self.check_expr(index, sc);
                let ty = match &obj.ty {
                    Type::List(e) => (**e).clone(),
                    Type::Map(_, v) => (**v).clone(),
                    Type::String => Type::Char,
                    _ => Type::Any,
                };
                Expr {
                    span: sp,
                    ty,
                    kind: ExprKind::Index {
                        object: Box::new(obj),
                        index: Box::new(idx),
                    },
                }
            }
            ast::Expr::Slice { object, start, end, .. } => {
                let obj = self.check_expr(object, sc);
                let s = start.as_ref().map(|e| Box::new(self.check_expr(e, sc)));
                let e = end.as_ref().map(|e| Box::new(self.check_expr(e, sc)));
                let ty = obj.ty.clone();
                Expr {
                    span: sp,
                    ty,
                    kind: ExprKind::Slice {
                        object: Box::new(obj),
                        start: s,
                        end: e,
                    },
                }
            }
            ast::Expr::IsCheck { expr, ty, bind, .. } => {
                let inner = self.check_expr(expr, sc);
                let target_ty = self.resolve_type(ty);
                if let Some(b) = bind {
                    sc.define(b.clone(), target_ty);
                }
                Expr {
                    span: sp,
                    ty: Type::Bool,
                    kind: ExprKind::IsCheck {
                        expr: Box::new(inner),
                        type_name: ty.name.clone(),
                        bind: bind.clone(),
                    },
                }
            }
            ast::Expr::New { ty, args, .. } => {
                let resolved = self.resolve_type(ty);
                let checked_args: Vec<Expr> = args.iter().map(|a| self.check_expr(&a.value, sc)).collect();
                Expr {
                    span: sp,
                    ty: resolved,
                    kind: ExprKind::New { class_name: ty.name.clone(), args: checked_args },
                }
            }
            ast::Expr::Call { callee, type_args, args, .. } => self.check_call(sp, callee, type_args, args, sc),
            ast::Expr::Propagate { expr, .. } => {
                let inner = self.check_expr(expr, sc);
                let val_ty = match &inner.ty {
                    Type::ErrorUnion { value, .. } => (**value).clone(),
                    _ => {
                        self.add_error(&sp, format!("operator '?' requires an error union T!E, got '{}'", inner.ty));
                        Type::Invalid
                    }
                };
                Expr { span: sp, ty: val_ty, kind: ExprKind::Propagate(Box::new(inner)) }
            }
            ast::Expr::Or { expr, fallback, err_name, handler, .. } => {
                let inner = self.check_expr(expr, sc);
                let (val_ty, err_ty) = match &inner.ty {
                    Type::ErrorUnion { value, err } => ((**value).clone(), (**err).clone()),
                    _ => (inner.ty.clone(), Type::Any),
                };
                let fb_ir = fallback.as_ref().map(|f| Box::new(self.check_expr(f, sc)));
                let handler_ir = handler.as_ref().map(|h| {
                    let mut hsc = Scope::child(std::mem::replace(sc, Scope::new()));
                    if let Some(en) = err_name {
                        hsc.define(en.clone(), err_ty.clone());
                    }
                    let blk = self.check_block(h, &mut hsc);
                    *sc = hsc.into_parent();
                    blk
                });
                Expr {
                    span: sp,
                    ty: val_ty,
                    kind: ExprKind::Or {
                        expr: Box::new(inner),
                        fallback: fb_ir,
                        err_name: err_name.clone(),
                        handler: handler_ir,
                    },
                }
            }
            ast::Expr::Match { subject, arms, .. } => {
                let subj = self.check_expr(subject, sc);
                let mut ir_arms = Vec::new();
                let mut res_ty = Type::Void;
                for arm in arms {
                    let pats: Vec<Expr> = arm.patterns.iter().map(|p| self.check_expr(p, sc)).collect();
                    let guard = arm.guard.as_ref().map(|g| self.check_expr(g, sc));
                    let expr = arm.expr.as_ref().map(|e| self.check_expr(e, sc));
                    if let Some(ref e) = expr {
                        if matches!(res_ty, Type::Void) {
                            res_ty = e.ty.clone();
                        }
                    }
                    let block = arm.block.as_ref().map(|b| self.check_block(b, sc));
                    ir_arms.push(MatchArm {
                        is_wildcard: arm.is_wildcard,
                        patterns: pats,
                        guard,
                        expr,
                        block,
                    });
                }
                self.check_match_exhaustiveness(&sp, &subj.ty, &ir_arms);
                Expr {
                    span: sp,
                    ty: res_ty,
                    kind: ExprKind::Match {
                        subject: Box::new(subj),
                        arms: ir_arms,
                    },
                }
            }
            ast::Expr::Lambda { params, expr, body, .. } => {
                let mut lsc = Scope::child(std::mem::replace(sc, Scope::new()));
                let mut ir_params = Vec::new();
                for p in params {
                    let ty = if p.ty.name.is_empty() && p.ty.tuple_args.is_empty() {
                        Type::Any
                    } else {
                        self.resolve_type(&p.ty)
                    };
                    lsc.define(p.name.clone(), ty.clone());
                    ir_params.push(Param { name: p.name.clone(), ty, is_this: false });
                }
                let (ir_expr, ir_body, ret_ty) = if let Some(ref e) = expr {
                    let checked = self.check_expr(e, &mut lsc);
                    let rt = checked.ty.clone();
                    (Some(Box::new(checked)), None, rt)
                } else if let Some(ref b) = body {
                    let saved_ret = std::mem::replace(&mut self.cur_ret_type, Type::Any);
                    let checked = self.check_block(b, &mut lsc);
                    self.cur_ret_type = saved_ret;
                    (None, Some(checked), Type::Any)
                } else {
                    (None, None, Type::Void)
                };
                *sc = lsc.into_parent();
                let fn_ty = Type::Func {
                    params: ir_params.iter().map(|p| p.ty.clone()).collect(),
                    ret: Box::new(ret_ty),
                };
                Expr {
                    span: sp,
                    ty: fn_ty,
                    kind: ExprKind::Lambda {
                        params: ir_params,
                        captures: Vec::new(),
                        expr: ir_expr,
                        body: ir_body,
                    },
                }
            }
            ast::Expr::Spawn { expr, body, .. } => {
                let (ir_expr, ir_body, elem_ty) = if let Some(ref e) = expr {
                    let checked = self.check_expr(e, sc);
                    let et = checked.ty.clone();
                    (Some(Box::new(checked)), None, et)
                } else if let Some(ref b) = body {
                    let checked = self.check_block(b, sc);
                    (None, Some(checked), Type::Void)
                } else {
                    (None, None, Type::Void)
                };
                Expr {
                    span: sp,
                    ty: Type::Task(Box::new(elem_ty)),
                    kind: ExprKind::Spawn {
                        captures: Vec::new(),
                        expr: ir_expr,
                        body: ir_body,
                    },
                }
            }
            _ => Expr { span: sp, ty: Type::Any, kind: ExprKind::Null },
        }
    }

    fn check_match_exhaustiveness(&mut self, sp: &Span, subj_ty: &Type, arms: &[MatchArm]) {
        let has_unguarded_wildcard = arms.iter().any(|a| a.is_wildcard && a.guard.is_none());
        if has_unguarded_wildcard {
            return;
        }
        match subj_ty {
            Type::Enum(enum_name) => {
                if let Some(edef) = self.prog.enums.get(enum_name) {
                    let mut covered = std::collections::HashSet::new();
                    for arm in arms {
                        if arm.guard.is_some() {
                            continue;
                        }
                        for p in &arm.patterns {
                            if let ExprKind::EnumVariant { enum_name: en, variant, .. } = &p.kind {
                                if en == enum_name {
                                    covered.insert(variant.clone());
                                }
                            }
                        }
                    }
                    let mut missing_pairs: Vec<(&String, &usize)> = edef
                        .variants
                        .iter()
                        .filter(|(v, _)| !covered.contains(*v))
                        .collect();
                    missing_pairs.sort_by_key(|(_, ord)| **ord);
                    let missing: Vec<&str> = missing_pairs.into_iter().map(|(v, _)| v.as_str()).collect();
                    if !missing.is_empty() {
                        self.add_error(
                            sp,
                            format!(
                                "non-exhaustive match on enum '{}': missing {}",
                                enum_name,
                                missing.join(", ")
                            ),
                        );
                    }
                }
            }
            Type::Bool => {
                let mut has_true = false;
                let mut has_false = false;
                for arm in arms {
                    if arm.guard.is_some() {
                        continue;
                    }
                    for p in &arm.patterns {
                        match p.kind {
                            ExprKind::Bool(true) => has_true = true,
                            ExprKind::Bool(false) => has_false = true,
                            _ => {}
                        }
                    }
                }
                let mut missing = Vec::new();
                if !has_true {
                    missing.push("true");
                }
                if !has_false {
                    missing.push("false");
                }
                if !missing.is_empty() {
                    self.add_error(
                        sp,
                        format!("non-exhaustive match on bool: missing {}", missing.join(", ")),
                    );
                }
            }
            _ => {
                self.add_error(sp, "non-exhaustive match: add a wildcard '_' arm");
            }
        }
    }

    fn infer_type_args(
        &mut self,
        type_params: &[String],
        params: &[ast::Param],
        args: &[ast::CallArg],
        sc: &mut Scope,
    ) -> Vec<Type> {
        let mut inferred = HashMap::new();
        for (i, a) in args.iter().enumerate() {
            if i >= params.len() {
                break;
            }
            if matches!(a.value, ast::Expr::Lambda { .. }) {
                continue;
            }
            let e = self.check_expr(&a.value, sc);
            unify_type_ref(&params[i].ty, &e.ty, type_params, &mut inferred);
        }
        for (i, a) in args.iter().enumerate() {
            if i >= params.len() {
                break;
            }
            if let ast::Expr::Lambda { .. } = a.value {
                let pat = &params[i].ty;
                if pat.name == "Func" && !pat.type_args.is_empty() {
                    let e = self.check_expr(&a.value, sc);
                    if let Type::Func { ret, .. } = e.ty {
                        if let Some(ret_pat) = pat.type_args.last() {
                            unify_type_ref(ret_pat, &ret, type_params, &mut inferred);
                        }
                    }
                }
            }
        }
        type_params
            .iter()
            .map(|tp| inferred.get(tp).cloned().unwrap_or(Type::Any))
            .collect()
    }

    fn instantiate_func(&mut self, d: &ast::FuncDecl, type_args: &[Type]) -> (String, Type) {
        let name = mangle_name(&d.name, type_args);
        if let Some(existing) = self.prog.functions.get(&name) {
            return (name, existing.return_type.clone());
        }
        let saved_env = std::mem::replace(&mut self.type_param_env, make_type_env(&d.type_params, type_args));
        let saved_class = self.cur_class.take();
        let saved_ret = self.cur_ret_type.clone();

        let params = self.resolve_params(&d.params);
        let ret = self.resolve_type(&d.return_type);
        self.cur_ret_type = ret.clone();

        self.prog.functions.insert(
            name.clone(),
            FuncDef {
                name: name.clone(),
                module: d.span.file.clone(),
                visibility: d.visibility,
                is_test: false,
                test_name: None,
                is_skip: false,
                skip_reason: None,
                params: params.clone(),
                return_type: ret.clone(),
                body: Block { stmts: Vec::new() },
            },
        );
        self.prog.func_order.push(name.clone());

        let mut sc = Scope::new();
        for p in &params {
            sc.define(p.name.clone(), p.ty.clone());
        }
        let body = self.check_block(&d.body, &mut sc);
        if let Some(f) = self.prog.functions.get_mut(&name) {
            f.body = body;
        }

        self.type_param_env = saved_env;
        self.cur_class = saved_class;
        self.cur_ret_type = saved_ret;
        (name, ret)
    }

    fn instantiate_method(&mut self, owner: &str, md: &ast::MethodDecl, type_args: &[Type]) -> MethodDef {
        let name = mangle_name(&md.name, type_args);
        if let Some(cls) = self.prog.classes.get(owner) {
            if let Some(existing) = cls.methods.iter().find(|m| m.name == name) {
                return existing.clone();
            }
        }
        let saved_env = std::mem::replace(&mut self.type_param_env, make_type_env(&md.type_params, type_args));
        let saved_class = self.cur_class.replace(owner.to_string());
        let saved_ret = self.cur_ret_type.clone();

        let params = self.resolve_params(&md.params);
        let ret = self.resolve_type(&md.return_type);
        self.cur_ret_type = ret.clone();

        let mdef = MethodDef {
            name: name.clone(),
            owner: owner.to_string(),
            visibility: md.visibility,
            is_static: md.is_static,
            is_abstract: md.is_abstract,
            is_virtual: md.is_virtual,
            is_override: md.is_override,
            is_extern: md.is_extern,
            native_name: md.native_name.clone(),
            params: params.clone(),
            return_type: ret.clone(),
            body: None,
        };
        if let Some(cls) = self.prog.classes.get_mut(owner) {
            cls.methods.push(mdef.clone());
        }

        let body = md.body.as_ref().map(|b| {
            let mut sc = Scope::new();
            for p in &params {
                sc.define(p.name.clone(), p.ty.clone());
            }
            self.check_block(b, &mut sc)
        });
        if let Some(cls) = self.prog.classes.get_mut(owner) {
            if let Some(m) = cls.methods.iter_mut().find(|m| m.name == name) {
                m.body = body.clone();
            }
        }

        self.type_param_env = saved_env;
        self.cur_class = saved_class;
        self.cur_ret_type = saved_ret;
        MethodDef { body, ..mdef }
    }

    fn check_args_with_defaults(
        &mut self,
        args: &[ast::CallArg],
        ast_params: &[ast::Param],
        sc: &mut Scope,
    ) -> Vec<Expr> {
        let has_named = args.iter().any(|a| a.name.is_some());
        if !has_named {
            let mut out: Vec<Expr> = args.iter().map(|a| self.check_expr(&a.value, sc)).collect();
            while out.len() < ast_params.len() {
                if let Some(ref def_expr) = ast_params[out.len()].default {
                    out.push(self.check_expr(def_expr, sc));
                } else {
                    break;
                }
            }
            return out;
        }

        let mut slots: Vec<Option<Expr>> = vec![None; ast_params.len()];
        let mut seen_named = false;
        let mut pos_idx = 0usize;
        for a in args {
            let val = self.check_expr(&a.value, sc);
            if let Some(ref name) = a.name {
                seen_named = true;
                if let Some(pidx) = ast_params.iter().position(|p| &p.name == name) {
                    if slots[pidx].is_some() {
                        self.add_error(&val.span, format!("duplicate argument for parameter '{}'", name));
                    } else {
                        slots[pidx] = Some(val);
                    }
                } else {
                    self.add_error(&val.span, format!("unknown named argument '{}'", name));
                }
            } else if seen_named {
                self.add_error(&val.span, "positional argument cannot follow named argument");
            } else if pos_idx < slots.len() {
                slots[pos_idx] = Some(val);
                pos_idx += 1;
            }
        }
        let mut out = Vec::with_capacity(ast_params.len());
        for (i, slot) in slots.into_iter().enumerate() {
            if let Some(expr) = slot {
                out.push(expr);
            } else if let Some(ref def_expr) = ast_params[i].default {
                out.push(self.check_expr(def_expr, sc));
            } else {
                out.push(Expr {
                    span: ast_params[i].span.clone(),
                    ty: Type::Any,
                    kind: ExprKind::Null,
                });
            }
        }
        out
    }

    fn check_call(
        &mut self,
        sp: Span,
        callee: &ast::Expr,
        call_type_args: &[ast::TypeRef],
        args: &[ast::CallArg],
        sc: &mut Scope,
    ) -> Expr {
        let checked_args: Vec<Expr> = args.iter().map(|a| self.check_expr(&a.value, sc)).collect();

        // Top-level function call or local Func<...> variable call.
        if let ast::Expr::Ident { name, .. } = callee {
            if let Some(var_ty) = sc.lookup(name).cloned() {
                let ret_ty = match var_ty {
                    Type::Func { ret, .. } => (*ret).clone(),
                    _ => Type::Any,
                };
                return Expr {
                    span: sp.clone(),
                    ty: ret_ty,
                    kind: ExprKind::Call {
                        func_name: None,
                        is_native: false,
                        indirect: true,
                        callee: Some(Box::new(Expr {
                            span: sp,
                            ty: sc.lookup(name).cloned().unwrap_or(Type::Any),
                            kind: ExprKind::VarRef(name.clone()),
                        })),
                        receiver: None,
                        method: None,
                        safe: false,
                        args: checked_args,
                    },
                };
            }
            if let Some(tmpl) = self.generic_funcs.get(name).cloned() {
                let t_args = if !call_type_args.is_empty() {
                    call_type_args.iter().map(|t| self.resolve_type(t)).collect()
                } else {
                    self.infer_type_args(&tmpl.type_params, &tmpl.params, args, sc)
                };
                let (mangled, ret_ty) = self.instantiate_func(&tmpl, &t_args);
                let final_args = self.check_args_with_defaults(args, &tmpl.params, sc);
                return Expr {
                    span: sp,
                    ty: ret_ty,
                    kind: ExprKind::Call {
                        func_name: Some(mangled),
                        is_native: false,
                        indirect: false,
                        callee: None,
                        receiver: None,
                        method: None,
                        safe: false,
                        args: final_args,
                    },
                };
            }
            if let Some(fn_def) = self.prog.functions.get(name).cloned() {
                let final_args = if let Some(fd_ast) = self.func_asts.iter().find(|f| &f.name == name).cloned() {
                    self.check_args_with_defaults(args, &fd_ast.params, sc)
                } else {
                    checked_args
                };
                return Expr {
                    span: sp,
                    ty: fn_def.return_type,
                    kind: ExprKind::Call {
                        func_name: Some(name.clone()),
                        is_native: false,
                        indirect: false,
                        callee: None,
                        receiver: None,
                        method: None,
                        safe: false,
                        args: final_args,
                    },
                };
            }
            if let Some(ref cn) = self.cur_class.clone() {
                if let Some(m) = self.lookup_method(cn, name) {
                    let receiver = if !m.is_static && !m.is_extern {
                        Some(Box::new(Expr {
                            span: sp.clone(),
                            ty: Type::Class(cn.clone()),
                            kind: ExprKind::This,
                        }))
                    } else {
                        None
                    };
                    return Expr {
                        span: sp,
                        ty: m.return_type,
                        kind: ExprKind::Call {
                            func_name: if m.is_extern { m.native_name } else { Some(format!("{}.{}", m.owner, m.name)) },
                            is_native: m.is_extern,
                            indirect: false,
                            callee: None,
                            receiver,
                            method: Some(m.name),
                            safe: false,
                            args: checked_args,
                        },
                    };
                }
            }
            self.add_error(&sp, format!("undefined function '{}'", name));
            return Expr {
                span: sp,
                ty: Type::Invalid,
                kind: ExprKind::Call {
                    func_name: Some(name.clone()),
                    is_native: false,
                    indirect: false,
                    callee: None,
                    receiver: None,
                    method: None,
                    safe: false,
                    args: checked_args,
                },
            };
        }

        // Static or instance method call.
        if let ast::Expr::Member { object, name, safe, .. } = callee {
            if let ast::Expr::Ident { name: obj_name, .. } = object.as_ref() {
                if sc.lookup(obj_name).is_none() {
                    if let Some(md) = self
                        .generic_methods
                        .get(obj_name)
                        .and_then(|ms| ms.get(name))
                        .cloned()
                    {
                        if md.is_static {
                            let t_args = if !call_type_args.is_empty() {
                                call_type_args.iter().map(|t| self.resolve_type(t)).collect()
                            } else {
                                self.infer_type_args(&md.type_params, &md.params, args, sc)
                            };
                            let m = self.instantiate_method(obj_name, &md, &t_args);
                            let final_args = self.check_args_with_defaults(args, &md.params, sc);
                            return Expr {
                                span: sp,
                                ty: m.return_type,
                                kind: ExprKind::Call {
                                    func_name: if m.is_extern {
                                        m.native_name
                                    } else {
                                        Some(format!("{}.{}", m.owner, m.name))
                                    },
                                    is_native: m.is_extern,
                                    indirect: false,
                                    callee: None,
                                    receiver: None,
                                    method: Some(m.name),
                                    safe: false,
                                    args: final_args,
                                },
                            };
                        }
                    }
                    if let Some(m) = self.lookup_method(obj_name, name) {
                        if m.is_static {
                            let final_args = if let Some(m_ast) = self
                                .class_asts
                                .iter()
                                .find(|c| c.name == *obj_name)
                                .and_then(|c| c.methods.iter().find(|mm| mm.name == *name))
                                .cloned()
                            {
                                self.check_args_with_defaults(args, &m_ast.params, sc)
                            } else {
                                checked_args
                            };
                            return Expr {
                                span: sp,
                                ty: m.return_type,
                                kind: ExprKind::Call {
                                    func_name: if m.is_extern {
                                        m.native_name
                                    } else {
                                        Some(format!("{}.{}", m.owner, m.name))
                                    },
                                    is_native: m.is_extern,
                                    indirect: false,
                                    callee: None,
                                    receiver: None,
                                    method: Some(m.name),
                                    safe: false,
                                    args: final_args,
                                },
                            };
                        }
                    }
                }
            }
            let obj = self.check_expr(object, sc);
            let obj_ty = match &obj.ty {
                Type::Nullable(inner) if *safe => (**inner).clone(),
                other => other.clone(),
            };
            // Try extension method only when the receiver is NOT a class/interface defining that method.
            let has_own_method = match &obj_ty {
                Type::Class(cn) => self.lookup_method(cn, name).is_some(),
                Type::Interface(iname) => self
                    .prog
                    .interfaces
                    .get(iname)
                    .map(|i| i.methods.contains_key(name))
                    .unwrap_or(false),
                _ => false,
            };
            let ext_opt = if has_own_method {
                None
            } else {
                crate::generics::find_extension_func(&self.func_asts, name)
                    .cloned()
                    .or_else(|| {
                        self.generic_funcs.get(name).and_then(|f| {
                            if f.params.first().map(|p| p.is_this).unwrap_or(false) {
                                Some(f.clone())
                            } else {
                                None
                            }
                        })
                    })
            };
            if let Some(ext) = ext_opt {
                let mut ext_args = Vec::with_capacity(args.len() + 1);
                ext_args.push(ast::CallArg {
                    name: None,
                    value: (**object).clone(),
                });
                ext_args.extend(args.iter().cloned());
                let (mangled, ret_ty) = if !ext.type_params.is_empty() {
                    let t_args = if !call_type_args.is_empty() {
                        call_type_args.iter().map(|t| self.resolve_type(t)).collect()
                    } else {
                        self.infer_type_args(&ext.type_params, &ext.params, &ext_args, sc)
                    };
                    self.instantiate_func(&ext, &t_args)
                } else {
                    let rt = self.resolve_type(&ext.return_type);
                    (ext.name.clone(), rt)
                };
                let mut final_args = vec![obj];
                let saved_env = if !ext.type_params.is_empty() {
                    let t_args = if !call_type_args.is_empty() {
                        call_type_args.iter().map(|t| self.resolve_type(t)).collect()
                    } else {
                        self.infer_type_args(&ext.type_params, &ext.params, &ext_args, sc)
                    };
                    Some(std::mem::replace(&mut self.type_param_env, make_type_env(&ext.type_params, &t_args)))
                } else {
                    None
                };
                for (i, a) in args.iter().enumerate() {
                    if let ast::Expr::Lambda { params: lps, expr: lex, body: lb, span: lsp } = &a.value {
                        let expected_fn = ext.params.get(i + 1).map(|p| self.resolve_type(&p.ty));
                        let mut lsc = Scope::child(std::mem::replace(sc, Scope::new()));
                        let mut ir_params = Vec::new();
                        for (pi, p) in lps.iter().enumerate() {
                            let pty = if p.ty.name.is_empty() {
                                if let Some(Type::Func { params: fps, .. }) = &expected_fn {
                                    fps.get(pi).cloned().unwrap_or(Type::Any)
                                } else {
                                    Type::Any
                                }
                            } else {
                                self.resolve_type(&p.ty)
                            };
                            lsc.define(p.name.clone(), pty.clone());
                            ir_params.push(Param { name: p.name.clone(), ty: pty, is_this: false });
                        }
                        let (ir_ex, ir_b, rty) = if let Some(ref e) = lex {
                            let c = self.check_expr(e, &mut lsc);
                            let rt = c.ty.clone();
                            (Some(Box::new(c)), None, rt)
                        } else if let Some(ref b) = lb {
                            let saved_ret = std::mem::replace(&mut self.cur_ret_type, Type::Any);
                            let c = self.check_block(b, &mut lsc);
                            self.cur_ret_type = saved_ret;
                            (None, Some(c), Type::Any)
                        } else {
                            (None, None, Type::Void)
                        };
                        *sc = lsc.into_parent();
                        final_args.push(Expr {
                            span: lsp.clone(),
                            ty: Type::Func {
                                params: ir_params.iter().map(|p| p.ty.clone()).collect(),
                                ret: Box::new(rty),
                            },
                            kind: ExprKind::Lambda {
                                params: ir_params,
                                captures: Vec::new(),
                                expr: ir_ex,
                                body: ir_b,
                            },
                        });
                    } else {
                        final_args.push(self.check_expr(&a.value, sc));
                    }
                }
                if let Some(se) = saved_env {
                    self.type_param_env = se;
                }
                let final_ty = if *safe { Type::Nullable(Box::new(ret_ty)) } else { ret_ty };
                return Expr {
                    span: sp,
                    ty: final_ty,
                    kind: ExprKind::Call {
                        func_name: Some(mangled),
                        is_native: false,
                        indirect: false,
                        callee: None,
                        receiver: None,
                        method: None,
                        safe: *safe,
                        args: final_args,
                    },
                };
            }
            let (ty, is_native, fn_name) = match obj_ty {
                Type::Class(ref cn) => match self.lookup_method(cn, name) {
                    Some(m) => (m.return_type, m.is_extern, m.native_name),
                    None => {
                        self.add_error(&sp, format!("class '{}' has no method '{}'", cn, name));
                        (Type::Invalid, false, None)
                    }
                },
                Type::Interface(ref iname) => match self.prog.interfaces.get(iname).and_then(|i| i.methods.get(name)) {
                    Some(m) => (m.return_type.clone(), false, None),
                    None => {
                        self.add_error(&sp, format!("interface '{}' has no method '{}'", iname, name));
                        (Type::Invalid, false, None)
                    }
                },
                Type::List(ref elem) => match name.as_str() {
                    "Add" | "Clear" => (Type::Void, true, Some(format!("__list_{}", name))),
                    "Pop" => ((**elem).clone(), true, Some("__list_Pop".to_string())),
                    "Len" => (Type::Int, true, Some("__list_Len".to_string())),
                    "Contains" => (Type::Bool, true, Some("__list_Contains".to_string())),
                    _ => (Type::Invalid, false, None),
                },
                Type::Map(ref k, ref v) => match name.as_str() {
                    "Set" => (Type::Void, true, Some("__map_Set".to_string())),
                    "Get" => (Type::Nullable(v.clone()), true, Some("__map_Get".to_string())),
                    "ContainsKey" | "Remove" => (Type::Bool, true, Some(format!("__map_{}", name))),
                    "Len" => (Type::Int, true, Some("__map_Len".to_string())),
                    "Keys" => (Type::List(k.clone()), true, Some("__map_Keys".to_string())),
                    _ => (Type::Invalid, false, None),
                },
                Type::String => match name.as_str() {
                    "Len" => (Type::Int, true, Some("__str_Len".to_string())),
                    "Contains" | "StartsWith" | "EndsWith" => (Type::Bool, true, Some(format!("__str_{}", name))),
                    "Trim" | "ToUpper" | "ToLower" => (Type::String, true, Some(format!("__str_{}", name))),
                    "Split" => (Type::List(Box::new(Type::String)), true, Some("__str_Split".to_string())),
                    _ => (Type::Invalid, false, None),
                },
                Type::Task(ref elem) => match name.as_str() {
                    "Await" => ((**elem).clone(), true, Some("__task_Await".to_string())),
                    _ => (Type::Invalid, false, None),
                },
                Type::Chan(ref elem) => match name.as_str() {
                    "Send" | "Close" => (Type::Void, true, Some(format!("__chan_{}", name))),
                    "Recv" => (Type::Nullable(elem.clone()), true, Some("__chan_Recv".to_string())),
                    _ => (Type::Invalid, false, None),
                },
                _ => (Type::Any, false, None),
            };
            let final_ty = if *safe { Type::Nullable(Box::new(ty)) } else { ty };
            return Expr {
                span: sp,
                ty: final_ty,
                kind: ExprKind::Call {
                    func_name: fn_name,
                    is_native,
                    indirect: false,
                    callee: None,
                    receiver: Some(Box::new(obj)),
                    method: Some(name.clone()),
                    safe: *safe,
                    args: checked_args,
                },
            };
        }

        Expr {
            span: sp,
            ty: Type::Any,
            kind: ExprKind::Call {
                func_name: None,
                is_native: false,
                indirect: false,
                callee: None,
                receiver: None,
                method: None,
                safe: false,
                args: checked_args,
            },
        }
    }
}
