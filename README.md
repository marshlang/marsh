# marsh

This language was created solely because I felt the need for a lightweight alternative to C#; you likely don’t need it. It is based entirely on my own personal opinion and does not take any criticism into account.

The code will likely be terrible, as it is not being created with human-led development in mind.

If you genuinely like the concept of the language and want to use it, feel free to do so, but keep in mind that it’s primarily created by AI and may contain bugs.

## Quick Start

```bash
marsh new myapp
cd myapp
marsh run
```

## CLI Commands

| Command | Description |
|---|---|
| `marsh new <name>` | Scaffold a new project with `marsh.toml` and `src/main.mr` |
| `marsh run [file\|dir]` | Compile and run a file or `marsh.toml` project |
| `marsh check <file>` | Lex, parse, and typecheck without running |
| `marsh build [file] [--contained] [-o out]` | Compile to `.mrb` bytecode or a self-contained executable |
| `marsh test [file\|dir] [--filter <text>] [-v] [--fail-fast]` | Run `@test` functions in `src/` and `tests/` (`*_test.mr`) |
| `marsh fmt [-w] <file>` | Format Marsh source code (`-w` writes in place) |
| `marsh disasm <file>` | Print compiled VM bytecode |

## Language Cheat Sheet

### Imports (C#-style `System.*`)

```marsh
use System;                  // Imports all direct modules in std/System/
use System.Console;          // Console.Write, WriteLine, Error, ErrorLine, ReadLine
use System.IO;               // File, Path, IoError
use System.Environment;      // Environment.Args, Get, Exit, NowMs, Sleep, RandInt
use System.Convert;          // Convert.ToInt, ToFloat, ToString, Len, ParseError
use System.DateTime;         // DateTime.NowUnixMs, UtcNow, FromUnixMs
use System.Math;             // Math.Abs, Min, Max, Clamp, Pow, Sum, Avg, Gcd, Lcm, IsPrime
use System.Text;             // Text, StringBuilder
use System.Text.Json;        // ParseJson, StringifyJson, JsonValue, JsonError
use System.Collections;      // Where, Select, Reduce, Any, All, Count, Take, Skip, Find, Distinct
use System.Testing;          // Assert.*
use math.vec as vec;         // Local module import with optional alias
```

### Errors (`T!E`, `fail`, `?`, `or err`)

```marsh
@error
enum CheckoutError { EmptyCart, NotEnoughStock }

int!CheckoutError Reserve(int count) {
    if count == 0 {
        fail CheckoutError.EmptyCart;
    }
    return count;
}

int!CheckoutError Run(int count) {
    var left = Reserve(count)?;
    return left;
}

var value = Run(3) or err {
    Console.ErrorLine($"failed: {err}");
    return 1;
};
var fallback = Run(0) or 0;
```

### Classes, Records, Properties, Methods

```marsh
interface IPrintable {
    string Format();
}

class User(pub string Name) : IPrintable {
    pub readonly string Id = "u-0";
    pub int Age { get; priv set; } = 0;
    pub string Label => $"{Name} ({Age})";
    pub static int Created = 0;

    pub string Format() => Label;
}

record Point(int X, int Y); // record fields are immutable (readonly) and compare by value
```

### Control Flow, Pattern Matching, Null Safety

```marsh
var label = match score {
    0 => "zero",
    1, 2 => "small",
    _ when score > 10 => "large",
    _ => "medium",
};

if obj is User u {
    Console.WriteLine(u.Name);
}

var name = user?.Name ?? "anonymous";
```

### Loops, Ranges, Slicing, Tuples, Strings

```marsh
foreach var i in 0..5 { }
foreach var item in items[1..-1] { }
foreach var (k, v) in scores { }
foreach var (id, name) in pairs { }

(int, string) pair = (1, "ok");
var (code, msg) = pair;

var raw = """
multiline raw string
""";
```

### Functions, Lambdas, Defer, Concurrency

```marsh
int Add(int a, int b = 1) => a + b;
var sum = Add(b: 4, a: 2);

defer Console.WriteLine("runs LIFO on return/fail/?");

var ch = new Chan<int>();
var t = spawn {
    ch.Send(42);
    ch.Close();
    return 0;
};
foreach var v in ch {
    Console.WriteLine(v);
}
t.Await();
```

### Native Bindings (`@native` + `extern`)

```marsh
pub class Console {
    @native("system.console.writeLine")
    pub static extern void WriteLine(any value);
}
```

## Testing (`marsh test`)

```marsh
use System.Testing;
use System.Text.Json;

@test("round-trips JSON cleanly")
void!JsonError RoundTrip() {
    var doc = ParseJson("[1,2,3]")?;
    Assert.Eq(doc.At(1)?.AsInt() ?? 0, 2);
}

@skip("not implemented yet")
@test
void PendingCase() { }
```

## Installing & Zed LSP (`marshd`)

Build and install the compiler, LSP server, and standard library to `~/.local/bin`:

```bash
cargo build --release
cp target/release/marsh ~/.local/bin/marsh.new && mv ~/.local/bin/marsh.new ~/.local/bin/marsh
cp target/release/marshd ~/.local/bin/marshd.new && mv ~/.local/bin/marshd.new ~/.local/bin/marshd
rm -rf ~/.local/bin/std && cp -r std ~/.local/bin/std
```

The Zed extension lives in `editors/zed/` and automatically launches `marshd` from `PATH`.
It provides diagnostics, warnings (unused variables/imports), in-memory multi-file overlays, semantic token highlighting, completion (with snippets, `use System.*`, and `.`/`?.`), hover, signature help, go-to-definition (including `use` targets and cross-file symbols), references, rename, document symbols, and formatting.

Enable automatic signature help in Zed (`~/.config/zed/settings.json`):

```json
{
  "auto_signature_help": true,
  "show_signature_help_after_edits": true
}
```
