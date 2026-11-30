package creation

import (
	"encoding/json"
	"testing"

	"kong/internal/kongproto"
	"kong/locales"
)

func TestBuildIDFormattingAndSlotLabels(t *testing.T) {
	if got := shortCreationBuildID("sd-20261116-061415-146f5f30"); got != "sd-146f5f30" {
		t.Fatalf("shortCreationBuildID = %q, want sd-146f5f30", got)
	}
	if got := shortCreationBuildID("b-8f2a10"); got != "b-8f2a10" {
		t.Fatalf("shortCreationBuildID unexpected change: %q", got)
	}

	tx := locales.In("en")
	if got := creationSlotLabel(tx, kongproto.StatusSnapshot{ActiveSlot: kongproto.SlotFactory}); got != tx.CreationSlotFactory() {
		t.Fatalf("factory slot label = %q, want %q", got, tx.CreationSlotFactory())
	}
	if got := creationSlotLabel(tx, kongproto.StatusSnapshot{ActiveSlot: kongproto.SlotA, ActiveVersionName: "Custom Look"}); got != "Custom Look" {
		t.Fatalf("named slot label = %q", got)
	}
	if got := creationWorkingBaseText(tx, kongproto.StatusSnapshot{WorkingVersionName: "Alpha", WorktreeDirty: true}); got != tx.CreationWorkingBaseModified("Alpha") {
		t.Fatalf("working base dirty = %q", got)
	}

	prompt, action, srcOnly := creationSetupPromptAndAction(tx, kongproto.StatusSnapshot{ToolchainReady: false, RepoReady: false})
	if prompt != tx.CreationSetupAllNeeded() || action != tx.CreationSetupAllBtn() || srcOnly {
		t.Fatalf("setup prompt/action unexpected: prompt=%q action=%q srcOnly=%v", prompt, action, srcOnly)
	}
}

func TestHeaderLayoutAndXMLPlist(t *testing.T) {
	wide := ComputeHeaderLayout(800, true, true, false)
	if !wide.ShowStatusPill || !wide.ShowStatusText || !wide.ShowInlineActions || !wide.ShowInlineTimeline {
		t.Fatalf("expected wide header layout flags set, got %+v", wide)
	}
	narrow := ComputeHeaderLayout(220, true, false, false)
	if !narrow.ShowStatusPill || narrow.ShowInlineActions {
		t.Fatalf("expected narrow header layout to hide inline actions, got %+v", narrow)
	}

	plist := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>CFBundleIdentifier</key><string>app.kong.test</string>
	<key>KongWithE2E</key><true/>
	<key>KongReleaseBuild</key><false/>
</dict></plist>`)
	dict := parseXMLPlistDict(plist)
	if dict["CFBundleIdentifier"] != "app.kong.test" || dict["KongWithE2E"] != "true" || dict["KongReleaseBuild"] != "false" {
		t.Fatalf("parseXMLPlistDict unexpected: %+v", dict)
	}

	if got := formatClipboardLog("err line\nmore", "err line"); got != "err line\nmore" {
		t.Fatalf("formatClipboardLog dedup failed: %q", got)
	}
}

func TestControllerEventAndSlotSwitchHook(t *testing.T) {
	h := newFakeHost()
	h.stateDir = t.TempDir()
	h.modeEnabled = true
	c := New(h)

	raw, _ := json.Marshal(kongproto.StatusSnapshot{
		ActiveSlot: kongproto.SlotA,
		BuildError: "compile error",
	})
	c.HandleEvent(raw)
	if !c.Loaded || !c.BannerLogExpanded || h.openedPopover != 1 {
		t.Fatalf("HandleEvent state unexpected: loaded=%v logExp=%v pop=%d", c.Loaded, c.BannerLogExpanded, h.openedPopover)
	}

	var gotPlan SwitchPlan
	c.SlotSwitchHook = func(p SwitchPlan) error {
		gotPlan = p
		return nil
	}
	if err := c.SwitchSlot(kongproto.SlotB, "build-2", "test", true); err != nil {
		t.Fatalf("SwitchSlot failed: %v", err)
	}
	if gotPlan.TargetSlot != kongproto.SlotB || !gotPlan.ServerChanged || !gotPlan.ServerStopped || h.stoppedServer != 1 {
		t.Fatalf("unexpected SwitchPlan: %+v stopped=%d", gotPlan, h.stoppedServer)
	}
}
