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
- The compiler and runtime toolchain are written in **Go**.

## Architecture Guidelines
- Maintain a clean shared frontend pipeline:
  `Source -> Lexer -> Parser -> AST -> Typechecker -> Typed IR`
- Initial backend: **Bytecode VM** for fast edit-compile-run cycles and zero external runtime dependencies.
- Future backend: **NativeAOT** (e.g., lowering Typed IR to C/QBE/Go) for standalone native binaries.
- Keep the **runtime/stdlib boundary** small and explicit (primitive native functions) so the Bytecode VM and future NativeAOT backend can share the same language semantics.
- Avoid unnecessary dynamic features (e.g., heavy runtime reflection, `eval`) that complicate AOT compilation or slow down compilation on low-end hardware.

## Coding Standards
- Write simple, idiomatic Go with minimal external dependencies.
- Prefer clarity, predictable performance, and fast compilation over clever abstractions.
- Run `go test ./...` before committing Go code changes once the Go module exists.
- Whenever the compiler/VM (`cmd/`, `internal/`) or standard library (`std/`) changes, keep the installed binary and stdlib in `PATH` up to date:
  `go build -o ~/.local/bin/marsh ./cmd/marsh && rm -rf ~/.local/bin/std && cp -r std ~/.local/bin/std`
