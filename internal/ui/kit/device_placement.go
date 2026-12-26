package kit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/locales"
)

type DevicePlacementState struct {
	Requirements   *kongproto.DeviceRequirements
	TargetServerID string
	Open           bool
	NoMatch        bool
	// MountSetupErr says why the last tap on the action that enables mounts
	// on the selected device did nothing. It is empty once settings opened
	// there, or when the user turned the system prompt down.
	MountSetupErr string
	// MountSetupBusy is set from that tap until the device answered, which
	// takes as long as the user leaves its system prompt open.
	MountSetupBusy bool
	hardwareOpen   bool
	reveal         bool // Requirements just unfolded, to scroll to.
	hostID         string
}

func (state *DevicePlacementState) SelectHost(serverID string) {
	serverID = NormalizeServerID(serverID)
	if state.hostID != "" && state.hostID != serverID {
		*state = DevicePlacementState{}
	}
	state.hostID = serverID
}

// projectIsAt reports whether the project's device is the one running this
// interface, which has two names.
func (state *DevicePlacementState) projectIsAt(localHostID string) bool {
	return state.hostID == "" || strings.EqualFold(state.hostID, LocalServerID) || strings.EqualFold(state.hostID, localHostID)
}

// Target returns the device picked to run the agent. It is empty while the
// project's own computer runs it, and while Kong picks one by requirements.
func (state *DevicePlacementState) Target() string {
	if state.Requirements != nil {
		return ""
	}
	return strings.TrimSpace(state.TargetServerID)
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
	LocalHostID     string // Real host ID of the machine running this UI.
	// OnSetUp asks a device for the file access it lacks.
	OnSetUp func(serverID string)
	// OnCheckAgain asks a device whether it has that access by now.
	OnCheckAgain func(serverID string)
	// Surface colors the panel as the popovers beside it; without one it has
	// the Classic colors.
	Surface AgentSurfaceSpec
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

// placementPen draws the parts of Run on Another Device.
type placementPen struct {
	key      string
	p        Palette
	tx       locales.Messages
	surf     AgentSurfaceSpec
	state    *DevicePlacementState
	options  DevicePlacementOptions
	cards    []kongproto.NodeCard
	sheet    bool
	disabled bool
}

// RenderDevicePlacementPanel is Run on Another Device, anchored to the
// chat's chip while state.Open: a line for the project's device and for every
// other online device with its hardware, then Let Kong Pick by labels. A pick
// closes it, unless there is more to do (docs/specs/devices.md 3.8).
func RenderDevicePlacementPanel(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState, anchor ui.Element, options DevicePlacementOptions) {
	localHostID := strings.TrimSpace(options.LocalHostID)
	// The device with the project is no other device.
	if localHostID != "" && state.projectIsAt(localHostID) && strings.EqualFold(strings.TrimSpace(state.TargetServerID), localHostID) {
		state.TargetServerID = ""
	}
	surf := options.Surface
	if surf == (AgentSurfaceSpec{}) {
		surf = AgentSurfaces(1, c.Theme(), p)
	}
	PhonePopoverOrSheet(c, anchor, PhonePopoverSheetOpts{
		Key: key, Open: &state.Open, Title: tx.RunElsewhereTitle(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		d := placementPen{key: key, p: p, tx: tx, surf: surf, state: state, options: options, sheet: sheet, disabled: options.Disabled}
		if options.Cards != nil {
			d.cards = options.Cards()
		}
		choices := devicePlacementChoices(tx, state, d.cards, options)
		if !sheet {
			shadow := ui.RGBA(15, 15, 22, 0.14)
			if c.Theme().Dark {
				shadow = ui.RGBA(0, 0, 0, 0.44)
			}
			panel.Column().Clip().Width(332).Padding(0).Gap(0).Radius(10).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).Shadow(0, 10, 28, -2, shadow).
				AttachEdgeMargin(10).Label(tx.RunElsewhereTitle())
			// The title, a line for each device, and Let Kong Pick.
			PlacePickerPanel(c, panel, anchor, min(320, max(240, 78+34*float32(len(choices)))))
		}
		d.title(c)
		scroll := ui.Scroll(c.Key(key+"-scroll")).FillWidth().Shrink(1).MinHeight(0).ScrollbarAxes(false, !sheet)
		scroll.Children(func() {
			ui.Column(c.Key(key + "-choices")).FillWidth().Children(func() {
				d.group(c, "-devices", func() {
					for index := range choices {
						d.choice(c, choices[index])
					}
					if len(choices) < 2 {
						ui.Text(c, tx.RunElsewhereNoOthers()).FontSize(FontLabel).TextColor(p.Tertiary).Padding(6, d.rowPadX())
					}
				})
				if card := selectedRemotePlacementCard(choices); card != nil {
					d.warning(c, card)
				}
				ui.Box(c).Height(1).FillWidth().Background(surf.PopoverBorder).Shrink(0)
				d.group(c, "-kong", func() {
					d.choice(c, devicePlacementChoice{pick: true, label: tx.RunElsewhereLetKongPick(), detail: tx.RunElsewhereLetKongPickHint(), selected: state.Requirements != nil})
				})
				if state.Requirements != nil {
					d.requirements(c)
				}
			})
		})
		if state.Requirements != nil {
			d.done(c)
		}
	})
}

// PlacePickerPanel puts a picker's panel under its control, where it leaves
// the message in view, or above it when less than least of it would fit there.
func PlacePickerPanel(c *ui.Context, panel, anchor ui.Element, least float32) {
	const full, edge = float32(440), float32(18)
	_, winH := c.Size()
	at := anchor.LayoutBounds()
	if below := winH - at.Y - at.H - edge; below >= least {
		panel.MaxHeight(min(full, below)).Margin(6, 0, 0, 0).AttachTo(anchor, ui.AnchorBottomStart, ui.AnchorTopStart)
		return
	}
	panel.MaxHeight(min(full, max(least, at.Y-edge))).Margin(0, 0, 6, 0).AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart)
}

func (d placementPen) title(c *ui.Context) {
	title := ui.Text(c, d.tx.RunElsewhereTitle()).FontWeight(WeightStrong).SingleLine().Shrink(0).Role(ui.RoleHeading)
	if d.sheet {
		title.FontSize(FontHeading).TextColor(d.p.Text).Padding(0, d.rowPadX(), 8, d.rowPadX())
		return
	}
	title.FontSize(FontCaption).TextColor(d.p.Tertiary).Padding(9, 14, 0, 14)
}

// group sets rows in from the panel's edges, so that their words start
// under the title's.
func (d placementPen) group(c *ui.Context, key string, rows func()) {
	col := ui.Column(c.Key(d.key + key)).FillWidth().Shrink(0).Gap(2)
	if d.sheet {
		col.Padding(4, 0)
	} else {
		col.Padding(5, 6)
	}
	col.Children(rows)
}

func (d placementPen) rowPadX() float32 {
	if d.sheet {
		return 12
	}
	return 8
}

// done closes the panel once the requirements are chosen, the only choice
// that takes more than one press.
func (d placementPen) done(c *ui.Context) {
	ui.Box(c).Height(1).FillWidth().Background(d.surf.PopoverBorder).Shrink(0)
	row := ui.Row(c.Key(d.key + "-footer")).FillWidth().Shrink(0).Justify(ui.End)
	closePanel := func() { d.state.Open = false }
	if d.sheet {
		row.Padding(10, 0, 0, 0).Children(func() {
			SettingsPrimaryButton(c, d.key+"-done", d.p, d.tx.DevicePlacementDone()).FillWidth().OnClick(closePanel)
		})
		return
	}
	row.Padding(8, 14).Children(func() {
		SettingsButton(c, d.key+"-done", d.p, d.tx.DevicePlacementDone()).MinWidth(64).OnClick(closePanel)
	})
}

type devicePlacementChoice struct {
	serverID string
	label    string
	detail   string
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
	baseLocal := state.projectIsAt(localHostID)
	// A phone has no projects of its own: its "local" device is the
	// computer it goes through, named by HostLabel.
	thisDevice := baseLocal && !options.HideLocalDevice
	baseLabel := tx.DevicePlacementThisDevice()
	if !thisDevice {
		baseLabel = FirstDisplayHostLabelOr(tx.DevicesUnnamed(), placementHostLabel(tx, options.HostLabel), devicePlacementCardLabel(cards, hostID, options.HostLabel))
	}

	choices := make([]devicePlacementChoice, 0, len(cards)+1)
	choices = append(choices, devicePlacementChoice{
		label: baseLabel, detail: tx.RunElsewhereFilesHere(),
		selected: state.Requirements == nil && strings.TrimSpace(state.TargetServerID) == "", card: baseCard,
	})
	for index := range cards {
		card := &cards[index]
		hid := strings.TrimSpace(card.HostID)
		if hid == "" || strings.EqualFold(hid, hostID) || strings.EqualFold(hid, LocalServerID) ||
			baseLocal && strings.EqualFold(hid, localHostID) {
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
			serverID: hid, label: label, detail: deviceHardwareShort(card),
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

// deviceHardwareShort is a device's chip and memory for the end of a line,
// whose icon already names the system: "Apple M4 · 16 GiB".
func deviceHardwareShort(card *kongproto.NodeCard) string {
	if hw := card.Hardware; hw != nil {
		chip := FirstNonEmptyString(shortChipName(hw.Chip), hw.Model)
		switch {
		case hw.MemoryBytes == 0 && chip != "":
			return chip
		case chip == "" && hw.MemoryBytes > 0:
			return FormatDeviceMemory(hw.MemoryBytes)
		case chip != "":
			return chip + " · " + FormatDeviceMemory(hw.MemoryBytes)
		}
	}
	return DeviceOSName(FirstNonEmptyString(card.Capabilities.OS, card.Platform))
}

// shortChipName drops what PC makers add to a chip's name: "13th Gen
// Intel(R) Core(TM) i9-13900K CPU @ 3.00GHz" is "Intel Core i9-13900K".
func shortChipName(chip string) string {
	chip = strings.NewReplacer("(R)", "", "(TM)", "", "(r)", "", "(tm)", "").Replace(chip)
	chip, _, _ = strings.Cut(chip, " @ ")
	words := strings.Fields(chip)
	if len(words) > 2 && strings.EqualFold(words[1], "Gen") {
		words = words[2:]
	}
	for len(words) > 1 {
		last := words[len(words)-1]
		if !strings.EqualFold(last, "CPU") && !strings.EqualFold(last, "Processor") && !strings.HasSuffix(last, "-Core") {
			break
		}
		words = words[:len(words)-1]
	}
	return strings.Join(words, " ")
}

// choice is one line: the device, and what speaks for or against it at the
// line's end.
func (d placementPen) choice(c *ui.Context, choice devicePlacementChoice) {
	p, state := d.p, d.state
	rowKey := d.key + "-choice-" + choice.serverID
	icon := AgentBoltOutlineIcon
	switch {
	case choice.pick:
		rowKey = d.key + "-choice-pick"
	default:
		if choice.serverID == "" {
			rowKey = d.key + "-choice-default"
		}
		platform := ""
		if card := choice.card; card != nil {
			platform = FirstNonEmptyString(card.Capabilities.OS, card.Platform)
		}
		icon = PlatformDeviceIcon(platform)
	}
	rowH, radius, nameSize, detailSize := WorkspaceControlSize(c, 32), float32(7), FontBody, FontCaption
	if d.sheet {
		rowH, radius, nameSize, detailSize = 48, 10, FontHeading, FontLabel
	}
	detail, detailColor := choice.detail, p.Tertiary
	if choice.needsAccess {
		detail, detailColor = d.tx.RunElsewhereNeedsAccess(), p.Warning
	}
	tip := ""
	if !choice.pick && !d.sheet {
		tip = DeviceHardwareSummary(choice.card)
	}
	// The row is a pick button with Set Up beside it, never inside it: a
	// button in a button is neither reachable nor clickable on its own.
	wrap := ui.Row(c.Key(rowKey + "-wrap")).FillWidth().MinHeight(rowH).Radius(radius).AlignItems(ui.Center)
	ApplyHoverColorTransition(c, wrap)
	var row ui.Element
	wrap.Children(func() {
		row = ui.ButtonBase(c.Key(rowKey)).Grow(1).MinWidth(0).MinHeight(rowH).Padding(0, d.rowPadX()).
			Gap(8).AlignItems(ui.Center).Justify(ui.Start).KeepFocus().Disabled(d.disabled || choice.blocked).
			Label(choice.label).AccessSelected(choice.selected)
		if tip != "" {
			row.Tooltip(tip)
		}
		switch {
		case row.Pressed():
			wrap.Background(p.Pressed)
		case choice.selected:
			wrap.Background(d.surf.RowSelected)
		case TouchHover(c, row) && !choice.blocked:
			wrap.Background(d.surf.RowHover)
		}
		ApplyTouchPressScale(c, row, 0.985, c.Preferences().ReduceMotion)
		row.Children(func() {
			iconColor, nameColor := p.Muted, p.Text
			switch {
			case choice.blocked: // The reason beside it stays readable.
				iconColor, nameColor = p.Tertiary.Alpha(0.6), p.Tertiary
			case choice.selected:
				iconColor = p.Text
			}
			ui.Box(c).Size(18, 18).Center().Shrink(0).Children(func() {
				icon.DrawView(c, 15, iconColor, 0, true).Shrink(0)
			})
			name := ui.Text(c, choice.label).FontSize(nameSize).TextColor(nameColor).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if choice.selected {
				name.FontWeight(WeightStrong)
			}
			// A long name keeps its room: the detail gives way first.
			ui.Text(c, detail).FontSize(detailSize).TextColor(detailColor).SingleLine().Ellipsis("…").
				TextAlign(ui.End).Grow(1).MinWidth(0).Shrink(4)
		})
		if choice.needsAccess && d.options.OnSetUp != nil {
			sid := choice.serverID
			SettingsButton(c, rowKey+"-set-up", p, d.tx.RunElsewhereSetUp()).Margin(0, d.rowPadX(), 0, 0).
				Disabled(d.disabled || state.MountSetupBusy).OnClick(func() {
				PlayTouchHapticSelection(c)
				state.MountSetupErr = ""
				state.NoMatch = false
				state.Requirements = nil
				state.TargetServerID = sid
				d.options.OnSetUp(sid)
			})
		}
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
			state.TargetServerID = ""
			state.reveal = true
			return // Its requirements follow.
		case choice.serverID == "":
			state.TargetServerID = ""
		default:
			state.TargetServerID = choice.serverID
		}
		state.Requirements = nil
		// A device that lacks file access says under the list how to get it.
		state.Open = choice.needsAccess
	})
}

// warning explains why the picked device cannot open the project's files
// yet, checks again after Set Up, and says why the last Set Up did nothing.
func (d placementPen) warning(c *ui.Context, card *kongproto.NodeCard) {
	p, tx, state := d.p, d.tx, d.state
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
	box := ui.Column(c.Key(d.key+"-warning")).Shrink(0).Padding(9, 10).Radius(8).Gap(8).Background(p.WarningContainer)
	if d.sheet {
		box.Margin(2, 0, 8, 0)
	} else {
		box.Margin(0, 6, 6, 6)
	}
	box.Children(func() {
		ui.Text(c, detail).FontSize(FontLabel).TextColor(p.Text)
		if state.MountSetupBusy {
			waitingFor := FirstNonEmptyString(FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname), tx.DevicesUnnamed())
			ui.Text(c.Key(d.key+"-setup-waiting"), tx.DevicePlacementSetupWaitingFmt(waitingFor)).FontSize(FontLabel).TextColor(p.Warning)
		}
		if state.MountSetupErr != "" {
			ui.Text(c.Key(d.key+"-setup-err"), state.MountSetupErr).FontSize(FontLabel).TextColor(p.Danger)
		}
		if refresh && d.options.OnCheckAgain != nil {
			serverID := state.Target()
			ui.Row(c).Children(func() {
				SettingsButton(c, d.key+"-refresh-fskit", p, tx.DevicePlacementRefreshStatus()).Disabled(d.disabled).
					OnClick(func() { d.options.OnCheckAgain(serverID) })
			})
		}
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
	case kongproto.AttachedWorkspaceStatusOldKong:
		return tx.RunElsewhereNeedsUpdate()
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

// requirements is what a device must have for Kong to pick it.
func (d placementPen) requirements(c *ui.Context) {
	p, tx, req := d.p, d.tx, d.state.Requirements
	col := ui.Column(c.Key(d.key + "-requirements")).FillWidth().Shrink(0).Gap(8)
	if d.sheet {
		col.Padding(2, d.rowPadX(), 10, d.rowPadX())
	} else {
		col.Padding(2, 14, 12, 14)
	}
	col.Children(func() {
		ui.Text(c, tx.DevicePlacementHint()).FontSize(FontCaption).TextColor(p.Tertiary)
		if labels := DevicePlacementLabels(d.cards, req.Labels); len(labels) > 0 {
			ui.Row(c.Key(d.key + "-labels")).FillWidth().Wrap().GapX(6).GapY(6).Label(tx.DeviceLabelsTitle()).Children(func() {
				for _, label := range labels {
					d.labelChip(c, label)
				}
			})
		} else {
			ui.Text(c, tx.DevicePlacementNoLabels()).FontSize(FontCaption).TextColor(p.Tertiary)
		}
		renderDeviceMemoryMinimum(c, d.key+"-memory", p, tx.DevicePlacementMinMemory(), tx.DevicePlacementAny(), &req.MinMemoryBytes, d.disabled)
		renderDeviceMemoryMinimum(c, d.key+"-available", p, tx.DevicePlacementMinAvailableMemory(), tx.DevicePlacementAny(), &req.MinAvailableMemoryBytes, d.disabled)
		last := d.hardwareToggle(c)
		if d.state.hardwareOpen {
			last = ui.Column(c.Key(d.key + "-hardware-fields")).FillWidth().Gap(8)
			last.Children(func() {
				renderDeviceHardwareFilters(c, d.key, p, tx, req, d.cards, d.disabled)
			})
		}
		if d.state.reveal {
			d.state.reveal = false
			last.ScrollIntoView()
		}
	})
}

// labelChip asks for a label, or no longer does.
func (d placementPen) labelChip(c *ui.Context, label string) {
	p, req := d.p, d.state.Requirements
	on := slices.Contains(req.Labels, label)
	height, padX := WorkspaceControlSize(c, 24), float32(9)
	if d.sheet {
		height, padX = 34, 13
	}
	chip := ui.ButtonBase(c.Key(d.key+"-label-"+label)).Role(ui.RoleCheckBox).Checked(on).Label(label).Disabled(d.disabled).
		Height(height).MaxWidth(200).Padding(0, padX).Radius(height / 2).Center().Shrink(0)
	fill, rim, tone := ui.Transparent, d.surf.PopoverBorder, p.Muted
	switch {
	case on:
		fill, rim, tone = p.Accent.Alpha(MapBoolFloat(c.Theme().Dark, 0.18, 0.09)), p.Accent.Alpha(0.35), p.Accent
	case TouchHover(c, chip):
		fill, tone = d.surf.RowHover, p.Text
	}
	chip.Background(fill).Border(1, rim)
	ApplyTouchPressScale(c, chip, 0.95, c.Preferences().ReduceMotion)
	chip.Children(func() {
		ui.Text(c, label).FontSize(FontLabel).FontWeight(WeightMedium).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
	chip.OnClick(func() {
		PlayTouchHapticSelection(c)
		if on {
			req.Labels = slices.DeleteFunc(slices.Clone(req.Labels), func(value string) bool { return value == label })
		} else {
			req.Labels = append(slices.Clone(req.Labels), label)
		}
	})
}

// hardwareToggle unfolds the requirements few people need.
func (d placementPen) hardwareToggle(c *ui.Context) ui.Element {
	open, title := d.state.hardwareOpen, d.tx.DevicePlacementHardware()
	chevron := WSChevronRightIcon
	if open {
		chevron = WSChevronDownIcon
	}
	btn := ui.ButtonBase(c.Key(d.key + "-hardware")).Label(title).Expanded(open).Disabled(d.disabled).
		FillWidth().Height(WorkspaceControlSize(c, 26)).Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween)
	tone := d.p.Muted
	if btn.Pressed() || TouchHover(c, btn) {
		tone = d.p.Text
	}
	btn.Children(func() {
		ui.Text(c, title).FontSize(FontLabel).FontWeight(WeightMedium).TextColor(tone).SingleLine()
		chevron.DrawView(c, 10, d.p.Tertiary, 0, true).Shrink(0)
	})
	btn.OnClick(func() { d.state.hardwareOpen, d.state.reveal = !open, !open })
	return btn
}

// renderRequirementRow is a requirement's name with its choice at the end.
func renderRequirementRow(c *ui.Context, key string, p Palette, title string, selected *string, options []SelectOption, disabled bool) ui.Element {
	var choice ui.Element
	ui.Row(c.Key(key + "-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(FontLabel).TextColor(p.Text).Grow(1).MinWidth(0)
		choice = SettingsSelect(c.Key(key), selected, options).Width(132).Shrink(0).Label(title).Disabled(disabled)
	})
	return choice
}

func renderDeviceMemoryMinimum(c *ui.Context, key string, p Palette, title, anyLabel string, value *uint64, disabled bool) {
	options := []SelectOption{{Value: "0", Label: anyLabel}}
	for _, gib := range []uint64{4, 8, 16, 32, 64, 128} {
		options = append(options, SelectOption{Value: strconv.FormatUint(gib<<30, 10), Label: strconv.FormatUint(gib, 10) + " GiB"})
	}
	selected := strconv.FormatUint(*value, 10)
	if !slices.ContainsFunc(options, func(option SelectOption) bool { return option.Value == selected }) {
		options = append(options, SelectOption{Value: selected, Label: FormatDeviceMemory(*value)})
	}
	renderRequirementRow(c, key, p, title, &selected, options, disabled).OnChange(func() {
		*value, _ = strconv.ParseUint(selected, 10, 64)
	})
}

func FormatDeviceMemory(bytes uint64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', -1, 64) + " GiB"
}
