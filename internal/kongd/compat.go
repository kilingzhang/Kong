package kongd

import (
	"encoding/json"
	"fmt"
)

// JSONChange transforms a JSON object map in place when stepping forward (request upgrade)
// or backward (response/event downgrade) across one API revision boundary.
type JSONChange func(obj map[string]any) error

// RevisionStep declares all bidirectional protocol changes introduced at `Revision`
// (translating between `Revision - 1` and `Revision`).
type RevisionStep struct {
	Revision        int
	Description     string
	MinRevMethods   map[string]bool       // methods requiring at least this revision (rejected with revision_too_low for older clients)
	UpgradeRequests map[string]JSONChange // (rev-1) -> rev on incoming request payload
	DowngradeResps  map[string]JSONChange // rev -> (rev-1) on outgoing response payload
	DowngradeEvents map[string]JSONChange // rev -> (rev-1) on outgoing event payload
	DropEvents      map[string]bool       // events introduced in `Revision` that older clients must not receive
}

// CompatGraph executes multi-step bidirectional translation between any supported client
// API revision in [MinRev, MaxRev] and the server's native MaxRev.
type CompatGraph struct {
	MinRev int
	MaxRev int
	steps  map[int]RevisionStep
}

func NewCompatGraph(minRev, maxRev int, steps ...RevisionStep) *CompatGraph {
	g := &CompatGraph{
		MinRev: minRev,
		MaxRev: maxRev,
		steps:  make(map[int]RevisionStep, len(steps)),
	}
	for _, st := range steps {
		g.steps[st.Revision] = st
	}
	return g
}

// Negotiate selects the newest API revision shared by client and server.
func (g *CompatGraph) Negotiate(hello HelloMessage) (int, error) {
	clientMax := 0
	if hello.APIRevision != nil {
		clientMax = *hello.APIRevision
	}
	clientMin := 0
	if hello.APIMinRevision != nil {
		clientMin = *hello.APIMinRevision
	}
	if clientMin < 0 || clientMax < clientMin {
		return 0, fmt.Errorf("invalid API revision range [%d..%d]", clientMin, clientMax)
	}
	if clientMax < g.MinRev {
		return 0, fmt.Errorf("no common API revision: client speaks %d..%d, server requires >= %d (update client)", clientMin, clientMax, g.MinRev)
	}
	if clientMin > g.MaxRev {
		return 0, fmt.Errorf("no common API revision: client requires >= %d, server speaks %d..%d (update server)", clientMin, g.MinRev, g.MaxRev)
	}
	if clientMax < g.MaxRev {
		return clientMax, nil
	}
	return g.MaxRev, nil
}

// UpgradeRequest walks forward from `clientRev + 1` to `g.MaxRev`, upgrading older request shapes
// or returning `revision_too_low` if the method requires a newer API revision.
func (g *CompatGraph) UpgradeRequest(clientRev int, method string, raw json.RawMessage) (json.RawMessage, *APIError) {
	if clientRev >= g.MaxRev {
		return raw, nil
	}
	for r := clientRev + 1; r <= g.MaxRev; r++ {
		step, ok := g.steps[r]
		if !ok {
			continue
		}
		if step.MinRevMethods[method] {
			return nil, NewAPIError(ErrCodeRevisionTooLow, 400, fmt.Sprintf("method %q requires api_revision >= %d (connection negotiated %d)", method, r, clientRev))
		}
		if fn, has := step.UpgradeRequests[method]; has {
			mutated, err := applyJSONChange(raw, fn)
			if err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
			raw = mutated
		}
	}
	return raw, nil
}

// DowngradeResponse walks backward from `g.MaxRev` down to `clientRev + 1`, translating
// server responses into the exact shape expected by `clientRev`.
func (g *CompatGraph) DowngradeResponse(clientRev int, method string, raw json.RawMessage) json.RawMessage {
	if clientRev >= g.MaxRev || len(raw) == 0 {
		return raw
	}
	for r := g.MaxRev; r > clientRev; r-- {
		step, ok := g.steps[r]
		if !ok {
			continue
		}
		if fn, has := step.DowngradeResps[method]; has {
			if mutated, err := applyJSONChange(raw, fn); err == nil {
				raw = mutated
			}
		}
	}
	return raw
}

// DowngradeEvent walks backward from `g.MaxRev` down to `clientRev + 1`.
// Returns `(payload, false)` if the event did not exist in `clientRev` and should be suppressed.
func (g *CompatGraph) DowngradeEvent(clientRev int, eventType string, raw json.RawMessage) (json.RawMessage, bool) {
	if clientRev >= g.MaxRev {
		return raw, true
	}
	for r := g.MaxRev; r > clientRev; r-- {
		step, ok := g.steps[r]
		if !ok {
			continue
		}
		if step.DropEvents[eventType] {
			return nil, false
		}
		if fn, has := step.DowngradeEvents[eventType]; has && len(raw) > 0 {
			if mutated, err := applyJSONChange(raw, fn); err == nil {
				raw = mutated
			}
		}
	}
	return raw, true
}

func applyJSONChange(raw json.RawMessage, fn JSONChange) (json.RawMessage, error) {
	obj := make(map[string]any)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return raw, nil
		}
	}
	if err := fn(obj); err != nil {
		return nil, err
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

// --- Declarative JSONChange Builders ---

func JSONDropFields(fields ...string) JSONChange {
	return func(obj map[string]any) error {
		for _, f := range fields {
			delete(obj, f)
		}
		return nil
	}
}

func JSONSetDefault(field string, defaultVal any) JSONChange {
	return func(obj map[string]any) error {
		if _, exists := obj[field]; !exists {
			obj[field] = defaultVal
		}
		return nil
	}
}

func JSONRenameField(from, to string) JSONChange {
	return func(obj map[string]any) error {
		if v, exists := obj[from]; exists {
			if _, dstExists := obj[to]; !dstExists {
				obj[to] = v
			}
			delete(obj, from)
		}
		return nil
	}
}

func JSONNestedChange(field string, inner JSONChange) JSONChange {
	return func(obj map[string]any) error {
		if sub, ok := obj[field].(map[string]any); ok {
			return inner(sub)
		}
		return nil
	}
}

func JSONChain(changes ...JSONChange) JSONChange {
	return func(obj map[string]any) error {
		for _, ch := range changes {
			if err := ch(obj); err != nil {
				return err
			}
		}
		return nil
	}
}

// defaultCompatGraph defines Kong's live API revision history (0 -> CurrentAPIRevision).
var defaultCompatGraph = NewCompatGraph(
	MinAPIRevision,
	CurrentAPIRevision,
	RevisionStep{
		Revision:    1,
		Description: "Add multi-listener reporting (`listeners`) on server.status, introduce plugin.reload, and require explicit `merge` in state.patch.",
		MinRevMethods: map[string]bool{
			"plugin.reload": true,
		},
		UpgradeRequests: map[string]JSONChange{
			"state.patch": JSONSetDefault("merge", true),
		},
		DowngradeResps: map[string]JSONChange{
			"server.status":    JSONDropFields("listeners"),
			"server.bootstrap": JSONNestedChange("server_status", JSONDropFields("listeners")),
		},
		DropEvents: map[string]bool{
			"plugin_changed": true,
		},
	},
)
