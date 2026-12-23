package settings

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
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
	s.host.InvalidateAllWindows()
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
	s.host.InvalidateAllWindows()
}

func (s *Controller) closeAIProviderEditor() {
	st := &s.AIProviders
	st.AddingNew = false
	st.SelectedID = ""
	st.ValidationErr = ""
	st.Draft = AIProviderDraft{}
	st.Probe = AIProviderProbeState{}
	s.host.InvalidateAllWindows()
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
		s.host.InvalidateAllWindows()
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
	s.host.InvalidateAllWindows()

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
	s.host.InvalidateAllWindows()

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

func (s *Controller) aiProvidersSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	if s.AIProviders.TargetID != target {
		s.AIProviders.ClearTransient()
		s.AIProviders.TargetID = target
	}
	nc, _ := s.host.NodeConfigFor(target)
	online := s.host.HasControlBackendFor(target)

	kit.SettingsHeadingRow(c, p, tx.AiProvidersListHeading(), func() {
		ui.Box(c).Grow(1)
		kit.SettingsHeaderActionButton(c, "ai-providers-add-btn", p, tx.AiProvidersAddAction()).
			Disabled(!online).
			OnClick(func() {
				s.startAddAIProvider(target)
			})
	}, true)

	kit.SettingsCard(c, card, func() {
		if len(nc.AI.Providers) == 0 {
			ui.Column(c.Key("ai-providers-empty")).FillWidth().Padding(10, 0).Gap(4).Children(func() {
				ui.Text(c, tx.AiProvidersEmptyHint()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			return
		}
		for i, prov := range nc.AI.Providers {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			isDefault := nc.AI.DefaultProviderID == prov.ID
			s.renderAIProviderListRow(c, p, tx, target, prov, isDefault, online)
		}
	})

	if s.AIProviders.AddingNew || s.AIProviders.SelectedID != "" {
		kit.SettingsCardGap(c)
		s.renderAIProviderEditorCard(c, p, tx, card, target, online)
	}
}

func (s *Controller) renderAIProviderListRow(c *ui.Context, p kit.Palette, tx locales.Messages, target string, prov kongproto.AIProviderConfig, isDefault, online bool) {
	editing := !s.AIProviders.AddingNew && s.AIProviders.SelectedID == prov.ID
	ui.Row(c.Key("ai-provider-row-"+prov.ID)).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(3).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, prov.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				kit.SettingsTagBadge(c, p, tx.AiProvidersProtocolOpenAI())
				if isDefault {
					ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.14)).Shrink(0).Children(func() {
						ui.Text(c, tx.AiProvidersDefaultBadge()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
					})
				}
				if !prov.Enabled {
					ui.Box(c).Padding(1, 6).Radius(5).Background(p.SurfaceSubtle).Shrink(0).Children(func() {
						ui.Text(c, tx.AiProvidersDisabledBadge()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
					})
				}
				if prov.HasAPIKey {
					kit.SettingsTagBadge(c, p, tx.AiProvidersAPIKeySaved())
				}
			})
			detail := prov.BaseURL
			if prov.DefaultModel != "" {
				detail += " · " + prov.DefaultModel
			}
			ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if !isDefault {
				kit.SettingsButton(c, "ai-prov-def-"+prov.ID, p, tx.AiProvidersSetDefaultAction()).
					Disabled(!online || !prov.Enabled).
					OnClick(func() { s.setDefaultAIProvider(target, prov.ID) })
			}
			editLbl := tx.AiProvidersEditAction()
			if editing {
				editLbl = tx.AiProvidersCloseAction()
			}
			kit.SettingsButton(c, "ai-prov-edit-"+prov.ID, p, editLbl).
				OnClick(func() {
					if editing {
						s.closeAIProviderEditor()
					} else {
						s.startEditAIProvider(target, prov)
					}
				})
			kit.SettingsDangerButton(c, "ai-prov-del-"+prov.ID, p, tx.AiProvidersDeleteAction()).
				Disabled(!online).
				OnClick(func() { s.deleteAIProvider(target, prov.ID) })
		})
	})
}

func (s *Controller) renderAIProviderEditorCard(c *ui.Context, p kit.Palette, tx locales.Messages, card ui.Color, target string, online bool) {
	st := &s.AIProviders
	heading := tx.AiProvidersEditorEditHeading()
	if st.AddingNew {
		heading = tx.AiProvidersEditorNewHeading()
	}
	kit.SettingsHeading(c, p, heading)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.AiProvidersNameLabel(), "", func() {
			kit.SettingsTextField(c, "ai-prov-edit-name", &st.Draft.Name, tx.AiProvidersNameLabel(), tx.AiProvidersNamePlaceholder(), 240).
				OnChange(func() { st.ValidationErr = "" })
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AiProvidersProtocolLabel(), "", func() {
			kit.SettingsSelect(c.Key("ai-prov-edit-proto"), &st.Draft.Protocol, []kit.SelectOption{
				{Value: kongproto.AIProtocolOpenAICompatible, Label: tx.AiProvidersProtocolOpenAI()},
			}).Label(tx.AiProvidersProtocolLabel()).MinWidth(200)
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AiProvidersEnabledLabel(), "", func() {
			kit.SettingsSwitchKeyed(c.Key("ai-prov-edit-enabled"), &st.Draft.Enabled).Label(tx.AiProvidersEnabledLabel())
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AiProvidersBaseURLLabel(), "", func() {
			kit.SettingsTextField(c, "ai-prov-edit-baseurl", &st.Draft.BaseURL, tx.AiProvidersBaseURLLabel(), kongproto.DefaultTranslateBaseURL, 260).
				OnChange(func() {
					st.ValidationErr = ""
					st.Probe.Models = nil
					st.Probe.ModelsErr = ""
				})
		})
		kit.SettingsRule(c, p)
		s.renderAIProviderEditorModelRow(c, p, tx, target, online)
		kit.SettingsRule(c, p)
		s.renderAIProviderEditorBackgroundModelRow(c, p, tx)
		kit.SettingsRule(c, p)
		s.renderAIProviderEditorKeyRow(c, p, tx)
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AiProvidersAllowMeshBorrowLabel(), "", func() {
			kit.SettingsSwitchKeyed(c.Key("ai-prov-edit-borrow"), &st.Draft.AllowMeshBorrow).Label(tx.AiProvidersAllowMeshBorrowLabel())
		})
		kit.SettingsRule(c, p)
		s.renderAIProviderEditorActions(c, p, tx, target, online)
	})
}

func (s *Controller) renderAIProviderEditorModelRow(c *ui.Context, p kit.Palette, tx locales.Messages, target string, online bool) {
	st := &s.AIProviders
	ui.Column(c.Key("ai-prov-edit-model-sec")).FillWidth().Padding(9, 0).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Text(c, tx.AiProvidersModelLabel()).FontSize(kit.FontBody).TextColor(p.Text).Grow(1).MinWidth(140)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				kit.SettingsTextField(c, "ai-prov-edit-model", &st.Draft.DefaultModel, tx.AiProvidersModelLabel(), tx.AiProvidersModelPlaceholder(), 200)
				if len(st.Probe.Models) > 0 {
					opts := []kit.SelectOption{{Value: "", Label: tx.AiProvidersModelPlaceholder()}}
					inList := st.Draft.DefaultModel == ""
					for _, m := range st.Probe.Models {
						opts = append(opts, kit.SelectOption{Value: m, Label: m})
						if m == st.Draft.DefaultModel {
							inList = true
						}
					}
					if !inList && st.Draft.DefaultModel != "" {
						opts = append(opts, kit.SelectOption{Value: st.Draft.DefaultModel, Label: st.Draft.DefaultModel})
					}
					selVal := st.Draft.DefaultModel
					kit.SettingsSelect(c.Key("ai-prov-edit-model-sel"), &selVal, opts).
						Label(tx.AiProvidersModelLabel()).
						OnChange(func() { st.Draft.DefaultModel = selVal })
				}
				kit.SettingsButton(c, "ai-prov-fetch-models", p, tx.AiProvidersRefreshModelsAction()).
					Disabled(st.Probe.ModelsLoading || !online || strings.TrimSpace(st.Draft.BaseURL) == "").
					OnClick(func() { s.fetchAIProviderModelsAsync(target) })
			})
		})
		if st.Probe.ModelsErr != "" {
			ui.Text(c, st.Probe.ModelsErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		}
	})
}

// renderAIProviderEditorBackgroundModelRow edits the model small background
// tasks use. It picks from the models fetched for the default model.
func (s *Controller) renderAIProviderEditorBackgroundModelRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &s.AIProviders
	ui.Column(c.Key("ai-prov-edit-bg-model-sec")).FillWidth().Padding(9, 0).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Text(c, tx.AiProvidersBackgroundModelLabel()).FontSize(kit.FontBody).TextColor(p.Text).Grow(1).MinWidth(140)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				kit.SettingsTextField(c, "ai-prov-edit-bg-model", &st.Draft.BackgroundModel, tx.AiProvidersBackgroundModelLabel(), tx.AiProvidersBackgroundModelPlaceholder(), 200)
				if len(st.Probe.Models) > 0 {
					opts := []kit.SelectOption{{Value: "", Label: tx.AiProvidersBackgroundModelPlaceholder()}}
					inList := st.Draft.BackgroundModel == ""
					for _, m := range st.Probe.Models {
						opts = append(opts, kit.SelectOption{Value: m, Label: m})
						if m == st.Draft.BackgroundModel {
							inList = true
						}
					}
					if !inList && st.Draft.BackgroundModel != "" {
						opts = append(opts, kit.SelectOption{Value: st.Draft.BackgroundModel, Label: st.Draft.BackgroundModel})
					}
					selVal := st.Draft.BackgroundModel
					kit.SettingsSelect(c.Key("ai-prov-edit-bg-model-sel"), &selVal, opts).
						Label(tx.AiProvidersBackgroundModelLabel()).
						OnChange(func() { st.Draft.BackgroundModel = selVal })
				}
			})
		})
		ui.Text(c, tx.AiProvidersBackgroundModelDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
	})
}

func (s *Controller) renderAIProviderEditorKeyRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &s.AIProviders
	ui.Row(c.Key("ai-prov-edit-key-row")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Row(c).Grow(1).MinWidth(140).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.AiProvidersAPIKeyLabel()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine()
			if st.Draft.HasAPIKey && !st.Draft.ClearAPIKey {
				ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.12)).Shrink(0).Children(func() {
					ui.Text(c, tx.AiProvidersAPIKeySaved()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
				})
			}
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			placeholder := "sk-..."
			if st.Draft.HasAPIKey && !st.Draft.ClearAPIKey {
				placeholder = "••••••••"
			}
			kit.SettingsTextField(c, "ai-prov-edit-apikey", &st.Draft.APIKey, tx.AiProvidersAPIKeyLabel(), placeholder, 200).
				Password().
				OnChange(func() {
					if strings.TrimSpace(st.Draft.APIKey) != "" {
						st.Draft.ClearAPIKey = false
					}
				})
			if st.Draft.HasAPIKey && !st.Draft.ClearAPIKey {
				kit.SettingsButton(c, "ai-prov-edit-key-clear", p, tx.AiProvidersAPIKeyClear()).
					OnClick(func() {
						st.Draft.ClearAPIKey = true
						st.Draft.APIKey = ""
						s.host.InvalidateAllWindows()
					})
			}
		})
	})
}

func (s *Controller) renderAIProviderEditorActions(c *ui.Context, p kit.Palette, tx locales.Messages, target string, online bool) {
	st := &s.AIProviders
	ui.Column(c.Key("ai-prov-edit-actions")).FillWidth().Padding(9, 0, 7, 0).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			kit.SettingsPrimaryButton(c, "ai-prov-edit-save", p, tx.AiProvidersSaveAction()).
				Disabled(!online).
				OnClick(func() { s.saveAIProviderDraft(target, tx) })
			testLabel := tx.AiProvidersTestAction()
			if st.Probe.TestBusy {
				testLabel = tx.AiProvidersTestingAction()
			}
			kit.SettingsButton(c, "ai-prov-edit-test", p, testLabel).
				Disabled(st.Probe.TestBusy || !online || strings.TrimSpace(st.Draft.BaseURL) == "").
				OnClick(func() { s.testAIProviderAsync(target, tx) })
			kit.SettingsButton(c, "ai-prov-edit-cancel", p, tx.AiProvidersCancelAction()).
				OnClick(func() { s.closeAIProviderEditor() })
			if st.Probe.TestMsg != "" && !st.Probe.TestBusy {
				col := p.Danger
				if st.Probe.TestOK {
					col = p.Accent
				}
				ui.Text(c, st.Probe.TestMsg).FontSize(kit.FontLabel).TextColor(col).Selectable()
			}
		})
		if st.ValidationErr != "" {
			ui.Text(c, st.ValidationErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		}
	})
}
