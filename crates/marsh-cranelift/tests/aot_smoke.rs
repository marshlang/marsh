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

#[test]
fn compiles_and_runs_native_classes_errors_and_interp_strings() {
    let tmp_mr = std::env::temp_dir().join("marsh_aot_checkout_test.mr");
    let tmp_bin = std::env::temp_dir().join("marsh_aot_checkout_bin");
    let src = r#"
use System.Console;

@error
enum CheckoutError {
    EmptyCart,
    NotEnoughStock,
}

class Inventory(pub int Available) {
    pub int!CheckoutError Reserve(int requested) {
        if requested == 0 {
            fail CheckoutError.EmptyCart;
        }
        if requested > Available {
            fail CheckoutError.NotEnoughStock;
        }
        Available -= requested;
        return Available;
    }
}

int!CheckoutError RunCheckout(Inventory inv, int qty) {
    var left = inv.Reserve(qty)?;
    Console.WriteLine($"Order reserved. Left: {left}");
    return left;
}

int main() {
    var inv = new Inventory(8);
    var left = RunCheckout(inv, 3) or err {
        Console.ErrorLine("failed");
        return 1;
    };
    var fallback = RunCheckout(inv, 99) or 0;
    Console.WriteLine($"Remaining={left}, Fallback={fallback}");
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
        "Order reserved. Left: 5\nRemaining=5, Fallback=0\n"
    );
}

#[test]
fn compiles_and_runs_native_list_foreach_and_match() {
    let tmp_mr = std::env::temp_dir().join("marsh_aot_list_match_test.mr");
    let tmp_bin = std::env::temp_dir().join("marsh_aot_list_match_bin");
    let src = r#"
use System.Console;

string Classify(int n) {
    return match n {
        0 => "zero",
        1, 2 => "small",
        _ when n >= 10 => "big",
        _ => "mid",
    };
}

int main() {
    List<int> nums = [0, 1, 5, 12];
    nums.Add(2);
    var sum = 0;
    foreach var x in nums {
        sum += x;
    }
    var rangeSum = 0;
    foreach var i in 1..4 {
        rangeSum += i;
    }
    Console.WriteLine($"sum={sum}, last={nums[-1]}, rsum={rangeSum}");
    foreach var x in nums {
        Console.WriteLine(Classify(x));
    }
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
        "sum=20, last=2, rsum=6\nzero\nsmall\nmid\nbig\nsmall\n"
    );
}

#[test]
fn compiles_and_runs_checkout_example_natively() {
    let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let tmp_bin = std::env::temp_dir().join("marsh_aot_real_checkout_bin");
    let loaded = load_file(&root.join("examples/checkout.mr"), Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);

    build_executable(&prog, &tmp_bin).expect("build native checkout.mr");
    let out = Command::new(&tmp_bin).output().expect("run native checkout.mr");
    let _ = std::fs::remove_file(&tmp_bin);

    assert!(out.status.success(), "native exit code: {:?}", out.status);
    assert_eq!(
        String::from_utf8_lossy(&out.stdout),
        "Order reserved. Left: 5\nRemaining=5, Fallback=0\n"
    );
}

#[test]
fn compiles_and_runs_task_manager_example_natively() {
    let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let tmp_bin = std::env::temp_dir().join("marsh_aot_real_task_manager_bin");
    let loaded = load_file(&root.join("examples/task_manager.mr"), Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);

    build_executable(&prog, &tmp_bin).expect("build native task_manager.mr");
    let out = Command::new(&tmp_bin).output().expect("run native task_manager.mr");
    let _ = std::fs::remove_file(&tmp_bin);

    assert!(out.status.success(), "native exit code: {:?}", out.status);
    assert_eq!(
        String::from_utf8_lossy(&out.stdout),
        "\
Validation ok: empty title rejected
Validation ok: double-complete rejected
[x] #1 (Priority.High) Write lexer
[ ] #2 (Priority.Medium) Design GC
Done: 1/2
"
    );
}
