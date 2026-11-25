//go:build !kong_core && !kong_no_moejs && !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/MoeForge/moejs"
)

// HostCaller executes server methods on behalf of a running moejs script action or key handler.
type HostCaller func(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *APIError)

type scriptBinding struct {
	Key        string
	ActionName string
	HasFn      bool
	Fn         moejs.Value
}

type scriptBundle struct {
	mu       sync.Mutex
	rt       *moejs.Runtime
	bindings map[string]scriptBinding // normalized key -> binding
	actions  map[string]moejs.Value   // custom action name -> JS function
	handlers map[string][]moejs.Value // eventType -> JS functions
	caller   HostCaller
	activeCt context.Context
}

func formatDiagnostic(fallbackFile string, err error) ScriptDiagnostic {
	var synErr *moejs.SyntaxError
	if errors.As(err, &synErr) {
		file := synErr.File
		if file == "" {
			file = fallbackFile
		}
		src := file
		if synErr.Line > 0 {
			src = fmt.Sprintf("%s:%d", file, synErr.Line)
		}
		return ScriptDiagnostic{
			Severity: "error",
			Source:   src,
			Message:  synErr.Message,
		}
	}
	var exc *moejs.Exception
	if errors.As(err, &exc) {
		return ScriptDiagnostic{
			Severity: "error",
			Source:   fallbackFile,
			Message:  fmt.Sprintf("%s: %s", exc.Name(), exc.Message()),
		}
	}
	return ScriptDiagnostic{
		Severity: "error",
		Source:   fallbackFile,
		Message:  err.Error(),
	}
}

// compileScriptBundle loads one or more JS/TS scripts into an isolated moejs Runtime,
// collecting `kong.keymap.set(...)`, `kong.action.register(...)`, and `kong.on(...)` registrations.
func compileScriptBundle(sources []ScriptSource, caller HostCaller, logger *log.Logger) (*scriptBundle, []ScriptDiagnostic) {
	if len(sources) == 0 {
		return nil, nil
	}

	b := &scriptBundle{
		rt: moejs.NewRuntime(moejs.Options{
			DisableDynamicCode: true,
			MemoryLimit:        defaultMoeJSMemoryLimit,
		}),
		bindings: make(map[string]scriptBinding),
		actions:  make(map[string]moejs.Value),
		handlers: make(map[string][]moejs.Value),
		caller:   caller,
		activeCt: context.Background(),
	}
	var diags []ScriptDiagnostic

	keymapObj := map[string]any{
		"set": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			keyVal, err := r.ToString(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			key := strings.ToLower(strings.TrimSpace(keyVal.GoString()))
			if key == "" {
				diags = append(diags, ScriptDiagnostic{Severity: "warning", Message: "ignored empty key binding"})
				return moejs.Undefined(), nil
			}
			target := moejs.Arg(args, 1)
			if strTarget, ok := tryValueAsString(b.rt, target); ok {
				if strings.TrimSpace(strTarget) == "" {
					diags = append(diags, ScriptDiagnostic{Severity: "warning", Key: key, Message: "empty action name in key binding"})
					return moejs.Undefined(), nil
				}
				b.bindings[key] = scriptBinding{Key: key, ActionName: strings.TrimSpace(strTarget)}
				return moejs.Undefined(), nil
			}
			b.bindings[key] = scriptBinding{Key: key, HasFn: true, Fn: target}
			return moejs.Undefined(), nil
		}),
	}

	actionObj := map[string]any{
		"register": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			nameVal, err := r.ToString(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			name := strings.TrimSpace(nameVal.GoString())
			if name == "" {
				return moejs.Undefined(), errors.New("action name cannot be empty")
			}
			b.actions[name] = moejs.Arg(args, 1)
			return moejs.Undefined(), nil
		}),
	}

	hostKong := map[string]any{
		"version": Version,
		"keymap":  keymapObj,
		"action":  actionObj,
		"on": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			evVal, err := r.ToString(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			evName := strings.TrimSpace(evVal.GoString())
			if evName != "" {
				b.handlers[evName] = append(b.handlers[evName], moejs.Arg(args, 1))
			}
			return moejs.Undefined(), nil
		}),
		"call": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if b.caller == nil {
				return moejs.Undefined(), errors.New("kong.call unavailable")
			}
			mVal, err := r.ToString(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			var rawPayload json.RawMessage
			if len(args) > 1 {
				encoded, jErr := b.rt.AppendJSON(nil, args[1])
				if jErr == nil && len(encoded) > 0 {
					rawPayload = json.RawMessage(encoded)
				}
			}
			resBytes, apiErr := b.caller(b.activeCt, mVal.GoString(), rawPayload)
			if apiErr != nil {
				return moejs.Undefined(), errors.New(apiErr.Error())
			}
			if len(resBytes) == 0 {
				return moejs.Undefined(), nil
			}
			return b.rt.ParseJSON(resBytes)
		}),
		"log": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if logger != nil && len(args) > 0 {
				if s, err := r.ToString(args[0]); err == nil {
					logger.Printf("[script] %s", s.GoString())
				}
			}
			return moejs.Undefined(), nil
		}),
	}

	if err := b.rt.SetGlobal("kong", hostKong); err != nil {
		return nil, []ScriptDiagnostic{{Severity: "error", Message: err.Error()}}
	}

	// Execute each script in order via CompileScriptWith (supports TS type stripping as well).
	for i, src := range sources {
		name := src.Name
		if name == "" {
			name = fmt.Sprintf("script-%d.ts", i+1)
		}
		isTS := strings.HasSuffix(strings.ToLower(name), ".ts")
		script, cErr := moejs.CompileScriptWith(name, src.Source, moejs.CompileOptions{TypeScript: isTS})
		if cErr != nil {
			diags = append(diags, formatDiagnostic(name, cErr))
			continue
		}
		if _, rErr := b.rt.RunScript(script); rErr != nil {
			diags = append(diags, formatDiagnostic(name, rErr))
		}
	}
	return b, diags
}

func tryValueAsString(rt *moejs.Runtime, v moejs.Value) (string, bool) {
	var s string
	if err := rt.ToGoInto(v, &s); err == nil {
		return s, true
	}
	return "", false
}

func (b *scriptBundle) bindingKeys() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	keys := make([]string, 0, len(b.bindings))
	for k := range b.bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (b *scriptBundle) keymapEntries(sourceLabel string) []KeymapEntry {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]KeymapEntry, 0, len(b.bindings))
	for k, bind := range b.bindings {
		act := bind.ActionName
		if act == "" && bind.HasFn {
			act = "<moejs function>"
		}
		out = append(out, KeymapEntry{Key: k, Action: act, Source: sourceLabel})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (b *scriptBundle) runKey(ctx context.Context, key string, eventCtx map[string]any) (handled bool, delegatedAction string, res json.RawMessage, apiErr *APIError) {
	if b == nil {
		return false, "", nil, nil
	}
	norm := strings.ToLower(strings.TrimSpace(key))
	b.mu.Lock()
	bind, ok := b.bindings[norm]
	if !ok {
		b.mu.Unlock()
		return false, "", nil, nil
	}
	if !bind.HasFn {
		b.mu.Unlock()
		return true, bind.ActionName, nil, nil
	}

	defer b.mu.Unlock()
	out, err := b.callFnLocked(ctx, bind.Fn, eventCtx)
	if err != nil {
		return true, "", nil, classifyMoeJSError(err)
	}
	return true, "", out, nil
}

func (b *scriptBundle) runAction(ctx context.Context, name string, actionCtx map[string]any, rawArgs json.RawMessage) (found bool, res json.RawMessage, apiErr *APIError) {
	if b == nil {
		return false, nil, nil
	}
	b.mu.Lock()
	fn, ok := b.actions[name]
	if !ok {
		b.mu.Unlock()
		return false, nil, nil
	}
	defer b.mu.Unlock()

	out, err := b.callFnWithRawLocked(ctx, fn, actionCtx, rawArgs)
	if err != nil {
		return true, nil, classifyMoeJSError(err)
	}
	return true, out, nil
}

func (b *scriptBundle) emitEvent(ctx context.Context, eventType string, payload json.RawMessage) {
	if b == nil {
		return
	}
	b.mu.Lock()
	fns := append([]moejs.Value(nil), b.handlers[eventType]...)
	if len(fns) == 0 {
		b.mu.Unlock()
		return
	}
	defer b.mu.Unlock()
	for _, fn := range fns {
		_, _ = b.callFnWithRawLocked(ctx, fn, map[string]any{"type": eventType}, payload)
	}
}

func (b *scriptBundle) callFnLocked(ctx context.Context, fn moejs.Value, argObj any) (json.RawMessage, error) {
	raw, _ := json.Marshal(argObj)
	return b.callFnWithRawLocked(ctx, fn, nil, raw)
}

func (b *scriptBundle) callFnWithRawLocked(ctx context.Context, fn moejs.Value, firstObj any, secondRaw json.RawMessage) (json.RawMessage, error) {
	if _, hasDL := ctx.Deadline(); !hasDL {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultMoeJSCallTimeout)
		defer cancel()
	}
	b.activeCt = ctx
	defer func() {
		b.activeCt = context.Background()
		b.rt.ClearInterrupt()
		b.rt.ReleaseCallData()
	}()

	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		b.rt.Interrupt(context.Cause(ctx))
		close(interrupted)
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
	}()

	var callArgs []moejs.Value
	if firstObj != nil {
		b1, _ := json.Marshal(firstObj)
		v1, err := b.rt.ParseJSONString(string(b1))
		if err != nil {
			return nil, err
		}
		callArgs = append(callArgs, v1)
	}
	if len(secondRaw) > 0 {
		v2, err := b.rt.ParseJSONString(string(secondRaw))
		if err != nil {
			return nil, err
		}
		callArgs = append(callArgs, v2)
	}

	res, err := b.rt.CallFunction(fn, moejs.Undefined(), callArgs...)
	if err != nil {
		return nil, err
	}
	encoded, err := b.rt.AppendJSON(nil, res)
	if err != nil || len(encoded) == 0 {
		return json.RawMessage("{}"), nil
	}
	return json.RawMessage(encoded), nil
}

// LoadServerConfigScript loads `<stateDir>/init.ts` or `<stateDir>/init.js` if present.
func LoadServerConfigScript(stateDir string, caller HostCaller, logger *log.Logger) (*scriptBundle, []ScriptDiagnostic) {
	for _, name := range []string{"init.ts", "init.js"} {
		p := filepath.Join(stateDir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		return compileScriptBundle([]ScriptSource{{Name: name, Source: string(data)}}, caller, logger)
	}
	return nil, nil
}
