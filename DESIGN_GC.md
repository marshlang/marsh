# Marsh Garbage Collector Design (v0.2+)

## Motivation

The v0.1 bytecode VM represents heap values using `Arc<Mutex<...>>`. While simple and thread-safe for early prototyping, it has two long-term limitations:

1. **Reference cycles leak memory** (e.g., doubly-linked lists, graphs, or closures capturing objects that reference the closure).
2. **Per-object atomic refcounting and mutex locking** add significant overhead and do not map cleanly to the future **Cranelift NativeAOT** backend.

This document specifies a **generational, precise, tracing GC** housed in a dedicated zero-dependency crate (`crates/marsh-gc`) that serves **both** the Bytecode VM and future NativeAOT binaries.

---

## Architecture Overview

The collector uses a classic two-generation design (similar to .NET CLR and OCaml):

- **Gen 0 — Nursery (Copying, bump-pointer allocation)**: 2–4 MB contiguous arena. Most objects die young. Allocation is a pointer bump plus a bounds check (no `malloc` or locks).
- **Gen 1 — Old Space (Tri-color Mark-Sweep)**: Survivors promoted from Gen 0 (e.g., after surviving 2 minor collections) move to Old Space. Collected by Major GC without moving large graphs unnecessarily.
- **Large Object Space (LOS)**: Objects larger than 32 KB bypass the nursery and are allocated directly and tracked for Major GC.

```mermaid
flowchart LR
    Alloc["Alloc (bump pointer)"] --> Gen0["Gen 0: Nursery (2-4 MB)"]
    Gen0 -->|"Minor GC (copy survivors)"| Gen1["Gen 1: Old Space (Mark-Sweep)"]
    Alloc -->|"> 32 KB"| LOS["Large Object Space (direct alloc)"]
    Gen1 -->|"Major GC (tri-color mark-sweep)"| Gen1
    LOS -->|"Major GC"| LOS
```

---

## Object Header

Every GC-managed object starts with the same header in both VM and AOT modes:

```rust
#[repr(C)]
pub struct ObjHeader {
    /// Index into the static TypeInfo descriptor table.
    pub type_id: u32,
    /// Bit flags: color (White/Gray/Black), generation (0/1), forwarded, pinned, remembered.
    pub flags: u8,
    /// Number of Minor GCs survived (promotion threshold: e.g., age >= 2).
    pub age: u8,
    pub reserved: u16,
    /// Total aligned size in bytes (multiple of 8).
    pub size: u32,
}
```

When a Minor GC copies a young object (`flags & FORWARDED != 0`), its forwarding pointer is stored in the first word of the old payload slot.

---

## Precise Type Scanning (`TypeInfo`)

To avoid conservative pointer guessing, the compiler emits a static `TypeInfo` descriptor for each class, record, and runtime container:

```rust
pub enum ObjKind {
    Object,
    List,
    Map,
    Closure,
    Chan,
    Task,
    String,
}

pub struct TypeInfo {
    pub name: &'static str,
    pub payload_size: usize,
    /// Byte offsets of fields that hold GC references (primitives are skipped).
    pub ptr_offsets: &'static [u32],
    pub kind: ObjKind,
}
```

Both the Bytecode VM (from `ClassInfo`) and Cranelift NativeAOT (as `.rodata` tables) produce the same `TypeInfo` metadata.

---

## Roots & Safepoints

Collection runs **only at safepoints**:

- **Bytecode VM**: between instructions on allocation, `Call`, and loop back-edges. Roots are:
  - operand stack (`stack`),
  - active frame locals (`frames[..].locals`),
  - static fields (`statics`).
- **Cranelift NativeAOT**:
  - Initially: an explicit **shadow stack** (linked list of frame root arrays on the C stack) — portable across Linux, Windows, and macOS with simple debugging.
  - Later (v0.3+): native **Cranelift stack maps** for zero call-site overhead.

---

## Write Barrier & Remembered Set

Because a Minor GC only scans Gen 0, an Old Space object mutating to reference a Nursery object must be recorded:

```rust
#[inline(always)]
pub fn write_barrier(&mut self, owner: GcRef, new_val: GcRef) {
    if owner.is_old() && new_val.is_young() && !owner.is_remembered() {
        owner.set_remembered();
        self.remembered_set.push(owner);
    }
}
```

In the Bytecode VM, this barrier is called only on `SetField`, `SetIndex`, `SetCell`, and `Map.Set`. In AOT code, it compiles to a compact bit test predicted not-taken.

---

## Concurrency (`spawn` / `Task<T>` / `Chan<T>`)

- **Thread-Local Allocation Buffers (TLABs)**: each spawned thread grabs a chunk (e.g., 256 KB) from the Nursery, keeping allocation lock-free on the fast path.
- **Stop-The-World (STW) safepoints (Phase 3)**: when a collection is requested, an atomic `safepoint_requested` flag brings active threads to their next safepoint, collects, and resumes.
- **Future (v0.3+)**: incremental/concurrent tri-color marking (SATB write barrier) on Gen 1 to keep pause times minimal.

---

## Implementation Phases

1. **Phase 1 — `crates/marsh-gc` Mark-Sweep**:
   - Define `GcRef`, `ObjHeader`, `TypeInfo`, and `Heap`.
   - Implement precise tri-color Mark-Sweep that collects reference cycles cleanly.
   - Add unit tests verifying cycle collection and root preservation.
2. **Phase 2 — Bytecode VM integration**:
   - Replace `Arc<Mutex<ObjectVal/List/Map/Cell>>` in single-threaded execution paths with `GcRef` managed by `marsh-gc`.
   - Add VM integration tests for cyclic object graphs and memory reclamation.
3. **Phase 3 — Generational Nursery + Write Barrier**:
   - Add bump-pointer Gen 0 Nursery, `age`-based promotion to Gen 1, and `remembered_set` write barriers.
4. **Phase 4 — Multi-threaded TLABs & STW Safepoints**:
   - Integrate `spawn` / `Task<T>` / `Chan<T>` with per-thread TLABs and cooperative safepoints.
5. **Phase 5 — Cranelift NativeAOT Runtime ABI**:
   - Export `extern "C"` entry points (`marsh_gc_alloc`, `marsh_gc_write_barrier`, `marsh_gc_collect`) so `marsh-cranelift` links directly against `marsh-gc`.
