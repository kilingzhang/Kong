package bots

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
	search  ui.Handle
}

// memorySearchFrom is from how many memories on they can be searched.
const memorySearchFrom = 10

// loadMemory keeps the page up to date. A Bot saves what it heard a while after
// the talk, so an open page looks again each minute.
func (ctl *Controller) loadMemory(c *ui.Context, e agentchat.BotEntry, st *pageState) {
	want := time.UnixMilli(e.LatestAtMs).String()
	if st.sub == subMemory {
		want += c.Now().Format("15:04")
		c.After(time.Minute)
	}
	m := &st.memory
	if m.loading || m.have == want || e.Offline {
		return
	}
	m.loading = true
	ctl.host.Bots().MemoriesAsync(e.ServerID, e.ID, func(d agentproto.BotMemoriesResult, err error) {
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

func (ctl *Controller) renderMemoryPage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	ctl.loadMemory(c, e, st)
	m := &st.memory
	ui.Column(c).FillWidth().Gap(4).Padding(0, 2).Children(func() {
		ui.Text(c.Key("bot-memory-title"), tx.BotsMemory()).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).LineHeight(1.3).TextColor(p.Text)
		note := tx.BotsMemoryNote(e.Name)
		if m.failed {
			note = tx.BotsMemoryFailed()
		}
		ui.Text(c, note).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
	})
	if len(m.data.Memories) >= memorySearchFrom || m.query != "" {
		ctl.renderPageSearch(c, p, tx, pageSearch{key: "bot-memory-search", label: tx.BotsMemorySearch(), placeholder: tx.BotsMemorySearch(), query: &m.query, field: &m.search})
	}
	query := strings.ToLower(strings.TrimSpace(m.query))
	fits := func(text string) bool { return strings.Contains(strings.ToLower(text), query) }
	var lasting, passing []agentproto.BotMemory
	for _, x := range m.data.Memories {
		switch {
		case !fits(x.Content):
		case x.Temporary:
			passing = append(passing, x)
		default:
			lasting = append(lasting, x)
		}
	}
	shown := 0
	section := func(key, title string, list []agentproto.BotMemory) {
		if len(list) == 0 {
			return
		}
		shown += len(list)
		ui.Column(c.Key("bot-memory-" + key)).FillWidth().Gap(1).Children(func() {
			sectionTitle(c, p, title, "")
			for _, x := range list {
				ctl.renderMemory(c, p, tx, e, st, x)
			}
		})
	}
	section("lasting", tx.BotsMemoryAboutYou(), lasting)
	section("passing", tx.BotsMemoryForNow(), passing)
	people := slices.DeleteFunc(slices.Clone(m.data.People), func(x agentproto.BotPerson) bool { return !fits(x.Name + " " + strings.Join(x.Facts, " ")) })
	if len(people) > 0 {
		shown += len(people)
		phone := kit.IsPhoneWorkspace(c)
		ui.Column(c.Key("bot-memory-people")).FillWidth().Gap(1).Children(func() {
			sectionTitle(c, p, tx.BotsMemoryPeople(), "")
			for _, x := range people {
				row := ctl.memoryRow(c, p, "bot-person-"+x.Name, kit.PersonIcon, x.Name, strings.Join(x.Facts, "\n"), "").Disabled(e.Offline)
				kit.BindTouchClick(c, row, func() {
					ctl.host.TouchHapticSelection(c)
					ctl.openBotFile(phone, e, x.File)
				})
			}
		})
	}
	if shown == 0 && query != "" {
		ui.Text(c, tx.BotsMemoryNoMatch()).FontSize(kit.FontBody).TextColor(p.Tertiary).Padding(0, 2)
	}
}

// renderMemory is one memory, whose menu forgets it.
func (ctl *Controller) renderMemory(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, x agentproto.BotMemory) {
	when := ""
	if x.SaidAtMs > 0 {
		when = kit.ChatListTime(tx, x.SaidAtMs, c.Now())
	}
	icon := kit.MessageIcon
	if x.Temporary {
		icon = kit.ClockIcon
	}
	row := ctl.memoryRow(c, p, "bot-memory-row-"+x.ID, icon, "", x.Content, when).Disabled(e.Offline)
	ctl.host.AttachAdaptiveMenuButtonLazy(c, p, row, "bot-memory-menu-"+x.ID, tx.BotsMemory(), func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{{Label: tx.BotsMemoryForget(), Destructive: true, Run: func() {
			m := &st.memory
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

func (ctl *Controller) memoryRow(c *ui.Context, p kit.Palette, key string, icon kit.IconRef, title, text, when string) ui.Element {
	label := title
	if label == "" {
		label = text
	}
	el := ui.ButtonBase(c.Key(key)).Row().FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 32)).Radius(10).Padding(7, 6).Gap(10).AlignItems(ui.Start).Label(label)
	if el.Pressed() {
		el.Background(p.Pressed)
	} else if kit.TouchHover(c, el) {
		el.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, el)
	el.Children(func() {
		ui.Box(c).Size(15, 18).Center().Shrink(0).Children(func() { icon.DrawView(c, 13, p.Tertiary, 0, true) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			tone := p.Text
			if title != "" {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				tone = p.Muted
			}
			ui.Text(c, text).FontSize(kit.FontBody).LineHeight(1.45).TextColor(tone)
			if when != "" {
				ui.Text(c, when).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine()
			}
		})
	})
	return el
}
