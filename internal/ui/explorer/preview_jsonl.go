package explorer

import (
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type (
	jsonlPreviewData = previewfmt.JSONLData
	jsonlEvent       = previewfmt.JSONLEvent
	jsonlUIState     = previewfmt.JSONLUIState
)

func parseJSONLPreview(text string) *jsonlPreviewData { return previewfmt.ParseJSONL(text) }

// jsonlPicks are the kinds of events that can be shown alone, in the order of
// the switch above them; the first shows all.
var jsonlPicks = [][]string{nil, {"user", "assistant", "system"}, {"tool"}, {"error"}}

// jsonlEvents are the events of data that filter lets through.
func jsonlEvents(data *jsonlPreviewData, filter int) []jsonlEvent {
	if data == nil {
		return nil
	}
	if filter == 0 {
		return data.Events
	}
	var picked []jsonlEvent
	for _, ev := range data.Events {
		if slices.Contains(jsonlPicks[filter], ev.Kind) {
			picked = append(picked, ev)
		}
	}
	return picked
}

// jsonl shows a log of an agent as the events in it.
func (d *preview) jsonl() {
	p, tx, state := d.p, d.tx, &d.fp.richView.jsonlUI
	type shown struct {
		data   *jsonlPreviewData
		filter int
		scroll *ui.ScrollState
	}
	ui.Column().Key("fp-jsonl-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Padding(8, 13)).Children(func() {
			d.modeSwitch("fp-jsonl-filters-", func() {
				for i, label := range []string{tx.FilePreviewJSONLFilterAll(), tx.FilePreviewJSONLFilterMessages(), tx.FilePreviewJSONLFilterTools(), tx.FilePreviewJSONLFilterErrors()} {
					d.mode("fp-jsonl-filter-"+strconv.Itoa(i)+"-", label, func() bool { return state.Filter == i }, func() {
						state.Filter, state.Scroll = i, new(ui.ScrollState)
					})
				}
			})
		})
		ui.DynamicOn(live.Of(func() shown { return shown{d.fp.richView.jsonlData, state.Filter, state.Scroll} }), func(now shown) {
			events := jsonlEvents(now.data, now.filter)
			if len(events) == 0 {
				kit.RenderFilePreviewEmptyCard(p, kit.FileDocIcon, tx.FilePreviewJSONLEmpty(), "", nil)
				return
			}
			list := ui.List(events, func(ev jsonlEvent) int { return ev.Index }, func(ev jsonlEvent, r ui.ListRow) { d.jsonlEvent(ev, r) }).
				EstimatedRowHeight(80).RowLabel(func(ev jsonlEvent) string { return kit.FirstNonEmptyString(ev.Title, jsonlRoleLabel(tx, ev.Kind)) }).
				Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
			d.reads(list.Key("fp-jsonl-list-"+d.id).TrackScroll(now.scroll), "file")
			ui.Text(tx.FilePreviewJSONLEvents(len(events))).Style(d.uiFont(), s.FontSize(kit.FontCaption), s.TextColor(p.Tertiary), s.Padding(5, 13), s.NoShrink(true))
		})
	})
}

// jsonlEvent is one line of the log. A press shows all that it holds.
func (d *preview) jsonlEvent(ev jsonlEvent, r ui.ListRow) {
	p, state := d.p, &d.fp.richView.jsonlUI
	tone := p.Muted
	switch ev.Kind {
	case "user":
		tone = p.Accent
	case "assistant":
		tone = p.Info
	case "tool":
		tone = p.Success
	case "error":
		tone = p.Danger
	}
	role, title := jsonlRoleLabel(d.tx, ev.Kind), ev.Title
	if title == role && ev.Kind != "tool" && ev.Kind != "event" {
		title = ""
	}
	open := live.Of(func() bool { return state.Expanded[ev.Index] })
	r.Element().OnClick(func() { state.Expanded[ev.Index] = !state.Expanded[ev.Index] })
	if ev.Detail != "" {
		r.Element().Expanded(open)
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 13, 8, 13)).Children(func() {
		ui.Column().Style(s.MinWidth(0), s.Padding(10, 13), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border)).Children(func() {
			ui.Row().Style(s.MinWidth(0), s.Gap(8)).Children(func() {
				if ev.Time != "" {
					line(ev.Time, kit.FontCaption, d.monoFont(), s.TextColor(p.Tertiary), s.NoShrink(true))
				}
				kit.RenderToolCardBadge(tone.Alpha(0.10), tone.Alpha(0.22), tone, role, false)
				if title != "" {
					line(title, kit.FontLabel, d.uiFont(), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.MinWidth(0))
				}
				ui.Box().Style(s.Grow(1))
				if ev.Tokens > 0 {
					line(strconv.Itoa(ev.Tokens), kit.FontCaption, d.monoFont(), s.TextColor(p.Tertiary), s.NoShrink(true))
				}
				if ev.Detail != "" {
					line(foldMark(open), kit.FontLabel, s.TextColor(p.Tertiary), s.NoShrink(true))
				}
			})
			if ev.Text != "" {
				ui.Text(ev.Text).Style(d.uiFont(), s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(p.Muted), s.MinWidth(0),
					s.MaxLines(live.Of(func() int { return pick(open(), 0, 2) })))
			}
		})
		live.Show(func() bool { return open() && ev.Detail != "" }, func() {
			ui.Column().Style(s.MinWidth(0), s.Gap(4)).Children(func() {
				line("JSON", kit.FontMicro, d.monoFont(), s.TextColor(p.Tertiary))
				ui.ScrollView().Key("fp-jsonl-detail-"+strconv.Itoa(ev.Index)).Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
					ui.Text(ev.Detail).Style(d.monoFont(), s.FontSize(kit.FontCaption), s.LineHeight(1.5), s.TextColor(p.Text), s.Width(s.Fill), s.MinWidth(0),
						s.Padding(12), s.Radius(8), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border))
				})
			})
		})
	})
}

// foldMark points down at what is open, and at what a press opens.
func foldMark(open func() bool) func() string {
	return func() string { return pick(open(), "⌄", "›") }
}

func jsonlRoleLabel(tx locales.Messages, kind string) string {
	switch kind {
	case "user":
		return tx.FilePreviewJSONLRoleUser()
	case "assistant":
		return tx.FilePreviewJSONLRoleAssistant()
	case "tool":
		return tx.FilePreviewJSONLRoleTool()
	case "system":
		return tx.FilePreviewJSONLRoleSystem()
	case "error":
		return tx.FilePreviewJSONLRoleError()
	default:
		return tx.FilePreviewJSONLRoleEvent()
	}
}
