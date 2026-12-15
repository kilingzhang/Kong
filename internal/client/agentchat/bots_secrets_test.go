package agentchat

import (
	"context"
	"testing"

	"kong/internal/agentproto"
)

// secretsHost saves what it is given.
type secretsHost struct{ botsTestHost }

func (h *secretsHost) CallServerNode(_ context.Context, _, _ string, params, out any) error {
	if in, ok := params.(agentproto.BotSecretSaveInput); ok {
		*out.(*agentproto.BotSecret) = agentproto.BotSecret{Name: in.Name}
	}
	return nil
}

func TestSecretsStayInOrder(t *testing.T) {
	c := NewBotsController(&secretsHost{botsTestHost{t: t, hosts: []string{"local"}}})
	for _, name := range []string{"B_KEY", "A_KEY", "B_KEY"} {
		c.SaveSecretAsync("local", agentproto.BotSecretSaveInput{Name: name}, func(error) {})
	}
	if s := c.Secrets("local"); len(s) != 2 || s[0].Name != "A_KEY" {
		t.Fatalf("secrets = %+v", s)
	}
	c.RemoveSecretAsync("local", "A_KEY", func(error) {})
	if s := c.Secrets("local"); len(s) != 1 || s[0].Name != "B_KEY" {
		t.Fatalf("secrets = %+v", s)
	}
}
