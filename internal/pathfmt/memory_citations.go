package pathfmt

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"kong/internal/agentproto"
)

const (
	memoryCitationReadLimit    = 1 << 20
	memoryCitationPreviewLines = 4
	memoryCitationPreviewRunes = 600
)

// ReadMemoryCitationSources resolves citations in order under the Codex memories directory.
func ReadMemoryCitationSources(ctx context.Context, entries []agentproto.MemoryCitationEntryMeta) []agentproto.MemoryCitationSource {
	if len(entries) == 0 {
		return nil
	}
	sources := make([]agentproto.MemoryCitationSource, len(entries))
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return sources
		}
		home = filepath.Join(userHome, ".codex")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return sources
	}
	codex, err := os.OpenRoot(home)
	if err != nil {
		return sources
	}
	defer codex.Close()
	memories, err := codex.OpenRoot("memories")
	if err != nil {
		return sources
	}
	defer memories.Close()

	for i, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		sources[i] = ReadMemoryCitationSourceFromRoot(memories, filepath.Join(home, "memories"), entry)
	}
	return sources
}

func ReadMemoryCitationSourceFromRoot(root *os.Root, dir string, entry agentproto.MemoryCitationEntryMeta) agentproto.MemoryCitationSource {
	if !filepath.IsLocal(entry.Path) || filepath.Clean(entry.Path) != entry.Path {
		return agentproto.MemoryCitationSource{}
	}
	info, err := root.Stat(entry.Path)
	if err != nil || !info.Mode().IsRegular() {
		return agentproto.MemoryCitationSource{}
	}
	file, err := root.Open(entry.Path)
	if err != nil {
		return agentproto.MemoryCitationSource{}
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return agentproto.MemoryCitationSource{}
	}
	source := agentproto.MemoryCitationSource{Path: filepath.Join(dir, entry.Path)}
	if entry.LineEnd == 0 {
		entry.LineEnd = entry.LineStart
	}
	if entry.LineStart < 1 || entry.LineEnd < entry.LineStart {
		return source
	}
	data, err := io.ReadAll(io.LimitReader(file, memoryCitationReadLimit+1))
	if err == nil {
		source.Excerpt, source.Truncated = memoryCitationExcerpt(data, entry.LineStart, entry.LineEnd)
	}
	return source
}

func memoryCitationExcerpt(data []byte, start, end int) (string, bool) {
	capped := len(data) > memoryCitationReadLimit
	if capped {
		data = data[:memoryCitationReadLimit]
	}
	lines := make([][]byte, 0, memoryCitationPreviewLines)
	for number := 1; len(data) > 0; number++ {
		line, rest, hasNewline := bytes.Cut(data, []byte("\n"))
		data = rest
		if !hasNewline && capped {
			break
		}
		if number < start {
			continue
		}
		if !utf8.Valid(line) || bytes.IndexByte(line, 0) >= 0 {
			return "", false
		}
		if len(lines) < memoryCitationPreviewLines {
			lines = append(lines, bytes.TrimSuffix(line, []byte("\r")))
		}
		if number == end {
			excerpt := string(bytes.Join(lines, []byte("\n")))
			runes := 0
			for index := range excerpt {
				if runes == memoryCitationPreviewRunes {
					return excerpt[:index], true
				}
				runes++
			}
			return excerpt, end-start+1 > memoryCitationPreviewLines
		}
	}
	return "", false
}
