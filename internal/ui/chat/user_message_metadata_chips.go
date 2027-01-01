package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// unmatched keeps the mentions and skills a user picked visible when their
// message text no longer carries the inline token, as with messages restored
// from metadata alone (mobile, remote or older records).
func (m userMessage) unmatched(said userSaid) {
	type named struct {
		label string
		open  func()
		skill bool
	}
	var names []named
	for _, one := range said.Mentions {
		label := agentMentionChipLabel(one, m.At.ProjectRoot)
		if label == "@" {
			continue
		}
		names = append(names, named{label: label, open: func() {
			raw := kit.FirstNonEmptyString(strings.TrimSpace(one.Path), strings.TrimSpace(one.Name))
			if raw == "" || strings.Contains(raw, "://") {
				return
			}
			if target, ok := kit.ParseFilePreviewTarget(raw, m.At.ProjectRoot); ok {
				kit.PlayTouchHapticSelection()
				m.Host.OpenFilePreviewFromBlock(m.At.BlockID, m.At.ProjectRoot, target)
			}
		}})
	}
	for _, one := range said.Skills {
		label, path := agentSkillChipLabel(one.Name), strings.TrimSpace(one.Path)
		if label == "$" || path == "" {
			continue
		}
		names = append(names, named{label: label, skill: true, open: func() {
			blk, proj, _, _ := m.agentUserBlockContext(m.At.BlockID, m.Pv)
			kit.PlayTouchHapticSelection()
			m.openSkillFile(blk, proj, path)
		}})
	}
	if len(names) == 0 {
		return
	}
	p, tones := m.P, m.Tones
	ui.Row().Style(s.Wrap(true), s.Gap(5)).Children(func() {
		for _, one := range names {
			rest, edge, over, down, tone, weight := tones.CardBg, tones.CardBorder, p.Hover, p.Pressed, tones.Secondary, s.Weight(kit.WeightRegular)
			if one.skill {
				rest, edge, over, down, tone, weight = p.Accent.Alpha(0.08), p.Accent.Alpha(0.22), p.Accent.Alpha(0.14), p.Accent.Alpha(0.18), p.Accent, kit.WeightMedium
			}
			ui.ButtonBase().Style(
				s.Height(22), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Padding(0, 7), s.Radius(6), s.Background(rest), s.BorderWidth(0.5), s.BorderColor(edge),
				s.Hover(s.Background(over)), s.Pressed(s.Background(down)),
			).Label(one.label).Tooltip(one.label).OnClick(one.open).Children(func() {
				ui.Text(one.label).Style(s.FontSize(kit.FontCaption), s.FontWeight(weight), s.TextColor(tone), s.MaxWidth(170), s.MinWidth(0), s.SingleLine(true))
			})
		}
	})
}

func agentMentionChipLabel(m agentproto.MentionInput, projectRoot string) string {
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.Name), "@"))
	if name != "" && !kit.IsAnyOSAbsPath(name) {
		return "@" + name
	}
	path := strings.TrimSpace(m.Path)
	if path != "" && !strings.Contains(path, "://") {
		if rel := kit.RelPath(projectRoot, path); rel != "" {
			return "@" + strings.ReplaceAll(rel, "\\", "/")
		}
		return "@" + kit.RemotePathBase(path)
	}
	if name != "" {
		return "@" + name
	}
	return "@"
}

func agentSkillChipLabel(name string) string {
	trimmed := strings.TrimSpace(name)
	trimmed = strings.TrimPrefix(trimmed, "agents-skills:")
	return "$" + trimmed
}

// agentUnmatchedUserMentions reports mentions that no @token in text stands
// for, so a message restored from metadata alone still shows its chips. Text
// that already carries inline mentions keeps only those, so stale extras in
// the metadata do not add chips above it.
func agentUnmatchedUserMentions(text, projectRoot string, mentions []agentproto.MentionInput) []agentproto.MentionInput {
	if len(mentions) == 0 {
		return nil
	}
	tokens := agentScanInlineMentionTokens(text, projectRoot, mentions, nil)
	if len(tokens) > 0 {
		return nil
	}
	seen := make(map[string]bool, len(mentions))
	var out []agentproto.MentionInput
	for _, m := range mentions {
		key := strings.TrimSpace(m.Path)
		if key == "" {
			key = strings.TrimSpace(m.Name)
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, m)
	}
	return out
}

// agentUnmatchedUserSkills reports skills that no $token in text stands for.
// Like mentions, a message whose text already carries inline skill tokens
// keeps only those, so stale extras in the metadata do not add chips above it.
func (a *Controller) agentUnmatchedUserSkills(blockID string, pv *PaneView, item *AgentRenderItem) []agentproto.SkillInput {
	if item == nil || len(item.Skills) == 0 || !strings.ContainsRune(item.Text, '$') {
		return nil
	}
	blk, proj, hasProj, engine := a.agentUserBlockContext(blockID, pv)
	var catalog []agentproto.SkillMeta
	if hasProj && strings.TrimSpace(proj.ID) != "" {
		catalog = a.paneSkills(blk, pv, proj.ID, engine)
	}
	catalog = agentMergeSkillCatalogWithInputs(catalog, item.Skills)
	tokens := agentchat.ScanSkillTokens(item.Text, catalog)
	if len(tokens) > 0 {
		return nil
	}
	seen := make(map[string]bool, len(item.Skills))
	var out []agentproto.SkillInput
	for _, sk := range item.Skills {
		name := strings.ToLower(strings.TrimSpace(sk.Name))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, sk)
	}
	return out
}
