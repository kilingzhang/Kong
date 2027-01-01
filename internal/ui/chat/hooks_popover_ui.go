package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// hooksCard lists the hooks that run with the agent of a pane, and has the user
// trust those that came new or changed.
type hooksCard struct {
	chatPane
	now func() hooksNow
}

// hooksNow is what is known of them.
type hooksNow struct {
	Hooks []agentproto.HookInfo
	// Pending are those that wait for the user's trust.
	Pending                   []agentproto.HookTrustTarget
	Warnings, Errs            []string
	Loaded, Loading, Mutating bool
	Err                       string
}

func (n hooksNow) busy() bool { return n.Loading || n.Mutating }

// hooksPopover is the card, which /hooks opens by the message box.
func (b composer) hooksPopover(anchor ui.Element) {
	open := func() *bool { return &b.Pv.ReqDeck.HooksPopoverOpen }
	live.Show(func() bool { return b.paneSupports(b.Blk, b.Pv, b.now.Agent, b.Host.SupportsHooksForServer) }, func() {
		surf, title := b.surf(), b.Tx.AgentHooksTitle()
		kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
			Key: "hooks-sheet-" + b.Blk.ID, Open: live.Field(open), Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
			OnOpenSheet: func() { b.Pv.CompFocus.ComposerFocused = false }, Place: sessionPopoverPlace,
		}, func(panel ui.Element, sheet bool) {
			if !sheet {
				b.sessionPopover(panel, 420)
			}
			d := hooksCard{chatPane: b.chatPane}
			d.now = live.Memo(d.known)
			live.Sync(func() {
				if st := d.target(); !st.Loaded && !st.Loading && st.Err == "" {
					d.agentRefreshHooksForPane(d.Blk, d.Pv)
				}
			})
			d.head()
			d.troubles()
			d.list(sheet)
		})
	})
}

// target is what is known of the hooks where the agent runs.
func (d hooksCard) target() *agentchat.HooksTargetState {
	req := d.request("")
	return d.ensureHooksTargetState(req.targetKey(), d.gwMgr.ServerGenFor(req.serverID))
}

func (d hooksCard) request(method string) agentHooksRPCRequest {
	r := agentHooksRPCRequest{method: method}
	r.serverID, r.engine, r.rawSessionID, r.cwd, r.threadID = d.agentBlockHooksTarget(d.Blk, d.Pv)
	return r
}

func (d hooksCard) known() hooksNow {
	st := d.target()
	n := hooksNow{
		Hooks: agentchat.UniqueHooks(st.Result), Pending: agentchat.PendingTrustTargets(st.Result),
		Loaded: st.Loaded, Loading: st.Loading, Mutating: st.Mutating, Err: st.Err,
	}
	n.Warnings, n.Errs = agentchat.UniqueHookWarningsAndErrors(st.Result)
	return n
}

// trust has the agent run hooks as they are now.
func (d hooksCard) trust(targets []agentproto.HookTrustTarget, all bool) {
	kit.PlayTouchHapticSelection()
	req := d.request("provider.hooks.trust")
	req.targets, req.all = targets, all
	d.agentRunHooksRPC(req)
}

// trustButton trusts what it stands by.
func (d hooksCard) trustButton(label string, busy, spins bool, trust func()) {
	kit.AgentReqActionButton(kit.AgentReqButtonOpts{
		Palette: d.P, Tones: d.Tones, Surface: d.surf(), Label: label, Primary: true, Disabled: busy, OnClick: trust,
	}).Children(func() {
		color := d.P.AccentOnSolid
		if busy {
			color = d.Tones.Secondary
		}
		if spins {
			kit.RenderPixelOrbitSpinner(11, d.T.Dark, d.P, kit.MotionContextDisabled())
		}
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(color), s.SingleLine(true))
	})
}

func (d hooksCard) head() {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
		kit.AgentShieldFullIcon.StandardView(d.P.Accent).Style(s.NoShrink(true))
		ui.Text(d.Tx.AgentHooksTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(d.P.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		again := ui.ButtonBase().Key("hooks-pop-refresh-"+d.Blk.ID).Label(d.Tx.AgentHooksRefresh()).Tooltip(d.Tx.AgentHooksRefresh()).
			Disabled(live.Of(func() bool { return d.now().busy() })).
			Style(s.Width(26), s.Height(26), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				kit.Hovered(s.Background(d.surf().RowHover)), s.Pressed(s.Background(d.P.Pressed)))
		again.Children(func() {
			live.Show(func() bool { return d.now().Loading }, func() {
				kit.RenderPixelOrbitSpinner(12, d.T.Dark, d.P, kit.MotionContextDisabled())
			}, func() { kit.RefreshIcon.StandardView(d.Tones.Secondary) })
		})
		again.OnClick(func() {
			kit.PlayTouchHapticSelection()
			d.agentRefreshHooksForPane(d.Blk, d.Pv)
		})
		type state struct{ Busy, Trusting bool }
		live.Show(func() bool { return len(d.now().Pending) > 0 }, func() {
			live.From(func() state { now := d.now(); return state{now.busy(), now.Mutating} }, func(st state) {
				label := d.Tx.AgentHooksTrustAll()
				if st.Trusting {
					label = d.Tx.AgentHooksTrusting()
				}
				d.trustButton(label, st.Busy, st.Trusting, func() { d.trust(d.now().Pending, true) })
			})
		})
	})
}

// troubles are what went wrong: as the hooks were asked for, and in them.
func (d hooksCard) troubles() {
	live.Show(func() bool { return d.now().Err != "" }, func() {
		row := ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.NoShrink(true))
		look := kit.ApplyNoticeSurface(row, kit.NoticeSurfaceOpts{Palette: d.P, CardBorder: d.Tones.CardBorder, BaseBg: d.surf().PopoverBg, Tone: kit.NoticeToneDanger, Radius: 10, Flat: true})
		kit.ApplyCollapseTransition(row).Children(func() {
			kit.StatusErrorIcon.StandardView(d.P.Danger).Style(s.NoShrink(true))
			ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(d.now().Err) })).Style(s.FontSize(kit.FontLabel), s.TextColor(look.Text), s.Grow(1), s.MinWidth(0)).Selectable()
		})
	})
	lines := func(of func() []string, color s.Color, ground, edge float32) {
		ui.For(live.Of(of), func(text string) string { return text }, func(text string) {
			ui.Row().Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(8), s.NoShrink(true), s.Background(color.Alpha(ground)), s.BorderWidth(.5), s.BorderColor(color.Alpha(edge))).Children(func() {
				ui.Text(pathfmt.ShortenHomeInText(text)).Style(s.FontSize(kit.FontCaption), s.TextColor(color), s.Grow(1), s.MinWidth(0)).Selectable()
			})
		})
	}
	lines(func() []string { return d.now().Errs }, d.P.Danger, .08, .24)
	lines(func() []string { return d.now().Warnings }, d.P.Warning, .09, .28)
}

func (d hooksCard) list(sheet bool) {
	const nothing, loading, some = 1, 2, 3
	live.From(func() int {
		switch now := d.now(); {
		case len(now.Hooks) > 0:
			return some
		case now.Loading:
			return loading
		case now.Loaded && now.Err == "":
			return nothing
		}
		return 0
	}, func(shows int) {
		said := func(text string) { ui.Text(text).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Secondary)) }
		switch shows {
		case loading:
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 4), s.Gap(8)).Children(func() {
				kit.RenderPixelOrbitSpinner(13, d.T.Dark, d.P, kit.MotionContextDisabled())
				said(d.Tx.AgentHooksLoading())
			})
		case nothing:
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 4)).Children(func() { said(d.Tx.AgentHooksEmpty()) })
		case some:
			d.hooks(kit.MapBoolFloat(sheet, 420, 320))
		}
	})
}

func (d hooksCard) hooks(high float32) {
	bar, long := kit.AgentReqScrollbarStyle(d.Tones), live.Of(func() bool { return len(d.now().Hooks) > 4 })
	scroll := ui.ScrollView().Key("hooks-pop-list-"+d.Blk.ID).Style(s.Width(s.Fill), s.MaxHeight(high), s.Shrink(1), s.MinHeight(0)).ScrollbarAxes(false, true).ScrollbarStyle(bar)
	scroll.Style(s.When(long, s.PaddingRight(bar.TrackWidth+4))).KeepScrollbars(!kit.UsesTouchControls())
	scroll.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
			type row struct {
				agentproto.HookInfo
				Busy bool
			}
			live.Each(func() []row {
				now := d.now()
				rows := make([]row, len(now.Hooks))
				for i, hook := range now.Hooks {
					rows[i] = row{hook, now.busy()}
				}
				return rows
			}, func(r row) string {
				return kit.FirstNonEmptyString(r.Key, r.SourcePath+"\x00"+r.EventName+"\x00"+r.Command)
			}, func(_ string, at func() row) {
				live.From(at, func(r row) { d.hook(r.HookInfo, r.Busy) })
			})
		})
	})
}

// hook is one hook: when it runs, whether it is trusted, and where it comes from.
func (d hooksCard) hook(h agentproto.HookInfo, busy bool) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(10), s.Gap(10), s.MinWidth(0), s.Background(d.surf().SegmentTrackBg),
		s.BorderWidth(.5), s.BorderColor(d.surf().PopoverBorder)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(h.EventName).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(d.P.Text), s.SingleLine(true))
				label, color, ground, edge := kit.HookTrustBadgeSpec(d.Tx, d.P, h.TrustStatus)
				kit.AgentReqPillBadge(ground, edge, color, label, false)
				if !h.Enabled {
					kit.AgentReqPillBadge(d.P.SurfaceSubtle, d.P.Border, d.P.Muted, d.Tx.AgentHooksDisabledBadge(), false)
				}
			})
			if detail := kit.HookDetailLine(d.Tx, d.Root, h); detail != "" {
				ui.Text(detail).Style(s.FontSize(kit.FontCaption), s.TextColor(d.Tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.Width(s.Fill), s.MinWidth(0))
			}
		})
		trust := agentchat.HookNeedsTrust(h)
		if !trust && h.IsManaged {
			return
		}
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			if trust {
				d.trustButton(d.Tx.AgentHooksTrustAction(), busy, false, func() {
					d.trust([]agentproto.HookTrustTarget{{Key: h.Key, CurrentHash: h.CurrentHash}}, false)
				})
			}
			if h.IsManaged {
				return
			}
			on := ui.NewSignal(h.Enabled)
			kit.SettingsSwitch(on).Label(d.Tx.AgentHooksEnabledLabel()).Disabled(busy).OnChange(func() {
				req := d.request("provider.hooks.set_enabled")
				req.toggleKey, req.toggleEnabled = h.Key, on.Peek()
				d.agentRunHooksRPC(req)
			})
		})
	})
}
