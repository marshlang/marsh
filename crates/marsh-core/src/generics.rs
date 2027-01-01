use std::collections::HashMap;

use marsh_frontend::ast::{self, TypeRef};

use crate::ir::Type;

pub fn mangle_name(base: &str, type_args: &[Type]) -> String {
    let parts: Vec<String> = type_args.iter().map(type_key).collect();
    format!("{}${}", base, parts.join("_"))
}

pub fn type_key(t: &Type) -> String {
    match t {
        Type::Int => "int".to_string(),
        Type::Float => "float".to_string(),
        Type::Bool => "bool".to_string(),
        Type::Char => "char".to_string(),
        Type::String => "string".to_string(),
        Type::Void => "void".to_string(),
        Type::Any => "any".to_string(),
        Type::Null => "null".to_string(),
        Type::Enum(n) | Type::ErrorEnum(n) | Type::Interface(n) | Type::Class(n) => n.clone(),
        Type::List(e) => format!("List_{}", type_key(e)),
        Type::Map(k, v) => format!("Map_{}_{}", type_key(k), type_key(v)),
        Type::Nullable(e) => format!("Opt_{}", type_key(e)),
        Type::Task(e) => format!("Task_{}", type_key(e)),
        Type::Chan(e) => format!("Chan_{}", type_key(e)),
        Type::Tuple(ts) => {
            let ps: Vec<String> = ts.iter().map(type_key).collect();
            format!("Tup_{}", ps.join("_"))
        }
        Type::ErrorUnion { value, err } => format!("Res_{}_{}", type_key(value), type_key(err)),
        Type::Func { params, ret } => {
            let mut ps: Vec<String> = params.iter().map(type_key).collect();
            ps.push(type_key(ret));
            format!("Fn_{}", ps.join("_"))
        }
        Type::Invalid => "invalid".to_string(),
    }
}

pub fn make_type_env(params: &[String], args: &[Type]) -> HashMap<String, Type> {
    let mut env = HashMap::new();
    for (p, a) in params.iter().zip(args.iter()) {
        env.insert(p.clone(), a.clone());
    }
    env
}

pub fn unify_type_ref(
    pat: &TypeRef,
    actual: &Type,
    param_set: &[String],
    inferred: &mut HashMap<String, Type>,
) {
    if pat.name.is_empty() {
        return;
    }
    if param_set.contains(&pat.name) && pat.type_args.is_empty() {
        if !inferred.contains_key(&pat.name) && !matches!(actual, Type::Invalid | Type::Null) {
            inferred.insert(pat.name.clone(), actual.clone());
        }
        return;
    }
    match (pat.name.as_str(), actual) {
        ("List", Type::List(elem)) if pat.type_args.len() == 1 => {
            unify_type_ref(&pat.type_args[0], elem, param_set, inferred);
        }
        ("Map", Type::Map(k, v)) if pat.type_args.len() == 2 => {
            unify_type_ref(&pat.type_args[0], k, param_set, inferred);
            unify_type_ref(&pat.type_args[1], v, param_set, inferred);
        }
        ("Task", Type::Task(e)) | ("Chan", Type::Chan(e)) if pat.type_args.len() == 1 => {
            unify_type_ref(&pat.type_args[0], e, param_set, inferred);
        }
        ("Func", Type::Func { params, ret }) if pat.type_args.len() == params.len() + 1 => {
            for (i, p) in params.iter().enumerate() {
                unify_type_ref(&pat.type_args[i], p, param_set, inferred);
            }
            unify_type_ref(&pat.type_args[params.len()], ret, param_set, inferred);
        }
        _ => {}
    }
}

pub fn find_extension_func<'a>(
    func_asts: &'a [ast::FuncDecl],
    name: &str,
) -> Option<&'a ast::FuncDecl> {
    func_asts
        .iter()
        .find(|f| f.name == name && f.params.first().map(|p| p.is_this).unwrap_or(false))
}
