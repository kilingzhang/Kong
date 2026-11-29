package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/ui/kit"
	creationui "kong/internal/ui/creation"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	"kong/internal/workshopslot"
	"kong/locales"
)

type creationHost struct {
	a *app
}

func (h *creationHost) LaunchSlot() string         { return h.a.subsystems.launchOpts.Slot }
func (h *creationHost) BootFallbackReason() string { return h.a.subsystems.launchOpts.BootFallbackReason }
func (h *creationHost) UpgradedFromSlot() string   { return h.a.subsystems.launchOpts.UpgradedFromSlot }
func (h *creationHost) CoreBuildID() string        { return CoreBuildID }
func (h *creationHost) StateDir() string           { return h.a.agentStateDir() }
func (h *creationHost) ServerGen() uint64          { return h.a.server.gen }
func (h *creationHost) ServerConnected() bool      { return h.a.server.connected }
func (h *creationHost) GatewayAvailable() bool     { return h.a.gateway() != nil }
func (h *creationHost) RuntimeReady() bool         { return h.a.winLifecycle.runtimeReady }
func (h *creationHost) WithMetalHUDLaunchEnv(env []string) []string {
	return shellui.WithMetalHUDLaunchEnv(env, false)
}

func (h *creationHost) CallLocalNode(ctx context.Context, method string, params, out any) error {
	gw := h.a.gateway()
	if gw == nil {
		return hostNotConnectedError{serverID: localServerID}
	}
	_, err := gw.CallNode(ctx, "", method, params, out)
	return err
}

func (h *creationHost) RunOnMain(fn func())   { mygo.RunOnMain(fn) }
func (h *creationHost) ConnectServerAsync()   { h.a.connectServerAsync() }
func (h *creationHost) Tx(c *ui.Context) locales.Messages {
	return h.a.tx(c)
}
func (h *creationHost) Msg() locales.Messages { return h.a.msg() }
func (h *creationHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *creationHost) RecordLocalMutationAgentIndex(idx *agentproto.IndexSnapshot) {
	h.a.recordLocalMutationAgentIndex(idx)
}

func (h *creationHost) SwitchToWorkspaceSession(sessionID, draft string) {
	h.a.section = sectionWorkspace
	h.a.bindActivePaneToSession(sessionID)
	if draft != "" {
		if wl := h.a.ensureLayout(); wl != nil {
			if win := wl.activeWindow(); win != nil && win.FocusedBlockID != "" {
				pv := h.a.agent.ensurePaneView(win.FocusedBlockID)
				pv.draft = draft
			}
		}
	}
}

func (h *creationHost) FirstCreationSessionTitle() string {
	for _, sess := range h.a.agent.index.Sessions {
		if sess.IsCreation() {
			return sess.Title
		}
	}
	return ""
}

func (h *creationHost) OpenMainWindow() {
	h.a.openMainWindow()
}

func (h *creationHost) OpenWorkshopSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	h.a.settings.NavigateSubpage("creative_workshop")
	if h.a.winLifecycle.runtimeReady {
		h.a.openSettings()
	}
}

func (h *creationHost) RevealErrorInSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	if h.a.winLifecycle.runtimeReady {
		h.a.openSettings()
	}
}

func (h *creationHost) CloseSettingsSubpageAndWindow() {
	h.a.settings.NavigateSubpage("")
	if h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed() {
		h.a.winLifecycle.settingsWin.Close()
	}
}

func (h *creationHost) OpenCreationPopoverOnFocusedPane() {
	wl := h.a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	proj, _ := h.a.agentPaneProject(blk)
	sess, hasSess := h.a.agentFindSession(blk.SessionID)
	if !proj.IsCreation() && !(hasSess && sess.IsCreation()) {
		return
	}
	if pv := h.a.agent.ensurePaneView(blk.ID); pv != nil {
		pv.reqDeck.creationPopoverOpen = true
	}
}

func (h *creationHost) CloseCreationPopoverOnFocusedPane() {
	if wl := h.a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil && win.FocusedBlockID != "" {
			if pv := h.a.agent.panes[win.FocusedBlockID]; pv != nil {
				pv.reqDeck.creationPopoverOpen = false
			}
		}
	}
}

func (h *creationHost) HandleActivity(id, title, body, status string) {
	h.a.shell().HandleActivity(shellui.ActivityEvent{
		ID:     id,
		Title:  title,
		Body:   body,
		Status: status,
	})
}

func (h *creationHost) ClearActivity(id string) {
	h.a.shell().ClearActivity(id)
}

func (h *creationHost) SaveUISnapshot(path string) error {
	return h.a.saveCreationUISnapshot(path)
}

func (h *creationHost) DisconnectServerClient() {
	h.a.disconnectServerClient()
}

func (h *creationHost) StopLocalServerForce(ctx context.Context) {
	_ = daemonctl.Stop(ctx, h.a.server.cfg, daemonctl.StopOptions{Force: true})
}

func (h *creationHost) AllowQuitAndExit() {
	h.a.allowQuit = true
	if h.a.winLifecycle.runtimeReady {
		mygo.App.Quit()
	}
}

func (h *creationHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}

func (h *creationHost) ChatTones(t *ui.Theme, p kit.Palette) (secondary, tertiary, cardBorder ui.Color) {
	tones := h.a.agentChatTones(t, p)
	return tones.Secondary, tones.Tertiary, tones.CardBorder
}

func (h *creationHost) PillMotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}

func (h *creationHost) HD2DEnergyScale(c *ui.Context) float32 {
	return h.a.hd2dEnergyScale(c)
}

func (h *creationHost) MonoFontFamily() string {
	return h.a.monoFontFamily()
}

func (h *creationHost) ScaledCardMonoFont(base float32) float32 {
	return h.a.scaledCardMonoFont(base)
}

func (h *creationHost) RenderNoticeBanner(c *ui.Context, p kit.Palette, status, msg string) {
	h.a.renderAgentNoticeBanner(c, p, status, msg)
}

func (h *creationHost) StyleTrayFieldSurface(c *ui.Context, el ui.Element, dark bool, p kit.Palette) {
	tones := h.a.agentChatTones(c.Theme(), p)
	agentTrayFieldSurface(el, dark, p, tones, false, false)
}

func (h *creationHost) RenderPopoverActionButton(c *ui.Context, o creationui.PopoverButtonOpts) {
	t := c.Theme()
	tones := h.a.agentChatTones(t, o.Palette)
	surf := h.a.agentSurfaces(t, o.Palette)
	btn := agentReqActionButton(c, agentReqButtonOpts{
		Palette:       o.Palette,
		Tones:         tones,
		Surface:       surf,
		Key:           o.Key,
		Label:         o.Label,
		Primary:       o.Primary,
		Disabled:      o.Disabled,
		DisableMotion: o.DisableMotion,
		OnClick:       o.OnClick,
	})
	fg := o.Palette.Text
	if o.Primary {
		fg = o.Palette.AccentOnSolid
	} else if o.Disabled {
		fg = tones.Tertiary
	}
	btn.Children(func() {
		ui.Text(c, o.Label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

type uiContinuityPaneDraft struct {
	SessionID       string `json:"session_id,omitempty"`
	Draft           string `json:"draft,omitempty"`
	ModelOverride   string `json:"model_override,omitempty"`
	EffortOverride  string `json:"effort_override,omitempty"`
	SandboxOverride string `json:"sandbox_override,omitempty"`
	TargetProjectID string `json:"target_project_id,omitempty"`
}

type uiContinuitySnapshot struct {
	V                int                              `json:"v"`
	SavedAt          string                           `json:"saved_at"`
	Section          string                           `json:"section,omitempty"`
	Collapsed        bool                             `json:"collapsed,omitempty"`
	ActiveWindowID   string                           `json:"active_window_id,omitempty"`
	Windows          []*WorkspaceWindow               `json:"windows,omitempty"`
	Blocks           map[string]*UIBlock              `json:"blocks,omitempty"`
	PaneDrafts       map[string]uiContinuityPaneDraft `json:"pane_drafts,omitempty"`
	SelectedProject  string                           `json:"selected_project,omitempty"`
	SettingsOpen     bool                             `json:"settings_open,omitempty"`
	SettingsSelected int                              `json:"settings_selected,omitempty"`
	SettingsSubpage  string                           `json:"settings_subpage,omitempty"`
}

func (a *app) saveCreationUISnapshot(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	a.flushComposerDraftsNow()
	wl := a.ensureLayout()
	drafts := make(map[string]uiContinuityPaneDraft)
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		if pv.draft == "" && pv.pickerUI.modelOverride == "" && pv.pickerUI.effortOverride == "" && pv.pickerUI.sandboxOverride == "" && pv.targetProjectID == "" {
			continue
		}
		var sessID string
		if blk := wl.Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
		}
		drafts[blockID] = uiContinuityPaneDraft{
			SessionID:       sessID,
			Draft:           pv.draft,
			ModelOverride:   pv.pickerUI.modelOverride,
			EffortOverride:  pv.pickerUI.effortOverride,
			SandboxOverride: pv.pickerUI.sandboxOverride,
			TargetProjectID: pv.targetProjectID,
		}
	}
	snap := uiContinuitySnapshot{
		V:                1,
		SavedAt:          time.Now().UTC().Format(time.RFC3339),
		Section:          a.section,
		Collapsed:        a.collapsed,
		ActiveWindowID:   wl.ActiveWindowID,
		Windows:          wl.Windows,
		Blocks:           wl.Blocks,
		PaneDrafts:       drafts,
		SelectedProject:  a.agent.sidebarSearch.selectedProjectID,
		SettingsOpen:     a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed(),
		SettingsSelected: a.settings.Nav.Selected,
		SettingsSubpage:  a.settings.Nav.Subpage,
	}
	return workshopslot.WriteJSONAtomic(path, snap)
}

func (a *app) restoreCreationUISnapshot(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	var snap uiContinuitySnapshot
	if err := workshopslot.ReadJSONFile(path, &snap); err != nil {
		return
	}
	_ = os.Remove(path)
	if snap.V != 1 {
		return
	}
	if snap.Section != "" {
		a.section = snap.Section
	}
	a.collapsed = snap.Collapsed
	if snap.SelectedProject != "" {
		a.agent.sidebarSearch.selectedProjectID = snap.SelectedProject
	}
	if len(snap.Windows) > 0 && len(snap.Blocks) > 0 {
		maxSuffix := 0
		bump := func(id string) {
			if idx := strings.LastIndexByte(id, '-'); idx >= 0 {
				if n, err := strconv.Atoi(id[idx+1:]); err == nil && n > maxSuffix {
					maxSuffix = n
				}
			}
		}
		for _, w := range snap.Windows {
			bump(w.ID)
			for _, l := range w.Layers {
				bump(l.ID)
				var walk func(n *SplitNode)
				walk = func(n *SplitNode) {
					if n == nil {
						return
					}
					bump(n.ID)
					walk(n.First)
					walk(n.Second)
				}
				walk(l.Layout)
			}
		}
		for bid := range snap.Blocks {
			bump(bid)
		}
		a.layout = &workspaceLayout{
			Windows:        snap.Windows,
			ActiveWindowID: snap.ActiveWindowID,
			Blocks:         snap.Blocks,
			nextID:         maxSuffix + 1,
			onDeleteBlock: func(blockID string) {
				a.explorer().DestroyFilePreviewPane(blockID)
				a.explorer().DestroyExplorerPane(blockID)
				a.gitPanel().DestroyPane(blockID)
				a.destroyRightPanelPane(blockID)
				delete(a.agent.panes, blockID)
			},
		}
		if a.layout.activeWindow() == nil && len(a.layout.Windows) > 0 {
			a.layout.ActiveWindowID = a.layout.Windows[0].ID
		}
	}
	for blockID, d := range snap.PaneDrafts {
		pv := a.agent.ensurePaneView(blockID)
		pv.scrollAnchor.lastSessionID = d.SessionID
		pv.draft = d.Draft
		pv.pickerUI.modelOverride = d.ModelOverride
		pv.pickerUI.effortOverride = d.EffortOverride
		pv.pickerUI.sandboxOverride = d.SandboxOverride
		pv.targetProjectID = d.TargetProjectID
		if d.SessionID == "" {
			pv.composerSelProject = d.TargetProjectID
			if pv.composerSelProject == "" {
				if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
					if proj, ok := a.agentPaneProject(blk); ok {
						pv.composerSelProject = proj.ID
					}
				}
			}
		}
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			a.restoreComposerDraftMissingFieldsForPane(blk, pv)
		}
	}
	if snap.SettingsSelected >= 0 && snap.SettingsSelected < len(settingsui.Categories) {
		a.settings.Nav.Selected = snap.SettingsSelected
	}
	a.settings.Nav.Subpage = snap.SettingsSubpage
}
