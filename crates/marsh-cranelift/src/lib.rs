//! Native AOT backend for Marsh using Cranelift (`cranelift-object`).
//!
//! Compiles Marsh Typed IR directly to native machine code and links a
//! standalone executable via the system C compiler (`cc`).
//!
//! Supported features (Phase 2):
//! - Top-level functions, recursion, locals, assignments, `if`/`else`, `while`, `for`
//! - Primitives: `int`, `float`, `bool`, `char`, `string`, `enum` / `@error enum`
//! - Classes, records, fields, `this`, primary constructors, and instance/static methods
//! - Error handling: `T!E`, `fail`, `?`, `or err { ... }`, `or fallback`
//! - Interpolated strings `$"..."` and `Console.Write/WriteLine/Error/ErrorLine`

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
use marsh_core::ir::{Block, Expr, ExprKind, FuncDef, InterpPart, Param, Program, Stmt, Type};
use marsh_frontend::ast::Visibility;
use marsh_frontend::TokenKind;

const RUNTIME_C: &str = r#"
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>

typedef struct MarshGcRuntime MarshGcRuntime;
extern MarshGcRuntime* marsh_gc_new(void);
extern void marsh_gc_free(MarshGcRuntime* rt);
extern uint32_t marsh_gc_register_type(MarshGcRuntime* rt, const uint8_t* name_ptr, size_t name_len, size_t payload_size, uint32_t kind);
extern uint32_t marsh_gc_alloc_obj(MarshGcRuntime* rt, uint32_t type_id, size_t slot_count);
extern void marsh_gc_set_word(MarshGcRuntime* rt, uint32_t obj, size_t slot_idx, int64_t val, uint8_t is_gc_ref);
extern int64_t marsh_gc_get_word(const MarshGcRuntime* rt, uint32_t obj, size_t slot_idx);
extern void marsh_gc_push_root(MarshGcRuntime* rt, uint32_t obj);
extern void marsh_gc_pop_roots(MarshGcRuntime* rt, size_t count);
extern size_t marsh_gc_collect_minor(MarshGcRuntime* rt);
extern size_t marsh_gc_collect_major(MarshGcRuntime* rt);
extern size_t marsh_gc_live_count(const MarshGcRuntime* rt);
extern uint32_t marsh_gc_get_type_id(const MarshGcRuntime* rt, uint32_t obj);

static MarshGcRuntime* g_gc = NULL;
static uint32_t g_registered_types = 0;

__attribute__((constructor))
static void marsh_rt_init(void) {
    g_gc = marsh_gc_new();
    g_registered_types = 0;
}

__attribute__((destructor))
static void marsh_rt_shutdown(void) {
    if (g_gc) {
        marsh_gc_free(g_gc);
        g_gc = NULL;
    }
}

static _Thread_local int64_t marsh_err_flag = 0;
static _Thread_local int64_t marsh_err_val = 0;

void marsh_rt_set_err(int64_t val) {
    marsh_err_flag = 1;
    marsh_err_val = val;
}

int64_t marsh_rt_has_err(void) {
    return marsh_err_flag;
}

int64_t marsh_rt_take_err(void) {
    marsh_err_flag = 0;
    return marsh_err_val;
}

int64_t marsh_rt_alloc_obj(int64_t type_id, int64_t slot_count) {
    if (!g_gc) marsh_rt_init();
    uint32_t tid = (uint32_t)(type_id < 0 ? 0 : type_id);
    while (g_registered_types <= tid) {
        const char* name = "Obj";
        marsh_gc_register_type(g_gc, (const uint8_t*)name, 3, 64, 0);
        g_registered_types++;
    }
    uint32_t r = marsh_gc_alloc_obj(g_gc, tid, (size_t)(slot_count < 0 ? 0 : slot_count));
    return (int64_t)r;
}

int64_t marsh_rt_get_type_id(int64_t obj_ref) {
    if (!g_gc) return -1;
    return (int64_t)marsh_gc_get_type_id(g_gc, (uint32_t)obj_ref);
}

int64_t marsh_rt_get_field(int64_t obj_ref, int64_t idx) {
    if (!g_gc || idx < 0) return 0;
    return marsh_gc_get_word(g_gc, (uint32_t)obj_ref, (size_t)idx);
}

void marsh_rt_set_field(int64_t obj_ref, int64_t idx, int64_t val) {
    if (!g_gc || idx < 0) return;
    marsh_gc_set_word(g_gc, (uint32_t)obj_ref, (size_t)idx, val, 0);
}

void marsh_rt_set_field_ref(int64_t obj_ref, int64_t idx, int64_t child_ref) {
    if (!g_gc || idx < 0) return;
    marsh_gc_set_word(g_gc, (uint32_t)obj_ref, (size_t)idx, child_ref, 1);
}

void marsh_rt_gc_push_root(int64_t obj_ref) {
    if (g_gc) marsh_gc_push_root(g_gc, (uint32_t)obj_ref);
}

void marsh_rt_gc_pop_roots(int64_t count) {
    if (g_gc && count > 0) marsh_gc_pop_roots(g_gc, (size_t)count);
}

int64_t marsh_rt_gc_collect_major(void) {
    if (!g_gc) return 0;
    return (int64_t)marsh_gc_collect_major(g_gc);
}

int64_t marsh_rt_gc_live_count(void) {
    if (!g_gc) return 0;
    return (int64_t)marsh_gc_live_count(g_gc);
}

typedef struct {
    int64_t len;
    int64_t cap;
    int64_t* data;
} MarshList;

int64_t marsh_rt_list_new(int64_t initial_cap) {
    MarshList* l = (MarshList*)malloc(sizeof(MarshList));
    int64_t cap = initial_cap < 4 ? 4 : initial_cap;
    l->len = 0;
    l->cap = cap;
    l->data = (int64_t*)calloc((size_t)cap, sizeof(int64_t));
    return (int64_t)(intptr_t)l;
}

void marsh_rt_list_push(int64_t list_ptr, int64_t val) {
    MarshList* l = (MarshList*)(intptr_t)list_ptr;
    if (!l) return;
    if (l->len >= l->cap) {
        l->cap *= 2;
        l->data = (int64_t*)realloc(l->data, (size_t)l->cap * sizeof(int64_t));
    }
    l->data[l->len++] = val;
}

int64_t marsh_rt_list_get(int64_t list_ptr, int64_t idx) {
    MarshList* l = (MarshList*)(intptr_t)list_ptr;
    if (!l) return 0;
    if (idx < 0) idx += l->len;
    if (idx < 0 || idx >= l->len) return 0;
    return l->data[idx];
}

void marsh_rt_list_set(int64_t list_ptr, int64_t idx, int64_t val) {
    MarshList* l = (MarshList*)(intptr_t)list_ptr;
    if (!l) return;
    if (idx < 0) idx += l->len;
    if (idx < 0 || idx >= l->len) return;
    l->data[idx] = val;
}

int64_t marsh_rt_list_len(int64_t list_ptr) {
    MarshList* l = (MarshList*)(intptr_t)list_ptr;
    return l ? l->len : 0;
}

typedef struct {
    int64_t key;
    int64_t val;
    int used;
} MarshMapEntry;

typedef struct {
    int64_t len;
    int64_t cap;
    MarshMapEntry* entries;
} MarshMap;

int64_t marsh_rt_map_new(void) {
    MarshMap* m = (MarshMap*)malloc(sizeof(MarshMap));
    m->len = 0;
    m->cap = 16;
    m->entries = (MarshMapEntry*)calloc((size_t)m->cap, sizeof(MarshMapEntry));
    return (int64_t)(intptr_t)m;
}

void marsh_rt_map_set(int64_t map_ptr, int64_t key, int64_t val) {
    MarshMap* m = (MarshMap*)(intptr_t)map_ptr;
    if (!m) return;
    for (int64_t i = 0; i < m->len; i++) {
        if (m->entries[i].used && m->entries[i].key == key) {
            m->entries[i].val = val;
            return;
        }
    }
    if (m->len >= m->cap) {
        m->cap *= 2;
        m->entries = (MarshMapEntry*)realloc(m->entries, (size_t)m->cap * sizeof(MarshMapEntry));
    }
    m->entries[m->len].key = key;
    m->entries[m->len].val = val;
    m->entries[m->len].used = 1;
    m->len++;
}

int64_t marsh_rt_map_get(int64_t map_ptr, int64_t key) {
    MarshMap* m = (MarshMap*)(intptr_t)map_ptr;
    if (!m) return 0;
    for (int64_t i = 0; i < m->len; i++) {
        if (m->entries[i].used && m->entries[i].key == key) {
            return m->entries[i].val;
        }
    }
    return 0;
}

int64_t marsh_rt_map_contains(int64_t map_ptr, int64_t key) {
    MarshMap* m = (MarshMap*)(intptr_t)map_ptr;
    if (!m) return 0;
    for (int64_t i = 0; i < m->len; i++) {
        if (m->entries[i].used && m->entries[i].key == key) {
            return 1;
        }
    }
    return 0;
}

int64_t marsh_rt_map_len(int64_t map_ptr) {
    MarshMap* m = (MarshMap*)(intptr_t)map_ptr;
    if (!m) return 0;
    int64_t n = 0;
    for (int64_t i = 0; i < m->len; i++) {
        if (m->entries[i].used) n++;
    }
    return n;
}

int64_t marsh_rt_map_keys(int64_t map_ptr) {
    MarshMap* m = (MarshMap*)(intptr_t)map_ptr;
    int64_t out = marsh_rt_list_new(m ? m->len : 4);
    if (!m) return out;
    for (int64_t i = 0; i < m->len; i++) {
        if (m->entries[i].used) marsh_rt_list_push(out, m->entries[i].key);
    }
    return out;
}

int64_t marsh_rt_str_concat(int64_t a_ptr, int64_t b_ptr) {
    const char* a = a_ptr ? (const char*)(intptr_t)a_ptr : "";
    const char* b = b_ptr ? (const char*)(intptr_t)b_ptr : "";
    size_t la = strlen(a);
    size_t lb = strlen(b);
    char* out = (char*)malloc(la + lb + 1);
    memcpy(out, a, la);
    memcpy(out + la, b, lb);
    out[la + lb] = '\0';
    return (int64_t)(intptr_t)out;
}

int64_t marsh_rt_str_eq(int64_t a_ptr, int64_t b_ptr) {
    const char* a = a_ptr ? (const char*)(intptr_t)a_ptr : "";
    const char* b = b_ptr ? (const char*)(intptr_t)b_ptr : "";
    return strcmp(a, b) == 0 ? 1 : 0;
}

int64_t marsh_rt_str_len(int64_t s_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    return (int64_t)strlen(s);
}

int64_t marsh_rt_str_get(int64_t s_ptr, int64_t idx) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    int64_t len = (int64_t)strlen(s);
    if (idx < 0) idx += len;
    if (idx < 0 || idx >= len) return 0;
    return (int64_t)(unsigned char)s[idx];
}

int64_t marsh_rt_str_slice(int64_t s_ptr, int64_t start, int64_t end) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    int64_t len = (int64_t)strlen(s);
    if (start < 0) start += len;
    if (end < 0) end += len;
    if (start < 0) start = 0;
    if (end > len) end = len;
    if (end < start) end = start;
    int64_t n = end - start;
    char* out = (char*)malloc((size_t)n + 1);
    memcpy(out, s + start, (size_t)n);
    out[n] = '\0';
    return (int64_t)(intptr_t)out;
}

int64_t marsh_rt_str_trim(int64_t s_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    size_t start = 0;
    size_t end = strlen(s);
    while (start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r')) start++;
    while (end > start && (s[end - 1] == ' ' || s[end - 1] == '\t' || s[end - 1] == '\n' || s[end - 1] == '\r')) end--;
    size_t n = end - start;
    char* out = (char*)malloc(n + 1);
    memcpy(out, s + start, n);
    out[n] = '\0';
    return (int64_t)(intptr_t)out;
}

int64_t marsh_rt_str_upper(int64_t s_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    size_t n = strlen(s);
    char* out = (char*)malloc(n + 1);
    for (size_t i = 0; i < n; i++) {
        char c = s[i];
        out[i] = (c >= 'a' && c <= 'z') ? (char)(c - 32) : c;
    }
    out[n] = '\0';
    return (int64_t)(intptr_t)out;
}

int64_t marsh_rt_str_lower(int64_t s_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    size_t n = strlen(s);
    char* out = (char*)malloc(n + 1);
    for (size_t i = 0; i < n; i++) {
        char c = s[i];
        out[i] = (c >= 'A' && c <= 'Z') ? (char)(c + 32) : c;
    }
    out[n] = '\0';
    return (int64_t)(intptr_t)out;
}

int64_t marsh_rt_str_contains(int64_t s_ptr, int64_t sub_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    const char* sub = sub_ptr ? (const char*)(intptr_t)sub_ptr : "";
    return strstr(s, sub) != NULL ? 1 : 0;
}

int64_t marsh_rt_str_starts_with(int64_t s_ptr, int64_t pfx_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    const char* pfx = pfx_ptr ? (const char*)(intptr_t)pfx_ptr : "";
    size_t lp = strlen(pfx);
    return strncmp(s, pfx, lp) == 0 ? 1 : 0;
}

int64_t marsh_rt_str_ends_with(int64_t s_ptr, int64_t sfx_ptr) {
    const char* s = s_ptr ? (const char*)(intptr_t)s_ptr : "";
    const char* sfx = sfx_ptr ? (const char*)(intptr_t)sfx_ptr : "";
    size_t ls = strlen(s);
    size_t lf = strlen(sfx);
    if (lf > ls) return 0;
    return strcmp(s + (ls - lf), sfx) == 0 ? 1 : 0;
}

int64_t marsh_rt_int_to_str(int64_t v) {
    char* buf = (char*)malloc(32);
    snprintf(buf, 32, "%lld", (long long)v);
    return (int64_t)(intptr_t)buf;
}

int64_t marsh_rt_bool_to_str(int64_t v) {
    return (int64_t)(intptr_t)(v ? "true" : "false");
}

int64_t marsh_rt_float_to_str(double v) {
    char* buf = (char*)malloc(64);
    snprintf(buf, 64, "%g", v);
    return (int64_t)(intptr_t)buf;
}

void marsh_rt_println_int(int64_t v) { printf("%lld\n", (long long)v); }
void marsh_rt_println_bool(int64_t v) { puts(v ? "true" : "false"); }
void marsh_rt_println_str(int64_t s) { puts(s ? (const char*)(intptr_t)s : "null"); }
void marsh_rt_println_float(double v) { printf("%g\n", v); }

void marsh_rt_print_int(int64_t v) { printf("%lld", (long long)v); }
void marsh_rt_print_bool(int64_t v) { fputs(v ? "true" : "false", stdout); }
void marsh_rt_print_str(int64_t s) { fputs(s ? (const char*)(intptr_t)s : "null", stdout); }
void marsh_rt_print_float(double v) { printf("%g", v); }

void marsh_rt_eprintln_int(int64_t v) { fprintf(stderr, "%lld\n", (long long)v); }
void marsh_rt_eprintln_bool(int64_t v) { fprintf(stderr, "%s\n", v ? "true" : "false"); }
void marsh_rt_eprintln_str(int64_t s) { fprintf(stderr, "%s\n", s ? (const char*)(intptr_t)s : "null"); }
void marsh_rt_eprintln_float(double v) { fprintf(stderr, "%g\n", v); }
"#;

#[derive(Clone)]
struct RtFuncs {
    set_err: FuncId,
    has_err: FuncId,
    take_err: FuncId,
    alloc_obj: FuncId,
    get_field: FuncId,
    set_field: FuncId,
    get_type_id: FuncId,
    str_concat: FuncId,
    str_eq: FuncId,
    str_len: FuncId,
    str_get: FuncId,
    str_slice: FuncId,
    str_trim: FuncId,
    str_upper: FuncId,
    str_lower: FuncId,
    str_contains: FuncId,
    str_starts_with: FuncId,
    str_ends_with: FuncId,
    int_to_str: FuncId,
    bool_to_str: FuncId,
    float_to_str: FuncId,
    println_int: FuncId,
    println_bool: FuncId,
    println_str: FuncId,
    println_float: FuncId,
    print_int: FuncId,
    print_bool: FuncId,
    print_str: FuncId,
    print_float: FuncId,
    eprintln_int: FuncId,
    eprintln_bool: FuncId,
    eprintln_str: FuncId,
    eprintln_float: FuncId,
    list_new: FuncId,
    list_push: FuncId,
    list_get: FuncId,
    list_set: FuncId,
    list_len: FuncId,
    map_new: FuncId,
    map_set: FuncId,
    map_get: FuncId,
    map_contains: FuncId,
    map_len: FuncId,
    map_keys: FuncId,
}

#[derive(Clone)]
struct ClassLayout {
    type_id: i64,
    field_index: HashMap<String, usize>,
    field_defaults: Vec<(usize, Expr)>,
    field_count: usize,
}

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

    let rt = RtFuncs {
        set_err: declare_rt(&mut module, "marsh_rt_set_err", &[types::I64], None)?,
        has_err: declare_rt(&mut module, "marsh_rt_has_err", &[], Some(types::I64))?,
        take_err: declare_rt(&mut module, "marsh_rt_take_err", &[], Some(types::I64))?,
        alloc_obj: declare_rt(&mut module, "marsh_rt_alloc_obj", &[types::I64, types::I64], Some(types::I64))?,
        get_field: declare_rt(&mut module, "marsh_rt_get_field", &[types::I64, types::I64], Some(types::I64))?,
        set_field: declare_rt(&mut module, "marsh_rt_set_field", &[types::I64, types::I64, types::I64], None)?,
        get_type_id: declare_rt(&mut module, "marsh_rt_get_type_id", &[types::I64], Some(types::I64))?,
        str_concat: declare_rt(&mut module, "marsh_rt_str_concat", &[types::I64, types::I64], Some(types::I64))?,
        str_eq: declare_rt(&mut module, "marsh_rt_str_eq", &[types::I64, types::I64], Some(types::I64))?,
        str_len: declare_rt(&mut module, "marsh_rt_str_len", &[types::I64], Some(types::I64))?,
        str_get: declare_rt(&mut module, "marsh_rt_str_get", &[types::I64, types::I64], Some(types::I64))?,
        str_slice: declare_rt(&mut module, "marsh_rt_str_slice", &[types::I64, types::I64, types::I64], Some(types::I64))?,
        str_trim: declare_rt(&mut module, "marsh_rt_str_trim", &[types::I64], Some(types::I64))?,
        str_upper: declare_rt(&mut module, "marsh_rt_str_upper", &[types::I64], Some(types::I64))?,
        str_lower: declare_rt(&mut module, "marsh_rt_str_lower", &[types::I64], Some(types::I64))?,
        str_contains: declare_rt(&mut module, "marsh_rt_str_contains", &[types::I64, types::I64], Some(types::I64))?,
        str_starts_with: declare_rt(&mut module, "marsh_rt_str_starts_with", &[types::I64, types::I64], Some(types::I64))?,
        str_ends_with: declare_rt(&mut module, "marsh_rt_str_ends_with", &[types::I64, types::I64], Some(types::I64))?,
        int_to_str: declare_rt(&mut module, "marsh_rt_int_to_str", &[types::I64], Some(types::I64))?,
        bool_to_str: declare_rt(&mut module, "marsh_rt_bool_to_str", &[types::I64], Some(types::I64))?,
        float_to_str: declare_rt(&mut module, "marsh_rt_float_to_str", &[types::F64], Some(types::I64))?,
        println_int: declare_rt(&mut module, "marsh_rt_println_int", &[types::I64], None)?,
        println_bool: declare_rt(&mut module, "marsh_rt_println_bool", &[types::I64], None)?,
        println_str: declare_rt(&mut module, "marsh_rt_println_str", &[types::I64], None)?,
        println_float: declare_rt(&mut module, "marsh_rt_println_float", &[types::F64], None)?,
        print_int: declare_rt(&mut module, "marsh_rt_print_int", &[types::I64], None)?,
        print_bool: declare_rt(&mut module, "marsh_rt_print_bool", &[types::I64], None)?,
        print_str: declare_rt(&mut module, "marsh_rt_print_str", &[types::I64], None)?,
        print_float: declare_rt(&mut module, "marsh_rt_print_float", &[types::F64], None)?,
        eprintln_int: declare_rt(&mut module, "marsh_rt_eprintln_int", &[types::I64], None)?,
        eprintln_bool: declare_rt(&mut module, "marsh_rt_eprintln_bool", &[types::I64], None)?,
        eprintln_str: declare_rt(&mut module, "marsh_rt_eprintln_str", &[types::I64], None)?,
        eprintln_float: declare_rt(&mut module, "marsh_rt_eprintln_float", &[types::F64], None)?,
        list_new: declare_rt(&mut module, "marsh_rt_list_new", &[types::I64], Some(types::I64))?,
        list_push: declare_rt(&mut module, "marsh_rt_list_push", &[types::I64, types::I64], None)?,
        list_get: declare_rt(&mut module, "marsh_rt_list_get", &[types::I64, types::I64], Some(types::I64))?,
        list_set: declare_rt(&mut module, "marsh_rt_list_set", &[types::I64, types::I64, types::I64], None)?,
        list_len: declare_rt(&mut module, "marsh_rt_list_len", &[types::I64], Some(types::I64))?,
        map_new: declare_rt(&mut module, "marsh_rt_map_new", &[], Some(types::I64))?,
        map_set: declare_rt(&mut module, "marsh_rt_map_set", &[types::I64, types::I64, types::I64], None)?,
        map_get: declare_rt(&mut module, "marsh_rt_map_get", &[types::I64, types::I64], Some(types::I64))?,
        map_contains: declare_rt(&mut module, "marsh_rt_map_contains", &[types::I64, types::I64], Some(types::I64))?,
        map_len: declare_rt(&mut module, "marsh_rt_map_len", &[types::I64], Some(types::I64))?,
        map_keys: declare_rt(&mut module, "marsh_rt_map_keys", &[types::I64], Some(types::I64))?,
    };

    // Build class layouts (including inherited fields and default initializers).
    let mut layouts = HashMap::new();
    for (tid, cls_name) in prog.class_order.iter().enumerate() {
        let mut field_names = Vec::new();
        let mut raw_defaults: Vec<(String, Expr)> = Vec::new();
        let mut cur = Some(cls_name.as_str());
        while let Some(cn) = cur {
            if let Some(c) = prog.classes.get(cn) {
                for f in &c.fields {
                    if !f.is_static && !field_names.contains(&f.name) {
                        field_names.push(f.name.clone());
                        if let Some(ref init_e) = f.init {
                            raw_defaults.push((f.name.clone(), init_e.clone()));
                        }
                    }
                }
                cur = c.base.as_deref();
            } else {
                break;
            }
        }
        let mut field_index = HashMap::new();
        for (i, fname) in field_names.iter().enumerate() {
            field_index.insert(fname.clone(), i);
        }
        let field_defaults = raw_defaults
            .into_iter()
            .filter_map(|(n, e)| field_index.get(&n).copied().map(|idx| (idx, e)))
            .collect();
        layouts.insert(
            cls_name.clone(),
            ClassLayout {
                type_id: tid as i64,
                field_count: field_names.len(),
                field_index,
                field_defaults,
            },
        );
    }

    let mut enums = HashMap::new();
    for (ename, edef) in &prog.enums {
        let mut pairs: Vec<(&String, &usize)> = edef.variants.iter().collect();
        pairs.sort_by_key(|(_, ord)| **ord);
        let names: Vec<String> = pairs.into_iter().map(|(n, _)| format!("{}.{}", ename, n)).collect();
        enums.insert(ename.clone(), names);
    }

    let mut compiler = AotCompiler {
        module: &mut module,
        funcs: HashMap::new(),
        layouts,
        enums,
        strings: HashMap::new(),
        rt,
        cur_class: None,
    };

    // Declare class methods (skipping abstract/extern).
    for cls_name in &prog.class_order {
        let cls = &prog.classes[cls_name];
        for m in &cls.methods {
            if m.is_abstract || m.is_extern || m.body.is_none() {
                continue;
            }
            let sym_name = format!("{}__{}", cls_name, m.name);
            let mut sig = compiler.module.make_signature();
            if !m.is_static {
                sig.params.push(AbiParam::new(types::I64)); // this
            }
            for p in &m.params {
                sig.params.push(AbiParam::new(cl_type(&p.ty)));
            }
            if let Some(rt) = cl_ret_type(&m.return_type) {
                sig.returns.push(AbiParam::new(rt));
            }
            let fid = compiler
                .module
                .declare_function(&sym_name, Linkage::Export, &sig)
                .map_err(|e| format!("declare '{}': {}", sym_name, e))?;
            compiler.funcs.insert(sym_name, fid);
        }
    }

    // Declare top-level functions.
    for name in &prog.func_order {
        let fd = &prog.functions[name];
        let mut sig = compiler.module.make_signature();
        for p in &fd.params {
            sig.params.push(AbiParam::new(cl_type(&p.ty)));
        }
        if let Some(rt) = cl_ret_type(&fd.return_type) {
            sig.returns.push(AbiParam::new(rt));
        }
        let fid = compiler
            .module
            .declare_function(name, Linkage::Export, &sig)
            .map_err(|e| format!("declare '{}': {}", name, e))?;
        compiler.funcs.insert(name.clone(), fid);
    }

    // Compile class methods.
    for cls_name in &prog.class_order {
        let cls = &prog.classes[cls_name];
        compiler.cur_class = Some(cls_name.clone());
        for m in &cls.methods {
            if m.is_abstract || m.is_extern {
                continue;
            }
            if let Some(ref body) = m.body {
                let sym_name = format!("{}__{}", cls_name, m.name);
                let mut params = Vec::new();
                if !m.is_static {
                    params.push(Param {
                        name: "this".to_string(),
                        ty: Type::Class(cls_name.clone()),
                        is_this: true,
                    });
                }
                params.extend(m.params.clone());
                let fd = FuncDef {
                    name: sym_name.clone(),
                    module: String::new(),
                    visibility: Visibility::Public,
                    params,
                    return_type: m.return_type.clone(),
                    is_test: false,
                    test_name: None,
                    is_skip: false,
                    skip_reason: None,
                    body: body.clone(),
                };
                compiler.compile_func(&sym_name, &fd)?;
            }
        }
    }
    compiler.cur_class = None;

    // Compile top-level functions.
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
    let stem = out_path
        .file_name()
        .and_then(|s| s.to_str())
        .unwrap_or("out");
    let obj_path = tmp_dir.join(format!("marsh_aot_{}_{}.o", pid, stem));
    let rt_path = tmp_dir.join(format!("marsh_aot_rt_{}_{}.c", pid, stem));

    fs::write(&obj_path, &obj_bytes)
        .map_err(|e| format!("cannot write object file '{}': {}", obj_path.display(), e))?;
    fs::write(&rt_path, RUNTIME_C)
        .map_err(|e| format!("cannot write runtime shim '{}': {}", rt_path.display(), e))?;

    let gc_lib = find_marsh_gc_staticlib()?;
    let status = Command::new("cc")
        .arg(&obj_path)
        .arg(&rt_path)
        .arg(&gc_lib)
        .arg("-lpthread")
        .arg("-ldl")
        .arg("-lm")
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

fn find_marsh_gc_staticlib() -> Result<std::path::PathBuf, String> {
    let mut cands = Vec::new();
    let (primary, secondary) = if cfg!(debug_assertions) {
        ("target/debug/libmarsh_gc.a", "target/release/libmarsh_gc.a")
    } else {
        ("target/release/libmarsh_gc.a", "target/debug/libmarsh_gc.a")
    };
    if let Ok(cwd) = std::env::current_dir() {
        cands.push(cwd.join(primary));
        cands.push(cwd.join(format!("../../{}", primary)));
        cands.push(cwd.join(secondary));
        cands.push(cwd.join(format!("../../{}", secondary)));
    }
    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            cands.push(dir.join("libmarsh_gc.a"));
        }
    }
    for c in &cands {
        if c.is_file() {
            return Ok(c.clone());
        }
    }
    // Build `marsh-gc` staticlib if not yet present in target/.
    let _ = Command::new("cargo")
        .args(["build", "-p", "marsh-gc", "--offline"])
        .status();
    for c in &cands {
        if c.is_file() {
            return Ok(c.clone());
        }
    }
    Err("could not locate libmarsh_gc.a for AOT linking (run `cargo build -p marsh-gc`)".to_string())
}

fn declare_rt(
    module: &mut ObjectModule,
    name: &str,
    params: &[cranelift_codegen::ir::Type],
    ret: Option<cranelift_codegen::ir::Type>,
) -> Result<FuncId, String> {
    let mut sig = module.make_signature();
    for &p in params {
        sig.params.push(AbiParam::new(p));
    }
    if let Some(r) = ret {
        sig.returns.push(AbiParam::new(r));
    }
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
    layouts: HashMap<String, ClassLayout>,
    enums: HashMap<String, Vec<String>>,
    strings: HashMap<String, DataId>,
    rt: RtFuncs,
    cur_class: Option<String>,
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
        bytes.push(0);
        desc.define(bytes.into_boxed_slice());
        self.module
            .define_data(id, &desc)
            .map_err(|e| format!("define data: {}", e))?;
        self.strings.insert(s.to_string(), id);
        Ok(id)
    }

    fn emit_zero(b: &mut FunctionBuilder, rt: Option<cranelift_codegen::ir::Type>) {
        if let Some(t) = rt {
            let z = if t == types::F64 {
                b.ins().f64const(0.0)
            } else {
                b.ins().iconst(t, 0)
            };
            b.ins().return_(&[z]);
        } else {
            b.ins().return_(&[]);
        }
    }

    fn value_to_str(
        &mut self,
        b: &mut FunctionBuilder,
        val: cranelift_codegen::ir::Value,
        ty: &Type,
    ) -> cranelift_codegen::ir::Value {
        match ty {
            Type::String => val,
            Type::Bool => {
                let f = self.module.declare_func_in_func(self.rt.bool_to_str, b.func);
                let call = b.ins().call(f, &[val]);
                b.inst_results(call)[0]
            }
            Type::Float => {
                let f = self.module.declare_func_in_func(self.rt.float_to_str, b.func);
                let call = b.ins().call(f, &[val]);
                b.inst_results(call)[0]
            }
            Type::Enum(en) => {
                if let Some(labels) = self.enums.get(en).cloned() {
                    let merge_bb = b.create_block();
                    b.append_block_param(merge_bb, types::I64);
                    for (ord, label) in labels.iter().enumerate() {
                        let hit_bb = b.create_block();
                        let next_bb = b.create_block();
                        let eq = b.ins().icmp_imm_s(IntCC::Equal, val, ord as i64);
                        b.ins().brif(eq, hit_bb, &[], next_bb, &[]);
                        b.switch_to_block(hit_bb);
                        b.seal_block(hit_bb);
                        let id = self.intern_string(label).unwrap();
                        let gv = self.module.declare_data_in_func(id, b.func);
                        let sp = b.ins().symbol_value(types::I64, gv);
                        b.ins().jump(merge_bb, &[sp.into()]);
                        b.switch_to_block(next_bb);
                        b.seal_block(next_bb);
                    }
                    let f = self.module.declare_func_in_func(self.rt.int_to_str, b.func);
                    let call = b.ins().call(f, &[val]);
                    let fb = b.inst_results(call)[0];
                    b.ins().jump(merge_bb, &[fb.into()]);
                    b.switch_to_block(merge_bb);
                    b.seal_block(merge_bb);
                    b.block_params(merge_bb)[0]
                } else {
                    let f = self.module.declare_func_in_func(self.rt.int_to_str, b.func);
                    let call = b.ins().call(f, &[val]);
                    b.inst_results(call)[0]
                }
            }
            _ => {
                let f = self.module.declare_func_in_func(self.rt.int_to_str, b.func);
                let call = b.ins().call(f, &[val]);
                b.inst_results(call)[0]
            }
        }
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
            Self::emit_zero(&mut builder, ret_ty);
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
                    self.compile_expr(b, vars, e, ret_ty)?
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
            Stmt::Assign { target, op, value } => match &target.kind {
                ExprKind::VarRef(name) => {
                    let (var, ct) = *vars
                        .get(name)
                        .ok_or_else(|| format!("unknown variable '{}'", name))?;
                    let rhs = self.compile_expr(b, vars, value, ret_ty)?;
                    let new_val = if *op == TokenKind::Assign {
                        rhs
                    } else {
                        let lhs = b.use_var(var);
                        emit_binary(b, assign_to_bin(*op), lhs, rhs, ct)
                    };
                    b.def_var(var, new_val);
                    Ok(false)
                }
                ExprKind::FieldRef { object, name, .. } => {
                    let (obj_ptr, owner_cls) = if let Some(ref obj) = object {
                        let p = self.compile_expr(b, vars, obj, ret_ty)?;
                        let cn = match &obj.ty {
                            Type::Class(c) => c.clone(),
                            _ => self.cur_class.clone().unwrap_or_default(),
                        };
                        (p, cn)
                    } else {
                        let (this_var, _) = *vars
                            .get("this")
                            .ok_or_else(|| "field assignment without 'this'".to_string())?;
                        (b.use_var(this_var), self.cur_class.clone().unwrap_or_default())
                    };
                    let idx = self
                        .layouts
                        .get(&owner_cls)
                        .and_then(|l| l.field_index.get(name))
                        .copied()
                        .ok_or_else(|| format!("unknown field '{}.{}'", owner_cls, name))?;
                    let idx_v = b.ins().iconst(types::I64, idx as i64);
                    let rhs = self.compile_expr(b, vars, value, ret_ty)?;
                    let new_val = if *op == TokenKind::Assign {
                        rhs
                    } else {
                        let gf = self.module.declare_func_in_func(self.rt.get_field, b.func);
                        let call = b.ins().call(gf, &[obj_ptr, idx_v]);
                        let lhs = b.inst_results(call)[0];
                        emit_binary(b, assign_to_bin(*op), lhs, rhs, types::I64)
                    };
                    let sf = self.module.declare_func_in_func(self.rt.set_field, b.func);
                    b.ins().call(sf, &[obj_ptr, idx_v, new_val]);
                    Ok(false)
                }
                ExprKind::Index { object, index } => {
                    let container_ptr = self.compile_expr(b, vars, object, ret_ty)?;
                    let idx_v = self.compile_expr(b, vars, index, ret_ty)?;
                    let rhs = self.compile_expr(b, vars, value, ret_ty)?;
                    if matches!(object.ty, Type::Map(_, _)) {
                        let new_val = if *op == TokenKind::Assign {
                            rhs
                        } else {
                            let mg = self.module.declare_func_in_func(self.rt.map_get, b.func);
                            let call = b.ins().call(mg, &[container_ptr, idx_v]);
                            let lhs = b.inst_results(call)[0];
                            emit_binary(b, assign_to_bin(*op), lhs, rhs, types::I64)
                        };
                        let ms = self.module.declare_func_in_func(self.rt.map_set, b.func);
                        b.ins().call(ms, &[container_ptr, idx_v, new_val]);
                    } else {
                        let new_val = if *op == TokenKind::Assign {
                            rhs
                        } else {
                            let lg = self.module.declare_func_in_func(self.rt.list_get, b.func);
                            let call = b.ins().call(lg, &[container_ptr, idx_v]);
                            let lhs = b.inst_results(call)[0];
                            emit_binary(b, assign_to_bin(*op), lhs, rhs, types::I64)
                        };
                        let ls = self.module.declare_func_in_func(self.rt.list_set, b.func);
                        b.ins().call(ls, &[container_ptr, idx_v, new_val]);
                    }
                    Ok(false)
                }
                _ => Err("AOT Phase 2: unsupported assignment target".to_string()),
            },
            Stmt::Expr(e) => {
                let _ = self.compile_expr(b, vars, e, ret_ty)?;
                Ok(false)
            }
            Stmt::Return(val) => {
                if let Some(rt) = ret_ty {
                    let v = if let Some(ref e) = val {
                        self.compile_expr(b, vars, e, ret_ty)?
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
            Stmt::Fail(val) => {
                let v = self.compile_expr(b, vars, val, ret_ty)?;
                let se = self.module.declare_func_in_func(self.rt.set_err, b.func);
                b.ins().call(se, &[v]);
                Self::emit_zero(b, ret_ty);
                Ok(true)
            }
            Stmt::If {
                cond,
                then_block,
                else_stmt,
            } => {
                let c = self.compile_expr(b, vars, cond, ret_ty)?;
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
                let c = self.compile_expr(b, vars, cond, ret_ty)?;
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
            Stmt::For {
                init,
                cond,
                post,
                body,
            } => {
                if let Some(ref i) = init {
                    self.compile_stmt(b, vars, i, ret_ty)?;
                }
                let header_bb = b.create_block();
                let body_bb = b.create_block();
                let exit_bb = b.create_block();
                b.ins().jump(header_bb, &[]);

                b.switch_to_block(header_bb);
                if let Some(ref c_expr) = cond {
                    let c = self.compile_expr(b, vars, c_expr, ret_ty)?;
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
            Stmt::ForEach {
                name,
                iterable,
                range_start,
                range_end,
                body,
                ..
            } => {
                if let (Some(ref rs), Some(ref re)) = (range_start, range_end) {
                    let start_v = self.compile_expr(b, vars, rs, ret_ty)?;
                    let end_v = self.compile_expr(b, vars, re, ret_ty)?;
                    let var = b.declare_var(types::I64);
                    b.def_var(var, start_v);
                    vars.insert(name.clone(), (var, types::I64));

                    let header_bb = b.create_block();
                    let body_bb = b.create_block();
                    let exit_bb = b.create_block();
                    b.ins().jump(header_bb, &[]);

                    b.switch_to_block(header_bb);
                    let cur = b.use_var(var);
                    let cond = b.ins().icmp(IntCC::SignedLessThan, cur, end_v);
                    b.ins().brif(cond, body_bb, &[], exit_bb, &[]);

                    b.switch_to_block(body_bb);
                    b.seal_block(body_bb);
                    let term = self.compile_block(b, vars, body, ret_ty)?;
                    if !term {
                        let c2 = b.use_var(var);
                        let nxt = b.ins().iadd_imm_s(c2, 1);
                        b.def_var(var, nxt);
                        b.ins().jump(header_bb, &[]);
                    }
                    b.seal_block(header_bb);

                    b.switch_to_block(exit_bb);
                    b.seal_block(exit_bb);
                    return Ok(false);
                }
                if let Some(ref it) = iterable {
                    let list_ptr = self.compile_expr(b, vars, it, ret_ty)?;
                    let lf = self.module.declare_func_in_func(self.rt.list_len, b.func);
                    let len_call = b.ins().call(lf, &[list_ptr]);
                    let len_v = b.inst_results(len_call)[0];
                    let idx_var = b.declare_var(types::I64);
                    let zero = b.ins().iconst(types::I64, 0);
                    b.def_var(idx_var, zero);
                    let item_ct = match &it.ty {
                        Type::List(elem) => cl_type(elem),
                        _ => types::I64,
                    };
                    let item_var = b.declare_var(item_ct);
                    vars.insert(name.clone(), (item_var, item_ct));

                    let header_bb = b.create_block();
                    let body_bb = b.create_block();
                    let exit_bb = b.create_block();
                    b.ins().jump(header_bb, &[]);

                    b.switch_to_block(header_bb);
                    let cur = b.use_var(idx_var);
                    let cond = b.ins().icmp(IntCC::SignedLessThan, cur, len_v);
                    b.ins().brif(cond, body_bb, &[], exit_bb, &[]);

                    b.switch_to_block(body_bb);
                    b.seal_block(body_bb);
                    let cur_i = b.use_var(idx_var);
                    let gf = self.module.declare_func_in_func(self.rt.list_get, b.func);
                    let gcall = b.ins().call(gf, &[list_ptr, cur_i]);
                    let item_val = b.inst_results(gcall)[0];
                    b.def_var(item_var, item_val);
                    let term = self.compile_block(b, vars, body, ret_ty)?;
                    if !term {
                        let c2 = b.use_var(idx_var);
                        let nxt = b.ins().iadd_imm_s(c2, 1);
                        b.def_var(idx_var, nxt);
                        b.ins().jump(header_bb, &[]);
                    }
                    b.seal_block(header_bb);

                    b.switch_to_block(exit_bb);
                    b.seal_block(exit_bb);
                    return Ok(false);
                }
                Ok(false)
            }
            other => Err(format!("AOT Phase 2 does not yet support statement: {:?}", other)),
        }
    }

    fn compile_expr(
        &mut self,
        b: &mut FunctionBuilder,
        vars: &mut HashMap<String, (Variable, cranelift_codegen::ir::Type)>,
        ex: &Expr,
        ret_ty: Option<cranelift_codegen::ir::Type>,
    ) -> Result<cranelift_codegen::ir::Value, String> {
        match &ex.kind {
            ExprKind::Int(v) => Ok(b.ins().iconst(types::I64, *v)),
            ExprKind::Bool(v) => Ok(b.ins().iconst(types::I64, if *v { 1 } else { 0 })),
            ExprKind::Float(v) => Ok(b.ins().f64const(*v)),
            ExprKind::Char(c) => Ok(b.ins().iconst(types::I64, *c as i64)),
            ExprKind::Null => Ok(b.ins().iconst(types::I64, 0)),
            ExprKind::EnumVariant { ordinal, .. } => Ok(b.ins().iconst(types::I64, *ordinal as i64)),
            ExprKind::This => {
                let (v, _) = *vars.get("this").ok_or("use of 'this' outside method")?;
                Ok(b.use_var(v))
            }
            ExprKind::String(s) => {
                let id = self.intern_string(s)?;
                let gv = self.module.declare_data_in_func(id, b.func);
                Ok(b.ins().symbol_value(types::I64, gv))
            }
            ExprKind::Map(entries) => {
                let nf = self.module.declare_func_in_func(self.rt.map_new, b.func);
                let call = b.ins().call(nf, &[]);
                let ptr = b.inst_results(call)[0];
                for (k, v) in entries {
                    let kv = self.compile_expr(b, vars, k, ret_ty)?;
                    let vv = self.compile_expr(b, vars, v, ret_ty)?;
                    let sf = self.module.declare_func_in_func(self.rt.map_set, b.func);
                    b.ins().call(sf, &[ptr, kv, vv]);
                }
                Ok(ptr)
            }
            ExprKind::List(elems) => {
                let cap = b.ins().iconst(types::I64, elems.len() as i64);
                let nf = self.module.declare_func_in_func(self.rt.list_new, b.func);
                let call = b.ins().call(nf, &[cap]);
                let ptr = b.inst_results(call)[0];
                for e in elems {
                    let v = self.compile_expr(b, vars, e, ret_ty)?;
                    let pf = self.module.declare_func_in_func(self.rt.list_push, b.func);
                    b.ins().call(pf, &[ptr, v]);
                }
                Ok(ptr)
            }
            ExprKind::Index { object, index } => {
                let ptr = self.compile_expr(b, vars, object, ret_ty)?;
                let idx_v = self.compile_expr(b, vars, index, ret_ty)?;
                let fn_id = match object.ty {
                    Type::String => self.rt.str_get,
                    Type::Map(_, _) => self.rt.map_get,
                    _ => self.rt.list_get,
                };
                let gf = self.module.declare_func_in_func(fn_id, b.func);
                let call = b.ins().call(gf, &[ptr, idx_v]);
                Ok(b.inst_results(call)[0])
            }
            ExprKind::Slice { object, start, end } => {
                let ptr = self.compile_expr(b, vars, object, ret_ty)?;
                let s_val = if let Some(ref s) = start {
                    self.compile_expr(b, vars, s, ret_ty)?
                } else {
                    b.ins().iconst(types::I64, 0)
                };
                let e_val = if let Some(ref e) = end {
                    self.compile_expr(b, vars, e, ret_ty)?
                } else {
                    let lf = self.module.declare_func_in_func(self.rt.str_len, b.func);
                    let lc = b.ins().call(lf, &[ptr]);
                    b.inst_results(lc)[0]
                };
                let sf = self.module.declare_func_in_func(self.rt.str_slice, b.func);
                let call = b.ins().call(sf, &[ptr, s_val, e_val]);
                Ok(b.inst_results(call)[0])
            }
            ExprKind::Match { subject, arms } => {
                let subj_val = self.compile_expr(b, vars, subject, ret_ty)?;
                let ct = cl_type(&ex.ty);
                let merge_bb = b.create_block();
                b.append_block_param(merge_bb, ct);

                for arm in arms {
                    let body_bb = b.create_block();
                    let next_bb = b.create_block();
                    if arm.is_wildcard {
                        if let Some(ref g) = arm.guard {
                            let gv = self.compile_expr(b, vars, g, ret_ty)?;
                            b.ins().brif(gv, body_bb, &[], next_bb, &[]);
                        } else {
                            b.ins().jump(body_bb, &[]);
                        }
                    } else {
                        let mut matched_any = b.ins().iconst(types::I64, 0);
                        for p in &arm.patterns {
                            let pv = self.compile_expr(b, vars, p, ret_ty)?;
                            let eq = b.ins().icmp(IntCC::Equal, subj_val, pv);
                            let eq64 = b.ins().uextend(types::I64, eq);
                            matched_any = b.ins().bor(matched_any, eq64);
                        }
                        if let Some(ref g) = arm.guard {
                            let check_guard_bb = b.create_block();
                            b.ins().brif(matched_any, check_guard_bb, &[], next_bb, &[]);
                            b.switch_to_block(check_guard_bb);
                            b.seal_block(check_guard_bb);
                            let gv = self.compile_expr(b, vars, g, ret_ty)?;
                            b.ins().brif(gv, body_bb, &[], next_bb, &[]);
                        } else {
                            b.ins().brif(matched_any, body_bb, &[], next_bb, &[]);
                        }
                    }

                    b.switch_to_block(body_bb);
                    b.seal_block(body_bb);
                    if let Some(ref e) = arm.expr {
                        let v = self.compile_expr(b, vars, e, ret_ty)?;
                        b.ins().jump(merge_bb, &[v.into()]);
                    } else if let Some(ref blk) = arm.block {
                        let term = self.compile_block(b, vars, blk, ret_ty)?;
                        if !term {
                            let z = if ct == types::F64 {
                                b.ins().f64const(0.0)
                            } else {
                                b.ins().iconst(ct, 0)
                            };
                            b.ins().jump(merge_bb, &[z.into()]);
                        }
                    } else {
                        let z = b.ins().iconst(ct, 0);
                        b.ins().jump(merge_bb, &[z.into()]);
                    }

                    b.switch_to_block(next_bb);
                    b.seal_block(next_bb);
                }

                let z = if ct == types::F64 {
                    b.ins().f64const(0.0)
                } else {
                    b.ins().iconst(ct, 0)
                };
                b.ins().jump(merge_bb, &[z.into()]);

                b.switch_to_block(merge_bb);
                b.seal_block(merge_bb);
                Ok(b.block_params(merge_bb)[0])
            }
            ExprKind::InterpString(parts) => {
                let mut acc: Option<cranelift_codegen::ir::Value> = None;
                for p in parts {
                    let seg = match p {
                        InterpPart::Text(t) => {
                            let id = self.intern_string(t)?;
                            let gv = self.module.declare_data_in_func(id, b.func);
                            b.ins().symbol_value(types::I64, gv)
                        }
                        InterpPart::Expr(e) => {
                            let v = self.compile_expr(b, vars, e, ret_ty)?;
                            self.value_to_str(b, v, &e.ty)
                        }
                    };
                    acc = Some(match acc {
                        None => seg,
                        Some(prev) => {
                            let cf = self.module.declare_func_in_func(self.rt.str_concat, b.func);
                            let call = b.ins().call(cf, &[prev, seg]);
                            b.inst_results(call)[0]
                        }
                    });
                }
                if let Some(res) = acc {
                    Ok(res)
                } else {
                    let id = self.intern_string("")?;
                    let gv = self.module.declare_data_in_func(id, b.func);
                    Ok(b.ins().symbol_value(types::I64, gv))
                }
            }
            ExprKind::VarRef(name) => {
                let (var, _) = *vars
                    .get(name)
                    .ok_or_else(|| format!("unknown variable '{}'", name))?;
                Ok(b.use_var(var))
            }
            ExprKind::New { class_name, args } => {
                let layout = self
                    .layouts
                    .get(class_name)
                    .cloned()
                    .ok_or_else(|| format!("unknown class '{}'", class_name))?;
                let tid = b.ins().iconst(types::I64, layout.type_id);
                let sc = b.ins().iconst(types::I64, layout.field_count as i64);
                let af = self.module.declare_func_in_func(self.rt.alloc_obj, b.func);
                let call = b.ins().call(af, &[tid, sc]);
                let ptr = b.inst_results(call)[0];
                for (def_idx, def_expr) in &layout.field_defaults {
                    let dv = self.compile_expr(b, vars, def_expr, ret_ty)?;
                    let idx_v = b.ins().iconst(types::I64, *def_idx as i64);
                    let sf = self.module.declare_func_in_func(self.rt.set_field, b.func);
                    b.ins().call(sf, &[ptr, idx_v, dv]);
                }
                for (i, a) in args.iter().enumerate() {
                    let val = self.compile_expr(b, vars, a, ret_ty)?;
                    let idx_v = b.ins().iconst(types::I64, i as i64);
                    let sf = self.module.declare_func_in_func(self.rt.set_field, b.func);
                    b.ins().call(sf, &[ptr, idx_v, val]);
                }
                Ok(ptr)
            }
            ExprKind::FieldRef { object, name, .. } => {
                let (obj_ptr, owner_cls) = if let Some(ref obj) = object {
                    let p = self.compile_expr(b, vars, obj, ret_ty)?;
                    let cn = match &obj.ty {
                        Type::Class(c) => c.clone(),
                        _ => self.cur_class.clone().unwrap_or_default(),
                    };
                    (p, cn)
                } else {
                    let (this_var, _) = *vars
                        .get("this")
                        .ok_or_else(|| "field read without 'this'".to_string())?;
                    (b.use_var(this_var), self.cur_class.clone().unwrap_or_default())
                };
                let idx = self
                    .layouts
                    .get(&owner_cls)
                    .and_then(|l| l.field_index.get(name))
                    .copied()
                    .ok_or_else(|| format!("unknown field '{}.{}'", owner_cls, name))?;
                let idx_v = b.ins().iconst(types::I64, idx as i64);
                let gf = self.module.declare_func_in_func(self.rt.get_field, b.func);
                let call = b.ins().call(gf, &[obj_ptr, idx_v]);
                Ok(b.inst_results(call)[0])
            }
            ExprKind::Unary { op, expr } => {
                let v = self.compile_expr(b, vars, expr, ret_ty)?;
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
            ExprKind::IncDec { op, target, prefix } => match &target.kind {
                ExprKind::VarRef(name) => {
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
                ExprKind::FieldRef { object, name, .. } => {
                    let (obj_ptr, owner_cls) = if let Some(ref obj) = object {
                        let p = self.compile_expr(b, vars, obj, ret_ty)?;
                        let cn = match &obj.ty {
                            Type::Class(c) => c.clone(),
                            _ => self.cur_class.clone().unwrap_or_default(),
                        };
                        (p, cn)
                    } else {
                        let (this_var, _) = *vars
                            .get("this")
                            .ok_or_else(|| "field ++/-- without 'this'".to_string())?;
                        (b.use_var(this_var), self.cur_class.clone().unwrap_or_default())
                    };
                    let idx = self
                        .layouts
                        .get(&owner_cls)
                        .and_then(|l| l.field_index.get(name))
                        .copied()
                        .ok_or_else(|| format!("unknown field '{}.{}'", owner_cls, name))?;
                    let idx_v = b.ins().iconst(types::I64, idx as i64);
                    let gf = self.module.declare_func_in_func(self.rt.get_field, b.func);
                    let call = b.ins().call(gf, &[obj_ptr, idx_v]);
                    let old = b.inst_results(call)[0];
                    let new_val = if *op == TokenKind::PlusPlus {
                        b.ins().iadd_imm_s(old, 1)
                    } else {
                        b.ins().iadd_imm_s(old, -1)
                    };
                    let sf = self.module.declare_func_in_func(self.rt.set_field, b.func);
                    b.ins().call(sf, &[obj_ptr, idx_v, new_val]);
                    Ok(if *prefix { new_val } else { old })
                }
                _ => Err("AOT Phase 2 supports ++/-- on variables and fields only".to_string()),
            },
            ExprKind::Binary { left, op, right } => {
                let l = self.compile_expr(b, vars, left, ret_ty)?;
                let r = self.compile_expr(b, vars, right, ret_ty)?;
                if matches!(left.ty, Type::String) && matches!(op, TokenKind::Eq | TokenKind::Neq) {
                    let f = self.module.declare_func_in_func(self.rt.str_eq, b.func);
                    let call = b.ins().call(f, &[l, r]);
                    let eq = b.inst_results(call)[0];
                    if *op == TokenKind::Neq {
                        let cmp = b.ins().icmp_imm_s(IntCC::Equal, eq, 0);
                        return Ok(b.ins().uextend(types::I64, cmp));
                    }
                    return Ok(eq);
                }
                if matches!(left.ty, Type::String) && *op == TokenKind::Plus {
                    let f = self.module.declare_func_in_func(self.rt.str_concat, b.func);
                    let call = b.ins().call(f, &[l, r]);
                    return Ok(b.inst_results(call)[0]);
                }
                let ct = cl_type(&left.ty);
                Ok(emit_binary(b, *op, l, r, ct))
            }
            ExprKind::Propagate(inner) => {
                let v = self.compile_expr(b, vars, inner, ret_ty)?;
                let he = self.module.declare_func_in_func(self.rt.has_err, b.func);
                let call = b.ins().call(he, &[]);
                let flag = b.inst_results(call)[0];
                let err_bb = b.create_block();
                let ok_bb = b.create_block();
                b.ins().brif(flag, err_bb, &[], ok_bb, &[]);

                b.switch_to_block(err_bb);
                b.seal_block(err_bb);
                Self::emit_zero(b, ret_ty);

                b.switch_to_block(ok_bb);
                b.seal_block(ok_bb);
                Ok(v)
            }
            ExprKind::Or {
                expr,
                fallback,
                err_name,
                handler,
            } => {
                let v = self.compile_expr(b, vars, expr, ret_ty)?;
                let he = self.module.declare_func_in_func(self.rt.has_err, b.func);
                let call = b.ins().call(he, &[]);
                let flag = b.inst_results(call)[0];
                let ct = cl_type(&ex.ty);
                let err_bb = b.create_block();
                let ok_bb = b.create_block();
                let merge_bb = b.create_block();
                b.append_block_param(merge_bb, ct);
                b.ins().brif(flag, err_bb, &[], ok_bb, &[]);

                b.switch_to_block(ok_bb);
                b.seal_block(ok_bb);
                b.ins().jump(merge_bb, &[v.into()]);

                b.switch_to_block(err_bb);
                b.seal_block(err_bb);
                let te = self.module.declare_func_in_func(self.rt.take_err, b.func);
                let ec = b.ins().call(te, &[]);
                let err_val = b.inst_results(ec)[0];
                if let Some(ref fb) = fallback {
                    let fv = self.compile_expr(b, vars, fb, ret_ty)?;
                    b.ins().jump(merge_bb, &[fv.into()]);
                } else if let Some(ref h) = handler {
                    if let Some(ref en) = err_name {
                        let evar = b.declare_var(types::I64);
                        b.def_var(evar, err_val);
                        vars.insert(en.clone(), (evar, types::I64));
                    }
                    let term = self.compile_block(b, vars, h, ret_ty)?;
                    if !term {
                        let z = if ct == types::F64 {
                            b.ins().f64const(0.0)
                        } else {
                            b.ins().iconst(ct, 0)
                        };
                        b.ins().jump(merge_bb, &[z.into()]);
                    }
                } else {
                    let z = b.ins().iconst(ct, 0);
                    b.ins().jump(merge_bb, &[z.into()]);
                }

                b.switch_to_block(merge_bb);
                b.seal_block(merge_bb);
                Ok(b.block_params(merge_bb)[0])
            }
            ExprKind::Call {
                func_name,
                is_native,
                receiver,
                method,
                args,
                ..
            } => {
                let fname = func_name.as_deref().unwrap_or("");
                if *is_native {
                    if fname == "__map_Set" {
                        let (ptr, k, v) = if let Some(ref recv) = receiver {
                            (
                                self.compile_expr(b, vars, recv, ret_ty)?,
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                                self.compile_expr(b, vars, &args[1], ret_ty)?,
                            )
                        } else {
                            (
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                                self.compile_expr(b, vars, &args[1], ret_ty)?,
                                self.compile_expr(b, vars, &args[2], ret_ty)?,
                            )
                        };
                        let sf = self.module.declare_func_in_func(self.rt.map_set, b.func);
                        b.ins().call(sf, &[ptr, k, v]);
                        return Ok(b.ins().iconst(types::I64, 0));
                    }
                    if fname == "__map_Get" {
                        let (ptr, k) = if let Some(ref recv) = receiver {
                            (
                                self.compile_expr(b, vars, recv, ret_ty)?,
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                            )
                        } else {
                            (
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                                self.compile_expr(b, vars, &args[1], ret_ty)?,
                            )
                        };
                        let gf = self.module.declare_func_in_func(self.rt.map_get, b.func);
                        let call = b.ins().call(gf, &[ptr, k]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__map_ContainsKey" {
                        let (ptr, k) = if let Some(ref recv) = receiver {
                            (
                                self.compile_expr(b, vars, recv, ret_ty)?,
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                            )
                        } else {
                            (
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                                self.compile_expr(b, vars, &args[1], ret_ty)?,
                            )
                        };
                        let cf = self.module.declare_func_in_func(self.rt.map_contains, b.func);
                        let call = b.ins().call(cf, &[ptr, k]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__map_Len" {
                        let ptr = if let Some(ref recv) = receiver {
                            self.compile_expr(b, vars, recv, ret_ty)?
                        } else {
                            self.compile_expr(b, vars, &args[0], ret_ty)?
                        };
                        let lf = self.module.declare_func_in_func(self.rt.map_len, b.func);
                        let call = b.ins().call(lf, &[ptr]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__map_Keys" {
                        let ptr = if let Some(ref recv) = receiver {
                            self.compile_expr(b, vars, recv, ret_ty)?
                        } else {
                            self.compile_expr(b, vars, &args[0], ret_ty)?
                        };
                        let kf = self.module.declare_func_in_func(self.rt.map_keys, b.func);
                        let call = b.ins().call(kf, &[ptr]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__list_Add" {
                        let (ptr, val) = if let Some(ref recv) = receiver {
                            (
                                self.compile_expr(b, vars, recv, ret_ty)?,
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                            )
                        } else {
                            (
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                                self.compile_expr(b, vars, &args[1], ret_ty)?,
                            )
                        };
                        let pf = self.module.declare_func_in_func(self.rt.list_push, b.func);
                        b.ins().call(pf, &[ptr, val]);
                        return Ok(b.ins().iconst(types::I64, 0));
                    }
                    if fname == "__str_Len" {
                        let ptr = if let Some(ref recv) = receiver {
                            self.compile_expr(b, vars, recv, ret_ty)?
                        } else {
                            self.compile_expr(b, vars, &args[0], ret_ty)?
                        };
                        let f = self.module.declare_func_in_func(self.rt.str_len, b.func);
                        let call = b.ins().call(f, &[ptr]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__str_Trim" || fname == "__str_ToUpper" || fname == "__str_ToLower" {
                        let ptr = if let Some(ref recv) = receiver {
                            self.compile_expr(b, vars, recv, ret_ty)?
                        } else {
                            self.compile_expr(b, vars, &args[0], ret_ty)?
                        };
                        let fn_id = match fname {
                            "__str_Trim" => self.rt.str_trim,
                            "__str_ToUpper" => self.rt.str_upper,
                            _ => self.rt.str_lower,
                        };
                        let f = self.module.declare_func_in_func(fn_id, b.func);
                        let call = b.ins().call(f, &[ptr]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__str_Contains" || fname == "__str_StartsWith" || fname == "__str_EndsWith" {
                        let (ptr, sub) = if let Some(ref recv) = receiver {
                            (
                                self.compile_expr(b, vars, recv, ret_ty)?,
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                            )
                        } else {
                            (
                                self.compile_expr(b, vars, &args[0], ret_ty)?,
                                self.compile_expr(b, vars, &args[1], ret_ty)?,
                            )
                        };
                        let fn_id = match fname {
                            "__str_Contains" => self.rt.str_contains,
                            "__str_StartsWith" => self.rt.str_starts_with,
                            _ => self.rt.str_ends_with,
                        };
                        let f = self.module.declare_func_in_func(fn_id, b.func);
                        let call = b.ins().call(f, &[ptr, sub]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if fname == "__list_Len" || fname == "system.convert.len" {
                        let (ptr, ty_ref) = if let Some(ref recv) = receiver {
                            (self.compile_expr(b, vars, recv, ret_ty)?, &recv.ty)
                        } else {
                            (self.compile_expr(b, vars, &args[0], ret_ty)?, &args[0].ty)
                        };
                        let fn_id = match ty_ref {
                            Type::String => self.rt.str_len,
                            Type::Map(_, _) => self.rt.map_len,
                            _ => self.rt.list_len,
                        };
                        let lf = self.module.declare_func_in_func(fn_id, b.func);
                        let call = b.ins().call(lf, &[ptr]);
                        return Ok(b.inst_results(call)[0]);
                    }
                    if let Some(arg) = args.first() {
                        let val = self.compile_expr(b, vars, arg, ret_ty)?;
                        let rt_id = match (fname, &arg.ty) {
                            ("system.console.writeLine", Type::String) => self.rt.println_str,
                            ("system.console.writeLine", Type::Bool) => self.rt.println_bool,
                            ("system.console.writeLine", Type::Float) => self.rt.println_float,
                            ("system.console.writeLine", _) => self.rt.println_int,
                            ("system.console.write", Type::String) => self.rt.print_str,
                            ("system.console.write", Type::Bool) => self.rt.print_bool,
                            ("system.console.write", Type::Float) => self.rt.print_float,
                            ("system.console.write", _) => self.rt.print_int,
                            ("system.console.errorLine", Type::String) => self.rt.eprintln_str,
                            ("system.console.errorLine", Type::Bool) => self.rt.eprintln_bool,
                            ("system.console.errorLine", Type::Float) => self.rt.eprintln_float,
                            ("system.console.errorLine", _) => self.rt.eprintln_int,
                            _ => return Err(format!("AOT Phase 2: unsupported native '{}'", fname)),
                        };
                        let callee = self.module.declare_func_in_func(rt_id, b.func);
                        b.ins().call(callee, &[val]);
                    }
                    return Ok(b.ins().iconst(types::I64, 0));
                }

                // Instance method call: receiver.Method(args...)
                if let (Some(ref recv), Some(ref mname)) = (receiver, method) {
                    let recv_ptr = self.compile_expr(b, vars, recv, ret_ty)?;
                    let owner = match &recv.ty {
                        Type::Class(c) => c.clone(),
                        _ => self.cur_class.clone().unwrap_or_default(),
                    };
                    let mut arg_vals = vec![recv_ptr];
                    for a in args {
                        arg_vals.push(self.compile_expr(b, vars, a, ret_ty)?);
                    }
                    let direct_key = format!("{}__{}", owner, mname);
                    if let Some(&fid) = self.funcs.get(&direct_key) {
                        let callee = self.module.declare_func_in_func(fid, b.func);
                        let call = b.ins().call(callee, &arg_vals);
                        let results = b.inst_results(call);
                        return Ok(results
                            .first()
                            .copied()
                            .unwrap_or_else(|| b.ins().iconst(types::I64, 0)));
                    }

                    // Dynamic / interface dispatch across classes implementing `mname`.
                    let suffix = format!("__{}", mname);
                    let mut candidates: Vec<(i64, FuncId)> = self
                        .funcs
                        .iter()
                        .filter_map(|(k, &fid)| {
                            let cls = k.strip_suffix(&suffix)?;
                            let tid = self.layouts.get(cls)?.type_id;
                            Some((tid, fid))
                        })
                        .collect();
                    candidates.sort_by_key(|(tid, _)| *tid);
                    if candidates.is_empty() {
                        return Err(format!("AOT Phase 2: unsupported method '{}'", direct_key));
                    }
                    if candidates.len() == 1 {
                        let callee = self.module.declare_func_in_func(candidates[0].1, b.func);
                        let call = b.ins().call(callee, &arg_vals);
                        let results = b.inst_results(call);
                        return Ok(results
                            .first()
                            .copied()
                            .unwrap_or_else(|| b.ins().iconst(types::I64, 0)));
                    }
                    let gtid = self.module.declare_func_in_func(self.rt.get_type_id, b.func);
                    let tid_call = b.ins().call(gtid, &[recv_ptr]);
                    let actual_tid = b.inst_results(tid_call)[0];
                    let res_ct = cl_type(&ex.ty);
                    let merge_bb = b.create_block();
                    b.append_block_param(merge_bb, res_ct);
                    for (tid, fid) in candidates {
                        let hit_bb = b.create_block();
                        let next_bb = b.create_block();
                        let eq = b.ins().icmp_imm_s(IntCC::Equal, actual_tid, tid);
                        b.ins().brif(eq, hit_bb, &[], next_bb, &[]);
                        b.switch_to_block(hit_bb);
                        b.seal_block(hit_bb);
                        let callee = self.module.declare_func_in_func(fid, b.func);
                        let call = b.ins().call(callee, &arg_vals);
                        let rv = b
                            .inst_results(call)
                            .first()
                            .copied()
                            .unwrap_or_else(|| b.ins().iconst(res_ct, 0));
                        b.ins().jump(merge_bb, &[rv.into()]);
                        b.switch_to_block(next_bb);
                        b.seal_block(next_bb);
                    }
                    let z = b.ins().iconst(res_ct, 0);
                    b.ins().jump(merge_bb, &[z.into()]);
                    b.switch_to_block(merge_bb);
                    b.seal_block(merge_bb);
                    return Ok(b.block_params(merge_bb)[0]);
                }

                let fid = *self
                    .funcs
                    .get(fname)
                    .ok_or_else(|| format!("AOT Phase 2: unsupported call '{}'", fname))?;
                let mut arg_vals = Vec::with_capacity(args.len());
                for a in args {
                    arg_vals.push(self.compile_expr(b, vars, a, ret_ty)?);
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
                let c = self.compile_expr(b, vars, cond, ret_ty)?;
                let ct = cl_type(&ex.ty);
                let then_bb = b.create_block();
                let else_bb = b.create_block();
                let merge_bb = b.create_block();
                b.append_block_param(merge_bb, ct);
                b.ins().brif(c, then_bb, &[], else_bb, &[]);

                b.switch_to_block(then_bb);
                b.seal_block(then_bb);
                let tv = self.compile_expr(b, vars, then_expr, ret_ty)?;
                b.ins().jump(merge_bb, &[tv.into()]);

                b.switch_to_block(else_bb);
                b.seal_block(else_bb);
                let ev = self.compile_expr(b, vars, else_expr, ret_ty)?;
                b.ins().jump(merge_bb, &[ev.into()]);

                b.switch_to_block(merge_bb);
                b.seal_block(merge_bb);
                Ok(b.block_params(merge_bb)[0])
            }
            other => Err(format!("AOT Phase 2 does not yet support expr: {:?}", other)),
        }
    }
}

fn assign_to_bin(op: TokenKind) -> TokenKind {
    match op {
        TokenKind::PlusEq => TokenKind::Plus,
        TokenKind::MinusEq => TokenKind::Minus,
        TokenKind::StarEq => TokenKind::Star,
        TokenKind::SlashEq => TokenKind::Slash,
        TokenKind::PercentEq => TokenKind::Percent,
        _ => TokenKind::Plus,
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
