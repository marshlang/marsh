# Marsh Language Design (v0.1 Draft)

## Overview
**Marsh** is a lightweight, statically typed, object-oriented programming language inspired by **C#** ergonomics, designed for:
- **Fast compilation** and snappy iteration on weak hardware.
- **Minimal boilerplate** without sacrificing readability.
- **Predictable, explicit error handling** carried over from **Zap**.
- **Simple, portable execution** via a Bytecode VM first, with a clean path to NativeAOT later.

## Goals & Non-Goals
### Goals
- Clean, C#-like syntax that feels lighter and less verbose than Go or Java.
- Fast edit-compile-run cycle via a standalone Bytecode VM written in Go.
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
- **Single inheritance** (`class Dog : Animal`) with explicit `abstract`, `virtual`, and `override` modifiers.
- **Multiple interfaces** (`class Dog : Animal, IPet, IDrawable`).
- **Properties** (e.g., `pub string Name { get; set; }`) to be formalized in the parser/typechecker spec.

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

## Architecture

Marsh is implemented in **Go** with a shared statically typed frontend and swappable backends:

```text
Source Code
    ↓
Lexer → Parser → AST → Typechecker → Typed IR
                                        ├── Backend 1 (v0.1): Bytecode VM
                                        └── Backend 2 (future): NativeAOT (C / QBE / Go)
```

### Design Invariants for Future NativeAOT
1. **Typed IR boundary**: Backends consume fully type-checked IR, never raw AST.
2. **No dynamic runtime surprises**: Static types, explicit `virtual`/`override`, and minimal/no runtime reflection keep native lowering straightforward.
3. **Explicit runtime/stdlib interface**: Primitive operations (I/O, strings, collections, filesystem, time) live behind a small native boundary shared conceptually between the VM and future AOT backends.

---

## Next Design Decisions
Before starting implementation, finalize:
1. Primitive types (`int`, `float`, `bool`, `string`, `void` — bit widths and aliases).
2. Default visibility when `pub`/`priv`/`prot` is omitted (e.g., `priv` by default).
3. Collections & literal syntax (`[1, 2, 3]`, maps, generics syntax like `List<T>`).
4. Module/import syntax and file layout.
5. `struct` / `record` value types for v0.1 vs v0.2.
