package previewfmt

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

const NotebookMaxText = 64 * 1024
const NotebookMaxImage = 8 * 1024 * 1024

type NotebookData struct {
	Cells     []NotebookCell
	Language  string
	Title     string
	Truncated bool
}
type NotebookCell struct {
	Index   int
	Kind    string
	Source  string
	Outputs []NotebookOutput
}
type NotebookOutput struct {
	Text  string
	Image ui.ImageSource
	Error bool
}
type NotebookUIState struct{ Scroll ui.ScrollState }

// ParseNotebook accepts v4 notebooks and caps retained text across the document.
// Decode it off the UI thread together with the file's other preview data.
func ParseNotebook(text string) *NotebookData {
	var raw struct {
		Version int `json:"nbformat"`
		Cells   []struct {
			Kind    string          `json:"cell_type"`
			Source  json.RawMessage `json:"source"`
			Outputs []struct {
				Kind      string                     `json:"output_type"`
				Text      json.RawMessage            `json:"text"`
				Traceback []string                   `json:"traceback"`
				Name      string                     `json:"ename"`
				Value     string                     `json:"evalue"`
				Data      map[string]json.RawMessage `json:"data"`
			} `json:"outputs"`
		} `json:"cells"`
		Metadata struct {
			Kernel struct {
				Language    string `json:"language"`
				DisplayName string `json:"display_name"`
			} `json:"kernelspec"`
		} `json:"metadata"`
	}
	if json.Unmarshal([]byte(text), &raw) != nil || raw.Version != 4 {
		return nil
	}
	data := &NotebookData{Language: raw.Metadata.Kernel.Language, Title: raw.Metadata.Kernel.DisplayName}
	budget := NotebookMaxText
	retain := func(s string) string {
		if len(s) <= budget {
			budget -= len(s)
			return s
		}
		data.Truncated = true
		end := budget
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		budget = 0
		return s[:end]
	}
	if len(raw.Cells) > 200 {
		data.Truncated = true
		raw.Cells = raw.Cells[:200]
	}
	for i, cell := range raw.Cells {
		parsed := NotebookCell{Index: i + 1, Kind: cell.Kind, Source: retain(notebookPreviewString(cell.Source))}
		if len(cell.Outputs) > 20 {
			data.Truncated = true
			cell.Outputs = cell.Outputs[:20]
		}
		for _, output := range cell.Outputs {
			out := NotebookOutput{}
			switch output.Kind {
			case "stream":
				out.Text = notebookPreviewString(output.Text)
			case "error":
				out.Error = true
				out.Text = strings.Join(output.Traceback, "\n")
				if out.Text == "" {
					out.Text = strings.TrimSpace(output.Name + ": " + output.Value)
				}
			case "execute_result", "display_data":
				out.Text = notebookPreviewString(output.Data["text/plain"])
				// HTML remains inert text; it is never loaded into a browser surface.
				if out.Text == "" {
					out.Text = notebookPreviewString(output.Data["text/html"])
				}
				encoded := notebookPreviewString(output.Data["image/png"])
				if encoded != "" {
					if len(encoded) <= base64.StdEncoding.EncodedLen(NotebookMaxImage) {
						imageBytes, err := base64.StdEncoding.DecodeString(encoded)
						if err == nil && len(imageBytes) <= NotebookMaxImage {
							// Bound decoded pixels as well as compressed bytes before bitmap allocation.
							cfg, err := png.DecodeConfig(bytes.NewReader(imageBytes))
							if err == nil && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= 16*1024*1024 {
								out.Image, _ = ui.DecodeBitmap(imageBytes)
							} else {
								data.Truncated = true
							}
						}
					} else {
						data.Truncated = true
					}
				}
			default:
				continue
			}
			out.Text = retain(out.Text)
			if out.Text != "" || out.Image != nil {
				parsed.Outputs = append(parsed.Outputs, out)
			}
		}
		data.Cells = append(data.Cells, parsed)
	}
	return data
}

func notebookPreviewString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []string
	if json.Unmarshal(raw, &parts) == nil {
		return strings.Join(parts, "")
	}
	return ""
}

