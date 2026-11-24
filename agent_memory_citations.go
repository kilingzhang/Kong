package main

import (
	"context"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/workbench"
	"kong/locales"
)

type agentMemoryCitationCard struct {
	open     bool
	openedAt time.Time
	read     *agentMemorySourceRead
}

type agentMemoryMarkdownAnchor struct {
	slug    string
	version uint64
}

type agentMemorySourceRead struct {
	done    bool
	sources []agentsvc.MemoryCitationSource
}

func agentMemoryCitationCount(cit *agentsvc.MemoryCitationMeta) int {
	if cit == nil {
		return 0
	}
	if len(cit.Entries) > 0 {
		return len(cit.Entries)
	}
	return len(cit.ThreadIDs)
}

func (a *app) readAgentMemorySources(card *agentMemoryCitationCard, serverID string, entries []agentsvc.MemoryCitationEntryMeta) {
	read := &agentMemorySourceRead{}
	card.read = read
	entries = slices.Clone(entries)
	client := a.serverClientFor(serverID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var sources []agentsvc.MemoryCitationSource
		if client != nil {
			if _, err := client.Call(ctx, "agent.memory_citations.read", entries, &sources); err != nil {
				sources = nil
			}
		} else if serverID == localServerID {
			sources = agentsvc.ReadMemoryCitationSources(ctx, entries)
		}
		mygo.RunOnMain(func() {
			if card.open && card.read == read {
				read.sources = sources
				read.done = true
				a.invalidateAllWindows()
			}
		})
	}()
}

func (a *app) renderAgentMemoryCitations(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, blockID, projectRoot, itemKey string, count int, cit *agentsvc.MemoryCitationMeta) {
	btn := ui.ButtonBase(c.Key("msg-cit-"+itemKey)).Height(workspaceControlSize(c, 20)).Padding(0, 8).
		Gap(4).Center().Shrink(0).Label(tx.AgentCitationsCount(count))
	card := ui.Local(btn, "memory-citations", func() agentMemoryCitationCard { return agentMemoryCitationCard{} })
	a.applyPillButtonSurface(btn, c, p, 10, card.open || btn.FocusVisible(), a.pillMotionDisabled(c), 0.96)
	btn.Children(func() {
		ui.Text(c, tx.AgentCitationsCount(count)).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
		renderAgentDisclosureChevron(c, 10, 0.68, 90, tones.Secondary)
	})
	serverID := a.blockWorkspaceServerIDByID(blockID)
	now := c.Now()
	btn.OnClick(func() {
		card.open = !card.open
		if card.open {
			card.openedAt = now
			if len(cit.Entries) > 0 {
				a.readAgentMemorySources(card, serverID, cit.Entries)
			}
		}
	})
	if !card.open && !isPhoneWorkspace(c) {
		return
	}

	surf := a.agentSurfaces(t, p)
	title := tx.AgentMemoryCitationsTitle()
	phonePopoverOrSheet(c, "memory-citations-sheet-"+blockID+"-"+itemKey, btn, &card.open, title, surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
		if !sheet {
			renderBatch1PopoverFrame(c, t, surf, panel, 344, title, btn, card.openedAt, a.agentMotionDisabled(c))
			panel.Padding(8).Gap(4).Radius(10).NoShadow().Shadow(0, 8, 24, -2, ui.RGBA(0, 0, 0, 0.20))
			ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(p.Text).Padding(1, 4)
		} else {
			ui.Row(c).FillWidth().Padding(2, 4, 4, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		_, windowHeight := c.Size()
		sc := ui.Scroll(c.Key("memory-citation-list")).Column().FillWidth().MinWidth(0).
			KeepScrollbars(true).Padding(0, 5, 0, 0).Gap(2)
		if sheet {
			sc.Grow(1).MinHeight(0)
		} else {
			sc.MaxHeight(min(272, windowHeight*0.45))
		}
		sc.Children(func() {
			divider := func() {
				ui.Box(c).FillWidth().Shrink(0).Height(0.5).Margin(0, 4).Background(surf.PopoverBorder)
			}
			for i, entry := range cit.Entries {
				if i > 0 {
					divider()
				}
				var source agentsvc.MemoryCitationSource
				if card.read != nil && i < len(card.read.sources) {
					source = card.read.sources[i]
				}
				reading := card.read != nil && !card.read.done
				a.renderAgentMemoryFile(c.Key("memory-file-"+strconv.Itoa(i)), t, p, surf, tones, tx,
					blockID, projectRoot, serverID, card, entry, source, reading)
			}
			if len(cit.ThreadIDs) > 0 {
				if len(cit.Entries) > 0 {
					divider()
				}
				ui.Text(c, tx.AgentMemoryCitationSessions()).FontSize(10).FontWeight(600).TextColor(tones.Secondary).Margin(3, 4, 0, 4)
				for i, threadID := range cit.ThreadIDs {
					a.renderAgentMemorySession(c.Key("memory-session-"+strconv.Itoa(i)), p, surf, tones, tx, blockID, serverID, card, threadID)
				}
			}
		})
	})
}

func (a *app) renderAgentMemoryFile(c *ui.Context, t *ui.Theme, p uiPalette, surf agentSurfaceSpec, tones agentTones, tx locales.Messages, blockID, projectRoot, serverID string, card *agentMemoryCitationCard, entry agentsvc.MemoryCitationEntryMeta, source agentsvc.MemoryCitationSource, reading bool) {
	excerptSize := a.scaledDocFont(11)
	ui.Column(c).FillWidth().MinWidth(0).Gap(1).Padding(2, 4, 5, 4).Children(func() {
		name := tx.AgentMemoryCitationMissingPath()
		if entry.Path != "" {
			name = path.Base(entry.Path)
		}
		content := func() {
			fileDocIcon.standardView(c, tones.Secondary)
			ui.Text(c, name).FontSize(11.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1)
			if entry.LineStart > 0 {
				lines := strconv.Itoa(entry.LineStart)
				if entry.LineEnd > entry.LineStart {
					lines += "–" + strconv.Itoa(entry.LineEnd)
				}
				ui.Text(c, lines).FontSize(10).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		}
		if source.Path != "" {
			row := ui.ButtonBase(c.Key("memory-open-source")).FillWidth().MinWidth(0).
				MinHeight(workspaceControlSize(c, 24)).Radius(5).Gap(5).AlignItems(ui.Center).
				Label(tx.AgentMemoryCitationOpenFile(name)).Tooltip(entry.Path)
			styleAgentMemoryRow(row, p, surf)
			row.Children(func() {
				content()
				renderAgentDisclosureChevron(c, 12, 0.75, 0, tones.Secondary)
			})
			row.OnClick(func() {
				card.open = false
				a.openFilePreviewFromBlock(blockID, projectRoot, filePreviewTarget{
					ServerID: serverID, Path: source.Path, Line: entry.LineStart, EndLine: entry.LineEnd, PreferSource: true,
				})
			})
		} else {
			ui.Row(c).MinHeight(24).FillWidth().MinWidth(0).Gap(5).AlignItems(ui.Center).Tooltip(entry.Path).Children(content)
		}
		if entry.Note != "" {
			ui.Text(c, entry.Note).FontSize(10).TextColor(tones.Secondary).MaxLines(3)
		}
		switch {
		case source.Excerpt != "" && isMarkdownFileExt(entry.Path):
			excerpt := ui.Column(c.Key("memory-excerpt-markdown")).FillWidth().MinWidth(0).Gap(1).Padding(2, 0, 0, 0)
			anchor := ui.Local(excerpt, "markdown-anchor", func() agentMemoryMarkdownAnchor { return agentMemoryMarkdownAnchor{} })
			services := c.Services()
			excerpt.Children(func() {
				opts := a.agentMarkdownOptions(c, t, nil, blockID, filepath.Dir(source.Path), tx, agentMarkdownExcerptStyle)
				opts.Anchor, opts.AnchorVersion = anchor.slug, anchor.version
				open := opts.OnLink
				opts.OnLink = func(dest string) {
					if strings.HasPrefix(dest, "#") {
						anchor.slug = dest
						anchor.version++
						services.Invalidate()
						return
					}
					card.open = false
					open(dest)
				}
				workbench.RenderMarkdown(c, source.Excerpt, opts, false).FillWidth().MinWidth(0)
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
			ui.Text(c, tx.FilePreviewLoading()).FontSize(10).TextColor(tones.Secondary)
		case source.Path == "":
			ui.Text(c, tx.AgentMemoryCitationUnavailable()).FontSize(10).TextColor(tones.Secondary)
		case entry.LineStart > 0:
			ui.Text(c, tx.AgentMemoryCitationRangeUnavailable()).FontSize(10).TextColor(tones.Secondary)
		}
	})
}

func (a *app) renderAgentMemorySession(c *ui.Context, p uiPalette, surf agentSurfaceSpec, tones agentTones, tx locales.Messages, blockID, serverID string, card *agentMemoryCitationCard, threadID string) {
	for _, session := range a.agent.index.Sessions {
		sid, _ := splitServerEntityID(session.ID)
		if sid != serverID || session.ActiveNativeThreadID() != threadID {
			continue
		}
		title := strings.TrimSpace(session.Title)
		if title == "" {
			title = threadID
		}
		row := ui.ButtonBase(c).FillWidth().MinWidth(0).
			MinHeight(workspaceControlSize(c, 24)).Padding(0, 4).Radius(5).Gap(5).AlignItems(ui.Center).
			Label(title).Tooltip(title)
		styleAgentMemoryRow(row, p, surf)
		row.Children(func() {
			ui.Text(c, title).FontSize(11).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1)
			renderAgentDisclosureChevron(c, 12, 0.75, 0, tones.Secondary)
		})
		row.OnClick(func() {
			card.open = false
			a.bindWorkspaceSession(session.ID, blockID)
		})
		return
	}
	services := c.Services()
	ui.Row(c).FillWidth().MinWidth(0).Padding(0, 4).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Column(c).MinWidth(0).Grow(1).Shrink(1).Gap(2).Children(func() {
			ui.Text(c, threadID).FontSize(10.5).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Tooltip(threadID)
			ui.Text(c, tx.AgentMemoryCitationSessionUnavailable()).FontSize(10).TextColor(tones.Secondary).MaxLines(2)
		})
		copyBtn := ui.ButtonBase(c.Key("memory-copy-thread-id")).Size(workspaceControlSize(c, 24), workspaceControlSize(c, 24)).
			Center().Radius(5).Shrink(0).Label(tx.AgentCopySessionID()).Tooltip(tx.AgentCopySessionID())
		styleAgentMemoryRow(copyBtn, p, surf)
		copyBtn.Children(func() { copyIcon.standardView(c, tones.Secondary) })
		copyBtn.OnClick(func() { services.WriteClipboard(threadID) })
	})
}

func styleAgentMemoryRow(row ui.Element, p uiPalette, surf agentSurfaceSpec) {
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if row.Hovered() || row.FocusVisible() {
		row.Background(surf.RowHover)
	}
}
