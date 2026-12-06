package aiprovider

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// ChatDriverFactory constructs a protocol-specific ChatCompleter implementation.
type ChatDriverFactory func(cfg kongproto.AIProviderConfig, apiKey string, hc *http.Client) (ChatCompleter, error)

// Registry manages configured ChatCompleter drivers and the node's optional
// SystemOne NoulEvaluator, updating atomically on NodeConfig changes.
type Registry struct {
	httpClient *http.Client

	mu        sync.RWMutex
	drivers   map[string]ChatDriverFactory
	cfg       kongproto.NodeAIConfig
	chat      map[string]ChatCompleter
	systemOne *SystemOneProvider
	sysToken  string
}

// NewRegistry creates an AI provider registry pre-populated with built-in protocol drivers.
func NewRegistry(hc *http.Client) *Registry {
	if hc == nil {
		hc = &http.Client{}
	}
	r := &Registry{
		httpClient: hc,
		drivers:    make(map[string]ChatDriverFactory),
		chat:       make(map[string]ChatCompleter),
	}
	r.RegisterChatDriver(kongproto.AIProtocolOpenAICompatible, func(cfg kongproto.AIProviderConfig, apiKey string, client *http.Client) (ChatCompleter, error) {
		return NewOpenAICompatibleProvider(OpenAICompatibleConfig{
			ID:           cfg.ID,
			BaseURL:      cfg.BaseURL,
			DefaultModel: cfg.DefaultModel,
			APIKey:       apiKey,
			HTTPClient:   client,
		})
	})
	return r
}

// RegisterChatDriver registers a ChatCompleter constructor for protocol (e.g. "openai_compatible").
func (r *Registry) RegisterChatDriver(protocol string, factory ChatDriverFactory) {
	if r == nil || factory == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(protocol))
	if key == "" {
		return
	}
	r.mu.Lock()
	r.drivers[key] = factory
	r.mu.Unlock()
}

// Configure replaces the live provider set from cfg and per-provider API keys.
func (r *Registry) Configure(cfg kongproto.NodeAIConfig, apiKeys map[string]string, systemOneToken string) {
	if r == nil {
		return
	}
	cfgCopy := kongproto.NodeAIConfig{
		DefaultProviderID: strings.TrimSpace(cfg.DefaultProviderID),
		Providers:         make([]kongproto.AIProviderConfig, len(cfg.Providers)),
		SystemOne:         cfg.SystemOne,
	}
	copy(cfgCopy.Providers, cfg.Providers)

	r.mu.RLock()
	factories := maps.Clone(r.drivers)
	prevSys := r.systemOne
	prevSysCfg := r.cfg.SystemOne
	prevSysToken := r.sysToken
	r.mu.RUnlock()

	nextChat := make(map[string]ChatCompleter, len(cfgCopy.Providers))
	for _, p := range cfgCopy.Providers {
		id := strings.TrimSpace(p.ID)
		if id == "" || !p.Enabled {
			continue
		}
		proto := strings.ToLower(strings.TrimSpace(p.Protocol))
		if proto == "" {
			proto = kongproto.AIProtocolOpenAICompatible
		}
		factory := factories[proto]
		if factory == nil {
			continue
		}
		if drv, err := factory(p, apiKeys[id], r.httpClient); err == nil {
			nextChat[id] = drv
		}
	}

	var nextSys *SystemOneProvider
	cleanTok := strings.TrimSpace(systemOneToken)
	if cfgCopy.SystemOne.Enabled && strings.TrimSpace(cfgCopy.SystemOne.Endpoint) != "" {
		if prevSys != nil &&
			prevSysCfg.Endpoint == cfgCopy.SystemOne.Endpoint &&
			prevSysCfg.Model == cfgCopy.SystemOne.Model &&
			prevSysCfg.TimeoutMs == cfgCopy.SystemOne.TimeoutMs &&
			prevSysToken == cleanTok {
			nextSys = prevSys
		} else if drv, err := r.buildSystemOneDriverLocked(cfgCopy.SystemOne, cleanTok, factories != nil); err == nil {
			nextSys = drv
		}
	}

	r.mu.Lock()
	r.cfg = cfgCopy
	r.chat = nextChat
	r.systemOne = nextSys
	r.sysToken = cleanTok
	r.mu.Unlock()
}

func (r *Registry) buildSystemOneDriverLocked(cfg kongproto.SystemOneConfig, token string, _ bool) (*SystemOneProvider, error) {
	tok := strings.TrimSpace(token)
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if endpoint == "" {
		endpoint = kongproto.DefaultSystemOneURL
	}
	if tok == "" && endpoint == kongproto.DefaultSystemOneURL {
		tok = "magpie"
	}
	timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultSystemOneTimeout
	}
	return NewSystemOneProvider(SystemOneDriverConfig{
		Endpoint:         endpoint,
		Model:            cfg.Model,
		Token:            tok,
		Timeout:          timeout,
		ExplicitEndpoint: true,
		HTTPClient:       r.httpClient,
	})
}

// Chat resolves an enabled ChatCompleter for providerRef ("default" or provider ID).
func (r *Registry) Chat(providerRef string) (ChatCompleter, kongproto.AIProviderConfig, error) {
	if r == nil {
		return nil, kongproto.AIProviderConfig{}, ErrProviderNotFound
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg, ok := kongproto.ResolveAIProvider(r.cfg, providerRef)
	if !ok {
		return nil, kongproto.AIProviderConfig{}, ErrProviderNotFound
	}
	if !cfg.Enabled {
		return nil, cfg, ErrProviderDisabled
	}
	drv := r.chat[strings.TrimSpace(cfg.ID)]
	if drv == nil {
		return nil, cfg, fmt.Errorf("%w: %s", ErrUnsupportedProtocol, cfg.Protocol)
	}
	return drv, cfg, nil
}

// SystemOne returns the active NodeConfig-configured SystemOne evaluator when enabled.
func (r *Registry) SystemOne() (NoulEvaluator, kongproto.SystemOneConfig, bool) {
	if r == nil {
		return nil, kongproto.SystemOneConfig{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.cfg.SystemOne.Enabled || r.systemOne == nil {
		return nil, r.cfg.SystemOne, false
	}
	return r.systemOne, r.cfg.SystemOne, true
}

// BuildChatProbe creates a one-off ChatCompleter using the registered driver for cfg.Protocol.
func (r *Registry) BuildChatProbe(cfg kongproto.AIProviderConfig, apiKey string) (ChatCompleter, error) {
	proto := strings.ToLower(strings.TrimSpace(cfg.Protocol))
	if proto == "" {
		proto = kongproto.AIProtocolOpenAICompatible
	}
	var factory ChatDriverFactory
	var hc *http.Client
	if r != nil {
		r.mu.RLock()
		factory = r.drivers[proto]
		hc = r.httpClient
		r.mu.RUnlock()
	}
	if factory == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedProtocol, proto)
	}
	return factory(cfg, apiKey, hc)
}

// BuildSystemOneProbe creates a one-off SystemOneProvider for connectivity verification.
func (r *Registry) BuildSystemOneProbe(cfg kongproto.SystemOneConfig, token string) (*SystemOneProvider, error) {
	return r.buildSystemOneDriverLocked(cfg, token, false)
}

// ProviderSummary returns ID and Protocol for diagnostic inspection.
func ProviderSummary(p Provider) (id, protocol string) {
	if p == nil {
		return "", ""
	}
	return p.ID(), p.Protocol()
}

var _ ChatCompleter = (*OpenAICompatibleProvider)(nil)
var _ NoulEvaluator = (*SystemOneProvider)(nil)
var _ context.Context
