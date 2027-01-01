package sidebar

import (
	"cmp"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// HoverCardDelay is how long the pointer rests on a row until its card shows,
	// and hoverCardGrace how long the card waits for the pointer to come to it.
	HoverCardDelay    = 150 * time.Millisecond
	hoverCardGrace    = 180 * time.Millisecond
	HoverCardMinWidth = float32(236)
	HoverCardMaxWidth = float32(400)
	hoverCardGap      = float32(4)
	hoverCardMargin   = float32(8)
)

// hoverCard is the card beside the row the pointer rests on, which tells more of
// its chat and does the next thing with it.
type hoverCard struct {
	at ui.Signal[hoverAt]
	// wait stops what is to open or close the card.
	wait func()
	// under is the row the pointer is on, or was on last.
	under ui.Element
	// over says that the pointer is on the card.
	over bool
}

// hoverAt is the row the card is beside. It is empty while there is none.
type hoverAt struct {
	row     ui.Element
	key, id string
}

func (h *hoverCard) then(stop func()) {
	if h.wait != nil {
		h.wait()
	}
	h.wait = stop
}

func (h *hoverCard) close() {
	h.then(nil)
	h.over = false
	h.at.Set(hoverAt{})
}

// leave closes the card unless the pointer comes to it, or back.
func (h *hoverCard) leave(c *ui.Context) {
	h.then(c.After(hoverCardGrace, func() {
		live.Quiet()
		h.at.Set(hoverAt{})
	}))
}

// hoverCardOf shows the card of a chat beside its row, and notes that the pointer
// is on it.
func (r *chatRow) hoverCardOf(row ui.Element) {
	if kit.HasTouchPointer() {
		return
	}
	ctl, c := r.ctl, ui.Current()
	h, me := &ctl.hover, hoverAt{row: row, key: r.prefix + r.id, id: r.id}
	if at := h.at.Peek(); at.key == me.key {
		h.at.Set(me) // the row was made anew
	}
	row.OnHover(func(in bool) {
		live.Quiet()
		if !in {
			if ctl.shelves.HoveredSessionID == r.id {
				ctl.shelves.HoveredSessionID = ""
			}
			h.then(nil)
			if h.at.Peek().key == me.key {
				h.leave(c)
			}
			return
		}
		ctl.shelves.HoveredSessionID, h.under = r.id, row
		h.then(nil)
		if h.at.Peek().key == me.key || r.phone || ctl.drag.on() || ctl.palette.DecisionDeck.Open {
			return
		}
		h.at.Set(hoverAt{})
		h.then(c.After(HoverCardDelay, func() {
			live.Quiet()
			h.at.Set(me)
		}))
	})
	// A press opens the chat, and the card stays away until the pointer has left.
	row.OnPressInside(func() {
		live.Quiet()
		if !h.over { // the card belongs to the row
			h.close()
		}
	})
	ui.OnCleanup(func() {
		if h.under == row && ctl.shelves.HoveredSessionID == r.id {
			ctl.shelves.HoveredSessionID = ""
		}
		if h.at.Peek().row == row {
			h.close()
		}
	})
}

// hoverCard draws the card.
func (d *pen) hoverCard() {
	h := &d.ctl.hover
	ui.DynamicOn(h.at.Get, func(at hoverAt) {
		if at.id == "" {
			return
		}
		c := ui.Current()
		row := at.row.LayoutBounds()
		sess := live.Memo(func() *agentproto.Session {
			if found, ok := d.ctl.h.FindSession(at.id); ok {
				return &found
			}
			return nil
		})
		live.Show(func() bool { return sess() != nil }, func() {
			ui.AttachTo(at.row, ui.Placement{Side: ui.SideRight, Offset: hoverCardGap, EdgeMargin: hoverCardMargin}, func(panel ui.Element) {
				ground := d.surf.PopoverBg
				ground.A = 255
				most := func() float32 {
					right := c.Size().Get().Width - (row.X + row.W + hoverCardGap) - hoverCardMargin
					left := row.X - hoverCardGap - hoverCardMargin
					return max(HoverCardMinWidth, min(HoverCardMaxWidth, max(right, left)))
				}
				panel.Role(ui.RolePopup).Label(live.Of(func() string { return cleanAgentLabel(d.ctl.sessionTitle(d.tx, sess())) })).Style(
					s.MinWidth(HoverCardMinWidth), s.MaxWidth(most), s.Padding(12), s.Gap(7), s.Radius(9),
					s.Background(ground), s.BorderWidth(.5), s.BorderColor(d.surf.PopoverBorder),
					s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, .22)}), s.Origin(0, .2),
				)
				if !d.still {
					panel.Style(
						ui.Animate(&ui.Transition{
							Position: true, Size: true, ExitDuration: 95 * time.Millisecond, ExitEase: kit.MotionEaseOut,
							Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 190 * time.Millisecond, Bounce: .06, Precision: .001}},
						}),
						s.Enter(s.X(-6), s.Scale(.96), s.Opacity(0)), s.Exit(s.X(-4), s.Scale(.97), s.Opacity(0)),
					)
				}
				panel.OnHover(func(in bool) {
					live.Quiet()
					h.over = in
					if h.then(nil); !in {
						h.leave(c)
					}
				})
				d.cardHead(sess)
				d.cardNews(sess)
			})
		})
	})
}

// cardHead tells which chat it is, where it works and with what.
func (d *pen) cardHead(sess func() *agentproto.Session) {
	ctl, tx := d.ctl, d.tx
	live.From(func() string { return ctl.sessionTitle(tx, sess()) }, func(title string) {
		ctl.h.RenderSessionTitleMarkdown(SessionTitleMarkdownOpts{
			Session: *ui.Untrack(sess), Source: title, FontSize: kit.FontBody, FontWeight: kit.WeightMedium, MaxLines: 2, TextColor: d.tones.TitleActive,
		}).Style(gives)
	})
	type facts struct {
		known, checked      bool
		project, badge      string
		checkout            kit.SessionCheckoutDisplay
		engine, engineLabel string
		model               string
		devices             kit.SessionDevices
	}
	live.From(func() facts {
		sess := *sess()
		proj, known := ctl.h.FindProject(sess.ProjectID)
		f := facts{known: known, checkout: kit.ResolveSessionCheckoutDisplay(sess, ctl.projectBranch(&sess, proj, false)), devices: ctl.h.SessionDevices(tx, sess)}
		if known {
			f.project, f.badge = kit.ProjectDisplayName(tx, proj), strings.TrimSpace(proj.Name)
		}
		f.checked = f.checkout.Label != "" || f.checkout.IsWorktree
		if f.devices.Files == "" && ctl.h.HasRemoteHosts() {
			f.devices.Files = kit.DisplayHostLabel(ctl.h.ServerLabel(kit.LocalServerID))
		}
		sel := ctl.h.SessionSelectionDisplay(tx, sess)
		f.engine = cmp.Or(strings.TrimSpace(sel.Engine), ctl.effectiveSessionEngine(sess))
		f.engineLabel = ctl.h.EngineDisplayLabel(tx, f.engine)
		if f.devices.Engine == "" {
			f.devices.Engine, f.devices.EngineLabel = f.engine, f.engineLabel
		}
		f.model = cmp.Or(strings.TrimSpace(sel.ModelLabel), tx.AgentModelDefault())
		if effort := strings.TrimSpace(sel.Effort); effort != "" {
			if label := kit.AgentEffortLabel(tx, effort); label != "" {
				f.model += " · " + label
			}
		}
		return f
	}, func(f facts) {
		ui.Column().Style(s.Gap(4), s.MinWidth(0)).Children(func() {
			if f.known || f.checked {
				ui.Row().Style(s.MinWidth(0), s.Gap(5)).Children(func() {
					if f.known {
						kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: d.t.Dark, P: d.p, Name: f.badge, Size: 13, Radius: 3.5})
						d.line(f.project, kit.FontLabel, kit.WeightRegular, d.tones.TitleRecede).Style(gives)
					}
					if f.checked {
						kit.RenderSessionCheckoutTag(kit.SessionCheckoutTagOpts{
							Dark: d.t.Dark, Palette: d.p, Display: f.checkout, FontSize: kit.FontLabel, IconSize: 10.5, PillHeight: 15,
							LabelColor: d.tones.Meta, Shrink: 2, Tooltip: kit.SessionCheckoutTooltip(tx, f.checkout),
						})
					}
				})
			}
			ui.Row().Style(s.MinWidth(0), s.Gap(8)).Children(func() {
				ui.Row().Style(s.MinWidth(0), s.Gap(5), s.Grow(1)).Children(func() {
					kit.EngineBrandIcon(f.engine).StandardView(d.tones.Section).Style(stays).Label(f.engineLabel)
					d.line(f.model, kit.FontLabel, kit.WeightRegular, d.tones.Meta).Style(gives)
				})
				if f.devices.Files != "" {
					kit.RenderSessionDevices(tx, kit.SessionDevicesOpts{Devices: f.devices, Dark: d.t.Dark, FontSize: kit.FontLabel, Color: d.tones.Meta, NameMaxWidth: 120}).Style(stays)
				}
			})
		})
	})
}

// asked is what a card tells of how a chat is: of the chat itself, or of the
// helper that works for it and has a question, which is answered here too.
type asked struct {
	id, helper string
	unread     bool
	SessionPreview
}

// tells reports whether there is anything to tell.
func (a asked) tells() bool {
	return a.StatusTitle != "" || a.Snippet != "" || a.changed() || a.CanQuickApprove || a.CanRetry || a.CanSettle
}

// changed reports whether the work changed something or was tested.
func (p SessionPreview) changed() bool {
	return p.ChangedFiles > 0 || p.AddedLines > 0 || p.DeletedLines > 0 || p.TestStatus != ""
}

func (ctl *Controller) asked(d *pen, sess *agentproto.Session) asked {
	a := asked{id: sess.ID, unread: sess.HasUnread}
	if helper, ok := ctl.h.FindSession(ctl.AsksInRow(*sess)); ok && helper.ID != sess.ID {
		a.id, a.helper, a.unread = helper.ID, ctl.h.SessionTitleText(helper.Title), helper.HasUnread
	}
	a.SessionPreview = ctl.h.SessionPreviewInfo(a.id)
	if help := ctl.RowHelp(d.tx, *sess); help != "" && a.StatusKind == "idle" {
		// The chat rests, but what it said last is no result yet.
		a.StatusKind, a.StatusTitle = "running", help
	}
	return a
}

// newsColor is that of how a chat is.
func (d *pen) newsColor(a asked) s.Color {
	switch a.StatusKind {
	case "pending":
		if a.CanQuickApprove && a.RiskLevel == agentproto.ApprovalRiskHigh {
			return d.states.Failed
		}
		return d.states.Pending
	case "stalled":
		return d.states.Pending
	case "running":
		return d.states.Running
	case "error":
		return d.states.Failed
	case "plan_ready":
		return d.states.PlanReady
	case "idle":
		if a.unread {
			return d.states.Completed
		}
	}
	return d.tones.Section
}

// cardNews tells how the chat is, what it did or asks for, and offers what comes
// next.
func (d *pen) cardNews(sess func() *agentproto.Session) {
	now := live.Memo(func() asked { return d.ctl.asked(d, sess()) })
	live.Show(func() bool { return now().tells() }, func() {
		ui.Box().Style(wide, s.Height(.5), s.Margin(1, 0), s.Background(d.p.Border.Alpha(.65)))
		ui.Column().Style(s.Gap(5), s.MinWidth(0)).Children(func() {
			type state struct {
				kind, title, reason string
				risk                agentproto.ApprovalRiskLevel
				tone                s.Color
				unread              bool
			}
			live.From(func() state {
				a := now()
				return state{a.StatusKind, a.StatusTitle, a.RiskReason, a.RiskLevel, d.newsColor(a), a.unread}
			}, func(a state) {
				ui.Row().Style(wide, s.Gap(6), s.MinWidth(0)).Children(func() {
					switch a.kind {
					case "pending":
						kit.RenderPixelPendingBeacon(8, a.tone)
					case "running":
						kit.RenderPixelOrbitSpinner(10, d.t.Dark, kit.SidebarStatusSpritePalette(a.tone), d.still)
					case "stalled", "error", "plan_ready":
						kit.RenderStatusDot(6, a.tone)
					case "idle":
						if a.unread {
							kit.RenderStatusDot(6, a.tone)
						}
					}
					if a.title == "" {
						ui.Spacer()
					} else {
						d.line(a.title, kit.FontCaption, kit.WeightStrong, a.tone).Style(s.Grow(1), s.Shrink(1))
					}
					if a.kind == "pending" && a.risk != "" {
						d.riskPill(a.risk, a.reason)
					}
				})
			})
			live.From(func() string { return now().helper }, func(title string) {
				if title != "" {
					d.line(title, kit.FontLabel, kit.WeightMedium, d.tones.TitleActive)
				}
			})
			d.changes(live.Memo(func() SessionPreview { return now().SessionPreview }))
			d.snippet(now, snippetSize{lines: 3, font: kit.FontLabel, high: 1.42}, func(a asked) s.Color {
				if a.StatusKind == "error" {
					return d.newsColor(a)
				}
				return d.tones.TitleRecede
			})
			d.cardActs(now)
		})
	})
}

// snippetSize is how a surface shows what a chat said.
type snippetSize struct {
	lines int
	font  float32
	high  float32 // of a line, in font sizes
}

// snippet shows what a chat said last as the transcript renders replies when its
// Markdown is known, and as text otherwise.
func (d *pen) snippet(now func() asked, o snippetSize, tone func(asked) s.Color) {
	type said struct {
		id, text, source string
		tone             s.Color
	}
	live.From(func() said { a := now(); return said{a.id, a.Snippet, a.SnippetMarkdown, tone(a)} }, func(a said) {
		switch {
		case a.text == "":
		case a.source != "":
			sess := ui.Untrack(func() agentproto.Session { sess, _ := d.ctl.h.FindSession(a.id); return sess })
			d.ctl.h.RenderSessionPreviewMarkdown(sess, a.source, o.lines, a.tone)
		default:
			ui.Text(cleanAgentLabel(a.text)).Style(s.FontSize(o.font), s.LineHeight(o.high), s.TextColor(a.tone), s.MaxLines(o.lines), s.MinWidth(0))
		}
	})
}

// changes are small signs of what the work changed, and whether its tests passed.
func (d *pen) changes(now func() SessionPreview) {
	type facts struct {
		files, added, deleted int
		tests                 string
		any                   bool
	}
	live.From(func() facts {
		p := now()
		return facts{p.ChangedFiles, p.AddedLines, p.DeletedLines, p.TestStatus, p.changed()}
	}, func(f facts) {
		if !f.any {
			return
		}
		chip := func(text string, tone, ground s.Color) {
			ui.Row().Style(s.Padding(1, 5), s.Radius(4), stays, s.Background(ground)).Children(func() {
				d.line(text, kit.FontCaption, kit.WeightMedium, tone).Style(digits)
			})
		}
		ui.Row().Style(s.Gap(5), s.Wrap(true), s.MinWidth(0)).Children(func() {
			quiet := d.p.Text.Alpha(.06)
			if f.added > 0 || f.deleted > 0 {
				chip(d.tx.DecisionDeckDiffStats(f.added, f.deleted), d.tones.TitleRecede, quiet)
			}
			if f.files > 0 {
				chip(d.tx.SidebarPreviewChangedFiles(f.files), d.tones.TitleRecede, quiet)
			}
			switch f.tests {
			case "passed":
				chip(d.tx.DecisionDeckTestsPassed(), d.states.Completed, d.states.Completed.Alpha(.14))
			case "failed":
				chip(d.tx.DecisionDeckTestsFailed(), d.states.Failed, d.states.Failed.Alpha(.14))
			}
		})
	})
}

// act is a button that does something with a chat.
type act struct {
	label string
	// main is the one to press, and refuses says no.
	main, refuses bool
	run           func()
}

// actSize is how large such buttons are.
type actSize struct{ high, pad, radius, font float32 }

var (
	cardAct = actSize{high: 22, pad: 8, radius: 5, font: kit.FontCaption}
	deckAct = actSize{high: 30, pad: 12, radius: 7, font: kit.FontLabel}
)

func (d *pen) actButton(z actSize, a act) ui.Element {
	tone, ground, edge := d.p.Text, d.surf.SegmentTrackBg, d.surf.PopoverBorder
	switch {
	case a.main:
		tone, ground, edge = s.RGB(255, 255, 255), d.p.Accent, s.Transparent
	case a.refuses:
		tone, edge = d.states.Failed, d.states.Failed.Alpha(.32)
	}
	btn := ui.ButtonBase().Label(a.label).OnClick(tapped(a.run)).
		Style(s.Height(z.high), s.Padding(0, z.pad), s.Radius(z.radius), centre, stays, s.Background(ground), s.TextColor(tone), s.Pressed(s.Background(d.p.Pressed)))
	if a.main {
		btn.Style(kit.Hovered(s.Opacity(.9)), s.Pressed(s.Opacity(1)))
	} else {
		btn.Style(s.BorderWidth(.5), s.BorderColor(edge), kit.Hovered(s.Background(d.p.Hover)))
	}
	return btn.Children(func() { d.line(a.label, z.font, kit.WeightMedium, s.Color{}) })
}

// respond answers what a chat asks for. With a rule its project goes on allowing
// the same.
func (ctl *Controller) respond(a asked, action, rule, note string) {
	ctl.h.RespondPendingQuick(QuickRespondRequest{
		SessionID: a.id, RequestID: a.PendingRequestID, Action: action, SteerNote: note, RememberForProject: rule != "", RulePattern: rule,
	})
}

// openChat shows a chat in the pane.
func (ctl *Controller) openChat(id string) {
	ctl.h.SetCompactSidebarOpen(false)
	ctl.h.EnterPhoneThreadView()
	ctl.h.BindActivePaneToSession(id)
}

// cardActs are what comes next with the chat.
func (d *pen) cardActs(now func() asked) {
	ctl, tx := d.ctl, d.tx
	// What the buttons are made with. The rest of what the chat does changes with
	// every word it writes.
	live.From(func() asked {
		a := now()
		return asked{id: a.id, SessionPreview: SessionPreview{
			StatusKind: a.StatusKind, PendingRequestID: a.PendingRequestID, PendingRulePattern: a.PendingRulePattern,
			CanQuickApprove: a.CanQuickApprove, CanRememberRule: a.CanRememberRule, CanRetry: a.CanRetry, CanSettle: a.CanSettle,
		}}
	}, func(a asked) {
		var acts []act
		open := act{label: tx.SidebarHoverOpen(), run: func() { ctl.openChat(a.id) }}
		settle := act{label: tx.SidebarHoverSettle(), run: func() { ctl.h.SetSessionSettled(a.id, true) }}
		switch {
		case a.StatusKind == "pending" && a.CanQuickApprove:
			acts = []act{{label: tx.SidebarHoverAllow(), main: true, run: func() { ctl.respond(a, "accept", "", "") }}}
			if a.CanRememberRule && a.PendingRulePattern != "" {
				acts = append(acts, act{label: tx.SidebarHoverAllowRemember(), run: func() { ctl.respond(a, "accept", a.PendingRulePattern, "") }})
			}
			acts = append(acts, act{label: tx.SidebarHoverDeny(), refuses: true, run: func() { ctl.respond(a, "decline", "", "") }})
		case a.StatusKind == "pending":
			open.label, open.main = tx.SidebarHoverOpenReply(), true
			acts = []act{open}
		case a.StatusKind == "error":
			if a.CanRetry {
				acts = append(acts, act{label: tx.SidebarHoverRetry(), main: true, run: func() { ctl.h.RetrySessionQuick(a.id, "", "", "") }})
			}
			if a.CanSettle {
				acts = append(acts, settle)
			}
			acts = append(acts, open)
		case a.CanSettle:
			settle.main = true
			acts = []act{settle, open}
		default:
			return
		}
		ui.Row().Style(wide, s.Margin(2, 0, 0, 0), s.Gap(5), s.Wrap(true)).Children(func() {
			for _, a := range acts {
				run := a.run
				a.run = func() {
					ctl.hover.close()
					run()
				}
				d.actButton(cardAct, a)
			}
		})
	})
}
