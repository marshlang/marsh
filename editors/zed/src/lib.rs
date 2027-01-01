use zed_extension_api::{self as zed, Result};

struct MarshExtension;

impl zed::Extension for MarshExtension {
    fn new() -> Self {
        Self
    }

    fn language_server_command(
        &mut self,
        _language_server_id: &zed::LanguageServerId,
        worktree: &zed::Worktree,
    ) -> Result<zed::Command> {
        let path = worktree
            .which("marshd")
            .ok_or_else(|| "marshd not found in PATH (install with: cargo build --release --manifest-path rust/Cargo.toml --bin marshd && cp rust/target/release/marshd ~/.local/bin/marshd)".to_string())?;

        Ok(zed::Command {
            command: path,
            args: Vec::new(),
            env: worktree.shell_env(),
        })
    }
}

zed::register_extension!(MarshExtension);
