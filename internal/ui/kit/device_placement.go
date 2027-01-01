package kit

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/live"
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
func RenderDevicePlacementNoMatch(key string, p Palette, tx locales.Messages, state *DevicePlacementState) {
	live.Show(func() bool { return state.NoMatch }, func() {
		ui.Text(tx.DevicePlacementNoMatch()).Key(key+"-no-match").Style(s.Width(s.Fill), s.FontSize(FontLabel), s.TextColor(p.Danger), s.TextAlign(s.Center)).Selectable()
	})
}

// DevicePlacementName is the device that runs an agent, by the name it has in
// the agent's line: "" where the work stays on the device it is on already.
func DevicePlacementName(tx locales.Messages, state *DevicePlacementState, options DevicePlacementOptions) string {
	if req := state.Requirements; req != nil {
		if len(req.Labels) > 0 {
			return tx.RunElsewhereKongPicks() + ": " + strings.Join(req.Labels, ", ")
		}
		return tx.RunElsewhereKongPicks()
	}
	target := state.Target()
	if target == "" {
		return ""
	}
	return FirstDisplayHostLabelOr(tx.DevicesUnnamed(), devicePlacementCardLabel(options.cards(), target, ""), target)
}

// RenderDevicePlacementPicks is Run on Another Device in the card of an agent:
// the devices side by side, and under them what keeps the picked one from
// opening the project's files, or what Kong picks one by. There is nothing to
// pick while the user has a single device.
func RenderDevicePlacementPicks(key string, p Palette, tx locales.Messages, state *DevicePlacementState, options func() DevicePlacementOptions) {
	d := placementPen{
		key: key, p: p, tx: tx, surf: AgentSurfaces(1, Theme(), p), state: state, options: options, card: true,
		cards:    live.Of(func() []kongproto.NodeCard { return options().cards() }),
		disabled: live.Of(func() bool { return options().Disabled }),
	}
	// What a device has free changes all the time, and is not shown here.
	choices := live.Of(func() []devicePlacementChoice {
		all := devicePlacementChoices(tx, state, d.cards(), options())
		for i, c := range all {
			all[i] = devicePlacementChoice{serverID: c.serverID, label: c.label, needsAccess: c.needsAccess, blocked: c.blocked}
			if c.blocked {
				all[i].detail = c.detail
			}
		}
		return all
	})
	picks := live.Of(func() bool { return state.Requirements != nil })
	live.Show(func() bool { return len(choices()) > 1 || picks() || state.Target() != "" }, func() {
		live.From(choices, func(choices []devicePlacementChoice) {
			var line []WhoPick
			for _, c := range append(slices.Clone(choices), devicePlacementChoice{pick: true, label: tx.RunElsewhereKongPicks()}) {
				id := "on-" + c.serverID
				if c.pick {
					id = "on-pick"
				}
				line = append(line, WhoPick{
					Key: id, Label: c.label, On: func() bool { return state.runs(c) }, Off: func() bool { return c.blocked || d.disabled() }, Run: func() { state.take(c) },
				})
			}
			RenderWhoPicks(p, tx.RoomStartComputer(), line)
			for _, c := range choices {
				if c.blocked {
					RenderWhoHint(p, c.label+" · "+c.detail)
				}
			}
		})
		d.warning()
		ui.Show(picks, func() { d.requirements() })
	})
}

func (o DevicePlacementOptions) cards() []kongproto.NodeCard {
	if o.Cards == nil {
		return nil
	}
	return o.Cards()
}

// placementPen draws the parts of Run on Another Device.
type placementPen struct {
	key      string
	p        Palette
	tx       locales.Messages
	surf     AgentSurfaceSpec
	state    *DevicePlacementState
	options  func() DevicePlacementOptions
	cards    func() []kongproto.NodeCard
	disabled func() bool
	sheet    bool
	card     bool // in the card of an agent, which has its own edge
}

// RenderDevicePlacementPanel is Run on Another Device, anchored to the
// chat's chip while state.Open: a line for the project's device and for every
// other online device with its hardware, then Let Kong Pick by labels. A pick
// closes it, unless there is more to do (docs/specs/devices.md 3.8).
func RenderDevicePlacementPanel(key string, p Palette, tx locales.Messages, state *DevicePlacementState, anchor ui.Element, options func() DevicePlacementOptions) {
	// The device with the project is no other device.
	ui.Watch(live.Of(func() bool {
		local := strings.TrimSpace(options().LocalHostID)
		return local != "" && state.projectIsAt(local) && strings.EqualFold(strings.TrimSpace(state.TargetServerID), local)
	}), func(own, _ bool) {
		if own {
			state.TargetServerID = ""
			live.Changed()
		}
	})
	surf := ui.Untrack(options).Surface
	if surf == (AgentSurfaceSpec{}) {
		surf = AgentSurfaces(1, Theme(), p)
	}
	PhonePopoverOrSheet(anchor, PhonePopoverSheetOpts{
		Key: key, Open: live.Field(func() *bool { return &state.Open }), Title: tx.RunElsewhereTitle(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
		DragHeaderHeight: 56, Place: PickerPlace,
	}, func(panel ui.Element, sheet bool) {
		d := placementPen{
			key: key, p: p, tx: tx, surf: surf, state: state, options: options, sheet: sheet,
			cards:    live.Of(func() []kongproto.NodeCard { return options().cards() }),
			disabled: live.Of(func() bool { return options().Disabled }),
		}
		choices := func() []devicePlacementChoice { return devicePlacementChoices(tx, state, d.cards(), options()) }
		if !sheet {
			StylePickerPanel(panel, surf, tx.RunElsewhereTitle(), 332)
			// The title, a line for each device, and Let Kong Pick.
			PickerPanelRoom(panel, anchor, func() float32 { return min(320, max(240, 78+34*float32(len(choices())))) })
		}
		d.title()
		picks := live.Of(func() bool { return state.Requirements != nil })
		ui.ScrollView().Key(key+"-scroll").Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)).ScrollbarAxes(false, !sheet).Children(func() {
			ui.Column().Key(key + "-choices").Style(s.Width(s.Fill)).Children(func() {
				d.group("-devices", func() {
					ui.For(choices, func(c devicePlacementChoice) string { return c.serverID }, d.choice)
					ui.Show(func() bool { return len(choices()) < 2 }, func() {
						ui.Text(tx.RunElsewhereNoOthers()).Style(s.FontSize(FontLabel), s.TextColor(p.Tertiary), s.Padding(6, d.rowPadX()))
					})
				})
				d.warning()
				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(surf.PopoverBorder), s.NoShrink(true))
				d.group("-kong", func() {
					d.choice(devicePlacementChoice{pick: true, label: tx.RunElsewhereLetKongPick(), detail: tx.RunElsewhereLetKongPickHint()})
				})
				d.unfolds(picks, d.requirements)
			})
		})
		ui.Show(picks, d.done)
	})
}

// unfolds makes a part while it is wanted, and scrolls to the end of it as the
// user unfolds it. part returns what is at its end.
func (d placementPen) unfolds(wanted func() bool, part func() ui.Element) {
	opened := false
	ui.Show(wanted, func() {
		last := part()
		if opened {
			last.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
	opened = true
}

func (d placementPen) title() {
	title := ui.Text(d.tx.RunElsewhereTitle()).Style(s.FontWeight(s.Weight(WeightStrong)), s.SingleLine(true), s.NoShrink(true)).Role(ui.RoleHeading)
	if d.sheet {
		title.Style(s.FontSize(FontHeading), s.TextColor(d.p.Text), s.Padding(0, d.rowPadX(), 8, d.rowPadX()))
		return
	}
	title.Style(s.FontSize(FontCaption), s.TextColor(d.p.Tertiary), s.Padding(9, 14, 0, 14))
}

// group sets rows in from the panel's edges, so that their words start
// under the title's.
func (d placementPen) group(key string, rows func()) {
	col := ui.Column().Key(d.key+key).Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(2))
	if d.sheet {
		col.Style(s.Padding(4, 0))
	} else {
		col.Style(s.Padding(5, 6))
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
func (d placementPen) done() {
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(d.surf.PopoverBorder), s.NoShrink(true))
	row := ui.Row().Key(d.key+"-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Justify(s.End))
	closePanel := func() { d.state.Open = false }
	if d.sheet {
		row.Style(s.Padding(10, 0, 0, 0)).Children(func() {
			SettingsPrimaryButton(d.key+"-done", d.p, d.tx.DevicePlacementDone()).Style(s.Width(s.Fill)).OnClick(closePanel)
		})
		return
	}
	row.Style(s.Padding(8, 14)).Children(func() {
		SettingsButton(d.key+"-done", d.p, d.tx.DevicePlacementDone()).Style(s.MinWidth(64)).OnClick(closePanel)
	})
}

type devicePlacementChoice struct {
	serverID string // "" for the project's device
	label    string
	detail   string
	platform string
	tip      string
	// pick is Let Kong Pick.
	pick bool
	// needsAccess marks a device that needs file access first, which Set Up
	// asks it for; blocked one that cannot open the project's files at all.
	needsAccess, blocked bool
}

// on tells a card's system and what the pointer says about it.
func (c devicePlacementChoice) on(card *kongproto.NodeCard) devicePlacementChoice {
	if card != nil {
		c.platform, c.tip = FirstNonEmptyString(card.Capabilities.OS, card.Platform), DeviceHardwareSummary(card)
	}
	return c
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
	choices = append(choices, devicePlacementChoice{label: baseLabel, detail: tx.RunElsewhereFilesHere()}.on(baseCard))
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
		choice := devicePlacementChoice{serverID: hid, label: label, detail: deviceHardwareShort(card)}.on(card)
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
func (d placementPen) choice(choice devicePlacementChoice) {
	p, state := d.p, d.state
	rowKey, icon := d.key+"-choice-"+choice.serverID, PlatformDeviceIcon(choice.platform)
	switch {
	case choice.pick:
		rowKey, icon = d.key+"-choice-pick", AgentBoltOutlineIcon
	case choice.serverID == "":
		rowKey = d.key + "-choice-default"
	}
	rowH, radius, nameSize, detailSize := WorkspaceControlSize(32), float32(7), FontBody, FontCaption
	if d.sheet {
		rowH, radius, nameSize, detailSize = 48, 10, FontHeading, FontLabel
	}
	detail, detailColor := choice.detail, p.Tertiary
	if choice.needsAccess {
		detail, detailColor = d.tx.RunElsewhereNeedsAccess(), p.Warning
	}
	chosen := live.Of(func() bool { return state.runs(choice) })
	// The row is a pick button with Set Up beside it, never inside it: a
	// button in a button is neither reachable nor clickable on its own.
	wrap := ui.Row().Key(rowKey+"-wrap").Style(s.Width(s.Fill), s.MinHeight(rowH), s.Radius(radius), s.Align(s.Center))
	ApplyHoverColorTransition(wrap)
	wrap.Children(func() {
		row := ui.ButtonBase().Key(rowKey).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(rowH), s.Padding(0, d.rowPadX()), s.Gap(8), s.Align(s.Center), s.Justify(s.Start)).KeepFocus().
			Disabled(func() bool { return d.disabled() || choice.blocked }).Label(choice.label).AccessSelected(chosen)
		if !d.sheet {
			row.Tooltip(choice.tip)
		}
		if !choice.blocked {
			wrap.Style(Hovered(s.Background(d.surf.RowHover)))
		}
		wrap.Style(Holds(chosen, s.Background(d.surf.RowSelected)), Holds(pressed(row), s.Background(p.Pressed)))
		ApplyTouchPressScale(row, 0.985, false)
		row.Children(func() {
			iconColor, nameColor := p.Muted, p.Text
			if choice.blocked { // The reason beside it stays readable.
				iconColor, nameColor = p.Tertiary.Alpha(0.6), p.Tertiary
			}
			ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.TextColor(iconColor), s.When(chosen, s.TextColor(p.Text))).Children(func() {
				icon.DrawView(15, s.Color{}, 0, true).Style(s.NoShrink(true))
			})
			ui.Text(choice.label).Style(s.FontSize(nameSize), s.TextColor(nameColor), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1), s.When(chosen, s.FontWeight(s.Weight(WeightStrong))))
			// A long name keeps its room: the detail gives way first.
			ui.Text(detail).Style(s.FontSize(detailSize), s.TextColor(detailColor), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End), s.Grow(1), s.MinWidth(0), s.Shrink(4))
		})
		row.OnClick(func() { d.picks(choice) })
		if choice.needsAccess && ui.Untrack(d.options).OnSetUp != nil {
			SettingsButton(rowKey+"-set-up", p, d.tx.RunElsewhereSetUp()).Style(s.Margin(0, d.rowPadX(), 0, 0)).
				Disabled(live.Of(func() bool { return d.disabled() || state.MountSetupBusy })).OnClick(func() {
				PlayTouchHapticSelection()
				state.MountSetupErr, state.NoMatch = "", false
				state.Requirements, state.TargetServerID = nil, choice.serverID
				d.options().OnSetUp(choice.serverID)
			})
		}
	})
}

// picks has the chat run on the device of a line.
func (d placementPen) picks(choice devicePlacementChoice) {
	PlayTouchHapticSelection()
	d.state.take(choice)
}

// runs tells that choice is what runs the agent.
func (state *DevicePlacementState) runs(choice devicePlacementChoice) bool {
	return choice.pick == (state.Requirements != nil) && (choice.pick || strings.EqualFold(choice.serverID, state.Target()))
}

// take has the agent run on what was picked.
func (state *DevicePlacementState) take(choice devicePlacementChoice) {
	state.MountSetupErr, state.NoMatch, state.TargetServerID = "", false, choice.serverID
	if choice.pick {
		if state.Requirements == nil {
			state.Requirements = &kongproto.DeviceRequirements{}
		}
		return // Its requirements follow.
	}
	state.Requirements = nil
	// A device that lacks file access says under the list how to get it.
	state.Open = choice.needsAccess
}

// picked is the other computer that runs the chat, nil when it is not in the
// list.
func (d placementPen) picked() *kongproto.NodeCard {
	target := d.state.Target()
	for _, c := range devicePlacementChoices(d.tx, d.state, d.cards(), d.options()) {
		if target != "" && strings.EqualFold(c.serverID, target) {
			return devicePlacementCardByHostID(d.cards(), target)
		}
	}
	return nil
}

// warning explains why the picked device cannot open the project's files
// yet, checks again after Set Up, and says why the last Set Up did nothing.
func (d placementPen) warning() {
	p, tx, state := d.p, d.tx, d.state
	lacks := live.Of(func() string {
		card := d.picked()
		if card == nil || card.Capabilities.SupportsAttachedWorkspace {
			return ""
		}
		if status := strings.TrimSpace(card.Capabilities.AttachedWorkspaceStatus); status != kongproto.AttachedWorkspaceStatusReady {
			return status
		}
		return ""
	})
	ui.DynamicOn(lacks, func(status string) {
		if status == "" {
			return
		}
		detail, refresh := tx.DevicePlacementMountUnavailableFmt(attachedWorkspaceStatusLabel(tx, status)), true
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
		box := ui.Column().Key(d.key+"-warning").Style(s.NoShrink(true), s.Padding(9, 10), s.Radius(8), s.Gap(8), s.Background(p.WarningContainer))
		switch {
		case d.card:
			box.Style(s.Margin(4, 8))
		case d.sheet:
			box.Style(s.Margin(2, 0, 8, 0))
		default:
			box.Style(s.Margin(0, 6, 6, 6))
		}
		box.Children(func() {
			ui.Text(detail).Style(s.FontSize(FontLabel), s.TextColor(p.Text))
			live.Show(func() bool { return state.MountSetupBusy }, func() {
				ui.Text(live.Of(func() string {
					card := d.picked()
					if card == nil {
						return ""
					}
					return tx.DevicePlacementSetupWaitingFmt(FirstNonEmptyString(FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname), tx.DevicesUnnamed()))
				})).Key(d.key+"-setup-waiting").Style(s.FontSize(FontLabel), s.TextColor(p.Warning))
			})
			live.Show(func() bool { return state.MountSetupErr != "" }, func() {
				ui.Text(live.Of(func() string { return state.MountSetupErr })).Key(d.key+"-setup-err").Style(s.FontSize(FontLabel), s.TextColor(p.Danger))
			})
			if refresh && ui.Untrack(d.options).OnCheckAgain != nil {
				ui.Row().Children(func() {
					SettingsButton(d.key+"-refresh-fskit", p, tx.DevicePlacementRefreshStatus()).Disabled(d.disabled).
						OnClick(func() { d.options().OnCheckAgain(state.Target()) })
				})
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

// req is what is asked of a device. It is only called where the chat asks for
// something, or did until this moment.
func (d placementPen) req() *kongproto.DeviceRequirements {
	if d.state.Requirements == nil {
		return &kongproto.DeviceRequirements{}
	}
	return d.state.Requirements
}

// requirements is what a device must have for Kong to pick it. It returns its
// last part.
func (d placementPen) requirements() ui.Element {
	p, tx := d.p, d.tx
	col := ui.Column().Key(d.key+"-requirements").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8))
	switch {
	case d.card:
		col.Style(s.Padding(2, 8, 6, 8))
	case d.sheet:
		col.Style(s.Padding(2, d.rowPadX(), 10, d.rowPadX()))
	default:
		col.Style(s.Padding(2, 14, 12, 14))
	}
	var last ui.Element
	col.Children(func() {
		ui.Text(tx.DevicePlacementHint()).Style(s.FontSize(FontCaption), s.TextColor(p.Tertiary))
		labels := live.Of(func() []string { return DevicePlacementLabels(d.cards(), d.req().Labels) })
		ui.Show(func() bool { return len(labels()) > 0 }, func() {
			ui.Row().Key(d.key+"-labels").Style(s.Width(s.Fill), s.Wrap(true), s.GapX(6), s.GapY(6)).Label(tx.DeviceLabelsTitle()).Children(func() {
				ui.For(labels, func(label string) string { return label }, d.labelChip)
			})
		}, func() {
			ui.Text(tx.DevicePlacementNoLabels()).Style(s.FontSize(FontCaption), s.TextColor(p.Tertiary))
		})
		renderDeviceMemoryMinimum(d.key+"-memory", p, tx.DevicePlacementMinMemory(), tx.DevicePlacementAny(), func() *uint64 { return &d.req().MinMemoryBytes }, d.disabled)
		renderDeviceMemoryMinimum(d.key+"-available", p, tx.DevicePlacementMinAvailableMemory(), tx.DevicePlacementAny(), func() *uint64 { return &d.req().MinAvailableMemoryBytes }, d.disabled)
		last = d.hardwareToggle()
		d.unfolds(live.Of(func() bool { return d.state.hardwareOpen }), func() ui.Element {
			return ui.Column().Key(d.key+"-hardware-fields").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				renderDeviceHardwareFilters(d.key, p, tx, d.req, d.cards, d.disabled)
			})
		})
	})
	return last
}

// labelChip asks for a label, or no longer does.
func (d placementPen) labelChip(label string) {
	p := d.p
	on := live.Of(func() bool { return slices.Contains(d.req().Labels, label) })
	height, padX := WorkspaceControlSize(24), float32(9)
	if d.sheet {
		height, padX = 34, 13
	}
	chip := ui.ButtonBase().Key(d.key+"-label-"+label).Role(ui.RoleCheckBox).Checked(on).Label(label).Disabled(d.disabled).
		Style(s.Height(height), s.MaxWidth(200), s.Padding(0, padX), s.Radius(height/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.BorderWidth(1), s.BorderColor(d.surf.PopoverBorder), s.TextColor(p.Muted), Hovered(s.Background(d.surf.RowHover), s.TextColor(p.Text)),
			s.Checked(s.Background(p.Accent.Alpha(MapBoolFloat(IsDark(), 0.18, 0.09))), s.BorderColor(p.Accent.Alpha(0.35)), s.TextColor(p.Accent)))
	ApplyTouchPressScale(chip, 0.95, false)
	chip.Children(func() {
		ui.Text(label).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(WeightMedium)), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
	})
	chip.OnClick(func() {
		PlayTouchHapticSelection()
		req := d.req()
		if on() {
			req.Labels = slices.DeleteFunc(slices.Clone(req.Labels), func(value string) bool { return value == label })
		} else {
			req.Labels = append(slices.Clone(req.Labels), label)
		}
	})
}

// hardwareToggle unfolds the requirements few people need.
func (d placementPen) hardwareToggle() ui.Element {
	open, title := live.Of(func() bool { return d.state.hardwareOpen }), d.tx.DevicePlacementHardware()
	btn := ui.ButtonBase().Key(d.key+"-hardware").Label(title).Expanded(open).Disabled(d.disabled).
		Style(s.Width(s.Fill), s.Height(WorkspaceControlSize(26)), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween), s.TextColor(d.p.Muted), Hovered(s.TextColor(d.p.Text)), s.Pressed(s.TextColor(d.p.Text)))
	btn.Children(func() {
		ui.Text(title).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(WeightMedium)), s.SingleLine(true))
		turns(ui.Box().Style(s.NoShrink(true)).Children(func() { WSChevronRightIcon.DrawView(10, d.p.Tertiary, 0, true) }), open)
	})
	btn.OnClick(func() { d.state.hardwareOpen = !d.state.hardwareOpen })
	return btn
}

// renderRequirementRow is a requirement's name with its choice at the end.
func renderRequirementRow(key string, p Palette, title string, selected *ui.Signal[string], options func() []SelectOption, disabled func() bool) ui.Element {
	var choice ui.Element
	ui.Row().Key(key+"-row").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(FontLabel), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0))
		choice = SettingsSelect(selected, options).Style(s.Width(132), s.NoShrink(true)).Label(title).Disabled(disabled)
	})
	return choice
}

func renderDeviceMemoryMinimum(key string, p Palette, title, anyLabel string, value func() *uint64, disabled func() bool) {
	selected := live.Copy(func() string { return strconv.FormatUint(*value(), 10) })
	renderRequirementRow(key, p, title, selected, func() []SelectOption {
		options := []SelectOption{{Value: "0", Label: anyLabel}}
		for _, gib := range []uint64{4, 8, 16, 32, 64, 128} {
			options = append(options, SelectOption{Value: strconv.FormatUint(gib<<30, 10), Label: strconv.FormatUint(gib, 10) + " GiB"})
		}
		now := strconv.FormatUint(*value(), 10)
		if !slices.ContainsFunc(options, func(option SelectOption) bool { return option.Value == now }) {
			options = append(options, SelectOption{Value: now, Label: FormatDeviceMemory(*value())})
		}
		return options
	}, disabled).OnChange(func() {
		*value(), _ = strconv.ParseUint(selected.Peek(), 10, 64)
	})
}

func FormatDeviceMemory(bytes uint64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', -1, 64) + " GiB"
}
