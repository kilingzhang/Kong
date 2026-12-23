package chat

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

type AgentMemoryCitationCard struct {
	Open     bool
	OpenedAt time.Time
	read     *agentMemorySourceRead
}

type agentMemoryMarkdownAnchor struct {
	slug    string
	version uint64
}

type agentMemorySourceRead struct {
	done    bool
	sources []agentproto.MemoryCitationSource
}

func agentMemoryCitationCount(cit *agentproto.MemoryCitationMeta) int {
	if cit == nil {
		return 0
	}
	if len(cit.Entries) > 0 {
		return len(cit.Entries)
	}
	return len(cit.ThreadIDs)
}

func (a *Controller) readAgentMemorySources(card *AgentMemoryCitationCard, serverID string, entries []agentproto.MemoryCitationEntryMeta) {
	read := &agentMemorySourceRead{}
	card.read = read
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
			if card.Open && card.read == read {
				read.sources = sources
				read.done = true
				a.Host.InvalidateAllWindows()
			}
		})
	}()
}

func (a *Controller) renderAgentMemoryCitations(c *ui.Context, args agentMemoryCiteArgs) {
	t, p, tones, tx, blockID, projectRoot, itemKey, count, cit :=
		args.T, args.P, args.Tones, args.Tx, args.BlockID, args.ProjectRoot, args.itemKey, args.count, args.cit
	touch := kit.UsesTouchControls(c)
	disableMotion := a.Host.AgentMotionDisabled(c)
	citH := float32(20)
	citPadX := float32(8)
	citFont := kit.FontCaption
	if touch {
		citH = 26
		citPadX = 10
		citFont = kit.FontLabel
	}
	btn := ui.ButtonBase(c.Key("msg-cit-"+itemKey)).Height(citH).Padding(0, citPadX).Radius(citH / 2).
		Gap(4).Center().Shrink(0).Label(tx.AgentCitationsCount(count))
	card := ui.Local(btn, "memory-citations", func() AgentMemoryCitationCard { return AgentMemoryCitationCard{} })
	fg := tones.Secondary
	switch {
	case card.Open:
		btn.Background(p.Accent.Alpha(0.11)).Border(0.5, p.Accent.Alpha(0.30))
		fg = p.Accent
	case btn.Pressed():
		btn.Background(p.Pressed).Border(0.5, tones.CardBorder)
		fg = p.Text
	case kit.TouchHover(c, btn) || btn.FocusVisible():
		btn.Background(p.Hover).Border(0.5, tones.CardBorder)
		fg = p.Text
	default:
		btn.Background(tones.CardBg).Border(0.5, tones.CardBorder)
	}
	kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
	btn.Children(func() {
		ui.Text(c, tx.AgentCitationsCount(count)).FontSize(citFont).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
		kit.RenderDisclosureChevron(c, 10, 0.68, 90, fg)
	})
	serverID := a.Host.BlockWorkspaceServerIDByID(blockID)
	now := c.Now()
	btn.OnClick(func() {
		card.Open = !card.Open
		if card.Open {
			card.OpenedAt = now
			if len(cit.Entries) > 0 {
				a.readAgentMemorySources(card, serverID, cit.Entries)
			}
		}
	})
	if !card.Open && !kit.IsPhoneWorkspace(c) {
		return
	}

	surf := a.Host.AgentSurfaces(t, p)
	title := tx.AgentMemoryCitationsTitle()
	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{Key: "memory-citations-sheet-" + blockID + "-" + itemKey, Open: &card.Open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
		if !sheet {
			renderSessionActionPopoverFrame(c, t, surf, panel, 344, title, btn)
			panel.Padding(8).Gap(4).Radius(10).NoShadow().Shadow(0, 8, 24, -2, ui.RGBA(0, 0, 0, 0.20))
			ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).Padding(1, 4)
		} else {
			ui.Row(c).FillWidth().Padding(2, 4, 6, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		_, windowHeight := c.Size()
		sc := ui.Scroll(c.Key("memory-citation-list")).Column().FillWidth().MinWidth(0).
			KeepScrollbars(true).Padding(0, 5, 0, 0).Gap(2)
		if sheet {
			sc.Padding(0, 0, 8, 0).Gap(8).Grow(1).MinHeight(0)
		} else {
			sc.MaxHeight(min(272, windowHeight*0.45))
		}
		sc.Children(func() {
			divider := func() {
				if sheet {
					return
				}
				ui.Box(c).FillWidth().Shrink(0).Height(0.5).Margin(0, 4).Background(surf.PopoverBorder)
			}
			for i, entry := range cit.Entries {
				if i > 0 {
					divider()
				}
				var source agentproto.MemoryCitationSource
				if card.read != nil && i < len(card.read.sources) {
					source = card.read.sources[i]
				}
				reading := card.read != nil && !card.read.done
				a.RenderAgentMemoryFile(c.Key("memory-file-"+strconv.Itoa(i)), AgentMemoryFileArgs{
					T: t, P: p, Surf: surf, Tones: tones, Tx: tx,
					BlockID: blockID, ProjectRoot: projectRoot, ServerID: serverID,
					Card: card, Entry: entry, Source: source, reading: reading, sheet: sheet,
				})
			}
			if len(cit.ThreadIDs) > 0 {
				if len(cit.Entries) > 0 {
					divider()
				}
				hdrFont := kit.FontMicro
				hdrPad := float32(3)
				hdrColor := tones.Secondary
				if sheet {
					hdrFont = kit.FontLabel
					hdrPad = 6
					hdrColor = tones.Tertiary
				}
				ui.Text(c, tx.AgentMemoryCitationSessions()).FontSize(hdrFont).FontWeight(kit.WeightStrong).TextColor(hdrColor).Margin(hdrPad, 4, 0, 4)
				for i, threadID := range cit.ThreadIDs {
					a.renderAgentMemorySession(c.Key("memory-session-"+strconv.Itoa(i)), agentMemoryCiteArgs{
						P: p, Surf: surf, Tones: tones, Tx: tx,
						BlockID: blockID, ServerID: serverID, Card: card, threadID: threadID, sheet: sheet,
					})
				}
			}
		})
	})
}

type AgentMemoryFileArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Surf        kit.AgentSurfaceSpec
	Tones       kit.AgentTones
	Tx          locales.Messages
	BlockID     string
	ProjectRoot string
	ServerID    string
	Card        *AgentMemoryCitationCard
	Entry       agentproto.MemoryCitationEntryMeta
	Source      agentproto.MemoryCitationSource
	reading     bool
	sheet       bool
}

func (a *Controller) RenderAgentMemoryFile(c *ui.Context, args AgentMemoryFileArgs) {
	t, p, surf, tones, tx := args.T, args.P, args.Surf, args.Tones, args.Tx
	blockID, projectRoot, serverID := args.BlockID, args.ProjectRoot, args.ServerID
	card, entry, source, reading, sheet := args.Card, args.Entry, args.Source, args.reading, args.sheet
	excerptSize := a.Host.ScaledDocFont(kit.FontCaption)
	nameSize := kit.FontLabel
	metaSize := kit.FontMicro
	if sheet {
		excerptSize = a.Host.ScaledDocFont(kit.FontBody)
		nameSize = kit.FontReading
		metaSize = kit.FontLabel
	}
	col := ui.Column(c).FillWidth().MinWidth(0)
	if sheet {
		col.Padding(10, 12).Gap(5).Radius(12).Background(p.SurfaceSubtle).Border(0.5, p.Border)
	} else {
		col.Gap(1).Padding(2, 4, 5, 4)
	}
	col.Children(func() {
		name := tx.AgentMemoryCitationMissingPath()
		if entry.Path != "" {
			name = path.Base(entry.Path)
		}
		content := func() {
			kit.FileDocIcon.StandardView(c, tones.Secondary)
			ui.Text(c, name).FontSize(nameSize).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1)
			if entry.LineStart > 0 {
				lines := strconv.Itoa(entry.LineStart)
				if entry.LineEnd > entry.LineStart {
					lines += "–" + strconv.Itoa(entry.LineEnd)
				}
				ui.Text(c, lines).FontSize(metaSize).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		}
		if source.Path != "" {
			rowH := kit.WorkspaceControlSize(c, 24)
			if sheet {
				rowH = 34
			}
			row := ui.ButtonBase(c.Key("memory-open-source")).FillWidth().MinWidth(0).
				MinHeight(rowH).Padding(0, 4).Radius(7).Gap(6).AlignItems(ui.Center).
				Label(tx.AgentMemoryCitationOpenFile(name)).Tooltip(entry.Path)
			styleAgentMemoryRow(row, p, surf)
			kit.ApplyTouchPressScale(c, row, 0.98, a.Host.AgentMotionDisabled(c))
			row.Children(func() {
				content()
				kit.RenderDisclosureChevron(c, 12, 0.75, 0, tones.Secondary)
			})
			row.OnClick(func() {
				card.Open = false
				a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, kit.FilePreviewTarget{
					ServerID: serverID, Path: source.Path, Line: entry.LineStart, EndLine: entry.LineEnd, PreferSource: true,
				})
			})
		} else {
			rowMinH := float32(24)
			if sheet {
				rowMinH = 26
			}
			ui.Row(c).MinHeight(rowMinH).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Tooltip(entry.Path).Children(content)
		}
		if entry.Note != "" {
			ui.Text(c, entry.Note).FontSize(metaSize).TextColor(tones.Secondary).MaxLines(3)
		}
		switch {
		case source.Excerpt != "" && kit.IsMarkdownFileExt(entry.Path):
			excerpt := ui.Column(c.Key("memory-excerpt-markdown")).FillWidth().MinWidth(0).Gap(1).Padding(2, 0, 0, 0)
			anchor := ui.Local(excerpt, "markdown-anchor", func() agentMemoryMarkdownAnchor { return agentMemoryMarkdownAnchor{} })
			services := c.Services()
			excerpt.Children(func() {
				opts := a.AgentMarkdownOptions(c, t, nil, blockID, kit.RemotePathDir(source.Path), tx, agentMarkdownExcerptStyle)
				opts.Anchor, opts.AnchorVersion = anchor.slug, anchor.version
				open := opts.OnLink
				opts.OnLink = func(dest string) {
					if strings.HasPrefix(dest, "#") {
						anchor.slug = dest
						anchor.version++
						services.Invalidate()
						return
					}
					card.Open = false
					open(dest)
				}
				workbench.RenderMarkdown(c, citation.ReadableLinks(source.Excerpt), opts, false).FillWidth().MinWidth(0)
				if source.Truncated {
					ui.Text(c, "…").FontSize(excerptSize).TextColor(tones.Secondary)
				}
			})
		case source.Excerpt != "":
			excerpt := source.Excerpt
			if source.Truncated {
				excerpt += "\n…"
			}
			ui.Text(c, excerpt).FillWidth().MinWidth(0).MaxLines(6).Selectable().FontSize(excerptSize).
				TextColor(p.Text).Padding(2, 0, 0, 0)
		case reading:
			ui.Text(c, tx.FilePreviewLoading()).FontSize(metaSize).TextColor(tones.Secondary)
		case source.Path == "":
			ui.Text(c, tx.AgentMemoryCitationUnavailable()).FontSize(metaSize).TextColor(tones.Secondary)
		case entry.LineStart > 0:
			ui.Text(c, tx.AgentMemoryCitationRangeUnavailable()).FontSize(metaSize).TextColor(tones.Secondary)
		}
	})
}

func (a *Controller) renderAgentMemorySession(c *ui.Context, args agentMemoryCiteArgs) {
	p, surf, tones, tx, blockID, serverID, card, threadID, sheet :=
		args.P, args.Surf, args.Tones, args.Tx, args.BlockID, args.ServerID, args.Card, args.threadID, args.sheet
	sessTitleSize := kit.FontCaption
	sessSubSize := kit.FontMicro
	if sheet {
		sessTitleSize = kit.FontBody
		sessSubSize = kit.FontLabel
	}
	for _, session := range a.State.Index.Sessions {
		sid, _ := kit.SplitServerEntityID(session.ID)
		if sid != serverID || session.ActiveNativeThreadID() != threadID {
			continue
		}
		title := citation.PromptDisplayText(session.Title)
		if title == "" {
			title = threadID
		}
		label := cleanAgentLabel(title)
		row := ui.ButtonBase(c).FillWidth().MinWidth(0).
			Label(label).Tooltip(label)
		if sheet {
			row.MinHeight(44).Padding(8, 12).Radius(12).Gap(8).AlignItems(ui.Center).
				Background(p.SurfaceSubtle).Border(0.5, p.Border)
		} else {
			row.MinHeight(kit.WorkspaceControlSize(c, 24)).Padding(0, 4).Radius(5).Gap(5).AlignItems(ui.Center)
		}
		styleAgentMemoryRow(row, p, surf)
		kit.ApplyTouchPressScale(c, row, 0.98, a.Host.AgentMotionDisabled(c))
		row.Children(func() {
			if strings.TrimSpace(session.Title) == "" {
				ui.Text(c, title).FontSize(sessTitleSize).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1)
			} else {
				a.AgentSessionTitleMarkdown(c, AgentSessionTitleMarkdownOpts{
					Session: session, Source: title,
					FontSize: sessTitleSize, FontWeight: kit.WeightMedium, MaxLines: 1, TextColor: p.Text,
				}).
					Grow(1).Shrink(1).MinWidth(0)
			}
			kit.RenderDisclosureChevron(c, 12, 0.75, 0, tones.Secondary)
		})
		row.OnClick(func() {
			card.Open = false
			a.BindWorkspaceSession(session.ID, blockID)
		})
		return
	}
	services := c.Services()
	row := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center)
	if sheet {
		row.Padding(10, 12).Gap(8).Radius(12).Background(p.SurfaceSubtle).Border(0.5, p.Border)
	} else {
		row.Padding(0, 4).Gap(5)
	}
	row.Children(func() {
		ui.Column(c).MinWidth(0).Grow(1).Shrink(1).Gap(2).Children(func() {
			ui.Text(c, threadID).FontSize(sessTitleSize).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(threadID)
			ui.Text(c, tx.AgentMemoryCitationSessionUnavailable()).FontSize(sessSubSize).TextColor(tones.Secondary).MaxLines(2)
		})
		copySize := float32(24)
		copyR := float32(5)
		if sheet {
			copySize = 34
			copyR = 9
		}
		copyBtn := ui.ButtonBase(c.Key("memory-copy-thread-id")).Size(copySize, copySize).
			Center().Radius(copyR).Shrink(0).Label(tx.AgentCopySessionID()).Tooltip(tx.AgentCopySessionID())
		if sheet {
			copyBtn.Background(p.Text.Alpha(0.06)).Border(0.5, tones.CardBorder)
		}
		styleAgentMemoryRow(copyBtn, p, surf)
		kit.ApplyTouchPressScale(c, copyBtn, 0.92, a.Host.AgentMotionDisabled(c))
		copyBtn.Children(func() { kit.CopyIcon.StandardView(c, tones.Secondary) })
		copyBtn.OnClick(func() {
			a.Host.TouchHapticSuccess(c)
			services.WriteClipboard(threadID)
		})
	})
}

func styleAgentMemoryRow(row ui.Element, p kit.Palette, surf kit.AgentSurfaceSpec) {
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if row.Hovered() || row.FocusVisible() {
		row.Background(surf.RowHover)
	}
}
