//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// kongAPIUserOnly names what an ordinary chat leaves to the user beside the
// wiring nobody gets: answering and writing as them, taking an offer for them,
// signing in and out, and adding or removing devices. A Bot has rules of its
// own (docs/specs/bots.md 9).
var kongAPIUserOnly = map[string]string{
	"agent.request.respond":  "use session_send with action answer, for the sessions you started",
	"agent.turn.start":       "that writes as the user; use session_send",
	"agent.turn.enqueue":     "that writes as the user; use session_send",
	"agent.turn.steer":       "that writes as the user; use session_send",
	"agent.turn.queue.steer": "only the user sends what they queued",

	"agent.session.start_proposal": "only the user accepts a proposal",
	"agent.issue.accept":           "only the user accepts an offer; use the task tool",
	"agent.mcp_app.call_tool":      "only the user works the controls of a card",
	"provider.hooks.trust":         "only the user trusts a hook",

	"provider.auth.configure":     "only the user saves keys and signs in or out",
	"provider.auth.login":         "only the user saves keys and signs in or out",
	"provider.auth.logout":        "only the user saves keys and signs in or out",
	"provider.instances.remove":   "only the user saves keys and signs in or out",
	"provider.mcp.authenticate":   "only the user saves keys and signs in or out",
	"remotehost.unlock.configure": "only the user saves the password of a computer",
	"remotehost.prelogin.install": "only the user lets a computer be used before it is unlocked",

	"devices.add":               "only the user adds and removes devices",
	"hosts.put":                 "only the user adds and removes devices",
	"hosts.remove":              "only the user adds and removes devices",
	"management.network.login":  "only the user adds and removes devices",
	"management.network.logout": "only the user adds and removes devices",

	// These have a tool that asks the user first.
	"agent.session.delete":         "use session_delete, which asks the user",
	"agent.scheduled_tasks.delete": "use schedule_delete, which asks the user",
}

// refuseForChat says why an ordinary chat may not make a call, or "".
func (s *Server) refuseForChat(method string, params json.RawMessage) string {
	if why := kongAPIUserOnly[method]; why != "" {
		return why
	}
	if method == "agent.session.set_selection" {
		var in struct {
			RuntimeMode string `json:"runtime_mode"`
		}
		if json.Unmarshal(params, &in) != nil || strings.TrimSpace(in.RuntimeMode) != "" {
			return "use session_update to change a permission mode, which asks the user before raising it"
		}
	}
	if savesSettings(method) && s.savesAKey(params) {
		return "only the user saves or removes a key, password, or token. Leave it out, and tell them where to put it"
	}
	return ""
}

// savesSettings reports a method that writes settings, which may hold a key.
func savesSettings(method string) bool {
	return method == "provider.configure" || method == "agent.profile.upsert" ||
		slices.ContainsFunc([]string{"config.", "management.settings.", "provider.instances.", "usage.settings."}, func(p string) bool { return strings.HasPrefix(method, p) })
}

// savesAKey reports params that hold a key which is not saved yet, or take a
// saved one away. Settings are written whole, so the ones that Kong shows come
// back as they are.
func (s *Server) savesAKey(params json.RawMessage) bool {
	var doc any
	if json.Unmarshal(params, &doc) != nil {
		return true
	}
	var shown []byte
	saved := func(v string) bool {
		if shown == nil {
			mesh, _ := json.Marshal(s.MeshProfileSnapshot())
			node, _ := json.Marshal(s.RedactedNodeConfig())
			shown = append(append(mesh, '\n'), node...)
		}
		quoted, _ := json.Marshal(v)
		return bytes.Contains(shown, quoted)
	}
	var walk func(v any) bool
	walk = func(v any) bool {
		switch v := v.(type) {
		case []any:
			return slices.ContainsFunc(v, walk)
		case map[string]any:
			for name, field := range v {
				if namesAKey(name) {
					switch field := field.(type) {
					case string:
						if field != "" && !saved(field) {
							return true
						}
					case bool:
						if field && strings.HasPrefix(strings.ToLower(name), "clear") {
							return true
						}
					}
				}
				if walk(field) {
					return true
				}
			}
		}
		return false
	}
	return walk(doc)
}

// namesAKey reports a setting that holds a key, password, or token, however it
// is spelled.
func namesAKey(name string) bool {
	name = strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
	return slices.ContainsFunc([]string{"apikey", "authkey", "accesskey", "managementkey", "privatekey", "password", "secret", "token", "authorization"}, func(word string) bool { return strings.HasSuffix(name, word) })
}

// kongAPIOffered reports a method that find shows to a session.
func kongAPIOffered(sess agentproto.Session, method string) bool {
	return sess.IsBotChat() || kongAPIUserOnly[method] == ""
}

func kongAPIDenied(why string) error { return kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, why) }
