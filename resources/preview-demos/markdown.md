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
