package settings

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type AIProviderDraft struct {
	ID              string
	Name            string
	Protocol        string
	BaseURL         string
	DefaultModel    string
	BackgroundModel string
	APIKey          string
	Enabled         bool
	AllowMeshBorrow bool
	HasAPIKey       bool
	ClearAPIKey     bool
}

type AIProviderProbeState struct {
	TargetID      string
	ProviderID    string
	Models        []string
	ModelsLoading bool
	ModelsErr     string
	TestBusy      bool
	TestOK        bool
	TestMsg       string
}

type AIProvidersUIState struct {
	TargetID      string
	SelectedID    string
	AddingNew     bool
	ValidationErr string
	Draft         AIProviderDraft
	Probe         AIProviderProbeState
	SystemOne     SystemOneUIState
}

func (st *AIProvidersUIState) ClearTransient() {
	if st == nil {
		return
	}
	st.SelectedID = ""
	st.AddingNew = false
	st.ValidationErr = ""
	st.Draft = AIProviderDraft{}
	st.Probe = AIProviderProbeState{}
	st.SystemOne.Token = ""
	st.SystemOne.ErrText = ""
	st.SystemOne.TestMsg = ""
	st.SystemOne.TestOK = false
	st.SystemOne.TestHasRun = false
	st.SystemOne.TestBusy = false
}

func aiProvidersSummaryText(tx locales.Messages, nc kongproto.NodeConfig) string {
	enabledCount := 0
	for _, p := range nc.AI.Providers {
		if p.Enabled {
			enabledCount++
		}
	}
	if len(nc.AI.Providers) == 0 || enabledCount == 0 {
		return tx.AiProvidersSummaryEmpty()
	}
	if def, ok := kongproto.ResolveAIProvider(nc.AI, kongproto.TranslationProviderDefault); ok && def.Enabled {
		return tx.AiProvidersSummaryDefaultFmt(enabledCount, def.Name)
	}
	return tx.AiProvidersSummaryCountFmt(enabledCount)
}

func (s *Controller) startAddAIProvider(target string) {
	st := &s.AIProviders
	st.TargetID = target
	st.SelectedID = ""
	st.AddingNew = true
	st.ValidationErr = ""
	st.Draft = AIProviderDraft{
		Protocol:        kongproto.AIProtocolOpenAICompatible,
		Enabled:         true,
		AllowMeshBorrow: true,
	}
	st.Probe = AIProviderProbeState{TargetID: target}
}

func (s *Controller) startEditAIProvider(target string, p kongproto.AIProviderConfig) {
	st := &s.AIProviders
	st.TargetID = target
	st.AddingNew = false
	st.SelectedID = p.ID
	st.ValidationErr = ""
	st.Draft = AIProviderDraft{
		ID:              p.ID,
		Name:            p.Name,
		Protocol:        firstNonEmptySettings(p.Protocol, kongproto.AIProtocolOpenAICompatible),
		BaseURL:         p.BaseURL,
		DefaultModel:    p.DefaultModel,
		BackgroundModel: p.BackgroundModel,
		Enabled:         p.Enabled,
		AllowMeshBorrow: p.AllowMeshBorrow,
		HasAPIKey:       p.HasAPIKey,
	}
	st.Probe = AIProviderProbeState{TargetID: target, ProviderID: p.ID}
}

func (s *Controller) closeAIProviderEditor() {
	st := &s.AIProviders
	st.AddingNew = false
	st.SelectedID = ""
	st.ValidationErr = ""
	st.Draft = AIProviderDraft{}
	st.Probe = AIProviderProbeState{}
}

func firstNonEmptySettings(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func generateAIProviderID(name string, existing []kongproto.AIProviderConfig) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if (unicode.IsSpace(r) || r == '-' || r == '_') && !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 20 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "provider"
	}
	used := make(map[string]bool, len(existing)+1)
	used[kongproto.TranslationProviderDefault] = true
	for _, p := range existing {
		used[strings.TrimSpace(p.ID)] = true
	}
	if !used[slug] {
		return slug
	}
	var rnd [2]byte
	_, _ = rand.Read(rnd[:])
	candidate := slug + "-" + hex.EncodeToString(rnd[:])
	if !used[candidate] {
		return candidate
	}
	for i := 2; ; i++ {
		alt := slug + "-" + string(rune('a'+(i%26)))
		if !used[alt] {
			return alt
		}
	}
}

func (s *Controller) saveAIProviderDraft(target string, tx locales.Messages) {
	st := &s.AIProviders
	name := strings.TrimSpace(st.Draft.Name)
	baseURL := strings.TrimSpace(st.Draft.BaseURL)
	if name == "" || baseURL == "" {
		st.ValidationErr = tx.AiProvidersValidationRequired()
		return
	}
	proto := firstNonEmptySettings(st.Draft.Protocol, kongproto.AIProtocolOpenAICompatible)
	defModel := strings.TrimSpace(st.Draft.DefaultModel)
	bgModel := strings.TrimSpace(st.Draft.BackgroundModel)
	enabled := st.Draft.Enabled
	allowBorrow := st.Draft.AllowMeshBorrow
	rawKey := strings.TrimSpace(st.Draft.APIKey)
	clearKey := st.Draft.ClearAPIKey
	editingID := strings.TrimSpace(st.Draft.ID)
	wasAdding := st.AddingNew || editingID == ""

	var createdID string
	s.host.MutateNodeConfigWithCallback(target, func(nc *kongproto.NodeConfig) {
		id := editingID
		if wasAdding {
			id = generateAIProviderID(name, nc.AI.Providers)
			createdID = id
		}
		entry := kongproto.AIProviderConfig{
			ID:              id,
			Name:            name,
			Protocol:        proto,
			Enabled:         enabled,
			BaseURL:         baseURL,
			DefaultModel:    defModel,
			BackgroundModel: bgModel,
			AllowMeshBorrow: allowBorrow,
			HasAPIKey:       st.Draft.HasAPIKey && !clearKey,
			APIKey:          rawKey,
			ClearAPIKey:     clearKey,
		}
		replaced := false
		for i := range nc.AI.Providers {
			if nc.AI.Providers[i].ID == id {
				nc.AI.Providers[i] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			nc.AI.Providers = append(nc.AI.Providers, entry)
		}
		if nc.AI.DefaultProviderID == "" && entry.Enabled {
			nc.AI.DefaultProviderID = entry.ID
		}
	}, func(out kongproto.NodeConfig, err error) {
		if err != nil {
			st.ValidationErr = err.Error()
			s.host.InvalidateAllWindows()
			return
		}
		st.ValidationErr = ""
		st.AddingNew = false
		targetID := editingID
		if wasAdding {
			targetID = createdID
		}
		if p, ok := kongproto.ResolveAIProvider(out.AI, targetID); ok {
			st.SelectedID = p.ID
			st.Draft.ID = p.ID
			st.Draft.Name = p.Name
			st.Draft.Protocol = p.Protocol
			st.Draft.BaseURL = p.BaseURL
			st.Draft.DefaultModel = p.DefaultModel
			st.Draft.BackgroundModel = p.BackgroundModel
			st.Draft.Enabled = p.Enabled
			st.Draft.AllowMeshBorrow = p.AllowMeshBorrow
			st.Draft.HasAPIKey = p.HasAPIKey
			st.Draft.APIKey = ""
			st.Draft.ClearAPIKey = false
			st.Probe.ProviderID = p.ID
		}
		s.host.InvalidateAllWindows()
	})
}

func (s *Controller) deleteAIProvider(target, id string) {
	st := &s.AIProviders
	s.host.MutateNodeConfigWithCallback(target, func(nc *kongproto.NodeConfig) {
		nc.AI.Providers = slices.DeleteFunc(nc.AI.Providers, func(p kongproto.AIProviderConfig) bool {
			return p.ID == id
		})
		if nc.AI.DefaultProviderID == id {
			nc.AI.DefaultProviderID = ""
		}
	}, func(_ kongproto.NodeConfig, err error) {
		if err != nil {
			st.ValidationErr = err.Error()
		} else if st.SelectedID == id {
			st.SelectedID = ""
			st.AddingNew = false
			st.Draft = AIProviderDraft{}
			st.Probe = AIProviderProbeState{TargetID: target}
		}
		s.host.InvalidateAllWindows()
	})
}

func (s *Controller) setDefaultAIProvider(target, id string) {
	s.host.MutateNodeConfigWithCallback(target, func(nc *kongproto.NodeConfig) {
		nc.AI.DefaultProviderID = id
	}, func(_ kongproto.NodeConfig, _ error) {
		s.host.InvalidateAllWindows()
	})
}

func (s *Controller) fetchAIProviderModelsAsync(target string) {
	st := &s.AIProviders
	if st.Probe.ModelsLoading {
		return
	}
	st.Probe.TargetID = target
	st.Probe.ModelsLoading = true
	st.Probe.ModelsErr = ""
	in := kongrpc.AIProviderModelsInput{
		ProviderID: strings.TrimSpace(st.Draft.ID),
		Protocol:   firstNonEmptySettings(st.Draft.Protocol, kongproto.AIProtocolOpenAICompatible),
		BaseURL:    strings.TrimSpace(st.Draft.BaseURL),
		APIKey:     strings.TrimSpace(st.Draft.APIKey),
	}
	go func() {
		ctx := context.Background()
		var out kongrpc.AIProviderModelsOutput
		err := s.host.CallServerNode(ctx, target, "ai.provider.models", in, &out)
		s.host.PostHubUIUpdate(func() {
			st.Probe.ModelsLoading = false
			if err != nil {
				st.Probe.ModelsErr = err.Error()
			} else {
				st.Probe.Models = append([]string(nil), out.Models...)
				st.Probe.ModelsErr = ""
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) testAIProviderAsync(target string, tx locales.Messages) {
	st := &s.AIProviders
	if st.Probe.TestBusy {
		return
	}
	st.Probe.TargetID = target
	st.Probe.TestBusy = true
	st.Probe.TestOK = false
	st.Probe.TestMsg = ""
	in := kongrpc.AIProviderTestInput{
		ProviderID: strings.TrimSpace(st.Draft.ID),
		Protocol:   firstNonEmptySettings(st.Draft.Protocol, kongproto.AIProtocolOpenAICompatible),
		BaseURL:    strings.TrimSpace(st.Draft.BaseURL),
		Model:      strings.TrimSpace(st.Draft.DefaultModel),
		APIKey:     strings.TrimSpace(st.Draft.APIKey),
	}
	go func() {
		ctx := context.Background()
		var out kongrpc.AIProviderTestOutput
		err := s.host.CallServerNode(ctx, target, "ai.provider.test", in, &out)
		s.host.PostHubUIUpdate(func() {
			st.Probe.TestBusy = false
			if err != nil {
				st.Probe.TestOK = false
				st.Probe.TestMsg = err.Error()
			} else if !out.OK {
				st.Probe.TestOK = false
				st.Probe.TestMsg = out.Error
			} else {
				st.Probe.TestOK = true
				if len(out.Models) > 0 {
					st.Probe.Models = append([]string(nil), out.Models...)
					st.Probe.ModelsErr = ""
				}
				modelLabel := firstNonEmptySettings(out.Model, st.Draft.DefaultModel, "ok")
				st.Probe.TestMsg = tx.AiProvidersTestOKFmt(modelLabel, int(out.LatencyMs))
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *page) aiProvidersSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	st := &s.AIProviders
	live.Sync(func() {
		if st.TargetID != s.target {
			st.ClearTransient()
			st.TargetID = s.target
		}
	})
	online := live.Of(func() bool { return s.host.HasControlBackendFor(s.target) })
	ai := live.Memo(func() kongproto.NodeAIConfig { return s.nodeConfig().AI })

	kit.SettingsHeadingRow(p, tx.AiProvidersListHeading(), func() {
		ui.Box().Style(style.Grow(1))
		kit.SettingsHeaderActionButton("ai-providers-add-btn", p, tx.AiProvidersAddAction()).
			Disabled(func() bool { return !online() }).OnClick(func() { s.startAddAIProvider(s.target) })
	}, true)
	kit.SettingsCard(card, func() {
		ruled(p, func() []kongproto.AIProviderConfig { return ai().Providers }, func(prov kongproto.AIProviderConfig) string { return prov.ID }, func(id string, prov func() kongproto.AIProviderConfig) {
			live.From(func() aiProviderLine {
				return aiProviderLine{prov(), ai().DefaultProviderID == id, !st.AddingNew && st.SelectedID == id, online()}
			}, func(l aiProviderLine) { s.aiProviderRow(p, l) })
		})
		ui.Show(func() bool { return len(ai().Providers) == 0 }, func() {
			ui.Text(tx.AiProvidersEmptyHint()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.Padding(10, 0))
		})
	})
	live.Show(func() bool { return st.AddingNew || st.SelectedID != "" }, func() {
		kit.SettingsCardGap()
		live.From(func() bool { return st.AddingNew }, func(adding bool) {
			heading := tx.AiProvidersEditorEditHeading()
			if adding {
				heading = tx.AiProvidersEditorNewHeading()
			}
			kit.SettingsHeading(p, heading)
		})
		kit.SettingsCard(card, func() { s.aiProviderEditor(p, online) })
	})
}

// aiProviderLine is a model service in the list.
type aiProviderLine struct {
	kongproto.AIProviderConfig
	usual, editing, online bool
}

func (s *page) aiProviderRow(p kit.Palette, l aiProviderLine) {
	tx := s.host.Tx()
	ui.Row().Key("ai-provider-row-"+l.ID).Style(style.Width(style.Fill), style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(9, 0), style.Gap(12), style.Wrap(true)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(3)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Text(l.Name).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
				kit.SettingsTagBadge(p, tx.AiProvidersProtocolOpenAI())
				if l.usual {
					accentTag(p, tx.AiProvidersDefaultBadge())
				}
				if !l.Enabled {
					ui.Text(tx.AiProvidersDisabledBadge()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.SingleLine(true),
						style.Padding(1, 6), style.Radius(5), style.Background(p.SurfaceSubtle), style.NoShrink(true))
				}
				if l.HasAPIKey {
					kit.SettingsTagBadge(p, tx.AiProvidersAPIKeySaved())
				}
			})
			detail := l.BaseURL
			if l.DefaultModel != "" {
				detail += " · " + l.DefaultModel
			}
			ui.Text(detail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		})
		ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(func() {
			if !l.usual {
				kit.SettingsButton("ai-prov-def-"+l.ID, p, tx.AiProvidersSetDefaultAction()).Disabled(!l.online || !l.Enabled).
					OnClick(func() { s.setDefaultAIProvider(s.target, l.ID) })
			}
			if l.editing {
				kit.SettingsButton("ai-prov-edit-"+l.ID, p, tx.AiProvidersCloseAction()).OnClick(s.closeAIProviderEditor)
			} else {
				kit.SettingsButton("ai-prov-edit-"+l.ID, p, tx.AiProvidersEditAction()).OnClick(func() { s.startEditAIProvider(s.target, l.AIProviderConfig) })
			}
			kit.SettingsDangerButton("ai-prov-del-"+l.ID, p, tx.AiProvidersDeleteAction()).Disabled(!l.online).
				OnClick(func() { s.deleteAIProvider(s.target, l.ID) })
		})
	})
}

func (s *page) aiProviderEditor(p kit.Palette, online func() bool) {
	tx := s.host.Tx()
	st := &s.AIProviders
	draft := &st.Draft
	switched := func(key, label string, value *bool) {
		kit.SettingsRow(p, label, "", func() { kit.SettingsSwitch(live.Field(func() *bool { return value })).Key(key).Label(label) })
	}
	kit.SettingsRow(p, tx.AiProvidersNameLabel(), "", func() {
		kit.SettingsTextField("ai-prov-edit-name", live.Field(func() *string { return &draft.Name }), tx.AiProvidersNameLabel(), tx.AiProvidersNamePlaceholder(), 240).
			OnChange(func() { st.ValidationErr = "" })
	})
	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.AiProvidersProtocolLabel(), "", func() {
		kit.SettingsSelect(live.Field(func() *string { return &draft.Protocol }), func() []kit.SelectOption {
			return []kit.SelectOption{{Value: kongproto.AIProtocolOpenAICompatible, Label: tx.AiProvidersProtocolOpenAI()}}
		}).Key("ai-prov-edit-proto").Label(tx.AiProvidersProtocolLabel()).Style(style.MinWidth(200))
	})
	kit.SettingsRule(p)
	switched("ai-prov-edit-enabled", tx.AiProvidersEnabledLabel(), &draft.Enabled)
	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.AiProvidersBaseURLLabel(), "", func() {
		kit.SettingsTextField("ai-prov-edit-baseurl", live.Field(func() *string { return &draft.BaseURL }), tx.AiProvidersBaseURLLabel(), kongproto.DefaultTranslateBaseURL, 260).
			OnChange(func() { st.ValidationErr, st.Probe.Models, st.Probe.ModelsErr = "", nil, "" })
	})
	kit.SettingsRule(p)
	noAddress := func() bool { return !online() || strings.TrimSpace(draft.BaseURL) == "" }
	s.aiModelRow(p, "ai-prov-edit-model", tx.AiProvidersModelLabel(), tx.AiProvidersModelPlaceholder(), &draft.DefaultModel, func() {
		kit.SettingsButton("ai-prov-fetch-models", p, tx.AiProvidersRefreshModelsAction()).
			Disabled(live.Of(func() bool { return st.Probe.ModelsLoading || noAddress() })).OnClick(func() { s.fetchAIProviderModelsAsync(s.target) })
	}, func() {
		live.Show(func() bool { return st.Probe.ModelsErr != "" }, func() {
			ui.Text(live.Of(func() string { return st.Probe.ModelsErr })).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger)).Selectable()
		})
	})
	kit.SettingsRule(p)
	// Small background tasks use this one. It is picked from the same models.
	s.aiModelRow(p, "ai-prov-edit-bg-model", tx.AiProvidersBackgroundModelLabel(), tx.AiProvidersBackgroundModelPlaceholder(), &draft.BackgroundModel, nil, func() {
		ui.Text(tx.AiProvidersBackgroundModelDesc()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
	})
	kit.SettingsRule(p)
	secretRow{
		key: "ai-prov-edit-apikey", label: tx.AiProvidersAPIKeyLabel(), hint: "sk-...", width: 200, value: &draft.APIKey,
		kept: func() bool { return draft.HasAPIKey && !draft.ClearAPIKey }, off: never,
		changed: func() {
			if strings.TrimSpace(draft.APIKey) != "" {
				draft.ClearAPIKey = false
			}
		},
		clear: func() { draft.ClearAPIKey, draft.APIKey = true, "" },
	}.show(p, tx)
	kit.SettingsRule(p)
	switched("ai-prov-edit-borrow", tx.AiProvidersAllowMeshBorrowLabel(), &draft.AllowMeshBorrow)
	kit.SettingsRule(p)
	serviceActions{
		key: "ai-prov-edit", off: func() bool { return !online() }, noTest: noAddress,
		testing: func() bool { return st.Probe.TestBusy }, said: func() (string, bool) { return st.Probe.TestMsg, st.Probe.TestOK },
		problem: func() string { return st.ValidationErr },
		save:    func() { s.saveAIProviderDraft(s.target, tx) },
		test:    func() { s.testAIProviderAsync(s.target, tx) },
		cancel:  s.closeAIProviderEditor,
	}.show(p, tx)
}

// aiModelRow is a model to type, or to pick once the service said which it has.
// beside goes after the field, and below under it.
func (s *page) aiModelRow(p kit.Palette, key, label, hint string, model *string, beside, below func()) {
	models := func() []string { return s.AIProviders.Probe.Models }
	ui.Column().Key(key+"-sec").Style(style.Width(style.Fill), style.Padding(9, 0), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Justify(style.SpaceBetween), style.Wrap(true)).Children(func() {
			ui.Text(label).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.Grow(1), style.MinWidth(140))
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				kit.SettingsTextField(key, live.Field(func() *string { return model }), label, hint, 200)
				live.Show(func() bool { return len(models()) > 0 }, func() {
					kit.SettingsSelect(live.Field(func() *string { return model }), func() []kit.SelectOption {
						names := append([]string{""}, models()...)
						if !slices.Contains(names, *model) {
							names = append(names, *model)
						}
						options := make([]kit.SelectOption, len(names))
						for i, name := range names {
							options[i] = kit.SelectOption{Value: name, Label: name}
						}
						options[0].Label = hint
						return options
					}).Key(key + "-sel").Label(label)
				})
				if beside != nil {
					beside()
				}
			})
		})
		below()
	})
}

func accentTag(p kit.Palette, label string) {
	ui.Text(label).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(p.Accent), style.SingleLine(true),
		style.Padding(1, 6), style.Radius(5), style.Background(p.Accent.Alpha(.13)), style.NoShrink(true))
}

// secretRow is a key that a computer keeps without showing it. The field takes
// another one.
type secretRow struct {
	key, label, hint string
	width            float32
	value            *string
	kept, off        func() bool
	changed, clear   func()
}

func (r secretRow) show(p kit.Palette, tx locales.Messages) {
	kept, off := live.Of(r.kept), live.Of(r.off)
	ui.Row().Key(r.key+"-row").Style(style.Width(style.Fill), style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(9, 0), style.Gap(12), style.Wrap(true)).Children(func() {
		ui.Row().Style(style.Grow(1), style.MinWidth(140), style.Gap(6)).Children(func() {
			ui.Text(r.label).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true))
			ui.Show(kept, func() { accentTag(p, tx.AiProvidersAPIKeySaved()) })
		})
		ui.Row().Style(style.Gap(6)).Children(func() {
			field := kit.SettingsTextField(r.key, live.Field(func() *string { return r.value }), r.label, r.hint, r.width).Password(true).Placeholder(func() string {
				if kept() {
					return "••••••••"
				}
				return r.hint
			})
			if r.changed != nil {
				field.OnChange(r.changed)
			}
			field.Disabled(off)
			ui.Show(kept, func() {
				kit.SettingsButton(r.key+"-clear", p, tx.AiProvidersAPIKeyClear()).Disabled(off).OnClick(r.clear)
			})
		})
	})
}

// serviceActions end the form of a service: it is saved or tried, and what came
// of that is said beside the buttons.
type serviceActions struct {
	key                  string
	off, noTest, testing func() bool
	said                 func() (text string, ok bool)
	problem              func() string
	save, test, cancel   func()
}

func (a serviceActions) show(p kit.Palette, tx locales.Messages) {
	testing := live.Of(a.testing)
	ui.Column().Key(a.key+"-actions").Style(style.Width(style.Fill), style.Padding(9, 0, 7, 0), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true)).Children(func() {
			kit.SettingsPrimaryButton(a.key+"-save", p, tx.AiProvidersSaveAction()).Disabled(live.Of(a.off)).OnClick(a.save)
			kit.SettingsButton(a.key+"-test", p, func() string {
				if testing() {
					return tx.AiProvidersTestingAction()
				}
				return tx.AiProvidersTestAction()
			}).Disabled(live.Of(func() bool { return testing() || a.noTest() })).OnClick(a.test)
			if a.cancel != nil {
				kit.SettingsButton(a.key+"-cancel", p, tx.AiProvidersCancelAction()).OnClick(a.cancel)
			}
			text, ok := live.Two(a.said)
			ui.Show(func() bool { return text() != "" && !testing() }, func() {
				ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.When(ok, style.TextColor(p.Accent))).Selectable()
			})
		})
		problem := live.Of(a.problem)
		ui.Show(func() bool { return problem() != "" }, func() {
			ui.Text(problem).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger)).Selectable()
		})
	})
}
