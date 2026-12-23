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

func ExecutionDeviceServerID(session agentproto.Session) string {
	if serverID := session.TargetServerID(); serverID != "" {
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
	// HostLabel is the name of the device with the project's files.
	HostLabel string
	Cards     func() []kongproto.NodeCard
	// Online reports whether a device, by its host ID, can take the chat
	// now; nil lists every device with a card.
	Online          func(hostID string) bool
	Disabled        bool
	HideLocalDevice bool
	LocalHostID     string // Real host ID of the machine running this UI; never offered as a remote target.
	// OnSetUp asks a device for the file access it lacks.
	OnSetUp          func(serverID string)
	OnRefreshDevices func()
}

// DevicePlacementRunner is where the chat runs when that is not the
// project's device, for the chip: "on {device}", or Kong's pick; "" while
// the project's device runs it.
func DevicePlacementRunner(tx locales.Messages, state *DevicePlacementState, cards []kongproto.NodeCard) string {
	if state.Requirements != nil {
		return tx.ChatChipOnKongPicks()
	}
	target := strings.TrimSpace(state.TargetServerID)
	if target == "" {
		return ""
	}
	return tx.ChatChipOn(FirstNonEmptyString(devicePlacementCardLabel(cards, target, ""), target))
}

// RenderDevicePlacementNoMatch says that no online device has the labels
// the chat asked for.
func RenderDevicePlacementNoMatch(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState) {
	if state.NoMatch {
		ui.Text(c.Key(key+"-no-match"), tx.DevicePlacementNoMatch()).FillWidth().FontSize(FontLabel).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
	}
}

// RenderDevicePlacementField is Run on Another Device as a form field, for
// a scheduled task: a pop-up button that names the device that runs it and
// opens the panel.
func RenderDevicePlacementField(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState, options DevicePlacementOptions) {
	label := FirstDisplayHostLabelOr(tx.DevicePlacementThisDevice(), options.HostLabel)
	switch {
	case state.Requirements != nil:
		label = tx.RunElsewhereKongPicks()
	case state.Target() != "":
		var cards []kongproto.NodeCard
		if options.Cards != nil {
			cards = options.Cards()
		}
		label = FirstNonEmptyString(devicePlacementCardLabel(cards, state.Target(), ""), state.Target())
	}
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := SettingsSurfacesFor(t)
	fill := segmentColor
	if t.Dark {
		fill = t.Background.Mix(ui.Hex("#ffffff"), .08)
	}
	b := ui.ButtonBase(c.Key(key+"-field")).Role(ui.RolePopUpButton).Label(tx.RunElsewhereRunsOn()+": "+label).
		Disabled(options.Disabled).Expanded(state.Open).
		Height(WorkspaceControlSize(c, 26)).Padding(0, 9, 0, 11).Gap(6).Radius(7).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(180).Border(1, t.Text.Alpha(.12))
	switch {
	case b.Pressed():
		fill = fill.Mix(t.Text, .07)
	case TouchHover(c, b):
		fill = fill.Mix(t.Text, .035)
	}
	b.Background(fill)
	ApplyHoverColorTransition(c, b)
	b.Children(func() {
		ui.Text(c, label).FontSize(FontBody).FontWeight(WeightMedium).SingleLine().Ellipsis("…").TextColor(t.Text).Shrink(1)
		ui.Box(c).Size(18, 18).Radius(5).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
			ChevronUpDown.StandardView(c, t.TextMuted)
		})
	})
	b.OnClick(func() {
		PlayTouchHapticSelection(c)
		state.Open = !state.Open
	})
	RenderDevicePlacementPanel(c, key, p, tx, state, b, options)
}

// RenderDevicePlacementPanel is Run on Another Device, anchored to the
// chat's chip while state.Open: the project's device, every other online
// device with its hardware, and Let Kong Pick by labels
// (docs/specs/devices.md 3.8).
func RenderDevicePlacementPanel(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState, anchor ui.Element, options DevicePlacementOptions) {
	disabled := options.Disabled
	localHostID := strings.TrimSpace(options.LocalHostID)
	// A target saved before local cards were filtered must fall back to this device.
	if localHostID != "" && strings.EqualFold(strings.TrimSpace(state.TargetServerID), localHostID) {
		state.TargetServerID = ""
		state.WorkspaceAttachMode = ""
	}
	PhonePopoverOrSheet(c, anchor, PhonePopoverSheetOpts{
		Key: key, Open: &state.Open, Title: tx.RunElsewhereTitle(), SheetBg: p.SurfaceRaised, BorderCol: p.Border,
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Width(380).Padding(14, 14).Radius(14).Background(p.SurfaceRaised).Border(1, p.Border).
				Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.18)).
				AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart).AttachEdgeMargin(6)
		}
		ui.Text(c, tx.RunElsewhereTitle()).FontSize(FontReading).FontWeight(WeightStrong).TextColor(p.Text).Margin(0, 0, 8, 2).Role(ui.RoleHeading)
		var cards []kongproto.NodeCard
		if options.Cards != nil {
			cards = options.Cards()
		}
		choices := devicePlacementChoices(tx, state, cards, options)
		placementScroll(c, key+"-scroll").MaxHeight(360).Children(func() {
			ui.Column(c.Key(key + "-choices")).FillWidth().Gap(2).Children(func() {
				for index := range choices {
					renderDevicePlacementChoice(c, key, p, tx, choices[index], state, options)
				}
				if len(choices) < 2 {
					ui.Text(c, tx.RunElsewhereNoOthers()).FontSize(FontLabel).TextColor(p.Muted).Margin(2, 8, 4, 8)
				}
				pick := devicePlacementChoice{pick: true, label: tx.RunElsewhereLetKongPick(), detail: tx.RunElsewhereLetKongPickHint(), selected: state.Requirements != nil}
				renderDevicePlacementChoice(c, key, p, tx, pick, state, options)
				if state.Requirements != nil {
					ui.Column(c.Key(key+"-requirements")).FillWidth().Gap(10).Padding(6, 8, 4, 36).Children(func() {
						renderDeviceRequirements(c, key, p, tx, state.Requirements, cards, disabled)
						ui.Button(c.Key(key+"-hardware"), tx.DevicePlacementHardware()).Expanded(state.hardwareOpen).Disabled(disabled).OnClick(func() {
							state.hardwareOpen = !state.hardwareOpen
						})
						if state.hardwareOpen {
							renderDeviceHardwareFilters(c, key, p, tx, state.Requirements, cards, disabled)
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
		ui.Row(c.Key(key+"-footer")).FillWidth().Margin(10, 0, 0, 0).Children(func() {
			if sheet {
				SettingsPrimaryButton(c, key+"-done", p, tx.DevicePlacementDone()).FillWidth().Height(32).OnClick(func() { state.Open = false })
				return
			}
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				SettingsButton(c, key+"-done", p, tx.DevicePlacementDone()).MinWidth(64).OnClick(func() { state.Open = false })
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
	serverID string
	label    string
	detail   string
	local    bool
	selected bool
	// pick is Let Kong Pick.
	pick bool
	// needsAccess marks a device that needs file access first, which Set Up
	// asks it for; blocked one that cannot open the project's files at all.
	needsAccess, blocked bool
	card                 *kongproto.NodeCard
}

func devicePlacementChoices(tx locales.Messages, state *DevicePlacementState, cards []kongproto.NodeCard, options DevicePlacementOptions) []devicePlacementChoice {
	localHostID := strings.TrimSpace(options.LocalHostID)
	hostID := strings.TrimSpace(state.hostID)
	baseCard := devicePlacementCardByHostID(cards, hostID)
	baseLocal := hostID == "" || strings.EqualFold(hostID, LocalServerID) || (localHostID != "" && strings.EqualFold(hostID, localHostID))
	// A phone has no projects of its own: its "local" device is the
	// computer it goes through, named by HostLabel.
	thisDevice := baseLocal && !options.HideLocalDevice
	baseLabel := tx.DevicePlacementThisDevice()
	if !thisDevice {
		baseLabel = FirstDisplayHostLabelOr(tx.DevicesUnnamed(), placementHostLabel(tx, options.HostLabel), devicePlacementCardLabel(cards, hostID, options.HostLabel))
	}

	choices := make([]devicePlacementChoice, 0, len(cards)+1)
	choices = append(choices, devicePlacementChoice{
		label: baseLabel, detail: tx.RunElsewhereFilesHere(), local: thisDevice,
		selected: state.Requirements == nil && strings.TrimSpace(state.TargetServerID) == "", card: baseCard,
	})
	for index := range cards {
		card := &cards[index]
		hid := strings.TrimSpace(card.HostID)
		if hid == "" || strings.EqualFold(hid, hostID) || strings.EqualFold(hid, LocalServerID) ||
			(localHostID != "" && strings.EqualFold(hid, localHostID)) {
			continue
		}
		if options.Online != nil && !options.Online(hid) {
			continue
		}
		label := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname, hid)
		// Without a card of its own, the project's device is known by name only.
		if baseCard == nil && options.HostLabel != "" && strings.EqualFold(label, DisplayHostLabel(options.HostLabel)) {
			continue
		}
		choice := devicePlacementChoice{
			serverID: hid, label: label, detail: DeviceHardwareSummary(card),
			selected: state.Requirements == nil && strings.EqualFold(hid, strings.TrimSpace(state.TargetServerID)), card: card,
		}
		if why, canSetUp := FileAccessNeed(tx, card); canSetUp {
			choice.needsAccess = true
		} else if why != "" {
			choice.blocked, choice.detail = true, why
		}
		choices = append(choices, choice)
	}
	return choices
}

// FileAccessNeed says why a device cannot open another computer's project
// files yet, and whether Set Up can fix that there; "" when it can open them.
func FileAccessNeed(tx locales.Messages, card *kongproto.NodeCard) (why string, canSetUp bool) {
	if card == nil {
		return "", false
	}
	switch status := card.Capabilities.MountStatus(); {
	case status == kongproto.AttachedWorkspaceStatusReady:
		return "", false
	case status == kongproto.AttachedWorkspaceStatusFSKitDisabled,
		status == kongproto.AttachedWorkspaceStatusWinFspMissing && strings.EqualFold(card.Capabilities.OS, "windows"):
		return tx.RunElsewhereNeedsAccess(), true
	default:
		return attachedWorkspaceStatusLabel(tx, status), false
	}
}

// placementHostLabel is a device name worth showing: not a placeholder
// such as "Unnamed device".
func placementHostLabel(tx locales.Messages, label string) string {
	shown := DisplayHostLabel(label)
	if strings.EqualFold(shown, tx.DevicesUnnamed()) || strings.EqualFold(shown, tx.GatewayIngressTitle()) {
		return ""
	}
	return label
}

func selectedRemotePlacementCard(choices []devicePlacementChoice) *kongproto.NodeCard {
	for index := range choices {
		if choices[index].selected && choices[index].serverID != "" && choices[index].card != nil {
			return choices[index].card
		}
	}
	return nil
}

func renderDevicePlacementChoice(c *ui.Context, key string, p Palette, tx locales.Messages, choice devicePlacementChoice, state *DevicePlacementState, options DevicePlacementOptions) {
	dark := c.Theme().Dark
	disabled := options.Disabled
	rowKey := key + "-choice-" + choice.serverID
	switch {
	case choice.pick:
		rowKey = key + "-choice-pick"
	case choice.serverID == "":
		rowKey = key + "-choice-default"
	}
	// The row is a pick button with Set Up beside it, never inside it: a
	// button in a button is neither reachable nor clickable on its own.
	wrap := ui.Row(c.Key(rowKey+"-wrap")).FillWidth().Radius(9).AlignItems(ui.Center).Padding(0, 8, 0, 0)
	if choice.blocked {
		wrap.Opacity(0.55)
	}
	ApplyHoverColorTransition(c, wrap)
	var row ui.Element
	wrap.Children(func() {
		row = ui.ButtonBase(c.Key(rowKey)).Grow(1).MinWidth(0).MinHeight(44).Padding(6, 0, 6, 8).
			Gap(10).AlignItems(ui.Center).KeepFocus().Disabled(disabled || choice.blocked).
			Label(choice.label).AccessSelected(choice.selected)
		switch {
		case row.Pressed() && choice.selected:
			wrap.Background(p.Accent.Alpha(MapBoolFloat(dark, 0.22, 0.13)))
		case row.Pressed():
			wrap.Background(p.Pressed)
		case TouchHover(c, row) && choice.selected:
			wrap.Background(p.Accent.Alpha(MapBoolFloat(dark, 0.19, 0.11)))
		case choice.selected:
			wrap.Background(p.Accent.Alpha(MapBoolFloat(dark, 0.16, 0.08)))
		case TouchHover(c, row) && !choice.blocked:
			wrap.Background(p.Hover)
		}
		ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
		row.Children(func() {
			iconColor := p.Muted
			if choice.selected {
				iconColor = p.Accent
			}
			ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
				icon := SidebarMachineIcon
				switch {
				case choice.pick:
					icon = AgentBoltOutlineIcon
				case choice.local:
					icon = WSDeviceIcon
				}
				icon.DrawView(c, 15, iconColor, 0, true).Shrink(0)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, choice.label).FontSize(FontBody).FontWeight(WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				detail, detailColor := choice.detail, p.Muted
				switch {
				case choice.needsAccess:
					detail, detailColor = tx.RunElsewhereNeedsAccess(), p.Warning
				case choice.blocked:
					detailColor = p.Warning
				}
				if detail != "" {
					ui.Text(c, detail).FontSize(FontLabel).TextColor(detailColor).SingleLine().Ellipsis("…")
				}
			})
		})
		if choice.needsAccess && options.OnSetUp != nil {
			sid := choice.serverID
			SettingsButton(c, rowKey+"-set-up", p, tx.RunElsewhereSetUp()).Shrink(0).Margin(0, 0, 0, 8).
				Disabled(disabled || state.MountSetupBusy).OnClick(func() {
				PlayTouchHapticSelection(c)
				state.MountSetupErr = ""
				state.NoMatch = false
				state.Requirements = nil
				state.TargetServerID = sid
				state.WorkspaceAttachMode = kongproto.WorkspaceAttachModeAttach
				options.OnSetUp(sid)
			})
		}
		ui.Box(c).Size(16, 16).Center().Shrink(0).Margin(0, 0, 0, 8).Children(func() {
			if choice.selected {
				CheckIcon.StandardView(c, p.Accent)
			}
		})
	})
	row.OnClick(func() {
		PlayTouchHapticSelection(c)
		state.MountSetupErr = ""
		state.NoMatch = false
		switch {
		case choice.pick:
			if state.Requirements == nil {
				state.Requirements = &kongproto.DeviceRequirements{}
			}
			state.TargetServerID, state.WorkspaceAttachMode = "", ""
		case choice.serverID == "":
			state.Requirements = nil
			state.TargetServerID, state.WorkspaceAttachMode = "", ""
		default:
			state.Requirements = nil
			state.TargetServerID = choice.serverID
			state.WorkspaceAttachMode = kongproto.WorkspaceAttachModeAttach
		}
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

// renderDevicePlacementWarning explains why the picked device cannot open
// the project's files yet, and checks again after Set Up.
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
	ui.Column(c.Key(key+"-warning")).FillWidth().Padding(8, 9).Radius(9).Gap(7).Margin(8, 0, 0, 0).
		Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.22)).Children(func() {
		ui.Text(c, detail).FontSize(FontLabel).TextColor(p.Warning)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			devName := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname)
			if refresh && options.OnRefreshDevices != nil {
				SettingsButton(c, key+"-refresh-fskit", p, tx.DevicePlacementRefreshStatus()).Disabled(disabled).
					OnClick(options.OnRefreshDevices)
			}
			if state.setupBusy {
				waitingFor := devName
				if waitingFor == "" {
					waitingFor = tx.DevicesUnnamed()
				}
				ui.Text(c.Key(key+"-setup-waiting"), tx.DevicePlacementSetupWaitingFmt(waitingFor)).FontSize(FontLabel).TextColor(p.Warning)
			}
			if setupErr != "" {
				ui.Text(c.Key(key+"-setup-err"), setupErr).FontSize(FontLabel).TextColor(p.Danger)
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
		device = tx.DevicesUnnamed()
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
	ui.Text(c, tx.DevicePlacementHint()).FontSize(FontLabel).TextColor(p.Muted)
	ui.Text(c, tx.DeviceLabelsTitle()).FontSize(FontBody).TextColor(p.Text)
	labels := DevicePlacementLabels(cards, req.Labels)
	if len(labels) == 0 {
		ui.Text(c, tx.DevicePlacementNoLabels()).FontSize(FontLabel).TextColor(p.Muted)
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
	ui.Text(c, title).FontSize(FontLabel).TextColor(p.Text)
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
