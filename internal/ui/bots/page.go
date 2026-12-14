package bots

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// PanelTitle names the bot page tab of the bot whose chat is chatSessionID.
func (ctl *Controller) PanelTitle(chatSessionID string) (string, bool) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok {
		return "", false
	}
	return e.Name, true
}

// RenderPanelSurface draws the bot page inside the right panel of the bot's chat.
func (ctl *Controller) RenderPanelSurface(c *ui.Context, p kit.Palette, chatSessionID string) {
	e, ok := ctl.host.Bots().FindByChat(chatSessionID)
	if !ok {
		ctl.renderGone(c, p)
		return
	}
	ctl.renderPage(c, p, e)
}

func (ctl *Controller) renderGone(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	ui.Column(c.Key("bot-page-gone")).Grow(1).FillWidth().Padding(32, 20).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, tx.BotsGone()).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
	})
}

type pageTab struct {
	id    string
	label string
}

func pageTabs(tx locales.Messages) []pageTab {
	return []pageTab{
		{TabInstructions, tx.BotsTabInstructions()},
		{TabRoutines, tx.BotsTabRoutines()},
		{TabWork, tx.BotsTabWork()},
		{TabSettings, tx.BotsTabSettings()},
	}
}

// renderPage draws one bot's page: header, tabs, and the active tab. On a
// phone the right panel pushes it as a full-screen page with its own back
// button.
func (ctl *Controller) renderPage(c *ui.Context, p kit.Palette, e agentchat.BotEntry) {
	tx := ctl.host.Tx(c)
	st := ctl.page(e)
	tabs := pageTabs(tx)
	idx := 0
	for i, tab := range tabs {
		if tab.id == st.Tab {
			idx = i
		}
	}
	padX := float32(16)
	ui.Column(c.Key("bot-page-" + e.ServerID + "-" + e.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		ctl.renderPageHeader(c, p, tx, e, padX)
		labels := make([]string, len(tabs))
		for i, tab := range tabs {
			labels[i] = tab.label
		}
		ui.Scroll(c.Key("bot-page-tabs-scroll")).TrackScroll(&st.TabsScroll).FillWidth().Shrink(0).
			ScrollbarAxes(true, false).Scrollbars(false).Children(func() {
			ui.Row(c).Padding(0, padX, 10, padX).Shrink(0).Children(func() {
				seg := kit.SegmentedControlBase(c, "bot-page-tabs", kit.MotionSelectionGlideAnim(kit.MotionMode(ctl.host.Motion())), 10, false, &idx, labels...)
				seg.Shrink(0)
			})
		})
		if idx >= 0 && idx < len(tabs) && tabs[idx].id != st.Tab {
			st.Tab = tabs[idx].id
			st.Scroll = ui.ScrollState{}
		}
		kit.SettingsRule(c, p)
		ui.Scroll(c.Key("bot-page-body-" + st.Tab)).TrackScroll(&st.Scroll).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(14, padX, 18, padX).Gap(12).Children(func() {
				switch st.Tab {
				case TabRoutines:
					ctl.renderRoutinesTab(c, p, tx, e, st)
				case TabWork:
					ctl.renderWorkTab(c, p, tx, e)
				case TabSettings:
					ctl.renderSettingsTab(c, p, tx, e, st)
				default:
					ctl.renderInstructionsTab(c, p, tx, e, st)
				}
			})
		})
	})
}

func (ctl *Controller) renderPageHeader(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, padX float32) {
	t := c.Theme()
	ui.Row(c.Key("bot-page-header")).FillWidth().Padding(14, padX, 12, padX).Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(40, 40).Radius(10).Center().Shrink(0).Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.07)).Children(func() {
			kit.RenderPixelBotAvatar(c, e.AvatarSeed, 28, t.Dark, p, e.Offline || !e.Enabled)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, e.Name).FontSize(15).FontWeight(600).TextColor(p.Text).SingleLine()
			sub := strings.TrimSpace(e.Role)
			if e.HostLabel != "" {
				if sub != "" {
					sub += " · "
				}
				sub += e.HostLabel
			}
			if sub != "" {
				ui.Text(c, sub).FontSize(12).TextColor(p.Muted).SingleLine()
			}
		})
		ctl.renderStatePill(c, p, tx, e)
	})
	if e.FilesRecreated {
		ui.Box(c.Key("bot-page-recreated")).FillWidth().Padding(0, padX, 10, padX).Shrink(0).Children(func() {
			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.Warning.Alpha(.10)).Border(1, p.Warning.Alpha(.28)).Children(func() {
				ui.Text(c, tx.BotsFilesRecreated()).FontSize(12).TextColor(p.Text)
			})
		})
	}
}

func stateLabel(tx locales.Messages, e agentchat.BotEntry) string {
	switch {
	case e.Offline:
		return tx.BotsOffline()
	case !e.Enabled:
		return tx.BotsStateDisabled()
	case e.State == agentproto.BotStateNeedsYou:
		return tx.BotsStateNeedsYou()
	case e.State == agentproto.BotStateWorking:
		return tx.BotsStateWorking()
	}
	return tx.BotsStateQuiet()
}

func (ctl *Controller) renderStatePill(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	t := c.Theme()
	colors := kit.SidebarSessionStatusColors(t.Dark)
	tone := p.Muted
	switch {
	case e.Offline || !e.Enabled:
	case e.State == agentproto.BotStateNeedsYou:
		tone = colors.Pending
	case e.State == agentproto.BotStateWorking:
		tone = colors.Running
	}
	label := stateLabel(tx, e)
	ui.Row(c.Key("bot-page-state")).Height(22).Padding(0, 9).Radius(11).Gap(5).AlignItems(ui.Center).Shrink(0).
		Background(tone.Alpha(.12)).Label(label).Children(func() {
		if e.State == agentproto.BotStateWorking && e.Enabled && !e.Offline {
			kit.RenderPixelOrbitSpinner(c, 10, t.Dark, kit.SidebarStatusSpritePalette(tone), kit.MotionDisabled(ctl.host.Motion(), c))
		} else {
			ui.Box(c).Size(6, 6).Radius(3).Background(tone).Shrink(0)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(tone).SingleLine()
	})
}

func (ctl *Controller) loadInstructions(e agentchat.BotEntry, st *PageState, replace bool) {
	in := &st.Instr
	if in.Loading {
		return
	}
	in.Loading = true
	ctl.host.Bots().InstructionsAsync(e.ServerID, e.ID, func(res agentproto.BotInstructionsResult, err error) {
		in.Loading = false
		if err != nil {
			in.Err = ctl.host.FormatError(err)
			return
		}
		in.Err = ""
		if replace || !in.Loaded || !in.Dirty() {
			in.Text = res.Text
		}
		in.Base = res.Text
		in.Revision = res.Revision
		in.Loaded = true
	})
}

func (ctl *Controller) saveInstructions(e agentchat.BotEntry, st *PageState, baseRevision int64) {
	in := &st.Instr
	if in.Saving {
		return
	}
	in.Saving = true
	text := in.Text
	ctl.host.Bots().SaveInstructionsAsync(e.ServerID, agentproto.BotFileSaveInput{ID: e.ID, Text: text, BaseRevision: baseRevision},
		func(res agentproto.BotRevisionResult, err error) {
			in.Saving = false
			if err != nil {
				if agentchat.IsRevisionConflict(err) {
					in.Conflict = true
					return
				}
				in.Err = ctl.host.FormatError(err)
				return
			}
			in.Err = ""
			in.Base = text
			in.Revision = res.Revision
			in.SavedAt = timeNow()
		})
}

func (ctl *Controller) renderInstructionsTab(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *PageState) {
	t := c.Theme()
	in := &st.Instr
	if !in.Loaded && !in.Loading && in.Err == "" {
		ctl.loadInstructions(e, st, false)
	}
	formNote(c, p, tx.BotsInstructionsDesc())
	_, _, cardColor, searchBg, _, _, _, _ := kit.SettingsSurfacesFor(t)
	areaBg, areaBorder := searchBg, t.Text.Alpha(.18)
	if !t.Dark {
		areaBg, areaBorder = cardColor.Mix(t.Text, .028), t.Text.Alpha(.20)
	}
	ta := ui.TextAreaBase(c.Key("bot-instructions-editor"), &in.Text).
		Label(tx.BotsTabInstructions()).Placeholder(tx.BotsInstructionsPlaceholder()).
		FillWidth().MinHeight(260).Padding(10, 12).Radius(8).
		Font(ctl.host.MonoFontFamily()).FontSize(12.5).TextColor(p.Text).
		Background(areaBg).Border(1, areaBorder).Disabled(!in.Loaded || in.Saving || e.Offline)
	if ta.Focused() {
		ta.Border(1.25, t.Accent.Alpha(.65))
		c.OnShortcut(ui.Cmd, ui.KeyS, func() {
			if in.Dirty() {
				ctl.saveInstructions(e, st, in.Revision)
			}
		})
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		status, tone := "", p.Muted
		switch {
		case in.Err != "":
			status, tone = in.Err, p.Danger
		case in.Dirty():
			status = tx.BotsUnsaved()
		case !in.SavedAt.IsZero() && timeNow().Sub(in.SavedAt) < savedNoticeFor:
			status = tx.BotsSaved()
			c.After(savedNoticeFor - timeNow().Sub(in.SavedAt))
		}
		ui.Text(c, status).FontSize(11.5).TextColor(tone).Grow(1).MinWidth(0).SingleLine()
		label := tx.BotsSave()
		if in.Saving {
			label = tx.BotsSaving()
		}
		kit.SettingsPrimaryButton(c, "bot-instructions-save", p, label).
			Disabled(!in.Dirty() || in.Saving || e.Offline).
			OnClick(func() { ctl.saveInstructions(e, st, in.Revision) })
	})
	if in.Conflict {
		ctl.renderConfirm(c, p, confirmSpec{
			key:         "bot-instructions-conflict",
			open:        &in.Conflict,
			title:       tx.BotsInstructionsConflictTitle(),
			desc:        tx.BotsInstructionsConflictDesc(),
			cancelLabel: tx.BotsLoadLatest(),
			okLabel:     tx.BotsKeepMine(),
			onCancel: func() {
				in.Conflict = false
				ctl.loadInstructions(e, st, true)
			},
			onConfirm: func() {
				in.Conflict = false
				// Keep mine: read the newest revision, then save over it.
				in.Loading = true
				ctl.host.Bots().InstructionsAsync(e.ServerID, e.ID, func(res agentproto.BotInstructionsResult, err error) {
					in.Loading = false
					if err != nil {
						in.Err = ctl.host.FormatError(err)
						return
					}
					in.Base = res.Text
					in.Revision = res.Revision
					ctl.saveInstructions(e, st, res.Revision)
				})
			},
		})
	}
}

func (ctl *Controller) renderWorkTab(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry) {
	t := c.Theme()
	sessions := ctl.host.BotWorkSessions(e.ServerID, e.ID)
	if len(sessions) == 0 {
		ui.Column(c.Key("bot-work-empty")).FillWidth().Padding(28, 0).AlignItems(ui.Center).Children(func() {
			formNote(c, p, tx.BotsWorkEmpty())
		})
		return
	}
	colors := kit.SidebarSessionStatusColors(t.Dark)
	now := c.Now()
	ui.Column(c.Key("bot-work-list")).FillWidth().Gap(2).Children(func() {
		for _, sess := range sessions {
			ctl.renderWorkRow(c, p, tx, sess, colors, now)
		}
	})
}

// renderWorkRow shows one session the bot started: title, where it runs,
// its age, and the running, waiting, or unread mark the sidebar uses.
func (ctl *Controller) renderWorkRow(c *ui.Context, p kit.Palette, tx locales.Messages, sess agentproto.Session, colors kit.SidebarSessionColors, now time.Time) {
	t := c.Theme()
	title := ctl.host.SessionTitleText(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	meta := ctl.host.SessionMeta(tx, sess)
	row := ui.ButtonBase(c.Key("bot-work-"+sess.ID)).FillWidth().MinHeight(ctl.host.TouchControlSize(c, 44)).
		Radius(9).Padding(6, 10).Gap(10).AlignItems(ui.Center).Label(title).Description(meta)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	sessID := sess.ID
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
			if meta != "" {
				ui.Text(c, meta).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, kit.FormatRelativeAge(tx, now, max(sess.UpdatedAt, sess.CreatedAt))).
				FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
			switch {
			case sess.HasActiveWork():
				ui.Box(c).Size(14, 14).Center().Children(func() {
					kit.RenderPixelOrbitSpinner(c, 11, t.Dark, kit.SidebarStatusSpritePalette(colors.Running), kit.MotionDisabled(ctl.host.Motion(), c))
				})
			case sess.PendingCount > 0:
				ui.Box(c).Size(14, 14).Center().Children(func() {
					kit.RenderPixelPendingBeacon(c, 9, t.Dark, kit.SidebarStatusSpritePalette(colors.Pending))
				})
			case sess.HasUnread && sess.Status == "error":
				ui.Box(c).Size(6, 6).Radius(3).Background(colors.Failed)
			case sess.HasUnread:
				ui.Box(c).Size(6, 6).Radius(3).Background(colors.Completed)
			}
		})
	})
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.host.OpenSession(sessID)
	})
}
