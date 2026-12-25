package overview

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionCard is the immutable presentation snapshot for one session.
type SessionCard struct {
	ID      string
	Title   string
	Project string
	// Devices are the computers of a session, drawn as a capsule with the
	// agent's logo. A hive's card names its computer in Host and its members in
	// Engine instead.
	Host            string
	Devices         kit.SessionDevices
	Engine          string
	StatusLabel     string
	StatusKind      StatusKind
	Elapsed         string
	BackgroundLabel string
	PendingLabel    string
	Active          bool
	HasUnread       bool
	// Quiet marks a session with no live transcript to preview yet.
	Quiet bool
	// RefreshAfter is when the card changes without a session event.
	RefreshAfter time.Duration
}

// RenderArgs supplies resolved theme, layout, localized copy, and callbacks.
type RenderArgs struct {
	Theme            *ui.Theme
	Palette          kit.Palette
	Tones            kit.AgentTones
	Messages         locales.Messages
	Sessions         []SessionCard
	WindowW          float32
	WindowH          float32
	TitleBar         ui.TitleBar
	MotionDisabled   bool
	ToggleMods       ui.Modifiers
	ToggleKey        ui.Key
	HasToggle        bool
	OnClose          func()
	OnSelect         func(sessionID string)
	OnFilterChange   func(StatusFilter)
	RenderTranscript func(c *ui.Context, sessionID string, width, height float32)
}

const (
	overviewHeaderTopH  = float32(52)
	overviewFilterTop   = float32(52)
	overviewSidePad     = float32(20)
	overviewTopPad      = float32(18)
	overviewBottomPad   = float32(20)
	overviewGridGap     = float32(14)
	overviewGridMaxW    = float32(1680)
	overviewCardHeaderH = float32(50)
	overviewCardMinH    = float32(210)
	overviewCardMaxW    = float32(480)
	overviewCardAspect  = float32(1.1)
)

// Render draws the full-window session overview.
func (ctrl *Controller) Render(c *ui.Context, args RenderArgs) {
	if ctrl == nil || c == nil {
		return
	}
	tx := args.Messages
	p := args.Palette
	statusColors := kit.SidebarSessionStatusColors(args.Theme.Dark)
	shown := filterSessionCards(args.Sessions, ctrl.Filter)
	headerH := overviewHeaderHeight(args.WindowW, args.TitleBar)

	if ctrl.Open && args.OnClose != nil {
		c.OnWindowShortcut(0, ui.KeyEscape, args.OnClose)
	}
	if ctrl.Open && args.OnClose != nil && args.HasToggle && (args.ToggleMods != 0 || args.ToggleKey != ui.KeyEscape) {
		c.OnWindowShortcut(args.ToggleMods, args.ToggleKey, args.OnClose)
	}

	root := ui.Box(c.Key(overviewContentKey)).
		Bind(&ctrl.FocusHandle).
		Fill().
		Focusable().
		Role(ui.RoleRegion).
		Label(tx.OverviewTitle()).
		LinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: p.Canvas.Mix(p.Accent, 0.022), At: 0},
				{Color: p.Canvas, At: 0.38},
				{Color: p.Pane, At: 1},
			},
		}).
		Clip()
	if ctrl.Open && (ctrl.PendingFocus || !c.Root().FocusWithin()) {
		ctrl.FocusHandle.Focus(c)
		ctrl.PendingFocus = false
	}
	if ctrl.Open {
		ctrl.FocusHeld = ctrl.FocusHandle.FocusWithin(c) || !c.Root().FocusWithin()
	}
	if ctrl.Open && !c.WindowHidden() {
		if after := nextRefresh(shown); after > 0 {
			c.After(after)
		}
	}

	root.Children(func() {
		ui.Box(c.Key("session-overview-glow")).
			Absolute().Top(0).Left(0).Right(0).Bottom(0).
			IgnoreInput(true).
			RadialGradient(ui.RadialGradient{
				Center: ui.Point{X: 0.5, Y: 0.34},
				Radius: max(620, args.WindowW*0.52),
				Stops: []ui.GradientStop{
					{Color: p.Accent.Alpha(0.055), At: 0},
					{Color: p.Accent.Alpha(0.016), At: 0.55},
					{Color: p.Accent.Alpha(0), At: 1},
				},
			})
		renderHeader(c, args, shown, ctrl.Filter, headerH, args.TitleBar)
		renderBody(c, args, shown, statusColors, &ctrl.Scroll, ctrl.Filter, headerH)
	})
}

func renderHeader(c *ui.Context, args RenderArgs, shown []SessionCard, filter StatusFilter, headerH float32, bar ui.TitleBar) {
	tx, p, tones := args.Messages, args.Palette, args.Tones
	count := len(shown)
	left, right, top := overviewHeaderInsets(bar)
	ui.Box(c.Key("session-overview-header")).
		Absolute().Top(0).Left(0).Right(0).Height(headerH).DragWindow().
		Children(func() {
			ui.Row(c.Key("session-overview-heading")).
				Absolute().Top(top).Left(left).Right(right).Height(overviewHeaderTopH).
				AlignItems(ui.Center).Gap(12).Children(func() {
				renderOverviewMark(c, p, 30, 9, 3)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(9).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.OverviewTitle()).
							FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
						if count > 0 {
							ui.Box(c).Height(20).Padding(1, 7).Radius(99).Center().
								Background(p.Text.Alpha(0.05)).
								Children(func() {
									ui.Text(c, tx.OverviewSessionsCountFmt(count)).
										FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).
										FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
								})
						}
					})
					if count > 0 {
						ui.Text(c, tx.OverviewJumpHint()).
							FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
					}
				})
				ui.Row(c.Key("session-overview-close-row")).
					Gap(10).AlignItems(ui.Center).Children(func() {
					if args.WindowW >= 780 {
						ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Height(20).Padding(1, 6).Radius(5).Center().
								Background(p.SurfaceSubtle).
								Border(0.5, p.Border).
								Children(func() {
									ui.Text(c, "Esc").
										FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).
										FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
								})
							ui.Text(c, tx.OverviewClose()).
								FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
						})
					}
					closeBtn := ui.ButtonBase(c.Key("session-overview-close")).
						Size(28, 28).Radius(14).Center().
						Label(tx.OverviewClose()).
						Tooltip(tx.OverviewClose())
					if closeBtn.Pressed() {
						closeBtn.Background(p.Pressed)
					} else if closeBtn.Hovered() {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() {
						kit.CloseIcon.StandardView(c, tones.Secondary)
					})
					closeBtn.OnClick(args.OnClose)
				})
			})
			renderFilterBar(c, args, filter, left, right, top)
			ui.Box(c.Key("session-overview-header-line")).
				Absolute().Bottom(0).Left(left).Right(right).Height(0.5).
				Background(p.Border.Alpha(0.72))
		})
}

func renderBody(
	c *ui.Context,
	args RenderArgs,
	shown []SessionCard,
	statusColors kit.SidebarSessionColors,
	scrollState *ui.ScrollState,
	filter StatusFilter,
	headerH float32,
) {
	scroll := ui.Scroll(c.Key("session-overview-scroll")).
		Absolute().Top(headerH).Right(0).Bottom(0).Left(0).
		TrackScroll(scrollState).
		ScrollbarAxes(false, true)
	scroll.Children(func() {
		content := ui.Column(c.Key("session-overview-content-column")).
			FillWidth().AlignItems(ui.Center).
			MinHeight(max(0, args.WindowH-headerH)).
			Padding(overviewTopPad, overviewSidePad, overviewBottomPad, overviewSidePad)
		if len(shown) == 0 {
			content.Justify(ui.Center)
		} else {
			content.Justify(ui.Start)
		}
		content.Children(func() {
			if len(shown) == 0 {
				renderEmpty(c, args, len(args.Sessions), filter)
				return
			}
			cardW, cardH := overviewCardSize(args.WindowW, args.WindowH, headerH)
			columns := max(1, overviewColumns(args.WindowW))
			showAllTile := filter != FilterAll && len(shown) < len(args.Sessions) && len(shown)%columns != 0
			slots := len(shown)
			if showAllTile {
				slots++
			}
			firstRowSlots := min(slots, columns)
			rowW := float32(firstRowSlots)*cardW + float32(firstRowSlots-1)*overviewGridGap
			// Every card draws a whole chat, so only the rows in view are drawn.
			rows := (slots + columns - 1) / columns
			firstRow, lastRow := overviewRowsInView(scrollState.Y-overviewTopPad, args.WindowH-headerH, cardH+overviewGridGap, rows)
			ui.Column(c.Key("session-overview-grid")).
				FillWidth().AlignItems(ui.Center).
				Padding(float32(firstRow)*(cardH+overviewGridGap), 0, float32(rows-lastRow)*(cardH+overviewGridGap), 0).
				Children(func() {
					grid := ui.Row(c.Key("session-overview-grid-row")).
						Width(rowW).Wrap().Gap(overviewGridGap).
						MaxWidth(overviewGridMaxW).AlignItems(ui.Start)
					grid.Children(func() {
						for i := firstRow * columns; i < min(lastRow*columns, len(shown)); i++ {
							renderCard(c, args, shown[i], statusColors, cardW, cardH)
						}
						if showAllTile && lastRow == rows {
							renderShowAllTile(c, args, cardW, cardH)
						}
					})
				})
		})
	})
}

// overviewRowsInView is which rows of cards are in view, and one more on each
// side for the keyboard to go to.
func overviewRowsInView(scrollY, viewH, stride float32, rows int) (first, last int) {
	first = min(max(0, int(scrollY/stride)-1), max(0, rows-1))
	last = min(rows, max(first+1, int((scrollY+viewH)/stride)+2))
	return first, last
}

func overviewColumns(windowW float32) int {
	switch {
	case windowW >= 1280:
		return 4
	case windowW >= 1000:
		return 3
	case windowW >= 720:
		return 2
	default:
		return 1
	}
}

func renderFilterBar(c *ui.Context, args RenderArgs, active StatusFilter, left, right, top float32) {
	if args.OnFilterChange == nil {
		return
	}
	p, tones := args.Palette, args.Tones
	colors := kit.SidebarSessionStatusColors(args.Theme.Dark)
	counts := filterCounts(args.Sessions)
	trackH := overviewFilterTrackHeight(overviewFilterRows(args.WindowW))
	items := []struct {
		filter StatusFilter
		color  ui.Color
	}{
		{FilterAll, p.Text},
		{FilterNeedsYou, colors.AwaitingInput},
		{FilterStalled, colors.Failed},
		{FilterFailed, colors.Failed},
		{FilterInterrupted, colors.Pending},
		{FilterUnread, colors.Completed},
		{FilterWorking, colors.Running},
		{FilterBackground, colors.Pending},
		{FilterIdle, p.Tertiary},
	}
	track := ui.Box(c.Key("session-overview-filter-track")).
		Absolute().Top(overviewFilterTop+top).Left(left).Right(right).Height(trackH).
		Padding(2, 3).Radius(10).
		Background(p.Text.Alpha(0.028)).
		Border(0.5, p.Border.Alpha(0.74))
	track.Children(func() {
		ui.Row(c.Key("session-overview-filter-row")).
			FillWidth().Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
			for _, item := range items {
				spec := item
				selected := active == spec.filter
				label := spec.filter.Label(args.Messages)
				count := counts[spec.filter]
				btn := ui.ButtonBase(c.Key("session-overview-filter-"+fmt.Sprintf("%d", spec.filter))).
					Height(28).Padding(0, 9).Radius(7).Gap(5).
					AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
					Role(ui.RoleTab).AccessSelected(selected).
					Label(args.Messages.OverviewFilter() + ": " + label)
				fg := tones.Secondary
				countColor := tones.Tertiary
				if selected {
					shadow := ui.RGBA(20, 24, 40, 0.07)
					if args.Theme.Dark {
						shadow = ui.RGBA(0, 0, 0, 0.24)
					}
					btn.Background(p.SurfaceRaised).
						Border(0.5, spec.color.Alpha(0.30)).
						Shadow(0, 1, 3, 0, shadow)
					fg = p.Text
					countColor = spec.color
				} else if btn.Pressed() {
					btn.Background(p.Pressed)
					fg = p.Text
				} else if btn.Hovered() {
					btn.Background(p.SurfaceRaised.Alpha(0.58))
					fg = p.Text
				}
				if count == 0 && !selected {
					btn.Opacity(0.48)
				}
				kit.ApplyHoverColorTransition(c, btn)
				btn.Children(func() {
					if spec.filter != FilterAll {
						dot := ui.Box(c).Size(5, 5).Radius(2.5).Shrink(0).Background(spec.color)
						if !selected {
							dot.Opacity(0.72)
						}
					}
					ui.Text(c, label).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).
						TextColor(fg).SingleLine()
					ui.Text(c, fmt.Sprintf("%d", count)).
						FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).FontFeatures("tnum").
						TextColor(countColor).SingleLine()
				})
				btn.OnClick(func() {
					next := spec.filter
					if selected && spec.filter != FilterAll {
						next = FilterAll
					}
					if args.OnFilterChange != nil {
						args.OnFilterChange(next)
					}
				})
			}
		})
	})
}

func overviewFilterRows(windowW float32) int {
	switch {
	case windowW >= 900:
		return 1
	case windowW >= 520:
		return 2
	default:
		return 3
	}
}

func overviewFilterTrackHeight(rows int) float32 {
	rows = max(1, rows)
	return float32(rows)*28 + float32(rows-1)*4 + 6
}

// overviewHeaderInsets returns the room the header keeps free of the window
// controls: beside the traffic lights, or below the band of buttons where
// the controls fill it.
func overviewHeaderInsets(bar ui.TitleBar) (left, right, top float32) {
	left = max(overviewSidePad, bar.Left+8)
	right = max(overviewSidePad, bar.Right+8)
	if bar.Left <= 0 && bar.Right <= 0 {
		top = max(0, bar.Height)
	}
	return left, right, top
}

func overviewHeaderHeight(windowW float32, bar ui.TitleBar) float32 {
	_, _, top := overviewHeaderInsets(bar)
	return overviewHeaderTopH + overviewFilterTrackHeight(overviewFilterRows(windowW)) + 8 + top
}

// overviewCardSize returns the size of every card. Cards keep one shape and
// one column width whatever the result count, so filtering a view never makes
// the remaining cards grow. A short window caps their height instead.
func overviewCardSize(windowW, windowH, headerH float32) (width, height float32) {
	contentW := min(max(windowW-2*overviewSidePad, 0), overviewGridMaxW)
	columns := max(1, overviewColumns(windowW))
	width = min(max(0, (contentW-float32(columns-1)*overviewGridGap)/float32(columns)), overviewCardMaxW)
	height = width * overviewCardAspect
	if windowH > 0 {
		room := max(overviewCardMinH, windowH-headerH-overviewTopPad-overviewBottomPad)
		height = min(height, room)
	}
	return width, height
}

func overviewTranscriptSize(cardW, cardH float32) (width, height float32) {
	width = max(0, cardW-2)
	height = max(0, cardH-overviewCardHeaderH-1)
	return width, height
}

func renderEmpty(c *ui.Context, args RenderArgs, total int, filter StatusFilter) {
	tx, p, tones := args.Messages, args.Palette, args.Tones
	ui.Column(c.Key("session-overview-empty")).
		FillWidth().MaxWidth(440).Padding(24, 24, 24, 24).
		Center().Gap(12).Children(func() {
		renderOverviewMark(c, p, 62, 17, 5.5)
		title := tx.OverviewEmptyTitle()
		body := tx.OverviewEmptyBody()
		if total > 0 && filter != FilterAll {
			title = tx.OverviewFilterEmptyTitle()
			body = tx.OverviewFilterEmptyBody()
		}
		ui.Text(c, title).
			FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		ui.Text(c, body).
			FontSize(kit.FontBody).TextColor(tones.Secondary).MaxLines(2)
		if total > 0 && filter != FilterAll && args.OnFilterChange != nil {
			btn := ui.ButtonBase(c.Key("session-overview-filter-empty-reset")).
				Height(28).Padding(0, 12).Radius(7).Center().
				Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).
				Label(tx.OverviewShowAll())
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Text(c, tx.OverviewShowAll()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).
					TextColor(p.Text).SingleLine()
			})
			btn.OnClick(func() {
				if args.OnFilterChange != nil {
					args.OnFilterChange(FilterAll)
				}
			})
		}
		ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Height(20).Padding(1, 6).Radius(5).Center().
				Background(p.SurfaceSubtle).Border(0.5, p.Border).
				Children(func() {
					ui.Text(c, "Esc").FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).
						FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
				})
			ui.Text(c, tx.OverviewClose()).
				FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
		})
	})
}

func renderQuietTranscript(c *ui.Context, tones kit.AgentTones, label string) {
	ui.Column(c).Fill().Center().Padding(16).Gap(10).Children(func() {
		ui.Box(c).Size(32, 32).Radius(9).Center().
			Background(tones.CardBg).Border(0.5, tones.CardBorder).
			Children(func() {
				ui.Column(c).Gap(3).AlignItems(ui.Start).Children(func() {
					for _, barW := range []float32{12, 8, 10} {
						ui.Box(c).Width(barW).Height(2).Radius(1).
							Background(tones.Tertiary.Alpha(0.42))
					}
				})
			})
		ui.Text(c, label).
			FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine()
	})
}

func renderShowAllTile(c *ui.Context, args RenderArgs, cardW, cardH float32) {
	p, tones := args.Palette, args.Tones
	btn := ui.ButtonBase(c.Key("session-overview-show-all-tile")).
		Width(cardW).Height(cardH).Shrink(0).Padding(0).Radius(12).Clip().
		Background(p.Canvas.Mix(p.Text, 0.016)).
		Border(0.5, p.Border.Alpha(0.86)).
		Label(args.Messages.OverviewShowAll()).
		Tooltip(args.Messages.OverviewShowAll())
	if btn.Pressed() {
		btn.Background(p.SurfaceRaised.Alpha(0.72)).
			Border(0.5, p.Accent.Alpha(0.34))
	} else if btn.Hovered() {
		btn.Background(p.SurfaceRaised.Alpha(0.58)).
			Border(0.5, p.Accent.Alpha(0.24))
	}
	btn.OnClick(func() {
		if args.OnFilterChange != nil {
			args.OnFilterChange(FilterAll)
		}
	})
	btn.Children(func() {
		ui.Column(c).Fill().Center().Gap(10).Children(func() {
			ui.Box(c).Opacity(0.68).Children(func() {
				renderOverviewMark(c, p, 34, 10, 3.4)
			})
			ui.Text(c, args.Messages.OverviewShowAll()).
				FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
			ui.Text(c, args.Messages.OverviewSessionsCountFmt(len(args.Sessions))).
				FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine()
		})
	})
}

func renderCard(
	c *ui.Context, args RenderArgs, card SessionCard,
	statusColors kit.SidebarSessionColors, cardW, cardH float32,
) {
	p, tones := args.Palette, args.Tones
	statusColor := overviewStatusColor(card.StatusKind, statusColors, p)
	previewBg := p.Canvas
	border := p.Border
	borderTint := float32(0)
	switch card.StatusKind {
	case StatusWaiting:
		borderTint = 0.18
	case StatusStalled:
		borderTint = 0.18
	case StatusFailed:
		borderTint = 0.15
	}
	if borderTint > 0 {
		border = border.Mix(statusColor, borderTint)
	}
	borderWidth := float32(0.5)
	shadowColor := ui.RGBA(18, 22, 38, 0.055)
	hoverShadow := ui.RGBA(18, 22, 38, 0.095)
	if args.Theme.Dark {
		shadowColor = ui.RGBA(0, 0, 0, 0.28)
		hoverShadow = ui.RGBA(0, 0, 0, 0.4)
	}
	if card.Active {
		border = p.Accent.Alpha(0.76)
		borderWidth = 1.15
	}
	previewW, previewH := overviewTranscriptSize(cardW, cardH)

	btn := ui.ButtonBase(c.Key("session-overview-card-"+card.ID)).
		Width(cardW).Height(cardH).Shrink(0).Padding(0).Radius(12).Clip().
		Background(previewBg).Border(borderWidth, border).
		Shadow(0, 7, 20, 0, shadowColor).
		Label(card.Title).
		Tooltip(args.Messages.OverviewJumpHint())
	if btn.Pressed() {
		btn.Border(max(borderWidth, 0.9), p.Accent.Alpha(0.5)).
			Shadow(0, 4, 14, 0, shadowColor)
	} else if btn.Hovered() {
		btn.Border(max(borderWidth, 0.85), p.Accent.Alpha(0.34)).
			Shadow(0, 10, 28, 0, hoverShadow)
	}
	btn.OnClick(func() {
		if args.OnSelect != nil {
			args.OnSelect(card.ID)
		}
	})

	btn.Children(func() {
		ui.Column(c).Fill().MinWidth(0).Children(func() {
			renderCardHeader(c, args, card, statusColor, statusColors.Completed, cardW)

			preview := ui.Column(c.Key("session-overview-window-" + card.ID)).
				Grow(1).FillWidth().MinHeight(0).MinWidth(0).Clip().
				LinearGradient(overviewPreviewGradient(args.Theme.Dark, p, previewBg))
			preview.Children(func() {
				body := ui.Box(c.Key("session-overview-transcript-body-" + card.ID)).
					Grow(1).FillWidth().MinHeight(0).MinWidth(0).Clip()
				body.Children(func() {
					if args.RenderTranscript != nil && !card.Quiet {
						args.RenderTranscript(c, card.ID, previewW, previewH)
						return
					}
					renderQuietTranscript(c, tones, args.Messages.OverviewNoActivity())
				})
				ui.Box(c.Key("session-overview-window-" + "bottom-fade-" + card.ID)).
					Absolute().Bottom(0).Left(0).Right(0).Height(16).
					IgnoreInput(true).
					LinearGradient(ui.LinearGradient{
						Angle: 0,
						Stops: []ui.GradientStop{
							{Color: overviewPreviewBottomColor(args.Theme.Dark, p), At: 0},
							{Color: overviewPreviewBottomColor(args.Theme.Dark, p).Alpha(0), At: 1},
						},
					})
			})

			ui.Box(c.Key("session-overview-divider-" + card.ID)).
				Absolute().Top(overviewCardHeaderH).Left(0).Right(0).Height(0.5).
				IgnoreInput(true).Background(p.Border.Alpha(0.9))
		})
	})
}

func renderCardHeader(c *ui.Context, args RenderArgs, card SessionCard, statusColor, unreadColor ui.Color, cardW float32) {
	p, tones := args.Palette, args.Tones
	meta := make([]string, 0, 3)
	if card.Project != "" {
		meta = append(meta, card.Project)
	}
	if card.Host != "" {
		meta = append(meta, card.Host)
	}
	if card.Engine != "" {
		meta = append(meta, card.Engine)
	}
	extra := card.BackgroundLabel
	if extra == "" {
		extra = card.PendingLabel
	}

	ui.Row(c).FillWidth().Height(overviewCardHeaderH).Gap(9).
		Padding(0, 12).AlignItems(ui.Center).MinWidth(0).
		Background(p.SurfaceSubtle).Children(func() {
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
			Dark: args.Theme.Dark, P: p, Name: card.Project,
			Size: 22, Radius: 6,
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				if card.HasUnread {
					ui.Box(c.Key("session-overview-unread-"+card.ID)).
						Size(5, 5).Radius(2.5).Shrink(0).
						Background(unreadColor).Label(args.Messages.OverviewUnread())
				}
				ui.Text(c, card.Title).
					Grow(1).Shrink(1).MinWidth(0).
					FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).
					SingleLine().TruncateMiddle()
				statusTag(c, statusColor, card.StatusLabel)
			})
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				if card.Devices.Files != "" {
					ui.Text(c, strings.Join(meta, " · ")).Shrink(1).MinWidth(0).
						FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine().TruncateMiddle()
					kit.RenderSessionDevices(c, args.Messages, kit.SessionDevicesOpts{
						Devices: card.Devices, Dark: args.Theme.Dark, FontSize: kit.FontMicro, Color: tones.Tertiary, NameMaxWidth: 80,
					}).Shrink(0)
					ui.Spacer(c)
				} else if len(meta) > 0 {
					ui.Text(c, strings.Join(meta, " · ")).
						Grow(1).Shrink(1).MinWidth(0).
						FontSize(kit.FontMicro).TextColor(tones.Tertiary).
						SingleLine().TruncateMiddle()
				} else {
					ui.Spacer(c)
				}
				if extra != "" && cardW >= 300 {
					ui.Text(c, extra).
						Shrink(0).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).
						TextColor(tones.Secondary).SingleLine()
				}
				if card.Elapsed != "" {
					ui.Text(c, card.Elapsed).
						Shrink(0).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).
						FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
				}
			})
		})
	})
}

func statusTag(c *ui.Context, color ui.Color, label string) {
	if strings.TrimSpace(label) == "" {
		return
	}
	ui.Row(c).Height(16).Gap(5).Shrink(0).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(color)
		ui.Text(c, label).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(color).SingleLine()
	})
}

func overviewStatusColor(kind StatusKind, colors kit.SidebarSessionColors, p kit.Palette) ui.Color {
	switch kind {
	case StatusBackground:
		return colors.Pending
	case StatusWaiting:
		return colors.AwaitingInput
	case StatusStalled, StatusFailed:
		return colors.Failed
	case StatusInterrupted:
		return colors.Pending
	case StatusIdle:
		return p.Tertiary
	default:
		return colors.Running
	}
}

func overviewPreviewGradient(dark bool, p kit.Palette, previewBg ui.Color) ui.LinearGradient {
	bottom := overviewPreviewBottomColor(dark, p)
	return ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: previewBg, At: 0},
			{Color: bottom, At: 1},
		},
	}
}

func overviewPreviewBottomColor(dark bool, p kit.Palette) ui.Color {
	if dark {
		return p.Canvas.Mix(ui.RGBA(5, 7, 12, 0.92), 0.55)
	}
	return p.Canvas.Mix(p.Pane, 0.55)
}

func renderOverviewMark(c *ui.Context, p kit.Palette, size, radius, gap float32) {
	cell := size * 0.17
	ui.Box(c).Size(size, size).Radius(radius).Center().
		Background(p.SurfaceSubtle).
		Border(0.5, p.Border).
		Children(func() {
			ui.Column(c).Gap(gap).Children(func() {
				ui.Row(c).Gap(gap).Children(func() {
					ui.Box(c).Size(cell, cell).Radius(1.5).Background(p.Accent)
					ui.Box(c).Size(cell, cell).Radius(1.5).Background(p.PixelSecondary)
				})
				ui.Row(c).Gap(gap).Children(func() {
					ui.Box(c).Size(cell, cell).Radius(1.5).Background(p.PixelTertiary)
					ui.Box(c).Size(cell, cell).Radius(1.5).Background(p.Accent.Alpha(0.55))
				})
			})
		})
}
