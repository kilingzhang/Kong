//go:build (kong_core || kong_no_moejs) && !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"log"
)

var errMoeJSUnavailable = errors.New("moejs scripting runtime is only available in kong")

// HostCaller executes server methods on behalf of a running moejs script action or key handler.
type HostCaller func(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError)

// MoeJSPlugin is a build-tagged stub when the moejs runtime is excluded (kong_core / kong_no_moejs).
type MoeJSPlugin struct{}

func newInlineMoeJSPlugin(string, string, func(string, any), *log.Logger) (*MoeJSPlugin, error) {
	return nil, errMoeJSUnavailable
}

func (*MoeJSPlugin) Info() PluginInfo       { return PluginInfo{} }
func (*MoeJSPlugin) State() map[string]any  { return nil }
func (*MoeJSPlugin) Call(context.Context, string, json.RawMessage) (json.RawMessage, *APIError) {
	return nil, NewAPIError(ErrCodeInternal, 501, errMoeJSUnavailable.Error())
}

func LoadMoeJSPluginsDir(string, func(pluginName string) func(string, any), *log.Logger) ([]*MoeJSPlugin, []ScriptDiagnostic) {
	return nil, nil
}

type scriptBundle struct{}

func compileScriptBundle(sources []ScriptSource, _ HostCaller, _ *log.Logger) (*scriptBundle, []ScriptDiagnostic) {
	if len(sources) == 0 {
		return nil, nil
	}
	return nil, []ScriptDiagnostic{{
		Severity: "error",
		Source:   sources[0].Name,
		Message:  errMoeJSUnavailable.Error(),
	}}
}

func LoadServerConfigScript(string, HostCaller, *log.Logger) (*scriptBundle, []ScriptDiagnostic) {
	return nil, nil
}

func (*scriptBundle) bindingKeys() []string                 { return nil }
func (*scriptBundle) keymapEntries(string) []KeymapEntry    { return nil }
func (*scriptBundle) runKey(context.Context, string, map[string]any) (bool, string, json.RawMessage, *APIError) {
	return false, "", nil, nil
}
func (*scriptBundle) runAction(context.Context, string, map[string]any, json.RawMessage) (bool, json.RawMessage, *APIError) {
	return false, nil, nil
}
func (*scriptBundle) emitEvent(context.Context, string, json.RawMessage) {}
