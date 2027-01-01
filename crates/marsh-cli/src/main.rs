use std::fs;
use std::io::{self, Write};
use std::path::{Path, PathBuf};
use std::process::ExitCode;
use std::time::Instant;

use marsh_core::{load_file, Checker};
use marsh_vm::{bundle, compile, decode, encode, Module, Vm};

const VERSION: &str = "0.1.0-rs";

const USAGE: &str = "\
Marsh - lightweight object-oriented programming language (Rust toolchain)

Usage:
  marsh new <name>               Create a new Marsh project with marsh.toml
  marsh run <file.mr|file.mrb>   Run a Marsh source or compiled .mrb file
  marsh build [file.mr] [flags]  Compile to .mrb bytecode (-o <out>, --contained)
  marsh check <file.mr>          Parse and typecheck a Marsh file
  marsh test [file|dir] [flags]  Run @test functions (--filter, -v, --fail-fast)
  marsh fmt [-w] <file.mr>       Format a Marsh source file
  marsh disasm <file.mr|.mrb>    Disassemble compiled bytecode
  marsh version                  Print the Marsh toolchain version
";

fn run_module(mod_: Module) -> ExitCode {
    let mut vm = Vm::new(mod_);
    match vm.run() {
        Ok(code) => {
            let _ = io::stdout().write_all(&vm.stdout);
            let _ = io::stderr().write_all(&vm.stderr);
            ExitCode::from((code & 0xff) as u8)
        }
        Err(e) => {
            let _ = io::stdout().write_all(&vm.stdout);
            let _ = io::stderr().write_all(&vm.stderr);
            eprintln!("{}", e);
            ExitCode::from(1)
        }
    }
}

fn load_module(path: &Path) -> Result<Module, String> {
    if path.extension().and_then(|e| e.to_str()) == Some("mrb") {
        let data = fs::read(path)
            .map_err(|e| format!("error: cannot read '{}': {}", path.display(), e))?;
        decode(&data)
    } else {
        let prog = frontend(path)?;
        compile(&prog)
    }
}

fn main() -> ExitCode {
    if let Ok(exe) = std::env::current_exe() {
        match bundle::read_embedded(&exe) {
            Ok(Some(data)) => {
                let mod_ = match decode(&data) {
                    Ok(m) => m,
                    Err(e) => {
                        eprintln!("{}", e);
                        return ExitCode::from(1);
                    }
                };
                return run_module(mod_);
            }
            Ok(None) => {}
            Err(e) => {
                eprintln!("{}", e);
                return ExitCode::from(1);
            }
        }
    }

    let args: Vec<String> = std::env::args().skip(1).collect();
    if args.is_empty() {
        eprint!("{}", USAGE);
        return ExitCode::from(1);
    }
    match args[0].as_str() {
        "version" | "--version" | "-v" => {
            println!("marsh {}", VERSION);
            ExitCode::SUCCESS
        }
        "help" | "--help" | "-h" => {
            print!("{}", USAGE);
            ExitCode::SUCCESS
        }
        "new" => {
            if args.len() < 2 {
                eprintln!("error: missing project name for 'new'");
                return ExitCode::from(1);
            }
            match cmd_new(&args[1]) {
                Ok(()) => {
                    println!("created project: {}", args[1]);
                    ExitCode::SUCCESS
                }
                Err(e) => {
                    eprintln!("{}", e);
                    ExitCode::from(1)
                }
            }
        }
        "check" => {
            let path = match resolve_entry(args.get(1).map(|s| s.as_str())) {
                Ok(p) => p,
                Err(e) => {
                    eprintln!("{}", e);
                    return ExitCode::from(1);
                }
            };
            match frontend(&path) {
                Ok(_) => {
                    println!("ok: {}", path.display());
                    ExitCode::SUCCESS
                }
                Err(e) => {
                    eprintln!("{}", e);
                    ExitCode::from(1)
                }
            }
        }
        "run" => {
            let path = match resolve_entry(args.get(1).map(|s| s.as_str())) {
                Ok(p) => p,
                Err(e) => {
                    eprintln!("{}", e);
                    return ExitCode::from(1);
                }
            };
            let mod_ = match load_module(&path) {
                Ok(m) => m,
                Err(e) => {
                    eprintln!("{}", e);
                    return ExitCode::from(1);
                }
            };
            run_module(mod_)
        }
        "build" => cmd_build(&args[1..]),
        "test" => cmd_test(&args[1..]),
        "disasm" => cmd_disasm(&args[1..]),
        "fmt" => cmd_fmt(&args[1..]),
        other => {
            eprintln!("error: unknown command '{}'\n\n{}", other, USAGE);
            ExitCode::from(1)
        }
    }
}

fn find_std_dir() -> Option<PathBuf> {
    if let Ok(env) = std::env::var("MARSH_STD") {
        let p = PathBuf::from(env);
        if p.is_dir() {
            return Some(p);
        }
    }
    if let Ok(cwd) = std::env::current_dir() {
        let p = cwd.join("std");
        if p.is_dir() {
            return Some(p);
        }
    }
    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            let p = dir.join("std");
            if p.is_dir() {
                return Some(p);
            }
        }
    }
    None
}

fn resolve_entry(arg: Option<&str>) -> Result<PathBuf, String> {
    if let Some(p) = arg {
        return Ok(PathBuf::from(p));
    }
    let manifest = fs::read_to_string("marsh.toml")
        .map_err(|_| "error: no input file specified and no marsh.toml found".to_string())?;
    for line in manifest.lines() {
        let t = line.trim();
        if let Some(rest) = t.strip_prefix("entry") {
            let val = rest.trim().strip_prefix('=').unwrap_or("").trim().trim_matches('"');
            if !val.is_empty() {
                return Ok(PathBuf::from(val));
            }
        }
    }
    Ok(PathBuf::from("src/main.mr"))
}

fn frontend(path: &Path) -> Result<marsh_core::ir::Program, String> {
    let std_dir = find_std_dir();
    let loaded = load_file(path, std_dir.as_deref())?;
    let (prog, errs) = Checker::new().check_program(&loaded);
    if !errs.is_empty() {
        let msgs: Vec<String> = errs.iter().map(|e| e.to_string()).collect();
        return Err(msgs.join("\n"));
    }
    Ok(prog)
}

fn cmd_new(name: &str) -> Result<(), String> {
    let root = Path::new(name);
    let src_dir = root.join("src");
    fs::create_dir_all(&src_dir).map_err(|e| format!("error: cannot create directory: {}", e))?;
    let proj_name = root
        .file_name()
        .map(|s| s.to_string_lossy().to_string())
        .unwrap_or_else(|| name.to_string());
    let manifest = format!(
        "name = \"{}\"\nversion = \"0.1.0\"\nentry = \"src/main.mr\"\nout = \"build/{}.mrb\"\n",
        proj_name, proj_name
    );
    let main_src = format!(
        "use System.Console;\n\nint main() {{\n    Console.WriteLine(\"Hello from {}!\");\n    return 0;\n}}\n",
        proj_name
    );
    fs::write(root.join("marsh.toml"), manifest)
        .map_err(|e| format!("error: cannot write marsh.toml: {}", e))?;
    fs::write(src_dir.join("main.mr"), main_src)
        .map_err(|e| format!("error: cannot write src/main.mr: {}", e))?;
    Ok(())
}

fn collect_test_files(dir: &Path, out: &mut Vec<PathBuf>) {
    let Ok(entries) = fs::read_dir(dir) else {
        return;
    };
    for entry in entries.flatten() {
        let p = entry.path();
        if p.is_dir() {
            collect_test_files(&p, out);
        } else if p
            .file_name()
            .and_then(|s| s.to_str())
            .map(|s| s.ends_with("_test.mr"))
            .unwrap_or(false)
        {
            out.push(p);
        }
    }
}

fn cmd_test(args: &[String]) -> ExitCode {
    let mut filter: Option<String> = None;
    let mut verbose = false;
    let mut fail_fast = false;
    let mut targets: Vec<PathBuf> = Vec::new();

    let mut i = 0;
    while i < args.len() {
        match args[i].as_str() {
            "-v" | "--verbose" => verbose = true,
            "--fail-fast" => fail_fast = true,
            "--filter" | "-run" => {
                if i + 1 < args.len() {
                    i += 1;
                    filter = Some(args[i].to_lowercase());
                }
            }
            s if s.starts_with("--filter=") => {
                filter = Some(s.trim_start_matches("--filter=").to_lowercase());
            }
            other => targets.push(PathBuf::from(other)),
        }
        i += 1;
    }

    let mut files = Vec::new();
    if targets.is_empty() {
        for sub in ["src", "tests"] {
            let p = Path::new(sub);
            if p.is_dir() {
                collect_test_files(p, &mut files);
            }
        }
    } else {
        for t in targets {
            if t.is_dir() {
                collect_test_files(&t, &mut files);
            } else {
                files.push(t);
            }
        }
    }
    files.sort();
    if files.is_empty() {
        println!("no *_test.mr files found");
        return ExitCode::SUCCESS;
    }

    let total_start = Instant::now();
    let (mut passed, mut failed, mut skipped) = (0usize, 0usize, 0usize);

    'outer: for file_path in &files {
        let prog = match frontend(file_path) {
            Ok(p) => p,
            Err(e) => {
                eprintln!("{}", e);
                failed += 1;
                if fail_fast {
                    break;
                }
                continue;
            }
        };
        let mod_ = match compile(&prog) {
            Ok(m) => m,
            Err(e) => {
                eprintln!("{}", e);
                failed += 1;
                if fail_fast {
                    break;
                }
                continue;
            }
        };

        let mut indices = Vec::new();
        for (idx, f) in mod_.functions.iter().enumerate() {
            if f.arity != 0 || f.name.contains('.') {
                continue;
            }
            if f.is_test || f.name.starts_with("Test") {
                if let Some(ref flt) = filter {
                    let hay = format!("{} {}", f.name, f.test_name.as_deref().unwrap_or("")).to_lowercase();
                    if !hay.contains(flt) {
                        continue;
                    }
                }
                indices.push(idx);
            }
        }
        if indices.is_empty() {
            continue;
        }

        println!("{}", file_path.display());
        for idx in indices {
            let f = &mod_.functions[idx];
            let label = f.test_name.as_deref().unwrap_or(&f.name).to_string();
            if f.is_skip {
                match &f.skip_reason {
                    Some(r) if !r.is_empty() => println!("  SKIP {} ({})", label, r),
                    _ => println!("  SKIP {}", label),
                }
                skipped += 1;
                continue;
            }
            let start = Instant::now();
            let mut vm = Vm::new(mod_.clone());
            let res = vm.run_func(idx);
            let ms = start.elapsed().as_secs_f64() * 1000.0;
            match res {
                Ok(0) => {
                    passed += 1;
                    println!("  PASS {} ({:.1}ms)", label, ms);
                    if verbose {
                        for line in String::from_utf8_lossy(&vm.stdout).lines() {
                            println!("       {}", line);
                        }
                    }
                }
                Ok(code) => {
                    failed += 1;
                    println!("  FAIL {} ({:.1}ms) (exit {})", label, ms, code);
                    for line in String::from_utf8_lossy(&vm.stderr).lines() {
                        eprintln!("       {}", line);
                    }
                    if fail_fast {
                        break 'outer;
                    }
                }
                Err(e) => {
                    failed += 1;
                    println!("  FAIL {} ({:.1}ms)", label, ms);
                    eprintln!("       {}", e);
                    for line in String::from_utf8_lossy(&vm.stderr).lines() {
                        eprintln!("       {}", line);
                    }
                    if fail_fast {
                        break 'outer;
                    }
                }
            }
        }
    }

    let total_ms = total_start.elapsed().as_secs_f64() * 1000.0;
    println!(
        "\nSummary: {} passed, {} failed, {} skipped ({:.1}ms)",
        passed, failed, skipped, total_ms
    );
    if failed > 0 {
        ExitCode::from(1)
    } else {
        ExitCode::SUCCESS
    }
}

fn cmd_build(args: &[String]) -> ExitCode {
    let mut path: Option<String> = None;
    let mut out_path: Option<String> = None;
    let mut contained = false;
    let mut i = 0;
    while i < args.len() {
        match args[i].as_str() {
            "--contained" => contained = true,
            "-o" => {
                if i + 1 < args.len() {
                    i += 1;
                    out_path = Some(args[i].clone());
                } else {
                    eprintln!("error: missing output path for '-o'");
                    return ExitCode::from(1);
                }
            }
            arg => {
                if path.is_none() {
                    path = Some(arg.to_string());
                }
            }
        }
        i += 1;
    }

    let entry_path = match resolve_entry(path.as_deref()) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("{}", e);
            return ExitCode::from(1);
        }
    };

    if out_path.is_none() && path.is_none() {
        if let Ok(manifest) = fs::read_to_string("marsh.toml") {
            for line in manifest.lines() {
                let t = line.trim();
                if let Some(rest) = t.strip_prefix("out") {
                    let val = rest.trim().strip_prefix('=').unwrap_or("").trim().trim_matches('"');
                    if !val.is_empty() {
                        out_path = Some(val.to_string());
                        break;
                    }
                }
            }
        }
    }

    let out = match out_path {
        Some(o) => PathBuf::from(o),
        None => {
            let mut base = entry_path.clone();
            if contained {
                base.set_extension("");
            } else {
                base.set_extension("mrb");
            }
            base
        }
    };

    let prog = match frontend(&entry_path) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("{}", e);
            return ExitCode::from(1);
        }
    };
    let mod_ = match compile(&prog) {
        Ok(m) => m,
        Err(e) => {
            eprintln!("{}", e);
            return ExitCode::from(1);
        }
    };
    let data = match encode(&mod_) {
        Ok(d) => d,
        Err(e) => {
            eprintln!("{}", e);
            return ExitCode::from(1);
        }
    };

    if let Some(parent) = out.parent() {
        if !parent.as_os_str().is_empty() {
            if let Err(e) = fs::create_dir_all(parent) {
                eprintln!("error: cannot create directory '{}': {}", parent.display(), e);
                return ExitCode::from(1);
            }
        }
    }

    if contained {
        let exe = match std::env::current_exe() {
            Ok(e) => e,
            Err(e) => {
                eprintln!("error: cannot locate marsh binary: {}", e);
                return ExitCode::from(1);
            }
        };
        if let Err(e) = bundle::write(&exe, &out, &data) {
            eprintln!("{}", e);
            return ExitCode::from(1);
        }
        println!("built self-contained: {}", out.display());
        return ExitCode::SUCCESS;
    }

    if let Err(e) = fs::write(&out, &data) {
        eprintln!("error: cannot write '{}': {}", out.display(), e);
        return ExitCode::from(1);
    }
    println!("built: {}", out.display());
    ExitCode::SUCCESS
}

fn cmd_disasm(args: &[String]) -> ExitCode {
    let Some(path) = args.first() else {
        eprintln!("error: missing input file for 'disasm'");
        return ExitCode::from(1);
    };
    let mod_ = match load_module(Path::new(path)) {
        Ok(m) => m,
        Err(e) => {
            eprintln!("{}", e);
            return ExitCode::from(1);
        }
    };
    for (i, f) in mod_.functions.iter().enumerate() {
        println!(
            "== fn[{}] {} (arity={}, locals={}) ==",
            i, f.name, f.arity, f.local_count
        );
        for (pc, inst) in f.code.iter().enumerate() {
            println!("  {:04}  {:?} {} {}", pc, inst.op, inst.a, inst.b);
        }
    }
    ExitCode::SUCCESS
}

fn cmd_fmt(args: &[String]) -> ExitCode {
    let (write_back, path) = if args.first().map(|s| s.as_str()) == Some("-w") {
        (true, args.get(1))
    } else {
        (false, args.first())
    };
    let Some(path) = path else {
        eprintln!("error: missing input file for 'fmt'");
        return ExitCode::from(1);
    };
    let src = match fs::read_to_string(path) {
        Ok(s) => s,
        Err(e) => {
            eprintln!("error: cannot read '{}': {}", path, e);
            return ExitCode::from(1);
        }
    };
    let formatted = format_marsh(&src);
    if write_back {
        if let Err(e) = fs::write(path, formatted) {
            eprintln!("error: cannot write '{}': {}", path, e);
            return ExitCode::from(1);
        }
    } else {
        print!("{}", formatted);
    }
    ExitCode::SUCCESS
}

fn format_marsh(src: &str) -> String {
    let mut out = String::new();
    let mut indent = 0usize;
    let mut prev_blank = false;
    for raw in src.lines() {
        let line = raw.trim();
        if line.is_empty() {
            if !prev_blank && !out.is_empty() {
                out.push('\n');
                prev_blank = true;
            }
            continue;
        }
        prev_blank = false;
        let starts_close = line.starts_with('}');
        let cur_indent = if starts_close {
            indent.saturating_sub(1)
        } else {
            indent
        };
        for _ in 0..cur_indent {
            out.push_str("    ");
        }
        out.push_str(line);
        out.push('\n');
        let opens = line.chars().filter(|&c| c == '{').count();
        let closes = line.chars().filter(|&c| c == '}').count();
        indent = indent.saturating_add(opens).saturating_sub(closes);
    }
    out
}
