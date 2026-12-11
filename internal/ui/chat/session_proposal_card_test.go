package chat

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSessionProposalCardRendersTLDRThroughMarkdown(t *testing.T) {
	tx := locales.In("en")
	var calls []struct {
		src      string
		maxLines int
	}
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		RenderSessionProposalCard(c, SessionProposalCardOpts{
			Palette: p,
			Tones:   kit.AgentChatTones(0, c.Theme(), p),
			Tx:      tx,
			ItemKey: "proposal-1",
			Proposal: &agentproto.SessionProposalMeta{
				ProposalID: "proposal-1",
				Status:     agentproto.SessionProposalPending,
				Title:      "**Plan** title",
				TLDR:       "**Bold token** and `code token`",
			},
			RenderMarkdown: func(mc *ui.Context, src string, tone ui.Color, maxLines int) ui.Element {
				calls = append(calls, struct {
					src      string
					maxLines int
				}{src: src, maxLines: maxLines})
				rendered := strings.NewReplacer("**", "", "`", "").Replace(src)
				return ui.Text(mc.Key("rendered-"+src), rendered)
			},
		})
	}, 520, 300)
	tester.Frame()

	// A tester frame measures and paints, so each element can reach the
	// renderer more than once. Compare the distinct requests in order.
	var unique []struct {
		src      string
		maxLines int
	}
	seen := make(map[struct {
		src      string
		maxLines int
	}]bool)
	for _, call := range calls {
		key := struct {
			src      string
			maxLines int
		}{call.src, call.maxLines}
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, call)
	}
	if len(unique) != 2 || unique[0].src != "**Plan** title" || unique[0].maxLines != 1 ||
		unique[1].src != "**Bold token** and `code token`" || unique[1].maxLines != 4 {
		t.Fatalf("proposal prose did not reach the Markdown renderer with the expected bounds: %+v", calls)
	}
	if !tester.HasText("Plan title") {
		t.Fatalf("rendered proposal title is missing; texts=%v", tester.Texts())
	}
	if !tester.HasText("Bold token and code token") {
		t.Fatalf("rendered TLDR is missing; texts=%v", tester.Texts())
	}
	if tester.HasText("**Plan** title") {
		t.Fatalf("raw proposal title still shows; texts=%v", tester.Texts())
	}
	if tester.HasText("**Bold token** and `code token`") {
		t.Fatalf("raw proposal TLDR still shows; texts=%v", tester.Texts())
	}
}

func TestSessionProposalCardHidesSessionReferenceWireText(t *testing.T) {
	tx := locales.In("en")
	var sources []string
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		RenderSessionProposalCard(c, SessionProposalCardOpts{
			Palette: p,
			Tones:   kit.AgentChatTones(0, c.Theme(), p),
			Tx:      tx,
			ItemKey: "proposal-ref",
			Proposal: &agentproto.SessionProposalMeta{
				ProposalID: "proposal-ref",
				Status:     agentproto.SessionProposalPending,
				Title:      "排查 " + testSessionReferenceWire,
				TLDR:       "对比 " + testSessionReferenceWire + " 的日志",
			},
			RenderMarkdown: func(mc *ui.Context, src string, tone ui.Color, maxLines int) ui.Element {
				sources = append(sources, src)
				return ui.Text(mc.Key("rendered-"+src), src)
			},
		})
	}, 520, 300)
	tester.Frame()

	if tester.HasText("session_") {
		t.Fatalf("proposal card leaked wire text; texts=%v sources=%v", tester.Texts(), sources)
	}
	if !tester.HasText("排查 排查设备卡死") || !tester.HasText("对比 排查设备卡死 的日志") {
		t.Fatalf("proposal card does not show the referenced session titles; texts=%v", tester.Texts())
	}
}

func TestSessionProposalCardStatesAndClicks(t *testing.T) {
	tx := locales.In("en")

	var startedID, dismissedID, openedID string
	pending := &agentproto.SessionProposalMeta{
		ProposalID:  "prop-1",
		Title:       "Fix flaky worktree test",
		TLDR:        "Noticed an intermittent timeout in worktree setup tests; spin up a dedicated session to isolate and fix it.",
		ProjectRoot: "/Users/dev/Kong",
		UseWorktree: true,
		BranchName:  "fix/worktree-flake",
		Status:      agentproto.SessionProposalPending,
	}
	started := &agentproto.SessionProposalMeta{
		ProposalID:       "prop-2",
		Title:            "Audit dead RPC handlers",
		TLDR:             "Check unused handlers flagged by archlint.",
		Status:           agentproto.SessionProposalStarted,
		CreatedSessionID: "sess-created-99",
	}
	dismissed := &agentproto.SessionProposalMeta{
		ProposalID: "prop-3",
		Title:      "Refactor old script",
		TLDR:       "No longer needed after cleanup.",
		Status:     agentproto.SessionProposalDismissed,
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("proposal-card-harness")).Fill().Padding(16).Gap(12).Background(p.Canvas).Children(func() {
			RenderSessionProposalCard(c, SessionProposalCardOpts{
				Palette: p, Tones: tones, Tx: tx, ItemKey: "p1", Proposal: pending,
				OnStart:   func(id string) { startedID = id },
				OnDismiss: func(id string) { dismissedID = id },
			})
			RenderSessionProposalCard(c, SessionProposalCardOpts{
				Palette: p, Tones: tones, Tx: tx, ItemKey: "p2", Proposal: started,
				OnOpenSession: func(id string) { openedID = id },
			})
			RenderSessionProposalCard(c, SessionProposalCardOpts{
				Palette: p, Tones: tones, Tx: tx, ItemKey: "p3", Proposal: dismissed,
			})
		})
	}, 640, 440)
	tester.Frame()

	if err := tester.Click(tx.SessionProposalStart()); err != nil {
		t.Fatalf("failed to click Start session button: %v", err)
	}
	if startedID != "prop-1" {
		t.Fatalf("expected startedID=prop-1, got %q", startedID)
	}
	if err := tester.Click(tx.SessionProposalDismiss()); err != nil {
		t.Fatalf("failed to click Dismiss button: %v", err)
	}
	if dismissedID != "prop-1" {
		t.Fatalf("expected dismissedID=prop-1, got %q", dismissedID)
	}
	if err := tester.Click(tx.SessionProposalOpen()); err != nil {
		t.Fatalf("failed to click Open session button: %v", err)
	}
	if openedID != "sess-created-99" {
		t.Fatalf("expected openedID=sess-created-99, got %q", openedID)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			dark bool
		}{
			{"session_proposal_cards_light.png", false},
			{"session_proposal_cards_dark.png", true},
		} {
			tester.SetDark(tc.dark)
			tester.Frame()
			f, err := os.Create(filepath.Join(dir, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tester.Image()); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}

	var busyClicks int
	busyTester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		RenderSessionProposalCard(c, SessionProposalCardOpts{
			Palette: p, Tones: tones, Tx: tx, ItemKey: "busy",
			Proposal:   pending,
			BusyAction: "starting",
			OnStart:    func(string) { busyClicks++ },
			OnDismiss:  func(string) { busyClicks++ },
		})
	}, 640, 180)
	busyTester.Frame()
	if !busyTester.HasText(tx.SessionProposalStarting()) {
		t.Fatalf("expected %q while starting, got %v", tx.SessionProposalStarting(), busyTester.Texts())
	}
	_ = busyTester.Click(tx.SessionProposalStarting())
	_ = busyTester.Click(tx.SessionProposalDismiss())
	if busyClicks != 0 {
		t.Fatalf("expected zero clicks while proposal action busy, got %d", busyClicks)
	}
}

func TestIsUntouchedEmptySessionPreservesSpawnedChild(t *testing.T) {
	emptyRoot := agentproto.Session{
		ID:      "sess-empty",
		Status:  "idle",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
	}
	if !IsUntouchedEmptySession(emptyRoot) {
		t.Fatalf("expected bare empty idle session to be treated as untouched")
	}
	for _, tc := range []struct {
		name    string
		lineage agentproto.SessionLineage
	}{
		{"spawned", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "sess-parent"}},
		{"forked", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "sess-parent"}},
		{"wake", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: "sess-parent"}},
	} {
		sess := emptyRoot
		sess.Lineage = tc.lineage
		if IsUntouchedEmptySession(sess) {
			t.Fatalf("%s child with empty title should not be hidden by IsUntouchedEmptySession", tc.name)
		}
	}
}
