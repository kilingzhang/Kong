package explorer

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type (
	jsonlPreviewData = previewfmt.JSONLData
	jsonlEvent       = previewfmt.JSONLEvent
	jsonlUIState     = previewfmt.JSONLUIState
)

func parseJSONLPreview(text string) *jsonlPreviewData { return previewfmt.ParseJSONL(text) }

func (ex *Controller) renderJSONLPreviewView(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, data *jsonlPreviewData, state *jsonlUIState) {
	if state == nil {
		return
	}
	if state.Expanded == nil {
		state.Expanded = make(map[int]bool)
	}
	type jsonlFilterKey struct{ blockID string }
	type jsonlFilterCache struct {
		data   *jsonlPreviewData
		filter int
		events []jsonlEvent
	}
	fc := ui.Local(c.Root(), jsonlFilterKey{blockID: blockID}, func() jsonlFilterCache { return jsonlFilterCache{} })
	if fc.data != data || fc.filter != state.Filter {
		var events []jsonlEvent
		if data != nil {
			for _, ev := range data.Events {
				if state.Filter == 0 || state.Filter == 1 && (ev.Kind == "user" || ev.Kind == "assistant" || ev.Kind == "system") || state.Filter == 2 && ev.Kind == "tool" || state.Filter == 3 && ev.Kind == "error" {
					events = append(events, ev)
				}
			}
		}
		fc.data = data
		fc.filter = state.Filter
		fc.events = events
	}
	events := fc.events
	ui.Column(c.Key("fp-jsonl-" + blockID)).Fill().MinHeight(0).MinWidth(0).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 13).Children(func() {
			labels := []string{tx.FilePreviewJSONLFilterAll(), tx.FilePreviewJSONLFilterMessages(), tx.FilePreviewJSONLFilterTools(), tx.FilePreviewJSONLFilterErrors()}
			items := make([]filePreviewSegItem, len(labels))
			for i, label := range labels {
				items[i] = filePreviewSegItem{key: "fp-jsonl-filter-" + blockID + strconv.Itoa(i), label: label, active: state.Filter == i, onClick: func() { state.Filter = i; state.List = ui.ListState{} }}
			}
			renderFilePreviewModeSeg(c, p, "fp-jsonl-filters-"+blockID, items)
		})
		if len(events) == 0 {
			ex.renderEmptyCard(c, p, tx, kit.FileDocIcon, tx.FilePreviewJSONLEmpty(), "", nil)
			return
		}
		state.List.Label = func(i int) string {
			ev := events[i]
			if ev.Title != "" {
				return ev.Title
			}
			return jsonlRoleLabel(tx, ev.Kind)
		}
		jsonlList := ui.List(c.Key("fp-jsonl-list-"+blockID), &state.List, len(events)).Grow(1).MinHeight(0).MinWidth(0).Selectable()
		ex.host.AttachPanelSelectable(c, previewHostBlockID(blockID), ex.selectionSource(blockID, "file"), jsonlList)
		jsonlList.
			ItemKey(func(i int) any { return events[i].Index }).Rows(func(row ui.ListRow) {
			rc := row.Context
			ev := events[row.Index]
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
			roleLabel := jsonlRoleLabel(tx, ev.Kind)
			title := ev.Title
			if title == roleLabel && ev.Kind != "tool" && ev.Kind != "event" {
				title = ""
			}
			eventRow := ui.Column(rc).FillWidth().MinWidth(0).Padding(0, 13, 8, 13).Children(func() {
				btn := ui.Column(rc.Key("fp-jsonl-event-"+strconv.Itoa(ev.Index))).FillWidth().MinWidth(0).Padding(10, 13).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border)
				btn.Children(func() {
					ui.Column(rc).FillWidth().MinWidth(0).Gap(5).Children(func() {
						ui.Row(rc).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
							if ev.Time != "" {
								ui.Text(rc, ev.Time).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
							}
							kit.RenderToolCardBadge(rc, tone.Alpha(0.10), tone.Alpha(0.22), tone, roleLabel, false)
							if title != "" {
								ui.Text(rc, title).Font(ex.host.UIFontFamily()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
							}
							ui.Box(rc).Grow(1)
							if ev.Tokens > 0 {
								ui.Text(rc, strconv.Itoa(ev.Tokens)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary).SingleLine()
							}
							if ev.Detail != "" {
								chev := "›"
								if state.Expanded[ev.Index] {
									chev = "⌄"
								}
								ui.Text(rc, chev).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine()
							}
						})
						if ev.Text != "" {
							text := ui.Text(rc, ev.Text).Font(ex.host.UIFontFamily()).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(p.Muted).MinWidth(0)
							if !state.Expanded[ev.Index] {
								text.MaxLines(2).Ellipsis("…")
							}
						}
					})
				})
				if state.Expanded[ev.Index] && ev.Detail != "" {
					ui.Column(rc).FillWidth().MinWidth(0).Gap(4).Children(func() {
						ui.Text(rc, "JSON").Font(ex.host.MonoFontFamily()).FontSize(kit.FontMicro).TextColor(p.Tertiary).SingleLine()
						ui.Scroll(rc.Key("fp-jsonl-detail-" + strconv.Itoa(ev.Index))).FillWidth().MaxHeight(300).Children(func() {
							ui.Box(rc).FillWidth().MinWidth(0).Padding(12).Radius(8).Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
								ui.Text(rc, ev.Detail).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).LineHeight(1.5).TextColor(p.Text).MinWidth(0)
							})
						})
					})
				}
			})
			if eventRow.RowClicked() {
				state.Expanded[ev.Index] = !state.Expanded[ev.Index]
			}
		})
		ui.Text(c, tx.FilePreviewJSONLEvents(len(events))).Font(ex.host.UIFontFamily()).FontSize(kit.FontCaption).TextColor(p.Tertiary).Padding(5, 13)
	})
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
