use std::path::Path;

use marsh_core::{load_file, Checker};

fn repo_root() -> std::path::PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../..")
}

#[test]
fn checks_checkout_example() {
    let root = repo_root();
    let loaded = load_file(&root.join("examples/checkout.mr"), Some(&root.join("std")))
        .expect("load checkout.mr");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "expected no errors, got: {:?}", errs);
    assert!(prog.functions.contains_key("main"));
    assert!(prog.classes.contains_key("Console"));
}

#[test]
fn checks_task_manager_example() {
    let root = repo_root();
    let loaded = load_file(&root.join("examples/task_manager.mr"), Some(&root.join("std")))
        .expect("load task_manager.mr");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "expected no errors, got: {:?}", errs);
    assert!(prog.classes.contains_key("TaskItem"));
    assert!(prog.classes.contains_key("TaskStore"));
}

#[test]
fn catches_type_error_on_bad_return() {
    let root = repo_root();
    let tmp = std::env::temp_dir().join("marsh_core_bad_return.mr");
    std::fs::write(&tmp, "int main() {\n    return \"oops\";\n}\n").unwrap();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load temp file");
    let (_prog, errs) = Checker::new().check_program(&loaded);
    let _ = std::fs::remove_file(&tmp);
    assert!(!errs.is_empty(), "expected type error for returning string from int main()");
}

#[test]
fn rejects_assignment_to_readonly_field() {
    let root = repo_root();
    let tmp = std::env::temp_dir().join("marsh_core_readonly.mr");
    let src = r#"
class User {
    pub readonly string Id = "u1";
}
int main() {
    var u = new User();
    u.Id = "u2";
    return 0;
}
"#;
    std::fs::write(&tmp, src).unwrap();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load temp file");
    let (_prog, errs) = Checker::new().check_program(&loaded);
    let _ = std::fs::remove_file(&tmp);
    assert!(
        errs.iter().any(|e| e.message.contains("cannot assign to readonly field 'User.Id'")),
        "expected readonly error, got: {:?}",
        errs
    );
}

#[test]
fn checks_enum_match_exhaustiveness() {
    let root = repo_root();
    let tmp = std::env::temp_dir().join("marsh_core_match_exhaustive.mr");
    let src = r#"
enum Color {
    Red,
    Green,
    Blue,
}
int main() {
    var c = Color.Red;
    return match c {
        Color.Red => 1,
        Color.Green => 2,
    };
}
"#;
    std::fs::write(&tmp, src).unwrap();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load temp file");
    let (_prog, errs) = Checker::new().check_program(&loaded);
    let _ = std::fs::remove_file(&tmp);
    assert!(
        errs.iter().any(|e| e.message.contains("non-exhaustive match on enum 'Color': missing Blue")),
        "expected exhaustiveness error, got: {:?}",
        errs
    );
}
