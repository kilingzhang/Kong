package chat

import (
	"kong/internal/pathfmt"
	"context"

	"kong/internal/client/agentchat"
)

func (a *Controller) chatPort() agentchat.Port {
	return agentchat.NewPort(appRPCCaller{app: a})
}

type appRPCCaller struct {
	app *Controller
}

func (c appRPCCaller) Call(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	sid := pathfmt.NormalizeServerID(serverID)
	switch method {
	case "agent.session.attach", "agent.turn.start", "agent.turn.enqueue", "agent.turn.steer":
		_, gen, err := c.app.gwMgr.CallAgentRPCWithGeneration(ctx, sid, method, params, out)
		return gen, err
	case "provider.task.stop":
		return 0, c.app.gwMgr.CallServerNode(ctx, sid, method, params, out)
	default:
		_, err := c.app.gwMgr.CallAgentRPC(ctx, sid, method, params, out)
		return 0, err
	}
}
