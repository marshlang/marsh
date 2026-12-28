package main

import (
	"fmt"
	"os"

	"github.com/marshlang/marsh/internal/bytecode"
	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/compiler"
	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/lexer"
	"github.com/marshlang/marsh/internal/parser"
	"github.com/marshlang/marsh/internal/vm"
)

const usage = `Marsh - lightweight object-oriented programming language

Usage:
  marsh run <file.mr>     Compile and execute a Marsh program
  marsh check <file.mr>   Parse and typecheck a Marsh program
  marsh disasm <file.mr>  Compile and disassemble bytecode
  marsh version           Print the Marsh toolchain version
`

const version = "0.1.0-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}

	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "marsh %s\n", version)
		return 0
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return 0
	case "check", "disasm", "run":
		if len(args) < 2 {
			fmt.Fprintf(stderr, "error: missing input file for '%s'\n\n%s", args[0], usage)
			return 1
		}
		path := args[1]
		prog, ok := frontend(path, stderr)
		if !ok {
			return 1
		}
		if args[0] == "check" {
			fmt.Fprintf(stdout, "ok: %s\n", path)
			return 0
		}
		mod, err := compiler.Compile(prog)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		if args[0] == "disasm" {
			fmt.Fprint(stdout, bytecode.Disassemble(mod))
			return 0
		}
		machine := vm.New(mod)
		machine.Stdout = stdout
		machine.Stderr = stderr
		code, err := machine.Run()
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		return code
	default:
		fmt.Fprintf(stderr, "error: unknown command '%s'\n\n%s", args[0], usage)
		return 1
	}
}

func frontend(path string, stderr *os.File) (*ir.Program, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "error: cannot read '%s': %v\n", path, err)
		return nil, false
	}

	tokens, lexErrs := lexer.New(path, string(data)).Tokenize()
	if len(lexErrs) > 0 {
		for _, e := range lexErrs {
			fmt.Fprintln(stderr, e)
		}
		return nil, false
	}

	file, parseErrs := parser.New(path, tokens).ParseFile()
	if len(parseErrs) > 0 {
		for _, e := range parseErrs {
			fmt.Fprintln(stderr, e)
		}
		return nil, false
	}

	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) > 0 {
		for _, e := range checkErrs {
			fmt.Fprintln(stderr, e)
		}
		return nil, false
	}

	return prog, true
}
