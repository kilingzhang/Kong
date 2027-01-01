package issues

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// partHead heads a part of a task, with how many things it has and what adds to
// it. count and open may be nil.
func (v *view) partHead(label string, count func() int, add string, open func(anchor ui.Element)) {
	ui.Row().Key(label).Style(wide, s.Height(28), s.Padding(0, 4, 0, 10), s.Gap(6), middle, stays).Children(func() {
		v.line(label, kit.FontLabel, kit.WeightStrong, v.tones.Secondary)
		live.Else(&count, 0)
		v.line(live.Of(func() string {
			if n := count(); n > 0 {
				return itoa(int64(n))
			}
			return ""
		}), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(digits, s.Grow(1))
		if open != nil {
			live.Show(func() bool { return !v.fixed() }, func() { open(v.iconButton("add", kit.NewTabIcon, 24, 0, add, v.tones.Tertiary)) })
		}
	})
}

// ---- chats ----

// chats are the chats of the task and the hives that work on it: those at work
// first, then the last ones to have moved.
func (v *view) chats() []agentproto.ResourceLink {
	all := v.links(func(l agentproto.ResourceLink) bool { return isChat(l) && !v.inWorkflow(l) })
	rank := func(l agentproto.ResourceLink) int {
		switch {
		case !l.Current():
			return 3
		case l.State == agentproto.SeenWaiting:
			return 0
		case l.State == agentproto.SeenRunning:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(all, func(a, b agentproto.ResourceLink) int {
		return cmp.Or(rank(a)-rank(b), cmp.Compare(v.chatMoved(b), v.chatMoved(a)))
	})
	return all
}

func linkKey(l agentproto.ResourceLink) string { return l.LinkID }

func (v *view) chatPart() {
	all := live.Memo(v.chats)
	space(18)
	v.partHead(v.tx.IssueChats(), func() int { return len(all()) }, v.tx.IssueAddChat(), func(add ui.Element) {
		v.opener(add, v.chatPicker(v.menuKey("chats"), v.a.IssueID, true))
	})
	live.Each(all, linkKey, func(_ string, now func() agentproto.ResourceLink) { v.chatLine(now) })
}

// chatMoved is when a chat last changed, or since when it has been at work.
func (v *view) chatMoved(l agentproto.ResourceLink) int64 {
	if sess, ok := v.ctl.session(l); ok {
		if l.State == agentproto.SeenRunning && sess.TurnStartedAt != nil {
			return *sess.TurnStartedAt
		}
		return sess.UpdatedAt
	}
	return max(l.SeenAtMs, l.AtMs)
}

// seenMark is the mark of a chat's state.
func (v *view) seenMark(state string) {
	ui.Box().Style(square(16)).Children(func() {
		switch state {
		case agentproto.SeenWaiting:
			kit.RenderStatusDot(7, v.pen.st.Pending)
		case agentproto.SeenRunning:
			kit.RenderPixelOrbitSpinner(11, v.th.Dark, kit.SidebarStatusSpritePalette(v.pen.st.Running), v.still)
		case agentproto.SeenFailed:
			kit.RenderStatusDot(7, v.p.Danger)
		case agentproto.SeenGone:
			trashIcon.DrawView(11, v.tones.Tertiary, sfsymbols.Medium, true)
		default:
			kit.CheckIcon.DrawView(9, v.tones.Tertiary, sfsymbols.Bold, false)
		}
	})
}

// chatLook is how a chat of the task shows: session is its ID here, "" for one
// that this device does not know.
type chatLook struct {
	link           agentproto.ResourceLink
	session, title string
	here           bool
	checkout       kit.SessionCheckoutDisplay
	// device is its computer where that is not the one the task lives on.
	device string
}

func (v *view) chatLook(l agentproto.ResourceLink) chatLook {
	sess, known := v.ctl.session(l)
	look := chatLook{link: l, title: chatTitle(v.tx, &l), checkout: kit.SessionCheckoutDisplay{Label: l.Branch}}
	if known {
		look.session, look.here = sess.ID, sess.ID == v.a.Here()
		look.checkout = kit.ResolveSessionCheckoutDisplay(sess, l.Branch)
		_, look.device = v.ctl.host.ChatPlace(sess)
	} else if l.Device != v.t().Home {
		look.device = v.ctl.host.DeviceLabel(l.Device)
	}
	return look
}

// chatLine is a chat of the task as one line. A press on it opens the chat
// beside the task.
func (v *view) chatLine(now func() agentproto.ResourceLink) {
	live.From(func() chatLook { return v.chatLook(now()) }, func(look chatLook) {
		p, tx, l := v.p, v.tx, look.link
		row := v.lineBox("chat-"+l.LinkID, look.title, 34)
		row.Style(kit.Holds(func() bool { return look.session != "" && look.session == v.a.Beside() }, s.Background(p.Text.Alpha(.065))))
		row.Children(func() {
			v.seenMark(l.State)
			tone := p.Text
			if !l.Current() || l.State == agentproto.SeenGone {
				tone = v.tones.Secondary
			}
			v.line(look.title, kit.FontBody, kit.WeightMedium, tone).Style(s.Shrink(1), s.MinWidth(60))
			ui.Box().Style(s.Grow(1), s.Shrink(1000), s.MinWidth(0)).Children(func() {
				if note := chatNote(tx, l); note != "" && !v.compact {
					v.line(note, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary)
				}
			})
			if look.here {
				v.badge(tx.IssueThisChat())
			}
			if !v.compact && look.checkout.Label != "" {
				ui.Row().Style(s.MaxWidth(200), gives).Children(func() {
					kit.RenderSessionCheckoutTag(kit.SessionCheckoutTagOpts{
						Dark: v.th.Dark, Palette: p, Display: look.checkout, FontSize: kit.FontCaption, IconSize: 10, PillHeight: 14, LabelColor: v.side.Meta,
						Shrink: 1, TextTranslateY: -0.75, Tooltip: kit.SessionCheckoutTooltip(tx, look.checkout),
					})
				})
			}
			v.chatAgent(look)
			v.age(func() int64 { return v.chatMoved(l) }, l.State == agentproto.SeenRunning)
		})
		open := func() {
			if look.session != "" {
				v.ctl.host.OpenChat(look.session)
			} else {
				v.openLink(l)
			}
		}
		row.OnClick(open)
		v.lineMenu(row, "chat-"+l.LinkID, look.title, func() []item {
			out := []item{{label: tx.IssueOpenChat(), do: open, off: look.session == ""}}
			if !v.fixed() {
				out = append(out, item{line: true}, item{label: tx.IssueUnlink(), danger: true, do: func() { v.ctl.unlink(tx, v.a.IssueID, l) }})
			}
			return out
		})
	})
}

// chatAgent is the agent of a chat, with its computer when that is not the one
// the task lives on.
func (v *view) chatAgent(look chatLook) {
	switch l := look.link; {
	case l.Kind == agentproto.ResourceHive:
		ui.Box().Style(square(16)).Children(func() {
			kit.AgentCollabIcon.DrawView(13, v.side.Meta, sfsymbols.Medium, true)
		})
	case look.device == "":
		v.engine(l.Agent, 13)
	default:
		kit.RenderSessionDevices(v.tx, kit.SessionDevicesOpts{
			Devices: kit.SessionDevices{Files: look.device, Engine: l.Agent, EngineLabel: kit.EngineName(l.Agent)},
			Dark:    v.th.Dark, FontSize: kit.FontCaption, Color: v.side.Meta, NameMaxWidth: 112, TextOffsetY: -0.75,
		}).Style(stays)
	}
}

// chatNote says in a few words where a chat stands.
func chatNote(tx locales.Messages, l agentproto.ResourceLink) string {
	switch {
	case l.State == agentproto.SeenWaiting && l.Note != "":
		return l.Note
	case l.State == agentproto.SeenWaiting:
		return tx.IssueChatWaits()
	case l.State == agentproto.SeenFailed && l.Note != "":
		return l.Note
	case l.State == agentproto.SeenFailed:
		return tx.IssueChatFailed()
	case l.State == agentproto.SeenGone:
		return tx.IssueChatGone()
	case l.Relation == agentproto.RelationWorksOn && !l.Current():
		return tx.IssueChatLeft()
	case l.Relation == agentproto.RelationMentions:
		return tx.IssueRelMentions()
	}
	return ""
}

// age is how long ago a chat last moved, or how long it has been at work.
func (v *view) age(since func() int64, running bool) {
	tone, weight := v.side.Meta, s.Weight(kit.WeightRegular)
	if running {
		tone, weight = v.pen.st.Running, kit.WeightMedium
	}
	ui.Row().Style(s.Width(34), stays, s.Justify(s.End)).Children(func() {
		v.line(live.Of(func() string { return kit.FormatRelativeAge(v.tx, v.ctl.now(), since()) }), kit.FontCaption, weight, tone).Style(digits)
	})
}

// lineBox is the button that a line of a task is.
func (v *view) lineBox(key, label string, h float32) ui.Element {
	over := s.Background(v.p.Text.Alpha(.04))
	return ui.ButtonBase().Key("line").Style(wide, s.Height(kit.TouchReach(h)), s.Padding(0, 10), s.Radius(8), s.Gap(9), s.Justify(s.Start), middle, stays,
		lit(over), kit.Holds(func() bool { return v.ctl.menuOpen(v.menuKey("line-" + key)) }, over)).KeepFocus().FocusRing(false).Label(label)
}

// lineMenu hangs what can be done with a line on it.
func (v *view) lineMenu(row ui.Element, key, title string, items func() []item) {
	v.hangMenu(row, v.menuKey("line-"+key), title, 224, items)
}

// chatPicker finds a chat to work on a task. withNew offers a new one first.
func (d *pen) chatPicker(key, id string, withNew bool) picker {
	ctl, tx := d.ctl, d.tx
	o := picker{key: key, title: tx.IssueAddChat(), width: 372, field: tx.IssueChatHint(), end: true}
	if withNew {
		o.lead = 1
	}
	o.items = func(find string) []item {
		e, ok := ctl.issues().Get(id)
		if !ok {
			return nil
		}
		var out []item
		if withNew {
			out = append(out, item{
				mark: func() { kit.NewTabIcon.StandardView(d.p.Accent) }, label: tx.IssueNewChat(), accent: true,
				do: func() { ctl.host.StartChat(e, "") },
			})
		}
		has := func(l agentproto.ResourceLink) bool {
			return slices.ContainsFunc(e.Links, func(o agentproto.ResourceLink) bool { return o.Key() == l.Key() && o.Current() })
		}
		work := func(sess agentproto.Session, _ agentproto.ResourceLink) { ctl.workOn(tx, sess.ID, e.Ref()) }
		chats := ctl.host.Chats()
		var loose []item
		if find == "" {
			// Work that no task knows of is what this is mostly looked for.
			var without []agentproto.Session
			chats = slices.DeleteFunc(slices.Clone(chats), func(sess agentproto.Session) bool {
				if len(without) == 5 || !ctl.loose(sess) {
					return false
				}
				without = append(without, sess)
				return true
			})
			loose = d.chatItems(without, "", 5, has, work)
		}
		found := d.chatItems(chats, find, 8, has, work)
		if len(loose) > 0 {
			out = append(append(out, item{head: tx.IssueLooseChats()}), loose...)
		}
		switch {
		case len(loose)+len(found) == 0:
			return append(out, item{head: tx.IssuesNothingFound()})
		case find == "" && len(found) > 0:
			out = append(out, item{head: tx.IssueRecentChats()})
		}
		return append(out, found...)
	}
	return o
}

// chatItems are the chats among all whose title or project holds what was typed.
func (d *pen) chatItems(all []agentproto.Session, find string, limit int, but func(agentproto.ResourceLink) bool, pick func(agentproto.Session, agentproto.ResourceLink)) []item {
	words := strings.Fields(strings.ToLower(find))
	var out []item
	for _, sess := range all {
		if len(out) == limit {
			break
		}
		project, device := d.ctl.host.ChatPlace(sess)
		title := sess.Title
		if title == "" {
			title = d.tx.IssuesUntitledChat()
		}
		text := strings.ToLower(title + " " + project + " " + device)
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			continue
		}
		l := d.ctl.host.ChatLink(sess)
		if but != nil && but(l) {
			continue
		}
		var hint []string
		for _, part := range []string{project, device, kit.FormatRelativeAge(d.tx, d.ctl.now(), sess.UpdatedAt)} {
			if part != "" {
				hint = append(hint, part)
			}
		}
		out = append(out, item{
			mark: func() { d.engine(sess.EffectiveEngine(), 13) }, label: title, hint: strings.Join(hint, " · "),
			do: func() { pick(sess, l) },
		})
	}
	return out
}

// workOn has a chat work on a task from now on.
func (ctl *Controller) workOn(tx locales.Messages, sessionID string, ref agentproto.IssueRef) {
	ctl.issues().Bind(sessionID, ref, func(err error) { ctl.fail(tx, err) })
}

// ---- links ----

// linkPart lists everything else the task links.
func (v *view) linkPart() {
	all := live.Memo(func() []agentproto.ResourceLink {
		links := v.links(func(l agentproto.ResourceLink) bool { return !isChat(l) && !v.inWorkflow(l) })
		slices.SortStableFunc(links, func(a, b agentproto.ResourceLink) int { return linkRank(a) - linkRank(b) })
		return links
	})
	space(14)
	v.partHead(v.tx.IssueLinks(), func() int { return len(all()) }, v.tx.IssueAddLink(), func(add ui.Element) {
		key := v.menuKey("link")
		add.OnClick(func() {
			v.ctl.links = linkState{issue: v.a.IssueID, relation: agentproto.RelationRelated, files: map[string][]agentproto.ResourceLink{}}
			v.ctl.openMenu(key)
		})
		v.linkPanel(add, key)
	})
	live.Each(all, linkKey, func(_ string, now func() agentproto.ResourceLink) { v.linkLine(now) })
}

// linkRank puts requests first, then what is not committed, commits, and the
// rest.
func linkRank(l agentproto.ResourceLink) int {
	order := []string{agentproto.ResourceRequest, agentproto.ResourceWorktree, agentproto.ResourceCommit, agentproto.ResourceBranch, agentproto.ResourceHostIssue, agentproto.ResourceIssue}
	if i := slices.Index(order, l.Kind); i >= 0 {
		return i
	}
	return len(order)
}

func linkIcon(kind string) kit.IconRef {
	switch kind {
	case agentproto.ResourceRequest:
		return kit.WSPullRequestIcon
	case agentproto.ResourceCommit:
		return kit.WSCommitIcon
	case agentproto.ResourceBranch:
		return kit.AgentBranchIcon
	case agentproto.ResourceWorktree:
		return treeIcon
	case agentproto.ResourceCode:
		return kit.FileCodeIcon
	case agentproto.ResourceFile:
		return kit.FileDocIcon
	case agentproto.ResourceIssue:
		return kit.TaskIcon
	case agentproto.ResourceBot:
		return kit.MobileBotsIcon
	case agentproto.ResourceSchedule:
		return kit.ClockIcon
	case agentproto.ResourceProject:
		return kit.AgentFolderIcon
	case agentproto.ResourceSession:
		return kit.MobileSessionsIcon
	case agentproto.ResourceHive:
		return kit.AgentCollabIcon
	case agentproto.ResourceFlow:
		return kit.WorkflowIcon
	}
	return kit.GlobeIcon
}

// linkWords are what a line says of a link: its title, and what stands at the
// end.
func (d *pen) linkWords(l agentproto.ResourceLink, compact bool) (title, meta string) {
	tx, host := d.tx, d.ctl.host
	title = l.Title
	join := func(parts ...string) string {
		return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), " · ")
	}
	device := ""
	if l.Device != "" {
		device = host.DeviceLabel(l.Device)
	}
	short := func(long, brief string) string {
		if compact {
			return brief
		}
		return long
	}
	switch l.Kind {
	case agentproto.ResourceRequest:
		title = strings.TrimSpace(requestNumber(l) + " " + l.Title)
		state := requestStateLabel(tx, l.State)
		return title, short(join(siteName(l.ID), state), state)
	case agentproto.ResourceHostIssue:
		name := "issue " + requestNumber(l)
		state := ""
		if l.State == agentproto.SeenClosed {
			state = requestStateLabel(tx, l.State)
		}
		return title, join(short(siteName(l.ID)+" "+name, name), state)
	case agentproto.ResourceCommit:
		title = strings.TrimSpace(l.ID[:min(7, len(l.ID))] + " " + l.Title)
		when := d.ctl.ago(tx, cmp.Or(l.SeenAtMs, l.AtMs, d.ctl.now().UnixMilli()))
		return title, short(join(l.Branch, when), when)
	case agentproto.ResourceIssue:
		return title, join(relationLabel(tx, l.Relation), d.ctl.linkedName(l))
	case agentproto.ResourceWorktree:
		if l.State == agentproto.SeenUncommitted {
			return tx.IssueUncommitted(len(l.Files)), short(join(l.Title, device), l.Title)
		}
		return title, device
	case agentproto.ResourceFile:
		return title, short(tx.IssueFileOn(device), device)
	case agentproto.ResourceBranch, agentproto.ResourceCode:
		return title, short(join(repoName(l.Repo), device), device)
	case agentproto.ResourceWeb:
		if u, err := url.Parse(l.ID); err == nil {
			return title, u.Host
		}
	case agentproto.ResourceBot:
		return title, join("Bot", device)
	case agentproto.ResourceSchedule:
		return title, join(tx.IssueSchedule(), device)
	case agentproto.ResourceFlow:
		return d.ctl.workTitle(tx, &l), join(tx.IssueKindFlow(), device)
	}
	return title, device
}

// siteName is what a code host is called.
func siteName(address string) string {
	if gitLab(address) {
		return "GitLab"
	}
	return "GitHub"
}

// repoName is the short name of a repository, from its address.
func repoName(address string) string {
	if i := strings.LastIndex(strings.TrimSuffix(address, "/"), "/"); i >= 0 {
		return strings.TrimSuffix(address[i+1:], ".git")
	}
	return address
}

// linkLook is how a link shows, with the mark of the task where it names one.
type linkLook struct {
	link             agentproto.ResourceLink
	title, meta, why string
	task             bool
	ring             ring
}

func (v *view) linkLook(l agentproto.ResourceLink) linkLook {
	look := linkLook{link: l, why: v.linkWhy(l)}
	look.title, look.meta = v.linkWords(l, v.compact)
	if l.Kind == agentproto.ResourceIssue {
		if t := v.ctl.known(v.tx, l.ID); t != nil {
			look.task, look.ring = true, v.ctl.ringOf(t)
		}
	}
	return look
}

func (v *view) linkLine(now func() agentproto.ResourceLink) {
	live.From(func() linkLook { return v.linkLook(now()) }, func(look linkLook) {
		p, tx, l := v.p, v.tx, look.link
		row := v.lineBox("link-"+l.LinkID, look.title, 32)
		if look.why != "" {
			row.Tooltip(look.why)
		}
		row.Children(func() {
			ui.Box().Style(square(16)).Children(func() {
				if look.task {
					v.ring(look.ring, 15)
				} else {
					linkIcon(l.Kind).StandardView(v.tones.Secondary)
				}
			})
			v.line(look.title, kit.FontBody, kit.WeightMedium, p.Text).Style(s.Shrink(1), s.MinWidth(60))
			ui.Spacer()
			if len(l.ChangedSince) > 0 {
				v.line(tx.IssueChangedSince(), kit.FontCaption, kit.WeightRegular, v.pen.st.Pending).Style(stays)
			}
			if l.Kind == agentproto.ResourceRequest && (l.State == agentproto.SeenOpen || l.State == agentproto.SeenDraft) {
				word := map[string]string{
					agentproto.SeenPassed: tx.IssueChecksPassed(), agentproto.SeenBroken: tx.IssueChecksFailed(), agentproto.SeenPending: tx.IssueChecksRunning(),
				}[l.Checks]
				if tone, ok := v.checksTone(l.Checks); ok {
					v.line(word, kit.FontCaption, kit.WeightMedium, tone).Style(stays)
				}
			}
			if l.CloseWhenMerged {
				v.line(tx.IssueClosesIt(), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Style(stays)
			}
			v.line(look.meta, kit.FontCaption, kit.WeightRegular, v.side.Meta).Style(stays, s.MaxWidth(240))
		})
		row.OnClick(func() { v.openLink(l) })
		v.lineMenu(row, "link-"+l.LinkID, look.title, func() []item { return v.linkMenu(l) })
	})
}

// openLink shows what a link names. Another task opens in place of this one on
// the page, and beside the chat it is shown next to.
func (v *view) openLink(l agentproto.ResourceLink) {
	if l.Kind == agentproto.ResourceIssue {
		if _, ok := v.ctl.issues().Get(l.ID); ok {
			if v.a.Place == "page" {
				v.ctl.show(l.ID)
			} else {
				v.ctl.host.OpenBeside(v.a.Here(), l.ID)
			}
			return
		}
	}
	open := false
	if at := webPage(l); at != "" {
		open = v.ctl.host.OpenAddress(at)
	} else {
		open = v.ctl.host.OpenLink(l)
	}
	if !open {
		v.ctl.host.QueueToast("info", v.tx.IssueCannotOpen(), "")
	}
}

// webPage is where a link shows on the web, "" for what does not.
func webPage(l agentproto.ResourceLink) string {
	repo := strings.TrimSuffix(l.Repo, "/")
	switch {
	case isAddress(l.ID):
		return l.ID
	case !isAddress(repo):
		return ""
	case strings.Contains(repo, "gitlab"):
		repo += "/-"
	}
	switch l.Kind {
	case agentproto.ResourceCommit:
		return repo + "/commit/" + l.ID
	case agentproto.ResourceBranch:
		return repo + "/tree/" + (&url.URL{Path: l.ID}).EscapedPath()
	case agentproto.ResourceCode:
		// The hash or branch, the path, and the lines.
		at, place, ok := strings.Cut(l.ID, ":")
		if !ok {
			return ""
		}
		file, lines, _ := strings.Cut(place, "#")
		page := &url.URL{Path: file, Fragment: lines}
		return repo + "/blob/" + at + "/" + page.String()
	}
	return ""
}

func isAddress(text string) bool {
	return strings.HasPrefix(text, "https://") || strings.HasPrefix(text, "http://")
}

func (v *view) linkMenu(l agentproto.ResourceLink) []item {
	tx := v.tx
	out := []item{{label: tx.IssueOpenLink(), do: func() { v.openLink(l) }}}
	if isAddress(l.ID) || l.Kind == agentproto.ResourceCommit || l.Kind == agentproto.ResourceFile {
		out = append(out, item{label: tx.IssueCopyLink(), do: func() { v.ctl.host.CopyText(l.ID) }})
	}
	if v.fixed() {
		return out
	}
	again := func(change func(*agentproto.ResourceLink)) func() {
		return func() {
			next := l
			change(&next)
			v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &next})
		}
	}
	out = append(out, item{line: true}, item{label: tx.IssueRelation(), sub: func() []item {
		var rels []item
		all := relationsOf(l.Kind)
		if !slices.Contains(all, l.Relation) {
			all = append([]string{l.Relation}, all...)
		}
		for _, r := range all {
			rels = append(rels, item{label: relationLabel(tx, r), check: r == l.Relation, do: again(func(n *agentproto.ResourceLink) { n.Relation = r })})
		}
		return rels
	}})
	if l.Kind == agentproto.ResourceRequest && l.State != agentproto.SeenMerged && v.t().Open() {
		out = append(out, item{label: tx.IssueCloseWhenMerged(), check: l.CloseWhenMerged, do: again(func(n *agentproto.ResourceLink) { n.CloseWhenMerged = !l.CloseWhenMerged })})
	}
	return append(out, item{line: true}, item{label: tx.IssueUnlink(), danger: true, do: func() { v.ctl.unlink(tx, v.a.IssueID, l) }})
}

// relationsOf are the relations a kind of thing can have to a task.
func relationsOf(kind string) []string {
	out := []string{agentproto.RelationRelated, agentproto.RelationMentions, agentproto.RelationProduced}
	switch kind {
	case agentproto.ResourceIssue:
		return []string{agentproto.RelationRelated, agentproto.RelationBlockedBy, agentproto.RelationBlocks, agentproto.RelationSplitFrom, agentproto.RelationDuplicateOf}
	case agentproto.ResourceHostIssue:
		return append(out[:2], agentproto.RelationBlockedBy, agentproto.RelationBlocks)
	case agentproto.ResourceSession, agentproto.ResourceHive:
		return []string{agentproto.RelationWorksOn, agentproto.RelationRelated, agentproto.RelationMentions}
	case agentproto.ResourceBot:
		return append(out[:2], agentproto.RelationWorksOn)
	case agentproto.ResourceSchedule:
		return out[:2] // its own settings say which task it works on
	}
	return out
}

// linkWhy says how a link came to the task, for one that nobody added by hand.
func (v *view) linkWhy(l agentproto.ResourceLink) string {
	switch {
	case l.From == agentproto.LinkFromFact && l.Kind == agentproto.ResourceCommit && len(l.Files) > 0:
		return v.tx.IssueWhyFiles(len(l.Files)) + "\n" + strings.Join(l.Files[:min(8, len(l.Files))], "\n")
	case l.Kind == agentproto.ResourceWorktree && len(l.Files) > 0:
		return strings.Join(l.Files[:min(12, len(l.Files))], "\n")
	case l.From == agentproto.LinkFromFact && l.Kind == agentproto.ResourceRequest:
		return v.tx.IssueWhyBranch(hostName(l.ID))
	case l.From == agentproto.LinkFromProposal:
		return v.tx.IssueWhyAccepted()
	case l.Said != nil:
		return "“" + agentproto.ShortText(l.Said.Text, 160) + "”"
	}
	return ""
}

// ---- adding a link ----

// linkState is the link being added.
type linkState struct {
	issue string
	// text is what stands in the field, asked what a computer was asked for
	// last, and waits what will be asked for once the user has paused since at.
	text, asked, waits string
	at                 time.Time
	busy               bool
	found              *agentproto.ResourceLink
	note, err          string
	relation           string
	// kind is the kind of thing being picked from a list, "" for an address.
	kind string
	// files are the commits or files that fit what was typed, by kind and text.
	files map[string][]agentproto.ResourceLink
}

// linkPause is how long the user stops typing before their text is looked up.
const linkPause = 350 * time.Millisecond

// linkPanel is what the plus of Links opens: an address is recognized as it is
// pasted, and other things are picked.
func (v *view) linkPanel(anchor ui.Element, key string) {
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: key, Open: v.ctl.opens(key), Title: v.tx.IssueAddLink(), SheetBg: v.surf.PopoverBg, BorderCol: v.surf.PopoverBorder,
		Place: ui.Placement{Align: s.End, Offset: 6, EdgeMargin: 10},
	}, func(panel ui.Element, sheet bool) {
		live.Sync(v.lookUp)
		if sheet {
			ui.Column().Style(wide, s.Padding(4, 0, 12, 0), s.Gap(6)).Children(v.linkForm)
			return
		}
		v.menuPanel(panel, min(452, v.a.W()-24)).Style(s.Gap(4)).Label(v.tx.IssueAddLink()).Children(v.linkForm)
	})
}

func (v *view) linkForm() {
	p, tx, st := v.p, v.tx, &v.ctl.links
	sep := func() { ui.Box().Style(wide, s.Height(.5), s.Background(p.Text.Alpha(.10)), stays) }
	hint := live.Of(func() string {
		switch st.kind {
		case agentproto.ResourceCommit:
			return tx.IssueCommitHint()
		case agentproto.ResourceFile:
			return tx.IssueFileHint()
		case agentproto.ResourceIssue:
			return tx.IssueDuplicateHint()
		case agentproto.ResourceSession:
			return tx.IssueChatHint()
		}
		return tx.IssueLinkHint()
	})
	ui.Row().Style(wide, s.Height(kit.TouchReach(32)), s.Padding(0, 10), s.Gap(8), middle, stays).Children(func() {
		ui.TextInputBase(live.Field(func() *string { return &st.text })).Placeholder(hint).OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEnter || st.found == nil {
				return false
			}
			v.addLink(*st.found)
			return true
		}).Key("text").Label(hint).AutoFocus().
			Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(v.tones.Tertiary))
		live.Show(func() bool { return st.busy }, func() { kit.RenderPixelOrbitSpinner(13, v.th.Dark, p, v.still) })
	})
	sep()
	live.Show(func() bool { return st.kind == "" }, v.linkFound, v.linkChoices)
	sep()
	v.linkKinds()
}

// lookUp finds what stands in the field, once the user pauses.
func (v *view) lookUp() {
	ctl, st, tx, now := v.ctl, &v.ctl.links, v.tx, v.ctl.now()
	text, kind := strings.TrimSpace(st.text), st.kind
	want := kind + "\x00" + text
	if want == st.asked || kind == agentproto.ResourceIssue || kind == agentproto.ResourceSession {
		return
	}
	if st.at.IsZero() || want != st.waits {
		st.at, st.waits = now, want
	}
	wait := linkPause
	if kind == "" && isAddress(text) || kind != "" && text == "" {
		wait = 0
	}
	if left := wait - now.Sub(st.at); left > 0 {
		live.Again(left)
		return
	}
	st.asked, st.at = want, time.Time{}
	st.found, st.note, st.err, st.busy = nil, "", "", false
	if kind == "" {
		if text == "" {
			return
		}
		st.busy = true
		ctl.issues().Resolve(v.t().ServerID, agentproto.IssueResolveInput{Text: text, Project: v.t().Project}, func(out agentproto.IssueResolveOutput, err error) {
			if st.asked != want {
				return
			}
			st.busy = false
			if err != nil {
				st.err = ctl.host.FormatError(err)
				return
			}
			st.found, st.note = &out.Link, out.Note
		})
		return
	}
	if v.t().Project == nil {
		st.err = tx.IssueNeedsProject()
		return
	}
	st.busy = true
	ctl.issues().Offers(v.t().ServerID, agentproto.IssueOffersInput{Project: v.t().Project, Kind: kind, Text: text}, func(all []agentproto.ResourceLink, err error) {
		if st.asked != want {
			return
		}
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		st.files[want] = all
	})
}

// relationTo is how what is being linked belongs to the task: what the user
// chose, where such a thing can be that.
func (st *linkState) relationTo(kind string) string {
	if all := relationsOf(kind); !slices.Contains(all, st.relation) {
		return all[0]
	}
	return st.relation
}

// addLink links what was found.
func (v *view) addLink(l agentproto.ResourceLink) {
	l.Relation = v.ctl.links.relationTo(l.Kind)
	v.ctl.closeMenu(v.menuKey("link"))
	v.ctl.link(v.tx, v.a.IssueID, l)
}

// linkFound shows what an address or a name is, and asks for its relation.
func (v *view) linkFound() {
	p, tx, st := v.p, v.tx, &v.ctl.links
	type finding struct {
		link           *agentproto.ResourceLink
		note, err      string
		title, details string
		busy           bool
	}
	live.From(func() finding {
		out := finding{link: st.found, note: st.note, err: st.err, busy: st.busy}
		if l := st.found; l != nil {
			out.title, _ = v.linkWords(*l, false)
			out.details = v.foundNote(*l)
		}
		return out
	}, func(got finding) {
		if got.link == nil {
			text, tone := tx.IssueLinkHelp(), v.tones.Tertiary
			switch {
			case got.err != "":
				text, tone = got.err, v.tones.Secondary
			case got.busy:
				text = tx.IssueLooking()
			}
			ui.Box().Style(wide, s.Padding(6, 10), stays).Children(func() {
				v.text(text, kit.FontLabel, kit.WeightRegular, tone).Style(s.LineHeight(1.5))
			})
			return
		}
		l := *got.link
		ui.Row().Style(wide, s.Padding(8, 10), s.Radius(8), s.Gap(10), middle, stays, s.Background(p.Text.Alpha(.05))).Children(func() {
			ui.Box().Style(square(16)).Children(func() { linkIcon(l.Kind).StandardView(v.tones.Secondary) })
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				v.line(got.title, kit.FontBody, kit.WeightMedium, p.Text)
				v.line(got.details, kit.FontCaption, kit.WeightRegular, v.tones.Tertiary)
				if got.note != "" {
					v.text(got.note, kit.FontCaption, kit.WeightRegular, v.pen.st.Pending).Style(s.LineHeight(1.45))
				}
			})
		})
		ui.Row().Style(wide, s.Height(kit.TouchReach(36)), s.Padding(0, 4, 0, 10), s.Gap(8), middle, stays).Children(func() {
			v.line(tx.IssueItsRelation(), kit.FontLabel, kit.WeightRegular, v.tones.Secondary).Style(s.Grow(1))
			v.relationChoice(l.Kind)
			v.solid("link", tx.IssueLink(), 28, kit.FontLabel, false).OnClick(func() { v.addLink(l) })
		})
	})
}

// relationChoice picks the relation of what is being linked.
func (v *view) relationChoice(kind string) {
	st := &v.ctl.links
	now := func() string { return st.relationTo(kind) }
	v.opener(v.value("relation", v.tx.IssueRelation(), func() {
		v.line(live.Of(func() string { return relationLabel(v.tx, now()) }), kit.FontLabel, kit.WeightMedium, v.p.Text)
	}), picker{key: v.menuKey("relation"), title: v.tx.IssueRelation(), width: 200, end: true, items: func(string) []item {
		var out []item
		for _, r := range relationsOf(kind) {
			out = append(out, item{label: relationLabel(v.tx, r), check: r == now(), do: func() { st.relation = r }})
		}
		return out
	}})
}

// foundNote says what kind of thing was found, where it is, and how it stands.
func (v *view) foundNote(l agentproto.ResourceLink) string {
	tx := v.tx
	var parts []string
	add := func(part string) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	switch l.Kind {
	case agentproto.ResourceRequest, agentproto.ResourceHostIssue:
		if l.Kind == agentproto.ResourceRequest {
			add(tx.IssueRequestKind(hostName(l.ID)))
		} else {
			add(siteName(l.ID) + " issue")
		}
		if u, err := url.Parse(l.ID); err == nil {
			path := strings.Split(strings.Trim(u.Path, "/"), "/")
			if i := slices.IndexFunc(path, func(part string) bool { return slices.Contains([]string{"-", "pull", "issues"}, part) }); i > 0 {
				add(strings.Join(path[:i], "/"))
			}
		}
		add(requestStateLabel(tx, l.State))
	default:
		add(kindLabel(tx, l.Kind))
		_, meta := v.linkWords(l, true)
		add(meta)
	}
	return strings.Join(parts, " · ")
}

func kindLabel(tx locales.Messages, kind string) string {
	switch kind {
	case agentproto.ResourceSession:
		return tx.IssueKindChat()
	case agentproto.ResourceHive:
		return tx.IssueKindHive()
	case agentproto.ResourceFlow:
		return tx.IssueKindFlow()
	case agentproto.ResourceBot:
		return "Bot"
	case agentproto.ResourceSchedule:
		return tx.IssueSchedule()
	case agentproto.ResourceProject:
		return tx.IssueProject()
	case agentproto.ResourceWorktree:
		return tx.IssueKindWorktree()
	case agentproto.ResourceBranch:
		return tx.IssueKindBranch()
	case agentproto.ResourceCommit:
		return tx.IssueKindCommit()
	case agentproto.ResourceCode:
		return tx.IssueKindCode()
	case agentproto.ResourceFile:
		return tx.IssueKindFile()
	case agentproto.ResourceIssue:
		return tx.IssueKindTask()
	}
	return tx.IssueKindWeb()
}

// linkItems are the things of the kind being picked. A press takes one to the
// relation.
func (v *view) linkItems() []item {
	tx, st := v.tx, &v.ctl.links
	take := func(l agentproto.ResourceLink) {
		found := l
		// The field goes back to addresses with the thing in place of one.
		st.kind, st.text, st.asked = "", "", "\x00"
		st.found, st.note, st.err = &found, "", ""
	}
	find := strings.TrimSpace(st.text)
	var items []item
	switch st.kind {
	case agentproto.ResourceIssue:
		items = v.taskItems(find, 7, func(t *task) bool { return t.ID == v.a.IssueID }, func(t *task) {
			take(agentproto.ResourceLink{Resource: issueResource(t.IssueEntry), ResourceSeen: t.Seen(v.ctl.now().UnixMilli())})
		})
	case agentproto.ResourceSession:
		items = v.chatItems(v.ctl.host.Chats(), find, 7, nil, func(_ agentproto.Session, l agentproto.ResourceLink) {
			st.relation = agentproto.RelationWorksOn
			take(l)
		})
	default:
		for _, l := range st.files[st.kind+"\x00"+find] {
			title, meta := v.linkWords(l, true)
			if st.kind == agentproto.ResourceFile {
				meta = ""
			}
			items = append(items, item{mark: func() { linkIcon(l.Kind).StandardView(v.tones.Secondary) }, label: title, hint: meta, do: func() { take(l) }})
		}
	}
	if len(items) == 0 {
		word := tx.IssuesNothingFound()
		if st.busy {
			word = tx.IssueLooking()
		}
		if st.err != "" {
			word = st.err
		}
		items = append(items, item{head: word})
	}
	return items
}

func (v *view) linkChoices() {
	ui.ScrollView().Style(wide, s.MaxHeight(pickerMaxH), s.Gap(2)).Children(func() {
		v.each(func() []numbered { return between(v.linkItems(), 0, 1<<30) }, func(_ int, row ui.Element, _ item, now func() item) {
			row.Style(kit.Hovered(s.Background(v.p.Text.Alpha(.065)))).OnClick(func() { now().do() })
		})
	})
}

// linkKinds are the things that are picked in place of an address.
func (v *view) linkKinds() {
	p, tx, st := v.p, v.tx, &v.ctl.links
	ui.Row().Style(wide, s.MinHeight(34), s.Padding(0, 6), s.Gap(4), s.Wrap(true), middle, stays).Children(func() {
		v.line(tx.IssueOrPick(), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Style(s.Margin(0, 6, 0, 4))
		for _, k := range []struct{ kind, label string }{
			{agentproto.ResourceCommit, tx.IssueKindCommit()}, {agentproto.ResourceFile, tx.IssueKindFile()},
			{agentproto.ResourceIssue, tx.IssueAnotherTask()}, {agentproto.ResourceSession, tx.IssueKindChat()},
		} {
			on := live.Of(func() bool { return st.kind == k.kind })
			lights := s.Of(s.TextColor(p.Text), s.Background(p.Text.Alpha(.05)))
			ui.ButtonBase().Key(k.kind).Style(s.Height(kit.TouchReach(24)), s.Padding(0, 8, 0, 6), s.Radius(7), s.Gap(5), middle, stays, s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.16)), s.TextColor(v.tones.Secondary),
				kit.Hovered(lights), s.When(on, lights)).KeepFocus().FocusRing(false).Label(k.label).AccessSelected(on).Children(func() {
				linkIcon(k.kind).DrawView(12, s.Color{}, sfsymbols.Medium, true).Style(stays)
				v.line(k.label, kit.FontCaption, kit.WeightMedium, s.Color{})
			}).OnClick(func() {
				if on() {
					st.kind = ""
				} else {
					st.kind = k.kind
				}
				st.text, st.found, st.note, st.err, st.asked = "", nil, "", "", "\x00"
			})
		}
	})
}
