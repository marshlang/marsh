package main

import (
	"fmt"
	"os"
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
	case "run", "check", "disasm":
		if len(args) < 2 {
			fmt.Fprintf(stderr, "error: missing input file for '%s'\n\n%s", args[0], usage)
			return 1
		}
		fmt.Fprintf(stderr, "error: command '%s' is not implemented yet\n", args[0])
		return 1
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "error: unknown command '%s'\n\n%s", args[0], usage)
		return 1
	}
}
