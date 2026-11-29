package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	mobileOutboxFileName     = "mobile-outbox.json"
	mobileOutboxStateQueued  = "queued"
	mobileOutboxStateSending = "sending"
	mobileOutboxStateFailed  = "failed"
)

type mobileOutboxEntry struct {
	ID              string                    `json:"id"`
	SessionID       string                    `json:"sessionId"`
	ServerID        string                    `json:"serverId"`
	BlockID         string                    `json:"blockId,omitempty"`
	Prompt          string                    `json:"prompt"`
	Engine          string                    `json:"engine,omitempty"`
	Model           string                    `json:"model,omitempty"`
	Effort          string                    `json:"effort,omitempty"`
	SandboxMode     string                    `json:"sandboxMode,omitempty"`
	ServiceTier     string                    `json:"serviceTier,omitempty"`
	Attachments     []string                  `json:"attachments,omitempty"`
	Media           []agentproto.MediaInput   `json:"media,omitempty"`
	Skills          []agentproto.SkillInput   `json:"skills,omitempty"`
	Mentions        []agentproto.MentionInput `json:"mentions,omitempty"`
	CreatedAtMs     int64                     `json:"createdAtMs"`
	State           string                    `json:"state"`
	LastError       string                    `json:"lastError,omitempty"`
	Attempts        int                       `json:"attempts,omitempty"`
	SkipTranslation bool                      `json:"skipTranslation,omitempty"`
}

type mobileOutboxState struct {
	loaded   bool
	seq      uint64
	entries  []mobileOutboxEntry
	inFlight map[string]bool
	// forceEnabled lets headless tests exercise offline outbox behavior explicitly.
	forceEnabled bool
	// testSendHook overrides turn dispatch in focused unit tests.
	testSendHook func(entry mobileOutboxEntry) error
}

func (a *app) mobileOutboxEnabled() bool {
	if a == nil {
		return false
	}
	return !a.isDesktopPlatform() || a.winLifecycle.runtimeReady || a.agent.mediaModals.outbox.forceEnabled
}

func (a *app) mobileOutboxPath() string {
	return filepath.Join(a.agentStateDir(), mobileOutboxFileName)
}

func (a *app) ensureMobileOutboxLoaded() {
	if a == nil || a.agent.mediaModals.outbox.loaded {
		return
	}
	a.agent.mediaModals.outbox.loaded = true
	path := a.mobileOutboxPath()
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var disk struct {
		Entries []mobileOutboxEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	clean := make([]mobileOutboxEntry, 0, len(disk.Entries))
	for _, e := range disk.Entries {
		if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.SessionID) == "" {
			continue
		}
		if e.State == mobileOutboxStateSending || e.State == "" {
			// Entries interrupted mid-flight by process exit reset to queued.
			e.State = mobileOutboxStateQueued
		}
		if e.ServerID == "" {
			sid, _ := splitServerEntityID(e.SessionID)
			e.ServerID = sid
		}
		clean = append(clean, e)
	}
	a.agent.mediaModals.outbox.entries = clean
}

func (a *app) saveMobileOutbox() {
	if a == nil {
		return
	}
	path := a.mobileOutboxPath()
	if len(a.agent.mediaModals.outbox.entries) == 0 {
		_ = os.Remove(path)
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	payload, err := json.MarshalIndent(struct {
		Version int                 `json:"version"`
		Entries []mobileOutboxEntry `json:"entries"`
	}{
		Version: 1,
		Entries: a.agent.mediaModals.outbox.entries,
	}, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (a *app) isServerOfflineForOutbox(sid string) bool {
	if a == nil {
		return false
	}
	return !a.hasControlBackendFor(normalizeServerID(sid))
}

func isMobileOutboxRetryableNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, needle := range []string{
		"not connected",
		"disconnected",
		"connection refused",
		"connection reset",
		"broken pipe",
		"unexpected eof",
		"eof",
		"use of closed network connection",
		"network is unreachable",
		"no route to host",
		"i/o timeout",
		"timed out",
		"offline",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func (a *app) enqueueMobileOutboxWithEngine(req agentTurnEnqueueReq) mobileOutboxEntry {
	sessionID, blockID, prompt, engine, model, effort, sandboxMode, serviceTier, atts, media, skills, mentions :=
		req.sessionID, req.blockID, req.prompt, req.engine, req.model, req.effort, req.sandboxMode, req.serviceTier, req.attachments, req.media, req.skills, req.mentions
	a.ensureMobileOutboxLoaded()
	sid, _ := splitServerEntityID(sessionID)
	a.agent.mediaModals.outbox.seq++
	id := fmt.Sprintf("outbox-%d-%d", time.Now().UnixMilli(), a.agent.mediaModals.outbox.seq)
	entry := mobileOutboxEntry{
		ID:              id,
		SessionID:       sessionID,
		ServerID:        normalizeServerID(sid),
		BlockID:         blockID,
		Prompt:          prompt,
		Engine:          strings.TrimSpace(engine),
		Model:           model,
		Effort:          effort,
		SandboxMode:     sandboxMode,
		ServiceTier:     serviceTier,
		Attachments:     cloneAgentStrings(atts),
		Media:           cloneAgentMedia(media),
		Skills:          cloneAgentSkills(skills),
		Mentions:        cloneAgentMentions(mentions),
		CreatedAtMs:     time.Now().UnixMilli(),
		State:           mobileOutboxStateQueued,
		SkipTranslation: req.skipTranslation,
	}
	a.agent.mediaModals.outbox.entries = append(a.agent.mediaModals.outbox.entries, entry)
	a.saveMobileOutbox()
	if sv := a.agent.sessions[sessionID]; sv != nil {
		sv.contentSeq++
	}
	a.invalidateAllWindows()
	return entry
}

func (a *app) mobileOutboxEntriesForSession(sessionID string) []mobileOutboxEntry {
	if a == nil || sessionID == "" {
		return nil
	}
	a.ensureMobileOutboxLoaded()
	if len(a.agent.mediaModals.outbox.entries) == 0 {
		return nil
	}
	var out []mobileOutboxEntry
	for _, e := range a.agent.mediaModals.outbox.entries {
		if e.SessionID == sessionID {
			out = append(out, e)
		}
	}
	return out
}

func (a *app) removeMobileOutboxEntry(id string) bool {
	if a == nil || id == "" {
		return false
	}
	for i, e := range a.agent.mediaModals.outbox.entries {
		if e.ID != id {
			continue
		}
		sessID := e.SessionID
		a.agent.mediaModals.outbox.entries = append(a.agent.mediaModals.outbox.entries[:i], a.agent.mediaModals.outbox.entries[i+1:]...)
		if a.agent.mediaModals.outbox.inFlight != nil {
			delete(a.agent.mediaModals.outbox.inFlight, id)
		}
		a.saveMobileOutbox()
		if sv := a.agent.sessions[sessID]; sv != nil {
			sv.contentSeq++
		}
		a.invalidateAllWindows()
		return true
	}
	return false
}

func (a *app) editMobileOutboxEntry(id, blockID string) bool {
	if a == nil || id == "" {
		return false
	}
	for _, e := range a.agent.mediaModals.outbox.entries {
		if e.ID != id {
			continue
		}
		targetBlock := blockID
		if targetBlock == "" {
			targetBlock = e.BlockID
		}
		if pv := a.agent.panes[targetBlock]; pv != nil {
			restoreAgentFailedDraft(pv, e.Prompt, e.Attachments, e.Media, e.Skills, e.Mentions)
			pv.compFocus.composerFocused = true
			pv.compFocus.composerFocusBind = true
		}
		a.removeMobileOutboxEntry(id)
		return true
	}
	return false
}

func (a *app) retryMobileOutboxEntry(id string) {
	if a == nil || id == "" {
		return
	}
	var sid string
	for i := range a.agent.mediaModals.outbox.entries {
		if a.agent.mediaModals.outbox.entries[i].ID == id {
			a.agent.mediaModals.outbox.entries[i].State = mobileOutboxStateQueued
			a.agent.mediaModals.outbox.entries[i].LastError = ""
			sid = a.agent.mediaModals.outbox.entries[i].ServerID
			break
		}
	}
	if sid == "" {
		return
	}
	a.saveMobileOutbox()
	a.invalidateAllWindows()
	a.drainMobileOutboxForServer(sid)
}

// drainMobileOutboxForAllConnected checks all currently connected servers and
// drains queued offline entries sequentially per session.
func (a *app) drainMobileOutboxForAllConnected() {
	if a == nil {
		return
	}
	a.ensureMobileOutboxLoaded()
	if len(a.agent.mediaModals.outbox.entries) == 0 {
		return
	}
	seen := make(map[string]bool)
	for _, e := range a.agent.mediaModals.outbox.entries {
		sid := normalizeServerID(e.ServerID)
		if seen[sid] {
			continue
		}
		seen[sid] = true
		a.drainMobileOutboxForServer(sid)
	}
}

// drainMobileOutboxForServer dispatches at most one queued entry per session
// for sid (FIFO) whenever sid is online, preventing duplicate concurrent sends.
func (a *app) drainMobileOutboxForServer(sid string) {
	if a == nil {
		return
	}
	a.ensureMobileOutboxLoaded()
	if len(a.agent.mediaModals.outbox.entries) == 0 {
		return
	}
	sid = normalizeServerID(sid)
	if a.agent.mediaModals.outbox.testSendHook == nil && a.isServerOfflineForOutbox(sid) {
		return
	}
	if a.agent.mediaModals.outbox.inFlight == nil {
		a.agent.mediaModals.outbox.inFlight = make(map[string]bool)
	}
	busySessions := make(map[string]bool)
	for _, e := range a.agent.mediaModals.outbox.entries {
		if e.State == mobileOutboxStateSending || a.agent.mediaModals.outbox.inFlight[e.ID] {
			busySessions[e.SessionID] = true
		}
	}

	for i := range a.agent.mediaModals.outbox.entries {
		entry := &a.agent.mediaModals.outbox.entries[i]
		if normalizeServerID(entry.ServerID) != sid {
			continue
		}
		if entry.State != mobileOutboxStateQueued {
			continue
		}
		if busySessions[entry.SessionID] {
			continue
		}
		entry.State = mobileOutboxStateSending
		entry.Attempts++
		entry.LastError = ""
		a.agent.mediaModals.outbox.inFlight[entry.ID] = true
		busySessions[entry.SessionID] = true
		snapshot := *entry
		a.saveMobileOutbox()
		a.invalidateAllWindows()
		a.dispatchMobileOutboxEntry(snapshot)
	}
}

func (a *app) dispatchMobileOutboxEntry(entry mobileOutboxEntry) {
	onResult := func(err error) {
		finish := func() {
			if a.agent.mediaModals.outbox.inFlight != nil {
				delete(a.agent.mediaModals.outbox.inFlight, entry.ID)
			}
			if err == nil {
				a.removeMobileOutboxEntry(entry.ID)
				// Drain next FIFO item for this server/session if any.
				a.drainMobileOutboxForServer(entry.ServerID)
				return
			}
			for i := range a.agent.mediaModals.outbox.entries {
				if a.agent.mediaModals.outbox.entries[i].ID != entry.ID {
					continue
				}
				if !isTranslationSendError(err) && isMobileOutboxRetryableNetErr(err) {
					a.agent.mediaModals.outbox.entries[i].State = mobileOutboxStateQueued
					a.agent.mediaModals.outbox.entries[i].LastError = ""
				} else {
					a.agent.mediaModals.outbox.entries[i].State = mobileOutboxStateFailed
					a.agent.mediaModals.outbox.entries[i].LastError = a.formatAppError(err)
				}
				break
			}
			a.saveMobileOutbox()
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}

	if hook := a.agent.mediaModals.outbox.testSendHook; hook != nil {
		err := hook(entry)
		onResult(err)
		return
	}

	dispatchOutbox := func(sendPrompt string) {
		a.submitAgentTurn(agentTurnSubmitRequest{
			SessionID:       entry.SessionID,
			BlockID:         entry.BlockID,
			Prompt:          sendPrompt,
			Engine:          entry.Engine,
			Model:           entry.Model,
			Effort:          entry.Effort,
			SandboxMode:     entry.SandboxMode,
			ServiceTier:     entry.ServiceTier,
			Attachments:     entry.Attachments,
			Media:           entry.Media,
			Skills:          entry.Skills,
			Mentions:        entry.Mentions,
			PreserveDraft:   true,
			SkipTranslation: entry.SkipTranslation,
			OnStart:         onResult,
		})
	}
	if !entry.SkipTranslation && a.translationEnabledFor(entry.SessionID, entry.Engine) {
		run := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := a.runChatBeforeSendTranslation(ctx, chatBeforeSendInput{
				ServerID:  entry.ServerID,
				SessionID: entry.SessionID,
				Engine:    entry.Engine,
				Prompt:    entry.Prompt,
			})
			a.postTranslationUIUpdate(func() {
				if err != nil {
					onResult(err)
					return
				}
				a.recordPendingUserTranslation(entry.SessionID, entry.BlockID, res.SentPrompt, res.UserOverlay, res.ExtraContext)
				dispatchOutbox(res.SentPrompt)
			})
		}
		if a.winLifecycle.runtimeReady {
			go run()
		} else {
			run()
		}
		return
	}
	dispatchOutbox(entry.Prompt)
}

// renderMobileOutboxItems renders pending offline-queued messages at the tail
// of the session timeline with Edit, Cancel, and Retry actions.
func (a *app) renderMobileOutboxItems(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	blk *UIBlock,
	sessID string,
) {
	entries := a.mobileOutboxEntriesForSession(sessID)
	if len(entries) == 0 {
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	for _, entry := range entries {
		item := entry
		ui.Column(c.Key("outbox-item-" + item.ID)).FillWidth().AlignItems(ui.End).Gap(5).Children(func() {
			bubbleBg := p.AccentContainer.Alpha(0.72)
			if t.Dark {
				bubbleBg = p.SurfaceRaised.Mix(p.Accent, 0.14)
			}
			ui.Column(c.Key("outbox-bubble-"+item.ID)).MaxWidthPercent(86).Padding(10, 13).Radius(16).Gap(6).
				Background(bubbleBg).Border(0.75, p.Border.Alpha(0.6)).Opacity(0.88).Children(func() {
				if len(item.Media) > 0 || len(item.Attachments) > 0 {
					ui.Row(c.Key("outbox-atts-" + item.ID)).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
						chipBg := p.SurfaceSubtle.Alpha(0.85)
						if t.Dark {
							chipBg = p.SurfaceRaised.Alpha(0.72)
						}
						for idx, m := range item.Media {
							label := strings.TrimSpace(m.Name)
							if label == "" {
								label = filepath.Base(strings.TrimSpace(m.Path))
							}
							if label == "" {
								label = "media"
							}
							icon := kit.FileImageIcon
							if strings.HasPrefix(strings.ToLower(m.MimeType), "audio/") || agentIsAudioPath(m.Path) {
								icon = agentAudioWaveIcon
							}
							ui.Row(c.Key(fmt.Sprintf("outbox-media-%s-%d", item.ID, idx))).
								Padding(2, 7).Radius(999).Gap(4).AlignItems(ui.Center).
								Background(chipBg).Border(0.5, p.Border.Alpha(0.55)).Children(func() {
								icon.StandardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
							})
						}
						for idx, att := range item.Attachments {
							label := filepath.Base(strings.TrimSpace(att))
							if label == "" || label == "." {
								label = strings.TrimSpace(att)
							}
							if label == "" {
								continue
							}
							ui.Row(c.Key(fmt.Sprintf("outbox-att-%s-%d", item.ID, idx))).
								Padding(2, 7).Radius(999).Gap(4).AlignItems(ui.Center).
								Background(chipBg).Border(0.5, p.Border.Alpha(0.55)).Children(func() {
								agentComposerFileIcon(att).StandardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
							})
						}
					})
				}
				body := strings.TrimSpace(item.Prompt)
				if body == "" && len(item.Media) == 0 && len(item.Attachments) == 0 {
					body = agentOptimisticMediaLabel("", item.Media, item.Attachments)
				}
				if body != "" {
					ui.Text(c, body).FontSize(a.contentFontSize()).LineHeight(a.proseLineHeight()).
						TextColor(p.Text).MinWidth(0)
				}
			})

			ui.Row(c.Key("outbox-meta-" + item.ID)).AlignItems(ui.Center).Gap(8).Children(func() {
				switch item.State {
				case mobileOutboxStateSending:
					kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
					ui.Text(c, tx.MobileOutboxSending()).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
				case mobileOutboxStateFailed:
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Danger).Shrink(0)
					errLbl := tx.MobileOutboxFailed()
					if item.LastError != "" {
						errLbl = item.LastError
					}
					ui.Text(c, errLbl).FontSize(11.5).TextColor(p.Danger).MaxWidth(180).SingleLine().Ellipsis("…").Selectable()
					retryBtn := ui.ButtonBase(c.Key("outbox-retry-"+item.ID)).MinHeight(a.touchControlSize(c, 24)).
						Padding(0, 8).Radius(6).Center().Label(tx.RemoteRetry())
					kit.ApplyTouchPressScale(c, retryBtn, 0.94, disableMotion)
					retryBtn.Children(func() {
						ui.Text(c, tx.RemoteRetry()).FontSize(11.5).FontWeight(600).TextColor(p.Accent).SingleLine()
					})
					retryBtn.OnClick(func() {
						a.touchHapticLight(c)
						a.retryMobileOutboxEntry(item.ID)
					})
					if !item.SkipTranslation && a.translationEnabledFor(item.SessionID, item.Engine) && translate.ShouldTranslateInput(item.Prompt) {
						skipBtn := ui.ButtonBase(c.Key("outbox-skip-tr-"+item.ID)).MinHeight(a.touchControlSize(c, 24)).
							Padding(0, 8).Radius(6).Center().Label(tx.ChatTransSkipAndSend())
						kit.ApplyTouchPressScale(c, skipBtn, 0.94, disableMotion)
						skipBtn.Children(func() {
							ui.Text(c, tx.ChatTransSkipAndSend()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})
						skipBtn.OnClick(func() {
							a.touchHapticLight(c)
							for idx := range a.agent.mediaModals.outbox.entries {
								if a.agent.mediaModals.outbox.entries[idx].ID == item.ID {
									a.agent.mediaModals.outbox.entries[idx].SkipTranslation = true
									break
								}
							}
							a.retryMobileOutboxEntry(item.ID)
						})
					}
				default:
					ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
					ui.Text(c, tx.MobileOutboxWaiting()).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
				}

				if item.State != mobileOutboxStateSending {
					editBtn := ui.ButtonBase(c.Key("outbox-edit-"+item.ID)).MinHeight(a.touchControlSize(c, 24)).
						Padding(0, 8).Radius(6).Center().Label(tx.MobileOutboxEdit())
					kit.ApplyTouchPressScale(c, editBtn, 0.94, disableMotion)
					editBtn.Children(func() {
						ui.Text(c, tx.MobileOutboxEdit()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
					})
					editBtn.OnClick(func() {
						a.touchHapticSelection(c)
						a.editMobileOutboxEntry(item.ID, blk.ID)
					})

					cancelBtn := ui.ButtonBase(c.Key("outbox-cancel-"+item.ID)).MinHeight(a.touchControlSize(c, 24)).
						Padding(0, 8).Radius(6).Center().Label(tx.MobileOutboxCancel())
					kit.ApplyTouchPressScale(c, cancelBtn, 0.94, disableMotion)
					cancelBtn.Children(func() {
						ui.Text(c, tx.MobileOutboxCancel()).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					cancelBtn.OnClick(func() {
						a.touchHapticLight(c)
						a.removeMobileOutboxEntry(item.ID)
					})
				}
			})
		})
	}
}
