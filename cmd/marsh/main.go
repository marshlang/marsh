package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marshlang/marsh/internal/aot"
	"github.com/marshlang/marsh/internal/bytecode"
	"github.com/marshlang/marsh/internal/checker"
	"github.com/marshlang/marsh/internal/compiler"
	"github.com/marshlang/marsh/internal/diag"
	"github.com/marshlang/marsh/internal/fmtmr"
	"github.com/marshlang/marsh/internal/ir"
	"github.com/marshlang/marsh/internal/loader"
	"github.com/marshlang/marsh/internal/project"
	"github.com/marshlang/marsh/internal/vm"
)

const usage = `Marsh - lightweight object-oriented programming language

Usage:
  marsh new <name>               Create a new Marsh project with marsh.toml
  marsh run [file.mr|.mrb]       Execute a project or Marsh file/bytecode
  marsh build [file.mr] [--native|--emit-go|--emit-c] [-o out]
                                 Compile to .mrb bytecode, native binary (Go AOT), Go, or C99
  marsh test [file|dir]          Run @test functions in src/ and tests/
  marsh check [file.mr]          Parse and typecheck a project or file
  marsh fmt [-w] <file.mr>       Format a Marsh source file
  marsh disasm <file.mr|.mrb>    Disassemble bytecode
  marsh version                  Print the Marsh toolchain version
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
		return cmdTest(args[1:], stdout, stderr)
	case "new":
		if len(args) < 2 {
			fmt.Fprintf(stderr, "error: missing project name for 'new'\n\n%s", usage)
			return 1
		}
		if err := project.Scaffold(args[1]); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "created project: %s\n", args[1])
		return 0
	case "fmt":
		writeBack := false
		idx := 1
		if len(args) > 1 && args[1] == "-w" {
			writeBack = true
			idx = 2
		}
		if len(args) <= idx {
			fmt.Fprintf(stderr, "error: missing input file for 'fmt'\n\n%s", usage)
			return 1
		}
		path := args[idx]
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(stderr, "error: cannot read '%s': %v\n", path, err)
			return 1
		}
		formatted := fmtmr.Format(string(data))
		if writeBack {
			if err := os.WriteFile(path, []byte(formatted), 0o644); err != nil {
				fmt.Fprintf(stderr, "error: cannot write '%s': %v\n", path, err)
				return 1
			}
			return 0
		}
		fmt.Fprint(stdout, formatted)
		return 0
	case "build":
		var path, outPath string
		native := false
		emitGo := false
		emitC := false
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--native":
				native = true
			case "--emit-go":
				emitGo = true
			case "--emit-c":
				emitC = true
			case "-o":
				if i+1 < len(args) {
					i++
					outPath = args[i]
				}
			default:
				if path == "" {
					path = args[i]
				}
			}
		}
		if path == "" {
			cfg, err := project.Load(".")
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
			path = cfg.Entry
			if outPath == "" {
				outPath = cfg.Out
			}
		}
		if outPath == "" {
			base := strings.TrimSuffix(path, filepath.Ext(path))
			if native {
				outPath = base
			} else if emitGo {
				outPath = base + ".go"
			} else if emitC {
				outPath = base + ".c"
			} else {
				outPath = base + ".mrb"
			}
		}
		prog, ok := frontend(path, stderr)
		if !ok {
			return 1
		}
		if dir := filepath.Dir(outPath); dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(stderr, "error: cannot create directory '%s': %v\n", dir, err)
				return 1
			}
		}
		if emitGo {
			goSrc, err := aot.GenerateGo(prog)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
			if err := os.WriteFile(outPath, []byte(goSrc), 0o644); err != nil {
				fmt.Fprintf(stderr, "error: cannot write '%s': %v\n", outPath, err)
				return 1
			}
			fmt.Fprintf(stdout, "emitted: %s\n", outPath)
			return 0
		}
		if emitC {
			cSrc, err := aot.GenerateC(prog)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
			if err := os.WriteFile(outPath, []byte(cSrc), 0o644); err != nil {
				fmt.Fprintf(stderr, "error: cannot write '%s': %v\n", outPath, err)
				return 1
			}
			fmt.Fprintf(stdout, "emitted: %s\n", outPath)
			return 0
		}
		if native {
			if err := aot.BuildNativeGo(prog, outPath); err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "built native: %s\n", outPath)
			return 0
		}
		mod, err := compiler.Compile(prog)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		data, err := bytecode.Encode(mod)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		if err := os.WriteFile(outPath, data, 0o644); err != nil {
			fmt.Fprintf(stderr, "error: cannot write '%s': %v\n", outPath, err)
			return 1
		}
		fmt.Fprintf(stdout, "built: %s\n", outPath)
		return 0
	case "check", "disasm", "run":
		var path string
		extraArgsStart := 2
		if len(args) < 2 {
			if args[0] == "disasm" {
				fmt.Fprintf(stderr, "error: missing input file for '%s'\n\n%s", args[0], usage)
				return 1
			}
			cfg, err := project.Load(".")
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
			path = cfg.Entry
			extraArgsStart = 1
		} else {
			path = args[1]
		}
		var mod *bytecode.Module
		if args[0] != "check" && strings.HasSuffix(path, ".mrb") {
			data, err := os.ReadFile(path)
			if err != nil {
				fmt.Fprintf(stderr, "error: cannot read '%s': %v\n", path, err)
				return 1
			}
			mod, err = bytecode.Decode(data)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
		} else {
			prog, ok := frontend(path, stderr)
			if !ok {
				return 1
			}
			if args[0] == "check" {
				fmt.Fprintf(stdout, "ok: %s\n", path)
				return 0
			}
			var err error
			mod, err = compiler.Compile(prog)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
		}
		if args[0] == "disasm" {
			fmt.Fprint(stdout, bytecode.Disassemble(mod))
			return 0
		}
		machine := vm.New(mod)
		machine.Stdout = stdout
		machine.Stderr = stderr
		if len(args) > extraArgsStart {
			machine.Args = args[extraArgsStart:]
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

type testOpts struct {
	filter   string
	verbose  bool
	failFast bool
	targets  []string
}

func parseTestArgs(args []string) testOpts {
	var opts testOpts
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-v", "--verbose":
			opts.verbose = true
		case "--fail-fast":
			opts.failFast = true
		case "--filter", "-run":
			if i+1 < len(args) {
				i++
				opts.filter = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--filter=") {
				opts.filter = strings.TrimPrefix(args[i], "--filter=")
			} else {
				opts.targets = append(opts.targets, args[i])
			}
		}
	}
	return opts
}

func discoverTestFiles(targets []string) ([]string, error) {
	var files []string
	walkDir := func(root string) {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), "_test.mr") {
				files = append(files, p)
			}
			return nil
		})
	}
	if len(targets) == 0 {
		if _, err := project.Load("."); err != nil {
			return nil, err
		}
		for _, dir := range []string{"src", "tests"} {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				walkDir(dir)
			}
		}
		return files, nil
	}
	for _, t := range targets {
		info, err := os.Stat(t)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			walkDir(t)
		} else {
			files = append(files, t)
		}
	}
	return files, nil
}

func cmdTest(args []string, stdout, stderr *os.File) int {
	opts := parseTestArgs(args)
	files, err := discoverTestFiles(opts.targets)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if len(files) == 0 {
		fmt.Fprintln(stdout, "no *_test.mr files found")
		return 0
	}

	totalStart := time.Now()
	totalPassed, totalFailed, totalSkipped := 0, 0, 0
	stopped := false

	for _, path := range files {
		if stopped {
			break
		}
		prog, ok := frontend(path, stderr)
		if !ok {
			totalFailed++
			if opts.failFast {
				break
			}
			continue
		}
		mod, err := compiler.CompileNoMain(prog)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			totalFailed++
			if opts.failFast {
				break
			}
			continue
		}
		p, f, sk, stop := runTests(path, mod, opts, stdout, stderr)
		totalPassed += p
		totalFailed += f
		totalSkipped += sk
		stopped = stop
	}

	elapsed := time.Since(totalStart)
	fmt.Fprintf(stdout, "\nSummary: %d passed, %d failed, %d skipped (%.1fms)\n",
		totalPassed, totalFailed, totalSkipped, float64(elapsed.Microseconds())/1000.0)
	if totalFailed > 0 {
		return 1
	}
	return 0
}

func runTests(filePath string, mod *bytecode.Module, opts testOpts, stdout, stderr *os.File) (passed, failed, skipped int, stop bool) {
	var testIndices []int
	for i, fn := range mod.Functions {
		if fn.Arity != 0 || strings.Contains(fn.Name, ".") {
			continue
		}
		if fn.IsTest || strings.HasPrefix(fn.Name, "Test") {
			display := fn.Name
			if fn.TestName != "" {
				display = fn.Name + " (" + fn.TestName + ")"
			}
			if opts.filter != "" && !strings.Contains(strings.ToLower(display), strings.ToLower(opts.filter)) {
				continue
			}
			testIndices = append(testIndices, i)
		}
	}
	if len(testIndices) == 0 {
		return 0, 0, 0, false
	}

	fmt.Fprintln(stdout, filePath)
	for _, idx := range testIndices {
		fn := mod.Functions[idx]
		label := fn.Name
		if fn.TestName != "" {
			label = fn.TestName
		}
		if fn.IsSkip {
			reason := ""
			if fn.SkipReason != "" {
				reason = " (" + fn.SkipReason + ")"
			}
			fmt.Fprintf(stdout, "  SKIP %s%s\n", label, reason)
			skipped++
			continue
		}

		var outBuf, errBuf bytes.Buffer
		start := time.Now()
		machine := vm.New(mod)
		machine.Stdout = &outBuf
		machine.Stderr = &errBuf
		code, err := machine.RunFunc(idx)
		ms := float64(time.Since(start).Microseconds()) / 1000.0

		if err != nil || code != 0 {
			failed++
			fmt.Fprintf(stdout, "  FAIL %s (%.1fms)\n", label, ms)
			if err != nil {
				fmt.Fprintf(stderr, "       %v\n", err)
			}
			for _, line := range strings.Split(strings.TrimSpace(errBuf.String()), "\n") {
				if line != "" {
					fmt.Fprintf(stderr, "       %s\n", line)
				}
			}
			for _, line := range strings.Split(strings.TrimSpace(outBuf.String()), "\n") {
				if line != "" {
					fmt.Fprintf(stdout, "       [stdout] %s\n", line)
				}
			}
			if opts.failFast {
				return passed, failed, skipped, true
			}
			continue
		}

		passed++
		fmt.Fprintf(stdout, "  PASS %s (%.1fms)\n", label, ms)
		if opts.verbose {
			for _, line := range strings.Split(strings.TrimSpace(outBuf.String()), "\n") {
				if line != "" {
					fmt.Fprintf(stdout, "       %s\n", line)
				}
			}
		}
	}
	return passed, failed, skipped, false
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
