//! C ABI entry points for linking `marsh-gc` into future NativeAOT backends
//! (e.g., `marsh-cranelift`).
//!
//! Uses an explicit shadow stack (`marsh_gc_push_root` / `marsh_gc_pop_roots`)
//! so generated native code can expose exact GC roots portably across targets.

use crate::{GcRef, Heap, ObjKind, Trace, Tracer, TypeInfo};

/// Opaque runtime handle passed across the `extern "C"` boundary.
pub struct MarshGcRuntime {
    pub heap: Heap,
    pub shadow_stack: Vec<GcRef>,
}

/// Generic fixed-slot object payload for AOT-compiled classes and records.
///
/// Tracks `is_ref` per slot so primitive `int`/`float`/`bool` fields are never
/// mistaken for `GcRef` handles during precise tracing.
struct RawObj {
    slots: Vec<i64>,
    is_ref: Vec<bool>,
}

impl Trace for RawObj {
    fn trace(&self, tracer: &mut Tracer) {
        for (i, &val) in self.slots.iter().enumerate() {
            if self.is_ref[i] && val >= 0 {
                tracer.mark(GcRef(val as u32));
            }
        }
    }
}

fn kind_from_u32(v: u32) -> ObjKind {
    match v {
        0 => ObjKind::Object,
        1 => ObjKind::List,
        2 => ObjKind::Map,
        3 => ObjKind::Closure,
        4 => ObjKind::Chan,
        5 => ObjKind::Task,
        6 => ObjKind::String,
        _ => ObjKind::Object,
    }
}

#[no_mangle]
pub extern "C" fn marsh_gc_new() -> *mut MarshGcRuntime {
    Box::into_raw(Box::new(MarshGcRuntime {
        heap: Heap::new(),
        shadow_stack: Vec::new(),
    }))
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new` and not already freed.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_free(rt: *mut MarshGcRuntime) {
    if !rt.is_null() {
        drop(Box::from_raw(rt));
    }
}

/// # Safety
/// `rt` must be valid; `name_ptr` must point to `name_len` valid UTF-8 bytes (or be null when `name_len == 0`).
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_register_type(
    rt: *mut MarshGcRuntime,
    name_ptr: *const u8,
    name_len: usize,
    payload_size: usize,
    kind: u32,
) -> u32 {
    let rt = &mut *rt;
    let name = if name_ptr.is_null() || name_len == 0 {
        String::new()
    } else {
        let slice = std::slice::from_raw_parts(name_ptr, name_len);
        String::from_utf8_lossy(slice).to_string()
    };
    rt.heap.register_type(TypeInfo {
        name,
        payload_size,
        kind: kind_from_u32(kind),
    })
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_alloc_obj(
    rt: *mut MarshGcRuntime,
    type_id: u32,
    slot_count: usize,
) -> u32 {
    let rt = &mut *rt;
    let r = rt.heap.alloc(
        type_id,
        RawObj {
            slots: vec![0; slot_count],
            is_ref: vec![false; slot_count],
        },
    );
    r.0
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_set_slot(
    rt: *mut MarshGcRuntime,
    obj: u32,
    slot_idx: usize,
    child: u32,
) {
    let rt = &mut *rt;
    let owner = GcRef(obj);
    let child_ref = GcRef(child);
    if let Some(raw) = rt.heap.get_mut::<RawObj>(owner) {
        if slot_idx < raw.slots.len() {
            raw.slots[slot_idx] = child as i64;
            raw.is_ref[slot_idx] = child_ref != GcRef::INVALID;
        }
    }
    if child_ref != GcRef::INVALID {
        rt.heap.write_barrier(owner, child_ref);
    }
}

/// Stores a raw primitive word (`int`, `bool`, `f64` bits, static string ptr) in a slot
/// without marking it as a GC reference.
///
/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_set_word(
    rt: *mut MarshGcRuntime,
    obj: u32,
    slot_idx: usize,
    val: i64,
    is_gc_ref: u8,
) {
    let rt = &mut *rt;
    let owner = GcRef(obj);
    if let Some(raw) = rt.heap.get_mut::<RawObj>(owner) {
        if slot_idx < raw.slots.len() {
            raw.slots[slot_idx] = val;
            raw.is_ref[slot_idx] = is_gc_ref != 0 && val >= 0;
        }
    }
    if is_gc_ref != 0 && val >= 0 {
        rt.heap.write_barrier(owner, GcRef(val as u32));
    }
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_get_word(
    rt: *const MarshGcRuntime,
    obj: u32,
    slot_idx: usize,
) -> i64 {
    let rt = &*rt;
    rt.heap
        .get::<RawObj>(GcRef(obj))
        .and_then(|raw| raw.slots.get(slot_idx).copied())
        .unwrap_or(0)
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_get_slot(
    rt: *const MarshGcRuntime,
    obj: u32,
    slot_idx: usize,
) -> u32 {
    let rt = &*rt;
    rt.heap
        .get::<RawObj>(GcRef(obj))
        .and_then(|raw| {
            let is_ref = raw.is_ref.get(slot_idx).copied().unwrap_or(false);
            if is_ref {
                raw.slots.get(slot_idx).map(|&v| v as u32)
            } else {
                None
            }
        })
        .unwrap_or(GcRef::INVALID.0)
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_write_barrier(
    rt: *mut MarshGcRuntime,
    owner: u32,
    child: u32,
) {
    let rt = &mut *rt;
    rt.heap.write_barrier(GcRef(owner), GcRef(child));
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_push_root(rt: *mut MarshGcRuntime, obj: u32) {
    let rt = &mut *rt;
    rt.shadow_stack.push(GcRef(obj));
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_pop_roots(rt: *mut MarshGcRuntime, count: usize) {
    let rt = &mut *rt;
    let new_len = rt.shadow_stack.len().saturating_sub(count);
    rt.shadow_stack.truncate(new_len);
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_collect_minor(rt: *mut MarshGcRuntime) -> usize {
    let rt = &mut *rt;
    let stats = rt.heap.collect_minor(&rt.shadow_stack);
    stats.swept
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_collect_major(rt: *mut MarshGcRuntime) -> usize {
    let rt = &mut *rt;
    let stats = rt.heap.collect(&rt.shadow_stack);
    stats.swept
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_live_count(rt: *const MarshGcRuntime) -> usize {
    let rt = &*rt;
    rt.heap.live_count()
}

/// # Safety
/// `rt` must be a valid pointer returned by `marsh_gc_new`.
#[no_mangle]
pub unsafe extern "C" fn marsh_gc_get_type_id(rt: *const MarshGcRuntime, obj: u32) -> u32 {
    let rt = &*rt;
    rt.heap
        .header(GcRef(obj))
        .map(|h| h.type_id)
        .unwrap_or(u32::MAX)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn c_abi_shadow_stack_and_cycle_collection() {
        unsafe {
            let rt = marsh_gc_new();
            let name = b"Pair";
            let tid = marsh_gc_register_type(rt, name.as_ptr(), name.len(), 16, 0);

            let a = marsh_gc_alloc_obj(rt, tid, 1);
            let b = marsh_gc_alloc_obj(rt, tid, 1);
            marsh_gc_set_slot(rt, a, 0, b);
            marsh_gc_set_slot(rt, b, 0, a);

            marsh_gc_push_root(rt, a);
            assert_eq!(marsh_gc_collect_minor(rt), 0);
            assert_eq!(marsh_gc_live_count(rt), 2);
            assert_eq!(marsh_gc_get_slot(rt, a, 0), b);

            marsh_gc_pop_roots(rt, 1);
            assert_eq!(marsh_gc_collect_major(rt), 2);
            assert_eq!(marsh_gc_live_count(rt), 0);

            marsh_gc_free(rt);
        }
    }
}
