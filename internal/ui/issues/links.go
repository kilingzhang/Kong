package issues

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// partHead heads a part of a task, with what adds to it.
func (v *view) partHead(c *ui.Context, key, label string, count int, add string, open func(anchor ui.Element)) {
	ui.Row(c.Key(key)).FillWidth().Height(28).Padding(0, 4, 0, 10).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		v.line(c, label, kit.FontLabel, kit.WeightStrong, v.tones.Secondary)
		n := ""
		if count > 0 {
			n = itoa(int64(count))
		}
		v.line(c, n, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).FontFeatures("tnum").Grow(1)
		if open != nil && !v.fixed() {
			open(v.iconButton(c, "add", kit.NewTabIcon, 24, 0, add, v.tones.Tertiary))
		}
	})
}

// ---- chats ----

// chatPart lists the chats of the task and the hives that work on it.
func (v *view) chatPart(c *ui.Context) {
	chats := v.links(func(l agentproto.ResourceLink) bool { return isChat(l) && !v.inWorkflow(l) })
	// Those at work come first, then the last ones to have moved.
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
	slices.SortStableFunc(chats, func(a, b agentproto.ResourceLink) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return int(min(1, max(-1, v.chatMoved(b)-v.chatMoved(a))))
	})
	v.space(c, "gap-chats", 18)
	v.partHead(c, "chats-head", v.tx.IssueChats(), len(chats), v.tx.IssueAddChat(), func(add ui.Element) {
		key := v.menuKey("chats")
		add.OnClick(func() { v.ctl.openMenu(key) })
		v.picker(c, add, v.chatPicker(c, key, v.t.ID, true))
	})
	for _, l := range chats {
		v.chatLine(c, l)
	}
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
func (v *view) seenMark(c *ui.Context, state string) {
	ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() {
		switch state {
		case agentproto.SeenWaiting:
			ui.Box(c.Key("dot")).Size(7, 7).Radius(3.5).Background(v.pen.st.Pending)
		case agentproto.SeenRunning:
			kit.RenderPixelOrbitSpinner(c, 11, v.th.Dark, kit.SidebarStatusSpritePalette(v.pen.st.Running), v.still)
		case agentproto.SeenFailed:
			ui.Box(c.Key("dot")).Size(7, 7).Radius(3.5).Background(v.p.Danger)
		case agentproto.SeenGone:
			trashIcon.DrawView(c, 11, v.tones.Tertiary, sfsymbols.Medium, true)
		default:
			kit.CheckIcon.DrawView(c, 9, v.tones.Tertiary, sfsymbols.Bold, false)
		}
	})
}

// chatLine is a chat of the task as one line. A press on it opens the chat
// beside the task.
func (v *view) chatLine(c *ui.Context, l agentproto.ResourceLink) {
	p, tx := v.p, v.tx
	sess, known := v.ctl.session(l)
	title := chatTitle(tx, &l)
	here := known && sess.ID == v.a.Here
	row := v.lineBox(c, "chat-"+l.LinkID, title, 34)
	if known && sess.ID == v.a.Beside && v.a.Beside != "" {
		row.Background(p.Text.Alpha(.065))
	}
	row.Children(func() {
		v.seenMark(c, l.State)
		tone := p.Text
		if !l.Current() || l.State == agentproto.SeenGone {
			tone = v.tones.Secondary
		}
		v.line(c, title, kit.FontBody, kit.WeightMedium, tone).Shrink(1).MinWidth(60)
		ui.Box(c.Key("note")).Grow(1).Shrink(1000).MinWidth(0).Children(func() {
			if note := chatNote(tx, l); note != "" && !v.compact {
				v.line(c, note, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary)
			}
		})
		if here {
			ui.Box(c.Key("here")).Height(16).Padding(0, 5).Radius(4).Center().Shrink(0).Background(p.Accent.Alpha(.12)).Children(func() {
				v.line(c, tx.IssueThisChat(), kit.FontMicro, kit.WeightMedium, p.Accent)
			})
		}
		if !v.compact {
			display := kit.SessionCheckoutDisplay{Label: l.Branch}
			if known {
				display = kit.ResolveSessionCheckoutDisplay(sess, l.Branch)
			}
			if display.Label != "" {
				ui.Row(c.Key("branch")).MaxWidth(200).Shrink(1).MinWidth(0).Children(func() {
					kit.RenderSessionCheckoutTag(c, kit.SessionCheckoutTagOpts{
						Dark: v.th.Dark, Palette: p, Display: display, FontSize: kit.FontCaption, IconSize: 10, PillHeight: 14, LabelColor: v.side.Meta,
						Shrink: 1, TextTranslateY: -0.75, Tooltip: kit.SessionCheckoutTooltip(tx, display),
					})
				})
			}
		}
		v.chatAgent(c, l, sess, known)
		v.age(c, v.chatMoved(l), l.State == agentproto.SeenRunning)
	})
	if known {
		row.OnClick(func() { v.ctl.host.OpenChat(sess.ID) })
	} else {
		row.OnClick(func() { v.openLink(l) })
	}
	v.lineMenu(c, row, "chat-"+l.LinkID, title, func() []item {
		out := []item{{label: tx.IssueOpenChat(), do: func() {
			if known {
				v.ctl.host.OpenChat(sess.ID)
			}
		}, off: !known}}
		if !v.fixed() {
			out = append(out, item{line: true}, item{label: tx.IssueUnlink(), danger: true, do: func() { v.ctl.unlink(tx, v.t.ID, l) }})
		}
		return out
	})
}

// chatAgent is the agent of a chat, with its computer when that is not the one
// the task lives on.
func (v *view) chatAgent(c *ui.Context, l agentproto.ResourceLink, sess agentproto.Session, known bool) {
	if l.Kind == agentproto.ResourceHive {
		ui.Box(c.Key("engine")).Size(16, 16).Center().Shrink(0).Children(func() {
			kit.AgentCollabIcon.DrawView(c, 13, v.side.Meta, sfsymbols.Medium, true)
		})
		return
	}
	device := ""
	if known {
		_, device = v.ctl.host.ChatPlace(sess)
	} else if l.Device != v.t.Home {
		device = v.ctl.host.DeviceLabel(l.Device)
	}
	if device == "" {
		v.engine(c, "engine", l.Agent, 13)
		return
	}
	kit.RenderSessionDevices(c, v.tx, kit.SessionDevicesOpts{
		Devices: kit.SessionDevices{Files: device, Engine: l.Agent, EngineLabel: kit.EngineName(l.Agent)},
		Dark:    v.th.Dark, FontSize: kit.FontCaption, Color: v.side.Meta, NameMaxWidth: 112, TextOffsetY: -0.75,
	}).Shrink(0)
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

func (v *view) age(c *ui.Context, ms int64, running bool) {
	tone, weight := v.side.Meta, kit.WeightRegular
	if running {
		tone, weight = v.pen.st.Running, kit.WeightMedium
	}
	ui.Row(c.Key("age")).Width(34).Shrink(0).Justify(ui.End).Children(func() {
		v.line(c, kit.FormatRelativeAge(v.tx, v.now, ms), kit.FontCaption, weight, tone).FontFeatures("tnum")
	})
}

// lineBox is the button that a line of a task is.
func (v *view) lineBox(c *ui.Context, key, label string, h float32) ui.Element {
	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(v.reach(h)).Padding(0, 10).Radius(8).Gap(9).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label)
	if m := v.ctl.menus[v.menuKey("line-"+key)]; row.Pressed() || kit.TouchHover(c, row) || m != nil && m.open {
		row.Background(v.p.Text.Alpha(.04))
	}
	return row
}

// lineMenu hangs what can be done with a line on it.
func (v *view) lineMenu(c *ui.Context, row ui.Element, key, title string, items func() []item) {
	v.hangMenu(c, row, v.menuKey("line-"+key), title, 224, items)
}

// chatPicker finds a chat to work on a task. withNew offers a new one first.
func (d *pen) chatPicker(c *ui.Context, key, id string, withNew bool) picker {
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
				mark: func() { kit.NewTabIcon.StandardView(c, d.p.Accent) }, label: tx.IssueNewChat(), accent: true,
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
			loose = d.chatItems(c, without, "", 5, has, work)
		}
		found := d.chatItems(c, chats, find, 8, has, work)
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
func (d *pen) chatItems(c *ui.Context, all []agentproto.Session, find string, limit int, but func(agentproto.ResourceLink) bool, pick func(agentproto.Session, agentproto.ResourceLink)) []item {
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
		for _, s := range []string{project, device, kit.FormatRelativeAge(d.tx, d.now, sess.UpdatedAt)} {
			if s != "" {
				hint = append(hint, s)
			}
		}
		out = append(out, item{
			mark: func() { d.engine(c, "engine", sess.EffectiveEngine(), 13) }, label: title, hint: strings.Join(hint, " · "),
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
func (v *view) linkPart(c *ui.Context) {
	links := v.links(func(l agentproto.ResourceLink) bool { return !isChat(l) && !v.inWorkflow(l) })
	slices.SortStableFunc(links, func(a, b agentproto.ResourceLink) int { return linkRank(a) - linkRank(b) })
	v.space(c, "gap-links", 14)
	v.partHead(c, "links-head", v.tx.IssueLinks(), len(links), v.tx.IssueAddLink(), func(add ui.Element) {
		key := v.menuKey("link")
		add.OnClick(func() {
			v.ctl.links = linkState{issue: v.t.ID, relation: agentproto.RelationRelated, files: map[string][]agentproto.ResourceLink{}}
			v.ctl.openMenu(key)
		})
		v.linkPanel(c, add, key)
	})
	for _, l := range links {
		v.linkLine(c, l)
	}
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
		return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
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
		when := d.ctl.ago(tx, cmp.Or(l.SeenAtMs, l.AtMs, d.now.UnixMilli()))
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

func (v *view) linkLine(c *ui.Context, l agentproto.ResourceLink) {
	p, tx := v.p, v.tx
	title, meta := v.linkWords(l, v.compact)
	row := v.lineBox(c, "link-"+l.LinkID, title, 32)
	if why := v.linkWhy(l); why != "" {
		row.Tooltip(why)
	}
	row.Children(func() {
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() {
			if l.Kind == agentproto.ResourceIssue {
				if o, ok := v.ctl.look.byID[l.ID]; ok {
					v.ring(c, "ring", o, 15)
					return
				}
			}
			linkIcon(l.Kind).StandardView(c, v.tones.Secondary)
		})
		v.line(c, title, kit.FontBody, kit.WeightMedium, p.Text).Shrink(1).MinWidth(60)
		ui.Box(c.Key("grow")).Grow(1).MinWidth(0)
		if len(l.ChangedSince) > 0 {
			v.line(c, tx.IssueChangedSince(), kit.FontCaption, kit.WeightRegular, v.pen.st.Pending).Shrink(0)
		}
		if l.Kind == agentproto.ResourceRequest && (l.State == agentproto.SeenOpen || l.State == agentproto.SeenDraft) {
			word := map[string]string{
				agentproto.SeenPassed: tx.IssueChecksPassed(), agentproto.SeenBroken: tx.IssueChecksFailed(), agentproto.SeenPending: tx.IssueChecksRunning(),
			}[l.Checks]
			if tone, ok := v.checksTone(l.Checks); ok {
				v.line(c, word, kit.FontCaption, kit.WeightMedium, tone).Shrink(0)
			}
		}
		if l.CloseWhenMerged {
			v.line(c, tx.IssueClosesIt(), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Shrink(0)
		}
		v.line(c, meta, kit.FontCaption, kit.WeightRegular, v.side.Meta).Shrink(0).MaxWidth(240)
	})
	row.OnClick(func() { v.openLink(l) })
	v.lineMenu(c, row, "link-"+l.LinkID, title, func() []item { return v.linkMenu(l) })
}

// openLink shows what a link names. Another task opens in place of this one on
// the page, and beside the chat it is shown next to.
func (v *view) openLink(l agentproto.ResourceLink) {
	if l.Kind == agentproto.ResourceIssue {
		if _, ok := v.ctl.issues().Get(l.ID); ok {
			if v.a.Place == "page" {
				v.ctl.show(l.ID)
			} else {
				v.ctl.host.OpenBeside(v.a.Here, l.ID)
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

func isAddress(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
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
	if l.Kind == agentproto.ResourceRequest && l.State != agentproto.SeenMerged && v.t.Open() {
		out = append(out, item{label: tx.IssueCloseWhenMerged(), check: l.CloseWhenMerged, do: again(func(n *agentproto.ResourceLink) { n.CloseWhenMerged = !l.CloseWhenMerged })})
	}
	return append(out, item{line: true}, item{label: tx.IssueUnlink(), danger: true, do: func() { v.ctl.unlink(tx, v.t.ID, l) }})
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
func (v *view) linkPanel(c *ui.Context, anchor ui.Element, key string) {
	p, tx := v.p, v.tx
	menu := v.ctl.menu(key)
	st := &v.ctl.links
	if !menu.open && !kit.PhoneSheetShown(c, key) || st.issue != v.t.ID {
		return
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: key, Open: &menu.open, Title: tx.IssueAddLink(), SheetBg: v.surf.PopoverBg, BorderCol: v.surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(6, 0, 0, 0).AttachEdgeMargin(10).Label(tx.IssueAddLink())
			v.menuPanel(panel, min(452, v.a.W-24)).Gap(4)
		}
		sep := func(key string) { ui.Box(c.Key(key)).FillWidth().Height(0.5).Background(p.Text.Alpha(.10)).Shrink(0) }
		body := func() {
			hint := map[string]string{
				"": tx.IssueLinkHint(), agentproto.ResourceCommit: tx.IssueCommitHint(), agentproto.ResourceFile: tx.IssueFileHint(),
				agentproto.ResourceIssue: tx.IssueDuplicateHint(), agentproto.ResourceSession: tx.IssueChatHint(),
			}[st.kind]
			ui.Row(c.Key("field")).FillWidth().Height(v.reach(32)).Padding(0, 10).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.TextInputBase(c.Key("text"), &st.text).Grow(1).MinWidth(0).FontSize(kit.FontBody).TextColor(p.Text).
					Placeholder(hint).PlaceholderColor(v.tones.Tertiary).Label(hint).AutoFocus().
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter || st.found == nil {
							return false
						}
						v.addLink(*st.found, menu)
						return true
					})
				if st.busy {
					kit.RenderPixelOrbitSpinner(c, 13, v.th.Dark, p, v.still)
				}
			})
			sep("s0")
			if st.kind == "" {
				v.linkFound(c, menu)
			} else {
				v.linkChoices(c)
			}
			sep("s1")
			v.linkKinds(c)
		}
		if sheet {
			ui.Column(c.Key("body")).FillWidth().Padding(4, 0, 12, 0).Gap(6).Children(body)
			return
		}
		panel.Children(body)
	})
	v.lookUp(c)
}

// lookUp finds what stands in the field, once the user pauses.
func (v *view) lookUp(c *ui.Context) {
	ctl, st, tx := v.ctl, &v.ctl.links, v.tx
	text, kind := strings.TrimSpace(st.text), st.kind
	want := kind + "\x00" + text
	if want == st.asked || kind == agentproto.ResourceIssue || kind == agentproto.ResourceSession {
		return
	}
	if st.at.IsZero() || want != st.waits {
		st.at, st.waits = v.now, want
	}
	wait := linkPause
	if kind == "" && isAddress(text) || kind != "" && text == "" {
		wait = 0
	}
	if left := wait - v.now.Sub(st.at); left > 0 {
		c.After(left)
		return
	}
	st.asked, st.at = want, time.Time{}
	st.found, st.note, st.err, st.busy = nil, "", "", false
	if kind == "" {
		if text == "" {
			return
		}
		st.busy = true
		ctl.issues().Resolve(v.t.ServerID, agentproto.IssueResolveInput{Text: text, Project: v.t.Project}, func(out agentproto.IssueResolveOutput, err error) {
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
	if v.t.Project == nil {
		st.err = tx.IssueNeedsProject()
		return
	}
	st.busy = true
	ctl.issues().Offers(v.t.ServerID, agentproto.IssueOffersInput{Project: v.t.Project, Kind: kind, Text: text}, func(all []agentproto.ResourceLink, err error) {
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

// addLink links what was found.
func (v *view) addLink(l agentproto.ResourceLink, menu *menuState) {
	l.Relation = v.ctl.links.relation
	if !slices.Contains(relationsOf(l.Kind), l.Relation) {
		l.Relation = relationsOf(l.Kind)[0]
	}
	menu.open = false
	v.ctl.link(v.tx, v.t.ID, l)
}

// linkFound shows what an address or a name is, and asks for its relation.
func (v *view) linkFound(c *ui.Context, menu *menuState) {
	p, tx, st := v.p, v.tx, &v.ctl.links
	if st.found == nil {
		text, tone := tx.IssueLinkHelp(), v.tones.Tertiary
		switch {
		case st.err != "":
			text, tone = st.err, v.tones.Secondary
		case st.busy:
			text = tx.IssueLooking()
		}
		ui.Box(c.Key("help")).FillWidth().Padding(6, 10).Shrink(0).Children(func() {
			v.text(c, text, kit.FontLabel, kit.WeightRegular, tone).LineHeight(1.5)
		})
		return
	}
	l := *st.found
	title, _ := v.linkWords(l, false)
	ui.Row(c.Key("found")).FillWidth().Padding(8, 10).Radius(8).Gap(10).AlignItems(ui.Center).Shrink(0).Background(p.Text.Alpha(.05)).Children(func() {
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { linkIcon(l.Kind).StandardView(c, v.tones.Secondary) })
		ui.Column(c.Key("words")).Grow(1).MinWidth(0).Gap(2).Children(func() {
			v.line(c, title, kit.FontBody, kit.WeightMedium, p.Text)
			v.line(c, v.foundNote(l), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary)
			if st.note != "" {
				v.text(c, st.note, kit.FontCaption, kit.WeightRegular, v.pen.st.Pending).LineHeight(1.45)
			}
		})
	})
	ui.Row(c.Key("relation")).FillWidth().Height(v.reach(36)).Padding(0, 4, 0, 10).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		v.line(c, tx.IssueItsRelation(), kit.FontLabel, kit.WeightRegular, v.tones.Secondary).Grow(1)
		v.relationChoice(c, l.Kind)
		v.solid(c, "link", tx.IssueLink(), 28, kit.FontLabel, false).OnClick(func() { v.addLink(l, menu) })
	})
}

// relationChoice picks the relation of what is being linked.
func (v *view) relationChoice(c *ui.Context, kind string) {
	st, key := &v.ctl.links, v.menuKey("relation")
	all := relationsOf(kind)
	if !slices.Contains(all, st.relation) {
		st.relation = all[0]
	}
	b := v.value(c, "relation", v.tx.IssueRelation(), func() { v.line(c, relationLabel(v.tx, st.relation), kit.FontLabel, kit.WeightMedium, v.p.Text) })
	b.OnClick(func() { v.ctl.openMenu(key) })
	v.picker(c, b, picker{key: key, title: v.tx.IssueRelation(), width: 200, end: true, items: func(string) []item {
		var out []item
		for _, r := range all {
			out = append(out, item{label: relationLabel(v.tx, r), check: r == st.relation, do: func() { st.relation = r }})
		}
		return out
	}})
}

// foundNote says what kind of thing was found, where it is, and how it stands.
func (v *view) foundNote(l agentproto.ResourceLink) string {
	tx := v.tx
	var parts []string
	add := func(s string) {
		if s != "" {
			parts = append(parts, s)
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
			if i := slices.IndexFunc(path, func(s string) bool { return slices.Contains([]string{"-", "pull", "issues"}, s) }); i > 0 {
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

// linkChoices lists the things of the kind being picked. A press takes one to
// the relation.
func (v *view) linkChoices(c *ui.Context) {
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
		items = v.taskItems(c, find, 7, func(t *task) bool { return t.ID == v.t.ID }, func(t *task) {
			take(agentproto.ResourceLink{Resource: issueResource(t.IssueEntry), ResourceSeen: t.Seen(v.now.UnixMilli())})
		})
	case agentproto.ResourceSession:
		items = v.chatItems(c, v.ctl.host.Chats(), find, 7, nil, func(_ agentproto.Session, l agentproto.ResourceLink) {
			st.relation = agentproto.RelationWorksOn
			take(l)
		})
	default:
		for _, l := range st.files[st.kind+"\x00"+find] {
			title, meta := v.linkWords(l, true)
			if st.kind == agentproto.ResourceFile {
				meta = ""
			}
			items = append(items, item{mark: func() { linkIcon(l.Kind).StandardView(c, v.tones.Secondary) }, label: title, hint: meta, do: func() { take(l) }})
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
	ui.Scroll(c.Key("choices")).FillWidth().MaxHeight(pickerMaxH).Gap(2).Children(func() {
		for i, it := range items {
			row := v.entry(c, i, it, false)
			if row == (ui.Element{}) {
				continue
			}
			if row.Hovered() {
				row.Background(v.p.Text.Alpha(.065))
			}
			row.OnClick(it.do)
		}
	})
}

// linkKinds are the things that are picked in place of an address.
func (v *view) linkKinds(c *ui.Context) {
	p, tx, st := v.p, v.tx, &v.ctl.links
	ui.Row(c.Key("kinds")).FillWidth().MinHeight(34).Padding(0, 6).Gap(4).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
		v.line(c, tx.IssueOrPick(), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Margin(0, 6, 0, 4)
		for _, k := range []struct{ kind, label string }{
			{agentproto.ResourceCommit, tx.IssueKindCommit()}, {agentproto.ResourceFile, tx.IssueKindFile()},
			{agentproto.ResourceIssue, tx.IssueAnotherTask()}, {agentproto.ResourceSession, tx.IssueKindChat()},
		} {
			on := st.kind == k.kind
			b := ui.ButtonBase(c.Key(k.kind)).Height(v.reach(24)).Padding(0, 8, 0, 6).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).
				KeepFocus().FocusRing(false).Label(k.label).AccessSelected(on).Border(.5, p.Text.Alpha(.16))
			tone := v.tones.Secondary
			if on || kit.TouchHover(c, b) {
				tone = p.Text
				b.Background(p.Text.Alpha(.05))
			}
			b.Children(func() {
				linkIcon(k.kind).DrawView(c, 12, tone, sfsymbols.Medium, true).Shrink(0)
				v.line(c, k.label, kit.FontCaption, kit.WeightMedium, tone)
			})
			b.OnClick(func() {
				if st.kind = k.kind; on {
					st.kind = ""
				}
				st.text, st.found, st.note, st.err, st.asked = "", nil, "", "", "\x00"
			})
		}
	})
}
