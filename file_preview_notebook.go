package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/kongd"
	"kong/internal/workbench"
	"kong/locales"
)

const notebookPreviewMaxText = 64 * 1024
const notebookPreviewMaxImage = 8 * 1024 * 1024

type notebookPreviewData struct {
	Cells     []notebookCell
	Language  string
	Title     string
	Truncated bool
}
type notebookCell struct {
	Index   int
	Kind    string
	Source  string
	Outputs []notebookOutput
}
type notebookOutput struct {
	Text  string
	Image ui.ImageSource
	Error bool
}
type notebookUIState struct{ Scroll ui.ScrollState }

// parseNotebookPreview accepts v4 notebooks and caps retained text across the document.
// Decode it off the UI thread together with the file's other preview data.
func parseNotebookPreview(text string) *notebookPreviewData {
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
	data := &notebookPreviewData{Language: raw.Metadata.Kernel.Language, Title: raw.Metadata.Kernel.DisplayName}
	budget := notebookPreviewMaxText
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
		parsed := notebookCell{Index: i + 1, Kind: cell.Kind, Source: retain(notebookPreviewString(cell.Source))}
		if len(cell.Outputs) > 20 {
			data.Truncated = true
			cell.Outputs = cell.Outputs[:20]
		}
		for _, output := range cell.Outputs {
			out := notebookOutput{}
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
					if len(encoded) <= base64.StdEncoding.EncodedLen(notebookPreviewMaxImage) {
						imageBytes, err := base64.StdEncoding.DecodeString(encoded)
						if err == nil && len(imageBytes) <= notebookPreviewMaxImage {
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

func (a *app) renderNotebookPreviewView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, blockID, serverID, path string, data *notebookPreviewData, state *notebookUIState) {
	if data == nil || len(data.Cells) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, fileDocIcon, tx.FilePreviewNotebookEmpty(), "", nil)
		return
	}
	if state == nil {
		return
	}
	// Keep notebook options independent of the pane's standalone Markdown state.
	remoteFS := a.shouldUseRemoteFS(serverID)
	var localClient *kongd.Client
	if normalizeServerID(serverID) == localServerID && a.server.connected {
		localClient = a.server.client
	}
	options := markdown.Options{ShareSelection: false, Theme: &markdown.Theme{
		Font: a.uiFontFamily(), CodeFont: a.monoFontFamily(), FontSize: a.contentFontSize(), LineHeight: a.proseLineHeight(),
	}, LoadImage: a.newMarkdownImageLoader(serverID, localClient, filepath.Dir(path), remoteFS)}
	a.configureMarkdownMediaBlock(&options, serverID, blockID, filepath.Dir(path), remoteFS)
	nbServices := c.Services()
	a.configureMarkdownRichTokens(&options, func() ui.Services { return nbServices }, func() locales.Messages { return tx }, t.Dark, p)
	ui.Column(c.Key("fp-notebook-" + blockID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		ui.Scroll(c.Key("fp-notebook-scroll-" + blockID)).Grow(1).MinHeight(0).MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Padding(13).Gap(13).Children(func() {
				if data.Title != "" {
					ui.Text(c, data.Title).Font(a.uiFontFamily()).FontSize(12).FontWeight(500).TextColor(p.Muted)
				}
				for _, cell := range data.Cells {
					key := "fp-notebook-cell-" + blockID + strconv.Itoa(cell.Index)
					ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(8).Children(func() {
						kind := tx.FilePreviewNotebookRaw()
						switch cell.Kind {
						case "code":
							kind = tx.FilePreviewNotebookCode()
						case "markdown":
							kind = tx.FilePreviewNotebookMarkdown()
						}
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, strconv.Itoa(cell.Index)).Font(a.monoFontFamily()).FontSize(10.5).TextColor(p.Tertiary)
							renderToolCardBadge(c, p.SurfaceSubtle, p.Border, p.Muted, kind, false)
						})
						ui.Box(c.Key(key+"-source")).FillWidth().MinWidth(0).Padding(13).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
							if cell.Kind == "markdown" {
								workbench.RenderMarkdown(c, cell.Source, &options, false)
							} else {
								a.renderNotebookCode(c, t, p, cell.Source, data.Language)
							}
						})
						for i, output := range cell.Outputs {
							tone := p.Muted
							bg := p.SurfaceSubtle
							if output.Error {
								tone = p.Danger
								bg = p.Danger.Alpha(0.06)
							}
							ui.Column(c.Key(key+"-output-"+strconv.Itoa(i))).FillWidth().MinWidth(0).Padding(13).Gap(8).Radius(8).Background(bg).Border(0.5, p.Border).Children(func() {
								ui.Text(c, tx.FilePreviewNotebookOutput()).Font(a.uiFontFamily()).FontSize(10.5).TextColor(tone)
								if output.Text != "" {
									ui.Text(c, output.Text).Font(a.monoFontFamily()).FontSize(11.5).LineHeight(1.5).TextColor(tone)
								}
								if output.Image != nil {
									w, h := ui.ImageSize(output.Image)
									dispW, dispH := fitMediaBoxSize(w, h, 640, 460)
									img := ui.Image(c, output.Image).Radius(8).Fit(ui.Contain)
									if dispW > 0 && dispH > 0 {
										img.Width(dispW).MaxWidthPercent(100).MaxHeight(dispH).AspectRatio(w / h)
									} else {
										img.MaxWidthPercent(100).MaxHeight(460)
									}
								}
							})
						}
					})
				}
			})
		})
		ui.Text(c, tx.FilePreviewStatusCells(len(data.Cells))).Font(a.uiFontFamily()).FontSize(10.5).TextColor(p.Tertiary).Padding(5, 13)
	})
}

func (a *app) renderNotebookCode(c *ui.Context, t *ui.Theme, p uiPalette, source, language string) {
	extension := map[string]string{"python": "py", "javascript": "js", "typescript": "ts", "julia": "jl", "ruby": "rb", "rust": "rs", "bash": "sh", "shell": "sh"}[strings.ToLower(language)]
	if extension == "" {
		extension = strings.ToLower(language)
	}
	lang := editor.LanguageFor("cell." + extension)
	theme := appEditorTheme(t, p)
	var lexState uint64
	ui.Column(c).FillWidth().MinWidth(0).Children(func() {
		for _, line := range strings.Split(source, "\n") {
			spans, next := agentTokenizeLine(lang, theme, lexState, line, p.Text)
			lexState = next
			ui.RichText(c, spans...).Font(a.monoFontFamily()).FontSize(11.5).LineHeight(1.5).MinWidth(0)
		}
	})
}
