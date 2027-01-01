# Marsh Language Design (v0.1)

## Overview
**Marsh** is a lightweight, statically typed, object-oriented programming language inspired by **C#** ergonomics, designed for:
- **Fast compilation** and snappy iteration on weak hardware.
- **Minimal boilerplate** without sacrificing readability.
- **Predictable, explicit error handling** carried over from **Zap**.
- **Simple, portable execution** via a Bytecode VM first, with a clean path to NativeAOT later.

## Goals & Non-Goals
### Goals
- Clean, C#-like syntax that feels lighter and less verbose than Go or Java.
- Fast edit-compile-run cycle via a standalone, zero-dependency Bytecode VM written in **Rust**.
- Static type system with straightforward lowering to Typed IR for future native backends.
- Small, cohesive runtime and standard library boundary.

### Non-Goals (for v0.1)
- Heavyweight JIT runtime or massive standard library.
- Complex metaprogramming, macros, or C++-style template gymnastics.
- Multiple class inheritance or deep runtime reflection.
- Exception unwinding (`try`/`catch`).

---

## Core Syntax

### Declarations & Type Inference
- Declarations follow C# order: **`Type name`**.
- Local type inference uses `var`.
- Control flow conditions do **not** require parentheses.

```csharp
int count = 10;
var name = "Marsh";

if count > 0 {
    println($"Hello, {name}!");
}
```

### Visibility Modifiers
Short, consistent visibility keywords:
- `pub` — public
- `priv` — private
- `prot` — protected

### Object-Oriented Programming
- **Classes** (`class`) with **primary constructors** to cut boilerplate.
- **Records** (`record`) with value equality and immutable (`readonly`) fields.
- **Readonly fields** (`readonly` / `static readonly`) checked at compile time.
- **Single inheritance** (`class Dog : Animal`) with explicit `abstract`, `virtual`, and `override` modifiers.
- **Multiple interfaces** (`class Dog : Animal, IPet, IDrawable`).
- **Properties** (e.g., `pub string Name { get; set; } = "";` and computed `pub string Label => ...;`).
- **Extension methods** (`pub List<T> Where<T>(this List<T> items, ...)`).
- **Expression-bodied functions & methods**, **default parameters**, and **named arguments**.
- **Exhaustive `match` expressions** (enums, `bool`, open types require `_`) with multi-patterns and `when` guards.
- **`foreach` destructuring** for maps (`foreach var (k, v) in map`) and tuples (`foreach var (a, b) in list`).
- **Closures** with mutable capture cells and **concurrency** via `spawn`, `Task<T>`, and MPMC `Chan<T>`.

```csharp
interface IReservable {
    int!CheckoutError Reserve(int requested);
}

class Inventory(pub int Available) : IReservable {
    pub int!CheckoutError Reserve(int requested) {
        if requested == 0 {
            fail CheckoutError.EmptyCart;
        }
        if requested > Available {
            fail CheckoutError.NotEnoughStock;
        }
        Available -= requested;
        return Available;
    }
}
```

### Error Handling (from Zap)
Marsh uses explicit error unions (`T!E`) with zero exception-unwinding overhead:
- `@error enum` declares an error type.
- Functions/methods that can fail return `T!E`.
- `fail ErrorValue;` returns an error.
- `?` propagates the error to the caller.
- `or err { ... }` handles an error inline.
- `or fallbackValue` supplies a default value on error.

```csharp
@error
enum CheckoutError {
    EmptyCart,
    NotEnoughStock,
}

class CheckoutService(priv IReservable inventory) {
    pub int!CheckoutError Run(int requested) {
        var remaining = inventory.Reserve(requested)?;
        println($"Order reserved. Left: {remaining}");
        return remaining;
    }
}

int main() {
    var service = new CheckoutService(new Inventory(8));

    var left = service.Run(3) or err {
        if err == CheckoutError.EmptyCart {
            eprintln("Add at least one item.");
        } else {
            eprintln("Not enough stock.");
        }
        return 1;
    };

    var safeLeft = service.Run(99) or 0;
    return 0;
}
```

---

## Type System (v0.1)

### Primitive Types
- `int` — 64-bit signed integer (default type for integer literals)
- `float` — 64-bit IEEE-754 floating-point number (default type for float literals)
- `bool` — boolean (`true` / `false`)
- `char` — Unicode code point (single-quoted literal, e.g. `'a'`)
- `string` — immutable UTF-8 string (double-quoted `"..."` or interpolated `$"..."`)
- `void` — absence of a return value

Fixed-width numeric types (`i8`..`i64`, `u8`..`u64`, `f32`, `f64`) are deferred to v0.2.

### Nullability
- Types are **non-nullable by default**.
- Nullable types are written as `T?` (e.g., `string? name = null;`).
- `T?` is distinct from error unions `T!E`.

### Default Visibility
- When omitted, the default visibility is **`priv`** for class members (fields, properties, methods) and module-level declarations.
- Exported APIs must be explicitly marked `pub`; subclass-accessible members use `prot`.

### Collections, Literals & Generics
- Lists: `List<T>` with literal syntax `[1, 2, 3]`.
- Maps: `Map<K, V>` with literal syntax `{"a": 1, "b": 2}`.
- Indexing uses bracket notation (`items[0]`, `map["key"]`).
- Generics use angle brackets `<T>` on classes, interfaces, and functions (e.g., `class Box<T>`, `T First<T>(List<T> items)`).
- v0.1 keeps generics simple (no variance annotations or complex constraint hierarchies).

### Value Types (`record`)
- v0.1 includes **`record`** (immutable `readonly` fields, value-based equality) alongside `class`, `interface`, `enum`, and `@error enum`.
- Stack-allocated `struct` value types are deferred to **v0.2**.

---

## Modules, Files & Imports
- Source file extension: **`.mr`**.
- **One `.mr` file = one module**; module paths are derived from file paths (no mandatory package header for single-file scripts).
- Imports use C#-style module paths with the **`use`** keyword (and optional alias `as`):
  ```csharp
  use System;
  use System.Console;
  use System.IO;
  use math.vec as vec;
  ```
- `pub` declarations are exported from a module; `priv` (the default) stays private to its defining `.mr` file.
- Standard library modules under `std/System/` are written in Marsh wherever possible, with thin OS/runtime primitives bound via `@native("system.*")` + `extern` static methods.
- Cyclic module imports are **disallowed** to guarantee fast, predictable compilation.

---

## Architecture

Marsh is implemented in **Rust** with zero external dependencies, a shared statically typed frontend, and swappable backends:

```text
Source Code
    ↓
Lexer → Parser → AST → Typechecker → Typed IR
                                        ├── Backend 1 (v0.1): Bytecode VM (.mrb / --contained)
                                        └── Backend 2 (future): NativeAOT (Cranelift)
```

Workspace layout:
- `crates/marsh-frontend` — lexer, AST, parser, shared formatter (`marsh fmt` / LSP)
- `crates/marsh-core` — module loader with in-memory overlays, Typed IR, typechecker, generics
- `crates/marsh-vm` — bytecode compiler, VM (with line-numbered stack traces), `.mrb` codec, `--contained` bundler (`MARSHBND`), pure-Rust crypto/regex/HTTP
- `crates/marsh-cli` — `marsh` CLI binary (`new`, `run`, `build`, `check`, `test`, `fmt`, `disasm`, `version`)
- `crates/marsh-lsp` — `marshd` LSP server (diagnostics, unused warnings, overlays, semantic tokens, hover, goto-def, signatureHelp, completion snippets, references, rename, documentSymbol, formatting)

### Design Invariants for Future NativeAOT
1. **Typed IR boundary**: Backends consume fully type-checked IR, never raw AST.
2. **No dynamic runtime surprises**: Static types, explicit `virtual`/`override`, and minimal/no runtime reflection keep native lowering straightforward.
3. **Explicit runtime/stdlib interface**: Primitive operations (I/O, strings, collections, filesystem, time) live behind a small native boundary shared conceptually between the VM and future AOT backends.

---

## v0.1 Implementation Milestones
1. **Project setup**: Go module (`go.mod`) and CLI skeleton (`marsh run`, `marsh check`, `marsh disasm`).
2. **Lexer & Tokens**: keywords (`pub`, `priv`, `prot`, `class`, `interface`, `enum`, `fail`, `or`, `var`, `if`, `else`, `while`, `for`, `foreach`, `in`, `match`, `return`, `use`, `as`, `new`, `abstract`, `virtual`, `override`), literals, string interpolation, operators (`!`, `?`, `??`, `++`, `--`, `=>`).
3. **Parser & AST**: declarations, primary constructors, classes, interfaces, enums, `@error enum`, statements, expressions, error handling (`fail`, `?`, `or`).
4. **Typechecker & Typed IR**: type inference (`var`), visibility checks, single inheritance & interface conformance, nullability, `T!E` error union checks, cycle detection.
5. **Bytecode Compiler & VM**: stack/register bytecode format, closures/methods/vtable dispatch, explicit error propagation, runtime stack traces.
6. **Minimal Stdlib**: `std.io` (`print`, `println`, `eprintln`), `std.string`, and basic `List<T>` / `Map<K, V>` primitives.
