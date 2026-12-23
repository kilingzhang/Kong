package shell

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
	items, _ := ctl.host.TrayTriageItems(trayTriageMaxItems)
	if len(items) == 0 {
		return 0
	}
	return trayTriageHeaderHeight + len(items)*trayTriageItemHeight + trayDividerHeight
}

func (ctl *Controller) trayServerRowBoundsY() (float32, float32) {
	off := float32(ctl.trayTriageExtraHeight())
	return off + trayPanelPadding, off + float32(trayServerDividerY)
}

func (ctl *Controller) renderTrayTriageSection(c *ui.Context, fc *trayPanelFrameCtx) bool {
	items, total := ctl.host.TrayTriageItems(trayTriageMaxItems)
	if len(items) == 0 {
		return false
	}
	p, tx := fc.p, fc.tx
	ui.Column(c.Key("tray-triage-section")).FillWidth().Gap(0).Shrink(0).Children(func() {
		ui.Row(c.Key("tray-triage-hdr")).FillWidth().Height(trayTriageHeaderHeight).
			Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.TrayTriageSection(total)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				TextColor(p.Warning).SingleLine().Grow(1).MinWidth(0)
			deckBtn := ui.ButtonBase(c.Key("tray-triage-open-deck")).Height(18).Padding(0, 7).
				Radius(4.5).Center().Shrink(0).Background(p.Hover).
				Label(tx.TrayTriageOpenDeck()).Tooltip(tx.DecisionDeckTitle())
			if deckBtn.Pressed() {
				deckBtn.Background(p.Pressed)
			} else if deckBtn.Hovered() {
				deckBtn.Background(p.AccentContainer)
			}
			deckBtn.Children(func() {
				ui.Text(c, tx.TrayTriageOpenDeck()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
					TextColor(p.Accent).SingleLine()
			})
			deckBtn.OnClick(func() {
				ctl.CloseTrayPanel()
				ctl.host.OpenDecisionDeckFromTray()
			})
		})
		for _, item := range items {
			ctl.renderTrayTriageItemRow(c, fc, item)
		}
	})
	return true
}

func (ctl *Controller) renderTrayTriageItemRow(c *ui.Context, fc *trayPanelFrameCtx, it TrayTriageItem) {
	p, tx := fc.p, fc.tx
	dotCol := p.Warning
	switch {
	case it.StatusKind == "error" || (it.StatusKind == "pending" && it.RiskLevel == "high"):
		dotCol = p.Danger
	case it.StatusKind == "plan_ready" || (it.StatusKind == "pending" && !it.CanQuickApprove):
		dotCol = p.Accent
	case it.StatusKind == "idle":
		dotCol = p.Success
	}
	title := strings.TrimSpace(it.Title)
	agentTitle := title != ""
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	titleLabel := cleanAgentLabel(title)
	openItem := func() {
		ctl.CloseTrayPanel()
		ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "open"})
	}
	actionBtn := func(keySuffix, label string, fg, bg, border ui.Color, run func()) {
		btn := ui.ButtonBase(c.Key("tray-triage-"+keySuffix+"-"+it.SessionID)).
			Height(18).Padding(0, 6).Radius(4.5).Center().Shrink(0).
			Background(bg).Label(label).Tooltip(titleLabel + " · " + label)
		if border.A > 0 {
			btn.Border(0.5, border)
		}
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			if bg == p.Accent {
				btn.Opacity(0.9)
			} else {
				btn.Background(p.Hover)
			}
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
		})
		btn.OnClick(run)
	}

	ui.Box(c.Key("tray-triage-slot-"+it.SessionID)).FillWidth().Height(trayTriageItemHeight).
		Padding(2, 4, 0, 4).Shrink(0).Children(func() {
		ui.Column(c).FillWidth().Height(trayTriageItemHeight-2).Radius(6).
			Padding(4, 7).Gap(3).Background(p.Hover.Alpha(0.55)).Border(0.5, p.Border.Alpha(0.35)).
			Children(func() {
				ui.Row(c).FillWidth().Height(15).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
					titleBtn := ui.ButtonBase(c.Key("tray-triage-title-" + it.SessionID)).
						Grow(1).MinWidth(0).Height(15).Gap(5).AlignItems(ui.Center).
						Label(titleLabel).Tooltip(it.StatusLabel)
					titleBtn.Children(func() {
						ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
						if agentTitle {
							if md, ok := ctl.renderAgentMarkdown(c, AgentMarkdownOpts{
								Source: title, Title: true, FontSize: kit.FontLabel, FontWeight: kit.WeightStrong,
								MaxLines: 1, Tone: p.Text, ToneOverride: true,
							}); ok {
								md.Grow(1).MinWidth(0)
							} else {
								ui.Text(c, titleLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
						} else {
							ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}
					})
					titleBtn.OnClick(openItem)
					if it.DiffSummary != "" {
						ui.Text(c, it.DiffSummary).FontSize(kit.FontMicro).FontFeatures("tnum").
							TextColor(p.Muted).SingleLine().Shrink(0)
					} else if it.StatusLabel != "" {
						ui.Text(c, it.StatusLabel).FontSize(kit.FontMicro).TextColor(dotCol).SingleLine().Shrink(0)
					}
				})
				ui.Row(c).FillWidth().Height(18).Gap(4).AlignItems(ui.Center).MinWidth(0).Children(func() {
					snippet := strings.TrimSpace(it.Snippet)
					if snippet == "" {
						snippet = it.StatusLabel
					}
					if mdSource := strings.TrimSpace(it.SnippetMarkdown); mdSource != "" {
						if md, ok := ctl.renderAgentMarkdown(c, AgentMarkdownOpts{
							Source: mdSource, Tone: p.Muted, ToneOverride: true, Preview: true, MaxLines: 1,
						}); ok {
							md.Grow(1).MinWidth(0)
						} else {
							ui.Text(c, snippet).FontSize(kit.FontCaption).TextColor(p.Muted).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}
					} else {
						ui.Text(c, snippet).FontSize(kit.FontCaption).TextColor(p.Muted).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
					switch {
					case it.StatusKind == "pending" && it.CanQuickApprove:
						actionBtn("allow", tx.TrayTriageApprove(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, func() {
							ctl.host.ExecuteTrayTriageAction(TrayTriageAction{
								SessionID: it.SessionID, Kind: "approve", RequestID: it.RequestID,
							})
						})
						actionBtn("deny", tx.TrayTriageDeny(), p.Danger, p.Canvas.Alpha(0.5), p.Danger.Alpha(0.35), func() {
							ctl.host.ExecuteTrayTriageAction(TrayTriageAction{
								SessionID: it.SessionID, Kind: "deny", RequestID: it.RequestID,
							})
						})
					case it.StatusKind == "pending" && !it.CanQuickApprove:
						actionBtn("open", tx.TrayTriageOpen(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, openItem)
					case it.StatusKind == "error" && it.CanRetry:
						actionBtn("retry", tx.TrayTriageRetry(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, func() {
							ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "retry"})
						})
						actionBtn("open", tx.TrayTriageOpen(), p.Text, p.Canvas.Alpha(0.5), p.Border.Alpha(0.4), openItem)
					case it.CanSettle:
						actionBtn("settle", tx.TrayTriageSettle(), ui.RGBA(255, 255, 255, 1), p.Accent, ui.Color{}, func() {
							ctl.host.ExecuteTrayTriageAction(TrayTriageAction{SessionID: it.SessionID, Kind: "settle"})
						})
						actionBtn("open", tx.TrayTriageOpen(), p.Text, p.Canvas.Alpha(0.5), p.Border.Alpha(0.4), openItem)
					default:
						actionBtn("open", tx.TrayTriageOpen(), p.Text, p.Canvas.Alpha(0.5), p.Border.Alpha(0.4), openItem)
					}
				})
			})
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
