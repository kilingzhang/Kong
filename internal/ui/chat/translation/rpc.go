package translation

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// CommitNodeConfig mutates and persists target node's translation backend
// configuration via config.node.set.
func (c *Controller) CommitNodeConfig(target string, mutate func(*kongproto.NodeTranslationServiceConfig)) {
	if c == nil || c.host == nil || mutate == nil {
		return
	}
	c.host.MutateNodeConfigAsync(target, func(nc *kongproto.NodeConfig) {
		mutate(&nc.Translation)
	}, nil, false, func(kongproto.NodeConfig, error) {
		c.host.InvalidateAllWindows()
		c.host.InvalidateSettingsViews()
	})
}

// CommitPluginConfig mutates one device's Phrase Translate presentation
// settings and marks them explicitly configured so legacy MeshProfile
// adoption never overwrites a later choice.
func (c *Controller) CommitPluginConfig(target string, mutate func(*kongproto.NodeTranslationServiceConfig)) {
	if c == nil || c.host == nil || mutate == nil {
		return
	}
	c.host.MutateNodeConfigAsync(target, func(nc *kongproto.NodeConfig) {
		mutate(&nc.Translation)
		nc.Translation.Plugin.Configured = true
	}, nil, false, func(kongproto.NodeConfig, error) {
		c.host.InvalidateAllWindows()
		c.host.InvalidateSettingsViews()
	})
}

// LoadAPIKeyAsync refreshes the redacted HasAPIKey badge from the selected node's NodeConfig.
func (c *Controller) LoadAPIKeyAsync() {
	if c == nil || c.host == nil {
		return
	}
	target := c.host.EffectiveSettingsTarget()
	if nc, ok := c.host.NodeConfigFor(target); ok {
		c.Mu.Lock()
		c.HasAPIKey = nc.Translation.HasAPIKey
		c.APIKeyErr = ""
		c.Mu.Unlock()
		return
	}
	c.host.FetchNodeConfigAsync(target, func(nc kongproto.NodeConfig, err error) {
		c.Mu.Lock()
		if err == nil {
			c.HasAPIKey = nc.Translation.HasAPIKey
			c.APIKeyErr = ""
		}
		c.Mu.Unlock()
		c.host.InvalidateSettingsViews()
	})
}

// SaveAPIKeyAsync persists or clears the translation API key inside the selected node's secret store.
func (c *Controller) SaveAPIKeyAsync(raw string) {
	if c == nil || c.host == nil {
		return
	}
	target := c.host.EffectiveSettingsTarget()
	val := strings.TrimSpace(raw)
	c.Mu.Lock()
	base := strings.TrimSpace(c.BaseURLDraft)
	mod := strings.TrimSpace(c.ModelDraft)
	c.Mu.Unlock()

	var keyPtr *string
	clearKey := false
	if val == "" {
		clearKey = true
	} else {
		keyPtr = &val
	}
	c.host.MutateNodeConfigAsync(target, func(nc *kongproto.NodeConfig) {
		if base != "" {
			nc.Translation.BaseURL = base
		}
		if mod != "" {
			nc.Translation.Model = mod
		}
		if !clearKey {
			nc.Translation.Enabled = true
		}
	}, keyPtr, clearKey, func(out kongproto.NodeConfig, err error) {
		c.Mu.Lock()
		if err != nil {
			c.APIKeyErr = err.Error()
		} else {
			c.APIKeyErr = ""
			c.HasAPIKey = out.Translation.HasAPIKey
			c.APIKeyDraft = ""
		}
		c.Mu.Unlock()
		c.host.InvalidateSettingsViews()
	})
}

// RefreshModelsAsync fetches available translation models via plugin.translation.models RPC.
func (c *Controller) RefreshModelsAsync() {
	if c == nil || c.host == nil {
		return
	}
	target := c.host.EffectiveSettingsTarget()
	nc, _ := c.host.NodeConfigFor(target)
	providerID := strings.TrimSpace(nc.Translation.ProviderID)
	c.Mu.Lock()
	if c.TestProbe.ModelsLoading {
		c.Mu.Unlock()
		return
	}
	c.TestProbe.ModelsLoading = true
	c.TestProbe.ModelsErr = ""
	overrideBase := strings.TrimSpace(c.BaseURLDraft)
	overrideKey := strings.TrimSpace(c.APIKeyDraft)
	if providerID != "" {
		overrideBase = ""
		overrideKey = ""
	}
	c.Mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out kongrpc.TranslationModelsOutput
		_, err := c.host.CallNode(ctx, target, "plugin.translation.models", kongrpc.TranslationModelsInput{
			ProviderID: providerID,
			BaseURL:    overrideBase,
			APIKey:     overrideKey,
		}, &out)
		c.PostUIUpdate(func() {
			c.Mu.Lock()
			c.TestProbe.ModelsLoading = false
			if err != nil {
				c.TestProbe.ModelsErr = err.Error()
			} else {
				c.TestProbe.Models = append([]string(nil), out.Models...)
				c.TestProbe.ModelsErr = ""
				if out.AutoResolvedModel != "" {
					c.AutoResolvedBase = overrideBase
					c.AutoResolvedModel = out.AutoResolvedModel
				}
			}
			c.Mu.Unlock()
			c.host.InvalidateAllWindows()
		})
	}()
}

// TestConnectionAsync verifies translation backend connectivity via plugin.translation.test RPC.
func (c *Controller) TestConnectionAsync() {
	if c == nil || c.host == nil {
		return
	}
	target := c.host.EffectiveSettingsTarget()
	nc, _ := c.host.NodeConfigFor(target)
	providerID := strings.TrimSpace(nc.Translation.ProviderID)
	c.Mu.Lock()
	if c.TestProbe.TestBusy {
		c.Mu.Unlock()
		return
	}
	c.TestProbe.TestBusy = true
	c.TestProbe.TestOK = false
	c.TestProbe.TestMsg = ""
	overrideBase := strings.TrimSpace(c.BaseURLDraft)
	overrideModel := strings.TrimSpace(c.ModelDraft)
	overrideKey := strings.TrimSpace(c.APIKeyDraft)
	if providerID != "" {
		overrideBase = ""
		overrideKey = ""
	}
	c.Mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out kongrpc.TranslationTestOutput
		_, err := c.host.CallNode(ctx, target, "plugin.translation.test", kongrpc.TranslationTestInput{
			ProviderID: providerID,
			BaseURL:    overrideBase,
			Model:      overrideModel,
			APIKey:     overrideKey,
		}, &out)
		c.PostUIUpdate(func() {
			c.Mu.Lock()
			c.TestProbe.TestBusy = false
			if err != nil {
				c.TestProbe.TestOK = false
				c.TestProbe.TestMsg = err.Error()
			} else {
				c.TestProbe.TestOK = out.OK
				if out.OK {
					c.TestProbe.TestMsg = out.Model
					if out.Model != "" {
						c.AutoResolvedBase = overrideBase
						c.AutoResolvedModel = out.Model
					}
				} else {
					c.TestProbe.TestMsg = out.Error
				}
			}
			c.Mu.Unlock()
			c.host.InvalidateAllWindows()
		})
	}()
}

// RefreshCacheStatsAsync loads server-side translation cache entry counts.
func (c *Controller) RefreshCacheStatsAsync() {
	if c == nil || c.host == nil {
		return
	}
	target := c.host.EffectiveSettingsTarget()
	c.Mu.Lock()
	st := &c.CacheState
	if st.TargetID != target {
		*st = CacheUIState{TargetID: target}
	}
	if st.Loading || st.Clearing {
		c.Mu.Unlock()
		return
	}
	st.Loading = true
	st.Err = ""
	c.Mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.TranslationCacheStatsOutput
		_, err := c.host.CallNode(ctx, target, "plugin.translation.cache.stats", nil, &out)
		c.PostUIUpdate(func() {
			c.Mu.Lock()
			cur := &c.CacheState
			if cur.TargetID == target {
				cur.Loading = false
				if err != nil {
					cur.Err = err.Error()
				} else {
					cur.Entries = out.Entries
					cur.Loaded = true
					cur.Err = ""
				}
			}
			c.Mu.Unlock()
			c.host.InvalidateSettingsViews()
		})
	}()
}

// ClearCacheAsync clears server-side translation cache entries for the target node.
func (c *Controller) ClearCacheAsync() {
	if c == nil || c.host == nil {
		return
	}
	target := c.host.EffectiveSettingsTarget()
	c.Mu.Lock()
	st := &c.CacheState
	if st.TargetID != target {
		*st = CacheUIState{TargetID: target}
	}
	if st.Clearing {
		c.Mu.Unlock()
		return
	}
	st.Clearing = true
	st.Err = ""
	c.Mu.Unlock()
	c.host.InvalidateSettingsViews()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.TranslationCacheClearOutput
		_, err := c.host.CallNode(ctx, target, "plugin.translation.cache.clear", nil, &out)
		c.PostUIUpdate(func() {
			c.Mu.Lock()
			cur := &c.CacheState
			if cur.TargetID == target {
				cur.Clearing = false
				if err != nil {
					cur.Err = err.Error()
				} else {
					cur.Entries = 0
					cur.Loaded = true
					cur.Err = ""
				}
			}
			c.Mu.Unlock()
			c.host.InvalidateSettingsViews()
		})
	}()
}

// RequestItemTranslation requests on-demand re-translation of one item from its owning server node.
func (c *Controller) RequestItemTranslation(sessionID, _ string, itemID, fallbackText string, force bool) {
	if c == nil || c.host == nil || sessionID == "" || strings.TrimSpace(itemID) == "" {
		return
	}
	ownerSID, rawSessionID := splitServerEntityID(sessionID)
	text := c.host.ItemTextForTranslation(sessionID, itemID)
	if strings.TrimSpace(text) == "" {
		text = strings.TrimSpace(fallbackText)
	}
	if text == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var ov agentproto.TurnItemOverlay
		_, err := c.host.CallNode(ctx, ownerSID, "plugin.translation.retranslate_item", kongrpc.TranslationRetranslateInput{
			SessionID: rawSessionID,
			ItemID:    itemID,
			Text:      text,
			Force:     force,
		}, &ov)
		if err != nil {
			return
		}
		if strings.TrimSpace(ov.Status) == "" && strings.TrimSpace(ov.Translated) == "" && strings.TrimSpace(ov.Error) == "" {
			return
		}
		c.PostUIUpdate(func() {
			cp := ov
			c.host.ApplyDirectItemOverlay(sessionID, itemID, &cp)
		})
	}()
}

// StopItemTranslation drops a transient reply translation locally and cancels server execution.
func (c *Controller) StopItemTranslation(sessionID, itemID string) {
	if c == nil || c.host == nil || strings.TrimSpace(itemID) == "" {
		return
	}
	c.host.DeleteDirectItemOverlay(sessionID, itemID)
	ownerSID, rawSessionID := splitServerEntityID(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.TranslationCancelOutput
		_, _ = c.host.CallNode(ctx, ownerSID, "plugin.translation.cancel_item", kongrpc.TranslationCancelInput{
			SessionID: rawSessionID,
			ItemID:    itemID,
		}, &out)
	}()
}

// ApplyExtensionOverlayEvent reconciles an incoming overlay frame onto a session target.
func (c *Controller) ApplyExtensionOverlayEvent(target SessionOverlayTarget, ev agentproto.SessionEvent) {
	if c == nil || target == nil || ev.Overlay == nil {
		return
	}
	pid := strings.TrimSpace(ev.Overlay.PluginID)
	if pid == "" {
		pid = PluginID
	}
	if ev.Overlay.Kind == "user_translation" {
		sentClean := citation.RestoreInPrompt(ev.Overlay.Translated)
		origCopy := *ev.Overlay
		origCopy.OriginalText = citation.RestoreInPrompt(origCopy.OriginalText)
		c.RecordPendingUser(ev.SessionID, "", sentClean, &origCopy, "")
	}

	var overlaysPtr *map[string]*agentproto.TurnItemOverlay
	if strings.TrimSpace(ev.ItemID) != "" {
		overlaysPtr, _ = target.FindByID(ev.ItemID)
	}
	if overlaysPtr == nil && ev.Overlay.Kind == "user_translation" && strings.TrimSpace(ev.Overlay.Translated) != "" {
		wantRestored := citation.RestoreInPrompt(ev.Overlay.Translated)
		want := strings.TrimSpace(wantRestored)
		orig := strings.TrimSpace(citation.RestoreInPrompt(ev.Overlay.OriginalText))
		rawWant := strings.TrimSpace(ev.Overlay.Translated)
		rawOrig := strings.TrimSpace(ev.Overlay.OriginalText)
		overlaysPtr, _ = target.FindAndNormalizeUser(want, rawWant, orig, rawOrig)
	}
	if overlaysPtr == nil {
		return
	}
	if *overlaysPtr != nil {
		if cur := (*overlaysPtr)[pid]; cur != nil && cur.UpdatedAtMs > 0 && ev.Overlay.UpdatedAtMs > 0 && cur.UpdatedAtMs > ev.Overlay.UpdatedAtMs {
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(ev.Overlay.Status), "canceled") {
		if *overlaysPtr != nil {
			delete(*overlaysPtr, pid)
			if len(*overlaysPtr) == 0 {
				*overlaysPtr = nil
			}
		}
		target.BumpContentSeq()
		if c.host != nil {
			c.host.ScheduleClientCacheSaveSession(ev.SessionID)
		}
		return
	}
	if *overlaysPtr == nil {
		*overlaysPtr = make(map[string]*agentproto.TurnItemOverlay, 1)
	}
	(*overlaysPtr)[pid] = ev.Overlay.Clone()
	target.BumpContentSeq()
	if c.host != nil {
		c.host.ScheduleClientCacheSaveSession(ev.SessionID)
	}
}

// SelectionDirection chooses "zh_to_en" vs "en_to_zh" based on script density.
func SelectionDirection(text string) string {
	var latin, han int
	for _, r := range text {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		case unicode.Is(unicode.Han, r):
			han++
		}
	}
	if han > 0 && han*2 >= latin {
		return "zh_to_en"
	}
	return "en_to_zh"
}

// StartPaneSelection triggers or updates selection translation on a chat pane.
func (c *Controller) StartPaneSelection(targetNodeID string, pane *PaneState, rawText string, anchor ui.Rect) {
	if c == nil || c.host == nil || pane == nil || strings.TrimSpace(rawText) == "" {
		return
	}
	tp := c.PrefsForServer(targetNodeID)
	if !tp.Enabled {
		return
	}
	if pane.SelectionPopup != nil {
		pane.SelectionPopup.CancelStream()
	}
	pane.ReqSeq++
	reqID := pane.ReqSeq
	c.runSelectionTranslation(
		targetNodeID,
		rawText,
		anchor,
		reqID,
		func(pop *SelectionPopup) { pane.SelectionPopup = pop },
		func() *SelectionPopup { return pane.SelectionPopup },
	)
}

// RunSelection launches an ad-hoc selection translation stream using explicit getter/setter callbacks.
func (c *Controller) RunSelection(
	targetNodeID string,
	rawText string,
	anchor ui.Rect,
	reqID uint64,
	setPopup func(*SelectionPopup),
	getPopup func() *SelectionPopup,
) {
	c.runSelectionTranslation(targetNodeID, rawText, anchor, reqID, setPopup, getPopup)
}

func (c *Controller) runSelectionTranslation(
	targetNodeID string,
	rawText string,
	anchor ui.Rect,
	reqID uint64,
	setPopup func(*SelectionPopup),
	getPopup func() *SelectionPopup,
) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.PrefsForServer(targetNodeID)
	if !tp.Enabled {
		return
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return
	}
	dir := SelectionDirection(text)
	learning := tp.LearningEnabled

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	setPopup(&SelectionPopup{
		ReqID:        reqID,
		TargetNodeID: targetNodeID,
		SourceText:   text,
		Direction:    dir,
		Anchor:       anchor,
		Loading:      true,
		cancel:       cancel,
	})
	c.host.InvalidateAllWindows()

	op := "analyze_chinese"
	if dir == "zh_to_en" {
		op = "to_english"
	}
	go func() {
		defer cancel()
		var out kongrpc.MeshTranslateInvokeOutput
		req := kongrpc.MeshTranslateInvokeInput{
			Op:       op,
			Text:     text,
			Learning: learning,
		}
		_, err := c.host.CallNode(ctx, targetNodeID, "plugin.translation.translate", req, &out)
		if err != nil && ctx.Err() == nil && c.host.TargetNodeID(targetNodeID) != "" {
			var fallbackOut kongrpc.MeshTranslateInvokeOutput
			if _, fbErr := c.host.CallNode(ctx, "", "plugin.translation.translate", req, &fallbackOut); fbErr == nil {
				out = fallbackOut
				err = nil
			}
		}
		c.PostUIUpdate(func() {
			pop := getPopup()
			if pop == nil || pop.ReqID != reqID {
				return
			}
			pop.Loading = false
			if err != nil {
				pop.ErrText = strings.TrimSpace(err.Error())
			} else {
				pop.ErrText = ""
				txt := strings.TrimSpace(out.ReadingText)
				if txt == "" {
					txt = strings.TrimSpace(out.Translated)
				}
				pop.Translation = txt
				pop.Phrases = out.Phrases
			}
			c.host.InvalidateAllWindows()
		})
	}()
}
