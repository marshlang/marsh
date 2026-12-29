# Marsh for Zed

## 1. Install `marsh` and `marshd`
From the repository root:

```bash
go build -o ~/.local/bin/marsh ./cmd/marsh
go build -o ~/.local/bin/marshd ./cmd/marshd
rm -rf ~/.local/bin/std && cp -r std ~/.local/bin/std
```

Make sure `~/.local/bin` is in your `PATH`.

## 2. Configure Zed
Add the following to `~/.config/zed/settings.json`:

```json
{
  "file_types": {
    "C#": ["mr"]
  },
  "lsp": {
    "marshd": {
      "binary": {
        "path": "marshd"
      }
    }
  },
  "languages": {
    "Marsh": {
      "language_servers": ["marshd"],
      "format_on_save": "on"
    }
  }
}
```

Or install `editors/zed` as a **Dev Extension** in Zed (`Extensions -> Install Dev Extension`).

## Features provided by `marshd`
- Real-time diagnostics (lex, parse, and type errors, including `use` imports and `std/*`)
- Autocomplete (keywords, types, built-ins, symbols, and smart `obj.` dot completion)
- Hover type/signature info
- Go to Definition (current file and imported `.mr` / `std/*.mr` files)
- Document outline (`documentSymbol`)
- Formatting (`marsh fmt`)
