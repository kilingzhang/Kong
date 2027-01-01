package issues

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// What stands in the place of a description.
type textKind int

const (
	textWaits textKind = iota
	textFailed
	textAway
	textEdited
	textNone
	textShown
)

// textAt says what that is, and why the text could not be read.
type textAt struct {
	kind  textKind
	err   string
	fixed bool
}

func (v *view) textAt() textAt {
	whole, err := v.t().Whole()
	at := textAt{fixed: v.fixed()}
	switch {
	case whole == nil && err != nil:
		at.kind, at.err = textFailed, v.ctl.host.FormatError(err)
	case whole == nil && v.away():
		at.kind = textAway
	case whole == nil:
	case v.st.editing && !at.fixed:
		at.kind = textEdited
	case strings.TrimSpace(whole.Description) == "":
		at.kind = textNone
	default:
		at.kind = textShown
	}
	return at
}

// description shows the text with its check boxes. A press on it, or on Edit,
// turns it into a field.
func (v *view) description() {
	p, tx := v.p, v.tx
	space(10)
	live.From(v.textAt, func(at textAt) {
		switch at.kind {
		case textEdited:
			v.descriptionField()
		case textShown:
			v.descriptionText(at.fixed)
		case textNone:
			if at.fixed {
				return
			}
			ui.ButtonBase().Key("text-none").Style(wide, s.MinHeight(30), s.Padding(4, 10), s.Radius(8), s.Justify(s.Start), middle, stays, kit.Hovered(s.Background(p.Text.Alpha(.03)))).KeepFocus().Label(tx.IssueTextAdd()).
				Children(func() { v.text(tx.IssueTextAdd(), kit.FontReading, kit.WeightRegular, v.tones.Tertiary) }).OnClick(v.edit)
		default:
			ui.Column().Style(wide, s.Padding(0, 10), s.Gap(8), s.MinHeight(48), s.Justify(s.Center), stays).Children(func() {
				switch at.kind {
				case textFailed:
					v.text(at.err, kit.FontBody, kit.WeightRegular, v.tones.Secondary).Style(s.LineHeight(1.5))
					ui.Row().Children(func() {
						v.small("retry", tx.IssueReadAgain()).OnClick(func() { v.ctl.issues().Reread(v.a.IssueID) })
					})
				case textAway:
					v.text(live.Of(func() string { return tx.IssueNotRead(v.ctl.host.DeviceLabel(v.t().Home)) }), kit.FontBody, kit.WeightRegular, v.tones.Tertiary).Style(s.LineHeight(1.5))
				default:
					kit.ShowLoadingLate(ui.Row().Style(s.Height(20), middle)).Children(func() { kit.RenderPixelOrbitSpinner(16, v.th.Dark, p, v.still) })
				}
			})
		}
	})
}

// edit turns the description into a field.
func (v *view) edit() {
	if whole := v.whole(); whole != nil {
		v.st.edit(whole.Description, whole.Description, "")
	}
}

func (v *view) descriptionText(fixed bool) {
	st := v.st
	text := func() string {
		if whole := v.whole(); whole != nil {
			return strings.TrimSpace(whole.Description)
		}
		return ""
	}
	o := MarkdownOpts{Key: v.a.Place + "/" + v.a.IssueID + "/text", Source: func() string { return kit.KeepLines(text(), nil) }, FontSize: kit.FontReading, Tone: v.p.Text}
	box := ui.Column().Style(wide, s.Padding(0, 10), stays)
	if fixed {
		box.Children(func() { v.ctl.host.RenderMarkdown(o) })
		return
	}
	o.Press = &st.press
	o.OnTask = func(line int, on bool) {
		for i, b := range agentproto.TextBoxes(text()) {
			if b.Line == line-1 && b.On != on {
				v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordBox, Box: &agentproto.IssueBox{Index: i, Text: b.Text, On: on}})
				return
			}
		}
	}
	box.Children(func() {
		st.press.Watch(box, v.ctl.host.RenderMarkdown(o), &st.scroll, func() {
			v.edit()
			st.write.FocusPress(st.text, &st.press)
		})
		ui.Show(kit.Over(box), func() {
			ui.Row().Style(s.Position(s.Absolute), s.Top(-4), s.Right(4)).Children(func() {
				v.iconButton("edit", editIcon, 26, 12, v.tx.IssueTextEdit(), v.tones.Secondary).Style(s.Background(v.a.Back)).OnClick(v.edit)
			})
		})
	})
}

// edit opens the description's field with a text, the one of a proposal or the
// task's own, which was is.
func (st *pageState) edit(text, was, proposal string) {
	st.editing, st.text, st.was, st.proposal = true, text, was, proposal
	st.write.Reset()
	st.write.FocusEnd(text)
}

func (v *view) descriptionField() {
	p, tx, st := v.p, v.tx, v.st
	keep := func() {
		st.editing = false
		st.rest.Focus()
		whole, next := v.whole(), st.text
		if whole == nil {
			return
		}
		if i := slices.IndexFunc(whole.Proposals, func(pr agentproto.IssueProposal) bool { return pr.ID == st.proposal }); i >= 0 {
			v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordProposal, Proposal: &agentproto.IssueProposal{
				ID: st.proposal, Action: agentproto.ProposalAccept, Title: whole.Proposals[i].Title, Description: &next,
			}})
			return
		}
		if next != whole.Description {
			v.ctl.edit(tx, []string{v.a.IssueID}, agentproto.IssueEdit{Description: &next})
		}
	}
	ui.Column().Key("text-edit").Style(wide, s.Radius(10), s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.14)), s.Background(p.SurfaceRaised), stays).Children(func() {
		ui.Column().Style(wide, s.Padding(9, 9, 6, 9)).Children(func() {
			st.write.Render(live.Field(func() *string { return &st.text }), kit.MarkdownFieldOpts{Theme: v.markdown(), Label: tx.IssueText(), Hint: tx.IssueTextHint(), HintColor: v.tones.Tertiary, MinLines: 4, Key: func(k editor.InputEvent) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
					keep()
					return true
				case k.Key == ui.KeyEscape && k.Mods == 0:
					// Nothing typed is thrown away by a key.
					if st.text == st.was {
						st.editing = false
						st.rest.Focus()
					}
					return true
				}
				return false
			}})
		})
		ui.Row().Style(wide, s.Padding(0, 8, 8, 10), s.Gap(6), middle).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				live.Show(func() bool { whole := v.whole(); return whole != nil && whole.Description != st.was }, func() {
					v.line(tx.IssueTextChanged(), kit.FontCaption, kit.WeightRegular, p.Warning)
				})
			})
			v.word("cancel", tx.IssueCancel()).OnClick(func() { st.editing = false })
			v.solid("save", tx.IssueSave(), 26, kit.FontLabel, false).OnClick(keep)
		})
	})
}

// markdown is how the text of a task looks, where it is read and written.
func (d *pen) markdown() *markdown.Theme {
	return kit.MarkdownThemeOf(d.ctl.host, kit.MarkdownAnswer, 0)
}
