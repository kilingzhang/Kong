//go:build !ios && !android

package agentsvc

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// ListCodexProjectSkills returns Codex skills for cwd (merging universal and extension skills),
// used by the Codex ProviderDriver so ListSkillsForEngine routes uniformly through drivers.
func (s *Service) ListCodexProjectSkills(ctx context.Context, cwd string, forceReload bool) ([]SkillMeta, error) {
	cleanCwd := filepath.Clean(strings.TrimSpace(cwd))
	if cleanCwd != "" && cleanCwd != "." {
		for _, proj := range s.store.Snapshot().Projects {
			if filepath.Clean(strings.TrimSpace(proj.RootPath)) == cleanCwd {
				return s.listCodexSkillsForProject(ctx, proj, forceReload)
			}
		}
	}
	return s.listCodexSkillsForProject(ctx, Project{RootPath: cleanCwd}, forceReload)
}

func (s *Service) listCodexSkillsForProject(ctx context.Context, proj Project, forceReload bool) ([]SkillMeta, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fallback, _ := s.ListUniversalSkills(ctx, proj.RootPath)
		return fallback, nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, skillsListWaitTimeout)
	defer cancel()

	resp, err := proc.Client.Skills.List(rpcCtx, protocol.SkillsListParams{
		Cwds:                 []string{proj.RootPath},
		ForceReload:          &forceReload,
		PerCwdExtraUserRoots: s.CodexPerCwdExtraRoots(proj.RootPath),
	})
	if err != nil {
		return nil, err
	}
	return s.mergeCodexSkillsResponse(resp.Data, proj, false), nil
}

func (s *Service) listUnionSkillsForProject(ctx context.Context, proj Project, forceReload bool) ([]SkillMeta, error) {
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		localSkills := s.listLocalAndAntigravitySkills(proj.RootPath)
		claudeSkills, _ := s.ListClaudeSkills(ctx, proj.RootPath)
		seenLocal := make(map[string]bool, len(localSkills))
		for _, lsk := range localSkills {
			seenLocal[strings.ToLower(lsk.Name)] = true
		}
		for _, csk := range claudeSkills {
			if !seenLocal[strings.ToLower(csk.Name)] {
				seenLocal[strings.ToLower(csk.Name)] = true
				localSkills = append(localSkills, csk)
			}
		}
		for _, esk := range s.ExtensionSkillsForProject(proj.ID, proj.RootPath) {
			if !seenLocal[strings.ToLower(esk.Name)] {
				seenLocal[strings.ToLower(esk.Name)] = true
				localSkills = append(localSkills, esk)
			}
		}
		return localSkills, nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, skillsListWaitTimeout)
	defer cancel()

	resp, err := proc.Client.Skills.List(rpcCtx, protocol.SkillsListParams{
		Cwds:                 []string{proj.RootPath},
		ForceReload:          &forceReload,
		PerCwdExtraUserRoots: s.CodexPerCwdExtraRoots(proj.RootPath),
	})
	if err != nil {
		return nil, err
	}
	out := s.mergeCodexSkillsResponse(resp.Data, proj, true)
	seenNames := make(map[string]bool, len(out))
	for _, sk := range out {
		seenNames[sk.Name] = true
	}
	claudeSkills, _ := s.ListClaudeSkills(ctx, proj.RootPath)
	for _, csk := range claudeSkills {
		if !seenNames[csk.Name] {
			seenNames[csk.Name] = true
			out = append(out, csk)
		}
	}
	return out, nil
}

func (s *Service) mergeCodexSkillsResponse(entries []protocol.SkillsListEntry, proj Project, includeRepoGemini bool) []SkillMeta {
	var repoGeminiSkills []SkillMeta
	if includeRepoGemini {
		repoGeminiSkills = listSkillDirectory(filepath.Join(proj.RootPath, ".gemini", "skills"), "repo")
	}
	out := make([]SkillMeta, 0, len(repoGeminiSkills)+8)
	seenNames := make(map[string]bool)
	for _, entry := range entries {
		for _, sk := range entry.Skills {
			shortDesc := ""
			brandColor := ""
			if sk.Interface != nil {
				shortDesc = derefString(sk.Interface.ShortDescription)
				brandColor = derefString(sk.Interface.BrandColor)
			}
			if shortDesc == "" {
				shortDesc = derefString(sk.ShortDescription)
			}
			seenNames[sk.Name] = true
			out = append(out, SkillMeta{
				Name:             sk.Name,
				Description:      sk.Description,
				ShortDescription: shortDesc,
				Path:             sk.Path,
				Scope:            string(sk.Scope),
				Enabled:          sk.Enabled,
				BrandColor:       brandColor,
			})
		}
	}
	for _, lsk := range repoGeminiSkills {
		if !seenNames[lsk.Name] {
			seenNames[lsk.Name] = true
			out = append(out, lsk)
		}
	}
	for _, usk := range s.ListUniversalAgentsSkills(proj.RootPath) {
		if !seenNames[usk.Name] {
			seenNames[usk.Name] = true
			out = append(out, usk)
		}
	}
	for _, esk := range s.ExtensionSkillsForProject(proj.ID, proj.RootPath) {
		if !seenNames[esk.Name] {
			seenNames[esk.Name] = true
			out = append(out, esk)
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(esk.Scope)), "extension:") {
			for i := range out {
				if strings.EqualFold(out[i].Name, esk.Name) && !strings.HasPrefix(strings.ToLower(out[i].Scope), "extension:") {
					out[i].Scope = esk.Scope
				}
			}
		}
	}
	return out
}
