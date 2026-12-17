package chat

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestHookTraceStepLabelsAndPopoverUI(t *testing.T) {
	host := &slashPopupTestHost{fakeChatHost: newFakeChatHost()}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	projRoot := "/Users/dev/proj"
	blk := &kit.UIBlock{
		ID:        "blk-hook-1",
		Kind:      kit.BlockKindAgentChat,
		SessionID: "sess-hook-1",
	}
	host.layout.Blocks[blk.ID] = blk
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Demo", RootPath: projRoot}},
		Sessions: []agentproto.Session{{ID: "sess-hook-1", ProjectID: "proj-1", Title: "Hook test"}},
	}

	hookItem := &AgentRenderItem{
		ID:        "hook-run-1",
		Kind:      "hook",
		Source:    "plugin",
		ToolName:  "preToolUse",
		Query:     "/Users/dev/proj/.codex/hooks.json",
		Output:    "plugin contents changed; hook approval required",
		Status:    "failed",
		Completed: true,
	}

	tx := locales.In("en")
	lbl, ok := agentTraceStepLabel(tx, projRoot, hookItem)
	if !ok || lbl != tx.AgentStepHookDoneFmt("preToolUse") {
		t.Fatalf("agentTraceStepLabel = (%q, %v), want %q", lbl, ok, tx.AgentStepHookDoneFmt("preToolUse"))
	}
	mono, ok := agentTraceStepMonoTarget(projRoot, hookItem)
	if !ok || mono != ".codex/hooks.json" {
		t.Fatalf("agentTraceStepMonoTarget = (%q, %v), want .codex/hooks.json", mono, ok)
	}
	legacyHook := &AgentRenderItem{Kind: "hook", Source: "hook_run"}
	if legacyMono, _ := agentTraceStepMonoTarget(projRoot, legacyHook); legacyMono != "" {
		t.Fatalf("legacy hook_run source leaked as mono target: %q", legacyMono)
	}

	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.ReqDeck.HooksPopoverOpen = true
	st := ctrl.ensureHooksTargetState(agentHooksCacheKey(gateway.LocalServerID, agentproto.EngineCodex, projRoot), 0)
	st.Loaded = true
	st.UpdatedAt = time.Now()
	st.Result = agentproto.HooksListResult{
		Driver: agentproto.EngineCodex,
		Data: []agentproto.HooksListEntry{
			{
				Cwd: projRoot,
				Hooks: []agentproto.HookInfo{
					{
						Key:         "workstation@codingspace:hooks/hooks.json:pre_tool_use:0:0",
						EventName:   "preToolUse",
						HandlerType: "command",
						Command:     "bash check.sh",
						Matcher:     "Bash",
						Source:      "plugin",
						PluginID:    "workstation@codingspace",
						SourcePath:  "/Users/dev/proj/.codex/plugins/workstation/hooks/hooks.json",
						Enabled:     true,
						TrustStatus: agentproto.HookTrustModified,
						CurrentHash: "sha256:a/sha256:b",
					},
					{
						Key:         "/Users/dev/.codex/hooks.json:session_start:0:0",
						EventName:   "sessionStart",
						HandlerType: "command",
						Command:     "echo hi",
						Source:      "user",
						SourcePath:  "/Users/dev/.codex/hooks.json",
						Enabled:     false,
						TrustStatus: agentproto.HookTrustTrusted,
						CurrentHash: "sha256:c",
					},
				},
			},
		},
	}

	renderDir := os.Getenv("KONG_RENDER_DIR")
	// 1. Verify failed hook trace step card & review action button without popover overlap.
	ttCard := ui.NewTesterWith(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		ct := kit.AgentCardColors(0, tTheme, p, tones, p.Accent)
		prep, ok := ctrl.PrepareAgentTraceStepCard(c, AgentTraceCardRenderCtx{
			Palette: p, Tones: tones, CardPalette: ct, Tx: tx,
		}, blk.ID, projRoot, hookItem)
		if !ok || prep.RenderBody == nil {
			t.Fatalf("expected hook card prep")
		}
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			ui.Column(c).FillWidth().Radius(12).Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
				prep.RenderBody(false)
			})
		})
	}, 560, 140, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	ttCard.Frame()

	for _, want := range []string{
		"plugin contents changed; hook approval required",
		tx.AgentHooksReviewAction(),
	} {
		if !ttCard.HasText(want) {
			t.Fatalf("missing %q in hook card; texts=%v", want, ttCard.Texts())
		}
	}

	// 2. Verify /hooks popover attached above bottom composer anchor.
	tt := ui.NewTesterWith(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		anchor := ui.Box(c.Key("anchor")).Size(420, 44).Background(p.SurfaceSubtle)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Justify(ui.End).Children(func() {
			anchor.Children(func() {})
			ctrl.renderAgentHooksPopover(c, AgentComposerDeckArgs{
				T: tTheme, P: p, Tones: tones, M: kit.Metrics(false), Tx: tx, Blk: blk, BlockID: blk.ID, Pv: pv, ProjectRoot: projRoot, effEngine: agentproto.EngineCodex,
			}, gateway.LocalServerID, anchor)
		})
	}, 520, 320, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	for _, want := range []string{
		tx.AgentHooksTitle(),
		tx.AgentHooksTrustAll(),
		tx.AgentHooksStatusModified(),
		tx.AgentHooksStatusTrusted(),
		tx.AgentHooksDisabledBadge(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in hooks popover; texts=%v", want, tt.Texts())
		}
	}

	if renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, shot := range []struct {
			name string
			img  image.Image
		}{
			{"agent-hook-card.png", ttCard.Image()},
			{"agent-hooks-popover.png", tt.Image()},
		} {
			f, err := os.Create(filepath.Join(renderDir, shot.name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, shot.img); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			_ = f.Close()
		}
	}

	// 3. Verify clicking "Review hooks" on the card opens the hooks popover & direct /hooks submission opens popover.
	pv.ReqDeck.HooksPopoverOpen = false
	if err := ttCard.Click(tx.AgentHooksReviewAction()); err != nil {
		t.Fatalf("click %q failed: %v", tx.AgentHooksReviewAction(), err)
	}
	if !pv.ReqDeck.HooksPopoverOpen {
		t.Fatal("expected Review hooks button to open HooksPopoverOpen")
	}

	pv.ReqDeck.HooksPopoverOpen = false
	pv.Draft = "/hooks"
	ctrl.AgentSubmitOrSteer(blk.ID, "/hooks")
	if !pv.ReqDeck.HooksPopoverOpen || pv.Draft != "" {
		t.Fatalf("expected direct /hooks submit to open HooksPopoverOpen and clear draft, got open=%v draft=%q", pv.ReqDeck.HooksPopoverOpen, pv.Draft)
	}
}

func TestDesktopHooksPopoverRenders11HooksScrollableAndStates(t *testing.T) {
	host := &slashPopupTestHost{fakeChatHost: newFakeChatHost()}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	projRoot := "/Users/dev/dias"
	blk := &kit.UIBlock{
		ID:        "blk-hook-desktop",
		Kind:      kit.BlockKindAgentChat,
		SessionID: "sess-hook-desktop",
	}
	host.layout.Blocks[blk.ID] = blk
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "dias", RootPath: projRoot}},
		Sessions: []agentproto.Session{{ID: "sess-hook-desktop", ProjectID: "proj-1", Title: "Desktop hooks"}},
	}

	events := []string{"preToolUse", "permissionRequest", "postToolUse", "sessionStart", "sessionEnd", "userPromptSubmit", "subagentStart", "subagentStop", "stop", "interrupt"}
	hooks := []agentproto.HookInfo{
		{
			Key:         "/Users/game-netease/.codex/hooks.json:session_start:0:0",
			EventName:   "sessionStart",
			HandlerType: "command",
			Command:     "/bin/sh -c 'rex __internal session-start --agent codex 2>/dev/null || true'",
			Source:      "user",
			SourcePath:  "/Users/game-netease/.codex/hooks.json",
			Enabled:     true,
			TrustStatus: agentproto.HookTrustUntrusted,
			CurrentHash: "sha256:rex",
		},
	}
	for _, evName := range events {
		hooks = append(hooks, agentproto.HookInfo{
			Key:         "workstation@codingspace:hooks/hooks.json:" + evName + ":0:0",
			EventName:   evName,
			HandlerType: "command",
			Command:     "\"/Users/game-netease/.codex/plugins/cache/codingspace/workstation/1.0.7/bin/cs-agent-report\" hook codex " + evName,
			Source:      "plugin",
			PluginID:    "workstation@codingspace",
			SourcePath:  "/Users/game-netease/.codex/plugins/cache/codingspace/workstation/1.0.7/hooks/hooks.json",
			Enabled:     true,
			TrustStatus: agentproto.HookTrustModified,
			CurrentHash: "sha256:h/sha256:c",
		})
	}

	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.ReqDeck.HooksPopoverOpen = true
	cacheKey := agentHooksCacheKey(gateway.LocalServerID, agentproto.EngineCodex, projRoot)
	st := ctrl.ensureHooksTargetState(cacheKey, 0)
	st.Loaded = true
	st.UpdatedAt = time.Now()
	st.Result = agentproto.HooksListResult{
		Driver: agentproto.EngineCodex,
		Data: []agentproto.HooksListEntry{
			{Cwd: projRoot, Hooks: hooks},
			{Cwd: "/Users/dev", Hooks: hooks}, // duplicate across cwds must deduplicate to 11
		},
	}

	tx := locales.In("zh-Hans")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		anchor := ui.Box(c.Key("anchor")).Size(640, 48).Background(p.SurfaceSubtle)
		ui.Column(c).Fill().Background(p.Canvas).Padding(24).Justify(ui.End).Children(func() {
			anchor.Children(func() {})
			ctrl.renderAgentHooksPopover(c, AgentComposerDeckArgs{
				T: tTheme, P: p, Tones: tones, M: kit.Metrics(false), Tx: tx, Blk: blk, BlockID: blk.ID, Pv: pv, ProjectRoot: projRoot, effEngine: agentproto.EngineCodex,
			}, gateway.LocalServerID, anchor)
		})
	}, 960, 700, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	for _, want := range []string{
		tx.AgentHooksTitle(),
		tx.AgentHooksTrustAll(),
		tx.AgentHooksStatusUntrusted(),
		tx.AgentHooksStatusModified(),
		"preToolUse",
		"permissionRequest",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in desktop 11-hook popover; texts=%v", want, tt.Texts())
		}
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		f, err := os.Create(filepath.Join(renderDir, "agent-hooks-popover-desktop-11.png"))
		if err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	// Verify error, empty, and loading states cleanly render without panic.
	st.Result = agentproto.HooksListResult{Driver: agentproto.EngineCodex}
	st.Err = "hooks/list unsupported"
	tt.Frame()
	if !tt.HasText("hooks/list unsupported") || tt.HasText(tx.AgentHooksEmpty()) {
		t.Fatalf("expected error without false empty label, texts=%v", tt.Texts())
	}
	st.Err = ""
	tt.Frame()
	if !tt.HasText(tx.AgentHooksEmpty()) {
		t.Fatalf("expected empty message when no error, texts=%v", tt.Texts())
	}
	st.Err = ""
	st.Loaded = false
	st.Loading = true
	tt.Frame()
	if !tt.HasText(tx.AgentHooksLoading()) {
		t.Fatalf("expected loading message, texts=%v", tt.Texts())
	}
}

func TestAgentBlockHooksTargetUsesEngineThreadAndWorktreeCwd(t *testing.T) {
	host := &slashPopupTestHost{fakeChatHost: newFakeChatHost()}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	blk := &kit.UIBlock{
		ID:        "blk-hook-target",
		Kind:      kit.BlockKindAgentChat,
		SessionID: "@host-a/sess-1",
	}
	host.layout.Blocks[blk.ID] = blk
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "@host-a/proj-1", Name: "Repo", RootPath: "/srv/repo"},
		},
		Sessions: []agentproto.Session{
			{
				ID:           "@host-a/sess-1",
				ProjectID:    "@host-a/proj-1",
				WorktreePath: "/srv/repo-wt",
				UserSelection: agentproto.ExecutionProfile{
					Driver: agentproto.DriverClaude,
				},
				ProviderThreads: []agentproto.ProviderThreadBinding{
					{Ref: "pt-1", Driver: agentproto.DriverClaude, NativeThreadID: "claude-thr-1"},
				},
				ActiveThreadRef: "pt-1",
			},
		},
	}

	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.PickerUI.EngineOverride = agentproto.EngineCodex
	sid, engine, rawSessionID, cwd, threadID := ctrl.agentBlockHooksTarget(blk, pv)
	if sid != "host-a" || engine != agentproto.EngineCodex || rawSessionID != "sess-1" || cwd != "/srv/repo-wt" || threadID != "" {
		t.Fatalf("got (%q, %q, %q, %q, %q), want (host-a, codex, sess-1, /srv/repo-wt, \"\")", sid, engine, rawSessionID, cwd, threadID)
	}
}
