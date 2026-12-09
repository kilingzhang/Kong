package kongrpc

import "kong/internal/agentproto"

type SessionServicesListInput struct {
	SessionID string `json:"session_id"`
}

type SessionServicesListOutput struct {
	Services []agentproto.SessionService `json:"services"`
}

type SessionServiceStopInput struct {
	SessionID string `json:"session_id"`
	Service   string `json:"service"`
}

type SessionServiceStopOutput struct {
	Service agentproto.SessionService `json:"service"`
}

type SessionServiceLogsInput struct {
	SessionID string `json:"session_id"`
	Service   string `json:"service"`
	Tail      int    `json:"tail"`
}

type SessionServiceLogsOutput struct {
	Log       string `json:"log"`
	Truncated bool   `json:"truncated,omitempty"`
}
