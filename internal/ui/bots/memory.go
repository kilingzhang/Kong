package bots

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The memory page: what the Bot picked up about the user and the people around
// them. Each thing can be forgotten, and a person's file opened.

// memoryState is what a Bot's page knows of its memory.
type memoryState struct {
	data    agentproto.BotMemoriesResult
	loaded  bool
	failed  bool
	have    string // what the data was loaded for
	loading bool
	query   string
}

// memorySearchFrom is from how many memories on they can be searched.
const memorySearchFrom = 10

// loadMemory keeps the page up to date. A Bot saves what it heard a while after
// the talk, so an open page looks again each minute.
func (v *profile) loadMemory() {
	e, m := v.bot(), &v.st.memory
	want := time.UnixMilli(e.LatestAtMs).String()
	if v.st.sub == subMemory {
		want += ui.Current().Now().Format("15:04")
		live.Again(time.Minute)
	}
	if m.loading || m.have == want || e.Offline {
		return
	}
	m.loading = true
	v.ctl.host.Bots().MemoriesAsync(e.ServerID, e.ID, func(d agentproto.BotMemoriesResult, err error) {
		m.loading, m.have, m.failed = false, want, err != nil
		if err == nil {
			m.data, m.loaded = d, true
		}
	})
}

// memoryGist is how much a Bot remembers.
func memoryGist(tx locales.Messages, d agentproto.BotMemoriesResult) string {
	n := len(d.Memories)
	for _, p := range d.People {
		n += len(p.Facts)
	}
	if n == 0 {
		return tx.BotsMemoryNothing()
	}
	return tx.BotsMemoryCount(n)
}

// foundMemories is what the search asks for, all of it without one.
type foundMemories struct {
	lasting, passing []agentproto.BotMemory
	people           []agentproto.BotPerson
	none             bool // the search finds nothing
}

func (m *memoryState) found() foundMemories {
	query := strings.ToLower(strings.TrimSpace(m.query))
	fits := func(text string) bool { return strings.Contains(strings.ToLower(text), query) }
	var out foundMemories
	for _, x := range m.data.Memories {
		switch {
		case !fits(x.Content):
		case x.Temporary:
			out.passing = append(out.passing, x)
		default:
			out.lasting = append(out.lasting, x)
		}
	}
	for _, x := range m.data.People {
		if fits(x.Name + " " + strings.Join(x.Facts, " ")) {
			out.people = append(out.people, x)
		}
	}
	out.none = query != "" && len(out.lasting)+len(out.passing)+len(out.people) == 0
	return out
}

func (v *profile) renderMemoryPage() {
	p, tx, m := v.p, v.tx, &v.st.memory
	live.Sync(v.loadMemory)
	live.From(func() string {
		if m.failed {
			return tx.BotsMemoryFailed()
		}
		return tx.BotsMemoryNote(v.bot().Name)
	}, func(note string) { pageHead(p, "bot-memory-title", tx.BotsMemory(), note) })
	live.Show(func() bool { return len(m.data.Memories) >= memorySearchFrom || m.query != "" }, func() {
		pageSearch{key: "bot-memory-search", label: tx.BotsMemorySearch(), placeholder: tx.BotsMemorySearch(), query: func() *string { return &m.query }}.render(p, tx)
	})
	live.From(m.found, func(found foundMemories) {
		section := func(key, title string, list []agentproto.BotMemory) {
			if len(list) == 0 {
				return
			}
			pagePart{key: "bot-memory-" + key, title: title, rows: true}.render(p, func() {
				for _, x := range list {
					v.renderMemory(x)
				}
			})
		}
		section("lasting", tx.BotsMemoryAboutYou(), found.lasting)
		section("passing", tx.BotsMemoryForNow(), found.passing)
		if len(found.people) > 0 {
			pagePart{key: "bot-memory-people", title: tx.BotsMemoryPeople(), rows: true}.render(p, func() {
				for _, x := range found.people {
					row := memoryRow(p, "bot-person-"+x.Name, kit.PersonIcon, x.Name, strings.Join(x.Facts, "\n"), nil).Disabled(live.Of(v.away))
					press(row, func() { v.openFile(x.File) })
				}
			})
		}
		if found.none {
			ui.Text(tx.BotsMemoryNoMatch()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Tertiary), s.Padding(0, pageInset))
		}
	})
}

// renderMemory is one memory, whose menu forgets it.
func (v *profile) renderMemory(x agentproto.BotMemory) {
	c, ctl, p, tx, m := ui.Current(), v.ctl, v.p, v.tx, &v.st.memory
	var when func() string
	if x.SaidAtMs > 0 {
		when = live.Of(func() string { return kit.ChatListTime(tx, x.SaidAtMs, c.Now()) })
	}
	icon := kit.MessageIcon
	if x.Temporary {
		icon = kit.ClockIcon
	}
	row := memoryRow(p, "bot-memory-row-"+x.ID, icon, "", x.Content, when).Disabled(live.Of(v.away))
	ctl.host.AttachAdaptiveMenuButtonLazy(p, row, "bot-memory-menu-"+x.ID, tx.BotsMemory(), func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{{Label: tx.BotsMemoryForget(), Destructive: true, Run: func() {
			e := v.bot()
			ctl.host.Bots().ForgetAsync(e.ServerID, e.ID, x.ID, func(err error) {
				if err != nil {
					ctl.toastError(e.Name, err)
					return
				}
				m.data.Memories = slices.DeleteFunc(slices.Clone(m.data.Memories), func(have agentproto.BotMemory) bool { return have.ID == x.ID })
			})
		}}}
	})
}

// memoryRow is something the Bot keeps: its title if it has one, the text, and
// when it was, or nil.
func memoryRow(p kit.Palette, key string, icon kit.IconRef, title, text string, when func() string) ui.Element {
	label := title
	if label == "" {
		label = text
	}
	return quietRow(p, key, icon, p.Tertiary, func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			tone := p.Text
			if title != "" {
				lineOf(rowLine, func() {
					ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
				})
				tone = p.Muted
			}
			if text != "" {
				ui.Text(text).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(tone))
			}
			if when != nil {
				lineOf(rowNote, func() {
					ui.Text(when).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Tertiary), s.SingleLine(true))
				})
			}
		})
	}).Label(label)
}
