# AGENTS.md

Repository guidelines for **Marsh**.

## Language
- **Everything in this repository must be written in English**: source code, comments, identifiers, documentation, specs, error messages, tests, and commit messages.

## Git Commits
- Use **Conventional Commits with scope**: `<type>(<scope>): <summary>`
  - Examples:
    - `docs(agents): add repository guidelines`
    - `docs(design): add v0.1 language specification`
    - `feat(lexer): tokenize numeric literals and keywords`
    - `test(parser): cover class and interface declarations`
- Keep commits **atomic**: each commit represents one logical, self-contained change.
- Commit **continuously** as logical units of work are completed rather than batching unrelated changes together.

## Project Overview
- **Marsh** is a lightweight, fast-compiling, C#-inspired object-oriented programming language with explicit, Zap-style error handling.
- The compiler, bytecode VM, CLI, and LSP (`marshd`) toolchain are written in **Rust** (`rust/`).

## Architecture Guidelines
- Maintain a clean shared frontend pipeline:
  `Source -> Lexer -> Parser -> AST -> Typechecker -> Typed IR`
- Crates under `rust/crates/`:
  - `marsh-frontend` (lexer, AST, parser)
  - `marsh-core` (module loader with overlays, Typed IR, typechecker, generics)
  - `marsh-vm` (bytecode compiler, VM, `.mrb` codec, `--contained` bundler, crypto, regex, HTTP)
  - `marsh-cli` (`marsh` binary)
  - `marsh-lsp` (`marshd` LSP server)
- Initial backend: **Bytecode VM** for fast edit-compile-run cycles and zero external runtime dependencies.
- Future backend: **NativeAOT** (e.g., Cranelift) for standalone native binaries.
- Keep the **runtime/stdlib boundary** small and explicit (`system.*` primitive native functions) so the Bytecode VM and future NativeAOT backend can share the same language semantics.
- Avoid unnecessary dynamic features (e.g., heavy runtime reflection, `eval`) that complicate AOT compilation or slow down compilation on low-end hardware.

## Coding Standards
- Write simple, idiomatic Rust with minimal (ideally zero) external dependencies.
- Prefer clarity, predictable performance, and fast compilation over clever abstractions.
- Run `cargo test --manifest-path rust/Cargo.toml` before committing Rust code changes.
- Whenever the compiler/VM/LSP (`rust/`) or standard library (`std/`) changes, keep the installed binaries and stdlib in `PATH` up to date:
  `cargo build --release --manifest-path rust/Cargo.toml && cp rust/target/release/marsh ~/.local/bin/marsh.new && mv ~/.local/bin/marsh.new ~/.local/bin/marsh && cp rust/target/release/marshd ~/.local/bin/marshd.new && mv ~/.local/bin/marshd.new ~/.local/bin/marshd && rm -rf ~/.local/bin/std && cp -r std ~/.local/bin/std`
