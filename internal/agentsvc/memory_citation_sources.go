package agentsvc

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	memoryCitationReadLimit    = 1 << 20
	memoryCitationPreviewLines = 4
	memoryCitationPreviewRunes = 600
)

// MemoryCitationSource describes the verified file and preview on the server host.
type MemoryCitationSource struct {
	Path      string `json:"path,omitempty"`
	Excerpt   string `json:"excerpt,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ReadMemoryCitationSources resolves citations in order under the Codex memories directory.
func ReadMemoryCitationSources(ctx context.Context, entries []MemoryCitationEntryMeta) []MemoryCitationSource {
	if len(entries) == 0 {
		return nil
	}
	sources := make([]MemoryCitationSource, len(entries))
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
		sources[i] = readMemoryCitationSource(memories, filepath.Join(home, "memories"), entry)
	}
	return sources
}

// ReadMemoryCitationSources resolves citations in order under the Codex memories directory,
// falling back to isolated Fake Agent demo assets in s.StateDir()/fake-demo-assets when needed.
func (s *Service) ReadMemoryCitationSources(ctx context.Context, entries []MemoryCitationEntryMeta) []MemoryCitationSource {
	sources := ReadMemoryCitationSources(ctx, entries)
	if s == nil || len(entries) == 0 || s.StateDir() == "" {
		return sources
	}
	demoDir := filepath.Join(s.StateDir(), "fake-demo-assets")
	demoRoot, err := os.OpenRoot(demoDir)
	if err != nil {
		return sources
	}
	defer demoRoot.Close()
	if abs, aErr := filepath.Abs(demoDir); aErr == nil {
		demoDir = abs
	}
	for i, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if sources[i].Path != "" {
			continue
		}
		sources[i] = readMemoryCitationSource(demoRoot, demoDir, entry)
	}
	return sources
}

func readMemoryCitationSource(root *os.Root, dir string, entry MemoryCitationEntryMeta) MemoryCitationSource {
	if !filepath.IsLocal(entry.Path) || filepath.Clean(entry.Path) != entry.Path {
		return MemoryCitationSource{}
	}
	info, err := root.Stat(entry.Path)
	if err != nil || !info.Mode().IsRegular() {
		return MemoryCitationSource{}
	}
	file, err := root.Open(entry.Path)
	if err != nil {
		return MemoryCitationSource{}
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return MemoryCitationSource{}
	}
	source := MemoryCitationSource{Path: filepath.Join(dir, entry.Path)}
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
