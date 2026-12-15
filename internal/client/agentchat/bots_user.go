package agentchat

import (
	"time"

	"kong/internal/agentproto"
)

// UserPicture returns the picture that stands next to what the user writes:
// the one of their account on serverID, where the chat lives, or on another of
// their computers when that one has none. It asks a computer the first time,
// and again after a reconnect. known is false while an answer is on its way.
func (c *BotsController) UserPicture(serverID string) (pic agentproto.BotAvatarImage, known bool) {
	c.syncConnections()
	ids := append([]string{serverID}, c.host.ServerIDs()...)
	for _, sid := range ids {
		sid = c.host.NormalizeServerID(sid)
		st := c.servers[sid]
		if st == nil {
			continue
		}
		if st.connected && !st.userAsked {
			st.userAsked = true
			var out agentproto.BotAvatarImage
			c.call(sid, "agent.bots.user_picture.get", 20*time.Second, nil, &out, func(err error) {
				if err == nil {
					st.userPicture = out
				}
				st.userKnown = true
			})
		}
		if len(st.userPicture.Data) > 0 {
			return st.userPicture, true
		}
		if st.userAsked && !st.userKnown {
			return agentproto.BotAvatarImage{}, false
		}
	}
	return agentproto.BotAvatarImage{}, true
}
