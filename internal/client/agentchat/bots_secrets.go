package agentchat

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

const secretTimeout = 30 * time.Second

// Secrets lists the names of the API keys a computer's bots use in commands.
func (c *BotsController) Secrets(serverID string) []agentproto.BotSecret {
	if st := c.servers[c.host.NormalizeServerID(serverID)]; st != nil {
		return st.Secrets
	}
	return nil
}

// SaveSecretAsync saves a secret or replaces its value. Bots that wait for it go on.
func (c *BotsController) SaveSecretAsync(serverID string, in agentproto.BotSecretSaveInput, onDone func(error)) {
	var out agentproto.BotSecret
	c.call(serverID, "agent.bots.secrets.save", secretTimeout, in, &out, func(err error) {
		if err == nil {
			c.changeSecrets(serverID, out.Name, &out)
		}
		onDone(err)
	})
}

// RemoveSecretAsync deletes a secret.
func (c *BotsController) RemoveSecretAsync(serverID, name string, onDone func(error)) {
	c.call(serverID, "agent.bots.secrets.remove", secretTimeout, agentproto.BotSecretNameInput{Name: name}, nil, func(err error) {
		if err == nil {
			c.changeSecrets(serverID, name, nil)
		}
		onDone(err)
	})
}

func (c *BotsController) changeSecrets(serverID, name string, next *agentproto.BotSecret) {
	st := c.stateFor(serverID)
	list := slices.DeleteFunc(slices.Clone(st.Secrets), func(s agentproto.BotSecret) bool { return s.Name == name })
	if next != nil {
		list = append(list, *next)
		slices.SortFunc(list, func(a, b agentproto.BotSecret) int { return strings.Compare(a.Name, b.Name) })
	}
	st.Secrets = list
	c.rev++
}
