package agentchat

import (
	"context"
	"time"

	"kong/internal/agentproto"
)

// What the bots of a computer know of the user, what they said of their own
// accord, and the lines they begin with (docs/specs/bot-runtime.md, section 7).

const attentionCallTimeout = 25 * time.Second

// AttentionAsync reads what the bots of a computer know of the user now.
func (c *BotsController) AttentionAsync(serverID string, onDone func(agentproto.BotAttentionView, error)) {
	var out agentproto.BotAttentionView
	c.call(serverID, "agent.bots.attention.get", attentionCallTimeout, nil, &out, func(err error) { onDone(out, err) })
}

// SetSensesAsync switches the senses of a computer's bots on or off.
func (c *BotsController) SetSensesAsync(serverID string, senses agentproto.BotSenses, onDone func(agentproto.BotAttentionView, error)) {
	var out agentproto.BotAttentionView
	c.call(serverID, "agent.bots.attention.set", attentionCallTimeout, agentproto.BotAttentionSetInput{Senses: senses}, &out, func(err error) { onDone(out, err) })
}

// ClearAttentionAsync has a computer forget what it recorded of the user.
func (c *BotsController) ClearAttentionAsync(serverID string, onDone func(error)) {
	c.call(serverID, "agent.bots.attention.clear", attentionCallTimeout, struct{}{}, nil, onDone)
}

// GuidanceAsync reads the lines every bot of a computer begins with.
func (c *BotsController) GuidanceAsync(serverID string, onDone func(agentproto.BotGuidance, error)) {
	var out agentproto.BotGuidance
	c.call(serverID, "agent.bots.guidance.get", attentionCallTimeout, nil, &out, func(err error) { onDone(out, err) })
}

// SetGuidanceAsync replaces those lines. An empty text brings Kong's back.
func (c *BotsController) SetGuidanceAsync(serverID, text string, onDone func(agentproto.BotGuidance, error)) {
	var out agentproto.BotGuidance
	c.call(serverID, "agent.bots.guidance.set", attentionCallTimeout, agentproto.BotGuidanceSetInput{Text: text}, &out, func(err error) { onDone(out, err) })
}

// SayingsAsync lists what the bots of a computer said of their own accord,
// held back, or decided not to say, newest first.
func (c *BotsController) SayingsAsync(serverID string, in agentproto.BotSayingsInput, onDone func([]agentproto.BotSayingView, error)) {
	var out struct {
		Sayings []agentproto.BotSayingView `json:"sayings"`
	}
	c.call(serverID, "agent.bots.sayings.list", attentionCallTimeout, in, &out, func(err error) { onDone(out.Sayings, err) })
}

// ReactToSayingAsync records that the user called a message useful or not
// needed.
func (c *BotsController) ReactToSayingAsync(serverID string, in agentproto.BotSayingReactInput, onDone func(error)) {
	c.call(serverID, "agent.bots.sayings.react", attentionCallTimeout, in, nil, onDone)
}

// NoteUserTrace tells every connected computer with bots about a single act
// of the user in this app, such as putting a notice away. Nobody waits for
// it: a computer that misses it only knows a little less.
func (c *BotsController) NoteUserTrace(tr agentproto.UserTrace) {
	c.syncConnections()
	if tr.Device == "" && c.device.name != nil {
		tr.Device = c.device.name()
	}
	in := agentproto.UserTraceInput{Traces: []agentproto.UserTrace{tr}}
	for sid, st := range c.servers {
		if !st.connected || len(st.Bots) == 0 {
			continue
		}
		c.host.RunAgentRPC(func() {
			ctx, cancel := context.WithTimeout(context.Background(), attentionCallTimeout)
			defer cancel()
			_ = c.host.CallServerNode(ctx, sid, "agent.user.trace", in, nil)
		})
	}
}
