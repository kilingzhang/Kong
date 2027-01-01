package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// proposalPick is who the person has a proposed session run with, from the
// moment they open the card about its agent until they start it.
type proposalPick struct {
	engine, model, effort, tier string

	place  kit.DevicePlacementState
	picker kit.ModelPickerUI
	// server is the computer whose agents and models the card has.
	server string
}

func (k *proposalPick) choice() *agentproto.SessionProposalChoice {
	if k == nil {
		return nil
	}
	return &agentproto.SessionProposalChoice{
		Agent: k.engine, Model: k.model, ReasoningEffort: k.effort, ServiceTier: k.tier,
		ServerID: k.place.Target(), DeviceRequirements: agentproto.CloneDeviceRequirements(k.place.Requirements),
	}
}

// proposalPen draws who a proposed session runs with, on its card.
type proposalPen struct {
	chatPane
	prop *agentproto.SessionProposalMeta
	sid  string // the computer of the chat that proposes it
}

// proposalWho is the line of the agent that a proposed session runs with. While
// it waits to be started, a press opens the card where the person picks another
// one. A copy goes on with the agent of its chat, so there is nothing to pick.
func (cp chatPane) proposalWho(prop *agentproto.SessionProposalMeta) {
	sid, _ := kit.SplitServerEntityID(cp.sid())
	d := &proposalPen{chatPane: cp, prop: prop, sid: kit.NormalizeServerID(sid)}
	pick := cp.proposalPicks[prop.ProposalID]
	if pick == nil {
		pick = d.asked()
	}
	status := proposalStatus(*prop)
	live.From(func() kit.WhoLine { return d.line(pick) }, func(line kit.WhoLine) {
		switch {
		case status == agentproto.SessionProposalDismissed:
			line.Faded = true
		case status != agentproto.SessionProposalStarted && !prop.IsCopy():
			line.Card = &kit.WhoCard{Key: "proposal-" + prop.ProposalID, Surface: cp.surf(), Build: func(func()) {
				cp.keepProposalPick(prop.ProposalID, pick)
				d.card(pick, line)
			}}
		}
		line.Render()
	})
}

func (a *Controller) keepProposalPick(proposalID string, pick *proposalPick) {
	if a.proposalPicks == nil {
		a.proposalPicks = map[string]*proposalPick{}
	}
	a.proposalPicks[proposalID] = pick
}

// places are the devices it can run on.
func (d *proposalPen) places(pick *proposalPick) kit.DevicePlacementOptions {
	options := d.elsewhereOptions(d.P, d.Tx, d.sid, &pick.place)
	options.Surface = d.surf()
	options.Disabled = d.SessionProposalBusyAction(d.prop) != ""
	return options
}

// asked is what the session runs with as it was proposed.
func (d *proposalPen) asked() *proposalPick {
	prop := d.prop
	from := d.chatPane.sid()
	if source := strings.TrimSpace(prop.SourceSessionID); prop.IsCopy() && source != "" && !strings.EqualFold(source, "self") {
		from = kit.QualifyServerEntityID(d.sid, source)
	}
	pick := &proposalPick{tier: prop.ServiceTier}
	var own *agentproto.ExecutionProfile
	if sess, ok := d.AgentFindSessionAny(from); ok {
		sel := sess.EffectiveUserSelection()
		own = &sel
	}
	pick.engine, pick.model, pick.effort = agentproto.StartsWith(own, prop.Agent, prop.Model, prop.ReasoningEffort)
	pick.place.SelectHost(d.sid)
	if pick.place.TargetServerID = d.computer(); pick.place.TargetServerID == "" {
		pick.place.Requirements = agentproto.CloneDeviceRequirements(prop.DeviceRequirements)
	}
	pick.server = d.runsOn(pick)
	return pick
}

// computer is the other computer the session was proposed for, or runs on, by
// its ID: an agent can also call it by its name.
func (d *proposalPen) computer() string {
	at := agentproto.NamedComputer(d.prop.ServerID)
	if at == "" || at == d.gwMgr.DeviceForServer(d.sid) {
		return ""
	}
	for _, card := range d.gwMgr.DeviceNodeCards() {
		if strings.EqualFold(kit.FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname), at) {
			return card.HostID
		}
	}
	return at
}

func (d *proposalPen) runsOn(pick *proposalPick) string {
	if target := pick.place.Target(); target != "" {
		return d.gwMgr.ServerIDForDevice(target)
	}
	return d.sid
}

func (d *proposalPen) line(pick *proposalPick) kit.WhoLine {
	return kit.WhoLine{
		Key: "who", Palette: d.P, Bleed: 8, Look: kit.WhoLook{Agent: pick.engine}, Name: kit.EngineName(pick.engine),
		Runs: kit.JoinWords(kit.DevicePlacementName(d.Tx, &pick.place, d.places(pick)), d.Host.ModelWords(d.Tx, d.runsOn(pick), pick.engine, pick.model, pick.effort)),
	}
}

func (d *proposalPen) card(pick *proposalPick, line kit.WhoLine) {
	live.Sync(func() {
		if at := d.runsOn(pick); at != pick.server {
			// Another computer has its own agents and models.
			pick.server = at
			pick.model, pick.effort, pick.tier = "", "", ""
			pick.picker.Close()
			live.Changed()
		}
	})
	kit.RenderWhoHead(d.P, line.Look, line.Name, d.Tx.SessionProposalWhoAbout())
	type at struct {
		server string
		busy   bool
	}
	live.From(func() at { return at{pick.server, d.places(pick).Disabled} }, func(now at) {
		d.Host.RenderAgentChoice(d.P, d.Tx, kit.ModelRuntimeFieldsOpts{
			Key: "proposal-" + d.prop.ProposalID, ServerID: now.server,
			Engine: &pick.engine, Model: &pick.model, Effort: &pick.effort, ServiceTier: &pick.tier,
			Picker: &pick.picker, Disabled: now.busy,
		})
	})
	kit.RenderDevicePlacementPicks("proposal-place-"+d.prop.ProposalID, d.P, d.Tx, &pick.place, func() kit.DevicePlacementOptions { return d.places(pick) })
}

// elsewhereOptions are the devices that an agent can run on in place of the
// one of serverID, for Run on Another Device. The caller says what they stand on.
func (a *Controller) elsewhereOptions(p kit.Palette, tx locales.Messages, serverID string, state *kit.DevicePlacementState) kit.DevicePlacementOptions {
	desktop := a.Host.IsDesktopPlatform()
	o := kit.DevicePlacementOptions{
		Cards: a.gwMgr.DeviceNodeCards, HideLocalDevice: !desktop,
		Online: func(hostID string) bool {
			sid := a.gwMgr.ServerIDForDevice(hostID)
			if sum, ok := a.Host.DeviceSummary(tx, p, sid); ok {
				return sum.Online
			}
			conn, ok := a.gwMgr.RemoteConnSnapshot(sid)
			return ok && conn.Connected
		},
		OnSetUp:      func(serverID string) { a.requestMountSetup(tx, state, serverID) },
		OnCheckAgain: a.checkFileAccess,
	}
	if serverID != kit.LocalServerID || !desktop {
		o.HostLabel = a.deviceName(tx, p, serverID)
	}
	if desktop {
		o.LocalHostID = a.gwMgr.DeviceForServer(gateway.LocalServerID)
	}
	return o
}
