use std::fs::{self, File};
use std::io::{Read, Seek, SeekFrom, Write};
use std::path::Path;

// Trailer layout appended to the end of a self-contained Marsh executable:
//
//   [runner executable bytes][bytecode .mrb bytes][uint64 LE length][8-byte magic]
const MAGIC: &[u8; 8] = b"MARSHBND";
const TRAILER_SIZE: u64 = 16;

/// Creates a self-contained executable at `out_path` by appending `bytecode_data`
/// and a trailer to the runner executable at `runner_path`.
pub fn write(runner_path: &Path, out_path: &Path, bytecode_data: &[u8]) -> Result<(), String> {
    let runner = fs::read(runner_path)
        .map_err(|e| format!("bundle error: cannot read runner '{}': {}", runner_path.display(), e))?;

    let mut f = File::create(out_path)
        .map_err(|e| format!("bundle error: cannot create '{}': {}", out_path.display(), e))?;

    f.write_all(&runner)
        .map_err(|e| format!("bundle error: write runner: {}", e))?;
    f.write_all(bytecode_data)
        .map_err(|e| format!("bundle error: write bytecode: {}", e))?;
    f.write_all(&(bytecode_data.len() as u64).to_le_bytes())
        .map_err(|e| format!("bundle error: write length: {}", e))?;
    f.write_all(MAGIC)
        .map_err(|e| format!("bundle error: write magic: {}", e))?;

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let perms = fs::Permissions::from_mode(0o755);
        fs::set_permissions(out_path, perms)
            .map_err(|e| format!("bundle error: chmod '{}': {}", out_path.display(), e))?;
    }

    Ok(())
}

/// Checks whether `exe_path` contains an appended Marsh bytecode bundle.
/// If found, returns `Ok(Some(raw_mrb_bytes))`; otherwise `Ok(None)`.
pub fn read_embedded(exe_path: &Path) -> Result<Option<Vec<u8>>, String> {
    let mut f = match File::open(exe_path) {
        Ok(f) => f,
        Err(_) => return Ok(None),
    };
    let size = match f.metadata() {
        Ok(m) => m.len(),
        Err(_) => return Ok(None),
    };
    if size < TRAILER_SIZE {
        return Ok(None);
    }

    f.seek(SeekFrom::Start(size - TRAILER_SIZE))
        .map_err(|e| format!("bundle error: seek trailer: {}", e))?;
    let mut trailer = [0u8; 16];
    f.read_exact(&mut trailer)
        .map_err(|e| format!("bundle error: read trailer: {}", e))?;

    if &trailer[8..16] != MAGIC {
        return Ok(None);
    }

    let data_len = u64::from_le_bytes(trailer[0..8].try_into().unwrap());
    if data_len == 0 || data_len > size - TRAILER_SIZE {
        return Err(format!(
            "bundle error: corrupted embedded bytecode length ({})",
            data_len
        ));
    }
    let offset = size - TRAILER_SIZE - data_len;
    f.seek(SeekFrom::Start(offset))
        .map_err(|e| format!("bundle error: seek bytecode: {}", e))?;
    let mut data = vec![0u8; data_len as usize];
    f.read_exact(&mut data)
        .map_err(|e| format!("bundle error: read embedded bytecode: {}", e))?;
    Ok(Some(data))
}
