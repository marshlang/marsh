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
    live_count: usize,
    bytes_allocated: usize,
    next_gc_bytes: usize,
    total_collections: usize,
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
            live_count: 0,
            bytes_allocated: 0,
            next_gc_bytes: 1024 * 1024, // 1 MiB initial threshold
            total_collections: 0,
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
        self.live_count += 1;
        self.bytes_allocated += size.max(16);
        GcRef(idx)
    }

    pub fn should_collect(&self) -> bool {
        self.bytes_allocated >= self.next_gc_bytes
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
        self.live_count -= swept;
        self.bytes_allocated = live_bytes;
        self.next_gc_bytes = (live_bytes * 2).max(1024 * 1024);
        self.total_collections += 1;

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
}
