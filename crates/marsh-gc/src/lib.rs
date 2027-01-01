pub mod ffi;
pub mod sync;

use std::any::Any;

/// Lightweight handle to a GC-managed object on `Heap`.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub struct GcRef(pub u32);

impl GcRef {
    pub const INVALID: GcRef = GcRef(u32::MAX);

    #[inline]
    pub fn index(self) -> usize {
        self.0 as usize
    }
}

/// Tri-color marking state for precise Mark-Sweep collection.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Color {
    White,
    Gray,
    Black,
}

/// High-level object category shared by the Bytecode VM and future NativeAOT backends.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ObjKind {
    Object,
    List,
    Map,
    Closure,
    Chan,
    Task,
    String,
}

/// Static descriptor registered per class/record/container type.
#[derive(Debug, Clone)]
pub struct TypeInfo {
    pub name: String,
    pub payload_size: usize,
    pub kind: ObjKind,
}

/// Metadata header attached to every GC-managed object.
#[derive(Debug, Clone, Copy)]
pub struct ObjHeader {
    pub type_id: u32,
    pub color: Color,
    pub generation: u8,
    pub age: u8,
    pub remembered: bool,
    pub size: u32,
}

/// Implemented by GC-managed payloads to precisely report outgoing `GcRef` edges.
pub trait Trace: Any {
    fn trace(&self, tracer: &mut Tracer);
}

/// Collects child references discovered while tracing an object.
pub struct Tracer<'a> {
    worklist: &'a mut Vec<GcRef>,
}

impl<'a> Tracer<'a> {
    #[inline]
    pub fn mark(&mut self, r: GcRef) {
        if r != GcRef::INVALID {
            self.worklist.push(r);
        }
    }

    #[inline]
    pub fn mark_opt(&mut self, r: Option<GcRef>) {
        if let Some(gc_ref) = r {
            self.mark(gc_ref);
        }
    }
}

struct Slot {
    header: ObjHeader,
    payload: Box<dyn Trace>,
}

/// Statistics returned after a collection cycle.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct GcStats {
    pub marked: usize,
    pub swept: usize,
    pub live_after: usize,
}

/// Generational-ready, precise tri-color Mark-Sweep heap.
///
/// Phase 1 provides zero-`unsafe` precise Mark-Sweep collection with cycle
/// reclamation, `TypeInfo` descriptors, and write-barrier bookkeeping ready
/// for the Gen 0 copying nursery in Phase 3.
pub struct Heap {
    types: Vec<TypeInfo>,
    slots: Vec<Option<Slot>>,
    free_list: Vec<u32>,
    remembered_set: Vec<GcRef>,
    nursery: Vec<GcRef>,
    nursery_bytes: usize,
    nursery_limit: usize,
    live_count: usize,
    bytes_allocated: usize,
    next_gc_bytes: usize,
    total_collections: usize,
    minor_collections: usize,
    major_collections: usize,
    pub promotion_age: u8,
}

impl Default for Heap {
    fn default() -> Self {
        Self::new()
    }
}

impl Heap {
    pub fn new() -> Self {
        Self {
            types: Vec::new(),
            slots: Vec::new(),
            free_list: Vec::new(),
            remembered_set: Vec::new(),
            nursery: Vec::new(),
            nursery_bytes: 0,
            nursery_limit: 256 * 1024, // 256 KiB nursery threshold
            live_count: 0,
            bytes_allocated: 0,
            next_gc_bytes: 1024 * 1024, // 1 MiB initial major threshold
            total_collections: 0,
            minor_collections: 0,
            major_collections: 0,
            promotion_age: 2,
        }
    }

    pub fn register_type(&mut self, info: TypeInfo) -> u32 {
        let id = self.types.len() as u32;
        self.types.push(info);
        id
    }

    pub fn type_info(&self, type_id: u32) -> Option<&TypeInfo> {
        self.types.get(type_id as usize)
    }

    pub fn alloc<T: Trace>(&mut self, type_id: u32, payload: T) -> GcRef {
        let size = self
            .types
            .get(type_id as usize)
            .map(|t| t.payload_size)
            .unwrap_or_else(|| std::mem::size_of::<T>());
        let header = ObjHeader {
            type_id,
            color: Color::White,
            generation: 0,
            age: 0,
            remembered: false,
            size: size as u32,
        };
        let slot = Slot {
            header,
            payload: Box::new(payload),
        };
        let idx = if let Some(free) = self.free_list.pop() {
            self.slots[free as usize] = Some(slot);
            free
        } else {
            let i = self.slots.len() as u32;
            self.slots.push(Some(slot));
            i
        };
        let obj_bytes = size.max(16);
        self.live_count += 1;
        self.bytes_allocated += obj_bytes;
        self.nursery_bytes += obj_bytes;
        let gc_ref = GcRef(idx);
        self.nursery.push(gc_ref);
        gc_ref
    }

    pub fn should_collect(&self) -> bool {
        self.bytes_allocated >= self.next_gc_bytes
    }

    pub fn should_collect_minor(&self) -> bool {
        self.nursery_bytes >= self.nursery_limit
    }

    pub fn minor_collections(&self) -> usize {
        self.minor_collections
    }

    pub fn major_collections(&self) -> usize {
        self.major_collections
    }

    pub fn nursery_len(&self) -> usize {
        self.nursery.len()
    }

    pub fn set_nursery_limit(&mut self, bytes: usize) {
        self.nursery_limit = bytes;
    }

    pub fn get<T: 'static>(&self, r: GcRef) -> Option<&T> {
        let slot = self.slots.get(r.index())?.as_ref()?;
        (&*slot.payload as &dyn Any).downcast_ref::<T>()
    }

    pub fn get_mut<T: 'static>(&mut self, r: GcRef) -> Option<&mut T> {
        let slot = self.slots.get_mut(r.index())?.as_mut()?;
        (&mut *slot.payload as &mut dyn Any).downcast_mut::<T>()
    }

    pub fn header(&self, r: GcRef) -> Option<&ObjHeader> {
        self.slots.get(r.index())?.as_ref().map(|s| &s.header)
    }

    pub fn is_live(&self, r: GcRef) -> bool {
        self.slots.get(r.index()).and_then(|s| s.as_ref()).is_some()
    }

    pub fn live_count(&self) -> usize {
        self.live_count
    }

    pub fn bytes_allocated(&self) -> usize {
        self.bytes_allocated
    }

    pub fn total_collections(&self) -> usize {
        self.total_collections
    }

    pub fn remembered_len(&self) -> usize {
        self.remembered_set.len()
    }

    /// Generational write barrier: records an Old (Gen 1) -> Young (Gen 0) edge
    /// in the remembered set so future minor collections keep the young object alive.
    #[inline]
    pub fn write_barrier(&mut self, owner: GcRef, new_val: GcRef) {
        let is_young = self
            .slots
            .get(new_val.index())
            .and_then(|s| s.as_ref())
            .map(|s| s.header.generation == 0)
            .unwrap_or(false);
        if !is_young {
            return;
        }
        if let Some(Some(owner_slot)) = self.slots.get_mut(owner.index()) {
            if owner_slot.header.generation == 1 && !owner_slot.header.remembered {
                owner_slot.header.remembered = true;
                self.remembered_set.push(owner);
            }
        }
    }

    /// Runs a generational Minor GC touching only Gen 0 (Nursery) objects and
    /// Old -> Young edges from the remembered set.
    ///
    /// Survivors age by 1 and are promoted to Gen 1 when `age >= promotion_age`.
    /// Remembered Old objects that still reference a non-promoted Gen 0 child are
    /// retained in `remembered_set` for the next minor cycle.
    pub fn collect_minor(&mut self, roots: &[GcRef]) -> GcStats {
        let mut worklist = Vec::new();
        let mut discovered = Vec::new();

        // 1. Seed from young roots.
        for &root in roots {
            if let Some(Some(slot)) = self.slots.get_mut(root.index()) {
                if slot.header.generation == 0 && slot.header.color == Color::White {
                    slot.header.color = Color::Gray;
                    worklist.push(root);
                }
            }
        }

        // 2. Seed from young children of remembered Old objects.
        let prev_remembered = std::mem::take(&mut self.remembered_set);
        let mut old_young_edges: Vec<(GcRef, Vec<GcRef>)> = Vec::new();
        for old_ref in prev_remembered {
            discovered.clear();
            let valid = match self.slots.get(old_ref.index()).and_then(|s| s.as_ref()) {
                Some(slot) if slot.header.generation == 1 => {
                    let mut tracer = Tracer {
                        worklist: &mut discovered,
                    };
                    slot.payload.trace(&mut tracer);
                    true
                }
                _ => false,
            };
            if !valid {
                continue;
            }
            let mut young_children = Vec::new();
            for child in discovered.drain(..) {
                if let Some(Some(cslot)) = self.slots.get_mut(child.index()) {
                    if cslot.header.generation == 0 {
                        young_children.push(child);
                        if cslot.header.color == Color::White {
                            cslot.header.color = Color::Gray;
                            worklist.push(child);
                        }
                    }
                }
            }
            if !young_children.is_empty() {
                old_young_edges.push((old_ref, young_children));
            } else if let Some(Some(oslot)) = self.slots.get_mut(old_ref.index()) {
                oslot.header.remembered = false;
            }
        }

        // 3. Drain Gray worklist (only Gen 0 objects).
        let mut marked = 0usize;
        while let Some(cur) = worklist.pop() {
            discovered.clear();
            let skip = match self.slots.get(cur.index()).and_then(|s| s.as_ref()) {
                Some(slot) => {
                    if slot.header.generation != 0 || slot.header.color == Color::Black {
                        true
                    } else {
                        let mut tracer = Tracer {
                            worklist: &mut discovered,
                        };
                        slot.payload.trace(&mut tracer);
                        false
                    }
                }
                None => true,
            };
            if skip {
                continue;
            }
            if let Some(Some(slot)) = self.slots.get_mut(cur.index()) {
                slot.header.color = Color::Black;
                marked += 1;
            }
            for child in discovered.drain(..) {
                if let Some(Some(cslot)) = self.slots.get_mut(child.index()) {
                    if cslot.header.generation == 0 && cslot.header.color == Color::White {
                        cslot.header.color = Color::Gray;
                        worklist.push(child);
                    }
                }
            }
        }

        // 4. Sweep only the nursery list.
        let prev_nursery = std::mem::take(&mut self.nursery);
        let mut next_nursery = Vec::new();
        let mut next_nursery_bytes = 0usize;
        let mut swept = 0usize;
        let mut freed_bytes = 0usize;
        for r in prev_nursery {
            let idx = r.index();
            if let Some(slot) = self.slots.get_mut(idx).and_then(|e| e.as_mut()) {
                if slot.header.generation != 0 {
                    continue;
                }
                if slot.header.color == Color::White {
                    let sz = (slot.header.size as usize).max(16);
                    freed_bytes += sz;
                    self.slots[idx] = None;
                    self.free_list.push(idx as u32);
                    swept += 1;
                } else {
                    slot.header.color = Color::White;
                    slot.header.age = slot.header.age.saturating_add(1);
                    if slot.header.age >= self.promotion_age {
                        slot.header.generation = 1;
                    } else {
                        next_nursery.push(r);
                        next_nursery_bytes += (slot.header.size as usize).max(16);
                    }
                }
            }
        }

        // 5. Retain remembered Old objects that still point to unpromoted Gen 0 objects.
        for (old_ref, young_children) in old_young_edges {
            let still_has_young = young_children.iter().any(|c| {
                self.slots
                    .get(c.index())
                    .and_then(|s| s.as_ref())
                    .map(|s| s.header.generation == 0)
                    .unwrap_or(false)
            });
            if still_has_young {
                if let Some(Some(oslot)) = self.slots.get_mut(old_ref.index()) {
                    oslot.header.remembered = true;
                    self.remembered_set.push(old_ref);
                }
            } else if let Some(Some(oslot)) = self.slots.get_mut(old_ref.index()) {
                oslot.header.remembered = false;
            }
        }

        self.nursery = next_nursery;
        self.nursery_bytes = next_nursery_bytes;
        self.live_count -= swept;
        self.bytes_allocated = self.bytes_allocated.saturating_sub(freed_bytes);
        self.total_collections += 1;
        self.minor_collections += 1;

        GcStats {
            marked,
            swept,
            live_after: self.live_count,
        }
    }

    /// Runs a full precise tri-color Mark-Sweep collection starting from `roots`.
    pub fn collect(&mut self, roots: &[GcRef]) -> GcStats {
        let mut worklist = Vec::with_capacity(roots.len());

        // 1. Mark all root objects Gray.
        for &root in roots {
            if let Some(Some(slot)) = self.slots.get_mut(root.index()) {
                if slot.header.color == Color::White {
                    slot.header.color = Color::Gray;
                    worklist.push(root);
                }
            }
        }

        // 2. Drain Gray worklist: trace children and mark parent Black.
        let mut marked = 0usize;
        let mut discovered = Vec::new();
        while let Some(cur) = worklist.pop() {
            discovered.clear();
            let already_black = match self.slots.get(cur.index()).and_then(|s| s.as_ref()) {
                Some(slot) => {
                    if slot.header.color == Color::Black {
                        true
                    } else {
                        let mut tracer = Tracer {
                            worklist: &mut discovered,
                        };
                        slot.payload.trace(&mut tracer);
                        false
                    }
                }
                None => true,
            };
            if already_black {
                continue;
            }
            if let Some(Some(slot)) = self.slots.get_mut(cur.index()) {
                slot.header.color = Color::Black;
                marked += 1;
            }
            for child in discovered.drain(..) {
                if let Some(Some(cslot)) = self.slots.get_mut(child.index()) {
                    if cslot.header.color == Color::White {
                        cslot.header.color = Color::Gray;
                        worklist.push(child);
                    }
                }
            }
        }

        // 3. Sweep White slots into the free list; reset & age surviving Black slots.
        let mut swept = 0usize;
        let mut live_bytes = 0usize;
        for (idx, entry) in self.slots.iter_mut().enumerate() {
            if let Some(slot) = entry {
                if slot.header.color == Color::White {
                    *entry = None;
                    self.free_list.push(idx as u32);
                    swept += 1;
                } else {
                    slot.header.color = Color::White;
                    slot.header.remembered = false;
                    if slot.header.generation == 0 {
                        slot.header.age = slot.header.age.saturating_add(1);
                        if slot.header.age >= self.promotion_age {
                            slot.header.generation = 1;
                        }
                    }
                    live_bytes += (slot.header.size as usize).max(16);
                }
            }
        }

        self.remembered_set.clear();
        self.nursery.clear();
        self.nursery_bytes = 0;
        self.live_count -= swept;
        self.bytes_allocated = live_bytes;
        self.next_gc_bytes = (live_bytes * 2).max(1024 * 1024);
        self.total_collections += 1;
        self.major_collections += 1;

        GcStats {
            marked,
            swept,
            live_after: self.live_count,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    struct Node {
        value: i64,
        next: Option<GcRef>,
    }

    impl Trace for Node {
        fn trace(&self, tracer: &mut Tracer) {
            tracer.mark_opt(self.next);
        }
    }

    fn node_type(heap: &mut Heap) -> u32 {
        heap.register_type(TypeInfo {
            name: "Node".to_string(),
            payload_size: std::mem::size_of::<Node>(),
            kind: ObjKind::Object,
        })
    }

    #[test]
    fn collects_unreachable_objects_and_preserves_roots() {
        let mut heap = Heap::new();
        let tid = node_type(&mut heap);

        let a = heap.alloc(tid, Node { value: 1, next: None });
        let b = heap.alloc(tid, Node { value: 2, next: Some(a) });
        let _garbage = heap.alloc(tid, Node { value: 99, next: None });

        assert_eq!(heap.live_count(), 3);
        let stats = heap.collect(&[b]);
        assert_eq!(stats.marked, 2);
        assert_eq!(stats.swept, 1);
        assert_eq!(stats.live_after, 2);
        assert_eq!(heap.get::<Node>(a).unwrap().value, 1);
        assert_eq!(heap.get::<Node>(b).unwrap().value, 2);
        assert!(!heap.is_live(_garbage));
    }

    #[test]
    fn collects_reference_cycles() {
        let mut heap = Heap::new();
        let tid = node_type(&mut heap);

        let a = heap.alloc(tid, Node { value: 10, next: None });
        let b = heap.alloc(tid, Node { value: 20, next: Some(a) });
        heap.get_mut::<Node>(a).unwrap().next = Some(b);

        // Cycle is alive when rooted.
        let s1 = heap.collect(&[a]);
        assert_eq!(s1.marked, 2);
        assert_eq!(s1.swept, 0);

        // Once unrooted, the entire cycle is reclaimed.
        let s2 = heap.collect(&[]);
        assert_eq!(s2.marked, 0);
        assert_eq!(s2.swept, 2);
        assert_eq!(s2.live_after, 0);
    }

    #[test]
    fn promotes_survivors_and_records_write_barrier() {
        let mut heap = Heap::new();
        let tid = node_type(&mut heap);

        let old = heap.alloc(tid, Node { value: 1, next: None });
        assert_eq!(heap.header(old).unwrap().generation, 0);

        heap.collect(&[old]);
        assert_eq!(heap.header(old).unwrap().age, 1);
        assert_eq!(heap.header(old).unwrap().generation, 0);

        heap.collect(&[old]);
        assert_eq!(heap.header(old).unwrap().generation, 1);

        let young = heap.alloc(tid, Node { value: 2, next: None });
        assert_eq!(heap.header(young).unwrap().generation, 0);
        heap.get_mut::<Node>(old).unwrap().next = Some(young);
        heap.write_barrier(old, young);
        assert_eq!(heap.remembered_len(), 1);
        assert!(heap.header(old).unwrap().remembered);

        let stats = heap.collect(&[old]);
        assert_eq!(stats.marked, 2);
        assert_eq!(stats.swept, 0);
        assert_eq!(heap.remembered_len(), 0);
    }

    #[test]
    fn reuses_freed_slots() {
        let mut heap = Heap::new();
        let tid = node_type(&mut heap);

        let a = heap.alloc(tid, Node { value: 1, next: None });
        heap.collect(&[]);
        let b = heap.alloc(tid, Node { value: 2, next: None });
        assert_eq!(a, b);
        assert_eq!(heap.get::<Node>(b).unwrap().value, 2);
    }

    #[test]
    fn minor_gc_keeps_old_to_young_and_retains_remembered_set() {
        let mut heap = Heap::new();
        let tid = node_type(&mut heap);

        // Promote `old` to Gen 1.
        let old = heap.alloc(tid, Node { value: 100, next: None });
        heap.collect_minor(&[old]);
        heap.collect_minor(&[old]);
        assert_eq!(heap.header(old).unwrap().generation, 1);

        // Allocate a young object referenced only by `old` + a dead young object.
        let young = heap.alloc(tid, Node { value: 200, next: None });
        let _dead = heap.alloc(tid, Node { value: 999, next: None });
        heap.get_mut::<Node>(old).unwrap().next = Some(young);
        heap.write_barrier(old, young);

        // First minor GC: `young` survives (age 1, still Gen 0), `_dead` swept, `old` stays remembered.
        let s1 = heap.collect_minor(&[old]);
        assert_eq!(s1.swept, 1);
        assert!(heap.is_live(young));
        assert_eq!(heap.header(young).unwrap().generation, 0);
        assert_eq!(heap.remembered_len(), 1);

        // Second minor GC: `young` promoted to Gen 1, `old` cleared from remembered set.
        let s2 = heap.collect_minor(&[old]);
        assert_eq!(s2.swept, 0);
        assert_eq!(heap.header(young).unwrap().generation, 1);
        assert_eq!(heap.remembered_len(), 0);
        assert_eq!(heap.minor_collections(), 4);
    }
}
