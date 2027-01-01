package chat

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// rollback is the question whether a chat goes back to before a message.
type rollback struct {
	look
	// Most is how high the list of files gets.
	Most func() float32
}

// AgentRollbackOverlay asks whether the chat goes back to before a message, and
// whether the files it changed since do as well.
func (a *Controller) AgentRollbackOverlay() {
	l := a.lookHere()
	l.dialog("codex-rollback-confirm", 600, func() *bool { return &a.State.MediaModals.RollbackConfirm.Open }, a.closeRollback, func(room kit.DialogRoom) {
		rollback{look: l, Most: live.Of(func() float32 { return min(330, max(120, room.Height()-80)) })}.render()
	})
}

func (r rollback) st() *AgentRollbackConfirm { return &r.State.MediaModals.RollbackConfirm }

func (r rollback) render() {
	p, tx := r.P, r.Tx
	says := func(text func() string, size float32, color s.Color) {
		ui.Text(live.Of(text)).Style(s.FontSize(size), s.TextColor(color), s.NoShrink(true))
	}
	ui.Text(tx.AgentRollbackConfirmTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.NoShrink(true))
	says(func() string { return tx.AgentRollbackConfirmBody(r.st().TurnCount) }, kit.FontBody, r.Tones.Secondary)
	says(tx.AgentRollbackForgetsNote, kit.FontCaption, r.Tones.Tertiary)
	live.Show(func() bool { return r.st().Summary }, func() { says(tx.AgentRollbackSummaryNote, kit.FontLabel, p.Warning) })

	asks := func() bool { st := r.st(); return st.checking || st.filesReason != "" || st.FileCount > 0 }
	live.Show(asks, r.scope, func() {
		live.Show(func() bool { return r.st().filesToken != "" }, func() { says(tx.AgentRollbackNoFiles, kit.FontLabel, r.Tones.Secondary) })
	})
	live.Show(func() bool { return r.st().withFiles }, r.files)

	goes := live.Of(r.rollingBack)
	live.Show(func() bool { return r.st().Err != "" && !goes() }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Gap(8), s.NoShrink(true), s.Background(p.DangerContainer.Alpha(.72)), s.BorderWidth(.5), s.BorderColor(p.Danger.Alpha(.30))).Children(func() {
			kit.StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
			ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(r.st().Err) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.DangerOnContainer), s.Grow(1), s.MinWidth(0)).Selectable()
		})
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End), s.NoShrink(true)).Children(func() {
		live.Show(goes, func() {
			ui.Row().Style(s.Gap(7), s.NoShrink(true)).Children(func() {
				kit.RenderPixelOrbitSpinner(12, r.T.Dark, p, kit.MotionContextDisabled())
				ui.Text(tx.AgentRollingBackAction()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(r.Tones.Secondary), s.SingleLine(true))
			})
		}, func() {
			r.answer(answerButton{Key: "codex-rollback-cancel", Label: tx.AgentRollbackCancelAction(), Run: r.closeRollback})
			r.answer(answerButton{Key: "codex-rollback-confirm", Label: tx.AgentRollbackConfirmAction(), Danger: true, Run: r.confirmRollback}).
				Disabled(live.Of(func() bool { return r.st().checking }))
		})
	})
}

// filesNote says what happens to the files, or why they have to stay.
func (r rollback) filesNote() string {
	st, tx := r.st(), r.Tx
	if st.checking {
		return tx.AgentRollbackFilesChecking()
	}
	switch st.filesReason {
	case "":
		return tx.AgentRollbackScopeFilesNote(st.FileCount)
	case agentproto.RollbackFilesNoWorktree:
		return tx.AgentRollbackFilesNoWorktree()
	case agentproto.RollbackFilesOffline:
		return tx.AgentRollbackFilesOffline()
	case agentproto.RollbackFilesShared:
		return tx.AgentRollbackFilesShared()
	case agentproto.RollbackFilesMoved:
		return tx.AgentRollbackFilesMoved()
	case agentproto.RollbackFilesConflict:
		return tx.AgentRollbackFilesConflict(st.filesPath)
	}
	return tx.AgentRollbackFilesNotRecorded()
}

// scope asks whether the files go back as well.
func (r rollback) scope() {
	stays := func() bool { return r.st().checking || r.st().filesReason != "" }
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.NoShrink(true)).Role(ui.RoleRadioGroup).Label(r.Tx.AgentRollbackScope()).Children(func() {
		r.choice(r.Tx.AgentRollbackScopeMessages(), live.Just(r.Tx.AgentRollbackScopeMessagesNote()), false, live.Just(false))
		r.choice(r.Tx.AgentRollbackScopeFiles(), live.Of(r.filesNote), true, live.Of(stays))
	})
}

func (r rollback) choice(title string, note func() string, files bool, off func() bool) {
	p := r.P
	on := live.Of(func() bool { return r.st().withFiles == files })
	btn := ui.ButtonBase().Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(44)), s.Padding(8, 12), s.Gap(10), s.Radius(10), s.Justify(s.Start), s.BorderWidth(1), s.BorderColor(r.surf().PopoverBorder),
		s.Hover(s.Background(p.Hover)), kit.Holds(on, s.Background(p.Accent.Alpha(.08)), s.BorderColor(p.Accent.Alpha(.55)))).
		Role(ui.RoleRadio).Checked(on).Label(title).Disabled(off).OnClick(func() { r.st().withFiles = files })
	btn.Children(func() {
		ui.Row().Style(s.Width(16), s.Height(16), s.Radius(8), s.Justify(s.Center), s.NoShrink(true), s.BorderWidth(1.5), s.BorderColor(func() s.Color {
			if on() {
				return p.Accent
			}
			return r.Tones.Tertiary
		})).Children(func() { live.Show(on, func() { kit.RenderStatusDot(8, p.Accent) }) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(func() s.Color {
				if off() {
					return r.Tones.Tertiary
				}
				return p.Text
			}))
			ui.Text(note).Style(s.FontSize(kit.FontLabel), s.TextColor(r.Tones.Secondary))
		})
	})
}

// files lists what changes in the files as they go back.
func (r rollback) files() {
	// The server may look at the files once more while the dialog is open.
	type found struct {
		token            string
		all, plus, minus int
	}
	live.From(func() found {
		st := r.st()
		return found{st.filesToken, st.FileCount, st.TotalAdditions, st.TotalDeletions}
	}, func(now found) {
		p, tx := r.P, r.Tx
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.Text(tx.AgentRollbackFilesTitle()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(r.Tones.Tertiary), s.SingleLine(true))
			r.lines("", now.plus, now.minus)
			ui.Box().Style(s.Grow(1))
			if !kit.UsesTouchControls() {
				ui.Text(tx.AgentRollbackFilesHint()).Style(s.FontSize(kit.FontCaption), s.TextColor(r.Tones.Tertiary.Alpha(.8)), s.SingleLine(true))
			}
		})
		if now.all > 8 {
			kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &r.st().fileFilter }))).Placeholder(tx.AgentRollbackFileFilter()).Label(tx.AgentRollbackFileFilter()).Style(
				s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(26)), s.Radius(7), s.Padding(0, 8), s.FontSize(kit.FontLabel), s.Background(r.surf().SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(r.surf().PopoverBorder),
				s.TextColor(p.Text), s.PlaceholderColor(r.Tones.Tertiary), s.NoShrink(true))
		}
		files := r.st().Files
		words := live.Of(func() string { return strings.ToLower(strings.TrimSpace(r.st().fileFilter)) })
		shown := ui.NewMemoFunc(func() []int {
			var at []int
			for i, f := range files {
				if word := words(); word == "" || strings.Contains(strings.ToLower(f.Rel), word) || strings.Contains(strings.ToLower(f.Path), word) {
					at = append(at, i)
				}
			}
			return at
		}, nil)
		note := func(text string, padY, padX, size float32, tone s.Color) {
			ui.Row().Style(s.Padding(padY, padX), s.MinWidth(0)).Children(func() { ui.Text(text).Style(s.FontSize(size), s.TextColor(tone), s.SingleLine(true)) })
		}
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(r.Most), s.MinWidth(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Radius(8), s.Overflow(s.Clip), s.Background(r.cards().HeaderBg), s.BorderWidth(.5), s.BorderColor(r.surf().PopoverBorder)).Children(func() {
				live.Each(shown.Get, func(i int) int { return i }, func(i int, _ func() int) {
					live.Show(func() bool { at := shown.Get(); return len(at) > 0 && at[0] != i }, func() { ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(r.cards().Sep)) })
					r.file(i, files[i])
				})
				live.Show(func() bool { return len(shown.Get()) == 0 }, func() { note(tx.AgentRollbackNoMatches(), 8, 10, kit.FontLabel, r.Tones.Secondary) })
				if hidden := now.all - len(files); hidden > 0 {
					live.Show(func() bool { return words() == "" }, func() { note(tx.AgentRollbackMoreFiles(hidden), 4, 8, kit.FontCaption, r.Tones.Tertiary) })
				}
			})
		})
	})
}

// lines tells how many lines come and go.
func (r rollback) lines(font string, plus, minus int) {
	tell := func(sign string, n int, tone s.Color) {
		if n > 0 {
			ui.Text(sign+fmt.Sprint(n)).Style(s.Font(font), s.FontSize(kit.FontLabel), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		}
	}
	tell("+", plus, r.P.Success)
	tell("-", minus, r.P.Danger)
}

// file is a file that changes. A press shows what does.
func (r rollback) file(i int, f agentRollbackFile) {
	p, tx, mono := r.P, r.Tx, r.Host.MonoFontFamily()
	open := live.Of(func() bool { return r.st().ExpandedFiles[i] })
	head := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(kit.WorkspaceControlSize(30)), s.Padding(5, 8), s.Gap(6), s.Justify(s.Start), s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
		Label(f.Rel).Tooltip(tx.AgentRollbackFilesHint()).Expanded(open).OnClick(func() { r.st().ExpandedFiles[i] = !r.st().ExpandedFiles[i] })
	head.Children(func() {
		switch f.change.Kind {
		case "add":
			kit.RenderToolCardBadge(p.SuccessContainer, s.Color{}, p.SuccessOnContainer, tx.AgentRollbackFileReturns(), false)
		case "delete":
			kit.RenderToolCardBadge(p.DangerContainer, s.Color{}, p.DangerOnContainer, tx.AgentRollbackFileRemoved(), false)
		}
		ui.Text(f.Rel).Style(s.Font(mono), s.FontSize(r.Host.ScaledCardMonoFont(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
		ui.Box().Style(s.Grow(1))
		r.lines(mono, f.change.Additions, f.change.Deletions)
		kit.RenderFoldChevron(12, 1, open, r.Tones.Tertiary)
	})
	live.Show(open, func() {
		rows, _, _, _ := kit.ParseFileChangeDiffRows(f.change)
		more := len(rows) - agentRollbackMaxRowsPerFile
		for _, row := range rows[:min(len(rows), agentRollbackMaxRowsPerFile)] {
			r.diffRow(row)
		}
		if more > 0 {
			ui.Row().Style(s.Padding(2, 8), s.MinWidth(0)).Children(func() {
				ui.Text(tx.AgentRollbackMoreLines(more)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.TextColor(r.Tones.Tertiary), s.SingleLine(true))
			})
		}
	})
}

func (r rollback) diffRow(row kit.DiffRow) {
	ct, mono := r.cards(), r.Host.MonoFontFamily()
	if row.Kind == "hunk" {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(2, 8), s.Background(ct.HunkBg)).Children(func() {
			ui.Text(row.Raw).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(r.Tones.Tertiary), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
		})
		return
	}
	var ground, bar s.Color
	tone := r.Tones.Secondary
	switch row.Kind {
	case "add":
		ground, bar, tone = ct.AddBg, ct.AddBar, r.P.Text
	case "del":
		ground, bar, tone = ct.DelBg, ct.DelBar, r.P.Text.Mix(r.P.Danger, .2)
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Stretch), s.Background(ground)).Children(func() {
		if bar.A > 0 {
			ui.Box().Style(s.Width(2), s.NoShrink(true), s.Background(bar))
		}
		ui.Text(row.Raw).Style(s.Font(mono), s.FontSize(r.Host.ScaledCardMonoFont(kit.FontLabel)), s.TextColor(tone), s.SingleLine(true), s.MinWidth(0), s.Grow(1), s.Padding(1, 8, 1, 6))
	})
}
