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
