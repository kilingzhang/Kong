package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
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
	a     *Controller
	p     kit.Palette
	tx    locales.Messages
	prop  *agentproto.SessionProposalMeta
	chat  string // the one that proposes it
	sid   string // the computer of that chat
	place kit.DevicePlacementOptions
}

// proposalWho is the line of the agent that a proposed session runs with. While
// it waits to be started, a press opens the card where the person picks another
// one. A copy goes on with the agent of its chat, so there is nothing to pick.
func (a *Controller) proposalWho(c *ui.Context, p kit.Palette, tx locales.Messages, chatID string, prop *agentproto.SessionProposalMeta) *kit.WhoLine {
	if prop == nil {
		return nil
	}
	sid, _ := kit.SplitServerEntityID(chatID)
	d := &proposalPen{a: a, p: p, tx: tx, prop: prop, chat: chatID, sid: kit.NormalizeServerID(sid)}
	pick, kept := a.proposalPicks[prop.ProposalID]
	if !kept {
		pick = d.asked()
	}
	d.place = a.elsewhereOptions(c, p, tx, d.sid, &pick.place)
	d.place.Disabled = a.SessionProposalBusyAction(prop) != ""
	line := d.line(pick)
	switch {
	case prop.Status == agentproto.SessionProposalDismissed:
		line.Faded = true
	case prop.Status != agentproto.SessionProposalStarted && !prop.IsCopy():
		line.Card = &kit.WhoCard{Key: "proposal-" + prop.ProposalID, Surface: a.Host.AgentSurfaces(c.Theme(), p), Build: func(func()) {
			if !kept {
				a.keepProposalPick(prop.ProposalID, pick)
			}
			d.card(c, pick)
		}}
	}
	return &line
}

func (a *Controller) keepProposalPick(proposalID string, pick *proposalPick) {
	if a.proposalPicks == nil {
		a.proposalPicks = map[string]*proposalPick{}
	}
	a.proposalPicks[proposalID] = pick
}

// asked is what the session runs with as it was proposed.
func (d *proposalPen) asked() *proposalPick {
	prop := d.prop
	from := d.chat
	if source := strings.TrimSpace(prop.SourceSessionID); prop.IsCopy() && source != "" && !strings.EqualFold(source, "self") {
		from = kit.QualifyServerEntityID(d.sid, source)
	}
	pick := &proposalPick{tier: prop.ServiceTier}
	var own *agentproto.ExecutionProfile
	if sess, ok := d.a.AgentFindSessionAny(from); ok {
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
	if at == "" || at == d.a.gwMgr.DeviceForServer(d.sid) {
		return ""
	}
	for _, card := range d.a.gwMgr.DeviceNodeCards() {
		if strings.EqualFold(kit.FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname), at) {
			return card.HostID
		}
	}
	return at
}

func (d *proposalPen) runsOn(pick *proposalPick) string {
	if target := pick.place.Target(); target != "" {
		return d.a.gwMgr.ServerIDForDevice(target)
	}
	return d.sid
}

func (d *proposalPen) line(pick *proposalPick) kit.WhoLine {
	return kit.WhoLine{
		Key: "who", Palette: d.p, Bleed: 8, Look: kit.WhoLook{Agent: pick.engine}, Name: kit.EngineName(pick.engine),
		Runs: kit.JoinWords(kit.DevicePlacementName(d.tx, &pick.place, d.place), d.a.Host.ModelWords(d.tx, d.runsOn(pick), pick.engine, pick.model, pick.effort)),
	}
}

func (d *proposalPen) card(c *ui.Context, pick *proposalPick) {
	if at := d.runsOn(pick); at != pick.server {
		// Another computer has its own agents and models.
		pick.server = at
		pick.model, pick.effort, pick.tier = "", "", ""
		pick.picker.Close()
	}
	line := d.line(pick)
	kit.RenderWhoHead(c, d.p, line.Look, line.Name, d.tx.SessionProposalWhoAbout())
	d.a.Host.RenderAgentChoice(c, d.p, d.tx, kit.ModelRuntimeFieldsOpts{
		Key: "proposal-" + d.prop.ProposalID, ServerID: pick.server,
		Engine: &pick.engine, Model: &pick.model, Effort: &pick.effort, ServiceTier: &pick.tier,
		Picker: &pick.picker, Disabled: d.place.Disabled,
	})
	kit.RenderDevicePlacementPicks(c, "proposal-place-"+d.prop.ProposalID, d.p, d.tx, &pick.place, d.place)
}

// elsewhereOptions are the devices that an agent can run on in place of the
// one of serverID, for Run on Another Device.
func (a *Controller) elsewhereOptions(c *ui.Context, p kit.Palette, tx locales.Messages, serverID string, state *kit.DevicePlacementState) kit.DevicePlacementOptions {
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
		Surface:      a.Host.AgentSurfaces(c.Theme(), p),
	}
	if serverID != kit.LocalServerID || !desktop {
		o.HostLabel = a.deviceName(tx, p, serverID)
	}
	if desktop {
		o.LocalHostID = a.gwMgr.DeviceForServer(gateway.LocalServerID)
	}
	return o
}
