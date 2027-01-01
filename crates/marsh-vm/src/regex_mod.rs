//! Pure-Rust regex engine supporting literals, `.`, escapes (`\d`, `\w`, `\s`),
//! character classes (`[a-z]`, `[^...]`), quantifiers (`*`, `+`, `?`), anchors
//! (`^`, `$`), grouping `(...)`, and alternation `a|b`.

#[derive(Debug, Clone)]
enum Node {
    Lit(char),
    Any,
    Class { negated: bool, items: Vec<ClassItem> },
    AnchorStart,
    AnchorEnd,
    Seq(Vec<Node>),
    Alt(Vec<Node>),
    Repeat { node: Box<Node>, min: usize, max: Option<usize> },
}

#[derive(Debug, Clone)]
enum ClassItem {
    Single(char),
    Range(char, char),
    Digit,
    Word,
    Space,
    NotDigit,
    NotWord,
    NotSpace,
}

impl ClassItem {
    fn matches(&self, ch: char) -> bool {
        match self {
            ClassItem::Single(c) => ch == *c,
            ClassItem::Range(a, b) => ch >= *a && ch <= *b,
            ClassItem::Digit => ch.is_ascii_digit(),
            ClassItem::Word => ch.is_ascii_alphanumeric() || ch == '_',
            ClassItem::Space => ch.is_whitespace(),
            ClassItem::NotDigit => !ch.is_ascii_digit(),
            ClassItem::NotWord => !(ch.is_ascii_alphanumeric() || ch == '_'),
            ClassItem::NotSpace => !ch.is_whitespace(),
        }
    }
}

struct Parser {
    chars: Vec<char>,
    pos: usize,
}

impl Parser {
    fn new(pat: &str) -> Self {
        Self {
            chars: pat.chars().collect(),
            pos: 0,
        }
    }

    fn peek(&self) -> Option<char> {
        self.chars.get(self.pos).copied()
    }

    fn advance(&mut self) -> Option<char> {
        let c = self.peek()?;
        self.pos += 1;
        Some(c)
    }

    fn parse_alt(&mut self) -> Result<Node, ()> {
        let mut branches = vec![self.parse_seq()?];
        while self.peek() == Some('|') {
            self.advance();
            branches.push(self.parse_seq()?);
        }
        if branches.len() == 1 {
            Ok(branches.pop().unwrap())
        } else {
            Ok(Node::Alt(branches))
        }
    }

    fn parse_seq(&mut self) -> Result<Node, ()> {
        let mut items = Vec::new();
        while let Some(c) = self.peek() {
            if c == ')' || c == '|' {
                break;
            }
            let atom = self.parse_atom()?;
            let quantified = match self.peek() {
                Some('*') => {
                    self.advance();
                    Node::Repeat { node: Box::new(atom), min: 0, max: None }
                }
                Some('+') => {
                    self.advance();
                    Node::Repeat { node: Box::new(atom), min: 1, max: None }
                }
                Some('?') => {
                    self.advance();
                    Node::Repeat { node: Box::new(atom), min: 0, max: Some(1) }
                }
                _ => atom,
            };
            items.push(quantified);
        }
        if items.len() == 1 {
            Ok(items.pop().unwrap())
        } else {
            Ok(Node::Seq(items))
        }
    }

    fn parse_atom(&mut self) -> Result<Node, ()> {
        match self.advance().ok_or(())? {
            '.' => Ok(Node::Any),
            '^' => Ok(Node::AnchorStart),
            '$' => Ok(Node::AnchorEnd),
            '(' => {
                let inner = self.parse_alt()?;
                if self.advance() != Some(')') {
                    return Err(());
                }
                Ok(inner)
            }
            '[' => self.parse_class(),
            '\\' => {
                let esc = self.advance().ok_or(())?;
                Ok(match esc {
                    'd' => Node::Class { negated: false, items: vec![ClassItem::Digit] },
                    'D' => Node::Class { negated: false, items: vec![ClassItem::NotDigit] },
                    'w' => Node::Class { negated: false, items: vec![ClassItem::Word] },
                    'W' => Node::Class { negated: false, items: vec![ClassItem::NotWord] },
                    's' => Node::Class { negated: false, items: vec![ClassItem::Space] },
                    'S' => Node::Class { negated: false, items: vec![ClassItem::NotSpace] },
                    'n' => Node::Lit('\n'),
                    'r' => Node::Lit('\r'),
                    't' => Node::Lit('\t'),
                    other => Node::Lit(other),
                })
            }
            other => Ok(Node::Lit(other)),
        }
    }

    fn parse_class(&mut self) -> Result<Node, ()> {
        let negated = if self.peek() == Some('^') {
            self.advance();
            true
        } else {
            false
        };
        let mut items = Vec::new();
        while let Some(c) = self.peek() {
            if c == ']' && !items.is_empty() {
                self.advance();
                return Ok(Node::Class { negated, items });
            }
            self.advance();
            if c == '\\' {
                let esc = self.advance().ok_or(())?;
                match esc {
                    'd' => items.push(ClassItem::Digit),
                    'D' => items.push(ClassItem::NotDigit),
                    'w' => items.push(ClassItem::Word),
                    'W' => items.push(ClassItem::NotWord),
                    's' => items.push(ClassItem::Space),
                    'S' => items.push(ClassItem::NotSpace),
                    'n' => items.push(ClassItem::Single('\n')),
                    'r' => items.push(ClassItem::Single('\r')),
                    't' => items.push(ClassItem::Single('\t')),
                    other => items.push(ClassItem::Single(other)),
                }
                continue;
            }
            if self.peek() == Some('-') {
                let after = self.chars.get(self.pos + 1).copied();
                if let Some(end) = after {
                    if end != ']' {
                        self.advance(); // '-'
                        self.advance(); // end
                        items.push(ClassItem::Range(c, end));
                        continue;
                    }
                }
            }
            items.push(ClassItem::Single(c));
        }
        Err(())
    }
}

fn compile(pat: &str) -> Option<Node> {
    let mut p = Parser::new(pat);
    let node = p.parse_alt().ok()?;
    if p.pos != p.chars.len() {
        return None;
    }
    Some(node)
}

fn match_from(node: &Node, chars: &[char], pos: usize, cont: &[&Node]) -> Option<usize> {
    match node {
        Node::Lit(c) => {
            if chars.get(pos) == Some(c) {
                match_seq(cont, chars, pos + 1)
            } else {
                None
            }
        }
        Node::Any => {
            if let Some(&c) = chars.get(pos) {
                if c != '\n' {
                    return match_seq(cont, chars, pos + 1);
                }
            }
            None
        }
        Node::Class { negated, items } => {
            let ch = *chars.get(pos)?;
            let hit = items.iter().any(|it| it.matches(ch));
            if hit != *negated {
                match_seq(cont, chars, pos + 1)
            } else {
                None
            }
        }
        Node::AnchorStart => {
            if pos == 0 {
                match_seq(cont, chars, pos)
            } else {
                None
            }
        }
        Node::AnchorEnd => {
            if pos == chars.len() {
                match_seq(cont, chars, pos)
            } else {
                None
            }
        }
        Node::Seq(nodes) => {
            let mut combined: Vec<&Node> = nodes.iter().collect();
            combined.extend_from_slice(cont);
            match_seq(&combined, chars, pos)
        }
        Node::Alt(branches) => {
            for b in branches {
                if let Some(end) = match_from(b, chars, pos, cont) {
                    return Some(end);
                }
            }
            None
        }
        Node::Repeat { node: inner, min, max } => {
            match_repeat(inner, *min, *max, 0, chars, pos, cont)
        }
    }
}

fn match_repeat(
    inner: &Node,
    min: usize,
    max: Option<usize>,
    count: usize,
    chars: &[char],
    pos: usize,
    cont: &[&Node],
) -> Option<usize> {
    // Greedy: try matching one more occurrence first.
    if max.map(|m| count < m).unwrap_or(true) {
        if let Some(next_pos) = match_from(inner, chars, pos, &[]) {
            if next_pos > pos {
                if let Some(end) = match_repeat(inner, min, max, count + 1, chars, next_pos, cont) {
                    return Some(end);
                }
            }
        }
    }
    if count >= min {
        match_seq(cont, chars, pos)
    } else {
        None
    }
}

fn match_seq(nodes: &[&Node], chars: &[char], pos: usize) -> Option<usize> {
    match nodes.split_first() {
        None => Some(pos),
        Some((first, rest)) => match_from(first, chars, pos, rest),
    }
}

fn find_at(node: &Node, chars: &[char], from: usize) -> Option<(usize, usize)> {
    for start in from..=chars.len() {
        if let Some(end) = match_from(node, chars, start, &[]) {
            return Some((start, end));
        }
    }
    None
}

pub fn is_match(pat: &str, input: &str) -> bool {
    let Some(node) = compile(pat) else {
        return false;
    };
    let chars: Vec<char> = input.chars().collect();
    find_at(&node, &chars, 0).is_some()
}

pub fn find(pat: &str, input: &str) -> Option<String> {
    let node = compile(pat)?;
    let chars: Vec<char> = input.chars().collect();
    let (s, e) = find_at(&node, &chars, 0)?;
    Some(chars[s..e].iter().collect())
}

pub fn find_all(pat: &str, input: &str) -> Vec<String> {
    let Some(node) = compile(pat) else {
        return Vec::new();
    };
    let chars: Vec<char> = input.chars().collect();
    let mut out = Vec::new();
    let mut pos = 0;
    while pos <= chars.len() {
        let Some((s, e)) = find_at(&node, &chars, pos) else {
            break;
        };
        out.push(chars[s..e].iter().collect());
        pos = if e > s { e } else { e + 1 };
    }
    out
}

pub fn replace(pat: &str, input: &str, repl: &str) -> String {
    let Some(node) = compile(pat) else {
        return input.to_string();
    };
    let chars: Vec<char> = input.chars().collect();
    let mut out = String::new();
    let mut pos = 0;
    while pos <= chars.len() {
        let Some((s, e)) = find_at(&node, &chars, pos) else {
            out.extend(&chars[pos..]);
            break;
        };
        out.extend(&chars[pos..s]);
        out.push_str(repl);
        if e == s {
            if s < chars.len() {
                out.push(chars[s]);
            }
            pos = s + 1;
        } else {
            pos = e;
        }
    }
    out
}

pub fn split(pat: &str, input: &str) -> Vec<String> {
    let Some(node) = compile(pat) else {
        return vec![input.to_string()];
    };
    let chars: Vec<char> = input.chars().collect();
    let mut out = Vec::new();
    let mut pos = 0;
    while pos <= chars.len() {
        let Some((s, e)) = find_at(&node, &chars, pos) else {
            out.push(chars[pos..].iter().collect());
            break;
        };
        out.push(chars[pos..s].iter().collect());
        pos = if e > s { e } else { e + 1 };
    }
    out
}
