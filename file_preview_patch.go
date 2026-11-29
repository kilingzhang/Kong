package main

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type patchPreviewData struct {
	Files                []patchFilePreview
	Additions, Deletions int
	Raw                  string
}

type patchFilePreview struct {
	OldPath, NewPath, DisplayPath, Status string
	Additions, Deletions                  int
	Rows                                  []agentDiffRow
	HasHunks                              bool
}

type patchUIState struct {
	Selected int
	Scroll   ui.ScrollState
	SoftWrap bool
	RowH     float32
}

func patchPreviewUnquotePath(s string) string {
	if decoded, err := strconv.Unquote(s); err == nil {
		return decoded
	}
	return s
}

func patchPreviewPath(s string) string {
	s = patchPreviewUnquotePath(strings.SplitN(s, "\t", 2)[0])
	if s == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(s, "a/") || strings.HasPrefix(s, "b/") {
		s = s[2:]
	}
	return s
}

func parsePatchPreview(text string) *patchPreviewData {
	data := &patchPreviewData{Raw: text}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var file *patchFilePreview
	var body []string
	inHunk, sawOld := false, false
	flush := func() {
		if file == nil {
			return
		}
		file.Rows, file.HasHunks = parseUnifiedDiffRows(strings.Join(body, "\n"))
		for _, row := range file.Rows {
			if row.kind == "add" {
				file.Additions++
			}
			if row.kind == "del" {
				file.Deletions++
			}
		}
		file.DisplayPath = file.NewPath
		if file.DisplayPath == "" {
			file.DisplayPath = file.OldPath
		}
		data.Additions += file.Additions
		data.Deletions += file.Deletions
		data.Files = append(data.Files, *file)
	}
	start := func() {
		flush()
		file = &patchFilePreview{Status: "modify"}
		body = nil
		inHunk = false
		sawOld = false
	}
	for i, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			start()
			// Git quotes paths containing special characters. Split on the destination prefix,
			// rather than whitespace, so ordinary paths containing spaces remain intact.
			pair := strings.TrimPrefix(line, "diff --git ")
			sep := strings.LastIndex(pair, " b/")
			if sep < 0 {
				sep = strings.LastIndex(pair, ` "b/`)
			}
			if sep >= 0 {
				file.OldPath = patchPreviewPath(pair[:sep])
				file.NewPath = patchPreviewPath(pair[sep+1:])
			}
			continue
		}
		if strings.HasPrefix(line, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ") && (!inHunk || patchPreviewHunkComplete(body)) {
			if file == nil || sawOld {
				start()
			}
			file.OldPath = patchPreviewPath(line[4:])
			sawOld = true
			inHunk = false
			continue
		}
		if file == nil {
			continue
		}
		if !inHunk {
			switch {
			case strings.HasPrefix(line, "+++ "):
				file.NewPath = patchPreviewPath(line[4:])
				if file.OldPath == "" {
					file.Status = "add"
				} else if file.NewPath == "" {
					file.Status = "delete"
				}
			case strings.HasPrefix(line, "new file mode "):
				file.Status = "add"
				file.OldPath = ""
			case strings.HasPrefix(line, "deleted file mode "):
				file.Status = "delete"
				file.NewPath = ""
			case strings.HasPrefix(line, "rename from "):
				file.OldPath = patchPreviewUnquotePath(line[12:])
				file.Status = "rename"
			case strings.HasPrefix(line, "rename to "):
				file.NewPath = patchPreviewUnquotePath(line[10:])
				file.Status = "rename"
			case strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch":
				file.Status = "binary"
				body = append(body, line)
			}
		}
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
		}
		if inHunk && (strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, " ")) {
			body = append(body, line)
		}
	}
	flush()
	return data
}

// A following ---/+++ pair is a new file only after the preceding hunk is complete.
func patchPreviewHunkComplete(lines []string) bool {
	old, next := 0, 0
	for _, line := range lines {
		if strings.HasPrefix(line, "@@ ") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				return false
			}
			count := func(s string) int {
				parts := strings.Split(s[1:], ",")
				if len(parts) == 1 {
					return 1
				}
				n, _ := strconv.Atoi(parts[1])
				return n
			}
			old, next = count(fields[1]), count(fields[2])
		} else if strings.HasPrefix(line, "-") {
			old--
		} else if strings.HasPrefix(line, "+") {
			next--
		} else if strings.HasPrefix(line, " ") {
			old--
			next--
		}
	}
	return old <= 0 && next <= 0
}

func patchHunkLabel(raw string) string {
	if strings.HasPrefix(raw, "@@") {
		rest := raw[2:]
		if idx := strings.Index(rest, "@@"); idx >= 0 {
			return "@@" + rest[:idx+2]
		}
	}
	return raw
}

func (a *app) renderPatchPreviewView(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, data *patchPreviewData, state *patchUIState) {
	if data == nil || len(data.Files) == 0 {
		a.renderFilePreviewEmptyCard(c, p, tx, agentDiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
		return
	}
	if state == nil {
		return
	}
	if state.Selected < 0 || state.Selected >= len(data.Files) {
		state.Selected = 0
	}
	services := c.Services()
	tones := a.agentChatTones(t, p)
	ct := a.agentCardColors(t, p, tones)
	ui.Column(c.Key("patch-" + blockID)).Fill().MinWidth(0).MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.FilePreviewPatchLabel()).TextColor(p.Text).FontSize(12)
			ui.Text(c, tx.FilePreviewPatchFiles(len(data.Files))).TextColor(p.Muted).FontSize(11)
			ui.Text(c, "+"+strconv.Itoa(data.Additions)).TextColor(p.Success).FontSize(11)
			ui.Text(c, "-"+strconv.Itoa(data.Deletions)).TextColor(p.Danger).FontSize(11)
			ui.Box(c).Grow(1)
			b := ui.ButtonBase(c.Key("patch-wrap-"+blockID)).Size(24, 24).Radius(6).Center().Label(tx.FilePreviewToggleWrap())
			tone := p.Muted
			if state.SoftWrap {
				b.Background(p.AccentContainer)
				tone = p.AccentOnContainer
			}
			b.Children(func() { kit.WrapLinesIcon.ActionView(c, tone) })
			b.OnClick(func() { state.SoftWrap = !state.SoftWrap; services.Invalidate() })
		})
		if len(data.Files) > 1 {
			ui.Row(c).FillWidth().Wrap().Gap(4).Padding(4, 12).Children(func() {
				for i, f := range data.Files {
					uiChip := ui.ButtonBase(c.Key("patch-file-"+blockID+"-"+strconv.Itoa(i))).Padding(4, 8).Radius(6).Gap(4).Label(pathfmt.ShortenHome(f.DisplayPath))
					if i == state.Selected {
						uiChip.Background(p.AccentContainer)
					} else {
						uiChip.Background(p.SurfaceSubtle)
					}
					uiChip.Children(func() {
						ui.Text(c, pathfmt.ShortenHome(f.DisplayPath)).FontSize(11).TextColor(p.Text).SingleLine()
						ui.Row(c).Gap(2).Children(func() {
							if f.Additions > 0 {
								ui.Text(c, "+"+strconv.Itoa(f.Additions)).FontSize(10).TextColor(p.Success).SingleLine()
							}
							if f.Deletions > 0 {
								ui.Text(c, "-"+strconv.Itoa(f.Deletions)).FontSize(10).TextColor(p.Danger).SingleLine()
							}
						})
					})
					uiChip.OnClick(func() { state.Selected = i; state.Scroll = ui.ScrollState{}; services.Invalidate() })
				}
			})
		}
		f := data.Files[state.Selected]
		ui.Row(c).FillWidth().Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, pathfmt.ShortenHome(f.DisplayPath)).Font(a.monoFontFamily()).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
			switch f.Status {
			case "add":
				agentReqPillBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
			case "delete":
				agentReqPillBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
			case "rename":
				agentReqPillBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
			}
		})
		var sc ui.Element
		if state.SoftWrap {
			sc = ui.Scroll(c.Key("patch-scroll-" + blockID + "-" + strconv.Itoa(state.Selected)))
		} else {
			sc = ui.ScrollBoth(c.Key("patch-scroll-" + blockID + "-" + strconv.Itoa(state.Selected)))
		}
		sc.Grow(1).MinHeight(0).MinWidth(0).FillWidth().TrackScroll(&state.Scroll).ScrollbarAxes(!state.SoftWrap, true).Children(func() {
			col := ui.Column(c.Key("patch-col-" + blockID + "-" + strconv.Itoa(state.Selected))).MinWidthPercent(100).Selectable()
			a.attachPanelSelectable(c, blockID, textSelectionSource{Kind: "diff", FilePath: f.DisplayPath}, col)
			if state.SoftWrap {
				col.FillWidth().MinWidth(0)
			}
			scViewH := sc.LayoutBounds().H
			rowH := state.RowH
			if rowH < 16 {
				rowH = max(float32(20), a.scaledCardMonoFont(12)*1.45+4)
			}
			col.Children(func() {
				firstRow, lastRow := 0, len(f.Rows)
				var topPadH, botPadH float32
				if !state.SoftWrap && len(f.Rows) > 60 && scViewH > 0 {
					var active bool
					firstRow, lastRow, topPadH, botPadH, active = virtualRowRange(state.Scroll.Y, scViewH, 0, rowH, 0, len(f.Rows), max(300, scViewH*0.6))
					if active && firstRow == lastRow {
						if topPadH > 0 {
							ui.Box(c.Key("patch-vpad-all-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
						}
						return
					}
				}
				if topPadH > 0 {
					ui.Box(c.Key("patch-vpad-top-" + blockID)).FillWidth().Height(topPadH).Shrink(0)
				}
				measured := false
				monoFont := a.monoFontFamily()
				monoSz := a.scaledCardMonoFont(12)
				for idx := firstRow; idx < lastRow; idx++ {
					row := f.Rows[idx]
					bg, fg := ui.Color{}, tones.Secondary
					switch row.kind {
					case "hunk":
						bg = ct.HunkBg
						fg = tones.Tertiary
					case "add":
						bg = ct.AddBg
						fg = p.Text
					case "del":
						bg = ct.DelBg
						fg = p.Text.Mix(p.Danger, 0.2)
					}
					if row.kind == "hunk" {
						label := patchHunkLabel(row.raw)
						ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Children(func() {
							ui.Text(c, label).Font(monoFont).FontSize(monoSz).TextColor(fg).
								SingleLine().Ellipsis("…").Tooltip(row.raw).MinWidth(0)
						})
						continue
					}
					rowEl := ui.Row(c).FillWidth().Background(bg).Padding(2, 8).Gap(8)
					rowEl.Children(func() {
						if f.HasHunks {
							for _, n := range []int{row.oldLine, row.newLine} {
								s := ""
								if n > 0 {
									s = strconv.Itoa(n)
								}
								ui.Text(c, s).Width(35).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).TextAlign(ui.End)
							}
						}
						text := ui.Text(c, row.raw).Font(monoFont).FontSize(monoSz).TextColor(fg)
						if state.SoftWrap {
							text.Grow(1).MinWidth(0)
						} else {
							text.SingleLine().Shrink(0)
						}
					})
					if !measured && !state.SoftWrap {
						if h := rowEl.LayoutBounds().H; h >= 16 && h <= 48 {
							state.RowH = h
							measured = true
						}
					}
				}
				if botPadH > 0 {
					ui.Box(c.Key("patch-vpad-bot-" + blockID)).FillWidth().Height(botPadH).Shrink(0)
				}
			})
		})
	})
}
