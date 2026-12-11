// Agent protocol codec target for the Tear model tests.
//
// It exposes the system event prompt envelope round-trip: Format writes the
// canonical <kong_system_event> block and Parse must recover the normalized
// envelope (headers sanitized, body trimmed) for any generated content.
package main

import (
	"encoding/json"

	"kong/internal/agentproto"
)

type agentprotoAction struct {
	Ev  agentproto.SystemEventEnvelope   `json:"ev"`
	Evs []agentproto.SystemEventEnvelope `json:"evs"`
	Raw string                           `json:"raw"`
}

type agentprotoReply struct {
	Formatted string                           `json:"formatted"`
	ParsedOK  bool                             `json:"parsedOK"`
	Parsed    agentproto.SystemEventEnvelope   `json:"parsed"`
	ParsedAll []agentproto.SystemEventEnvelope `json:"parsedAll,omitempty"`
	Count     int                              `json:"count"`
	Is        bool                             `json:"is"`
}

func handleAgentproto(req request) response {
	var a agentprotoAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	reply := agentprotoReply{}
	switch req.Op {
	case "roundtrip":
		reply.Formatted = agentproto.FormatSystemEventPrompt(a.Ev)
		reply.Is = agentproto.IsSystemEventPrompt(reply.Formatted)
		evs, ok := agentproto.ParseSystemEventPrompts(reply.Formatted)
		reply.ParsedOK = ok
		reply.Count = len(evs)
		reply.ParsedAll = evs
		if len(evs) > 0 {
			reply.Parsed = evs[0]
		}
	case "multi":
		reply.Formatted = agentproto.FormatSystemEventPrompts(a.Evs)
		evs, ok := agentproto.ParseSystemEventPrompts(reply.Formatted)
		reply.ParsedOK = ok
		reply.Count = len(evs)
		reply.ParsedAll = evs
		if len(evs) > 0 {
			reply.Parsed = evs[0]
		}
	case "parse":
		evs, ok := agentproto.ParseSystemEventPrompts(a.Raw)
		reply.Formatted = a.Raw
		reply.Is = ok
		reply.ParsedOK = ok
		reply.Count = len(evs)
		reply.ParsedAll = evs
		if len(evs) > 0 {
			reply.Parsed = evs[0]
		}
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	return response{ID: req.ID, OK: true, Result: reply}
}
