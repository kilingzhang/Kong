package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// botWorkStatusText returns a short live status label and accent tone for a bot work session.
func botWorkStatusText(tx locales.Messages, p kit.Palette, tones kit.AgentTones, sess agentproto.Session) (label string, tone s.Color, running bool) {
	if sess.Status == "running" || sess.HasActiveWork() {
		return tx.BotsWorkStatusRunning(), p.Accent, true
	}
	if sess.PendingCount > 0 || sess.AwaitingInput {
		return tx.BotsWorkStatusWaiting(), p.Warning, false
	}
	if sess.Status == "error" {
		return tx.BotsWorkStatusFailed(), p.Danger, false
	}
	return tx.BotsWorkStatusDone(), tones.Tertiary, false
}

// botWork is a session the bot started or messaged, as a small card in its chat.
type botWork struct {
	chatPane
	Key    string
	Target string
}

// botWorkTarget is the ID here of a session a bot names.
func (cp chatPane) botWorkTarget(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "@") {
		return id
	}
	server, _ := kit.SplitServerEntityID(cp.sid())
	return kit.QualifyServerEntityID(server, id)
}

func (w botWork) session() (agentproto.Session, bool) {
	if w.Target == "" {
		return agentproto.Session{}, false
	}
	return w.AgentFindSessionAny(w.Target)
}

// botWorkNow is the session as the card shows it.
type botWorkNow struct {
	title, meta    string
	tone, metaTone s.Color
	running        bool
	listed         bool // it shows in the list of sessions
	canMove        bool // the user may put it there or take it out
}

func (w botWork) now(act botAct) botWorkNow {
	sess, _ := w.session()
	status, tone, running := botWorkStatusText(w.Tx, w.P, w.Tones, sess)
	now := botWorkNow{
		title: kit.FirstNonEmptyString(strings.TrimSpace(AgentSessionTitleText(sess.Title)), strings.TrimSpace(act.text), w.Tx.AgentUntitledSession()),
		meta:  status, tone: tone, metaTone: w.Tones.Tertiary, running: running, listed: sess.ShowInSessions, canMove: w.AgentMayShowInList(sess),
	}
	if proj, ok := w.AgentFindProject(sess.ProjectID); ok && !proj.IsBotWorkspace() {
		if name := strings.TrimSpace(kit.ProjectDisplayName(w.Tx, proj)); name != "" {
			now.meta = name + " · " + status
		}
	}
	if running || sess.PendingCount > 0 || sess.AwaitingInput || sess.Status == "error" {
		now.metaTone = tone
	}
	return now
}

func (w botWork) open() {
	sess, _ := w.session()
	kit.PlayTouchHapticSelection()
	if sess.ArchivedAt != nil || sess.Status == "archived" {
		w.AgentOpenSessionFromSearch(sess.ID)
		return
	}
	w.BindActivePaneToSession(sess.ID)
}

// render draws the card, which opens the session.
func (w botWork) render(act func() botAct) {
	now := live.Memo(func() botWorkNow { return w.now(act()) })
	p := w.P
	ui.Column().Style(s.MinWidth(0), s.Align(s.Center)).Children(func() {
		card := ui.Column().Style(s.Width(s.Percent(92)), s.MaxWidth(400), s.MinWidth(0), s.Radius(12),
			s.BorderWidth(1), s.BorderColor(p.Border.Alpha(.75)), s.Overflow(s.Clip))
		kit.ApplyHoverColorTransition(card)
		card.Children(func() {
			head := w.head(now)
			over, down := kit.Over(head), kit.Down(head)
			card.Style(live.Style(func() s.Attr {
				switch {
				case down():
					return s.Background(p.Pressed)
				case over():
					return s.Background(p.Hover)
				}
				return s.Background(p.Text.Alpha(.03))
			}))
			live.Show(func() bool { return now().canMove || now().running || now().listed }, func() { w.actions(now) })
		})
	})
}

func (w botWork) head(now func() botWorkNow) ui.Element {
	p, font, line := w.P, kit.FontBody, float32(18)
	if kit.IsPhoneWorkspace() {
		font, line = kit.FontReading, 21
	}
	title, meta := live.Of(func() string { return now().title }), live.Of(func() string { return now().meta })
	btn := ui.ButtonBase().Style(s.MinWidth(0), s.Padding(8, 11), s.Gap(8), s.Justify(s.Start)).Label(title).Description(meta)
	btn.Children(func() {
		// It is level with the title.
		ui.Box().Style(s.Width(14), s.Height(line), s.AlignSelf(s.Start), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			type mark struct {
				runs bool
				tone s.Color
			}
			live.From(func() mark { return mark{now().running, now().tone} }, func(m mark) {
				if m.runs {
					kit.RenderPixelOrbitSpinner(11, w.T.Dark, kit.SidebarStatusSpritePalette(m.tone), kit.MotionContextDisabled())
					return
				}
				kit.RenderStatusDot(7, m.tone)
			})
		})
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.MinWidth(0), s.Height(line)).Children(func() {
				ui.Text(title).Style(s.FontSize(font), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.MinWidth(0))
			})
			ui.Text(meta).Style(s.FontSize(kit.FontLabel), s.TextColor(live.Of(func() s.Color { return now().metaTone })), s.SingleLine(true))
		})
		kit.ChevronRightIcon.DrawView(12, w.Tones.Tertiary, 0, true).Style(s.NoShrink(true))
	})
	kit.BindTouchClick(btn, w.open)
	w.Host.AttachAdaptiveContextMenuLazy(p, btn, "bot-work-act-menu-"+w.Key, ui.Untrack(title), func() []kit.ActionSheetItem {
		sess, _ := w.session()
		return w.buildBotWorkActMenuItems(w.Tx, sess, now().running, now().canMove, w.open)
	})
	return btn
}

func (w botWork) actions(now func() botWorkNow) {
	p, tx := w.P, w.Tx
	button := func(label string, tone, fill, over, down s.Color, run func(id string)) {
		btn := ui.ButtonBase().Style(s.Padding(3, 8), s.Radius(6), s.NoShrink(true), s.Background(fill), kit.Hovered(s.Background(over)), s.Pressed(s.Background(down))).Label(label)
		kit.ApplyHoverColorTransition(btn)
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
		})
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticSelection()
			sess, _ := w.session()
			run(sess.ID)
		})
	}
	ui.Row().Style(s.MinWidth(0), s.Padding(0, 11, 11, 33), s.Gap(6)).Children(func() {
		live.Show(func() bool { return now().listed }, func() {
			ui.Row().Style(s.Padding(2, 7), s.Radius(6), s.Background(p.Accent.Alpha(.12)), s.NoShrink(true)).Children(func() {
				ui.Text(tx.HelperInList()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
			})
		}, func() {
			live.Show(func() bool { return now().canMove }, func() {
				button(tx.HelperShowInList(), p.Accent, p.Accent.Alpha(.12), p.Accent.Alpha(.18), p.Accent.Alpha(.22), func(id string) { w.AgentSetSessionShowInSessions(id, true) })
			})
		})
		live.Show(func() bool { return now().running }, func() {
			button(tx.BotsWorkStop(), w.Tones.Secondary, p.Text.Alpha(.06), p.Hover, p.Pressed, func(id string) { w.AgentInterruptTurn(id) })
		})
	})
}

func (a *Controller) buildBotWorkActMenuItems(
	tx locales.Messages, sess agentproto.Session, running, canMove bool, openSession func(),
) []kit.ActionSheetItem {
	openIc := kit.ExternalOpenIcon
	items := []kit.ActionSheetItem{{
		Label: tx.BotsWorkOpen(),
		Icon:  &openIc,
		Run:   openSession,
	}}
	if running {
		stopIc := kit.AgentStopIcon
		sid := sess.ID
		items = append(items, kit.ActionSheetItem{
			Label: tx.BotsWorkStop(),
			Icon:  &stopIc,
			Run:   func() { a.AgentInterruptTurn(sid) },
		})
	}
	if canMove {
		sid := sess.ID
		if sess.ShowInSessions {
			listIc := kit.AgentListMinusIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.HelperTakeOutOfList(),
				Icon:  &listIc,
				Run:   func() { a.AgentSetSessionShowInSessions(sid, false) },
			})
		} else {
			listIc := kit.AgentListPlusIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.HelperShowInList(),
				Icon:  &listIc,
				Run:   func() { a.AgentSetSessionShowInSessions(sid, true) },
			})
		}
	}
	return items
}
