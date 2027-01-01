use std::io::{self, BufReader};
use std::process::ExitCode;

use marsh_lsp::Server;

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    if args.iter().any(|a| a == "--version" || a == "-v") {
        println!("marshd 0.1.0-rs");
        return ExitCode::SUCCESS;
    }

    let stdin = io::stdin();
    let stdout = io::stdout();
    let mut reader = BufReader::new(stdin.lock());
    let mut writer = stdout.lock();
    let mut server = Server::new();

    if let Err(e) = server.serve(&mut reader, &mut writer) {
        eprintln!("marshd: {}", e);
        return ExitCode::from(1);
    }
    ExitCode::SUCCESS
}
