use std::process::Command;

use marsh_core::{load_file, Checker};
use marsh_cranelift::build_executable;

#[test]
fn compiles_and_runs_native_fibonacci_and_loop() {
    let tmp_mr = std::env::temp_dir().join("marsh_aot_fib_test.mr");
    let tmp_bin = std::env::temp_dir().join("marsh_aot_fib_bin");
    let src = r#"
use System.Console;

int Fib(int n) {
    if n <= 1 {
        return n;
    }
    return Fib(n - 1) + Fib(n - 2);
}

int main() {
    var f = Fib(10);
    Console.WriteLine(f);

    var sum = 0;
    for var i = 1; i <= 10; i++ {
        sum += i;
    }
    Console.WriteLine(sum);
    Console.WriteLine("native-ok");
    return 0;
}
"#;
    std::fs::write(&tmp_mr, src).unwrap();

    let std_dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../std");
    let loaded = load_file(&tmp_mr, Some(&std_dir)).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);

    build_executable(&prog, &tmp_bin).expect("build native executable");
    let out = Command::new(&tmp_bin).output().expect("run native binary");
    let _ = std::fs::remove_file(&tmp_mr);
    let _ = std::fs::remove_file(&tmp_bin);

    assert!(out.status.success(), "native exit code: {:?}", out.status);
    assert_eq!(
        String::from_utf8_lossy(&out.stdout),
        "55\n55\nnative-ok\n"
    );
}
