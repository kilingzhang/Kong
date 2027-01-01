package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// threadPicks are the chats of a long list that are ticked.
type threadPicks map[string]bool

func (k *threadPicks) set(id string, on bool) {
	switch {
	case !on:
		delete(*k, id)
	case *k == nil:
		*k = threadPicks{id: true}
	default:
		(*k)[id] = true
	}
}

func (k threadPicks) drop(ids ...string) {
	for _, id := range ids {
		delete(k, id)
	}
}

// of are the ticked ones among ids, in their order.
func (k threadPicks) of(ids []string) []string {
	if len(k) == 0 {
		return nil
	}
	out := make([]string, 0, len(k))
	for _, id := range ids {
		if k[id] {
			out = append(out, id)
		}
	}
	return out
}

// keep takes the tick from all but ids.
func (k *threadPicks) keep(ids []string) {
	kept := make(threadPicks, len(*k))
	for _, id := range k.of(ids) {
		kept[id] = true
	}
	*k = kept
}

// tick is the box that ticks a chat, and all the one for every chat of a list.
func (k *threadPicks) tick(key, label string, p kit.Palette, id string) ui.Element {
	return kit.SettingsCheckbox(key, live.Via(func() bool { return (*k)[id] }, func(on bool) { k.set(id, on) }), label, p)
}

func (k *threadPicks) all(key, label string, p kit.Palette, ids func() []string) ui.Element {
	return kit.SettingsCheckbox(key, live.Via(func() bool {
		all := ids()
		return len(all) > 0 && len(k.of(all)) == len(all)
	}, func(on bool) {
		for _, id := range ids() {
			k.set(id, on)
		}
	}), label, p)
}

// threadSearch is the field above a long list of chats.
type threadSearch struct {
	key, label, hint, clear string
	query                   *string
	changed                 func()
}

func (f threadSearch) show(p kit.Palette) {
	ui.Row().Key(f.key+"-row").Style(style.Width(style.Fill), style.Gap(8), style.Margin(0, 0, 10, 0)).Children(func() {
		kit.SearchIcon.StandardView(p.Muted).Style(style.NoShrink(true))
		kit.SettingsTextField(f.key, live.Field(func() *string { return f.query }), f.label, f.hint, 0).OnChange(f.changed).Style(style.Grow(1))
		live.Show(func() bool { return *f.query != "" }, func() {
			kit.SettingsIconButton(f.key+"-clear", p, f.clear, kit.CloseIcon).OnClick(func() {
				*f.query = ""
				f.changed()
			})
		})
	})
}

// threadRows are the lines of a card with many chats, and a rule between them.
// Those near what shows of the page are made.
func threadRows[T any](p kit.Palette, items func() []T, key func(T) string, row func(id string, item func() T)) {
	kit.NearRows(items, key, 53, 0, func(id string, item func() T) {
		live.Show(func() bool { all := items(); return len(all) > 0 && key(all[0]) != id }, func() { kit.SettingsRule(p) })
		row(id, item)
	})
}

// threadName is the title of a chat in plain words.
func (s *Controller) threadName(title string) string {
	if name := cleanAgentLabel(title); name != "" {
		return name
	}
	return s.host.Tx().AgentUntitledSession()
}

// threadLines are the title of a chat, as its agent wrote it, and about below.
func (s *Controller) threadLines(p kit.Palette, title string, about func() string) ui.Element {
	return ui.Column().Style(style.MinWidth(0), style.Gap(2)).Children(func() {
		s.agentTitle(AgentMarkdownOpts{Source: title, FontSize: kit.FontBody, FontWeight: kit.WeightRegular, MaxLines: 1, Tone: p.Text}, s.threadName(title))
		kit.SomeText(about, style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.MinWidth(0))
	})
}

// failedRow says in a card why something could not be read, with a button to try
// again.
func failedRow(p kit.Palette, why func() string, key, again string, busy func() bool, retry func()) {
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(9, 0), style.Gap(10)).Children(func() {
		ui.Text(live.Of(why)).Style(style.FontSize(kit.FontBody), style.LineHeight(1.45), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(0)).Selectable()
		kit.SettingsButton(key, p, again).Disabled(live.Of(busy)).OnClick(retry)
	})
}
