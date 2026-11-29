package translation

import (
	"context"
	"errors"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/translate"
)

// CacheUIState tracks node-level translation cache statistics and clear state.
type CacheUIState struct {
	TargetID string
	Entries  int64
	Loaded   bool
	Loading  bool
	Clearing bool
	Err      string
}

// TestProbeState tracks live translation model-fetch and connection-test probes.
type TestProbeState struct {
	Models        []string
	ModelsLoading bool
	ModelsErr     string
	TestBusy      bool
	TestOK        bool
	TestMsg       string
}

// HighlightCacheEntry memoizes vocabulary-highlighted English markdown for an item.
type HighlightCacheEntry struct {
	TextLen     int
	UpdatedAtMs int64
	PhraseCount int
	Highlighted string
}

// SendError wraps translation failures returned along outbound turn submission.
type SendError struct {
	Err error
}

func (e SendError) Error() string {
	if e.Err == nil {
		return "translation failed"
	}
	return e.Err.Error()
}

func (e SendError) Unwrap() error { return e.Err }

// SendErrorMessage extracts a user-facing translation failure message if err is translation-scoped.
func SendErrorMessage(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == kongproto.ErrCodeTranslationFailed {
		if msg := strings.TrimSpace(apiErr.Message); msg != "" {
			return msg, true
		}
		return "translation failed", true
	}
	var te SendError
	if errors.As(err, &te) {
		return strings.TrimSpace(te.Error()), true
	}
	return "", false
}

// IsSendError reports whether err represents a translation send failure.
func IsSendError(err error) bool {
	_, ok := SendErrorMessage(err)
	return ok
}

// Controller manages pure-UI translation settings drafts, highlight caches,
// pending prompt lookup, and RPC coordination against the server plugin.
type Controller struct {
	host                Host
	Mu                  sync.Mutex
	HasAPIKey           bool
	APIKeyDraft         string
	APIKeyErr           string
	BaseURLDraft        string
	ModelDraft          string
	DraftsTargetID      string
	DraftsInitialized   bool
	DraftsPrefsLoaded   bool
	DraftsSyncedBaseURL string
	DraftsSyncedModel   string
	TestProbe           TestProbeState
	AutoResolvedBase    string
	AutoResolvedModel   string
	AgentsMenuOpen      bool
	InFlightItems       map[string]bool
	PendingUserOrig     map[string]string
	HighlightCache      map[string]HighlightCacheEntry
	CacheState          CacheUIState
	DispatchMain        func(func())
}

// NewController creates a Controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{host: host}
}

// PostUIUpdate dispatches fn on the UI thread (or test hook when configured).
func (c *Controller) PostUIUpdate(fn func()) {
	if c == nil || fn == nil {
		return
	}
	if c.DispatchMain != nil {
		c.DispatchMain(fn)
		return
	}
	if c.host != nil {
		c.host.PostHubUIUpdate(fn)
	}
}

// RunBeforeSend is a stateless pass-through because kongd executes input translation server-side.
func (c *Controller) RunBeforeSend(_ context.Context, in BeforeSendInput) (BeforeSendResult, error) {
	return BeforeSendResult{SentPrompt: in.Prompt}, nil
}

// RecordPendingUser stores the user's pre-translation text so queued edits and
// failed-turn restores recover the original prompt cleanly.
func (c *Controller) RecordPendingUser(sessionID, blockID, sentPrompt string, ov *agentproto.TurnItemOverlay, _ string) {
	if c == nil || ov == nil {
		return
	}
	orig := strings.TrimSpace(ov.OriginalText)
	sent := strings.TrimSpace(sentPrompt)
	if orig == "" || sent == "" {
		return
	}
	c.Mu.Lock()
	if c.PendingUserOrig == nil {
		c.PendingUserOrig = make(map[string]string, 8)
	}
	if sessionID != "" {
		c.PendingUserOrig[sessionID+"\x00"+sent] = orig
	}
	if blockID != "" {
		c.PendingUserOrig["blk:"+blockID+"\x00"+sent] = orig
	}
	c.PendingUserOrig[sent] = orig
	c.Mu.Unlock()
}

// UserOriginalPromptForSent recovers the original user prompt matching sentPrompt.
func (c *Controller) UserOriginalPromptForSent(sessionID, blockID, sentPrompt string) string {
	if c == nil || sentPrompt == "" {
		return sentPrompt
	}
	sent := strings.TrimSpace(sentPrompt)
	c.Mu.Lock()
	if c.PendingUserOrig != nil && sent != "" {
		if sessionID != "" {
			if orig, ok := c.PendingUserOrig[sessionID+"\x00"+sent]; ok && orig != "" {
				c.Mu.Unlock()
				return orig
			}
		}
		if blockID != "" {
			if orig, ok := c.PendingUserOrig["blk:"+blockID+"\x00"+sent]; ok && orig != "" {
				c.Mu.Unlock()
				return orig
			}
		}
		if orig, ok := c.PendingUserOrig[sent]; ok && orig != "" {
			c.Mu.Unlock()
			return orig
		}
	}
	c.Mu.Unlock()
	if sessionID != "" && c.host != nil {
		if orig := c.host.UserOriginalPromptInSession(sessionID, sent); orig != "" {
			return orig
		}
	}
	return sentPrompt
}

// UserOriginalPromptForItem returns the original untranslated prompt for an item when present.
func UserOriginalPromptForItem(item ItemSnapshot) string {
	if item.ExtensionOverlays != nil {
		if ov := item.ExtensionOverlays[PluginID]; ov != nil && ov.Kind == "user_translation" {
			if orig := strings.TrimSpace(ov.OriginalText); orig != "" {
				return orig
			}
		}
	}
	return item.Text
}

// EnsureSettingsDrafts initializes or syncs settings draft fields for target node.
func (c *Controller) EnsureSettingsDrafts(target string, prefDoc *prefs.TranslationPluginPreferences) {
	if c == nil || c.host == nil {
		return
	}
	if prefDoc == nil {
		prefDoc = c.host.Prefs()
	}
	nc, ncLoaded := c.host.NodeConfigFor(target)
	wantBase := strings.TrimSpace(nc.Translation.BaseURL)
	if wantBase == "" && prefDoc != nil {
		wantBase = strings.TrimSpace(prefDoc.BaseURL)
	}
	if wantBase == "" {
		wantBase = translate.DefaultBaseURL
	}
	wantModel := strings.TrimSpace(nc.Translation.Model)
	if wantModel == "" && !ncLoaded && prefDoc != nil {
		wantModel = strings.TrimSpace(prefDoc.Model)
	}

	c.Mu.Lock()
	targetChanged := !c.DraftsInitialized || c.DraftsTargetID != target
	becameLoaded := ncLoaded && !c.DraftsPrefsLoaded
	baseSyncedExt := wantBase != c.DraftsSyncedBaseURL && c.BaseURLDraft == c.DraftsSyncedBaseURL
	modelSyncedExt := wantModel != c.DraftsSyncedModel && c.ModelDraft == c.DraftsSyncedModel
	if targetChanged || becameLoaded {
		c.DraftsInitialized = true
		c.DraftsTargetID = target
		c.DraftsPrefsLoaded = ncLoaded
		c.BaseURLDraft = wantBase
		c.ModelDraft = wantModel
		c.DraftsSyncedBaseURL = wantBase
		c.DraftsSyncedModel = wantModel
		c.HasAPIKey = nc.Translation.HasAPIKey
		if targetChanged {
			c.TestProbe = TestProbeState{}
			c.AutoResolvedBase = ""
			c.AutoResolvedModel = ""
			c.APIKeyDraft = ""
			c.APIKeyErr = ""
			c.CacheState = CacheUIState{TargetID: target}
		}
	} else {
		if baseSyncedExt {
			c.BaseURLDraft = wantBase
			c.DraftsSyncedBaseURL = wantBase
		}
		if modelSyncedExt {
			c.ModelDraft = wantModel
			c.DraftsSyncedModel = wantModel
		}
		if ncLoaded {
			c.HasAPIKey = nc.Translation.HasAPIKey
		}
	}
	prefEnabled := prefDoc != nil && prefDoc.Enabled
	shouldLoadModels := prefEnabled && len(c.TestProbe.Models) == 0 && !c.TestProbe.ModelsLoading &&
		c.TestProbe.ModelsErr == "" && c.host.RuntimeReady() && c.host.HasControlBackendFor(target)
	c.Mu.Unlock()

	if !ncLoaded && c.host.RuntimeReady() && c.host.HasControlBackendFor(target) {
		c.LoadAPIKeyAsync()
	}
	if shouldLoadModels {
		c.RefreshModelsAsync()
	}
}
