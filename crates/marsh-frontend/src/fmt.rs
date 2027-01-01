/// Formats Marsh source code with 4-space indentation, ignoring braces inside
/// strings, chars, and comments, preserving multiline raw strings (`"""..."""`),
/// and collapsing consecutive blank lines.
pub fn format_source(src: &str) -> String {
    let mut out = String::with_capacity(src.len());
    let mut indent: usize = 0;
    let mut prev_blank = false;
    let mut in_raw_string = false;
    let mut in_block_comment = false;

    for raw in src.lines() {
        if in_raw_string {
            out.push_str(raw);
            out.push('\n');
            if raw.contains("\"\"\"") {
                in_raw_string = false;
            }
            prev_blank = false;
            continue;
        }

        let line = raw.trim();
        if line.is_empty() {
            if !prev_blank && !out.is_empty() {
                out.push('\n');
                prev_blank = true;
            }
            continue;
        }
        prev_blank = false;

        let (opens, closes, enters_raw, ends_block_comment) =
            scan_line_braces(line, in_block_comment);
        let leading_close = if !in_block_comment {
            count_leading_close_braces(line)
        } else {
            0
        };
        let cur_indent = indent.saturating_sub(leading_close);
        for _ in 0..cur_indent {
            out.push_str("    ");
        }
        out.push_str(line);
        out.push('\n');

        let net_open = opens as isize - closes as isize;
        let next_indent = indent as isize + net_open;
        indent = if next_indent < 0 { 0 } else { next_indent as usize };

        in_raw_string = enters_raw;
        in_block_comment = ends_block_comment;
    }

    // Strip trailing extra blank line while preserving single final newline.
    while out.ends_with("\n\n") {
        out.pop();
    }
    out
}

fn count_leading_close_braces(line: &str) -> usize {
    let mut count = 0;
    for ch in line.chars() {
        if ch == '}' {
            count += 1;
        } else if ch.is_whitespace() {
            continue;
        } else {
            break;
        }
    }
    count
}

fn scan_line_braces(line: &str, mut in_block_comment: bool) -> (usize, usize, bool, bool) {
    let bytes = line.as_bytes();
    let mut i = 0usize;
    let mut opens = 0usize;
    let mut closes = 0usize;
    let mut in_raw = false;

    while i < bytes.len() {
        if in_block_comment {
            if bytes[i] == b'*' && bytes.get(i + 1) == Some(&b'/') {
                in_block_comment = false;
                i += 2;
            } else {
                i += 1;
            }
            continue;
        }

        // Line comment: ignore rest of line.
        if bytes[i] == b'/' && bytes.get(i + 1) == Some(&b'/') {
            break;
        }
        // Block comment start.
        if bytes[i] == b'/' && bytes.get(i + 1) == Some(&b'*') {
            in_block_comment = true;
            i += 2;
            continue;
        }
        // Raw multiline string """...""".
        if bytes.get(i..i + 3) == Some(b"\"\"\"") {
            i += 3;
            let mut closed = false;
            while i < bytes.len() {
                if bytes.get(i..i + 3) == Some(b"\"\"\"") {
                    i += 3;
                    closed = true;
                    break;
                }
                i += 1;
            }
            if !closed {
                in_raw = true;
                break;
            }
            continue;
        }
        // Regular string literal "..." (also handles $"..." interpolated strings).
        if bytes[i] == b'"' {
            i += 1;
            while i < bytes.len() {
                if bytes[i] == b'\\' && i + 1 < bytes.len() {
                    i += 2;
                    continue;
                }
                if bytes[i] == b'"' {
                    i += 1;
                    break;
                }
                i += 1;
            }
            continue;
        }
        // Char literal '...'.
        if bytes[i] == b'\'' {
            i += 1;
            while i < bytes.len() {
                if bytes[i] == b'\\' && i + 1 < bytes.len() {
                    i += 2;
                    continue;
                }
                if bytes[i] == b'\'' {
                    i += 1;
                    break;
                }
                i += 1;
            }
            continue;
        }
        if bytes[i] == b'{' {
            opens += 1;
        } else if bytes[i] == b'}' {
            closes += 1;
        }
        i += 1;
    }

    (opens, closes, in_raw, in_block_comment)
}

#[cfg(test)]
mod tests {
    use super::format_source;

    #[test]
    fn ignores_braces_in_strings_and_comments() {
        let src = "\n\nint main() {\nvar s = \"{\"; // {\n\n\nreturn 0;\n}\n";
        let expected = "int main() {\n    var s = \"{\"; // {\n\n    return 0;\n}\n";
        assert_eq!(format_source(src), expected);
        assert_eq!(format_source(expected), expected);
    }

    #[test]
    fn preserves_multiline_raw_strings() {
        let src = "int main() {\nvar j = \"\"\"\n{\n  \"a\": 1\n}\n\"\"\";\nreturn 0;\n}\n";
        let expected = "int main() {\n    var j = \"\"\"\n{\n  \"a\": 1\n}\n\"\"\";\n    return 0;\n}\n";
        assert_eq!(format_source(src), expected);
        assert_eq!(format_source(expected), expected);
    }
}
