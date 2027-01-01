package threaddetails

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// What works for a chat, and what the chat works for
// (docs/specs/session-list.md 5).

// OwnerRow says what a chat is part of and leads there.
type OwnerRow struct {
	Says string
	Icon kit.IconRef
	// Face is the picture of a Bot, in place of the icon.
	Face *kit.BotFace
	// Open is nil when there is nothing to open.
	Open func()
}

// helperGroups are the helpers of a chat by what they need: the user, nothing
// for now, or nothing any more.
type helperGroups struct {
	waiting, working, finished []*agentproto.Session
	failed                     int
	archived                   []agentproto.Session
	archivedTotal              int
}

func groupHelpers(chats agentproto.OwnedChats) helperGroups {
	g := helperGroups{archived: chats.Archived, archivedTotal: chats.ArchivedTotal}
	for _, s := range chats.Open {
		switch status := agentproto.HelperStatus(s); {
		case s.PendingCount > 0 || status == agentproto.SubagentStatusWaiting:
			g.waiting = append(g.waiting, s)
		case agentproto.IsSubagentActiveStatus(status):
			g.working = append(g.working, s)
		default:
			g.finished = append(g.finished, s)
			if status == agentproto.SubagentStatusFailed {
				g.failed++
			}
		}
	}
	slices.SortStableFunc(g.finished, func(a, b *agentproto.Session) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	return g
}

func (g helperGroups) empty() bool {
	return len(g.waiting)+len(g.working)+len(g.finished)+g.archivedTotal == 0
}

// renderOwnerSection says what the chat is part of. A run of a schedule lists
// the schedule's other runs under it.
func (ctrl *Controller) renderOwnerSection(c *ui.Context, tc *cardRenderCtx, owner OwnerRow, runs []agentproto.Session, total int) {
	p, tones, tx, blk, st := tc.p, tc.tones, tc.tx, tc.blk, tc.st
	sec := tc.beginSection("td-sec-owner-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		btn := ui.ButtonBase(c.Key("td-owner-" + blk.ID)).FillWidth().Label(owner.Says).Disabled(owner.Open == nil)
		ctrl.styleRow(c, btn, p, tc.surf, false, owner.Open == nil)
		btn.Children(func() {
			if owner.Face != nil {
				kit.RenderBotPicture(c, *owner.Face, 16)
			} else {
				owner.Icon.StandardView(c, tones.Secondary).Shrink(0)
			}
			ui.Text(c, owner.Says).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if owner.Open != nil {
				kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
			}
		})
		if owner.Open != nil {
			btn.Tooltip(tx.HelperGoToOwnerHint()).OnClick(func() {
				st.DismissTransient()
				owner.Open()
			})
		}

		earlier := slices.DeleteFunc(slices.Clone(runs), func(s agentproto.Session) bool { return s.ID == tc.sess.ID })
		if total -= len(runs) - len(earlier); len(earlier) == 0 {
			return
		}
		ctrl.sectionTitle(c, tc, tx.HelperEarlierRuns())
		shown, _ := ResolveLineageWindow(len(earlier), st.Layout.RunsVisibleCount)
		now := time.Now()
		ctrl.renderRows(c, tc, "td-runs-scroll-"+blk.ID, &st.Layout.RunsScroll, func() {
			for i := range earlier[:shown] {
				ctrl.renderHelperRow(c, tc, &earlier[i], kit.ChatTime(tx, time.UnixMilli(earlier[i].CreatedAt), now))
			}
		})
		ctrl.renderShowMore(c, tc, "td-runs-more-"+blk.ID, total-shown, &st.Layout.RunsVisibleCount)
	})
}

// renderHelpersSection lists the helpers of the chat: those that need the user,
// those at work, and folded those that are done.
func (ctrl *Controller) renderHelpersSection(c *ui.Context, tc *cardRenderCtx, g helperGroups) {
	tx, blk, st := tc.tx, tc.blk, tc.st
	sec := tc.beginSection("td-sec-helpers-" + blk.ID)
	tc.trackDynamic(sec)
	sec.Children(func() {
		title := tx.HelpersTitle()
		if all := len(g.waiting) + len(g.working); all > 0 {
			title += " · " + strconv.Itoa(all)
		}
		ctrl.sectionTitle(c, tc, title)
		if active := slices.Concat(g.waiting, g.working); len(active) > 0 {
			shown, hidden := ResolveLineageWindow(len(active), st.Layout.ActiveVisibleCount)
			ctrl.renderRows(c, tc, "td-helpers-active-"+blk.ID, &st.Layout.ActiveScroll, func() {
				for _, s := range active[:shown] {
					ctrl.renderHelperRow(c, tc, s, "")
				}
			})
			ctrl.renderShowMore(c, tc, "td-helpers-active-more-"+blk.ID, hidden, &st.Layout.ActiveVisibleCount)
		}
		total := len(g.finished) + g.archivedTotal
		if total == 0 {
			return
		}
		ctrl.renderFinishedToggle(c, tc, total, g.failed)
		if !st.MenusB.PrevAgentsExpanded {
			return
		}
		done := make([]agentproto.Session, 0, len(g.finished)+len(g.archived))
		for _, s := range g.finished {
			done = append(done, *s)
		}
		done = append(done, g.archived...)
		shown, _ := ResolveLineageWindow(len(done), st.Layout.PrevVisibleCount)
		ctrl.renderRows(c, tc, "td-helpers-done-"+blk.ID, &st.Layout.PrevScroll, func() {
			for i := range done[:shown] {
				ctrl.renderHelperRow(c, tc, &done[i], "")
			}
		})
		ctrl.renderShowMore(c, tc, "td-helpers-done-more-"+blk.ID, total-shown, &st.Layout.PrevVisibleCount)
	})
}

func (ctrl *Controller) sectionTitle(c *ui.Context, tc *cardRenderCtx, title string) {
	ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(tc.tones.Tertiary).SingleLine()
	})
}

// renderRows draws a list that scrolls by itself, or with its sheet on a phone.
func (ctrl *Controller) renderRows(c *ui.Context, tc *cardRenderCtx, key string, scroll *ui.ScrollState, rows func()) {
	if tc.inSheet {
		ui.Column(c).FillWidth().Gap(2).Children(rows)
		return
	}
	ui.Scroll(c.Key(key)).FillWidth().MaxHeight(LineageMaxListHeight).TrackScroll(scroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(rows)
	})
}

// renderShowMore shows the next ones of a list that has hidden more of them.
func (ctrl *Controller) renderShowMore(c *ui.Context, tc *cardRenderCtx, key string, hidden int, visible *int) {
	if hidden <= 0 {
		return
	}
	label := tc.tx.ShowMoreFmt(min(hidden, LineagePageCount))
	btn := ui.ButtonBase(c.Key(key)).FillWidth().Label(label)
	ctrl.styleRow(c, btn, tc.p, tc.surf, false, false)
	btn.Children(func() {
		kit.NewTabIcon.StandardView(c, tc.tones.Tertiary).Shrink(0)
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tc.tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	btn.OnClick(func() {
		*visible = cmp.Or(max(*visible, 0), LineageInitialCount) + LineagePageCount
		c.Services().Invalidate()
	})
}

// renderFinishedToggle folds and unfolds the finished helpers, and says how
// many there are and how many of them failed.
func (ctrl *Controller) renderFinishedToggle(c *ui.Context, tc *cardRenderCtx, total, failed int) {
	p, tones, tx, st := tc.p, tc.tones, tc.tx, tc.st
	open := &st.MenusB.PrevAgentsExpanded
	btn := ui.ButtonBase(c.Key("td-helpers-done-toggle-" + tc.blk.ID)).FillWidth().Label(tx.HelpersFinished()).Expanded(*open)
	ctrl.styleRow(c, btn, p, tc.surf, false, false)
	btn.Children(func() {
		kit.CheckIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, tx.HelpersFinished()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if failed > 0 {
			ui.Box(c).Padding(1, 5).Radius(99).Background(p.Danger.Alpha(.12)).Shrink(0).Children(func() {
				ui.Text(c, tx.HelpersFailedFmt(failed)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
			})
		}
		ui.Text(c, strconv.Itoa(total)).FontSize(kit.FontLabel).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine().Shrink(0)
		angle := float32(0)
		if *open {
			angle = 90
		}
		ui.Box(c).Size(12, 12).Center().Rotate(angle).Shrink(0).Children(func() {
			kit.WSChevronRightIcon.StandardView(c, tones.Tertiary)
		})
	})
	btn.OnClick(func() {
		*open = !*open
		c.Services().Invalidate()
	})
}

// renderHelperRow draws one helper on one line: its character, its name, and a
// word where the user should look. title replaces the name when it is set.
func (ctrl *Controller) renderHelperRow(c *ui.Context, tc *cardRenderCtx, sess *agentproto.Session, title string) {
	if ctrl.host.IsWorkflowSession(*sess) {
		ctrl.host.RenderWorkflowLineageRow(c, WorkflowLineageRowArgs{
			Palette: tc.p, Tones: tc.tones, Surface: tc.surf, Tx: tc.tx, BlockID: tc.blk.ID, Session: *sess,
		})
		return
	}
	p, tones, tx, blk, st := tc.p, tc.tones, tc.tx, tc.blk, tc.st
	status := agentproto.HelperStatus(sess)
	name := cmp.Or(title, helperName(tx, sess))
	btn := ui.ButtonBase(c.Key("td-helper-" + blk.ID + "-" + sess.ID)).FillWidth().Label(cleanAgentLabel(name)).
		Tooltip(cleanAgentLabel(name) + " · " + ctrl.host.SubagentStatusLabel(tx, status))
	ctrl.styleRow(c, btn, p, tc.surf, false, false)
	btn.Children(func() {
		// The character stands where other rows have their icon, and is a little
		// larger than one.
		ui.Box(c).Size(kit.UIIconSize, kit.UIIconSize).Center().Shrink(0).Children(func() {
			kit.RenderHelperFace(c, kit.HelperSeed(sess), status, 18)
		})
		if title != "" {
			ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		} else if md, ok := ctrl.renderAgentTitleLine(c, blk.ID, name, p.Text, kit.FontBody, kit.WeightMedium, 1); ok {
			md.Grow(1).Shrink(1).MinWidth(0)
		} else {
			ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		}
		word, wordTone := "", p.Warning
		switch {
		case sess.PendingCount > 0 || status == agentproto.SubagentStatusWaiting:
			word = tx.HelperNeedsYou()
		case status == agentproto.SubagentStatusFailed:
			word, wordTone = tx.HelperFailed(), p.Danger
		case agentproto.MayShowInList(sess) && agentproto.InUserList(sess):
			word, wordTone = tx.HelperInList(), tones.Tertiary
		}
		if word != "" {
			ui.Text(c, word).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(wordTone).SingleLine().Shrink(0)
		}
		kit.WSChevronRightIcon.StandardView(c, tones.Tertiary).Shrink(0)
	})
	open := func() {
		st.DismissTransient()
		ctrl.host.OpenOwnedChat(*sess, blk.ID)
		c.Services().Invalidate()
	}
	btn.OnClick(open)
	ctrl.host.AttachAdaptiveContextMenu(c, p, btn, "td-helper-menu-"+blk.ID+"-"+sess.ID, cleanAgentLabel(name), ctrl.helperActions(tx, sess, open))
}

func (ctrl *Controller) helperActions(tx locales.Messages, sess *agentproto.Session, open func()) []MenuActionItem {
	items := []MenuActionItem{{Label: tx.HelperOpenBeside(), Icon: &kit.ExternalOpenIcon, Run: open}}
	if ctrl.host.MayShowInList(*sess) {
		label, icon, in := tx.HelperShowInList(), &kit.AgentListPlusIcon, agentproto.InUserList(sess)
		if in {
			label, icon = tx.HelperTakeOutOfList(), &kit.AgentListMinusIcon
		}
		items = append(items, MenuActionItem{Label: label, Icon: icon, Run: func() { ctrl.host.SetInList(sess.ID, !in) }})
	}
	if agentproto.IsSubagentActiveStatus(agentproto.HelperStatus(sess)) {
		items = append(items, MenuActionItem{Label: tx.HelperStopHint(), Icon: &kit.AgentStopIcon, Run: func() { ctrl.host.StopSession(sess.ID) }})
	}
	return items
}

func helperName(tx locales.Messages, sess *agentproto.Session) string {
	if !sess.IsSubagent() {
		return cmp.Or(citation.PromptDisplayText(sess.Title), tx.AgentUntitledSession())
	}
	path, role := "", ""
	if m := sess.ProviderSubagent; m != nil {
		path, role = m.AgentPath, m.Role
	}
	return citation.PromptDisplayText(agentproto.FormatSubagentDisplayTitle(path, role, sess.Title, sess.ActiveNativeThreadID()))
}
