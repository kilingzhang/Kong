package chat

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

func agentMemoryCitationCount(cit *agentproto.MemoryCitationMeta) int {
	if cit == nil {
		return 0
	}
	if len(cit.Entries) > 0 {
		return len(cit.Entries)
	}
	return len(cit.ThreadIDs)
}

// readAgentMemorySources reads the lines that entries name on their computer,
// and hands them to then, none when that failed.
func (a *Controller) readAgentMemorySources(serverID string, entries []agentproto.MemoryCitationEntryMeta, then func([]agentproto.MemoryCitationSource)) {
	entries = slices.Clone(entries)
	hasBackend := a.gwMgr.HasControlBackendFor(serverID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var sources []agentproto.MemoryCitationSource
		if hasBackend {
			if err := a.gwMgr.CallServerNode(ctx, serverID, "agent.memory_citations.read", entries, &sources); err != nil {
				sources = nil
			}
		} else if serverID == gateway.LocalServerID && !a.Host.RuntimeReady() {
			sources = pathfmt.ReadMemoryCitationSources(ctx, entries)
		}
		a.Host.PostHubUIUpdate(func() {
			then(sources)
			a.Host.InvalidateAllWindows()
		})
	}()
}

// memoryCitations is a button under an answer that lists the notes and chats
// the agent remembered for it.
func (cp chatPane) memoryCitations(item *AgentRenderItem) {
	live.From(func() agentproto.MemoryCitationMeta {
		if item.Citations == nil {
			return agentproto.MemoryCitationMeta{}
		}
		return *item.Citations
	}, func(cit agentproto.MemoryCitationMeta) {
		if agentMemoryCitationCount(&cit) == 0 {
			return
		}
		open := kit.SheetOpen("memory-citations-" + cp.Blk.ID + "-" + item.ID)
		btn := cp.memoryButton(agentMemoryCitationCount(&cit), open)
		btn.OnClick(func() { open.Set(!open.Peek()) })
		surf, title := cp.surf(), cp.Tx.AgentMemoryCitationsTitle()
		kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
			Key: "memory-citations", Open: open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, Place: sessionPopoverPlace,
		}, func(panel ui.Element, sheet bool) {
			m := memoryList{chatPane: cp, Shut: func() { open.Set(false) }, sheet: sheet, server: cp.Host.BlockWorkspaceServerIDByID(cp.Blk.ID)}
			if sheet {
				ui.Row().Style(s.Padding(2, 4, 6, 4), s.NoShrink(true)).Children(func() {
					ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(cp.P.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
			} else {
				cp.sessionPopover(panel, 344)
				panel.Style(s.Padding(8), s.Gap(4), s.Radius(10), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Spread: -2, Color: s.RGBA(0, 0, 0, 0.20)}))
				ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(cp.P.Text), s.Padding(1, 4))
			}
			m.render(cit)
		})
	})
}

func (l look) memoryButton(count int, open *ui.Signal[bool]) ui.Element {
	p, tones := l.P, l.Tones
	high, padX, size := float32(20), float32(8), kit.FontCaption
	if kit.UsesTouchControls() {
		high, padX, size = 26, 10, kit.FontLabel
	}
	label := l.Tx.AgentCitationsCount(count)
	over := s.Of(s.Background(p.Hover), s.TextColor(p.Text))
	chosen := s.Of(s.Background(p.Accent.Alpha(0.11)), s.BorderColor(p.Accent.Alpha(0.30)), s.TextColor(p.Accent))
	btn := ui.ButtonBase().Label(label).Style(
		s.Height(high), s.PaddingX(padX), s.Radius(high/2), s.Gap(4), s.NoShrink(true), s.Background(tones.CardBg), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder),
		s.TextColor(tones.Secondary), kit.Hovered(over), s.FocusVisible(over), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)),
		kit.Holds(open.Get, chosen), s.When(open, s.FocusVisible(chosen)),
	)
	kit.ApplyTouchPressScale(btn, 0.95, kit.MotionContextDisabled())
	return btn.Children(func() {
		ui.Text(label).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
		kit.RenderDisclosureChevron(10, 0.68, 90, s.Color{})
	})
}

// memoryList is what the agent remembered, in a popover or a sheet.
type memoryList struct {
	chatPane
	Shut   func()
	sheet  bool
	server string
}

// memorySources is what was read of the notes.
type memorySources struct {
	done bool
	all  []agentproto.MemoryCitationSource
}

func (m memoryList) render(cit agentproto.MemoryCitationMeta) {
	read := memorySources{done: len(cit.Entries) == 0}
	if !read.done {
		m.readAgentMemorySources(m.server, cit.Entries, func(all []agentproto.MemoryCitationSource) { read = memorySources{true, all} })
	}
	list := ui.ScrollView().KeepScrollbars(true).Style(s.MinWidth(0))
	if m.sheet {
		list.Style(s.PaddingBottom(8), s.Gap(8), s.Grow(1), s.MinHeight(0))
	} else {
		c := ui.Current()
		list.Style(s.PaddingRight(5), s.Gap(2), s.MaxHeight(func() float32 { return min(272, c.Size().Get().Height*0.45) }))
	}
	list.Children(func() {
		divider := func() {
			if !m.sheet {
				ui.Box().Style(s.NoShrink(true), s.Height(0.5), s.MarginX(4), s.Background(m.surf().PopoverBorder))
			}
		}
		for i, entry := range cit.Entries {
			if i > 0 {
				divider()
			}
			m.file(entry, func() (source agentproto.MemoryCitationSource, reading bool) {
				if i < len(read.all) {
					source = read.all[i]
				}
				return source, !read.done
			})
		}
		if len(cit.ThreadIDs) == 0 {
			return
		}
		if len(cit.Entries) > 0 {
			divider()
		}
		size, pad, tone := kit.FontMicro, float32(3), m.Tones.Secondary
		if m.sheet {
			size, pad, tone = kit.FontLabel, 6, m.Tones.Tertiary
		}
		ui.Text(m.Tx.AgentMemoryCitationSessions()).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.TextColor(tone), s.MarginTop(pad), s.MarginX(4))
		for _, threadID := range cit.ThreadIDs {
			m.session(threadID)
		}
	})
}

// rowLook is that of what can be pressed in the list.
func (m memoryList) rowLook() s.Attr {
	over := s.Background(m.surf().RowHover)
	return s.Of(s.Hover(over), s.FocusVisible(over), s.Pressed(s.Background(m.P.Pressed)))
}

// card is the look of an entry in a sheet.
func (m memoryList) card() s.Attr {
	return s.Of(s.Radius(12), s.Background(m.P.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(m.P.Border))
}

// file is a note the agent used, with the lines it is about.
func (m memoryList) file(entry agentproto.MemoryCitationEntryMeta, now func() (source agentproto.MemoryCitationSource, reading bool)) {
	col := ui.Column().Style(s.MinWidth(0))
	size := kit.FontMicro
	if m.sheet {
		size = kit.FontLabel
		col.Style(s.Padding(10, 12), s.Gap(5), m.card())
	} else {
		col.Style(s.Gap(1), s.Padding(2, 4, 5, 4))
	}
	type state struct {
		source  agentproto.MemoryCitationSource
		reading bool
	}
	quiet := func(text string) {
		ui.Text(text).Style(s.FontSize(size), s.TextColor(m.Tones.Secondary))
	}
	col.Children(func() {
		live.From(func() state {
			source, reading := now()
			return state{source, reading}
		}, func(now state) {
			m.fileName(entry, now.source.Path)
			if entry.Note != "" {
				ui.Text(entry.Note).Style(s.FontSize(size), s.TextColor(m.Tones.Secondary), s.MaxLines(3))
			}
			switch {
			case now.source.Excerpt != "":
				m.excerpt(now.source, kit.IsMarkdownFileExt(entry.Path))
			case now.reading:
				quiet(m.Tx.FilePreviewLoading())
			case now.source.Path == "":
				quiet(m.Tx.AgentMemoryCitationUnavailable())
			case entry.LineStart > 0:
				quiet(m.Tx.AgentMemoryCitationRangeUnavailable())
			}
		})
	})
}

// fileName names a note, and opens it once it is known where it is.
func (m memoryList) fileName(entry agentproto.MemoryCitationEntryMeta, at string) {
	p, tones := m.P, m.Tones
	nameSize, lineSize, high := kit.FontLabel, kit.FontMicro, kit.WorkspaceControlSize(24)
	if m.sheet {
		nameSize, lineSize, high = kit.FontReading, kit.FontLabel, 34
	}
	name := m.Tx.AgentMemoryCitationMissingPath()
	if entry.Path != "" {
		name = path.Base(entry.Path)
	}
	content := func() {
		kit.FileDocIcon.StandardView(tones.Secondary)
		ui.Text(name).Style(s.FontSize(nameSize), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		if entry.LineStart > 0 {
			lines := strconv.Itoa(entry.LineStart)
			if entry.LineEnd > entry.LineStart {
				lines += "–" + strconv.Itoa(entry.LineEnd)
			}
			ui.Text(lines).Style(s.FontSize(lineSize), s.TextColor(tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		}
	}
	if at == "" {
		ui.Row().Tooltip(entry.Path).Style(s.MinHeight(kit.MapBoolFloat(m.sheet, 26, 24)), s.MinWidth(0), s.Gap(6)).Children(content)
		return
	}
	row := ui.ButtonBase().Label(m.Tx.AgentMemoryCitationOpenFile(name)).Tooltip(entry.Path).Style(
		s.MinWidth(0), s.MinHeight(high), s.PaddingX(4), s.Radius(7), s.Gap(6), s.Justify(s.Start), m.rowLook())
	kit.ApplyTouchPressScale(row, 0.98, kit.MotionContextDisabled())
	row.Children(func() {
		content()
		kit.RenderDisclosureChevron(12, 0.75, 0, tones.Secondary)
	}).OnClick(func() {
		m.Shut()
		m.Host.OpenFilePreviewFromBlock(m.Blk.ID, m.Root, kit.FilePreviewTarget{
			ServerID: m.server, Path: at, Line: entry.LineStart, EndLine: entry.LineEnd, PreferSource: true,
		})
	})
}

func (m memoryList) excerpt(source agentproto.MemoryCitationSource, asMarkdown bool) {
	size := m.Host.ScaledDocFont(kit.FontCaption)
	if m.sheet {
		size = m.Host.ScaledDocFont(kit.FontBody)
	}
	if !asMarkdown {
		text := source.Excerpt
		if source.Truncated {
			text += "\n…"
		}
		ui.Text(text).Selectable().Style(s.MinWidth(0), s.MaxLines(6), s.FontSize(size), s.TextColor(m.P.Text), s.PaddingTop(2))
		return
	}
	ui.Column().Style(s.MinWidth(0), s.Gap(1), s.PaddingTop(2)).Children(func() {
		opts := m.excerptMarkdown(textPlace{Block: m.Blk.ID, Root: kit.RemotePathDir(source.Path)})
		var note streamreveal.Reply
		open := opts.OnLink
		opts.OnLink = func(dest string) bool {
			if strings.HasPrefix(dest, "#") {
				note.ScrollToAnchor(dest)
				return true
			}
			m.Shut()
			return open(dest)
		}
		note = workbench.RenderMarkdown(live.Just(citation.ReadableLinks(source.Excerpt)), opts, live.Just(false))
		if source.Truncated {
			ui.Text("…").Style(s.FontSize(size), s.TextColor(m.Tones.Secondary))
		}
	})
}

// session is a chat the agent remembered, by the ID its engine knows it by.
func (m memoryList) session(threadID string) {
	known := func() agentproto.Session {
		for _, session := range m.State.Index.Sessions {
			if sid, _ := kit.SplitServerEntityID(session.ID); sid == m.server && session.ActiveNativeThreadID() == threadID {
				return agentproto.Session{ID: session.ID, Title: session.Title}
			}
		}
		return agentproto.Session{}
	}
	live.From(known, func(session agentproto.Session) {
		if session.ID == "" {
			m.unknownSession(threadID)
			return
		}
		title := citation.PromptDisplayText(session.Title)
		label := cleanAgentLabel(kit.FirstNonEmptyString(title, threadID))
		size := kit.FontCaption
		row := ui.ButtonBase().Label(label).Tooltip(label).Style(s.MinWidth(0), s.Justify(s.Start))
		if m.sheet {
			size = kit.FontBody
			row.Style(s.MinHeight(44), s.Padding(8, 12), s.Gap(8), m.card())
		} else {
			row.Style(s.MinHeight(kit.WorkspaceControlSize(24)), s.PaddingX(4), s.Radius(5), s.Gap(5))
		}
		row.Style(m.rowLook())
		kit.ApplyTouchPressScale(row, 0.98, kit.MotionContextDisabled())
		row.Children(func() {
			fills := s.Of(s.Grow(1), s.MinWidth(0))
			if title == "" {
				ui.Text(threadID).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(m.P.Text), s.SingleLine(true), fills)
			} else {
				m.AgentSessionTitleMarkdown(AgentSessionTitleMarkdownOpts{
					Session: session, Source: live.Just(title), FontSize: size, FontWeight: kit.WeightMedium, MaxLines: 1, TextColor: m.P.Text, Look: fills,
				})
			}
			kit.RenderDisclosureChevron(12, 0.75, 0, m.Tones.Secondary)
		}).OnClick(func() {
			m.Shut()
			m.BindWorkspaceSession(session.ID, m.Blk.ID)
		})
	})
}

// unknownSession is a chat that Kong does not have, whose ID can be copied.
func (m memoryList) unknownSession(threadID string) {
	titleSize, size, side, radius := kit.FontCaption, kit.FontMicro, float32(24), float32(5)
	row := ui.Row().Style(s.MinWidth(0))
	if m.sheet {
		titleSize, size, side, radius = kit.FontBody, kit.FontLabel, 34, 9
		row.Style(s.Padding(10, 12), s.Gap(8), m.card())
	} else {
		row.Style(s.PaddingX(4), s.Gap(5))
	}
	row.Children(func() {
		ui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(2)).Children(func() {
			ui.Text(threadID).Tooltip(threadID).Style(s.FontSize(titleSize), s.FontWeight(kit.WeightMedium), s.TextColor(m.P.Text), s.SingleLine(true), s.MinWidth(0))
			ui.Text(m.Tx.AgentMemoryCitationSessionUnavailable()).Style(s.FontSize(size), s.TextColor(m.Tones.Secondary), s.MaxLines(2))
		})
		label := m.Tx.AgentCopySessionID()
		btn := ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(side), s.Height(side), s.Radius(radius), s.NoShrink(true), m.rowLook())
		if m.sheet {
			btn.Style(s.Background(m.P.Text.Alpha(0.06)), s.BorderWidth(0.5), s.BorderColor(m.Tones.CardBorder))
		}
		kit.ApplyTouchPressScale(btn, 0.92, kit.MotionContextDisabled())
		btn.Children(func() { kit.CopyIcon.StandardView(m.Tones.Secondary) }).OnClick(func() {
			kit.PlayTouchHapticSuccess()
			ui.Current().WriteClipboard(threadID)
		})
	})
}
