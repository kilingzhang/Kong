#!/usr/bin/env bash
# Regenerates the files in resources/preview-demos, one of every kind the
# Explorer and file preview can show. Run it after changing a demo.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/resources/preview-demos"
mkdir -p "$OUT/skill/references" "$OUT/skill/scripts" "$OUT/docs"

cat > "$OUT/README.md" <<'EOF'
# Preview demos

One file of each kind the Kong preview and Explorer understand. Open this
folder in **Explorer** (the palette has "Open Preview Gallery"), then click
a file to see its preview. Files:

| File | What it shows |
| --- | --- |
| markdown.md | Markdown, code blocks, Mermaid flowchart and sequence |
| frontmatter.md | Generic Markdown frontmatter card |
| AGENTS.md, docs/RULES.md | Agent context card and @ references |
| skill/SKILL.md | Skill frontmatter, resources and missing references |
| table.csv, table.tsv | CSV/TSV table, sorting, source toggle |
| page.html, style.css, image.png | HTML rendering with local CSS and image |
| guide.pdf | PDF rendering |
| photo.png, icon.svg | Image and SVG preview |
| demo.mp4 | Video player |
| tone.mp3 | Audio player |
| sample.go, sample.py | Syntax-highlighted code |
| changes.diff | Multi-file patch preview |
| trail.jsonl | Agent trajectory timeline |
| analysis.ipynb | Notebook cells, outputs and image |
| failures.db | Read-only SQLite browser |
| .env | Masked environment variables |
| mcp.json, settings.yaml, config.toml | Config trees |
| entitlements.plist, settings.binary.plist | XML and binary plist trees |
| large.csv, empty.csv | Large CSV notice and empty table |
| binary.bin | Binary fallback |
| mermaid-unsupported.md | A Mermaid type that falls back to source |

Regenerate the binary demos with `script/regenerate-preview-demos.sh`.
EOF

cat > "$OUT/markdown.md" <<'EOF'
# Adaptive preview

Kong chooses a view from the file type: Markdown and HTML render, CSV
becomes a table, media gets a player, code keeps its highlighting.

## A code block

```go
func main() {
	fmt.Println("hello from the preview")
}
```

## A flowchart

```mermaid
flowchart TD
  A[Open a file] --> B{Is it Markdown?}
  B -->|yes| C[Render Markdown]
  B -->|no| D[Pick another view]
  C --> E((Done))
  D --> E
```

## A sequence

```mermaid
sequenceDiagram
  participant U as User
  participant K as Kong
  U->>K: Open file
  K-->>U: Adaptive preview
```
EOF

cat > "$OUT/frontmatter.md" <<'EOF'
---
title: "Frontmatter demo"
description: "A plain Markdown file with YAML frontmatter, shown as a file info card."
tags:
  - preview
  - markdown
---

# Frontmatter demo

The frontmatter above becomes a small card, and the body renders below it.
EOF

cat > "$OUT/AGENTS.md" <<'EOF'
# Root instructions

Preview fixture only: this is sample content for @-reference rendering, not repository guidance.

Read @docs/RULES.md and keep this file short.

## Rules

Use the shared style, and open the Explorer when browsing files.
EOF

cat > "$OUT/docs/RULES.md" <<'EOF'
# Rules

## Rules

Use tabs in Go, spaces in Markdown, and keep previews calm.
EOF

cat > "$OUT/skill/SKILL.md" <<'EOF'
---
name: preview-demo
description: "A demo skill that shows the skill card, its files and its triggers."
license: MIT
when_to_use: "When checking how SKILL.md and its resources look in Kong."
metadata:
  version: "1.0.0"
  date: "2026-11-16"
---

# Preview demo skill

Read references/checklist.md and run scripts/capture.sh.
The file references/missing.md is intentionally absent.
EOF

cat > "$OUT/skill/references/checklist.md" <<'EOF'
# Checklist

- Open the Explorer.
- Preview every file.
- Check the dark theme.
EOF

cat > "$OUT/skill/scripts/capture.sh" <<'EOF'
#!/bin/sh
echo "pretend to capture a screenshot"
EOF

cat > "$OUT/table.csv" <<'EOF'
Feature,Owner,Status,Progress
Adaptive preview,Avery,Complete,100
Data table,Blake,In progress,80
Native video,Avery,Pending review,90
Explorer,Casey,Planned,20
EOF

cat > "$OUT/table.tsv" <<'EOF'
id	name	status	score
1	Ada	active	92
2	Cara	paused	98
3	Lin	active	81
EOF

cat > "$OUT/style.css" <<'EOF'
body {
  margin: 0;
  font-family: -apple-system, "PingFang SC", sans-serif;
  background: linear-gradient(160deg, #f7f4ee, #e9eef8);
  color: #222;
}
main { padding: 28px 32px; }
h1 { font-size: 26px; margin: 0 0 8px; letter-spacing: -0.02em; }
p { color: #555; }
.badge { display: inline-block; margin-top: 14px; padding: 6px 12px; border-radius: 999px; background: #cc5f43; color: white; font-size: 12px; }
img { display: block; margin-top: 18px; border-radius: 12px; box-shadow: 0 8px 24px rgba(30, 40, 70, .18); width: 180px; }
EOF

cat > "$OUT/page.html" <<'EOF'
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Kong preview</title>
  <link rel="stylesheet" href="style.css">
</head>
<body>
  <main>
    <h1>HTML preview</h1>
    <p>Local CSS and images load through the native document view.</p>
    <span class="badge">Rendered locally</span>
    <img src="image.png" alt="Preview image">
  </main>
</body>
</html>
EOF

cat > "$OUT/sample.go" <<'EOF'
package main

import "fmt"

func main() {
	for i := 1; i <= 3; i++ {
		fmt.Printf("preview %d\n", i)
	}
}
EOF

cat > "$OUT/sample.py" <<'EOF'
def score(rows):
    return sorted(rows, key=lambda row: row["score"], reverse=True)


if __name__ == "__main__":
    print(score([{"name": "Ada", "score": 92}, {"name": "Cara", "score": 98}]))
EOF

cat > "$OUT/changes.diff" <<'EOF'
diff --git a/internal/auth/session.go b/internal/auth/session.go
--- a/internal/auth/session.go
+++ b/internal/auth/session.go
@@ -12,7 +12,8 @@ func Restore(id string) error {
 	if id == "" {
-		return errEmptyID
+		return fmt.Errorf("session: empty id")
 	}
+	defer trace.Span(id)()
 	return load(id)
diff --git a/internal/auth/session_test.go b/internal/auth/session_test.go
--- a/internal/auth/session_test.go
+++ b/internal/auth/session_test.go
@@ -30,3 +30,4 @@ func TestRestore(t *testing.T) {
 	if err == nil {
 		t.Fatal("want error")
 	}
+	t.Log("ok")
EOF

cat > "$OUT/trail.jsonl" <<'EOF'
{"type":"user","message":{"role":"user","content":"Check why login fails intermittently"},"timestamp":"2026-01-01T10:00:00Z"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Looking at session restore first."},{"type":"tool_use","name":"Read","input":{"path":"internal/auth/session.go"}}]},"timestamp":"2026-01-01T10:00:01Z","usage":{"input_tokens":1200,"output_tokens":180}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./internal/auth"}},{"type":"tool_result","content":"FAIL: TestRestore (0.02s)","is_error":true}]},"timestamp":"2026-01-01T10:00:04Z"}
{"type":"system","message":{"role":"system","content":"Found an empty session id, fixed the error path."},"timestamp":"2026-01-01T10:00:09Z"}
EOF

cat > "$OUT/.env" <<'EOF'
NODE_ENV=production
OPENAI_API_KEY=demo-not-a-real-key
DATABASE_URL=postgres://localhost/kong
# local overrides
EOF

cat > "$OUT/mcp.json" <<'EOF'
{
  "mcpServers": {
    "kong": {
      "command": "node",
      "args": ["server.js"],
      "env": {"API_KEY": "demo-not-a-real-key"}
    }
  },
  "theme": "dark",
  "version": "1.0.0"
}
EOF

cat > "$OUT/settings.yaml" <<'EOF'
permissions:
  allow:
    - Read
    - Grep
  deny:
    - Bash(rm -rf *)
model: gpt-6.1-sol
env:
  TOKEN: demo-not-a-real-key
EOF

cat > "$OUT/config.toml" <<'EOF'
[app]
name = "Kong"
version = "0.2.3"

[preview]
default = "adaptive"
max_rows = 5000
EOF

cat > "$OUT/entitlements.plist" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>com.apple.security.app-sandbox</key><true/>
  <key>com.apple.security.network.client</key><true/>
  <key>com.apple.security.device.audio-input</key><true/>
</dict>
</plist>
EOF

cat > "$OUT/icon.svg" <<'EOF'
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
  <rect width="64" height="64" rx="14" fill="#cc5f43"/>
  <path d="M18 22h28v6H24v19h-6V22zm12 12h16v13H30V34z" fill="#fff" opacity=".92"/>
</svg>
EOF

cat > "$OUT/mermaid-unsupported.md" <<'EOF'
# Unsupported Mermaid

This diagram type falls back to its source:

```mermaid
mindmap
  root((Kong))
    Preview
    Explorer
```
EOF

: > "$OUT/empty.csv"

cat > "$OUT/large.csv" <<'EOF'
id,name,status,value
EOF
python3 - "$OUT/large.csv" <<'PY'
import sys
path = sys.argv[1]
with open(path, "a") as f:
    for i in range(1, 5002):
        f.write(f"{i},item-{i},{'active' if i % 2 else 'paused'},{i * 1.5:.1f}\n")
PY

printf '\x00\x01\x02Kong binary preview demo\x00' > "$OUT/binary.bin"

# Small gradient PNG, PDF, notebook, SQLite and media files.
python3 - "$OUT" <<'PY'
import base64, json, os, struct, sys, zlib

out = sys.argv[1]

def png(path, w, h):
    rows = bytearray()
    for y in range(h):
        rows.append(0)
        for x in range(w):
            rows += bytes((60 + x * 120 // w, 90 + y * 90 // h, 150 + x * 80 // w))
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
    data = b"\x89PNG\r\n\x1a\n"
    data += chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
    data += chunk(b"IDAT", zlib.compress(bytes(rows), 9))
    data += chunk(b"IEND", b"")
    open(path, "wb").write(data)
    return data

img = png(os.path.join(out, "image.png"), 320, 180)
png(os.path.join(out, "photo.png"), 640, 360)

content = b"BT /F1 24 Tf 72 700 Td (Kong Preview Demo) Tj ET\nBT /F1 12 Tf 72 670 Td (A small PDF rendered by the native document view.) Tj ET"
objs = [
    b"<< /Type /Catalog /Pages 2 0 R >>",
    b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
    b"<< /Length " + str(len(content)).encode() + b" >>\nstream\n" + content + b"\nendstream",
    b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
]
pdf = bytearray(b"%PDF-1.4\n")
offsets = [0]
for i, obj in enumerate(objs, 1):
    offsets.append(len(pdf))
    pdf += f"{i} 0 obj\n".encode() + obj + b"\nendobj\n"
xref = len(pdf)
pdf += f"xref\n0 {len(objs)+1}\n".encode() + b"0000000000 65535 f \n"
for off in offsets[1:]:
    pdf += f"{off:010d} 00000 n \n".encode()
pdf += f"trailer\n<< /Size {len(objs)+1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode()
open(os.path.join(out, "guide.pdf"), "wb").write(pdf)

nb = {
    "nbformat": 4,
    "nbformat_minor": 5,
    "metadata": {"kernelspec": {"language": "python", "display_name": "Python 3"}},
    "cells": [
        {"cell_type": "markdown", "source": ["# Preview notebook\n", "Cells, outputs and images."]},
        {"cell_type": "code", "source": ["print('hello from a notebook')"], "outputs": [{"output_type": "stream", "name": "stdout", "text": ["hello from a notebook\n"]}]},
        {"cell_type": "code", "source": ["plot_preview()"], "outputs": [{"output_type": "display_data", "data": {"image/png": base64.b64encode(img).decode()}}]},
    ],
}
open(os.path.join(out, "analysis.ipynb"), "w").write(json.dumps(nb, ensure_ascii=False))
PY

/usr/bin/plutil -convert binary1 "$OUT/entitlements.plist" -o "$OUT/settings.binary.plist" 2>/dev/null || cp "$OUT/entitlements.plist" "$OUT/settings.binary.plist"

/usr/bin/sqlite3 "$OUT/failures.db" <<'SQL'
DROP TABLE IF EXISTS failures;
CREATE TABLE failures(id integer primary key, reason text, count integer);
INSERT INTO failures(reason, count) VALUES ('timeout', 12), ('token', 4), ('network', 2);
SQL

if command -v ffmpeg >/dev/null 2>&1; then
	ffmpeg -y -loglevel error -f lavfi -i "sine=frequency=523.25:duration=2" -c:a libmp3lame "$OUT/tone.mp3" >/dev/null
	ffmpeg -y -loglevel error -f lavfi -i "testsrc2=size=320x180:rate=24:duration=2" -f lavfi -i "sine=frequency=440:duration=2" -c:v libx264 -pix_fmt yuv420p -c:a aac -shortest "$OUT/demo.mp4" >/dev/null
fi

echo "Preview demos written to $OUT"
