package threaddetails

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What works for a chat, and what the chat works for
// (docs/specs/session-list.md 5).

// OwnerRow says what a chat is part of and leads there.
type OwnerRow struct {
	Says string
	Icon kit.IconRef
	// Face is the picture of a Bot, in place of the icon.
	Face kit.BotFace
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
func (ctrl *Controller) renderOwnerSection(tc *cardRenderCtx, owner func() OwnerRow, runs func() []agentproto.Session, total func() int) {
	live.View(func() {
		p, tones, tx, blk, st := tc.p, tc.tones, tc.tx, tc.blk, tc.st
		sec := tc.beginSection("td-sec-owner-" + blk.ID)
		tc.trackDynamic(sec)
		sec.Children(func() {
			btn := ui.ButtonBase().Key("td-owner-" + blk.ID).Style(style.Width(style.Fill)).Label(live.Of(func() string { return owner().Says })).Disabled(live.Of(func() bool { return owner().Open == nil }))
			ctrl.styleRow(btn, p, tc.surf, false, live.Read(func() bool { return owner().Open == nil }))
			btn.Children(func() {
				live.Show(func() bool { return owner().Face.ID != "" }, func() {
					live.View(func() {
						kit.RenderBotPicture(live.Read(func() kit.BotFace { return owner().Face }), 16)
					})
				}, func() {
					live.View(func() {
						live.Read(func() kit.IconRef { return owner().Icon }).StandardView(tones.Secondary).Style(style.NoShrink(true))
					})
				})
				ui.Text(live.Of(func() string { return owner().Says })).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
				live.Show(func() bool { return owner().Open != nil }, func() {
					kit.WSChevronRightIcon.StandardView(tones.Tertiary).Style(style.NoShrink(true))
				})
			})
			if live.Read(func() bool { return owner().Open != nil }) {
				btn.Tooltip(tx.HelperGoToOwnerHint()).OnClick(func() {
					st.DismissTransient()
					owner().Open()
				})
			}

			earlier := live.Memo(func() []agentproto.Session {
				return slices.DeleteFunc(slices.Clone(runs()), func(s agentproto.Session) bool { return s.ID == tc.sess().ID })
			})
			live.Show(func() bool { return len(earlier()) > 0 }, func() {
				ctrl.sectionTitle(tc, tx.HelperEarlierRuns())
				shown := live.Read(func() int {
					shown, _ := ResolveLineageWindow(len(earlier()), st.Layout.RunsVisibleCount)
					return shown
				})
				ctrl.renderRows(tc, "td-runs-scroll-"+blk.ID, &st.Layout.RunsScroll, func() {
					for i := range shown {
						sess := nth(earlier, i)
						ctrl.renderHelperRow(tc, sess, live.Of(func() string { return kit.ChatTime(tx, time.UnixMilli(sess().CreatedAt), time.Now()) }))
					}
				})
				ctrl.renderShowMore(tc, "td-runs-more-"+blk.ID, live.Read(func() int { return total() - (len(runs()) - len(earlier())) - shown }), &st.Layout.RunsVisibleCount)
			})
		})
	})
}

// renderHelpersSection lists the helpers of the chat: those that need the user,
// those at work, and folded those that are done.
func (ctrl *Controller) renderHelpersSection(tc *cardRenderCtx, g func() helperGroups) {
	live.View(func() {
		tx, blk, st := tc.tx, tc.blk, tc.st
		sec := tc.beginSection("td-sec-helpers-" + blk.ID)
		tc.trackDynamic(sec)
		sec.Children(func() {
			title := live.Of(func() string {
				title := tx.HelpersTitle()
				if all := len(g().waiting) + len(g().working); all > 0 {
					title += " · " + strconv.Itoa(all)
				}
				return title
			})
			live.View(func() {
				ctrl.sectionTitle(tc, live.Read(title))
			})
			if active := live.Read(func() []*agentproto.Session { return slices.Concat(g().waiting, g().working) }); len(active) > 0 {
				shown, hidden := live.Two(func() (int, int) { return ResolveLineageWindow(len(active), st.Layout.ActiveVisibleCount) })
				ctrl.renderRows(tc, "td-helpers-active-"+blk.ID, &st.Layout.ActiveScroll, func() {
					live.View(func() {
						for _, s := range live.Read(func() []*agentproto.Session { return active[:shown()] }) {
							ctrl.renderHelperRow(tc, live.Just(s), live.Just(""))
						}
					})
				})
				live.View(func() {
					ctrl.renderShowMore(tc, "td-helpers-active-more-"+blk.ID, live.Read(hidden), &st.Layout.ActiveVisibleCount)
				})
			}
			total := live.Of(func() int { return len(g().finished) + g().archivedTotal })
			live.Show(func() bool { return total() != 0 }, func() {
				ctrl.renderFinishedToggle(tc, live.Read(total), live.Read(func() int { return g().failed }))
				if live.Read(func() bool { return !st.MenusB.PrevAgentsExpanded }) {
					return
				}
				done := live.Memo(func() []agentproto.Session {
					done := make([]agentproto.Session, 0, len(g().finished)+len(g().archived))
					for _, s := range g().finished {
						done = append(done, *s)
					}
					return append(done, g().archived...)
				})
				shown := live.Read(func() int {
					shown, _ := ResolveLineageWindow(len(done()), st.Layout.PrevVisibleCount)
					return shown
				})
				ctrl.renderRows(tc, "td-helpers-done-"+blk.ID, &st.Layout.PrevScroll, func() {
					for i := range shown {
						ctrl.renderHelperRow(tc, nth(done, i), live.Just(""))
					}
				})
				ctrl.renderShowMore(tc, "td-helpers-done-more-"+blk.ID, live.Read(func() int { return total() - shown }), &st.Layout.PrevVisibleCount)
			})
		})
	})
}

// nth tells the chat at a place of a list, which may just have become shorter.
func nth(list func() []agentproto.Session, i int) func() *agentproto.Session {
	return func() *agentproto.Session {
		if l := list(); i < len(l) {
			return &l[i]
		}
		return &agentproto.Session{}
	}
}

func (ctrl *Controller) sectionTitle(tc *cardRenderCtx, title string) {
	ui.Row().Style(style.Width(style.Fill), style.Padding(2, 8), style.Align(style.Center)).Children(func() {
		ui.Text(title).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightStrong), style.FontFeatures("tnum"), style.TextColor(tc.tones.Tertiary), style.SingleLine(true))
	})
}

// renderRows draws a list that scrolls by itself, or with its sheet on a phone.
func (ctrl *Controller) renderRows(tc *cardRenderCtx, key string, scroll *ui.ScrollState, rows func()) {
	if tc.inSheet {
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(rows)
		return
	}
	ui.ScrollView().Key(key).Style(style.Width(style.Fill), style.MaxHeight(LineageMaxListHeight)).TrackScroll(scroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(rows)
	})
}

// renderShowMore shows the next ones of a list that has hidden more of them.
func (ctrl *Controller) renderShowMore(tc *cardRenderCtx, key string, hidden int, visible *int) {
	if hidden <= 0 {
		return
	}
	label := tc.tx.ShowMoreFmt(min(hidden, LineagePageCount))
	btn := ui.ButtonBase().Key(key).Style(style.Width(style.Fill)).Label(label)
	ctrl.styleRow(btn, tc.p, tc.surf, false, false)
	btn.Children(func() {
		kit.NewTabIcon.StandardView(tc.tones.Tertiary).Style(style.NoShrink(true))
		ui.Text(label).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(tc.tones.Secondary), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
	})
	btn.OnClick(func() {
		*visible = cmp.Or(max(*visible, 0), LineageInitialCount) + LineagePageCount
	})
}

// renderFinishedToggle folds and unfolds the finished helpers, and says how
// many there are and how many of them failed.
func (ctrl *Controller) renderFinishedToggle(tc *cardRenderCtx, total, failed int) {
	p, tones, tx, st := tc.p, tc.tones, tc.tx, tc.st
	open := &st.MenusB.PrevAgentsExpanded
	btn := ui.ButtonBase().Key("td-helpers-done-toggle-" + tc.blk.ID).Style(style.Width(style.Fill)).Label(tx.HelpersFinished()).Expanded(*open)
	ctrl.styleRow(btn, p, tc.surf, false, false)
	btn.Children(func() {
		kit.CheckIcon.StandardView(tones.Secondary).Style(style.NoShrink(true))
		ui.Text(tx.HelpersFinished()).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
		if failed > 0 {
			ui.Box().Style(style.Padding(1, 5), style.Radius(99), style.Background(p.Danger.Alpha(.12)), style.NoShrink(true)).Children(func() {
				ui.Text(tx.HelpersFailedFmt(failed)).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(p.Danger), style.FontFeatures("tnum"), style.SingleLine(true))
			})
		}
		ui.Text(strconv.Itoa(total)).Style(style.FontSize(kit.FontLabel), style.TextColor(tones.Tertiary), style.FontFeatures("tnum"), style.SingleLine(true), style.NoShrink(true))
		chevron := ui.Box().Style(style.Width(12), style.Height(12), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
		if *open {
			chevron.Style(style.Rotate(90))
		}
		chevron.Children(func() {
			kit.WSChevronRightIcon.StandardView(tones.Tertiary)
		})
	})
	btn.OnClick(func() {
		*open = !*open
	})
}

// renderHelperRow draws one helper on one line: its character, its name, and a
// word where the user should look. title replaces the name when it is set.
func (ctrl *Controller) renderHelperRow(tc *cardRenderCtx, sess func() *agentproto.Session, title func() string) {
	live.Show(func() bool { return ctrl.host.IsWorkflowSession(*sess()) }, func() {
		ctrl.host.RenderWorkflowLineageRow(live.Read(func() WorkflowLineageRowArgs {
			return WorkflowLineageRowArgs{
				Palette: tc.p, Tones: tc.tones, Surface: tc.surf, Tx: tc.tx, BlockID: tc.blk.ID, Session: *sess(),
			}
		}))
	}, func() {
		p, tones, tx, blk, st := tc.p, tc.tones, tc.tx, tc.blk, tc.st
		status := live.Of(func() string { return agentproto.HelperStatus(sess()) })
		name := live.Of(func() string { return cmp.Or(title(), helperName(tx, sess())) })
		btn := ui.ButtonBase().Key("td-helper-" + blk.ID + "-" + sess().ID).Style(style.Width(style.Fill)).Label(live.Read(func() string { return cleanAgentLabel(name()) })).
			Tooltip(live.Read(func() string { return cleanAgentLabel(name()) + " · " + ctrl.host.SubagentStatusLabel(tx, status()) }))
		ctrl.styleRow(btn, p, tc.surf, false, false)
		btn.Children(func() {
			// The character stands where other rows have their icon, and is a little
			// larger than one.
			ui.Box().Style(style.Width(kit.UIIconSize), style.Height(kit.UIIconSize), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
				kit.RenderHelperFace(live.Read(func() string { return kit.HelperSeed(sess()) }), status, 18)
			})
			if live.Read(func() bool { return title() != "" }) {
				ui.Text(title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
			} else if md, ok := ctrl.renderAgentTitleLine(blk.ID, name, p.Text, kit.FontBody, kit.WeightMedium, 1); ok {
				md.Style(style.Grow(1)).Style(style.Shrink(1), style.MinWidth(0))
			} else {
				ui.Text(name).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
			}
			word, wordTone := live.Two(func() (string, style.Color) {
				word, wordTone := "", p.Warning
				switch {
				case sess().PendingCount > 0 || status() == agentproto.SubagentStatusWaiting:
					word = tx.HelperNeedsYou()
				case status() == agentproto.SubagentStatusFailed:
					word, wordTone = tx.HelperFailed(), p.Danger
				case agentproto.MayShowInList(sess()) && agentproto.InUserList(sess()):
					word, wordTone = tx.HelperInList(), tones.Tertiary
				}
				return word, wordTone
			})
			live.Show(func() bool { return word() != "" }, func() {
				ui.Text(word).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(wordTone), style.SingleLine(true), style.NoShrink(true))
			})
			kit.WSChevronRightIcon.StandardView(tones.Tertiary).Style(style.NoShrink(true))
		})
		open := func() {
			st.DismissTransient()
			ctrl.host.OpenOwnedChat(*sess(), blk.ID)
		}
		btn.OnClick(open)
		ctrl.host.AttachAdaptiveContextMenu(p, btn, live.Read(func() string { return "td-helper-menu-" + blk.ID + "-" + sess().ID }), live.Read(func() string { return cleanAgentLabel(name()) }), func() []MenuActionItem { return ctrl.helperActions(tx, sess(), open) })
	})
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
