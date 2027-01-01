package issues

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// timelineRow is a row of the timeline: one line of it, or a run of checks that
// passed.
type timelineRow struct {
	key string
	happened
	run []happened
}

// timelineRows puts the lines into rows.
func timelineRows(is *agentproto.Issue) []timelineRow {
	if is == nil {
		return nil
	}
	var out []timelineRow
	for lines := timeline(is); len(lines) > 0; {
		n, row := 1, timelineRow{happened: lines[0]}
		switch passed := passedChecks(lines); {
		case row.comment != nil:
			row.key = "comment-" + row.comment.ID
		case passed >= manyChecks:
			row.key, row.run, n = "checks-"+itoa(row.Seq), lines[:passed], passed
		default:
			row.key = "event-" + itoa(row.Seq) + row.Field
		}
		out, lines = append(out, row), lines[n:]
	}
	return out
}

func (v *view) timelinePart() {
	tx := v.tx
	live.Show(func() bool { return v.whole() != nil }, func() {
		space(18)
		v.partHead(tx.IssueTimeline(), nil, "", nil)
		ui.Column().Style(wide, s.Gap(6), stays).Children(func() {
			live.Show(func() bool { whole := v.whole(); return whole != nil && whole.Earlier != 0 && !v.away() }, func() {
				ui.Row().Style(wide, s.Height(kit.TouchReach(26)), s.PaddingLeft(1), middle, stays).Children(func() {
					live.Show(func() bool { return v.t().LoadingEarlier() }, func() {
						ui.Row().Style(s.PaddingLeft(10)).Children(func() { kit.RenderPixelOrbitSpinner(13, v.th.Dark, v.p, v.still) })
					}, func() {
						v.word("earlier", tx.IssueEarlier()).OnClick(func() { v.ctl.issues().Earlier(v.a.IssueID) })
					})
				})
			})
			live.Each(func() []timelineRow { return timelineRows(v.whole()) }, func(row timelineRow) string { return row.key }, func(_ string, now func() timelineRow) {
				switch row := live.Read(now); {
				case row.comment != nil:
					v.comment(*row.comment)
				case row.run != nil:
					v.checks(row.run)
				default:
					v.event(row.happened)
				}
			})
		})
	})
}

// eventLook is what the line of a change says, and whether what it changed can
// be put back.
type eventLook struct {
	text, by string
	back     bool
}

func (v *view) eventLook(h happened) eventLook {
	look := eventLook{text: v.eventText(h), back: v.replaced(h) != nil}
	if (h.By.IsAgent() || h.By.Kind == agentproto.IssueByKong && h.By.ID != "") && !starts(h.IssueEvent) && !v.compact {
		look.by = v.authorName(h.By)
	}
	return look
}

// event is a change as one small line.
func (v *view) event(h happened) {
	live.From(func() eventLook { return v.eventLook(h) }, func(look eventLook) {
		if look.text == "" {
			return
		}
		v.eventLine(ui.Row().Style(wide, s.MinHeight(24), s.Padding(0, 10), s.Gap(9), middle, stays), h, look, nil)
	})
}

// checks is a run of checks that passed: one line, which opens to all of them.
// What failed is never among them.
func (v *view) checks(run []happened) {
	st := v.st
	open := live.Of(func() bool { return slices.ContainsFunc(run, func(h happened) bool { return st.checks[h.Seq] }) })
	ui.Column().Style(wide, stays).Children(func() {
		text, last := v.tx.IssueChecksPassedInARow(len(run)), run[len(run)-1]
		row := ui.ButtonBase().Key("all").Style(wide, s.MinHeight(kit.TouchReach(24)), s.Padding(0, 10), s.Radius(6), s.Gap(9), s.Justify(s.Start), middle, stays, lit(s.Background(v.p.Text.Alpha(.03)))).
			KeepFocus().Label(text).Expanded(open)
		live.From(func() eventLook { look := v.eventLook(last); look.text = text; return look }, func(look eventLook) {
			v.eventLine(row, last, look, func() {
				ui.DynamicOn(open, func(open bool) {
					ic := forwardIcon
					if open {
						ic = downIcon
					}
					ic.DrawView(8, v.tones.Tertiary, sfsymbols.Bold, true)
				})
			})
		})
		row.OnClick(func() {
			was := open()
			if st.checks == nil {
				st.checks = map[int64]bool{}
			}
			for _, h := range run {
				delete(st.checks, h.Seq)
			}
			if !was {
				st.checks[run[0].Seq] = true
			}
		})
		kit.Reveal("each", v.still, open, func() {
			ui.Column().Style(wide, s.Padding(4, 0, 0, 25), s.Gap(4), stays).Children(func() {
				for _, h := range run {
					v.event(h)
				}
			})
		})
	})
}

// eventLine fills the row of a change: its mark, what happened, who did it, and
// when. fold draws the mark of a line that opens.
func (v *view) eventLine(row ui.Element, h happened, look eventLook, fold func()) {
	row.Children(func() {
		ui.Box().Style(square(16)).Children(func() { v.eventMark(h) })
		ui.Row().Style(s.Gap(9), s.Grow(1), gives, middle).Children(func() {
			dot := func() { v.line("·", kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(stays) }
			said := v.line(look.text, kit.FontLabel, kit.WeightRegular, v.tones.Secondary).Style(gives)
			if fold == nil {
				said.Tooltip(look.text)
			} else {
				ui.Box().Style(s.Width(10), s.Height(16), s.MarginLeft(-4), centre, stays).Children(fold)
			}
			if look.by != "" {
				dot()
				v.line(look.by, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(s.Shrink(4), s.MinWidth(40), s.MaxWidth(200))
			}
			dot()
			v.agoLine(h.AtMs, v.tones.Tertiary)
			if look.back {
				ui.ButtonBase().Key("back").Style(s.Height(kit.TouchReach(22)), s.Padding(0, 6), s.Radius(6), centre, stays, lit(s.Background(v.p.Hover))).KeepFocus().Label(v.tx.IssuePutBack()).
					Tooltip(v.tx.IssuePutBackHint(agentproto.ShortText(h.Was, 240))).
					Children(func() { v.line(v.tx.IssuePutBack(), kit.FontLabel, kit.WeightMedium, v.tones.Secondary) }).OnClick(func() {
					if was := v.replaced(h); was != nil {
						v.ctl.edit(v.tx, v.ids(), *was)
					}
				})
			}
		})
	})
}

// agoLine says how long ago something was.
func (v *view) agoLine(ms int64, tone s.Color) ui.Element {
	return v.line(live.Of(func() string { return v.ctl.ago(v.tx, ms) }), kit.FontLabel, kit.WeightRegular, tone).Style(stays)
}

// replaced is the edit that puts back a title or a description an agent wrote
// over, or nil when there was none or it stands again.
func (v *view) replaced(h happened) *agentproto.IssueEdit {
	if h.Kind != agentproto.IssueRecordEdit || !h.By.IsAgent() || strings.TrimSpace(h.Was) == "" || v.fixed() {
		return nil
	}
	whole := v.whole()
	if whole == nil {
		return nil
	}
	switch h.Field {
	case agentproto.IssueFieldTitle:
		if h.Was != whole.Title {
			return &agentproto.IssueEdit{Title: &h.Was}
		}
	case agentproto.IssueFieldDescription:
		if h.Was != whole.Description {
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

func (v *view) eventMark(h happened) {
	tone := v.tones.Tertiary
	draw := func(ic kit.IconRef, size float32) { ic.DrawView(size, tone, sfsymbols.Medium, true) }
	switch h.Kind {
	case agentproto.IssueRecordEdit:
		switch h.Field {
		case agentproto.IssueFieldStage:
			stageMarkOf(h.Now, v.ctl.stagesOf(v.t().Project)).draw(markSide, tone)
		case agentproto.IssueFieldPriority:
			v.bars(h.Now)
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
			v.engine(h.Link.Agent, 12)
			return
		}
		draw(linkIcon(h.Link.Kind), 12)
	case agentproto.IssueRecordBox:
		if h.Now != "" {
			kit.CheckIcon.DrawView(9, tone, sfsymbols.Bold, false)
			return
		}
		draw(editIcon, 11)
	case agentproto.IssueRecordCheck:
		if h.Check != nil && !h.Check.Passed {
			crossIcon.DrawView(9, v.p.Danger, sfsymbols.Bold, false)
			return
		}
		kit.CheckIcon.DrawView(9, v.p.Success, sfsymbols.Bold, false)
	case agentproto.IssueRecordClose:
		v.actMark(h.Now)
	case agentproto.IssueRecordReopen:
		mark{kind: pixelart.RingOpen}.draw(markSide, tone)
	case agentproto.IssueRecordDelete, agentproto.IssueRecordRestore:
		draw(trashIcon, 12)
	case agentproto.IssueRecordMoved:
		draw(computerIcon, 12)
	default:
		v.author(h.By)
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
func (v *view) comment(cm agentproto.IssueCommentView) {
	p, tx, st := v.p, v.tx, v.st
	mine := cm.By.Kind == agentproto.IssueByPerson
	name := live.Of(func() string { return v.authorName(cm.By) })
	card := ui.Column().Key("comment").Style(wide, s.Margin(4, 0), s.Radius(10), s.Padding(10, 12, 11, 12), s.Gap(5), stays,
		s.Background(p.SurfaceRaised), s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.10)), s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(23, 25, 38, .05)}))
	menu := func() []item { return v.commentMenu(cm, mine) }
	card.Children(func() {
		ui.Row().Style(wide, s.Height(18), s.Gap(6), middle, stays).Children(func() {
			v.author(cm.By)
			v.line(name, kit.FontLabel, kit.WeightMedium, p.Text).Style(gives)
			v.agoLine(cm.AtMs, v.tones.Tertiary)
			if cm.EditedMs != 0 {
				v.line(tx.IssueEdited(), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(stays).Tooltip(live.Of(func() string { return v.ctl.ago(tx, cm.EditedMs) }))
			}
			if cm.Decision {
				// What the user decided goes to every chat that works on the task.
				v.badge(tx.IssueDecision()).Style(s.MarginLeft(2))
			}
			ui.Spacer()
			full, over := v.menuKey("menu-"+cm.ID), kit.Over(card)
			ui.Show(live.Of(func() bool { return over() || v.touch || v.ctl.menuOpen(full) }), func() {
				v.opener(v.iconButton("more", moreIcon, 22, 0, tx.IssuesMore(), v.tones.Tertiary),
					picker{key: full, title: ui.Untrack(name), width: 200, end: true, items: func(string) []item { return menu() }})
			})
		})
		live.From(func() bool { return st.changing == cm.ID && !v.fixed() }, func(changing bool) {
			if changing {
				v.commentField(cm)
				return
			}
			if strings.TrimSpace(cm.Text) != "" {
				v.commentText(card, cm)
			}
			v.commentFiles(card, cm.Files)
			if cm.Said != nil && cm.Said.Text != "" {
				v.quote(*cm.Said)
			}
		})
	})
	if !v.touch {
		v.rightMenu(card, v.menuKey("right-"+cm.ID), 200, menu)
	}
}

// badge is a small word in the accent.
func (d *pen) badge(word string) ui.Element {
	return ui.Box().Style(s.Height(16), s.Padding(0, 5), s.Radius(4), centre, stays, s.Background(d.p.Accent.Alpha(.12))).Children(func() {
		d.line(word, kit.FontMicro, kit.WeightMedium, d.p.Accent)
	})
}

// commentFiles shows the pictures a comment carries, and its other files.
func (v *view) commentFiles(card ui.Element, files []agentproto.IssueFile) {
	if len(files) == 0 {
		return
	}
	type shots struct {
		files, others []agentproto.IssueFile
		small         []kit.Picture
		room          float32
	}
	live.From(func() shots {
		out := shots{room: 320} // until the card has been laid out
		if w := card.Size().Get().Width; w > 0 {
			out.room = w - 24
		}
		for _, f := range files {
			p := kit.Picture{Gone: true}
			if kit.IsImageFileExt(f.Name) {
				p = v.ctl.host.IssuePicture(v.t().IssueEntry, f)
			}
			if p.Gone {
				out.others = append(out.others, f)
				continue
			}
			p.Name = f.Name
			out.files, out.small = append(out.files, f), append(out.small, p)
		}
		return out
	}, func(all shots) {
		kit.PictureStrip(v.p, all.small, all.room, func(i int) { v.ctl.host.OpenIssuePictures(v.t().IssueEntry, all.files, i) })
		if len(all.others) == 0 {
			return
		}
		ui.Row().Style(wide, s.Gap(6), s.Wrap(true), stays).Children(func() {
			for _, f := range all.others {
				v.chip(f.Path, 24, f.Name, func() {
					kit.FileDocIcon.DrawView(12, v.tones.Secondary, sfsymbols.Medium, true).Style(stays)
					v.line(f.Name, kit.FontCaption, kit.WeightMedium, v.tones.Secondary).Style(s.MaxWidth(220))
				}).OnClick(func() { v.ctl.host.OpenIssueFile(v.t().IssueEntry, f) })
			}
		})
	})
}

// commentLow is how much of a long comment shows at first.
const commentLow = float32(200)

// commentText is what a comment says, a long one folded.
func (v *view) commentText(card ui.Element, cm agentproto.IssueCommentView) {
	st := v.st
	f := st.folds[cm.ID]
	if f == nil {
		if st.folds == nil {
			st.folds = map[string]*kit.Fold{}
		}
		f = &kit.Fold{}
		st.folds[cm.ID] = f
	}
	long := f.Render("text", commentLow, v.p.SurfaceRaised, v.still, func() {
		v.ctl.host.RenderMarkdown(MarkdownOpts{Key: v.a.Place + "/" + v.a.IssueID + "/" + cm.ID, Source: live.Just(kit.KeepLines(cm.Text, nil)), FontSize: kit.FontBody, Tone: v.p.Text})
	})
	ui.Show(long, func() {
		live.From(func() bool { return f.Open }, func(open bool) {
			label := v.tx.AgentMessageShowMore()
			if open {
				label = v.tx.AgentMessageShowLess()
			}
			v.word("more", label).Style(s.AlignSelf(s.Start), s.Margin(0, 0, -4, -10)).Expanded(open).OnClick(func() {
				if f.Open = !open; open {
					v.backTo(card)
				}
			})
		})
	})
}

// backTo brings the top of a card into view again that was read to its end, so
// that closing it does not leave the user somewhere further down.
func (v *view) backTo(card ui.Element) {
	above := card.LayoutBounds().Y - v.st.rest.LayoutBounds().Y - 12
	if above >= 0 {
		return
	}
	var glide ui.Animation
	if !v.still {
		glide = kit.MotionControlAnim(kit.MotionContextMode())
	}
	at := &v.st.scroll
	at.ScrollTo(at.X(), at.Y()+above, glide)
}

// quote shows the user's own words that an agent acted on, and opens the chat
// they stand in.
func (v *view) quote(q agentproto.IssueQuote) {
	live.From(func() string {
		sess, _ := v.ctl.host.Chat(q.Device, q.SessionID)
		return sess.ID
	}, func(chat string) {
		row := ui.ButtonBase().Key("quote").Style(wide, s.Padding(4, 8, 4, 10), s.Radius(6), s.Gap(8), s.Justify(s.Start), s.Align(s.Stretch), stays, kit.Hovered(s.Background(v.p.Text.Alpha(.03)))).
			KeepFocus().FocusRing(false).Label(v.tx.IssueYouSaid())
		row.Children(func() {
			ui.Box().Style(s.Width(2), s.Radius(1), s.Background(v.p.Text.Alpha(.18)), stays)
			ui.Column().Style(takesRest, s.Gap(1)).Children(func() {
				ui.Row().Style(s.Gap(5), middle).Children(func() {
					v.user(14)
					v.line(v.tx.IssueYouSaid(), kit.FontCaption, kit.WeightRegular, v.tones.Tertiary)
				})
				v.text(agentproto.ShortText(q.Text, 400), kit.FontLabel, kit.WeightRegular, v.tones.Secondary).Style(s.LineHeight(1.5))
			})
		})
		if chat != "" {
			row.OnClick(func() { v.ctl.host.OpenChat(chat) })
		} else {
			row.TabStop(false).Style(s.Cursor(s.CursorDefault))
		}
	})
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
		out = append(out, item{label: tx.IssueEditComment(), do: func() {
			st.changing, st.changed = cm.ID, cm.Text
			st.change.Reset()
			st.change.FocusEnd(cm.Text)
		}})
	}
	return append(out, item{line: true}, item{label: tx.IssueDelete(), danger: true, do: change(agentproto.IssueComment{Removed: true})})
}

// commentField changes a comment where it stands.
func (v *view) commentField(cm agentproto.IssueCommentView) {
	tx, st := v.tx, v.st
	end := func() {
		st.changing, st.changed = "", ""
		st.rest.Focus()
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
	ui.Column().Key("change").Style(wide).Children(func() {
		st.change.Render(live.Field(func() *string { return &st.changed }), kit.MarkdownFieldOpts{Theme: v.markdown(), Label: tx.IssueEditComment(), Key: func(k editor.InputEvent) bool {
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
		}})
	})
	ui.Row().Style(wide, s.Gap(6), s.Justify(s.End), middle, stays).Children(func() {
		v.word("cancel", tx.IssueCancel()).OnClick(end)
		v.solid("save", tx.IssueSave(), 26, kit.FontLabel, false).OnClick(keep)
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

// dockHeight is the room the comment box takes at the bottom.
func (v *view) dockHeight() float32 {
	if v.t().act == actGone {
		return 0
	}
	return v.dockInset() + max(dockMinH, v.st.boxH.Get()) + 10
}

// dock keeps the comment box at the bottom.
func (v *view) dock(at lane) {
	p, tx, back := v.p, v.tx, v.a.Back
	live.Show(func() bool { return v.t().act != actGone }, func() {
		under := s.Of(s.Position(s.Absolute), s.Left(func() float32 { return at.left() - 6 }), s.Width(func() float32 { return at.w() + 12 }))
		ui.Box().Style(under, s.Bottom(live.Of(v.dockHeight)), s.Height(dockFade), live.Style(func() s.Attr {
			return ui.GradientFill(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: back().Alpha(0), At: 0}, {Color: back(), At: 1}}})
		})).PassThrough(true)
		ui.Box().Style(under, s.Bottom(0), s.Height(live.Of(v.dockHeight)), s.Background(back))
		place := s.Of(s.Position(s.Absolute), s.Left(at.left), s.Bottom(v.dockInset()), s.Width(at.w), s.Radius(18))
		live.Show(v.away, func() {
			ui.Row().Key("comment").Style(place, s.Height(dockMinH), s.Padding(0, 18), middle, s.Background(p.Text.Alpha(.035)), s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.07))).Children(func() {
				v.line(live.Of(func() string { return tx.IssueCommentAway(v.homeName()) }), kit.FontReading, kit.WeightRegular, v.tones.Tertiary)
			})
		}, func() { v.commentBox(place) })
	})
}

func (v *view) commentBox(place s.Attr) {
	p, tx, st := v.p, v.tx, v.st
	box := ui.Row().Key("comment").Style(place, s.MinHeight(dockMinH), s.Padding(10, 10, 10, 18), s.Gap(8), s.Align(s.End),
		s.Background(p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{Y: 3, Blur: 12, Color: s.RGBA(23, 25, 38, .06)}))
	ui.Watch(box.Size().Get, func(is, _ ui.Size) { st.boxH.Set(is.Height) })
	box.Children(func() {
		ui.Column().Style(takesRest, s.Padding(4, 0)).Children(func() {
			live.From(func() string {
				if t := v.t(); t.Open() && len(t.agents) > 0 {
					return tx.IssueCommentHintChats()
				}
				return tx.IssueCommentHint()
			}, func(hint string) {
				st.box.Render(live.Field(func() *string { return &st.comment }), kit.MarkdownFieldOpts{Theme: v.markdown(), Label: tx.IssueCommentHint(), Hint: hint, HintColor: v.tones.Tertiary, MaxLines: 8, Key: func(k editor.InputEvent) bool {
					switch {
					case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
						v.sendComment()
						return true
					case k.Key == ui.KeyEscape && k.Mods == 0:
						st.rest.Focus()
						return true
					}
					return false
				}})
			})
		})
		none := live.Of(func() bool { return strings.TrimSpace(st.comment) == "" })
		ui.ButtonBase().Key("send").Style(square(30), s.Radius(15), s.Background(p.Accent), s.TextColor(p.AccentOnSolid), s.When(none, s.Background(p.Text.Alpha(.06)), s.TextColor(v.tones.Tertiary))).
			KeepFocus().Label(tx.IssueSendComment()).Tooltip(tx.IssueSendComment()).Disabled(none).
			Children(func() { kit.AgentSendIcon.StandardView(s.Color{}) }).OnClick(v.sendComment)
	})
	box.OnClick(func() { st.box.Focus() })
}

func (v *view) sendComment() {
	st, tx, ctl := v.st, v.tx, v.ctl
	text := strings.TrimSpace(st.comment)
	if text == "" {
		return
	}
	st.comment = ""
	ctl.issues().Change(v.a.IssueID, func(_ *entry, err error) {
		if err != nil && st.comment == "" {
			// The text goes back to where it was written.
			st.comment = text
		}
		ctl.fail(tx, err)
	}, agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}})
}
