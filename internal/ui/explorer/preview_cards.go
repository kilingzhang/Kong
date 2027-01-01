package explorer

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// cardFiles is how many files a card names.
const cardFiles = 8

func (d *preview) card(key string, pad, gap float32, content func()) {
	ui.Column().Key(key+d.id).Style(s.Width(s.Fill), s.Padding(pad), s.Gap(gap), s.Radius(12), s.Background(d.p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(d.p.Border)).
		Unselectable().Children(content)
}

func cardIcon(icon kit.IconRef, size, radius float32, ground, edge, tone s.Color) {
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(radius), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge)).
		Children(func() { icon.StandardView(tone) })
}

// headerCard is what a skill or a page says of itself above its text: its name,
// description, when to use it, and short settings.
func (d *preview) headerCard() {
	p, tx := d.p, d.tx
	live.View(func() {
		fm := live.Which(func() *markdownFrontMatter { return d.fp.frontMatter })
		if fm == nil {
			return
		}
		d.card("fp-fm-card-", 16, 12, func() {
			ui.Row().Style(s.Gap(12)).Children(func() {
				cardIcon(kit.SkillIcon, 38, 10, p.AccentContainer, p.Accent.Alpha(0.24), p.AccentOnContainer)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					ui.Text(fm.Title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Padding(2, 7), s.Radius(5), s.Background(p.AccentContainer), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.22))).Children(func() {
							line(pick(fm.IsSkill, tx.FilePreviewSkillLabel(), tx.FilePreviewFrontMatterLabel()), kit.FontMicro, s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnContainer))
						})
						if fm.Name != "" && !strings.EqualFold(fm.Name, fm.Title) {
							line(fm.Name, kit.FontCaption, d.monoFont(), s.TextColor(p.Muted), s.MinWidth(0))
						}
					})
				})
			})
			if fm.Description != "" {
				ui.Text(fm.Description).Style(s.FontSize(kit.FontBody), s.LineHeight(1.55), s.TextColor(p.Text))
			}
			if fm.WhenToUse != "" {
				ui.Row().Style(s.Gap(10), s.Align(s.Stretch)).Children(func() {
					ui.Box().Style(s.Width(2.5), s.NoShrink(true), s.Radius(1.5), s.Background(p.Accent.Alpha(0.55)))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						line(tx.FilePreviewSkillWhenToUse(), kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted))
						ui.Text(fm.WhenToUse).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.5), s.TextColor(p.Muted))
					})
				})
			}
			if chips := fm.chips(tx); len(chips) > 0 {
				ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
					for _, chip := range chips {
						ui.Row().Style(s.Padding(2, 7), s.Radius(5), s.Gap(4), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border), s.MaxWidth(s.Percent(100))).Children(func() {
							if chip.Key != "" {
								line(chip.Key, kit.FontMicro, s.TextColor(p.Tertiary), s.NoShrink(true))
							}
							line(chip.Value, kit.FontCaption, d.monoFont(), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted), s.MinWidth(0))
						})
					}
				})
			}
			if fm.IsSkill && (len(fm.Resources) > 0 || len(fm.MissingRefs) > 0) {
				d.skillFiles(fm)
			}
		})
	})
}

func (d *preview) skillFiles(fm *markdownFrontMatter) {
	tx := d.tx
	d.hairline(1)
	ui.Row().Style(s.Gap(8)).Children(func() {
		line(tx.FilePreviewSkillResources(), kit.FontCaption, s.FontWeight(kit.WeightStrong), s.TextColor(d.p.Muted))
		if fm.FolderTokens > 0 {
			line(tx.FilePreviewSkillFolderTokens(formatTokenCount(fm.FolderTokens)), kit.FontCaption, s.TextColor(d.p.Tertiary))
		}
	})
	files := make([]cardFile, len(fm.Resources))
	for i, res := range fm.Resources {
		files[i] = cardFile{name: res.RelPath, path: res.AbsPath, used: res.Referenced, size: kit.FormatByteSize(res.Size)}
		if res.Tokens > 0 {
			files[i].tokens = tx.FilePreviewStatusTokens(formatTokenCount(res.Tokens))
		}
	}
	d.cardFiles("fp-skill-res-", files)
	if n := len(fm.MissingRefs); n > 0 {
		d.cardProblem(kit.StatusErrorIcon, d.p.DangerContainer, d.p.DangerOnContainer, tx.FilePreviewSkillMissingRefs(n), fm.MissingRefs)
	}
}

// contextCard is what an agent reads for a project: the file on screen and the
// files that it pulls in.
func (d *preview) contextCard() {
	p, tx := d.p, d.tx
	live.View(func() {
		read := live.Which(func() *agentContextPreview { return d.fp.agentContext })
		if read == nil {
			return
		}
		d.card("fp-agent-ctx-", 14, 10, func() {
			ui.Row().Style(s.Gap(10)).Children(func() {
				cardIcon(kit.ContextIcon, 34, 9, p.InfoContainer, p.Info.Alpha(0.25), p.InfoOnContainer)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					line(tx.FilePreviewAgentContext(), kit.FontReading, s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					line(tx.FilePreviewAgentContextSummary(len(read.Files), formatTokenCount(read.TotalTokens)), kit.FontCaption, s.TextColor(p.Muted))
				})
			})
			files := make([]cardFile, len(read.Files))
			for i, file := range read.Files {
				files[i] = cardFile{name: file.DisplayPath, path: file.Path, tokens: tx.FilePreviewStatusTokens(formatTokenCount(file.Tokens)), here: file.Root}
			}
			d.cardFiles("fp-agent-ctx-file-", files)
			if n := len(read.Missing); n > 0 {
				d.cardProblem(kit.StatusErrorIcon, p.DangerContainer, p.DangerOnContainer, tx.FilePreviewAgentContextMissing(n), read.Missing)
			}
			if n := len(read.DuplicateSections); n > 0 {
				d.cardProblem(kit.StatusBlockedIcon, p.WarningContainer, p.WarningOnContainer, tx.FilePreviewAgentContextDuplicates(n), read.DuplicateSections)
			}
		})
	})
}

// cardFile is a file that a card names.
type cardFile struct {
	name, path, tokens, size string
	used                     bool // by the text
	here                     bool // on screen
}

// cardFiles names files that a press opens, and how many more there are.
func (d *preview) cardFiles(key string, files []cardFile) {
	p := d.p
	for i, file := range files[:min(len(files), cardFiles)] {
		row := ui.ButtonBase().Key(key+d.id+"-"+strconv.Itoa(i)).Label(file.name).Tooltip(file.name).
			Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.Radius(5), s.Gap(6), s.Justify(s.Start))
		if !file.here {
			row.Style(kit.Hovered(s.Background(p.Hover))).OnClick(func() { d.ex.followPreviewLink(d.id, d.fp, kit.FilePreviewTarget{Path: file.path}) })
		}
		row.Children(func() {
			kit.FilePreviewIconForPath(file.path).StandardView(p.Muted)
			line(file.name, kit.FontCaption, d.monoFont(), s.TextColor(p.Text), s.MinWidth(0), s.Grow(1))
			if file.here {
				line(d.tx.FilePreviewAgentContextCurrent(), kit.FontMicro, s.TextColor(p.Accent), s.NoShrink(true))
				return
			}
			if file.used {
				line("•", kit.FontCaption, s.TextColor(p.Accent))
			}
			for _, fact := range []string{file.tokens, file.size} {
				if fact != "" {
					line(fact, kit.FontMicro, s.TextColor(p.Tertiary), s.NoShrink(true))
				}
			}
		})
	}
	if more := len(files) - cardFiles; more > 0 {
		line("+"+strconv.Itoa(more), kit.FontCaption, s.TextColor(p.Tertiary))
	}
}

// cardProblem says what is wrong with things, and names them.
func (d *preview) cardProblem(icon kit.IconRef, ground, tone s.Color, says string, things []string) {
	ui.Row().Style(s.Padding(4, 8), s.Radius(6), s.Gap(6), s.Background(ground)).Tooltip(strings.Join(things, "\n")).Children(func() {
		icon.StandardView(tone)
		line(says, kit.FontCaption, s.TextColor(tone), s.MinWidth(0), s.Grow(1))
		line(strings.Join(things, ", "), kit.FontMicro, d.monoFont(), s.TextColor(tone), s.MaxWidth(s.Percent(55)))
	})
}
