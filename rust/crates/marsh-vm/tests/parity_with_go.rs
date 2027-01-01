use std::path::{Path, PathBuf};
use std::process::Command;

use marsh_core::{load_file, Checker};
use marsh_vm::{compile, Vm};

fn repo_root() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../../..")
}

fn run_rust_vm(example_rel: &str) -> (i64, String, String) {
    let root = repo_root();
    let loaded = load_file(&root.join(example_rel), Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let code = vm.run().expect("run");
    (
        code,
        String::from_utf8_lossy(&vm.stdout).to_string(),
        String::from_utf8_lossy(&vm.stderr).to_string(),
    )
}

fn run_go_vm(example_rel: &str) -> (i32, String, String) {
    let root = repo_root();
    let out = Command::new("marsh")
        .arg("run")
        .arg(root.join(example_rel))
        .output()
        .expect("run Go reference marsh");
    (
        out.status.code().unwrap_or(-1),
        String::from_utf8_lossy(&out.stdout).to_string(),
        String::from_utf8_lossy(&out.stderr).to_string(),
    )
}

#[test]
fn checkout_matches_go_vm_byte_for_byte() {
    let (rust_code, rust_out, rust_err) = run_rust_vm("examples/checkout.mr");
    let (go_code, go_out, go_err) = run_go_vm("examples/checkout.mr");
    assert_eq!(rust_code as i32, go_code);
    assert_eq!(rust_out, go_out);
    assert_eq!(rust_err, go_err);
}

#[test]
fn task_manager_matches_go_vm_byte_for_byte() {
    let (rust_code, rust_out, rust_err) = run_rust_vm("examples/task_manager.mr");
    let (go_code, go_out, go_err) = run_go_vm("examples/task_manager.mr");
    assert_eq!(rust_code as i32, go_code);
    assert_eq!(rust_out, go_out);
    assert_eq!(rust_err, go_err);
}
