package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/marshlang/marsh/internal/bytecode"
	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/compiler"
	"github.com/marshlang/marsh/internal/diag"
	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/loader"
	"github.com/marshlang/marsh/internal/vm"
)

const usage = `Marsh - lightweight object-oriented programming language

Usage:
  marsh run <file.mr>     Compile and execute a Marsh program
  marsh test <file.mr>    Compile and run Test* functions in a Marsh file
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
	case "test":
		if len(args) < 2 {
			fmt.Fprintf(stderr, "error: missing input file for 'test'\n\n%s", usage)
			return 1
		}
		path := args[1]
		prog, ok := frontend(path, stderr)
		if !ok {
			return 1
		}
		mod, err := compiler.CompileNoMain(prog)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		return runTests(mod, stdout, stderr)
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
		if len(args) > 2 {
			machine.Args = args[2:]
		}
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

func runTests(mod *bytecode.Module, stdout, stderr *os.File) int {
	var testIndices []int
	for i, fn := range mod.Functions {
		if strings.HasPrefix(fn.Name, "Test") && fn.Arity == 0 && !strings.Contains(fn.Name, ".") {
			testIndices = append(testIndices, i)
		}
	}
	if len(testIndices) == 0 {
		fmt.Fprintln(stdout, "no Test* functions found")
		return 0
	}
	failed := 0
	for _, idx := range testIndices {
		name := mod.Functions[idx].Name
		machine := vm.New(mod)
		machine.Stdout = stdout
		machine.Stderr = stderr
		code, err := machine.RunFunc(idx)
		if err != nil {
			fmt.Fprintf(stderr, "FAIL %s: %v\n", name, err)
			failed++
			continue
		}
		if code != 0 {
			fmt.Fprintf(stderr, "FAIL %s (exit %d)\n", name, code)
			failed++
			continue
		}
		fmt.Fprintf(stdout, "PASS %s\n", name)
	}
	fmt.Fprintf(stdout, "%d passed, %d failed\n", len(testIndices)-failed, failed)
	if failed > 0 {
		return 1
	}
	return 0
}

func frontend(path string, stderr *os.File) (*ir.Program, bool) {
	file, err := loader.Load(path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, false
	}

	prog, checkErrs := checker.New().CheckFile(file)
	if len(checkErrs) > 0 {
		for _, e := range checkErrs {
			fmt.Fprintln(stderr, diag.Format(e.Span, "type error", e.Message))
		}
		return nil, false
	}

	return prog, true
}
