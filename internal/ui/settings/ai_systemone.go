package settings

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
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
			s.host.InvalidateAllWindows()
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
	s.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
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

func (s *Controller) systemOneSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	nc, _ := s.host.NodeConfigFor(target)
	online := s.host.HasControlBackendFor(target)
	s.syncSystemOneDraft(target, nc)

	st := &s.AIProviders.SystemOne
	sys := nc.AI.SystemOne

	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.SystemOneEnabledLabel(), tx.SystemOneEnabledDesc(), func() {
			enabledVal := sys.Enabled
			kit.SettingsSwitchKeyed(c.Key("systemone-enabled-sw"), &enabledVal).
				Label(tx.SystemOneEnabledLabel()).
				Disabled(!online).
				OnChange(func() {
					v := enabledVal
					s.saveSystemOneConfig(target, &v, nil, false)
				})
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.SystemOneEndpointLabel(), "", func() {
			kit.SettingsTextField(c, "systemone-endpoint-in", &st.Endpoint, tx.SystemOneEndpointLabel(), kongproto.DefaultSystemOneURL, 260).
				Disabled(!online).
				OnChange(func() { st.ErrText = "" })
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.SystemOneModelLabel(), "", func() {
			kit.SettingsTextField(c, "systemone-model-in", &st.Model, tx.SystemOneModelLabel(), kongproto.DefaultSystemOneModel, 220).
				Disabled(!online).
				OnChange(func() { st.ErrText = "" })
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.SystemOneTimeoutLabel(), "", func() {
			kit.SettingsTextField(c, "systemone-timeout-in", &st.Timeout, tx.SystemOneTimeoutLabel(), "1800", 120).
				Disabled(!online).
				OnChange(func() { st.ErrText = "" })
		})
		kit.SettingsRule(c, p)
		s.renderSystemOneTokenRow(c, p, tx, target, sys.HasToken, online)
		kit.SettingsRule(c, p)
		ui.Column(c.Key("systemone-actions")).FillWidth().Padding(9, 0, 7, 0).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				kit.SettingsPrimaryButton(c, "systemone-save-btn", p, tx.AiProvidersSaveAction()).
					Disabled(!online).
					OnClick(func() { s.saveSystemOneConfig(target, nil, nil, false) })
				testLabel := tx.AiProvidersTestAction()
				if st.TestBusy {
					testLabel = tx.AiProvidersTestingAction()
				}
				kit.SettingsButton(c, "systemone-test-btn", p, testLabel).
					Disabled(st.TestBusy || !online).
					OnClick(func() { s.testSystemOneAsync(target, tx) })
				if st.TestHasRun && st.TestMsg != "" && !st.TestBusy {
					col := p.Danger
					if st.TestOK {
						col = p.Accent
					}
					ui.Text(c, st.TestMsg).FontSize(11.5).TextColor(col).Selectable()
				}
			})
			if st.ErrText != "" {
				ui.Text(c, st.ErrText).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})
	})
	kit.SettingsFootnote(c, p, tx.SystemOneFootnote())
}

func (s *Controller) renderSystemOneTokenRow(c *ui.Context, p kit.Palette, tx locales.Messages, target string, hasToken, online bool) {
	st := &s.AIProviders.SystemOne
	ui.Row(c.Key("systemone-token-row")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Row(c).Grow(1).MinWidth(140).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SystemOneTokenLabel()).FontSize(13).TextColor(p.Text).SingleLine()
			if hasToken {
				ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.12)).Shrink(0).Children(func() {
					ui.Text(c, tx.AiProvidersAPIKeySaved()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			placeholder := "magpie"
			if hasToken {
				placeholder = "••••••••"
			}
			kit.SettingsTextField(c, "systemone-token-in", &st.Token, tx.SystemOneTokenLabel(), placeholder, 180).
				Disabled(!online).
				Password()
			if hasToken {
				kit.SettingsButton(c, "systemone-token-clear", p, tx.AiProvidersAPIKeyClear()).
					Disabled(!online).
					OnClick(func() {
						empty := ""
						s.saveSystemOneConfig(target, nil, &empty, true)
					})
			}
		})
	})
}
