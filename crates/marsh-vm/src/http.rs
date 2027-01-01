use std::io::{Read, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::process::{Command, Stdio};
use std::time::Duration;

const TIMEOUT: Duration = Duration::from_secs(15);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum HttpErr {
    InvalidUrl,
    RequestFailed,
}

pub fn get(url: &str) -> Result<String, HttpErr> {
    request("GET", url, None, None, 0)
}

pub fn post(url: &str, content_type: &str, body: &str) -> Result<String, HttpErr> {
    request("POST", url, Some(content_type), Some(body), 0)
}

fn request(
    method: &str,
    url: &str,
    content_type: Option<&str>,
    body: Option<&str>,
    redirects: usize,
) -> Result<String, HttpErr> {
    if redirects > 5 {
        return Err(HttpErr::RequestFailed);
    }
    if url.starts_with("https://") {
        return https_via_curl(method, url, content_type, body);
    }
    if !url.starts_with("http://") {
        return Err(HttpErr::InvalidUrl);
    }
    let (host, port, path) = parse_http_url(url)?;
    let addr = (host.as_str(), port)
        .to_socket_addrs()
        .map_err(|_| HttpErr::RequestFailed)?
        .next()
        .ok_or(HttpErr::RequestFailed)?;

    let mut stream = TcpStream::connect_timeout(&addr, TIMEOUT).map_err(|_| HttpErr::RequestFailed)?;
    let _ = stream.set_read_timeout(Some(TIMEOUT));
    let _ = stream.set_write_timeout(Some(TIMEOUT));

    let body_bytes = body.map(|b| b.as_bytes()).unwrap_or(&[]);
    let host_header = if port == 80 {
        host.clone()
    } else {
        format!("{}:{}", host, port)
    };
    let mut req = format!(
        "{} {} HTTP/1.1\r\nHost: {}\r\nConnection: close\r\nUser-Agent: marsh/0.1\r\n",
        method, path, host_header
    );
    if let Some(ct) = content_type {
        req.push_str(&format!("Content-Type: {}\r\n", ct));
    }
    if method == "POST" {
        req.push_str(&format!("Content-Length: {}\r\n", body_bytes.len()));
    }
    req.push_str("\r\n");

    stream
        .write_all(req.as_bytes())
        .map_err(|_| HttpErr::RequestFailed)?;
    if !body_bytes.is_empty() {
        stream
            .write_all(body_bytes)
            .map_err(|_| HttpErr::RequestFailed)?;
    }
    stream.flush().map_err(|_| HttpErr::RequestFailed)?;

    let mut raw = Vec::new();
    stream
        .read_to_end(&mut raw)
        .map_err(|_| HttpErr::RequestFailed)?;

    let (status, headers, resp_body) = parse_http_response(&raw)?;
    if matches!(status, 301 | 302 | 303 | 307 | 308) {
        if let Some(loc) = headers.iter().find(|(k, _)| k.eq_ignore_ascii_case("location")) {
            let next_url = if loc.1.starts_with("http://") || loc.1.starts_with("https://") {
                loc.1.clone()
            } else {
                format!("http://{}{}", host_header, loc.1)
            };
            let next_method = if status == 303 { "GET" } else { method };
            return request(
                next_method,
                &next_url,
                if next_method == "GET" { None } else { content_type },
                if next_method == "GET" { None } else { body },
                redirects + 1,
            );
        }
    }

    let is_chunked = headers.iter().any(|(k, v)| {
        k.eq_ignore_ascii_case("transfer-encoding") && v.to_ascii_lowercase().contains("chunked")
    });
    let final_bytes = if is_chunked {
        decode_chunked(resp_body)?
    } else {
        resp_body.to_vec()
    };
    Ok(String::from_utf8_lossy(&final_bytes).to_string())
}

fn parse_http_url(url: &str) -> Result<(String, u16, String), HttpErr> {
    let rest = url.strip_prefix("http://").ok_or(HttpErr::InvalidUrl)?;
    if rest.is_empty() {
        return Err(HttpErr::InvalidUrl);
    }
    let (authority, path) = match rest.find('/') {
        Some(idx) => (&rest[..idx], &rest[idx..]),
        None => (rest, "/"),
    };
    if authority.is_empty() {
        return Err(HttpErr::InvalidUrl);
    }
    let (host, port) = if let Some(rest_v6) = authority.strip_prefix('[') {
        let close = rest_v6.find(']').ok_or(HttpErr::InvalidUrl)?;
        let h = &rest_v6[..close];
        let after = &rest_v6[close + 1..];
        let p = if let Some(ps) = after.strip_prefix(':') {
            ps.parse::<u16>().map_err(|_| HttpErr::InvalidUrl)?
        } else if after.is_empty() {
            80
        } else {
            return Err(HttpErr::InvalidUrl);
        };
        (format!("[{}]", h), p)
    } else if let Some(colon) = authority.rfind(':') {
        let h = &authority[..colon];
        let p = authority[colon + 1..]
            .parse::<u16>()
            .map_err(|_| HttpErr::InvalidUrl)?;
        (h.to_string(), p)
    } else {
        (authority.to_string(), 80)
    };
    if host.is_empty() {
        return Err(HttpErr::InvalidUrl);
    }
    Ok((host, port, path.to_string()))
}

fn parse_http_response(raw: &[u8]) -> Result<(u16, Vec<(String, String)>, &[u8]), HttpErr> {
    let split = raw
        .windows(4)
        .position(|w| w == b"\r\n\r\n")
        .ok_or(HttpErr::RequestFailed)?;
    let head = std::str::from_utf8(&raw[..split]).map_err(|_| HttpErr::RequestFailed)?;
    let body = &raw[split + 4..];

    let mut lines = head.lines();
    let status_line = lines.next().ok_or(HttpErr::RequestFailed)?;
    let status = status_line
        .split_whitespace()
        .nth(1)
        .and_then(|s| s.parse::<u16>().ok())
        .ok_or(HttpErr::RequestFailed)?;

    let mut headers = Vec::new();
    for line in lines {
        if let Some(colon) = line.find(':') {
            let k = line[..colon].trim().to_string();
            let v = line[colon + 1..].trim().to_string();
            headers.push((k, v));
        }
    }
    Ok((status, headers, body))
}

fn decode_chunked(data: &[u8]) -> Result<Vec<u8>, HttpErr> {
    let mut out = Vec::new();
    let mut pos = 0usize;
    while pos < data.len() {
        let rel = data[pos..]
            .windows(2)
            .position(|w| w == b"\r\n")
            .ok_or(HttpErr::RequestFailed)?;
        let size_str = std::str::from_utf8(&data[pos..pos + rel]).map_err(|_| HttpErr::RequestFailed)?;
        let size_hex = size_str.split(';').next().unwrap_or("").trim();
        let size = usize::from_str_radix(size_hex, 16).map_err(|_| HttpErr::RequestFailed)?;
        pos += rel + 2;
        if size == 0 {
            break;
        }
        if pos + size > data.len() {
            return Err(HttpErr::RequestFailed);
        }
        out.extend_from_slice(&data[pos..pos + size]);
        pos += size;
        if data.get(pos..pos + 2) == Some(b"\r\n") {
            pos += 2;
        }
    }
    Ok(out)
}

fn https_via_curl(
    method: &str,
    url: &str,
    content_type: Option<&str>,
    body: Option<&str>,
) -> Result<String, HttpErr> {
    let mut cmd = Command::new("curl");
    cmd.args(["-sS", "--max-time", "15", "-L", "-X", method]);
    if let Some(ct) = content_type {
        cmd.args(["-H", &format!("Content-Type: {}", ct)]);
    }
    if body.is_some() {
        cmd.args(["--data-binary", "@-"]);
        cmd.stdin(Stdio::piped());
    }
    cmd.arg(url);
    cmd.stdout(Stdio::piped());
    cmd.stderr(Stdio::null());

    let mut child = cmd.spawn().map_err(|_| HttpErr::RequestFailed)?;
    if let Some(b) = body {
        if let Some(mut stdin) = child.stdin.take() {
            let _ = stdin.write_all(b.as_bytes());
        }
    }
    let out = child.wait_with_output().map_err(|_| HttpErr::RequestFailed)?;
    if !out.status.success() {
        return Err(HttpErr::RequestFailed);
    }
    Ok(String::from_utf8_lossy(&out.stdout).to_string())
}
