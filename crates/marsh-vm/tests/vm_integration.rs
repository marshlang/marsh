use std::path::{Path, PathBuf};

use marsh_core::{load_file, Checker};
use marsh_vm::{bundle, compile, decode, encode, Vm};

fn repo_root() -> PathBuf {
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../..")
}

fn run_example(example_rel: &str) -> (i64, String, String) {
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

#[test]
fn checkout_example_output() {
    let (code, out, err) = run_example("examples/checkout.mr");
    assert_eq!(code, 0);
    assert_eq!(err, "");
    assert_eq!(out, "Order reserved. Left: 5\nRemaining=5, Fallback=0\n");
}

#[test]
fn task_manager_example_output() {
    let (code, out, err) = run_example("examples/task_manager.mr");
    assert_eq!(code, 0);
    assert_eq!(err, "");
    assert_eq!(
        out,
        "\
Validation ok: empty title rejected
Validation ok: double-complete rejected
[x] #1 (Priority.High) Write lexer
[ ] #2 (Priority.Medium) Design GC
Done: 1/2
"
    );
}

#[test]
fn notes_app_example_output() {
    let (code, out, err) = run_example("examples/notes_app.mr");
    assert_eq!(code, 0);
    assert_eq!(err, "");
    assert_eq!(
        out,
        "\
Validation ok: NoteError.EmptyTitle
Notebook (small): 1/3 done, latest=#3
Pending (2): [Test JSON round-trip, Ship v0.1]
Pattern bound: [ ] #2 (json) Test JSON round-trip
Same meta: true
Seed project: Marsh
JSON round-trip[2]: Ship v0.1 (total items=3)
Workers: worker-0,worker-1,worker-2
First two count: 2, third id: 3
== done ==
"
    );
}

#[test]
fn spawn_and_chan_execution() {
    let tmp = std::env::temp_dir().join("marsh_vm_spawn_test.mr");
    let src = r#"
use System.Console;

int main() {
    var job = spawn {
        return 42;
    };
    Console.WriteLine($"job={job.Await()}");

    var ch = new Chan<int>(5);
    spawn {
        foreach var i in 1..5 {
            ch.Send(i * i);
        }
        ch.Close();
    };

    var sum = 0;
    foreach var val in ch {
        sum += val;
    }
    Console.WriteLine($"sum={sum}");
    return 0;
}
"#;
    std::fs::write(&tmp, src).unwrap();

    let root = repo_root();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let code = vm.run().expect("run");
    let _ = std::fs::remove_file(&tmp);

    assert_eq!(code, 0);
    assert_eq!(String::from_utf8_lossy(&vm.stdout), "job=42\nsum=30\n");
}

#[test]
fn mrb_codec_and_bundle_round_trip() {
    let root = repo_root();
    let loaded = load_file(&root.join("examples/notes_app.mr"), Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");

    let bytes = encode(&mod_).expect("encode");
    let decoded = decode(&bytes).expect("decode");
    let mut vm = Vm::new(decoded);
    let code = vm.run().expect("run decoded");
    assert_eq!(code, 0);
    let (_, expected_out, _) = run_example("examples/notes_app.mr");
    assert_eq!(String::from_utf8_lossy(&vm.stdout), expected_out);

    let runner = std::env::temp_dir().join("marsh_vm_bundle_runner_test");
    let out = std::env::temp_dir().join("marsh_vm_bundle_out_test");
    std::fs::write(&runner, b"FAKE_RUNNER_BYTES").unwrap();
    bundle::write(&runner, &out, &bytes).expect("bundle write");
    let embedded = bundle::read_embedded(&out).expect("bundle read").expect("has embedded");
    assert_eq!(embedded, bytes);
    assert!(bundle::read_embedded(&runner).expect("runner read").is_none());
    let _ = std::fs::remove_file(&runner);
    let _ = std::fs::remove_file(&out);
}

#[test]
fn http_get_and_post_round_trip() {
    use std::io::{Read, Write};
    use std::net::TcpListener;

    let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
    let port = listener.local_addr().unwrap().port();
    let server = std::thread::spawn(move || {
        for _ in 0..2 {
            let (mut stream, _) = listener.accept().expect("accept");
            let mut data = Vec::new();
            let mut buf = [0u8; 4096];
            loop {
                let n = stream.read(&mut buf).expect("read");
                if n == 0 {
                    break;
                }
                data.extend_from_slice(&buf[..n]);
                if let Some(pos) = data.windows(4).position(|w| w == b"\r\n\r\n") {
                    let head = String::from_utf8_lossy(&data[..pos]);
                    let cl = head
                        .lines()
                        .find_map(|l| {
                            let (k, v) = l.split_once(':')?;
                            if k.eq_ignore_ascii_case("content-length") {
                                v.trim().parse::<usize>().ok()
                            } else {
                                None
                            }
                        })
                        .unwrap_or(0);
                    if data.len() >= pos + 4 + cl {
                        break;
                    }
                }
            }
            let req = String::from_utf8_lossy(&data);
            let resp_body = if req.starts_with("POST ") {
                req.split("\r\n\r\n").nth(1).unwrap_or("").to_string()
            } else {
                "hello-marsh".to_string()
            };
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                resp_body.len(),
                resp_body
            );
            stream.write_all(resp.as_bytes()).expect("write");
        }
    });

    let tmp = std::env::temp_dir().join("marsh_vm_http_test.mr");
    let src = format!(
        r#"
use System.Console;
use System.Net.Http;

int main() {{
    var a = HttpClient.Get("http://127.0.0.1:{}/hi") or err {{
        Console.WriteLine($"get-err={{err}}");
        return 1;
    }};
    var b = HttpClient.Post("http://127.0.0.1:{}/echo", "text/plain", "ping-pong") or err {{
        Console.WriteLine($"post-err={{err}}");
        return 1;
    }};
    Console.WriteLine($"{{a}}|{{b}}");
    return 0;
}}
"#,
        port, port
    );
    std::fs::write(&tmp, src).unwrap();

    let root = repo_root();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let code = vm.run().expect("run");
    let _ = std::fs::remove_file(&tmp);
    server.join().expect("server thread");

    assert_eq!(code, 0);
    assert_eq!(String::from_utf8_lossy(&vm.stdout), "hello-marsh|ping-pong\n");
}

#[test]
fn runtime_error_includes_stack_trace_with_lines() {
    let tmp = std::env::temp_dir().join("marsh_vm_trace_test.mr");
    let src = r#"
int boom() {
    return 1 / 0;
}

int middle() {
    return boom();
}

int main() {
    return middle();
}
"#;
    std::fs::write(&tmp, src).unwrap();

    let root = repo_root();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let err = vm.run().expect_err("expected division by zero error");
    let _ = std::fs::remove_file(&tmp);

    assert!(err.contains("stack trace:"), "missing stack trace: {}", err);
    assert!(err.contains("at boom (line 3)"), "missing boom line 3: {}", err);
    assert!(err.contains("at middle (line 7)"), "missing middle line 7: {}", err);
    assert!(err.contains("at main (line 11)"), "missing main line 11: {}", err);
}

#[test]
fn default_and_named_parameters() {
    let tmp = std::env::temp_dir().join("marsh_vm_default_params_test.mr");
    let src = r#"
use System.Console;

void Log(string msg, string level = "INFO", bool newline = true) {
    var line = $"[{level}] {msg}";
    if newline {
        Console.WriteLine(line);
    } else {
        Console.Write(line);
    }
}

int main() {
    Log("Started");
    Log("Disk low", "WARN");
    Log("Crash", newline: false);
    Console.WriteLine("!");
    return 0;
}
"#;
    std::fs::write(&tmp, src).unwrap();

    let root = repo_root();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let code = vm.run().expect("run");
    let _ = std::fs::remove_file(&tmp);

    assert_eq!(code, 0);
    assert_eq!(
        String::from_utf8_lossy(&vm.stdout),
        "[INFO] Started\n[WARN] Disk low\n[INFO] Crash!\n"
    );
}

#[test]
fn foreach_destructuring_map_and_tuples() {
    let tmp = std::env::temp_dir().join("marsh_vm_foreach_destr_test.mr");
    let src = r#"
use System.Console;

int main() {
    Map<string, int> scores = { "alice": 10, "bob": 20 };
    var sum = 0;
    foreach var (k, v) in scores {
        sum += v;
    }
    Console.WriteLine($"sum={sum}");

    var pairs = [(1, "a"), (2, "b")];
    foreach var (n, s) in pairs {
        Console.WriteLine($"{n}:{s}");
    }
    return 0;
}
"#;
    std::fs::write(&tmp, src).unwrap();

    let root = repo_root();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let code = vm.run().expect("run");
    let _ = std::fs::remove_file(&tmp);

    assert_eq!(code, 0);
    assert_eq!(String::from_utf8_lossy(&vm.stdout), "sum=30\n1:a\n2:b\n");
}

#[test]
fn vm_gc_collects_cyclic_objects() {
    let tmp = std::env::temp_dir().join("marsh_vm_gc_cycle_test.mr");
    let src = r#"
class Node {
    pub int Value = 0;
    pub Node? Next = null;
}

void MakeCycle() {
    var a = new Node();
    var b = new Node();
    a.Value = 1;
    b.Value = 2;
    a.Next = b;
    b.Next = a;
}

int main() {
    for var i = 0; i < 50; i++ {
        MakeCycle();
    }
    return 0;
}
"#;
    std::fs::write(&tmp, src).unwrap();

    let root = repo_root();
    let loaded = load_file(&tmp, Some(&root.join("std"))).expect("load");
    let (prog, errs) = Checker::new().check_program(&loaded);
    assert!(errs.is_empty(), "type errors: {:?}", errs);
    let mod_ = compile(&prog).expect("compile");
    let mut vm = Vm::new(mod_);
    let code = vm.run().expect("run");
    let _ = std::fs::remove_file(&tmp);

    assert_eq!(code, 0);
    assert!(vm.gc.heap.live_count() >= 100, "expected cycles tracked before sweep");
    let stats = vm.collect_gc();
    assert!(stats.swept >= 100, "expected >= 100 cyclic nodes swept, got {:?}", stats);
    assert_eq!(stats.live_after, 0);
}
