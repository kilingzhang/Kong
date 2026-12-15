//go:build !ios && !android

package apphub

import (
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxResultRunes caps the text a bot gets; the whole is in a file next to it.
const maxResultRunes = 60000

// Result is what an app answered, as a bot reads it.
type Result struct {
	Text  string   `json:"text"`
	Files []string `json:"files,omitempty"` // saved pictures, sound, and files
	Error bool     `json:"error,omitempty"` // the app says the call did not work
}

// result turns an app's answer into text, with everything else saved as files.
func (h *Hub) result(res *mcp.CallToolResult) (Result, error) {
	out := Result{Error: res.IsError}
	var sb strings.Builder
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(s)
		}
	}
	save := func(data []byte, mimeType, name string) error {
		path, err := h.saveFile(data, mimeType, name)
		if err == nil {
			out.Files = append(out.Files, path)
		}
		return err
	}
	for _, c := range res.Content {
		var err error
		switch c := c.(type) {
		case *mcp.TextContent:
			add(c.Text)
		case *mcp.ImageContent:
			err = save(c.Data, c.MIMEType, "")
		case *mcp.AudioContent:
			err = save(c.Data, c.MIMEType, "")
		case *mcp.ResourceLink:
			add(strings.TrimSpace(c.Name + " " + c.URI))
		case *mcp.EmbeddedResource:
			if r := c.Resource; r != nil && len(r.Blob) > 0 {
				err = save(r.Blob, r.MIMEType, r.URI)
			} else if r != nil {
				add(r.Text)
			}
		}
		if err != nil {
			return Result{}, err
		}
	}
	if sb.Len() == 0 && res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return Result{}, err
		}
		add(string(raw))
	}
	out.Text = sb.String()
	if n := utf8.RuneCountInString(out.Text); n > maxResultRunes {
		path, err := h.saveFile([]byte(out.Text), "text/plain", "")
		if err != nil {
			return Result{}, err
		}
		out.Files = append(out.Files, path)
		out.Text = agentproto.TruncateRunes(out.Text, maxResultRunes) + fmt.Sprintf("\n\n(Cut here: this is the beginning of %d characters. The whole text is in %s.)", n, path)
	}
	return out, nil
}

// saveFile keeps what an app sent under a name of its own, so nothing is replaced.
func (h *Hub) saveFile(data []byte, mimeType, name string) (string, error) {
	dir, err := h.opts.FilesDir()
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" || len(ext) > 8 || strings.ContainsAny(ext, `/\?#%: `) {
		ext = map[string]string{"text/plain": ".txt", "image/png": ".png", "image/jpeg": ".jpg", "audio/mpeg": ".mp3", "audio/wav": ".wav"}[mimeType]
		if known, _ := mime.ExtensionsByType(mimeType); ext == "" && len(known) > 0 {
			ext = known[0]
		}
	}
	f, err := os.CreateTemp(dir, "app-"+h.opts.Now().Format("20060102-150405")+"-*"+ext)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return f.Name(), err
}
