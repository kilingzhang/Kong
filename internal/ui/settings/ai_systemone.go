package settings

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type SystemOneUIState struct {
	TargetID     string
	Endpoint     string
	Model        string
	Timeout      string
	Token        string
	LastEndpoint string
	LastModel    string
	LastTimeout  string
	LastEnabled  bool
	ErrText      string
	TestBusy     bool
	TestOK       bool
	TestHasRun   bool
	TestMsg      string
}

func systemOneSummaryText(tx locales.Messages, nc kongproto.NodeConfig) string {
	sys := nc.AI.SystemOne
	if !sys.Enabled {
		return tx.SystemOneSummaryDisabled()
	}
	model := firstNonEmptySettings(sys.Model, kongproto.DefaultSystemOneModel)
	return tx.SystemOneSummaryEnabledFmt(model)
}

func formatSystemOneTimeout(ms int) string {
	if ms <= 0 {
		ms = kongproto.DefaultSystemOneTimeoutMs
	}
	return strconv.Itoa(ms)
}

func (s *Controller) syncSystemOneDraft(target string, nc kongproto.NodeConfig) {
	st := &s.AIProviders.SystemOne
	sys := nc.AI.SystemOne
	wantEP := firstNonEmptySettings(sys.Endpoint, kongproto.DefaultSystemOneURL)
	wantModel := firstNonEmptySettings(sys.Model, kongproto.DefaultSystemOneModel)
	wantTimeout := formatSystemOneTimeout(sys.TimeoutMs)

	if st.TargetID != target {
		*st = SystemOneUIState{
			TargetID:     target,
			Endpoint:     wantEP,
			Model:        wantModel,
			Timeout:      wantTimeout,
			LastEndpoint: wantEP,
			LastModel:    wantModel,
			LastTimeout:  wantTimeout,
			LastEnabled:  sys.Enabled,
		}
		return
	}
	if st.LastEndpoint != wantEP {
		if st.Endpoint == st.LastEndpoint || strings.TrimSpace(st.Endpoint) == "" {
			st.Endpoint = wantEP
		}
		st.LastEndpoint = wantEP
	}
	if st.LastModel != wantModel {
		if st.Model == st.LastModel || strings.TrimSpace(st.Model) == "" {
			st.Model = wantModel
		}
		st.LastModel = wantModel
	}
	if st.LastTimeout != wantTimeout {
		if st.Timeout == st.LastTimeout || strings.TrimSpace(st.Timeout) == "" {
			st.Timeout = wantTimeout
		}
		st.LastTimeout = wantTimeout
	}
	st.LastEnabled = sys.Enabled
}

func (s *Controller) saveSystemOneConfig(target string, enabledOverride *bool, tokenOverride *string, clearToken bool) {
	st := &s.AIProviders.SystemOne
	endpoint := firstNonEmptySettings(st.Endpoint, kongproto.DefaultSystemOneURL)
	model := firstNonEmptySettings(st.Model, kongproto.DefaultSystemOneModel)
	timeoutMs := kongproto.DefaultSystemOneTimeoutMs
	if rawTimeout := strings.TrimSpace(st.Timeout); rawTimeout != "" {
		parsed, err := strconv.Atoi(rawTimeout)
		if err != nil {
			st.ErrText = err.Error()
			return
		}
		timeoutMs = parsed
	}
	var tokVal string
	if tokenOverride != nil {
		tokVal = strings.TrimSpace(*tokenOverride)
	} else {
		tokVal = strings.TrimSpace(st.Token)
	}

	s.host.MutateNodeConfigWithCallback(target, func(nc *kongproto.NodeConfig) {
		if enabledOverride != nil {
			nc.AI.SystemOne.Enabled = *enabledOverride
		}
		nc.AI.SystemOne.Endpoint = endpoint
		nc.AI.SystemOne.Model = model
		nc.AI.SystemOne.TimeoutMs = timeoutMs
		if clearToken {
			nc.AI.SystemOne.ClearToken = true
			nc.AI.SystemOne.Token = ""
		} else if tokVal != "" {
			nc.AI.SystemOne.Token = tokVal
		}
	}, func(out kongproto.NodeConfig, err error) {
		if err != nil {
			st.ErrText = err.Error()
		} else {
			st.ErrText = ""
			st.Token = ""
			st.Endpoint = firstNonEmptySettings(out.AI.SystemOne.Endpoint, endpoint)
			st.Model = firstNonEmptySettings(out.AI.SystemOne.Model, model)
			st.Timeout = formatSystemOneTimeout(out.AI.SystemOne.TimeoutMs)
			st.LastEndpoint = st.Endpoint
			st.LastModel = st.Model
			st.LastTimeout = st.Timeout
			st.LastEnabled = out.AI.SystemOne.Enabled
		}
		s.host.InvalidateAllWindows()
	})
}

func (s *Controller) testSystemOneAsync(target string, tx locales.Messages) {
	st := &s.AIProviders.SystemOne
	if st.TestBusy {
		return
	}
	timeoutMs := 0
	if raw := strings.TrimSpace(st.Timeout); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			timeoutMs = parsed
		}
	}
	st.TestBusy = true
	st.TestHasRun = false
	st.TestOK = false
	st.TestMsg = ""
	in := kongrpc.SystemOneTestInput{
		Endpoint:  strings.TrimSpace(st.Endpoint),
		Model:     strings.TrimSpace(st.Model),
		Token:     strings.TrimSpace(st.Token),
		TimeoutMs: timeoutMs,
	}
	go func() {
		ctx := context.Background()
		var out kongrpc.SystemOneTestOutput
		err := s.host.CallServerNode(ctx, target, "ai.systemone.test", in, &out)
		s.host.PostHubUIUpdate(func() {
			st.TestBusy = false
			st.TestHasRun = true
			if err != nil {
				st.TestOK = false
				st.TestMsg = err.Error()
			} else if !out.OK {
				st.TestOK = false
				st.TestMsg = out.Error
			} else {
				st.TestOK = true
				modelLabel := firstNonEmptySettings(out.Model, st.Model, kongproto.DefaultSystemOneModel)
				st.TestMsg = tx.SystemOneTestOKFmt(modelLabel, int(out.LatencyMs))
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *page) systemOneSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	st := &s.AIProviders.SystemOne
	live.Sync(func() { s.syncSystemOneDraft(s.target, s.nodeConfig()) })
	off := live.Of(func() bool { return !s.host.HasControlBackendFor(s.target) })
	field := func(key, label, hint string, width float32, value *string) {
		kit.SettingsRule(p)
		kit.SettingsRow(p, label, "", func() {
			kit.SettingsTextField(key, live.Field(func() *string { return value }), label, hint, width).OnChange(func() { st.ErrText = "" }).Disabled(off)
		})
	}

	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.SystemOneEnabledLabel(), tx.SystemOneEnabledDesc(), func() {
			toggle("systemone-enabled-sw", tx.SystemOneEnabledLabel(), func() bool { return s.nodeConfig().AI.SystemOne.Enabled }, func(on bool) {
				s.saveSystemOneConfig(s.target, &on, nil, false)
			}).Disabled(off)
		})
		field("systemone-endpoint-in", tx.SystemOneEndpointLabel(), kongproto.DefaultSystemOneURL, 260, &st.Endpoint)
		field("systemone-model-in", tx.SystemOneModelLabel(), kongproto.DefaultSystemOneModel, 220, &st.Model)
		field("systemone-timeout-in", tx.SystemOneTimeoutLabel(), "1800", 120, &st.Timeout)
		kit.SettingsRule(p)
		secretRow{
			key: "systemone-token", label: tx.SystemOneTokenLabel(), hint: "magpie", width: 180, value: &st.Token, off: off,
			kept: func() bool { return s.nodeConfig().AI.SystemOne.HasToken },
			clear: func() {
				none := ""
				s.saveSystemOneConfig(s.target, nil, &none, true)
			},
		}.show(p, tx)
		kit.SettingsRule(p)
		serviceActions{
			key: "systemone", off: off, noTest: off,
			testing: func() bool { return st.TestBusy },
			said: func() (string, bool) {
				if !st.TestHasRun {
					return "", false
				}
				return st.TestMsg, st.TestOK
			},
			problem: func() string { return st.ErrText },
			save:    func() { s.saveSystemOneConfig(s.target, nil, nil, false) },
			test:    func() { s.testSystemOneAsync(s.target, tx) },
		}.show(p, tx)
	})
	kit.SettingsFootnote(p, tx.SystemOneFootnote())
}
