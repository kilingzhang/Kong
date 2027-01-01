package toolcards

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSchedulerEventCardRendersMarkdownTitle(t *testing.T) {
	const title = "**Ship** `v2` release"
	for _, tc := range []struct {
		name      string
		eventKind string
		detail    string
	}{
		{name: "title only", eventKind: "stall_timeout"},
		{name: "title with preview", eventKind: agentproto.EventKindProviderSwitch, detail: "Checked **lint** and `tests`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := NewController(nil)
			tester := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				opts := &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())}
				ctrl.RenderSchedulerEventCard(c, SchedulerEventCardArgs{
					T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p),
					Tx:            locales.In("en"),
					BlockID:       "blk-sched-md",
					ProseMdOpts:   opts,
					PreviewMdOpts: opts,
					Item: &Item{
						ID:   "evt-1",
						Kind: "scheduler_event",
						SchedulerEvent: &agentproto.SchedulerEventMeta{
							EventKind: tc.eventKind,
							Title:     title,
							Detail:    tc.detail,
						},
					},
				})
			}, 680, 160)
			tester.Frame()

			for _, raw := range []string{title, "**Ship**", "`v2`", "**lint**", "`tests`"} {
				if tester.HasText(raw) {
					t.Fatalf("raw Markdown %q still shows; texts=%v", raw, tester.Texts())
				}
			}
			for _, rendered := range []string{"Ship", "v2", "lint", "tests"} {
				if tc.detail == "" && (rendered == "lint" || rendered == "tests") {
					continue
				}
				if !tester.HasText(rendered) {
					t.Fatalf("rendered Markdown %q is missing; texts=%v", rendered, tester.Texts())
				}
			}

			var headerFound bool
			for _, info := range tester.AccessAll() {
				if info.Role != ui.RoleButton {
					continue
				}
				if strings.Contains(info.Name, "**") || strings.Contains(info.Name, "`") {
					t.Fatalf("accessibility label keeps Markdown markers: %q", info.Name)
				}
				if info.Name == "Ship v2 release" {
					headerFound = true
				}
			}
			if !headerFound {
				t.Fatalf("missing cleaned header accessibility label; access=%+v", tester.AccessAll())
			}
		})
	}
}

func TestSchedulerEventProviderSwitchTruncatesLongTransitionPill(t *testing.T) {
	const longModel = "google-ai-ultra/gemini-4-hydra-very-long-model-name"
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		opts := &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())}
		ctrl := NewController(nil)
		ui.Column(c).Width(362).Padding(0, 14).Children(func() {
			ctrl.RenderSchedulerEventCard(c, SchedulerEventCardArgs{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p),
				Tx:            locales.In("en"),
				BlockID:       "blk-sched-switch",
				ProseMdOpts:   opts,
				PreviewMdOpts: opts,
				Item: &Item{
					ID:   "evt-switch",
					Kind: "scheduler_event",
					SchedulerEvent: &agentproto.SchedulerEventMeta{
						EventKind: agentproto.EventKindProviderSwitch,
						Title:     "Switched from Antigravity to Pi",
						ToPhase:   agentproto.EnginePi,
						ToSlot:    longModel,
					},
				},
			})
		})
	}, 390, 120)
	tester.Frame()

	pill, ok := tester.Find(longModel)
	if !ok {
		t.Fatalf("missing transition label; texts=%v", tester.Texts())
	}
	if pill.X+pill.W > 362-14-10+1 {
		t.Fatalf("transition label overflowed card right padding: pill=%+v", pill)
	}
}
