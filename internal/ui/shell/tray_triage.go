package shell

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	trayTriageMaxItems     = 3
	trayTriageHeaderHeight = 22
	trayTriageItemHeight   = 46
)

// TrayTriageItem describes one urgent session shown in the menu bar mini-triage strip.
type TrayTriageItem struct {
	SessionID          string
	Title              string
	StatusKind         string // "pending" | "error" | "stalled" | "plan_ready" | "idle"
	StatusLabel        string
	Snippet            string
	SnippetMarkdown    string
	DiffSummary        string
	RequestID          string
	RiskLevel          string // "low" | "medium" | "high"
	CanQuickApprove    bool
	CanRememberRule    bool
	PendingRulePattern string
	CanRetry           bool
	CanSettle          bool
}

// TrayTriageAction identifies an inline decision triggered from the tray panel or menu.
type TrayTriageAction struct {
	SessionID   string
	Kind        string // "approve" | "allow_remember" | "deny" | "retry" | "settle" | "open"
	RequestID   string
	RulePattern string
}

func (ctl *Controller) trayTriageExtraHeight() int {
	if ctl == nil || ctl.host == nil {
		return 0
	}
	items := ctl.trayTriage()
	if len(items) == 0 {
		return 0
	}
	return trayTriageHeaderHeight + len(items)*trayTriageItemHeight + trayDividerHeight
}

// trayTriage are the chats that need the user most.
func (ctl *Controller) trayTriage() []TrayTriageItem {
	items, _ := ctl.host.TrayTriageItems(trayTriageMaxItems)
	return items
}

// renderTrayTriage shows them, each with what can be decided about it here.
func (ctl *Controller) renderTrayTriage(p kit.Palette, tx locales.Messages) {
	ui.Column().Key("tray-triage-section").Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(trayTriageHeaderHeight), s.Padding(0, 8), s.Gap(6)).Children(func() {
			ui.Text(live.Of(func() string {
				_, total := ctl.host.TrayTriageItems(trayTriageMaxItems)
				return tx.TrayTriageSection(total)
			})).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Warning), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			ui.ButtonBase().Key("tray-triage-open-deck").Label(tx.TrayTriageOpenDeck()).Tooltip(tx.DecisionDeckTitle()).Style(
				s.Height(18), s.Padding(0, 7), s.Radius(4.5), s.NoShrink(true), s.Background(p.Hover),
				kit.Hovered(s.Background(p.AccentContainer)), s.Pressed(s.Background(p.Pressed)),
			).OnClick(func() {
				ctl.CloseTrayPanel()
				ctl.host.OpenDecisionDeckFromTray()
			}).Children(func() {
				ui.Text(tx.TrayTriageOpenDeck()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
			})
		})
		live.Each(ctl.trayTriage, func(it TrayTriageItem) string { return it.SessionID }, func(_ string, item func() TrayTriageItem) {
			ui.Box().Style(s.Width(s.Fill), s.Height(trayTriageItemHeight), s.Padding(2, 4, 0, 4), s.NoShrink(true)).Children(func() {
				live.From(item, func(it TrayTriageItem) { ctl.trayTriageCard(p, tx, it) })
			})
		})
	})
}

func (ctl *Controller) trayTriageCard(p kit.Palette, tx locales.Messages, it TrayTriageItem) {
	tone := p.Warning
	switch {
	case it.StatusKind == "error" || (it.StatusKind == "pending" && it.RiskLevel == "high"):
		tone = p.Danger
	case it.StatusKind == "plan_ready" || (it.StatusKind == "pending" && !it.CanQuickApprove):
		tone = p.Accent
	case it.StatusKind == "idle":
		tone = p.Success
	}
	title := strings.TrimSpace(it.Title)
	name := cmp.Or(cleanAgentLabel(title), tx.AgentUntitledSession())
	act := func(kind string) func() {
		return func() {
			if kind == "open" {
				ctl.CloseTrayPanel()
			}
			ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: kind, RequestID: it.RequestID})
		}
	}
	line := s.Of(s.Width(s.Fill), s.MinWidth(0))
	words := s.Of(s.SingleLine(true), s.Grow(1), s.MinWidth(0))
	ui.Column().Style(line, s.Height(trayTriageItemHeight-2), s.Radius(6), s.Padding(4, 7), s.Gap(3),
		s.Background(p.Hover.Alpha(0.55)), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.35))).Children(func() {
		ui.Row().Style(line, s.Height(15), s.Gap(5)).Children(func() {
			ui.ButtonBase().Key("tray-triage-title").Label(name).Tooltip(it.StatusLabel).
				Style(s.Grow(1), s.MinWidth(0), s.Height(15), s.Gap(5), s.Justify(s.Start)).OnClick(act("open")).Children(func() {
				kit.RenderStatusDot(6, tone)
				if title == "" {
					ui.Text(name).Style(words, s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					return
				}
				ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					ctl.host.RenderAgentMarkdown(AgentMarkdownOpts{
						Source: title, Title: true, FontSize: kit.FontLabel, FontWeight: kit.WeightStrong, MaxLines: 1, Tone: p.Text,
					})
				})
			})
			small := s.Of(s.FontSize(kit.FontMicro), s.SingleLine(true), s.NoShrink(true))
			if it.DiffSummary != "" {
				ui.Text(it.DiffSummary).Style(small, s.FontFeatures("tnum"), s.TextColor(p.Muted))
			} else if it.StatusLabel != "" {
				ui.Text(it.StatusLabel).Style(small, s.TextColor(tone))
			}
		})
		ui.Row().Style(line, s.Height(18), s.Gap(4)).Children(func() {
			if source := strings.TrimSpace(it.SnippetMarkdown); source != "" {
				ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					ctl.host.RenderAgentMarkdown(AgentMarkdownOpts{Source: source, Tone: p.Muted, Preview: true, MaxLines: 1})
				})
			} else {
				ui.Text(cmp.Or(strings.TrimSpace(it.Snippet), it.StatusLabel)).Style(words, s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
			}
			first := func(label, kind string) {
				trayTriageButton(p, name, label, s.RGBA(255, 255, 255, 1), p.Accent, s.Color{}, act(kind))
			}
			second := func(label, kind string, ink, edge s.Color) {
				trayTriageButton(p, name, label, ink, p.Canvas.Alpha(0.5), edge, act(kind))
			}
			open := func() { second(tx.TrayTriageOpen(), "open", p.Text, p.Border.Alpha(0.4)) }
			switch {
			case it.StatusKind == "pending" && it.CanQuickApprove:
				first(tx.TrayTriageApprove(), "approve")
				second(tx.TrayTriageDeny(), "deny", p.Danger, p.Danger.Alpha(0.35))
			case it.StatusKind == "pending":
				first(tx.TrayTriageOpen(), "open")
			case it.StatusKind == "error" && it.CanRetry:
				first(tx.TrayTriageRetry(), "retry")
				open()
			case it.CanSettle:
				first(tx.TrayTriageSettle(), "settle")
				open()
			default:
				open()
			}
		})
	})
}

// trayTriageButton decides about the chat called name. One without an edge is
// the first to consider.
func trayTriageButton(p kit.Palette, name, label string, ink, ground, edge s.Color, do func()) {
	btn := ui.ButtonBase().Key(label).Label(label).Tooltip(name+" · "+label).OnClick(do).
		Style(s.Height(18), s.Radius(4.5), s.NoShrink(true), s.Background(ground))
	if edge.IsSet() {
		btn.Style(s.Padding(0, 6), s.BorderWidth(0.5), s.BorderColor(edge), kit.Hovered(s.Background(p.Hover)))
	} else {
		btn.Style(s.Padding(0, 6), kit.Hovered(s.Opacity(0.9)))
	}
	btn.Style(s.Pressed(s.Background(p.Pressed), s.Opacity(1))).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true))
	})
}

func (ctl *Controller) appendTrayTriageMenuItems(items []*mygo.MenuItem, m locales.Messages) []*mygo.MenuItem {
	triageItems, total := ctl.host.TrayTriageItems(trayTriageMaxItems)
	if len(triageItems) == 0 {
		return items
	}
	items = append(items, &mygo.MenuItem{
		ID:    "tray-triage-deck",
		Label: m.TrayTriageSection(total) + " · " + m.TrayTriageOpenDeck(),
		Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.OpenDecisionDeckFromTray() },
	})
	for i, item := range triageItems {
		it := item
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = m.AgentUntitledSession()
		}
		title = cleanAgentLabel(title)
		var sub []*mygo.MenuItem
		switch {
		case it.StatusKind == "pending" && it.CanQuickApprove:
			sub = append(sub,
				&mygo.MenuItem{ID: "tray-tri-allow-" + strconv.Itoa(i), Label: m.TrayTriageApprove(), Click: func(*mygo.MenuItem, *mygo.Window) {
					ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "approve", RequestID: it.RequestID})
				}},
				&mygo.MenuItem{ID: "tray-tri-deny-" + strconv.Itoa(i), Label: m.TrayTriageDeny(), Click: func(*mygo.MenuItem, *mygo.Window) {
					ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "deny", RequestID: it.RequestID})
				}},
			)
		case it.StatusKind == "error" && it.CanRetry:
			sub = append(sub, &mygo.MenuItem{ID: "tray-tri-retry-" + strconv.Itoa(i), Label: m.TrayTriageRetry(), Click: func(*mygo.MenuItem, *mygo.Window) {
				ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "retry"})
			}})
		case it.CanSettle:
			sub = append(sub, &mygo.MenuItem{ID: "tray-tri-settle-" + strconv.Itoa(i), Label: m.TrayTriageSettle(), Click: func(*mygo.MenuItem, *mygo.Window) {
				ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "settle"})
			}})
		}
		sub = append(sub, &mygo.MenuItem{ID: "tray-tri-open-" + strconv.Itoa(i), Label: m.TrayTriageOpen(), Click: func(*mygo.MenuItem, *mygo.Window) {
			ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "open"})
		}})
		items = append(items, &mygo.MenuItem{
			ID:       "tray-tri-" + strconv.Itoa(i),
			Label:    title,
			Subtitle: it.StatusLabel,
			Submenu:  sub,
		})
	}
	return append(items, mygo.Separator())
}
