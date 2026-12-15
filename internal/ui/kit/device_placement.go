package kit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/locales"
)

type DevicePlacementState struct {
	Requirements        *kongproto.DeviceRequirements
	TargetServerID      string
	WorkspaceAttachMode string
	Open                bool
	NoMatch             bool
	// MountSetupErr says why the last tap on the action that enables mounts
	// on the selected device did nothing. It is empty once settings opened
	// there, or when the user turned the system prompt down.
	MountSetupErr string
	// MountSetupBusy is set from that tap until the device answered, which
	// takes as long as the user leaves its system prompt open.
	MountSetupBusy bool
	hardwareOpen   bool
	hostID         string
}

func (state *DevicePlacementState) SelectHost(serverID string) {
	serverID = NormalizeServerID(serverID)
	if state.hostID != "" && state.hostID != serverID {
		*state = DevicePlacementState{}
	}
	state.hostID = serverID
}

// Target returns the device picked to run the agent. It is empty while the
// project's own computer runs it, and while Kong picks one by requirements.
func (state *DevicePlacementState) Target() string {
	if state.Requirements != nil {
		return ""
	}
	return strings.TrimSpace(state.TargetServerID)
}

// SessionTargetServerID returns the device a session was created to run its
// agent on, or "" when the computer that holds the session runs it.
func SessionTargetServerID(session agentproto.Session) string {
	serverID := strings.TrimSpace(session.UserSelection.ServerID)
	if strings.EqualFold(serverID, LocalServerID) || strings.EqualFold(serverID, "self") {
		return ""
	}
	return serverID
}

func ExecutionDeviceServerID(session agentproto.Session) string {
	if serverID := SessionTargetServerID(session); serverID != "" {
		return serverID
	}
	serverID, _ := SplitServerEntityID(session.ID)
	return serverID
}

func DevicePlacementLabels(cards []kongproto.NodeCard, selected []string) []string {
	labels := slices.Clone(selected)
	for _, card := range cards {
		labels = append(labels, card.Labels...)
	}
	for index := range labels {
		labels[index] = strings.TrimSpace(labels[index])
	}
	slices.Sort(labels)
	labels = slices.Compact(labels)
	return slices.DeleteFunc(labels, func(label string) bool { return label == "" })
}

type DevicePlacementOptions struct {
	HostLabel           string
	Cards               func() []kongproto.NodeCard
	Disabled            bool
	HideLocalDevice     bool
	LocalHostID         string // Real host ID of the machine running this UI; never offered as a remote target.
	OnOpenFSKitSettings func(serverID string)
	OnRefreshDevices    func()
}

func RenderDevicePlacement(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState, options DevicePlacementOptions) {
	disabled := options.Disabled
	localHostID := strings.TrimSpace(options.LocalHostID)
	// A target saved before local cards were filtered must fall back to this device.
	if localHostID != "" && strings.EqualFold(strings.TrimSpace(state.TargetServerID), localHostID) {
		state.TargetServerID = ""
		state.WorkspaceAttachMode = ""
	}
	label := tx.DevicePlacementThisDevice()
	resolved := ""
	if options.Cards != nil {
		lookupHost := state.hostID
		if strings.TrimSpace(state.TargetServerID) != "" {
			lookupHost = state.TargetServerID
		}
		resolved = devicePlacementCardLabel(options.Cards(), lookupHost, options.HostLabel)
		if resolved == "" && strings.TrimSpace(state.TargetServerID) != "" {
			resolved = state.TargetServerID
		}
	}
	if resolved == "" {
		resolved = DisplayHostLabel(options.HostLabel)
	}
	if strings.EqualFold(resolved, tx.DevicesPairedUnnamed()) || strings.EqualFold(resolved, tx.GatewayIngressTitle()) {
		resolved = ""
	}
	if resolved != "" {
		label = resolved
	} else if options.HideLocalDevice {
		label = tx.DevicePlacementAutomatic()
	}
	if state.Requirements != nil {
		label = tx.DevicePlacementAutomatic()
	}
	pillH := max(float32(30), WorkspaceControlSize(c, 28))
	anchor := ui.ButtonBase(c.Key(key+"-open")).Height(pillH).Padding(0, 12).Radius(pillH/2).Gap(6).
		AlignItems(ui.Center).Justify(ui.Center).KeepFocus().
		Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Label(tx.DevicePlacementTitle() + ": " + label).Disabled(disabled)
	if anchor.Pressed() {
		anchor.Background(p.Pressed)
	} else if TouchHover(c, anchor) {
		anchor.Background(p.Hover)
	}
	anchor.Children(func() {
		SidebarMachineIcon.DrawView(c, 13, p.Muted, 0, true).Shrink(0)
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(220)
		WSChevronDownIcon.DrawView(c, 10, p.Muted, 0, true).Shrink(0)
	})
	anchor.OnClick(func() {
		PlayTouchHapticSelection(c)
		state.Open = !state.Open
		state.NoMatch = false
	})
	if state.NoMatch && !disabled {
		ui.Text(c.Key(key+"-no-match"), tx.DevicePlacementNoMatch()).FillWidth().FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
	}
	PhonePopoverOrSheet(c, anchor, PhonePopoverSheetOpts{
		Key: key, Open: &state.Open, Title: tx.DevicePlacementTitle(), SheetBg: p.SurfaceRaised, BorderCol: p.Border,
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Width(400).Padding(16, 16).Radius(14).Background(p.SurfaceRaised).Border(1, p.Border).
				AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6, 0, 0, 0)
		}
		ui.Column(c).FillWidth().Gap(0).Children(func() {
			ui.Text(c, tx.DevicePlacementTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.DevicePlacementSubtitle()).FontSize(11.5).TextColor(p.Muted).Margin(3, 0, 0, 0)

			automatic := state.Requirements != nil
			ui.Row(c).FillWidth().Margin(14, 0, 0, 0).Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.DevicePlacementAutomatic()).FontSize(13).FontWeight(500).TextColor(p.Text)
					ui.Text(c, tx.DevicePlacementAutomaticHint()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
				SettingsSwitchKeyed(c.Key(key+"-automatic"), &automatic).Label(tx.DevicePlacementAutomatic()).Disabled(disabled).OnChange(func() {
					if automatic {
						state.Requirements = &kongproto.DeviceRequirements{}
					} else {
						state.Requirements = nil
					}
				})
			})
			SettingsRule(c, p)

			var cards []kongproto.NodeCard
			if options.Cards != nil {
				cards = options.Cards()
			}
			if state.Requirements != nil {
				placementScroll(c, key+"-scroll").MaxHeight(240).Margin(12, 0, 0, 0).Children(func() {
					ui.Column(c).FillWidth().Gap(10).Children(func() {
						renderDeviceRequirements(c, key, p, tx, state.Requirements, cards, disabled)
						ui.Button(c.Key(key+"-hardware"), tx.DevicePlacementHardware()).Expanded(state.hardwareOpen).Disabled(disabled).OnClick(func() {
							state.hardwareOpen = !state.hardwareOpen
						})
						if state.hardwareOpen {
							renderDeviceHardwareFilters(c, key, p, tx, state.Requirements, cards, disabled)
						}
					})
				})
			} else {
				choices := devicePlacementChoices(tx, p, state, cards, options)
				ui.Text(c, tx.DevicePlacementChooseDevice()).FontSize(11).FontWeight(600).TextColor(p.Muted).Margin(12, 2, 6, 0)
				if len(choices) == 0 {
					ui.Text(c, tx.DevicePlacementNoRemoteDevices()).FontSize(12).TextColor(p.Muted)
				} else {
					placementScroll(c, key+"-scroll").MaxHeight(160).Children(func() {
						ui.Column(c.Key(key + "-choices")).FillWidth().Gap(6).Children(func() {
							for index := range choices {
								choice := choices[index]
								choiceKey := key + "-choice-" + choice.serverID
								if choice.serverID == "" {
									choiceKey = key + "-choice-default"
								}
								renderDevicePlacementChoice(c, choiceKey, p, choice, disabled, func() {
									state.TargetServerID = choice.serverID
									state.MountSetupErr = ""
									if choice.serverID == "" {
										state.WorkspaceAttachMode = ""
									} else {
										state.WorkspaceAttachMode = kongproto.WorkspaceAttachModeAttach
									}
								})
							}
						})
					})
					if card := selectedRemotePlacementCard(choices); card != nil {
						renderDevicePlacementWarning(c, key, p, tx, card, options, placementWarningState{
							disabled:  disabled,
							setupBusy: state.MountSetupBusy,
							setupErr:  state.MountSetupErr,
						})
					}
				}
			}

			ui.Row(c.Key(key+"-footer")).FillWidth().Margin(12, 0, 0, 0).Children(func() {
				if sheet {
					SettingsPrimaryButton(c, key+"-done", p, tx.DevicePlacementDone()).FillWidth().Height(32).OnClick(func() { state.Open = false })
					return
				}
				ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
					SettingsButton(c, key+"-done", p, tx.DevicePlacementDone()).MinWidth(64).OnClick(func() { state.Open = false })
				})
			})
		})
	})
}

// placementScroll is a scroll area of the placement popover. Its bar appears
// over the right edge while the pointer rests on the area, and a switch or a
// select's arrows end there, so the content keeps a gutter the width of the
// bar and the two never overlap.
func placementScroll(c *ui.Context, key string) ui.Element {
	gutter := float32(12)
	if theme := c.Theme(); theme != nil {
		gutter = theme.ScrollbarStyle.Resolve(theme).TrackWidth
	}
	return ui.Scroll(c.Key(key)).FillWidth().Shrink(1).MinHeight(0).Clip().Padding(0, gutter, 0, 0)
}

type devicePlacementChoice struct {
	serverID    string
	label       string
	detail      string
	detailColor ui.Color
	local       bool
	selected    bool
	card        *kongproto.NodeCard
}

func devicePlacementChoices(tx locales.Messages, p Palette, state *DevicePlacementState, cards []kongproto.NodeCard, options DevicePlacementOptions) []devicePlacementChoice {
	localHostID := strings.TrimSpace(options.LocalHostID)
	hostID := strings.TrimSpace(state.hostID)
	baseCard := devicePlacementCardByHostID(cards, hostID)
	baseLocal := hostID == "" || strings.EqualFold(hostID, LocalServerID) || (localHostID != "" && strings.EqualFold(hostID, localHostID))
	baseLabel := tx.DevicePlacementThisDevice()
	baseDetail := tx.DevicePlacementLocalHint()
	baseColor := p.Muted
	if !baseLocal {
		baseLabel = FirstDisplayHostLabelOr(options.HostLabel, devicePlacementCardLabel(cards, hostID, options.HostLabel), hostID)
		baseDetail = tx.DevicePlacementProjectHostHint()
	}
	if baseLabel == "" {
		baseLabel = tx.DevicePlacementThisDevice()
	}

	choices := make([]devicePlacementChoice, 0, len(cards)+1)
	if !options.HideLocalDevice || !baseLocal {
		choices = append(choices, devicePlacementChoice{
			label: baseLabel, detail: baseDetail, detailColor: baseColor, local: baseLocal,
			selected: strings.TrimSpace(state.TargetServerID) == "", card: baseCard,
		})
	}
	for index := range cards {
		card := &cards[index]
		hid := strings.TrimSpace(card.HostID)
		if hid == "" || strings.EqualFold(hid, hostID) || strings.EqualFold(hid, LocalServerID) ||
			(localHostID != "" && strings.EqualFold(hid, localHostID)) {
			continue
		}
		label := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname, hid)
		if baseLocal && options.HostLabel != "" && strings.EqualFold(label, DisplayHostLabel(options.HostLabel)) {
			continue
		}
		detail, detailColor := devicePlacementCardStatus(tx, p, card)
		choices = append(choices, devicePlacementChoice{
			serverID: hid, label: label, detail: detail, detailColor: detailColor,
			selected: strings.EqualFold(hid, strings.TrimSpace(state.TargetServerID)), card: card,
		})
	}

	return choices
}

func selectedRemotePlacementCard(choices []devicePlacementChoice) *kongproto.NodeCard {
	for index := range choices {
		if choices[index].selected && choices[index].serverID != "" && choices[index].card != nil {
			return choices[index].card
		}
	}
	return nil
}

func renderDevicePlacementChoice(c *ui.Context, key string, p Palette, choice devicePlacementChoice, disabled bool, onSelect func()) {
	dark := c.Theme().Dark
	row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(44).Padding(6, 8).Radius(9).
		Gap(10).AlignItems(ui.Center).KeepFocus().Disabled(disabled).Label(choice.label)
	if choice.selected {
		row.Background(p.Accent.Alpha(MapBoolFloat(dark, 0.16, 0.08)))
	} else {
		row.Background(ui.RGBA(0, 0, 0, 0))
	}
	switch {
	case row.Pressed() && choice.selected:
		row.Background(p.Accent.Alpha(MapBoolFloat(dark, 0.22, 0.13)))
	case row.Pressed():
		row.Background(p.Pressed)
	case TouchHover(c, row) && choice.selected:
		row.Background(p.Accent.Alpha(MapBoolFloat(dark, 0.19, 0.11)))
	case TouchHover(c, row):
		row.Background(p.Hover)
	}
	ApplyHoverColorTransition(c, row)
	ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
	row.Children(func() {
		iconColor := p.Muted
		if choice.selected {
			iconColor = p.Accent
		}
		ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
			icon := SidebarMachineIcon
			if choice.local {
				icon = WSDeviceIcon
			}
			icon.DrawView(c, 15, iconColor, 0, true).Shrink(0)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, choice.label).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Text(c, choice.detail).FontSize(11.5).TextColor(choice.detailColor).SingleLine().Ellipsis("…")
		})
		ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
			if choice.selected {
				CheckIcon.StandardView(c, p.Accent)
			}
		})
	})
	row.OnClick(func() {
		PlayTouchHapticSelection(c)
		onSelect()
	})
}

// placementWarningState is what the warning about a device that cannot mount
// shows besides the device itself: whether its buttons can be used, and why
// the last tap on one of them did nothing.
type placementWarningState struct {
	disabled  bool
	setupBusy bool
	setupErr  string
}

func renderDevicePlacementWarning(c *ui.Context, key string, p Palette, tx locales.Messages, card *kongproto.NodeCard, options DevicePlacementOptions, state placementWarningState) {
	disabled, setupErr := state.disabled, state.setupErr
	status := strings.TrimSpace(card.Capabilities.AttachedWorkspaceStatus)
	if card.Capabilities.SupportsAttachedWorkspace || status == kongproto.AttachedWorkspaceStatusReady || status == "" {
		return
	}
	detail := tx.DevicePlacementMountUnavailableFmt(attachedWorkspaceStatusLabel(tx, status))
	refresh := true
	switch status {
	case kongproto.AttachedWorkspaceStatusFSKitDisabled:
		detail = tx.DevicePlacementFSKitDisabled()
	case kongproto.AttachedWorkspaceStatusFSKitMissing:
		detail = tx.DevicePlacementFSKitMissingDetail()
	case kongproto.AttachedWorkspaceStatusWinFspMissing:
		detail = tx.DevicePlacementWinFspMissingDetail()
	default:
		refresh = false
	}
	ui.Column(c.Key(key+"-warning")).FillWidth().Padding(8, 9).Radius(9).Gap(7).Margin(10, 0, 0, 0).
		Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.22)).Children(func() {
		ui.Text(c, detail).FontSize(11.5).TextColor(p.Warning)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			installWinFsp := status == kongproto.AttachedWorkspaceStatusWinFspMissing && strings.EqualFold(card.Capabilities.OS, "windows")
			devName := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname)
			if (status == kongproto.AttachedWorkspaceStatusFSKitDisabled || installWinFsp) && options.OnOpenFSKitSettings != nil {
				openLabel := tx.DevicePlacementOpenFSKitSettings()
				switch {
				case installWinFsp && devName != "":
					openLabel = tx.DevicePlacementInstallRemoteWinFspFmt(devName)
				case installWinFsp:
					openLabel = tx.PermActionInstallWinFsp()
				case devName != "":
					openLabel = tx.DevicePlacementOpenRemoteFSKitFmt(devName)
				}
				sid := strings.TrimSpace(card.HostID)
				SettingsPrimaryButton(c, key+"-open-fskit", p, openLabel).Disabled(disabled || state.setupBusy).OnClick(func() {
					options.OnOpenFSKitSettings(sid)
				})
			}
			if refresh && options.OnRefreshDevices != nil {
				SettingsButton(c, key+"-refresh-fskit", p, tx.DevicePlacementRefreshStatus()).Disabled(disabled).
					OnClick(options.OnRefreshDevices)
			}
			if state.setupBusy {
				waitingFor := devName
				if waitingFor == "" {
					waitingFor = tx.DevicesPairedUnnamed()
				}
				ui.Text(c.Key(key+"-setup-waiting"), tx.DevicePlacementSetupWaitingFmt(waitingFor)).FontSize(11.5).TextColor(p.Warning)
			}
			if setupErr != "" {
				ui.Text(c.Key(key+"-setup-err"), setupErr).FontSize(11.5).TextColor(p.Danger)
			}
		})
	})
}

// MountSetupResultText explains a tap on the action that enables mounts on a
// device, for the cases in which nothing happened there. It is empty when the
// settings opened or the installer started, and when the user turned the
// system prompt down on purpose.
func MountSetupResultText(tx locales.Messages, device string, err error, out kongproto.WSFSOpenSettingsOutput) string {
	if device == "" {
		device = tx.DevicesPairedUnnamed()
	}
	switch {
	case err != nil:
		return tx.DevicePlacementSetupNoAnswerFmt(device, err.Error())
	case !out.Opened && strings.TrimSpace(out.OpenError) != "":
		return tx.DevicePlacementSetupFailedFmt(device, strings.TrimSpace(out.OpenError))
	}
	return ""
}

func devicePlacementCardByHostID(cards []kongproto.NodeCard, hostID string) *kongproto.NodeCard {
	if hostID == "" {
		return nil
	}
	for index := range cards {
		if strings.EqualFold(strings.TrimSpace(cards[index].HostID), hostID) {
			return &cards[index]
		}
	}
	return nil
}

func devicePlacementCardStatus(tx locales.Messages, p Palette, card *kongproto.NodeCard) (string, ui.Color) {
	if card == nil {
		return tx.DevicePlacementStatusUnknown(), p.Muted
	}
	status := strings.TrimSpace(card.Capabilities.AttachedWorkspaceStatus)
	if card.Capabilities.SupportsAttachedWorkspace || status == kongproto.AttachedWorkspaceStatusReady {
		return tx.DevicePlacementReady(), p.Success
	}
	if status == "" {
		return tx.DevicePlacementStatusUnknown(), p.Muted
	}
	return attachedWorkspaceStatusLabel(tx, status), p.Warning
}

func attachedWorkspaceStatusLabel(tx locales.Messages, raw string) string {
	switch strings.TrimSpace(raw) {
	case kongproto.AttachedWorkspaceStatusReady:
		return tx.DevicePlacementReady()
	case kongproto.AttachedWorkspaceStatusFSKitDisabled:
		return tx.DevicePlacementStatusFSKitDisabled()
	case kongproto.AttachedWorkspaceStatusFSKitMissing:
		return tx.DevicePlacementStatusFSKitMissing()
	case kongproto.AttachedWorkspaceStatusWinFspMissing:
		return tx.DevicePlacementStatusWinFspMissing()
	case kongproto.AttachedWorkspaceStatusFuseUnavailable:
		return tx.DevicePlacementStatusFuseUnavailable()
	case kongproto.AttachedWorkspaceStatusUnsupportedOS:
		return tx.DevicePlacementStatusRequiresMacOS26()
	default:
		return raw
	}
}

func devicePlacementCardLabel(cards []kongproto.NodeCard, hostID, rawLabel string) string {
	for _, card := range cards {
		matchesHost := hostID != "" && strings.EqualFold(strings.TrimSpace(card.HostID), strings.TrimSpace(hostID))
		matchesRaw := rawLabel != "" && strings.EqualFold(strings.TrimSpace(card.HostID), strings.TrimSpace(rawLabel))
		if !matchesHost && !matchesRaw {
			continue
		}
		if label := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname); label != "" {
			return label
		}
	}
	return ""
}

func renderDeviceRequirements(c *ui.Context, key string, p Palette, tx locales.Messages, req *kongproto.DeviceRequirements, cards []kongproto.NodeCard, disabled bool) {
	ui.Text(c, tx.DevicePlacementHint()).FontSize(12).TextColor(p.Muted)
	ui.Text(c, tx.DeviceLabelsTitle()).FontSize(13).TextColor(p.Text)
	labels := DevicePlacementLabels(cards, req.Labels)
	if len(labels) == 0 {
		ui.Text(c, tx.DevicePlacementNoLabels()).FontSize(12).TextColor(p.Muted)
	}
	for _, label := range labels {
		selected := slices.Contains(req.Labels, label)
		SettingsRow(c, p, label, "", func() {
			SettingsSwitchKeyed(c.Key(key+"-label-"+label), &selected).Label(label).Disabled(disabled).OnChange(func() {
				if selected {
					req.Labels = append(req.Labels, label)
				} else {
					req.Labels = slices.DeleteFunc(req.Labels, func(value string) bool { return value == label })
				}
			})
		})
	}
	renderDeviceMemoryMinimum(c, key+"-memory", p, tx.DevicePlacementMinMemory(), tx.DevicePlacementAny(), &req.MinMemoryBytes, disabled)
	renderDeviceMemoryMinimum(c, key+"-available", p, tx.DevicePlacementMinAvailableMemory(), tx.DevicePlacementAny(), &req.MinAvailableMemoryBytes, disabled)
}

func renderDeviceMemoryMinimum(c *ui.Context, key string, p Palette, title, anyLabel string, value *uint64, disabled bool) {
	ui.Text(c, title).FontSize(12).TextColor(p.Text)
	options := []SelectOption{{Value: "0", Label: anyLabel}}
	for _, gib := range []uint64{4, 8, 16, 32, 64, 128} {
		options = append(options, SelectOption{Value: strconv.FormatUint(gib<<30, 10), Label: strconv.FormatUint(gib, 10) + " GiB"})
	}
	selected := strconv.FormatUint(*value, 10)
	if !slices.ContainsFunc(options, func(option SelectOption) bool { return option.Value == selected }) {
		options = append(options, SelectOption{Value: selected, Label: FormatDeviceMemory(*value)})
	}
	SettingsSelect(c.Key(key), &selected, options).FillWidth().Label(title).Disabled(disabled).OnChange(func() {
		*value, _ = strconv.ParseUint(selected, 10, 64)
	})
}

func FormatDeviceMemory(bytes uint64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', -1, 64) + " GiB"
}
