package agentproto

import (
	"bytes"
	"encoding/json"
)

// rawWireSession keeps the default field decoding while bypassing Session.UnmarshalJSON.
type rawWireSession Session

// UnmarshalJSON decodes a Schema v2 session and normalizes defaulted fields.
func (s *Session) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var wire rawWireSession
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	sess := Session(wire)
	normalizeWireSession(&sess)
	*s = sess
	return nil
}

func normalizeWireSession(sess *Session) {
	if sess.Lineage.Kind == "" {
		switch {
		case sess.ProviderSubagent != nil:
			sess.Lineage.Kind = LineageKindSubagent
		default:
			sess.Lineage.Kind = LineageKindRoot
		}
	} else if sess.Lineage.Kind == "sidechat_retained" {
		// Legacy persisted/remote retained sidechats normalize to standard sidechats so they can be promoted in place.
		sess.Lineage.Kind = LineageKindSideChatFleeting
	}
	sess.RuntimeMode = NormalizeRuntimeMode(sess.RuntimeMode)
	if sess.ProviderThreads == nil {
		sess.ProviderThreads = []ProviderThreadBinding{}
	}
}
