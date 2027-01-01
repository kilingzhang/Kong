package approvals

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// changedFile is a file a request changes, as its row shows it.
type changedFile struct {
	agentproto.FileChangeSummary
	path, name string // name is path in the project
	adds, dels int
	// target is the change in the file preview, for a file below root, which
	// opens says there is.
	target kit.FilePreviewTarget
	root   string
	opens  bool
}

func (cd card) fileChange() (yes, no func()) {
	body(7, func() {
		cd.reason(cd.host.ScaledDocFont(kit.FontLabel))
		cd.fileChangeDetails()
		cd.sessionWarning()
		yes, no = cd.allowOrDecline("")
	})
	return yes, no
}

// changedFiles are the files a request changes, in a project whose folder is
// root.
func changedFiles(req agentproto.PendingRequest, root string) []changedFile {
	files := make([]changedFile, 0, len(req.Changes))
	for _, ch := range req.Changes {
		f := changedFile{FileChangeSummary: ch, path: kit.FirstNonEmptyString(ch.Path, ch.MovePath), root: root}
		f.target, f.opens = kit.MakeFileChangePreviewTarget(ch, root)
		if other := kit.FirstNonEmptyString(req.GrantRoot, req.Cwd); !f.opens && other != "" && other != root {
			if target, ok := kit.MakeFileChangePreviewTarget(ch, other); ok {
				f.target, f.root, f.opens = target, other, true
			}
		}
		f.name = kit.FirstNonEmptyString(kit.RelPath(f.root, f.path), f.path)
		f.adds, f.dels = kit.EffectiveFileChangeCounts(ch)
		files = append(files, f)
	}
	return files
}

// fileChangeDetails lists the files a request changes, with a look at the first
// change, or the folder it wants to write in.
func (cd card) fileChangeDetails() {
	req := cd.req
	if len(req.Changes) == 0 {
		if folder := strings.TrimSpace(req.GrantRoot); folder != "" {
			row := ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(7), s.Gap(6), s.Align(s.Center), s.MinWidth(0))
			kit.AgentTrayFieldSurface(row, cd.dark, cd.p, cd.tones)
			row.Children(func() {
				kit.AgentFolderIcon.StandardView(cd.tones.Secondary).Style(s.NoShrink(true))
				ui.Text(pathfmt.ShortenHome(folder)).Style(s.Font(cd.mono), s.FontSize(cd.host.ScaledCardMonoFont(kit.FontLabel)), s.TextColor(cd.p.Text),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
			})
		}
		return
	}
	live.From(func() string {
		return kit.FirstNonEmptyString(cd.host.PaneProjectRoot(cd.blockID), req.GrantRoot, req.Cwd)
	}, func(root string) {
		files := changedFiles(req, root)
		cd.fileList(files)
		if len(files) > 3 {
			return
		}
		for _, f := range files {
			if strings.TrimSpace(f.Diff) != "" {
				cd.changePeek(f)
				return
			}
		}
	})
}

// openFile opens the change to f in the file preview, or says that it cannot
// where action, what the user pressed, is not to be had.
func (cd card) openFile(f changedFile, action string) {
	if f.opens {
		cd.host.OpenFilePreviewFromBlock(cd.blockID, f.root, f.target)
	} else {
		cd.host.ActionBlockedToast(action, cd.tx.AgentOpenFileBlocked())
	}
}

func (cd card) fileList(files []changedFile) {
	const bleed = 7 // the buttons at the ends reach past the text, and the list cuts what is outside it
	ui.Box().Style(s.Margin(0, -bleed), s.MinWidth(0), s.AlignSelf(s.Stretch)).Children(func() {
		cd.scroll(132).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, bleed), s.MinWidth(0)).Children(func() {
				for i, f := range files {
					if i > 0 {
						ui.Box().Style(s.Height(0.5), s.Width(s.Fill), s.Background(cd.tones.CardBorder.Alpha(0.6)))
					}
					ui.Row().Style(s.Width(s.Fill), s.Padding(2, 0), s.Gap(6), s.Wrap(true), s.Align(s.Center), s.Justify(s.SpaceBetween), s.MinWidth(0)).
						Children(func() { cd.fileRow(f) })
				}
			})
		})
	})
}

func (cd card) fileRow(f changedFile) {
	p, tones, tx := cd.p, cd.tones, cd.tx
	small, medium := cd.host.ScaledCardMonoFont(kit.FontCaption), cd.host.ScaledCardMonoFont(kit.FontLabel)
	pressable := s.Of(kit.Hovered(s.Background(cd.surf.RowHover)), s.Pressed(s.Background(p.Pressed)))
	row := ui.ButtonBase().Label(f.name).OnClick(func() {
		kit.PlayTouchHapticSelection()
		cd.openFile(f, tx.AgentOpenFileAction())
	}).Style(s.Height(touchSize(24)), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Radius(6), s.Gap(6), s.Align(s.Center), s.Justify(s.Start),
		s.MinWidth(130), s.Grow(1), s.Shrink(1))
	if f.opens {
		row.Style(pressable)
		kit.ApplyTouchPressScale(row, 0.98, false)
	}
	count := func(sign string, n int, col s.Color) {
		if n > 0 {
			ui.Text(sign+strconv.Itoa(n)).Style(s.Font(cd.mono), s.FontSize(small), s.TextColor(col), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		}
	}
	row.Children(func() {
		switch {
		case f.Kind == "add":
			kit.AgentReqPillBadge(p.SuccessContainer, s.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
		case f.Kind == "delete":
			kit.AgentReqPillBadge(p.DangerContainer, s.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
		case f.MovePath != "":
			kit.AgentReqPillBadge(p.InfoContainer, s.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
		default:
			kit.DiffIcon.StandardView(p.Info).Style(s.NoShrink(true))
		}
		kit.ToolFileIcon(f.path).StandardView(tones.Secondary).Style(s.NoShrink(true))
		ui.Text(f.name).Style(s.Font(cd.mono), s.FontSize(medium), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text),
			s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
		count("+", f.adds, p.Success)
		count("-", f.dels, p.Danger)
	})
	if !f.opens {
		return
	}
	diff := ui.ButtonBase().Label(tx.AgentReqViewDiff()).OnClick(func() {
		kit.PlayTouchHapticSelection()
		cd.openFile(f, tx.AgentReqViewDiff())
	}).Style(s.Height(touchSize(22)), s.Padding(0, 9), s.Margin(0, -7, 0, 0), s.Radius(7), s.Gap(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), pressable)
	kit.ApplyTouchPressScale(diff, 0.95, false)
	diff.Children(func() {
		ui.Text(tx.AgentReqViewDiff()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
		kit.ExternalOpenIcon.StandardView(tones.Tertiary).Style(s.NoShrink(true))
	})
}

// peek are the first lines of a change, at most four, and how many changed ones
// are not among them.
func peek(f agentproto.FileChangeSummary) (lines []kit.DiffRow, more int) {
	rows, _, _, _ := kit.ParseFileChangeDiffRows(agentproto.FileChangeMeta{Path: f.Path, Kind: f.Kind, MovePath: f.MovePath, Diff: f.Diff})
	take := func(kinds ...string) (lines []kit.DiffRow, more int) {
		for _, r := range rows {
			if r.Kind != kinds[0] && r.Kind != kinds[len(kinds)-1] {
				continue
			}
			if len(lines) < 4 {
				lines = append(lines, r)
			} else {
				more++
			}
		}
		return lines, more
	}
	if lines, more = take("add", "del"); len(lines) == 0 {
		lines, _ = take("ctx")
	}
	return lines, more
}

// changePeek shows the first lines of the change to f, and opens it.
func (cd card) changePeek(f changedFile) {
	lines, more := peek(f.FileChangeSummary)
	if len(lines) == 0 {
		return
	}
	tones := cd.tones
	tiny, small, medium := cd.host.ScaledCardMonoFont(kit.FontMicro), cd.host.ScaledCardMonoFont(kit.FontCaption), cd.host.ScaledCardMonoFont(kit.FontLabel)
	box := ui.ButtonBase().Label(f.name+" — "+cd.tx.AgentReqViewDiff()).OnClick(func() { cd.openFile(f, cd.tx.AgentReqViewDiff()) }).
		Style(s.Width(s.Fill), s.Padding(6, 7), s.Direction(s.Vertical), s.Gap(3), s.Align(s.Stretch), s.Justify(s.Start), s.MinWidth(0))
	over := box.Hovering()
	live.From(over.Get, func(over bool) { kit.AgentPixelBracketSurface(box, cd.dark, cd.p, tones, over) })
	box.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Overflow(s.Clip), s.Radius(4), s.MinWidth(0)).Children(func() {
			for _, r := range lines {
				n, sign, signCol, words, ground := r.NewLine, " ", tones.Tertiary, tones.Secondary, s.Of()
				code := strings.TrimPrefix(r.Raw, " ")
				switch r.Kind {
				case "add":
					sign, signCol, words, ground = "+", cd.p.Success, cd.p.Text, s.Background(cd.p.Success.Alpha(0.068))
					code = strings.TrimPrefix(r.Raw, "+")
				case "del":
					n, sign, signCol, words, ground = r.OldLine, "-", cd.p.Danger, cd.p.Text.Mix(cd.p.Danger, 0.25), s.Background(cd.p.Danger.Alpha(0.068))
					code = strings.TrimPrefix(r.Raw, "-")
				}
				number := ""
				if n > 0 {
					number = strconv.Itoa(n)
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(2.2, 6), s.Gap(5), s.Align(s.Center), s.MinWidth(0), ground).Children(func() {
					ui.Row().Style(s.Width(16), s.NoShrink(true), s.Justify(s.End)).Children(func() {
						ui.Text(number).Style(s.Font(cd.mono), s.FontSize(tiny), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true))
					})
					ui.Row().Style(s.Width(10), s.NoShrink(true), s.Justify(s.Center)).Children(func() {
						ui.Text(sign).Style(s.Font(cd.mono), s.FontSize(medium), s.FontWeight(kit.WeightStrong), s.TextColor(signCol), s.SingleLine(true))
					})
					ui.Text(kit.FirstNonEmptyString(code, " ")).Style(s.Font(cd.mono), s.FontSize(medium), s.TextColor(words),
						s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
				})
			}
		})
		if more > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 6), s.Gap(5), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				ui.Box().Style(s.Width(31), s.Height(1), s.NoShrink(true))
				ui.Text("… +"+strconv.Itoa(more)).Style(s.Font(cd.mono), s.FontSize(small), s.TextColor(tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true))
			})
		}
	})
}
