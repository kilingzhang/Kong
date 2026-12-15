package chat

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type AgentSandboxSelectProps struct {
	ServerID  string
	Engine    string
	Cwd       string
	Selected  *string
	Effective string
	IconOnly  bool
	OnSelect  func(string)
}

type agentSandboxPhoneRenderArgs struct {
	Surf        kit.AgentSurfaceSpec
	props       AgentSandboxSelectProps
	eff         string
	shownLabel  string
	options     []kit.SelectOption
	disabledMap map[string]agentproto.RuntimeModeLimit
	compactSand bool
	sandPadX    float32
	sandGap     float32
	iconColor   ui.Color
	labelColor  ui.Color
}

func agentSandboxIcon(mode string) kit.IconRef {
	switch agentproto.NormalizeRuntimeMode(mode) {
	case agentproto.RuntimeModeReadOnly:
		return kit.AgentShieldReadIcon
	case agentproto.RuntimeModeAuto:
		return kit.AgentSparkIcon
	case agentproto.RuntimeModeFullAccess:
		return kit.AgentShieldFullIcon
	default:
		return kit.AgentShieldWriteIcon
	}
}

func runtimeModeLimitsCacheKey(serverID, engine, cwd string) string {
	return pathfmt.NormalizeServerID(serverID) + "\x00" + agentproto.NormalizeEngine(engine) + "\x00" + strings.TrimSpace(cwd)
}

func (a *Controller) runtimeModeLimitsFor(serverID, engine, cwd string) ([]string, []agentproto.RuntimeModeLimit, bool) {
	if a == nil || a.State.StatCaches.runtimeModeLimits == nil {
		return nil, nil, false
	}
	entry := a.State.StatCaches.runtimeModeLimits[runtimeModeLimitsCacheKey(serverID, engine, cwd)]
	if entry == nil || entry.fetchedAt.IsZero() {
		return nil, nil, false
	}
	return entry.supported, entry.limits, true
}

func (a *Controller) ensureRuntimeModeLimitsAsync(serverID, engine, cwd string) {
	if a == nil {
		return
	}
	norm := agentproto.NormalizeEngine(engine)
	if !a.Host.ProviderCapabilitiesForServer(serverID, norm).SupportsRuntimeModeLimits {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	if a.State.StatCaches.runtimeModeLimits == nil {
		a.State.StatCaches.runtimeModeLimits = make(map[string]*agentRuntimeModeLimitEntry)
	}
	cleanCwd := strings.TrimSpace(cwd)
	key := runtimeModeLimitsCacheKey(sid, norm, cleanCwd)
	entry := a.State.StatCaches.runtimeModeLimits[key]
	if entry == nil {
		entry = &agentRuntimeModeLimitEntry{}
		a.State.StatCaches.runtimeModeLimits[key] = entry
	}
	if entry.inFlight || (!entry.fetchedAt.IsZero() && time.Since(entry.fetchedAt) < 30*time.Second) {
		return
	}
	entry.inFlight = true
	gen := a.gwMgr.ServerGenFor(sid)
	go func() {
		ctx := context.Background()
		var resp agentproto.RuntimeModeLimitsResponse
		err := a.gwMgr.CallServerNode(ctx, sid, "provider.runtime_mode_limits", map[string]any{
			"driver": norm,
			"cwd":    cleanCwd,
		}, &resp)
		a.Host.RunOnCodexBinaryMain(func() {
			if a.State.StatCaches.runtimeModeLimits == nil {
				a.State.StatCaches.runtimeModeLimits = make(map[string]*agentRuntimeModeLimitEntry)
			}
			cur := a.State.StatCaches.runtimeModeLimits[key]
			if cur == nil {
				cur = &agentRuntimeModeLimitEntry{}
				a.State.StatCaches.runtimeModeLimits[key] = cur
			}
			cur.inFlight = false
			if a.gwMgr.ServerGenFor(sid) != gen || !a.gwMgr.HasControlBackendFor(sid) {
				return
			}
			cur.fetchedAt = time.Now()
			if err != nil {
				return
			}
			changed := !slices.Equal(cur.supported, resp.SupportedModes) || !slices.Equal(cur.limits, resp.Limits)
			cur.supported = slices.Clone(resp.SupportedModes)
			cur.limits = slices.Clone(resp.Limits)
			if changed {
				a.Host.InvalidateAllWindows()
			}
		})
	}()
}

func (a *Controller) SandboxModesAndLimitsFor(tx locales.Messages, serverID, engine, cwd, effective string) ([]kit.SelectOption, map[string]agentproto.RuntimeModeLimit) {
	norm := agentproto.NormalizeEngine(engine)
	eff := agentproto.NormalizeRuntimeMode(effective)
	supported, limits, hasCached := a.runtimeModeLimitsFor(serverID, norm, cwd)

	supportsAuto := eff == agentproto.RuntimeModeAuto
	if !supportsAuto {
		catModes := a.Host.SupportedRuntimeModesForServer(serverID, norm)
		switch {
		case hasCached && len(supported) > 0 && a.Host.ProviderCapabilitiesForServer(serverID, norm).SupportsRuntimeModeLimits:
			supportsAuto = slices.Contains(supported, agentproto.RuntimeModeAuto)
		case len(catModes) > 0:
			supportsAuto = slices.Contains(catModes, agentproto.RuntimeModeAuto)
		}
	}

	options := make([]kit.SelectOption, 0, 4)
	options = append(options, kit.SelectOption{Value: agentproto.RuntimeModeFullAccess, Label: tx.AgentSandboxFullAccess()})
	if supportsAuto {
		options = append(options, kit.SelectOption{Value: agentproto.RuntimeModeAuto, Label: tx.AgentSandboxAuto()})
	}
	options = append(options,
		kit.SelectOption{Value: agentproto.RuntimeModeWorkspaceWrite, Label: tx.AgentSandboxWorkspaceWrite()},
		kit.SelectOption{Value: agentproto.RuntimeModeReadOnly, Label: tx.AgentSandboxReadOnly()},
	)

	var disabledMap map[string]agentproto.RuntimeModeLimit
	for _, lim := range limits {
		if !lim.Disabled {
			continue
		}
		if disabledMap == nil {
			disabledMap = make(map[string]agentproto.RuntimeModeLimit, len(limits))
		}
		disabledMap[agentproto.NormalizeRuntimeMode(lim.Mode)] = lim
	}
	return options, disabledMap
}

func sandboxModeLabel(tx locales.Messages, options []kit.SelectOption, eff string) string {
	for _, opt := range options {
		if opt.Value == eff {
			return opt.Label
		}
	}
	return tx.AgentSandboxFullAccess()
}

func (a *Controller) AgentSandboxSelect(c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages, props AgentSandboxSelectProps) ui.Element {
	eff := agentproto.NormalizeRuntimeMode(props.Effective)
	if eff == agentproto.RuntimeModeReviewed {
		return a.autoReviewButton(c, p, tones, tx, props)
	}
	options, disabledMap := a.SandboxModesAndLimitsFor(tx, props.ServerID, props.Engine, props.Cwd, eff)
	surf := a.Host.AgentSurfaces(t, p)
	shownLabel := sandboxModeLabel(tx, options, eff)

	compactSand := props.IconOnly || (a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() && a.Host.Viewport().UsableW < 460)
	sandPadX := float32(7)
	sandGap := float32(5)
	if compactSand {
		sandPadX = 5
		sandGap = 3
	}
	iconColor := tones.Secondary
	labelColor := tones.Secondary
	if eff == agentproto.RuntimeModeFullAccess {
		iconColor = p.Warning
	}

	if kit.IsPhoneWorkspace(c) {
		return a.renderAgentSandboxPhoneButton(c, p, tones, tx, agentSandboxPhoneRenderArgs{
			Surf: surf, props: props, eff: eff, shownLabel: shownLabel,
			options: options, disabledMap: disabledMap,
			compactSand: compactSand, sandPadX: sandPadX, sandGap: sandGap,
			iconColor: iconColor, labelColor: labelColor,
		})
	}

	sel := ui.SelectBase(c, props.Selected)
	b := sel.Trigger
	b.Height(a.composerMetaControlHeight(c)).Padding(0, sandPadX).Radius(6).Gap(sandGap).AlignItems(ui.Center).Shrink(0).Label(shownLabel)
	if props.IconOnly {
		b.Tooltip(shownLabel)
	}
	if b.Pressed() {
		b.Background(p.Pressed)
		a.ensureRuntimeModeLimitsAsync(props.ServerID, props.Engine, props.Cwd)
	} else if kit.TouchHover(c, b) {
		b.Background(surf.RowHover)
	}
	b.Children(func() {
		agentSandboxIcon(eff).StandardView(c, iconColor).Shrink(0)
		if !compactSand {
			ui.Text(c, shownLabel).FontSize(12).TextColor(labelColor).SingleLine()
		}
	})

	sel.Popup(func(panel ui.Element) {
		a.ensureRuntimeModeLimitsAsync(props.ServerID, props.Engine, props.Cwd)
		panel.Margin(4, 0, 0, 0).Padding(4).Radius(8).MinWidth(172).MaxWidth(280).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.22))
		for _, opt := range options {
			isActive := opt.Value == eff
			lim, isDisabled := disabledMap[opt.Value]
			reason := strings.TrimSpace(lim.Reason)
			item := sel.Item(opt.Value).Row().AlignItems(ui.Center).Gap(8).
				Padding(4, 10).Radius(5).Label(opt.Label)
			if isDisabled && reason != "" {
				item.MinHeight(kit.WorkspaceControlSize(c, 38))
			} else {
				item.Height(kit.WorkspaceControlSize(c, 26))
			}
			if isDisabled {
				item.Disabled(true).Opacity(0.5)
				if reason != "" {
					item.Tooltip(tx.AgentSandboxModeRestricted(reason))
				}
			} else {
				if props.OnSelect != nil {
					value := opt.Value
					item.OnClick(func() {
						if props.Selected != nil {
							*props.Selected = value
						}
						props.OnSelect(value)
					})
				}
				if item.Highlighted() {
					item.Background(surf.RowSelected)
				}
			}
			itemIconColor := tones.Secondary
			if opt.Value == agentproto.RuntimeModeFullAccess {
				itemIconColor = p.Warning
			}
			item.Children(func() {
				agentSandboxIcon(opt.Value).StandardView(c, itemIconColor).Shrink(0)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, opt.Label).FontSize(12).SingleLine().Ellipsis("…").MinWidth(0)
					if isDisabled && reason != "" {
						ui.Text(c, tx.AgentSandboxModeRestricted(reason)).FontSize(10.5).TextColor(tones.Tertiary).
							SingleLine().Ellipsis("…").MaxWidth(210).MinWidth(0)
					}
				})
				if isActive {
					kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
				} else {
					ui.Box(c).Size(16, 16).Shrink(0)
				}
			})
		}
	})
	return b
}

// autoReviewButton stands where other sessions pick their access. A bot works
// under Auto Review, which is the same for all of them and set in Settings.
func (a *Controller) autoReviewButton(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, props AgentSandboxSelectProps) ui.Element {
	label, icon, color := tx.BotsReview(), kit.AgentShieldWriteIcon, tones.Secondary
	if a.Host.Bots().Review().Off {
		label, icon, color = tx.AgentSandboxFullAccess(), kit.AgentShieldFullIcon, p.Warning
	}
	b := ui.ButtonBase(c).Height(a.composerMetaControlHeight(c)).Padding(0, 7).Radius(6).Gap(5).AlignItems(ui.Center).Shrink(0).
		Label(label).Tooltip(tx.BotsReviewManage())
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	b.Children(func() {
		icon.StandardView(c, color).Shrink(0)
		if !props.IconOnly {
			ui.Text(c, label).FontSize(12).TextColor(tones.Secondary).SingleLine()
		}
	})
	b.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		a.Host.OpenSettingsCategory("bots")
	})
	return b
}

func (a *Controller) renderAgentSandboxPhoneButton(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, args agentSandboxPhoneRenderArgs,
) ui.Element {
	surf, props, eff, shownLabel := args.Surf, args.props, args.eff, args.shownLabel
	options, disabledMap := args.options, args.disabledMap
	compactSand, sandPadX, sandGap := args.compactSand, args.sandPadX, args.sandGap
	iconColor, labelColor := args.iconColor, args.labelColor

	disableMotion := a.Host.AgentMotionDisabled(c)
	sheetOpen := ui.Local(c.Root(), agentBottomSheetOpenKey{"sandbox-sheet", props.Selected}, func() bool { return false })
	b := ui.ButtonBase(c).
		Height(a.composerMetaControlHeight(c)).Padding(0, sandPadX).Radius(6).Gap(sandGap).
		AlignItems(ui.Center).Shrink(0).Role(ui.RolePopUpButton).Label(shownLabel)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if *sheetOpen {
		b.Background(surf.RowSelected)
	}
	kit.ApplyTouchPressScale(c, b, 0.95, disableMotion)
	b.Children(func() {
		agentSandboxIcon(eff).StandardView(c, iconColor).Shrink(0)
		if !compactSand {
			ui.Text(c, shownLabel).FontSize(12).TextColor(labelColor).SingleLine()
		}
	})
	b.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		*sheetOpen = !*sheetOpen
		if *sheetOpen {
			a.ensureRuntimeModeLimitsAsync(props.ServerID, props.Engine, props.Cwd)
		}
	})
	kit.PhonePopoverOrSheet(c, b, kit.PhonePopoverSheetOpts{Key: fmt.Sprintf("sandbox-sheet-%p", props.Selected), Open: sheetOpen, Title: shownLabel,
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() { a.Host.BlurFocusedInputs(c) }}, func(panel ui.Element, _ bool) {
		a.ensureRuntimeModeLimitsAsync(props.ServerID, props.Engine, props.Cwd)
		ui.Column(c).FillWidth().Gap(4).Padding(4, 0, 8, 0).Children(func() {
			for _, opt := range options {
				itemOpt := opt
				isActive := itemOpt.Value == eff
				lim, isDisabled := disabledMap[itemOpt.Value]
				reason := strings.TrimSpace(lim.Reason)
				row := ui.ButtonBase(c.Key("sandbox-opt-"+itemOpt.Value)).
					FillWidth().MinHeight(46).Padding(6, 14).Radius(10).Gap(10).
					AlignItems(ui.Center).Justify(ui.Start).Label(itemOpt.Label).AccessSelected(isActive).Disabled(isDisabled)
				if isDisabled {
					row.Opacity(0.5)
				} else if row.Pressed() {
					row.Background(p.Pressed)
				} else if isActive {
					row.Background(surf.RowSelected)
				}
				if !isDisabled {
					kit.ApplyTouchPressScale(c, row, 0.98, disableMotion)
				}
				rowIconCol := tones.Secondary
				if itemOpt.Value == agentproto.RuntimeModeFullAccess {
					rowIconCol = p.Warning
				} else if isActive {
					rowIconCol = p.Accent
				}
				row.Children(func() {
					agentSandboxIcon(itemOpt.Value).StandardView(c, rowIconCol).Shrink(0)
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, itemOpt.Label).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
						if isDisabled && reason != "" {
							ui.Text(c, tx.AgentSandboxModeRestricted(reason)).FontSize(11.5).TextColor(tones.Tertiary).
								SingleLine().Ellipsis("…").MinWidth(0)
						}
					})
					if isActive {
						kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
					}
				})
				if !isDisabled {
					row.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						if props.Selected != nil {
							*props.Selected = itemOpt.Value
						}
						if props.OnSelect != nil {
							props.OnSelect(itemOpt.Value)
						}
						*sheetOpen = false
						c.Invalidate()
					})
				}
			}
		})
	})
	return b
}
