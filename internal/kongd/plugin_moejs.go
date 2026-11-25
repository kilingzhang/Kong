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
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
)

const (
	defaultMoeJSMemoryLimit = 16 << 20 // 16 MiB per sandbox runtime
	defaultMoeJSCallTimeout = 5 * time.Second
)

type jsPluginManifest struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	TimeoutMs   int               `json:"timeout_ms,omitempty"`
	Methods     map[string]string `json:"methods"`
	Events      []string          `json:"events"`
}

type jsCallEnvelope struct {
	Result json.RawMessage `json:"result,omitempty"`
	State  map[string]any  `json:"state,omitempty"`
	Events []struct {
		Name    string `json:"name"`
		Payload any    `json:"payload,omitempty"`
	} `json:"events,omitempty"`
}

// MoeJSPlugin hosts a sandboxed ES/TypeScript module inside pooled MoeForge/moejs runtimes,
// maintaining isolated JSON state and exposing RPC methods under `<plugin_name>.<method>`.
type MoeJSPlugin struct {
	mu          sync.Mutex
	info        PluginInfo
	callTimeout time.Duration
	mod         *moejs.Module
	idle        chan *moejs.Runtime
	logger      *log.Logger
	state       map[string]any
	emit        func(evName string, payload any)

	hasInit  bool
	initHook moejs.Hook
	hasCall  bool
	callHook moejs.Hook
}

func compileMoeJSModule(name, source string) (*moejs.Module, error) {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".ts" || ext == ".mts" || ext == ".cts" {
		return moejs.CompileTS(name, source)
	}
	return moejs.Compile(name, source)
}

func newInlineMoeJSPlugin(name, source string, emit func(string, any), logger *log.Logger) (*MoeJSPlugin, error) {
	return NewMoeJSPlugin(name, source, "", nil, emit, logger)
}

// NewMoeJSPlugin compiles and links a JS or TS plugin module and validates its `manifest` export.
func NewMoeJSPlugin(name, source, sourcePath string, resolve moejs.Resolver, emit func(string, any), logger *log.Logger) (*MoeJSPlugin, error) {
	entry, err := compileMoeJSModule(name, source)
	if err != nil {
		return nil, err
	}
	linked := entry
	if len(entry.Requests()) > 0 {
		if resolve == nil {
			return nil, fmt.Errorf("plugin %s uses imports, but no module resolver is configured", name)
		}
		linked, err = moejs.Link(entry, resolve)
		if err != nil {
			return nil, err
		}
	}

	p := &MoeJSPlugin{
		mod:    linked,
		idle:   make(chan *moejs.Runtime, max(2, runtime.GOMAXPROCS(0))),
		logger: logger,
		state:  make(map[string]any),
		emit:   emit,
	}
	if h, err := linked.Hook("init"); err == nil {
		p.hasInit, p.initHook = true, h
	}
	if h, err := linked.Hook("call"); err == nil {
		p.hasCall, p.callHook = true, h
	}

	rt, err := p.getRuntime()
	if err != nil {
		return nil, err
	}
	manifestVal, ok := rt.Export("manifest")
	if !ok {
		p.putRuntime(rt)
		return nil, fmt.Errorf("moejs plugin %s must export `manifest`", name)
	}
	var mf jsPluginManifest
	if err := rt.Unmarshal(manifestVal, &mf); err != nil {
		p.putRuntime(rt)
		return nil, fmt.Errorf("decode manifest in %s: %w", name, err)
	}
	p.putRuntime(rt)

	if strings.TrimSpace(mf.Name) == "" {
		return nil, fmt.Errorf("manifest.name is required in %s", name)
	}

	p.callTimeout = defaultMoeJSCallTimeout
	if mf.TimeoutMs > 0 {
		p.callTimeout = time.Duration(mf.TimeoutMs) * time.Millisecond
	}
	p.info = PluginInfo{
		Name:        mf.Name,
		Runtime:     "moejs",
		SourcePath:  sourcePath,
		Description: mf.Description,
		Methods:     mf.Methods,
		Events:      mf.Events,
	}

	if p.hasInit {
		ctx, cancel := context.WithTimeout(context.Background(), p.callTimeout)
		defer cancel()
		rawInit, iErr := p.invokeHookJSON(ctx, p.initHook, "{}")
		if iErr != nil {
			return nil, fmt.Errorf("moejs plugin %s init failed: %w", mf.Name, iErr)
		}
		var initState map[string]any
		if json.Unmarshal(rawInit, &initState) == nil && initState != nil {
			p.state = initState
		}
	}
	return p, nil
}

func (p *MoeJSPlugin) Info() PluginInfo { return p.info }

func (p *MoeJSPlugin) State() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := make(map[string]any, len(p.state))
	for k, v := range p.state {
		cp[k] = v
	}
	return cp
}

func (p *MoeJSPlugin) Call(ctx context.Context, shortMethod string, args json.RawMessage) (json.RawMessage, *APIError) {
	if !p.hasCall {
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, fmt.Sprintf("plugin %s defines no call export", p.info.Name))
	}
	if len(p.info.Methods) > 0 {
		if _, declared := p.info.Methods[shortMethod]; !declared {
			return nil, NewAPIError(ErrCodeMethodNotFound, 404, fmt.Sprintf("plugin %s has no method %q", p.info.Name, shortMethod))
		}
	}

	p.mu.Lock()
	stateBytes, _ := json.Marshal(p.state)
	ctxBytes, _ := json.Marshal(map[string]any{
		"plugin": p.info.Name,
		"method": shortMethod,
	})
	argStr := "{}"
	if len(args) > 0 {
		argStr = string(args)
	}

	rawOut, err := p.invokeHookJSON(ctx, p.callHook, string(ctxBytes), argStr, string(stateBytes))
	if err != nil {
		p.mu.Unlock()
		return nil, classifyMoeJSError(err)
	}

	var envOut jsCallEnvelope
	if err := json.Unmarshal(rawOut, &envOut); err == nil && (envOut.Result != nil || envOut.State != nil || len(envOut.Events) > 0) {
		if envOut.State != nil {
			p.state = envOut.State
		}
		p.mu.Unlock()

		for _, ev := range envOut.Events {
			if ev.Name != "" && p.emit != nil {
				p.emit(ev.Name, ev.Payload)
			}
		}
		if len(envOut.Result) == 0 {
			return json.RawMessage("{}"), nil
		}
		return envOut.Result, nil
	}

	p.mu.Unlock()
	return rawOut, nil
}

func (p *MoeJSPlugin) getRuntime() (*moejs.Runtime, error) {
	select {
	case rt := <-p.idle:
		return rt, nil
	default:
	}
	rt := moejs.NewRuntime(moejs.Options{
		DisableDynamicCode: true,
		MemoryLimit:        defaultMoeJSMemoryLimit,
	})
	hostObj := map[string]any{
		"version": Version,
		"sha256": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			s, err := r.ToString(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(sha256Hex(s.GoString())), nil
		}),
		"nowISO": moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, _ []moejs.Value) (moejs.Value, error) {
			return moejs.String(time.Now().UTC().Format(time.RFC3339Nano)), nil
		}),
		"log": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if p.logger != nil && len(args) > 0 {
				if s, err := r.ToString(args[0]); err == nil {
					p.logger.Printf("[moejs:%s] %s", p.info.Name, s.GoString())
				}
			}
			return moejs.Undefined(), nil
		}),
	}
	if err := rt.SetGlobal("kong", hostObj); err != nil {
		return nil, err
	}
	if err := rt.Load(p.mod); err != nil {
		return nil, err
	}
	return rt, nil
}

func (p *MoeJSPlugin) putRuntime(rt *moejs.Runtime) {
	rt.ClearInterrupt()
	rt.ReleaseCallData()
	select {
	case p.idle <- rt:
	default:
	}
}

func (p *MoeJSPlugin) invokeHookJSON(ctx context.Context, hook moejs.Hook, jsonArgs ...string) (json.RawMessage, error) {
	budget := p.callTimeout
	if budget <= 0 {
		budget = defaultMoeJSCallTimeout
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, budget)
	defer cancel()

	rt, err := p.getRuntime()
	if err != nil {
		return nil, err
	}
	defer p.putRuntime(rt)

	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		rt.Interrupt(context.Cause(ctx))
		close(interrupted)
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
	}()

	vals := make([]moejs.Value, len(jsonArgs))
	for i, raw := range jsonArgs {
		if raw == "" {
			raw = "null"
		}
		v, pErr := rt.ParseJSONString(raw)
		if pErr != nil {
			return nil, pErr
		}
		vals[i] = v
	}

	res, err := rt.Call(hook, vals...)
	if err != nil {
		return nil, err
	}
	out, err := rt.AppendJSON(nil, res)
	if err != nil {
		var lossyErr *moejs.LossyJSONError
		if errors.As(err, &lossyErr) {
			return json.RawMessage("null"), nil
		}
		return nil, err
	}
	if len(out) == 0 {
		return json.RawMessage("null"), nil
	}
	return json.RawMessage(out), nil
}

func classifyMoeJSError(err error) *APIError {
	var intr *moejs.InterruptedError
	if errors.As(err, &intr) {
		var memErr *moejs.MemoryLimitError
		if errors.As(err, &memErr) {
			return NewAPIError(ErrCodeTooLarge, 413, "plugin exceeded sandbox memory limit")
		}
		return NewAPIError(ErrCodeTimeout, 504, "plugin execution timed out")
	}
	var exc *moejs.Exception
	if errors.As(err, &exc) {
		msg := exc.Message()
		if strings.HasPrefix(msg, "bad_request:") {
			return NewAPIError(ErrCodeBadRequest, 400, strings.TrimSpace(strings.TrimPrefix(msg, "bad_request:")))
		}
		if strings.HasPrefix(msg, "not_found:") {
			return NewAPIError(ErrCodeNotFound, 404, strings.TrimSpace(strings.TrimPrefix(msg, "not_found:")))
		}
		return NewAPIError(ErrCodeInternal, 500, fmt.Sprintf("%s: %s", exc.Name(), msg))
	}
	return NewAPIError(ErrCodeInternal, 500, err.Error())
}

// LoadMoeJSPluginsDir compiles and links all top-level JS/TS plugin modules in pluginsDir,
// confining relative ES module imports strictly within pluginsDir.
func LoadMoeJSPluginsDir(pluginsDir string, emitFactory func(pluginName string) func(string, any), logger *log.Logger) ([]*MoeJSPlugin, []ScriptDiagnostic) {
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		return nil, nil
	}
	absRoot, err := filepath.Abs(pluginsDir)
	if err != nil {
		return nil, nil
	}

	compiledCache := make(map[string]*moejs.Module)
	var resolve moejs.Resolver
	resolve = func(referrer moejs.Referrer, specifier string) (*moejs.Module, error) {
		baseDir := absRoot
		if referrer != nil && referrer.Name() != "" {
			baseDir = filepath.Dir(filepath.Join(absRoot, referrer.Name()))
		}
		cand := filepath.Clean(filepath.Join(baseDir, specifier))
		if filepath.Ext(cand) == "" {
			for _, ext := range []string{".ts", ".js", ".mts", ".mjs"} {
				if _, sErr := os.Stat(cand + ext); sErr == nil {
					cand += ext
					break
				}
			}
		}
		rel, rErr := filepath.Rel(absRoot, cand)
		if rErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("import %q escapes plugins sandbox", specifier)
		}
		if mod, ok := compiledCache[rel]; ok {
			return mod, nil
		}
		src, readErr := os.ReadFile(cand)
		if readErr != nil {
			return nil, readErr
		}
		mod, cErr := compileMoeJSModule(rel, string(src))
		if cErr != nil {
			return nil, cErr
		}
		compiledCache[rel] = mod
		return mod, nil
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var plugins []*MoeJSPlugin
	var diags []ScriptDiagnostic

	for _, ent := range entries {
		if ent.IsDir() || strings.HasPrefix(ent.Name(), "_") || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(ent.Name()))
		if ext != ".js" && ext != ".mjs" && ext != ".ts" && ext != ".mts" {
			continue
		}
		fullPath := filepath.Join(absRoot, ent.Name())
		src, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			diags = append(diags, ScriptDiagnostic{
				Severity: "error",
				Source:   ent.Name(),
				Message:  readErr.Error(),
			})
			continue
		}
		if !strings.Contains(string(src), "manifest") {
			continue
		}
		var emitFn func(string, any)
		p, cErr := NewMoeJSPlugin(ent.Name(), string(src), fullPath, resolve, func(ev string, payload any) {
			if emitFn != nil {
				emitFn(ev, payload)
			}
		}, logger)
		if cErr != nil {
			diags = append(diags, formatDiagnostic(ent.Name(), cErr))
			continue
		}
		if emitFactory != nil {
			emitFn = emitFactory(p.Info().Name)
		}
		plugins = append(plugins, p)
	}
	return plugins, diags
}
