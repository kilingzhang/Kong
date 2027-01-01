package explorer

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type (
	configPreviewData = previewfmt.ConfigData
	configNode        = previewfmt.ConfigNode
	configUIState     = previewfmt.ConfigUIState
	envPreviewData    = previewfmt.EnvData
	envUIState        = previewfmt.EnvUIState
)

const hiddenValue = "••••••"

func parseConfigPreview(text, path string) *configPreviewData {
	return previewfmt.ParseConfig(text, path)
}
func loadPlistPreview(path string) *configPreviewData { return previewfmt.LoadPlist(path) }
func parseEnvPreview(text string) *envPreviewData     { return previewfmt.ParseEnv(text) }

// openedAtFirst are the parts of a small settings file that show at once: the
// first two levels.
func openedAtFirst(data *configPreviewData) map[string]bool {
	open := make(map[string]bool)
	if data == nil || data.KeyCount > 100 {
		return open
	}
	var into func([]configNode, string, int)
	into = func(nodes []configNode, parent string, depth int) {
		for i, n := range nodes {
			if at := parent + "/" + strconv.Itoa(i) + ":" + n.Key; depth <= 1 {
				open[at] = true
				into(n.Children, at, depth+1)
			}
		}
	}
	into(data.Root, "", 0)
	return open
}

// config shows a settings file as a tree of its keys.
func (d *preview) config() {
	p, tx, state := d.p, d.tx, &d.fp.richView.configUI
	live.View(func() {
		data := live.Which(func() *configPreviewData { return d.fp.richView.configData })
		if data == nil || data.Err != "" || len(data.Root) == 0 {
			why := tx.FilePreviewConfigEmpty()
			if data != nil && data.Err != "" {
				why = data.Err
			}
			kit.RenderFilePreviewEmptyCard(p, kit.ConfigIcon, kit.RemotePathBase(d.fp.path), why, nil)
			return
		}
		ui.Column().Key("fp-config-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(12), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(10), s.NoShrink(true)).Children(func() {
				d.formatBadge(data.Format)
				line(tx.FilePreviewStatusKeys(data.KeyCount), kit.FontCaption, d.monoFont(), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Box().Style(s.Grow(1))
				if data.HasSensitive {
					d.revealButton("fp-config-reveal-", func() bool { return state.Reveal }, func() { state.Reveal = !state.Reveal })
				}
			})
			rows := live.Memo(func() []previewfmt.ConfigVisibleRow { return previewfmt.ConfigVisibleNodes(data.Root, state.Expanded) })
			list := live.List(rows, func(r previewfmt.ConfigVisibleRow) string { return r.Path }, func(r previewfmt.ConfigVisibleRow, at ui.ListRow) { d.configRow(r, at) }).
				RowHeight(28).Style(s.Grow(1), s.MinHeight(0))
			d.reads(list.Key("fp-config-list-"+d.id).TrackScroll(state.Scroll), "file")
		})
	})
}

func (d *preview) configRow(r previewfmt.ConfigVisibleRow, at ui.ListRow) {
	p, state, n := d.p, &d.fp.richView.configUI, r.Node
	opens := n.Kind == "object" || n.Kind == "array"
	open := live.Of(func() bool { return state.Expanded[r.Path] })
	mark := func() string { return " " }
	at.Element().Label(n.Key)
	if opens {
		mark = foldMark(open)
		at.Element().Expanded(open).OnClick(func() { state.Expanded[r.Path] = !state.Expanded[r.Path] })
	}
	value := previewfmt.ConfigDisplayValue(n.Value)
	switch n.Kind {
	case "object":
		value = "{…}"
	case "array":
		value = "[" + strconv.Itoa(len(n.Children)) + "]"
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(28), s.PaddingX(8+float32(r.Depth)*16), s.Gap(6)).Children(func() {
		line(mark, kit.FontLabel, s.Width(12), s.NoShrink(true), s.TextColor(p.Muted))
		line(n.Key, kit.FontLabel, d.monoFont(), s.TextColor(p.Accent), s.MinWidth(0))
		line(":", kit.FontLabel, s.TextColor(p.Tertiary), s.NoShrink(true))
		line(live.Of(func() string { return pick(n.Sensitive && !state.Reveal, hiddenValue, value) }), kit.FontLabel,
			d.monoFont(), s.FontFeatures("tnum"), s.TextColor(p.Text), s.MinWidth(0))
	})
}

// env shows the variables that a file sets.
func (d *preview) env() {
	p, tx, state := d.p, d.tx, &d.fp.richView.envUI
	live.View(func() {
		data := live.Which(func() *envPreviewData { return d.fp.richView.envData })
		if data == nil || len(data.Entries) == 0 {
			kit.RenderFilePreviewEmptyCard(p, kit.EnvIcon, "ENV", tx.FilePreviewEnvEmpty(), nil)
			return
		}
		keyW := envKeyWidth(data)
		rows := make([]int, len(data.Entries))
		for i := range rows {
			rows[i] = i
		}
		ui.Column().Key("fp-env-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.Padding(12), s.Gap(8), s.Radius(13), s.Background(p.SurfaceSubtle),
			s.BorderWidth(0.5), s.BorderColor(p.Border)).Children(func() {
			ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
				d.formatBadge("ENV")
				line(tx.FilePreviewStatusKeys(data.KeyCount), kit.FontCaption, d.monoFont(), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.NoShrink(true))
				ui.Box().Style(s.Grow(1))
				d.revealButton("fp-env-reveal-", func() bool { return state.RevealAll }, func() { state.RevealAll = !state.RevealAll; clear(state.Reveal) })
			})
			live.From(func() bool { return d.fp.git.Tracked }, func(tracked bool) {
				icon, tone, label := kit.GitIcon, p.Muted, tx.FilePreviewEnvUntracked()
				if tracked {
					icon, tone, label = kit.StatusErrorIcon, p.Danger, tx.FilePreviewEnvTracked()
				}
				ui.Row().Style(s.Gap(5), s.NoShrink(true)).Children(func() {
					icon.StandardView(tone)
					line(label, kit.FontCaption, s.TextColor(tone), s.MinWidth(0))
				})
			})
			list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { d.envRow(i, data.Entries[i], keyW) }).
				EstimatedRowHeight(29).RowStyle(s.PaddingBottom(4)).Style(s.Grow(1), s.MinHeight(0))
			d.reads(list.Key("fp-env-scroll-"+d.id).TrackScroll(state.Scroll), "file")
		})
	})
}

// envKeyWidth is the width of the names, one below the other.
func envKeyWidth(data *envPreviewData) (w float32) {
	for _, e := range data.Entries {
		if !e.IsComment {
			w = max(w, float32(len([]rune(e.Key)))*8.6+4)
		}
	}
	return min(w, 150)
}

func (d *preview) envRow(i int, e previewfmt.EnvEntry, keyW float32) {
	p, state := d.p, &d.fp.richView.envUI
	shown := func(text string) func() string {
		return live.Of(func() string { return pick(e.Sensitive && !state.RevealAll && !state.Reveal[i], hiddenValue, text) })
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(25), s.Gap(8)).Children(func() {
		if e.IsComment {
			line(e.Comment, kit.FontCaption, d.monoFont(), s.Italic(true), s.TextColor(p.Muted), s.MinWidth(0))
			return
		}
		line(e.Key, kit.FontLabel, d.monoFont(), s.Width(keyW), s.NoShrink(true), s.TextColor(p.Accent))
		ui.Text("=").Style(s.TextColor(p.Tertiary), s.NoShrink(true))
		line(shown(previewfmt.ConfigDisplayValue(e.Value)), kit.FontLabel, d.monoFont(), s.FontFeatures("tnum"), s.TextColor(p.Text), s.MinWidth(0))
		if e.Comment != "" {
			line(shown(e.Comment), kit.FontCaption, s.Italic(true), s.TextColor(p.Muted))
		}
	})
}

// revealButton shows the values that look like secrets, and hides them again.
func (d *preview) revealButton(key string, shown func() bool, flip func()) {
	p, tx := d.p, d.tx
	label := live.Of(func() string { return pick(shown(), tx.FilePreviewConfigHide(), tx.FilePreviewConfigReveal()) })
	ui.ButtonBase().Key(key+d.id).Label(label).Style(s.Height(22), s.Padding(0, 8), s.Radius(5), s.NoShrink(true), kit.Hovered(s.Background(p.Hover))).
		OnClick(flip).Children(func() { line(label, kit.FontCaption, s.TextColor(p.Muted)) })
}

func (d *preview) formatBadge(label string) {
	line(label, kit.FontMicro, s.FontWeight(kit.WeightStrong), s.TextColor(d.p.AccentOnContainer), s.Background(d.p.AccentContainer),
		s.Padding(2, 7), s.Radius(5), s.NoShrink(true))
}
