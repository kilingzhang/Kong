package creation

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func TestWorkshopAgentTextUsesSharedMarkdown(t *testing.T) {
	h := newFakeHost()
	var calls []AgentMarkdownOpts
	h.agentMarkdown = func(opts AgentMarkdownOpts) ui.Element {
		calls = append(calls, opts)
		el := ui.Text(cleanAgentLabel(opts.Source()))
		if opts.FontSize > 0 {
			el.Style(s.FontSize(opts.FontSize))
		}
		if opts.FontWeight > 0 {
			el.Style(s.FontWeight(s.Weight(opts.FontWeight)))
		}
		if opts.MaxLines > 0 {
			el.Style(s.MaxLines(opts.MaxLines))
		}
		return el
	}
	u := New(h)
	const (
		featureTitle = "**Ship** `v2`"
		prompt       = "**Dark** mode"
		itemTitle    = "**Fast** path"
	)
	st := kongproto.StatusSnapshot{
		ActiveSlot: kongproto.SlotFactory,
		Features: []kongproto.FeaturePatch{{
			ID: "fp-1", Title: featureTitle, PromptSummary: prompt, BaseVersion: "1.2.3",
		}},
		Versions: []kongproto.SavedVersion{{
			ID: "ver-1", Name: "Named version", BaseVersion: "1.2.3",
			Items: []kongproto.CollectionItem{{ID: "item-1", Title: itemTitle}},
		}},
	}
	u.ExpandedCollectionItems["ver-1"] = true

	tester := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		vc := creationWorkshopViewCtx{
			t: c.Theme(), p: p, card: p.SurfaceRaised, tx: locales.In("en"),
			st: live.Just(st), now: c.Now, busy: live.Just(false), activeItemsCount: live.Just(0), disableMotion: true,
		}
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			u.renderFeaturesSection(vc)
			u.renderCollectionsSection(vc)
		})
	}, 900, 900)
	tester.Frame()

	for _, raw := range []string{featureTitle, prompt, itemTitle, "**Ship**", "`v2`", "**Dark**", "**Fast**"} {
		if tester.HasText(raw) {
			t.Fatalf("raw Markdown %q still shows; texts=%v", raw, tester.Texts())
		}
	}
	for _, rendered := range []string{"Ship", "v2", "Dark", "Fast"} {
		if !tester.HasText(rendered) {
			t.Fatalf("rendered Markdown %q is missing; texts=%v", rendered, tester.Texts())
		}
	}

	var featureTitleCall bool
	for _, call := range calls {
		if call.Source() != featureTitle {
			continue
		}
		featureTitleCall = true
		if !call.Title || call.FontSize != 13 || call.FontWeight != 600 || call.MaxLines != 1 {
			t.Fatalf("feature title must keep its card-header scale: %+v", call)
		}
	}
	if !featureTitleCall {
		t.Fatalf("feature title did not use the title renderer: %+v", calls)
	}
}
