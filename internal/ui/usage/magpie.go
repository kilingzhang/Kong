package usage

import (
	"context"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/locales"
)

const (
	// magpieReadEvery is how often the shown Magpie tab asks the devices again.
	magpieReadEvery = 30 * time.Second
	// magpieKeptQuestions is how many earlier answers stay at hand, so going
	// back to one shows it at once.
	magpieKeptQuestions = 24
)

// magpieMeasure is what the Magpie tab counts, in the order of its figures.
type magpieMeasure int

const (
	magpieCost magpieMeasure = iota
	magpieRequests
	magpieTokens
	magpieFailed
	magpieMeasures
)

func (m magpieMeasure) of(t kongproto.MagpieTotals) float64 {
	switch m {
	case magpieRequests:
		return float64(t.Requests)
	case magpieTokens:
		return float64(t.Tokens())
	case magpieFailed:
		return float64(t.Failed)
	}
	return t.CostUSD
}

func (m magpieMeasure) name(tx locales.Messages) string {
	return [magpieMeasures]string{tx.UsageColCost(), tx.UsageMagpieRequests(), tx.UsageColTokens(), tx.UsageMagpieFailed()}[m]
}

func (m magpieMeasure) text(tx locales.Messages, t kongproto.MagpieTotals) string {
	switch m {
	case magpieRequests:
		return kongproto.FormatCount(t.Requests)
	case magpieTokens:
		return kongproto.FormatTokens(t.Tokens())
	case magpieFailed:
		return kongproto.FormatCount(t.Failed)
	}
	switch {
	case t.CostUSD == 0 && t.Unpriced > 0:
		return tx.UsageUnpriced()
	case t.CostUSD > 0 && t.CostUSD < 0.005:
		return "<$0.01"
	}
	return kongproto.FormatUSD(t.CostUSD)
}

// magpieList is one of the lists of the Magpie tab.
type magpieList int

const (
	magpieModels magpieList = iota + 1
	magpieProviders
	magpieApps
)

func (l magpieList) rows(u kongproto.MagpieUsage) []kongproto.MagpieUsageRow {
	switch l {
	case magpieModels:
		return u.Models
	case magpieProviders:
		return u.Providers
	}
	return u.Apps
}

// magpiePick is the one model, provider or app the tab is narrowed to, by a
// click on its row. The zero value narrows nothing.
type magpiePick struct {
	list     magpieList
	id, name string
}

// magpieSpan is the days of a bar that was opened.
type magpieSpan struct{ since, until string }

// magpieAnswer is what the Magpie of one device said to a question.
type magpieAnswer struct {
	usage kongproto.MagpieUsage
	err   string
}

type magpieAsk struct {
	question kongproto.MagpieUsageInput
	host     string
}

// MagpieView is the Magpie tab: what went through the devices' Magpies.
type MagpieView struct {
	measure magpieMeasure
	opened  []magpieSpan // each one inside the one before it
	pick    magpiePick
	marked  int // the bar a finger left marked, counted from 1

	// Answers are kept per question, so two periods are never added up.
	answers map[kongproto.MagpieUsageInput]map[string]magpieAnswer
	waiting map[magpieAsk]bool
	heard   map[string]bool         // the devices asked so far, true once they answered
	newest  map[string]magpieAnswer // the last one of each device, to any question
	askedAt time.Time
	shown   kongproto.MagpieUsageInput // stays until the newest question is answered
	gen     uint64

	address magpieAddressForm

	bars     magpieBars
	plot     ui.Handle
	unfolded map[string]bool
}

// magpieHostIDs are the devices with a Magpie, of those in ids.
func (u *Controller) magpieHostIDs(ids []string) []string {
	known := u.host.UsagePrefs().MagpieHosts
	return slices.DeleteFunc(slices.Clone(ids), func(sid string) bool { return !slices.Contains(known, sid) })
}

// magpieShown reports whether the page has the Magpie tab: only when one of the
// devices it shows has a Magpie.
func (u *Controller) magpieShown() bool {
	ids := u.usageSelectedHostIDs()
	if len(ids) == 0 {
		ids = u.host.AllHostIDs()
	}
	if len(u.magpieHostIDs(ids)) > 0 {
		return true
	}
	// Left open on another device: it stays until the devices have answered.
	return u.host.UsagePrefs().Metric == "magpie" && slices.ContainsFunc(ids, func(sid string) bool {
		conn, _, _ := u.host.HostReady(sid)
		return conn && !u.Magpie.heard[sid]
	})
}

// askNewMagpies asks the devices that connected after the page was opened.
func (u *Controller) askNewMagpies() {
	for _, sid := range u.host.AllHostIDs() {
		conn, _, _ := u.host.HostReady(sid)
		if _, asked := u.Magpie.heard[sid]; conn && !asked {
			u.fetchMagpie(false)
			return
		}
	}
}

// rememberMagpie notes whether a device that answered has a Magpie.
func (u *Controller) rememberMagpie(sid string, state kongproto.MagpieState) {
	up := u.host.UsagePrefs()
	has := state != kongproto.MagpieMissing && state != ""
	if slices.Contains(up.MagpieHosts, sid) == has {
		return
	}
	hosts := slices.DeleteFunc(slices.Clone(up.MagpieHosts), func(id string) bool { return id == sid })
	if has {
		hosts = append(hosts, sid)
	}
	up.MagpieHosts = hosts
	u.host.PreferencesChanged()
}

// whole shows the whole period again, for everything.
func (m *MagpieView) whole() {
	m.opened, m.pick, m.marked = nil, magpiePick{}, 0
}

// magpieQuestion is what the tab asks the devices for now.
func (u *Controller) magpieQuestion() kongproto.MagpieUsageInput {
	m := &u.Magpie
	var q kongproto.MagpieUsageInput
	if days := u.host.UsagePrefs().WindowDays; len(m.opened) > 0 {
		span := m.opened[len(m.opened)-1]
		q.SinceDay, q.UntilDay = span.since, span.until
	} else if days == 1 {
		q.Hours = 24
	} else {
		win := kongproto.MakeWindow(days, time.Now(), nil)
		q.SinceDay, q.UntilDay = win.SinceDay, win.UntilDay
	}
	switch m.pick.list {
	case magpieModels:
		q.Model = m.pick.id
	case magpieProviders:
		q.Provider = m.pick.id
	case magpieApps:
		q.App = m.pick.id
	}
	return q
}

// magpieUnpicked is q for everything: the list with the picked row still shows
// all its rows.
func magpieUnpicked(q kongproto.MagpieUsageInput) kongproto.MagpieUsageInput {
	q.Model, q.Provider, q.App = "", "", ""
	return q
}

// fetchMagpie asks every device, also those that are not selected or had no
// Magpie yet: the answers say which ones have one.
func (u *Controller) fetchMagpie(force bool) {
	m := &u.Magpie
	m.askedAt = time.Now()
	if m.waiting == nil {
		m.waiting, m.heard = make(map[magpieAsk]bool), make(map[string]bool)
	}
	questions := []kongproto.MagpieUsageInput{u.magpieQuestion()}
	if all := magpieUnpicked(questions[0]); all != questions[0] {
		questions = append(questions, all)
	}
	var asks []magpieAsk
	for _, sid := range u.host.AllHostIDs() {
		if conn, _, _ := u.host.HostReady(sid); !conn {
			continue
		}
		if _, asked := m.heard[sid]; !asked {
			m.heard[sid] = false
		}
		for _, q := range questions {
			if ask := (magpieAsk{q, sid}); !m.waiting[ask] {
				m.waiting[ask] = true
				asks = append(asks, ask)
			}
		}
	}
	if u.metric() == "magpie" {
		u.Refreshing = force && len(m.waiting) > 0
	}
	gen := m.gen
	for _, ask := range asks {
		u.host.RunAsync(func() {
			var usage kongproto.MagpieUsage
			err := u.host.CallUsageRPC(context.Background(), ask.host, "usage.magpie", ask.question, &usage)
			u.host.PublishUI(func() { u.keepMagpieAnswer(gen, ask, usage, err) })
		})
	}
	u.host.InvalidateAllWindows()
}

func (u *Controller) keepMagpieAnswer(gen uint64, ask magpieAsk, usage kongproto.MagpieUsage, err error) {
	m := &u.Magpie
	if m.gen != gen {
		return
	}
	before := u.metric()
	delete(m.waiting, ask)
	if len(m.waiting) == 0 && before == "magpie" {
		u.Refreshing = false
	}
	m.heard[ask.host] = true
	if err == nil {
		u.rememberMagpie(ask.host, usage.State)
	}
	answer := magpieAnswer{usage: usage, err: usage.Problem}
	if kongproto.IsUnsupportedByPeer(err) {
		answer.err = u.host.Msg().UsageHostNeedsUpdate()
	} else if err != nil {
		answer.err = u.host.FormatAppError(u.host.Msg(), err)
	}
	if m.answers == nil {
		m.answers, m.newest = make(map[kongproto.MagpieUsageInput]map[string]magpieAnswer), make(map[string]magpieAnswer)
	}
	m.newest[ask.host] = answer
	if m.answers[ask.question] == nil {
		if len(m.answers) >= magpieKeptQuestions {
			now := u.magpieQuestion()
			for q := range m.answers {
				if q != now && q != magpieUnpicked(now) && q != m.shown && q != magpieUnpicked(m.shown) {
					delete(m.answers, q)
				}
			}
		}
		m.answers[ask.question] = make(map[string]magpieAnswer)
	}
	m.answers[ask.question][ask.host] = answer
	if now := u.metric(); now != before && u.isVisible() {
		u.fetchUsageActive(now == "limits")
	}
	u.host.InvalidateAllWindows()
}

// magpieAnswered reports whether the selected devices have something to show
// for q: numbers of one of them, or the reason why there are none.
func (u *Controller) magpieAnswered(q kongproto.MagpieUsageInput) bool {
	selected := u.usageSelectedHostIDs()
	ids := u.magpieHostIDs(selected)
	waiting := len(ids) == 0 && len(selected) > 0
	for _, sid := range ids {
		if u.Magpie.answers[q][sid].usage.State == kongproto.MagpieRunning {
			return true
		}
		waiting = waiting || u.Magpie.waiting[magpieAsk{q, sid}]
	}
	return !waiting
}

// magpieSum adds up what the selected devices said to q.
func (u *Controller) magpieSum(q kongproto.MagpieUsageInput) (sum kongproto.MagpieUsage, running int) {
	var list []kongproto.MagpieUsage
	for _, sid := range u.usageSelectedHostIDs() {
		if a := u.Magpie.answers[q][sid]; a.usage.State == kongproto.MagpieRunning {
			list = append(list, a.usage)
		}
	}
	return kongproto.MergeMagpieUsage(list), len(list)
}

// pickMagpieRow narrows the tab to a row, or widens it again.
func (u *Controller) pickMagpieRow(pick magpiePick) {
	if u.Magpie.pick == pick {
		pick = magpiePick{}
	}
	u.Magpie.pick, u.Magpie.marked = pick, 0
	u.fetchMagpie(false)
}

func (u *Controller) openMagpieSpan(span magpieSpan) {
	u.Magpie.opened, u.Magpie.marked = append(u.Magpie.opened, span), 0
	u.fetchMagpie(false)
}

// closeMagpieSpan goes back to the period around the opened one, and reports
// whether there was one.
func (u *Controller) closeMagpieSpan() bool {
	m := &u.Magpie
	if u.metric() != "magpie" || len(m.opened) == 0 {
		return false
	}
	m.opened, m.marked = m.opened[:len(m.opened)-1], 0
	u.fetchMagpie(false)
	return true
}

// pickMagpieDevice shows one device alone, or all of them again.
func (u *Controller) pickMagpieDevice(sid string) {
	if ids := u.magpieHostIDs(u.usageSelectedHostIDs()); len(ids) == 1 && ids[0] == sid {
		u.HostData.SelectedHosts = nil
	} else {
		u.HostData.SelectedHosts = map[string]bool{sid: true}
	}
	u.Magpie.marked = 0
	u.host.InvalidateAllWindows()
}
