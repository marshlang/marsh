use std::cell::RefCell;
use std::collections::HashMap;
use std::rc::Rc;
use std::sync::{Arc, Mutex, Weak};

use marsh_gc::{GcRef, GcStats, Heap, ObjKind, Trace, Tracer, TypeInfo};

use crate::bytecode::{ObjectVal, Value};

type PtrMap = Rc<RefCell<HashMap<usize, GcRef>>>;

fn value_ptr(v: &Value) -> Option<usize> {
    match v {
        Value::Object(o) => Some(Arc::as_ptr(o) as usize),
        Value::List(l) => Some(Arc::as_ptr(l) as usize),
        Value::Map(m) => Some(Arc::as_ptr(m) as usize),
        Value::Cell(c) => Some(Arc::as_ptr(c) as usize),
        _ => None,
    }
}

fn mark_value(v: &Value, ids: &PtrMap, tracer: &mut Tracer) {
    match v {
        Value::Object(_) | Value::List(_) | Value::Map(_) | Value::Cell(_) => {
            if let Some(key) = value_ptr(v) {
                if let Some(&r) = ids.borrow().get(&key) {
                    tracer.mark(r);
                }
            }
        }
        Value::Tuple(items) => {
            for it in items {
                mark_value(it, ids, tracer);
            }
        }
        Value::Closure { captures, .. } => {
            for c in captures {
                mark_value(c, ids, tracer);
            }
        }
        Value::Error(inner) => mark_value(inner, ids, tracer),
        _ => {}
    }
}

struct GcObjectNode {
    key: usize,
    weak: Weak<Mutex<ObjectVal>>,
    ids: PtrMap,
}

impl Trace for GcObjectNode {
    fn trace(&self, tracer: &mut Tracer) {
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(guard) = arc.try_lock() {
                for v in guard.fields.values() {
                    mark_value(v, &self.ids, tracer);
                }
            }
        }
    }
}

impl Drop for GcObjectNode {
    fn drop(&mut self) {
        self.ids.borrow_mut().remove(&self.key);
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(mut guard) = arc.try_lock() {
                guard.fields.clear();
            }
        }
    }
}

struct GcListNode {
    key: usize,
    weak: Weak<Mutex<Vec<Value>>>,
    ids: PtrMap,
}

impl Trace for GcListNode {
    fn trace(&self, tracer: &mut Tracer) {
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(guard) = arc.try_lock() {
                for v in guard.iter() {
                    mark_value(v, &self.ids, tracer);
                }
            }
        }
    }
}

impl Drop for GcListNode {
    fn drop(&mut self) {
        self.ids.borrow_mut().remove(&self.key);
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(mut guard) = arc.try_lock() {
                guard.clear();
            }
        }
    }
}

struct GcMapNode {
    key: usize,
    weak: Weak<Mutex<HashMap<String, Value>>>,
    ids: PtrMap,
}

impl Trace for GcMapNode {
    fn trace(&self, tracer: &mut Tracer) {
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(guard) = arc.try_lock() {
                for v in guard.values() {
                    mark_value(v, &self.ids, tracer);
                }
            }
        }
    }
}

impl Drop for GcMapNode {
    fn drop(&mut self) {
        self.ids.borrow_mut().remove(&self.key);
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(mut guard) = arc.try_lock() {
                guard.clear();
            }
        }
    }
}

struct GcCellNode {
    key: usize,
    weak: Weak<Mutex<Value>>,
    ids: PtrMap,
}

impl Trace for GcCellNode {
    fn trace(&self, tracer: &mut Tracer) {
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(guard) = arc.try_lock() {
                mark_value(&guard, &self.ids, tracer);
            }
        }
    }
}

impl Drop for GcCellNode {
    fn drop(&mut self) {
        self.ids.borrow_mut().remove(&self.key);
        if let Some(arc) = self.weak.upgrade() {
            if let Ok(mut guard) = arc.try_lock() {
                *guard = Value::Null;
            }
        }
    }
}

/// Per-VM tracing GC bridge built on `marsh-gc`.
///
/// Tracks VM-allocated objects, lists, maps, and closure cells, records
/// generational write barriers, and breaks reference cycles automatically on sweep.
pub struct VmGc {
    pub heap: Heap,
    ids: PtrMap,
    object_ty: u32,
    list_ty: u32,
    map_ty: u32,
    cell_ty: u32,
}

impl Default for VmGc {
    fn default() -> Self {
        Self::new()
    }
}

impl VmGc {
    pub fn new() -> Self {
        let mut heap = Heap::new();
        let object_ty = heap.register_type(TypeInfo {
            name: "Object".to_string(),
            payload_size: 64,
            kind: ObjKind::Object,
        });
        let list_ty = heap.register_type(TypeInfo {
            name: "List".to_string(),
            payload_size: 64,
            kind: ObjKind::List,
        });
        let map_ty = heap.register_type(TypeInfo {
            name: "Map".to_string(),
            payload_size: 96,
            kind: ObjKind::Map,
        });
        let cell_ty = heap.register_type(TypeInfo {
            name: "Cell".to_string(),
            payload_size: 32,
            kind: ObjKind::Closure,
        });
        Self {
            heap,
            ids: Rc::new(RefCell::new(HashMap::new())),
            object_ty,
            list_ty,
            map_ty,
            cell_ty,
        }
    }

    pub fn track_object(&mut self, obj: &Arc<Mutex<ObjectVal>>) {
        let key = Arc::as_ptr(obj) as usize;
        if self.ids.borrow().contains_key(&key) {
            return;
        }
        let r = self.heap.alloc(
            self.object_ty,
            GcObjectNode {
                key,
                weak: Arc::downgrade(obj),
                ids: self.ids.clone(),
            },
        );
        self.ids.borrow_mut().insert(key, r);
    }

    pub fn track_list(&mut self, list: &Arc<Mutex<Vec<Value>>>) {
        let key = Arc::as_ptr(list) as usize;
        if self.ids.borrow().contains_key(&key) {
            return;
        }
        let r = self.heap.alloc(
            self.list_ty,
            GcListNode {
                key,
                weak: Arc::downgrade(list),
                ids: self.ids.clone(),
            },
        );
        self.ids.borrow_mut().insert(key, r);
    }

    pub fn track_map(&mut self, map: &Arc<Mutex<HashMap<String, Value>>>) {
        let key = Arc::as_ptr(map) as usize;
        if self.ids.borrow().contains_key(&key) {
            return;
        }
        let r = self.heap.alloc(
            self.map_ty,
            GcMapNode {
                key,
                weak: Arc::downgrade(map),
                ids: self.ids.clone(),
            },
        );
        self.ids.borrow_mut().insert(key, r);
    }

    pub fn track_cell(&mut self, cell: &Arc<Mutex<Value>>) {
        let key = Arc::as_ptr(cell) as usize;
        if self.ids.borrow().contains_key(&key) {
            return;
        }
        let r = self.heap.alloc(
            self.cell_ty,
            GcCellNode {
                key,
                weak: Arc::downgrade(cell),
                ids: self.ids.clone(),
            },
        );
        self.ids.borrow_mut().insert(key, r);
    }

    #[inline]
    pub fn write_barrier(&mut self, owner: &Value, new_val: &Value) {
        let (Some(ok), Some(vk)) = (value_ptr(owner), value_ptr(new_val)) else {
            return;
        };
        let ids = self.ids.borrow();
        if let (Some(&or), Some(&vr)) = (ids.get(&ok), ids.get(&vk)) {
            drop(ids);
            self.heap.write_barrier(or, vr);
        }
    }

    pub fn collect_from_roots<'a>(
        &mut self,
        stack: &[Value],
        locals_iter: impl Iterator<Item = &'a Value>,
        statics: impl Iterator<Item = &'a Value>,
    ) -> GcStats {
        let mut roots = Vec::new();
        let ids = self.ids.borrow();
        let mut push_val = |v: &Value| match v {
            Value::Object(_) | Value::List(_) | Value::Map(_) | Value::Cell(_) => {
                if let Some(k) = value_ptr(v) {
                    if let Some(&r) = ids.get(&k) {
                        roots.push(r);
                    }
                }
            }
            Value::Tuple(items) => {
                for it in items {
                    if let Some(k) = value_ptr(it) {
                        if let Some(&r) = ids.get(&k) {
                            roots.push(r);
                        }
                    }
                }
            }
            Value::Closure { captures, .. } => {
                for c in captures {
                    if let Some(k) = value_ptr(c) {
                        if let Some(&r) = ids.get(&k) {
                            roots.push(r);
                        }
                    }
                }
            }
            Value::Error(inner) => {
                if let Some(k) = value_ptr(inner) {
                    if let Some(&r) = ids.get(&k) {
                        roots.push(r);
                    }
                }
            }
            _ => {}
        };
        for v in stack {
            push_val(v);
        }
        for v in locals_iter {
            push_val(v);
        }
        for v in statics {
            push_val(v);
        }
        drop(ids);
        self.heap.collect(&roots)
    }

    pub fn collect_minor_from_roots<'a>(
        &mut self,
        stack: &[Value],
        locals_iter: impl Iterator<Item = &'a Value>,
        statics: impl Iterator<Item = &'a Value>,
    ) -> GcStats {
        let mut roots = Vec::new();
        let ids = self.ids.borrow();
        let mut push_val = |v: &Value| match v {
            Value::Object(_) | Value::List(_) | Value::Map(_) | Value::Cell(_) => {
                if let Some(k) = value_ptr(v) {
                    if let Some(&r) = ids.get(&k) {
                        roots.push(r);
                    }
                }
            }
            Value::Tuple(items) => {
                for it in items {
                    if let Some(k) = value_ptr(it) {
                        if let Some(&r) = ids.get(&k) {
                            roots.push(r);
                        }
                    }
                }
            }
            Value::Closure { captures, .. } => {
                for c in captures {
                    if let Some(k) = value_ptr(c) {
                        if let Some(&r) = ids.get(&k) {
                            roots.push(r);
                        }
                    }
                }
            }
            Value::Error(inner) => {
                if let Some(k) = value_ptr(inner) {
                    if let Some(&r) = ids.get(&k) {
                        roots.push(r);
                    }
                }
            }
            _ => {}
        };
        for v in stack {
            push_val(v);
        }
        for v in locals_iter {
            push_val(v);
        }
        for v in statics {
            push_val(v);
        }
        drop(ids);
        self.heap.collect_minor(&roots)
    }

    pub fn should_collect(&self) -> bool {
        self.heap.should_collect()
    }

    pub fn should_collect_minor(&self) -> bool {
        self.heap.should_collect_minor()
    }
}
