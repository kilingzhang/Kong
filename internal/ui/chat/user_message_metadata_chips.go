package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// renderUnmatchedUserMessageChips keeps the mentions and skills a user picked
// visible when their message text no longer carries the inline token, as with
// messages restored from metadata alone (mobile, remote or older records).
func (a *Controller) renderUnmatchedUserMessageChips(c *ui.Context, mc userMessageBodyRenderCtx) {
	item, tones, p, location, itemKey := mc.Item, mc.Tones, mc.P, mc.location, mc.itemKey
	if item == nil {
		return
	}
	mentions := agentUnmatchedUserMentions(item.Text, location.ProjectRoot, item.Mentions)
	skills := a.agentUnmatchedUserSkills(mc)
	if len(mentions) == 0 && len(skills) == 0 {
		return
	}
	ui.Row(c.Key("user-metadata-chips-" + itemKey)).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
		for idx, m := range mentions {
			m := m
			label := agentMentionChipLabel(m, location.ProjectRoot)
			if label == "@" {
				continue
			}
			btn := ui.ButtonBase(c.Key("user-mention-chip-"+itemKey+"-"+strconv.Itoa(idx))).
				Height(22).MaxWidthPercent(100).MinWidth(0).Padding(0, 7).Radius(6).Gap(4).
				AlignItems(ui.Center).Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(label)
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if btn.Hovered() {
				btn.Background(p.Hover)
			}
			btn.Tooltip(label)
			btn.OnClick(func() {
				raw := strings.TrimSpace(m.Path)
				if raw == "" {
					raw = strings.TrimSpace(m.Name)
				}
				if raw == "" || strings.Contains(raw, "://") {
					return
				}
				tgt, ok := kit.ParseFilePreviewTarget(raw, location.ProjectRoot)
				if !ok {
					return
				}
				tgt.ServerID = location.ServerID
				a.Host.TouchHapticSelection(c)
				a.Host.OpenFilePreviewFromBlock(location.BlockID, location.ProjectRoot, tgt)
				c.Services().Invalidate()
			})
			btn.Children(func() {
				ui.Text(c, label).FontSize(kit.FontCaption).TextColor(tones.Secondary).
					MaxWidth(170).MinWidth(0).SingleLine().Ellipsis("…")
			})
		}
		for idx, sk := range skills {
			sk := sk
			label := agentSkillChipLabel(sk.Name)
			path := strings.TrimSpace(sk.Path)
			if label == "$" || path == "" {
				continue
			}
			btn := ui.ButtonBase(c.Key("user-skill-chip-"+itemKey+"-"+strconv.Itoa(idx))).
				Height(22).MaxWidthPercent(100).MinWidth(0).Padding(0, 7).Radius(6).Gap(4).
				AlignItems(ui.Center).Background(p.Accent.Alpha(0.08)).Border(0.5, p.Accent.Alpha(0.22)).Label(label)
			if btn.Pressed() {
				btn.Background(p.Accent.Alpha(0.18))
			} else if btn.Hovered() {
				btn.Background(p.Accent.Alpha(0.14))
			}
			btn.Tooltip(label)
			btn.OnClick(func() {
				blk, proj, _, _, _ := a.agentUserBlockContext(location.BlockID, mc.pv)
				a.Host.TouchHapticSelection(c)
				agentOpenSkillPreview(a, blk, proj, path)
				c.Services().Invalidate()
			})
			btn.Children(func() {
				ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).
					MaxWidth(170).MinWidth(0).SingleLine().Ellipsis("…")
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
func (a *Controller) agentUnmatchedUserSkills(mc userMessageBodyRenderCtx) []agentproto.SkillInput {
	item := mc.Item
	if item == nil || len(item.Skills) == 0 || !strings.ContainsRune(item.Text, '$') {
		return nil
	}
	blk, proj, hasProj, _, engine := a.agentUserBlockContext(mc.location.BlockID, mc.pv)
	var catalog []agentproto.SkillMeta
	if hasProj && strings.TrimSpace(proj.ID) != "" {
		catalog = a.paneSkills(blk, mc.pv, proj.ID, engine)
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
