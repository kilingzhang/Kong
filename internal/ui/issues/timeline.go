package issues

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// happened is a line of the timeline: one change, links that came together, or
// a comment.
type happened struct {
	agentproto.IssueEvent
	links   []agentproto.ResourceLink
	comment *agentproto.IssueCommentView
}

// together is how close links of one author are to be one line.
const together = time.Minute

// rewriting is how close changes of one property by one agent are to be one
// line: it writes the task down again and again while the user talks with it.
const rewriting = 10 * time.Minute

// rewrites puts an agent's change into the line of its last one of the same
// property, which then tells of both. It reports whether there is one.
func rewrites(out []happened, e agentproto.IssueEvent) bool {
	if e.Kind != agentproto.IssueRecordEdit || !e.By.IsAgent() {
		return false
	}
	for i := len(out) - 1; i >= 0 && out[i].Kind == e.Kind && out[i].By.Same(e.By); i-- {
		if out[i].Field == e.Field {
			if e.AtMs-out[i].AtMs >= rewriting.Milliseconds() {
				return false
			}
			out[i].Now, out[i].Seq, out[i].AtMs = e.Now, e.Seq, e.AtMs
			return true
		}
	}
	return false
}

// timeline puts what happened to a task into lines.
func timeline(is *agentproto.Issue) []happened {
	var out []happened
	for _, e := range is.Timeline {
		if rewrites(out, e) {
			continue
		}
		if toldByComment(e, is.Comments) {
			continue
		}
		h := happened{IssueEvent: e}
		if e.Kind == agentproto.IssueRecordComment {
			i := slices.IndexFunc(is.Comments, func(o agentproto.IssueCommentView) bool { return o.ID == e.Comment })
			if i < 0 {
				// It was deleted since.
				continue
			}
			h.comment = &is.Comments[i]
		}
		if joins(e) {
			if n := len(out); n > 0 && len(out[n-1].links) > 0 && out[n-1].By.Same(e.By) && e.AtMs-out[n-1].AtMs < together.Milliseconds() {
				out[n-1].links = append(out[n-1].links, *e.Link)
				continue
			}
			h.links = []agentproto.ResourceLink{*e.Link}
		}
		out = append(out, h)
	}
	return out
}

// manyChecks is how many checks that passed one after another are one line.
const manyChecks = 3

// passedChecks counts the checks that passed one after another, from the first
// line on.
func passedChecks(lines []happened) int {
	n := 0
	for n < len(lines) && lines[n].Kind == agentproto.IssueRecordCheck && lines[n].Check != nil && lines[n].Check.Passed {
		n++
	}
	return n
}

// joins reports whether an event is a link that is told together with others.
func joins(e agentproto.IssueEvent) bool {
	return e.Kind == agentproto.IssueRecordLink && e.Link != nil && e.Was == "" && !starts(e)
}

func (v *view) timelinePart(c *ui.Context) {
	if v.whole == nil {
		return
	}
	tx := v.tx
	v.space(c, "gap-timeline", 18)
	v.partHead(c, "timeline-head", tx.IssueTimeline(), 0, "", nil)
	ui.Column(c.Key("timeline")).FillWidth().Gap(6).Shrink(0).Children(func() {
		if v.whole.Earlier != 0 && !v.away {
			ui.Row(c.Key("earlier")).FillWidth().Height(v.reach(26)).Padding(0, 0, 0, 1).AlignItems(ui.Center).Shrink(0).Children(func() {
				if v.t.LoadingEarlier() {
					ui.Row(c.Key("wait")).Padding(0, 0, 0, 10).Children(func() { kit.RenderPixelOrbitSpinner(c, 13, v.th.Dark, v.p, v.still) })
					return
				}
				v.word(c, "b", tx.IssueEarlier()).OnClick(func() { v.ctl.issues().Earlier(v.t.ID) })
			})
		}
		for lines := timeline(v.whole); len(lines) > 0; {
			n := 1
			switch h, passed := lines[0], passedChecks(lines); {
			case h.comment != nil:
				v.comment(c, *h.comment)
			case passed >= manyChecks:
				v.checks(c, lines[:passed])
				n = passed
			default:
				v.event(c, h)
			}
			lines = lines[n:]
		}
	})
}

// event is a change as one small line.
func (v *view) event(c *ui.Context, h happened) {
	text := v.eventText(h)
	if text == "" {
		return
	}
	row := ui.Row(c.Key("event-"+itoa(h.Seq)+h.Field)).FillWidth().MinHeight(24).Padding(0, 10).Gap(9).AlignItems(ui.Center).Shrink(0)
	v.eventLine(c, row, h, text, nil)
}

// checks is a run of checks that passed: one line, which opens to all of them.
// What failed is never among them.
func (v *view) checks(c *ui.Context, run []happened) {
	st := v.st
	seen := func(h happened) bool { return st.checks[h.Seq] }
	open := slices.ContainsFunc(run, seen)
	ui.Column(c.Key("checks-" + itoa(run[0].Seq))).FillWidth().Shrink(0).Children(func() {
		text := v.tx.IssueChecksPassedInARow(len(run))
		row := ui.ButtonBase(c.Key("all")).FillWidth().MinHeight(v.reach(24)).Padding(0, 10).Radius(6).Gap(9).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
			KeepFocus().Label(text).Expanded(open)
		if row.Pressed() || kit.TouchHover(c, row) {
			row.Background(v.p.Text.Alpha(.03))
		}
		v.eventLine(c, row, run[len(run)-1], text, func() {
			ic := forwardIcon
			if open {
				ic = downIcon
			}
			ic.DrawView(c, 8, v.tones.Tertiary, sfsymbols.Bold, true)
		})
		row.OnClick(func() {
			if st.checks == nil {
				st.checks = map[int64]bool{}
			}
			for _, h := range run {
				delete(st.checks, h.Seq)
			}
			if !open {
				st.checks[run[0].Seq] = true
			}
		})
		var each func()
		if open {
			each = func() {
				ui.Column(c.Key("lines")).FillWidth().Padding(4, 0, 0, 25).Gap(4).Shrink(0).Children(func() {
					for _, h := range run {
						v.event(c, h)
					}
				})
			}
		}
		kit.Reveal(c, "each", v.still, each)
	})
}

// eventLine fills the row of a change: its mark, what happened, who did it, and
// when. fold draws the mark of a line that opens.
func (v *view) eventLine(c *ui.Context, row ui.Element, h happened, text string, fold func()) {
	row.Children(func() {
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { v.eventMark(c, h) })
		ui.Row(c.Key("words")).Gap(9).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			quiet := func(s string) { v.line(c, s, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Shrink(0) }
			said := v.line(c, text, kit.FontLabel, kit.WeightRegular, v.tones.Secondary).Shrink(1).MinWidth(0)
			if fold == nil {
				said.Tooltip(text)
			} else {
				ui.Box(c.Key("fold")).Size(10, 16).Margin(0, 0, 0, -4).Center().Shrink(0).Children(fold)
			}
			if (h.By.IsAgent() || h.By.Kind == agentproto.IssueByKong && h.By.ID != "") && !starts(h.IssueEvent) && !v.compact {
				quiet("·")
				v.line(c, v.authorName(h.By), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Shrink(4).MinWidth(40).MaxWidth(200)
			}
			quiet("·")
			quiet(v.ctl.ago(v.tx, h.AtMs))
			if was := v.replaced(h); was != nil {
				back := ui.ButtonBase(c.Key("back")).Height(v.reach(22)).Padding(0, 6).Radius(6).Center().Shrink(0).KeepFocus().Label(v.tx.IssuePutBack()).
					Tooltip(v.tx.IssuePutBackHint(agentproto.ShortText(h.Was, 240)))
				if back.Pressed() || kit.TouchHover(c, back) {
					back.Background(v.p.Hover)
				}
				back.Children(func() { v.line(c, v.tx.IssuePutBack(), kit.FontLabel, kit.WeightMedium, v.tones.Secondary) })
				back.OnClick(func() { v.ctl.edit(v.tx, []string{v.t.ID}, *was) })
			}
		})
	})
}

// replaced is the edit that puts back a title or a description an agent wrote
// over, or nil when there was none or it stands again.
func (v *view) replaced(h happened) *agentproto.IssueEdit {
	if h.Kind != agentproto.IssueRecordEdit || !h.By.IsAgent() || strings.TrimSpace(h.Was) == "" || v.fixed() {
		return nil
	}
	switch h.Field {
	case agentproto.IssueFieldTitle:
		if h.Was != v.whole.Title {
			return &agentproto.IssueEdit{Title: &h.Was}
		}
	case agentproto.IssueFieldDescription:
		if h.Was != v.whole.Description {
			return &agentproto.IssueEdit{Description: &h.Was}
		}
	}
	return nil
}

// starts reports whether an event is a chat, a hive, or a run of a Workflow
// that begins to work on the task.
func starts(e agentproto.IssueEvent) bool {
	return e.Kind == agentproto.IssueRecordLink && e.Link != nil && (isChat(*e.Link) || e.Link.Kind == agentproto.ResourceFlow) &&
		e.Now == agentproto.RelationWorksOn && e.Was == ""
}

func (v *view) eventMark(c *ui.Context, h happened) {
	tone := v.tones.Tertiary
	draw := func(ic kit.IconRef, size float32) { ic.DrawView(c, size, tone, sfsymbols.Medium, true) }
	switch h.Kind {
	case agentproto.IssueRecordEdit:
		switch h.Field {
		case agentproto.IssueFieldStage:
			svg := ringNew
			if h.Now != "" {
				svg = stageRing(h.Now, v.ctl.stagesOf(v.t.Project))
			}
			ui.Image(c, svg).Size(14, 14).TextColor(tone)
		case agentproto.IssueFieldPriority:
			v.bars(c, "bars", h.Now)
		case agentproto.IssueFieldLabels:
			draw(labelIcon, 11)
		case agentproto.IssueFieldProject:
			draw(kit.AgentFolderIcon, 12)
		default:
			draw(editIcon, 11)
		}
	case agentproto.IssueRecordLink, agentproto.IssueRecordUnlink, agentproto.IssueRecordSeen:
		if h.Link == nil {
			draw(kit.TaskIcon, 12)
			return
		}
		if isChat(*h.Link) && h.Link.Kind == agentproto.ResourceSession {
			v.engine(c, "engine", h.Link.Agent, 12)
			return
		}
		draw(linkIcon(h.Link.Kind), 12)
	case agentproto.IssueRecordBox:
		if h.Now != "" {
			kit.CheckIcon.DrawView(c, 9, tone, sfsymbols.Bold, false)
			return
		}
		draw(editIcon, 11)
	case agentproto.IssueRecordCheck:
		if h.Check != nil && !h.Check.Passed {
			crossIcon.DrawView(c, 9, v.p.Danger, sfsymbols.Bold, false)
			return
		}
		kit.CheckIcon.DrawView(c, 9, v.p.Success, sfsymbols.Bold, false)
	case agentproto.IssueRecordClose:
		v.actMark(c, "mark", h.Now)
	case agentproto.IssueRecordReopen:
		ui.Image(c, ringOpen).Size(14, 14).TextColor(tone)
	case agentproto.IssueRecordDelete, agentproto.IssueRecordRestore:
		draw(trashIcon, 12)
	case agentproto.IssueRecordMoved:
		draw(computerIcon, 12)
	default:
		v.author(c, "who", h.By)
	}
}

// eventText tells a change in one sentence.
func (v *view) eventText(h happened) string {
	tx := v.tx
	switch h.Kind {
	case agentproto.IssueRecordOpen:
		if h.By.IsAgent() {
			return tx.IssueMadeByAgent()
		}
		return tx.IssueMadeByYou()
	case agentproto.IssueRecordEdit:
		return v.editText(h.IssueEvent)
	case agentproto.IssueRecordBox:
		if h.Now != "" {
			return tx.IssueTicked(h.Field)
		}
		return tx.IssueUnticked(h.Field)
	case agentproto.IssueRecordLink:
		if h.Link == nil {
			return ""
		}
		switch {
		case h.Was != "":
			return tx.IssueRelationNow(v.linkName(*h.Link), relationLabel(tx, h.Now))
		case starts(h.IssueEvent) && h.Link.Kind == agentproto.ResourceFlow:
			return tx.IssueFlowBegan(v.flowName(h.Link))
		case starts(h.IssueEvent) && h.Link.Kind == agentproto.ResourceHive:
			return tx.IssueHiveBegan(chatTitle(tx, h.Link))
		case starts(h.IssueEvent):
			return tx.IssueChatBegan(chatTitle(tx, h.Link))
		}
		names := v.linkNames(h.links)
		return closeUp(tx.IssueLinked(names), names)
	case agentproto.IssueRecordUnlink:
		if h.Link == nil {
			return ""
		}
		name := v.linkName(*h.Link)
		return closeUp(tx.IssueUnlinked(name), name)
	case agentproto.IssueRecordSeen:
		if h.Link == nil {
			return ""
		}
		if h.Link.Kind == agentproto.ResourceFlow {
			// The timeline tells that a run is over, and that it went on
			// after that.
			switch name := v.flowName(h.Link); {
			case h.Now != agentproto.SeenClosed:
				return tx.IssueFlowWentOn(name)
			case h.Link.Note != "":
				return tx.IssueFlowEnded(name, v.ctl.host.FlowWord(tx, h.Link.Note))
			default:
				return tx.IssueFlowStopped(name)
			}
		}
		state := requestStateLabel(tx, h.Now)
		if h.Now == agentproto.SeenOpen {
			state = tx.IssueIsOpen()
		}
		if state == "" {
			return ""
		}
		return tx.IssueStateNow(v.linkName(*h.Link), state)
	case agentproto.IssueRecordCheck:
		if h.Check == nil {
			return ""
		}
		command := agentproto.ShortText(strings.Join(strings.Fields(h.Check.Command), " "), 120)
		if h.Check.Passed {
			return tx.IssueCheckPassed(command)
		}
		return tx.IssueCheckFailed(command)
	case agentproto.IssueRecordClose:
		if h.Link != nil {
			return tx.IssueClosedByMerge(v.linkName(*h.Link), endingLabel(tx, h.Now))
		}
		return tx.IssueWasClosed(endingLabel(tx, h.Now))
	case agentproto.IssueRecordReopen:
		return tx.IssueWasReopened()
	case agentproto.IssueRecordDelete:
		return tx.IssueWasDeleted()
	case agentproto.IssueRecordRestore:
		return tx.IssueWasRestored()
	case agentproto.IssueRecordMoved:
		return tx.IssueWasMoved(v.ctl.host.DeviceLabel(h.Was), v.ctl.host.DeviceLabel(h.Now))
	}
	return ""
}

func (v *view) editText(e agentproto.IssueEvent) string {
	tx := v.tx
	switch e.Field {
	case agentproto.IssueFieldTitle:
		return tx.IssueTitleNow(e.Now)
	case agentproto.IssueFieldDescription:
		return tx.IssueTextWasChanged()
	case agentproto.IssueFieldStage:
		return tx.IssueStageNow(stageLabel(tx, e.Was), stageLabel(tx, e.Now))
	case agentproto.IssueFieldPriority:
		return tx.IssuePriorityNow(priorityLabel(tx, e.Was), priorityLabel(tx, e.Now))
	case agentproto.IssueFieldProject:
		if e.Now == "" {
			return tx.IssueProjectGone(e.Was)
		}
		return tx.IssueProjectNow(e.Now)
	case agentproto.IssueFieldLabels:
		if e.Now == "" {
			return tx.IssueLabelsGone()
		}
		return tx.IssueLabelsNow(strings.ReplaceAll(e.Now, ", ", tx.IssueListComma()))
	}
	return ""
}

// linkName is what a sentence calls something the task links.
func (v *view) linkName(l agentproto.ResourceLink) string {
	tx := v.tx
	switch l.Kind {
	case agentproto.ResourceCommit:
		return tx.IssueNameCommit(l.ID[:min(7, len(l.ID))])
	case agentproto.ResourceRequest:
		return tx.IssueNameRequest(hostName(l.ID), requestNumber(l))
	case agentproto.ResourceHostIssue:
		return siteName(l.ID) + " issue " + requestNumber(l)
	case agentproto.ResourceIssue:
		return v.ctl.linkedName(l)
	case agentproto.ResourceWorktree:
		if l.State == agentproto.SeenUncommitted {
			return tx.IssueNameUncommitted()
		}
	case agentproto.ResourceSession:
		return tx.IssueNameChat(chatTitle(tx, &l))
	case agentproto.ResourceFlow:
		return tx.IssueNameOther(tx.IssueKindFlow(), v.flowName(&l))
	}
	name := l.Title
	if name == "" {
		name = l.ID
	}
	return tx.IssueNameOther(kindLabel(tx, l.Kind), name)
}

// linkNames lists what came together, the first three of many.
func (v *view) linkNames(all []agentproto.ResourceLink) string {
	const most = 3
	var names []string
	for _, l := range all[:min(most, len(all))] {
		names = append(names, v.linkName(l))
	}
	switch rest := len(all) - len(names); {
	case rest > 0:
		return v.tx.IssueListMore(strings.Join(names, v.tx.IssueListComma()), rest)
	case len(names) > 1:
		n := len(names) - 1
		return closeUp(v.tx.IssueListAnd(strings.Join(names[:n], v.tx.IssueListComma()), names[n]), names[n])
	}
	return strings.Join(names, "")
}

// closeUp takes out the space before part in a sentence when Chinese stands on
// both sides of it. It belongs there only next to a Latin word or a number.
func closeUp(s, part string) string {
	head, ok := strings.CutSuffix(s, part)
	if !ok {
		return s
	}
	before, _ := utf8.DecodeLastRuneInString(strings.TrimSuffix(head, " "))
	after, _ := utf8.DecodeRuneInString(part)
	if unicode.Is(unicode.Han, before) && unicode.Is(unicode.Han, after) {
		return strings.TrimSuffix(head, " ") + part
	}
	return s
}

// ---- comments ----

// comment is something said about the task, by a chat or by the user.
func (v *view) comment(c *ui.Context, cm agentproto.IssueCommentView) {
	p, tx, st := v.p, v.tx, v.st
	mine := cm.By.Kind == agentproto.IssueByPerson
	name := v.authorName(cm.By)
	key := "comment-" + cm.ID
	card := ui.Column(c.Key(key)).FillWidth().Margin(4, 0).Radius(10).Padding(10, 12, 11, 12).Gap(5).Shrink(0).
		Background(p.SurfaceRaised).Border(.5, p.Text.Alpha(.10)).Shadow(0, 1, 3, 0, ui.RGBA(23, 25, 38, .05))
	menu := func() []item { return v.commentMenu(cm, mine) }
	card.Children(func() {
		ui.Row(c.Key("who")).FillWidth().Height(18).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			v.author(c, "mark", cm.By)
			v.line(c, name, kit.FontLabel, kit.WeightMedium, p.Text).Shrink(1).MinWidth(0)
			v.line(c, v.ctl.ago(tx, cm.AtMs), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Shrink(0)
			if cm.EditedMs != 0 {
				v.line(c, tx.IssueEdited(), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Shrink(0).Tooltip(v.ctl.ago(tx, cm.EditedMs))
			}
			if cm.Decision {
				// What the user decided goes to every chat that works on the task.
				ui.Box(c.Key("decision")).Height(16).Margin(0, 0, 0, 2).Padding(0, 5).Radius(4).Center().Shrink(0).Background(p.Accent.Alpha(.12)).Children(func() {
					v.line(c, tx.IssueDecision(), kit.FontMicro, kit.WeightMedium, p.Accent)
				})
			}
			ui.Box(c.Key("grow")).Grow(1)
			full := v.menuKey("menu-" + key)
			if m := v.ctl.menus[full]; kit.TouchHover(c, card) || v.touch || m != nil && m.open {
				b := v.iconButton(c, "more", moreIcon, 22, 0, tx.IssuesMore(), v.tones.Tertiary)
				b.OnClick(func() { v.ctl.openMenu(full) })
				v.picker(c, b, picker{key: full, title: name, width: 200, end: true, items: func(string) []item { return menu() }})
			}
		})
		if st.changing == cm.ID && !v.fixed() {
			v.commentField(c, cm)
			return
		}
		if strings.TrimSpace(cm.Text) != "" {
			v.commentText(c, card, cm)
		}
		if others := v.commentPictures(c, card, cm.Files); len(others) > 0 {
			ui.Row(c.Key("files")).FillWidth().Gap(6).Wrap().Shrink(0).Children(func() {
				for _, f := range others {
					v.chip(c, f.Path, 24, f.Name, func() {
						kit.FileDocIcon.DrawView(c, 12, v.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
						v.line(c, f.Name, kit.FontCaption, kit.WeightMedium, v.tones.Secondary).MaxWidth(220)
					}).OnClick(func() { v.ctl.host.OpenIssueFile(v.t.IssueEntry, f) })
				}
			})
		}
		if cm.Said != nil && cm.Said.Text != "" {
			v.quote(c, *cm.Said)
		}
	})
	if !v.touch {
		m := ui.ContextMenuBase(c, card, &v.ctl.menu(v.menuKey("right-"+key)).open)
		m.Popup(func(panel ui.Element) {
			v.menuPanel(panel, 200)
			v.menuItems(c, m, menu())
		})
	}
}

// commentPictures shows the pictures a comment carries, and returns its other
// files.
func (v *view) commentPictures(c *ui.Context, card ui.Element, files []agentproto.IssueFile) []agentproto.IssueFile {
	var shots, others []agentproto.IssueFile
	var small []kit.Picture
	for _, f := range files {
		p := kit.Picture{Gone: true}
		if kit.IsImageFileExt(f.Name) {
			p = v.ctl.host.IssuePicture(v.t.IssueEntry, f)
		}
		if p.Gone {
			others = append(others, f)
			continue
		}
		p.Name = f.Name
		shots, small = append(shots, f), append(small, p)
	}
	room := card.LayoutBounds().W - 24
	if room <= 0 {
		room = 320 // the card has not been laid out yet
	}
	kit.PictureStrip(c, v.p, small, room, func(i int) { v.ctl.host.OpenIssuePictures(v.t.IssueEntry, shots, i) })
	return others
}

// commentLow is how much of a long comment shows at first.
const commentLow = float32(200)

// commentText is what a comment says, a long one folded.
func (v *view) commentText(c *ui.Context, card ui.Element, cm agentproto.IssueCommentView) {
	st := v.st
	f := st.folds[cm.ID]
	if f == nil {
		if st.folds == nil {
			st.folds = map[string]*kit.Fold{}
		}
		f = &kit.Fold{}
		st.folds[cm.ID] = f
	}
	long := f.Render(c, "text", commentLow, v.p.SurfaceRaised, v.still, func() {
		v.ctl.host.RenderMarkdown(c, MarkdownOpts{Key: v.a.Place + "/" + v.t.ID + "/" + cm.ID, Source: cm.Text, FontSize: kit.FontBody, Tone: v.p.Text})
	})
	if !long {
		return
	}
	label := v.tx.AgentMessageShowMore()
	if f.Open {
		label = v.tx.AgentMessageShowLess()
	}
	v.word(c, "more", label).AlignSelf(ui.Start).Margin(0, 0, -4, -10).Expanded(f.Open).OnClick(func() {
		if f.Open = !f.Open; !f.Open {
			v.backTo(c, card)
		}
	})
}

// backTo brings the top of a card into view again that was read to its end, so
// that closing it does not leave the user somewhere further down.
func (v *view) backTo(c *ui.Context, card ui.Element) {
	above := card.LayoutBounds().Y - v.roomTop() - 12
	if above >= 0 {
		return
	}
	var glide ui.Animation
	if !v.still {
		glide = kit.MotionControlAnim(kit.MotionContextMode(c))
	}
	at := &v.st.scroll
	at.ScrollTo(at.X, at.Y+above, glide)
}

// quote shows the user's own words that an agent acted on, and opens the chat
// they stand in.
func (v *view) quote(c *ui.Context, q agentproto.IssueQuote) {
	row := ui.ButtonBase(c.Key("quote")).FillWidth().Padding(4, 8, 4, 10).Radius(6).Gap(8).Justify(ui.Start).AlignItems(ui.Stretch).Shrink(0).KeepFocus().FocusRing(false).Label(v.tx.IssueYouSaid())
	if kit.TouchHover(c, row) {
		row.Background(v.p.Text.Alpha(.03))
	}
	row.Children(func() {
		ui.Box(c.Key("bar")).Width(2).Radius(1).Background(v.p.Text.Alpha(.18)).Shrink(0)
		ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c.Key("you")).Gap(5).AlignItems(ui.Center).Children(func() {
				kit.RenderUserPicture(c, v.ctl.host.UserPicture(), 14)
				v.line(c, v.tx.IssueYouSaid(), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary)
			})
			v.text(c, agentproto.ShortText(q.Text, 400), kit.FontLabel, kit.WeightRegular, v.tones.Secondary).LineHeight(1.5)
		})
	})
	if sess, ok := v.ctl.host.Chat(q.Device, q.SessionID); ok {
		row.OnClick(func() { v.ctl.host.OpenChat(sess.ID) })
	} else {
		row.TabStop(false).Cursor(ui.CursorDefault)
	}
}

func (v *view) commentMenu(cm agentproto.IssueCommentView, mine bool) []item {
	tx, st := v.tx, v.st
	out := []item{{label: tx.IssueCopyText(), do: func() { v.ctl.host.CopyText(cm.Text) }}}
	if run, ok := v.ctl.host.Flows().Get(cm.By.ID); ok && cm.By.Kind == agentproto.IssueByKong {
		out = append(out, item{label: tx.SchedTaskFlowOpenRun(), do: func() { v.ctl.openRun(run) }})
	}
	if v.fixed() {
		return out
	}
	change := func(ch agentproto.IssueComment) func() {
		return func() {
			ch.ID = cm.ID
			v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &ch})
		}
	}
	word, next := tx.IssueMarkDecision(), !cm.Decision
	if cm.Decision {
		word = tx.IssueNotDecision()
	}
	out = append(out, item{label: word, do: change(agentproto.IssueComment{Decision: &next})})
	if mine {
		out = append(out, item{label: tx.IssueEditComment(), do: func() { st.changing, st.changed, st.focus = cm.ID, cm.Text, true }})
	}
	return append(out, item{line: true}, item{label: tx.IssueDelete(), danger: true, do: change(agentproto.IssueComment{Removed: true})})
}

// commentField changes a comment where it stands.
func (v *view) commentField(c *ui.Context, cm agentproto.IssueCommentView) {
	p, tx, st := v.p, v.tx, v.st
	end := func() {
		st.changing, st.changed = "", ""
		st.rest.Focus(c)
	}
	keep := func() {
		text := strings.TrimSpace(st.changed)
		if text == "" && len(cm.Files) == 0 {
			return
		}
		if text != strings.TrimSpace(cm.Text) {
			v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{ID: cm.ID, Text: &text}})
		}
		end()
	}
	area := ui.TextAreaBase(c.Key("change"), &st.changed).Bind(&st.editor).FillWidth().Lines(1, 4000).FontSize(kit.FontBody).LineHeight(1.55).
		TextColor(p.Text).Label(tx.IssueEditComment()).FocusRing(false)
	if st.focus {
		st.focus = false
		st.editor.Focus(c)
	}
	area.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
			keep()
			return true
		case k.Key == ui.KeyEscape && k.Mods == 0:
			if st.changed == cm.Text {
				end()
			}
			return true
		}
		return false
	})
	ui.Row(c.Key("change-foot")).FillWidth().Gap(6).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
		v.word(c, "cancel", tx.IssueCancel()).OnClick(end)
		v.solid(c, "save", tx.IssueSave(), 26, kit.FontLabel, false).OnClick(keep)
	})
}

// ---- the comment box ----

const (
	dockGap  = float32(20)
	dockMinH = float32(52)
	dockFade = float32(44)
)

func (v *view) dockInset() float32 {
	if v.phone {
		return 8
	}
	return dockGap
}

// dockHeight is the room the comment box takes at the bottom, as it was drawn
// last.
func (v *view) dockHeight() float32 {
	if v.t.act == actGone {
		return 0
	}
	return v.dockInset() + max(dockMinH, v.st.boxH) + 10
}

// dock keeps the comment box at the bottom.
func (v *view) dock(c *ui.Context, left, w float32) {
	if v.t.act == actGone {
		return
	}
	p, tx, st := v.p, v.tx, v.st
	back := v.a.Back
	h := v.dockHeight()
	ui.Box(c.Key("dock-fade")).Absolute().Left(left-6).Bottom(h).Size(w+12, dockFade).PassThrough().
		LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: back.Alpha(0), At: 0}, {Color: back, At: 1}}})
	ui.Box(c.Key("dock-back")).Absolute().Left(left-6).Bottom(0).Size(w+12, h).Background(back)
	if v.away {
		ui.Row(c.Key("comment")).Absolute().Left(left).Bottom(v.dockInset()).Size(w, dockMinH).Radius(18).Padding(0, 18).AlignItems(ui.Center).
			Background(p.Text.Alpha(.035)).Border(1, p.Text.Alpha(.07)).Children(func() {
			v.line(c, tx.IssueCommentAway(v.ctl.host.DeviceLabel(v.t.Home)), kit.FontReading, kit.WeightRegular, v.tones.Tertiary)
		})
		return
	}
	send := func() {
		text := strings.TrimSpace(st.comment)
		if text == "" {
			return
		}
		st.comment = ""
		id := v.t.ID
		tx, ctl := v.tx, v.ctl
		ctl.issues().Change(id, func(_ *entry, err error) {
			if err != nil && st.comment == "" {
				// The text goes back to where it was written.
				st.comment = text
			}
			ctl.fail(tx, err)
		}, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}})
	}
	box := ui.Row(c.Key("comment")).Absolute().Left(left).Bottom(v.dockInset()).Width(w).MinHeight(dockMinH).Radius(18).Padding(10, 10, 10, 18).Gap(8).AlignItems(ui.End).
		Background(p.SurfaceRaised).Border(1, p.Border).Shadow(0, 3, 12, 0, ui.RGBA(23, 25, 38, .06))
	if b := box.LayoutBounds(); b.H > 0 && b.H != st.boxH {
		st.boxH = b.H
		c.Invalidate()
	}
	hint := tx.IssueCommentHint()
	if v.t.Open() && len(v.t.agents) > 0 {
		hint = tx.IssueCommentHintChats()
	}
	box.Children(func() {
		ui.TextAreaBase(c.Key("text"), &st.comment).Bind(&st.box).Grow(1).Basis(0).MinWidth(0).Lines(1, 8).Padding(5, 0).FontSize(kit.FontReading).LineHeight(1.35).
			TextColor(p.Text).Placeholder(hint).PlaceholderColor(v.tones.Tertiary).Label(tx.IssueCommentHint()).FocusRing(false).
			OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
					send()
					return true
				case k.Key == ui.KeyEscape && k.Mods == 0:
					st.rest.Focus(c)
					return true
				}
				return false
			})
		full := strings.TrimSpace(st.comment) != ""
		back, fg := p.Text.Alpha(.06), v.tones.Tertiary
		if full {
			back, fg = p.Accent, p.AccentOnSolid
		}
		b := ui.ButtonBase(c.Key("send")).Size(30, 30).Radius(15).Center().Shrink(0).KeepFocus().Label(tx.IssueSendComment()).Tooltip(tx.IssueSendComment()).Background(back).Disabled(!full)
		b.Children(func() { kit.AgentSendIcon.StandardView(c, fg) }).OnClick(send)
	})
	box.OnClick(func() { st.box.Focus(c) })
}
