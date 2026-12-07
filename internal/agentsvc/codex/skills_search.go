//go:build !ios && !android

package codex

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const (
	skillsListWaitTimeout      = 10 * time.Second
	fuzzyFileSearchWaitTimeout = 8 * time.Second
)

var fuzzySearchTokenSeq atomic.Uint64

// ListSkills returns Codex skills for cwd merged with universal skills.
func (d *Driver) ListSkills(ctx context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	return d.ListProjectSkillsReload(ctx, cwd, false)
}

// ListProjectSkillsReload returns Codex skills for cwd with optional force-reload.
func (d *Driver) ListProjectSkillsReload(ctx context.Context, cwd string, forceReload bool) ([]agentproto.SkillMeta, error) {
	cleanCwd := filepath.Clean(strings.TrimSpace(cwd))
	proj := agentproto.Project{RootPath: cleanCwd}
	if d.svc != nil && cleanCwd != "" && cleanCwd != "." {
		for _, p := range d.svc.StoreSnapshot().Projects {
			if filepath.Clean(strings.TrimSpace(p.RootPath)) == cleanCwd {
				proj = p
				break
			}
		}
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if d.svc != nil {
			return d.svc.ListUniversalSkills(ctx, proj.RootPath)
		}
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, skillsListWaitTimeout)
	defer cancel()

	resp, err := proc.Client.Skills.List(rpcCtx, protocol.SkillsListParams{
		Cwds:        []string{proj.RootPath},
		ForceReload: &forceReload,
	})
	if err != nil {
		return nil, err
	}
	initial := convertProtocolSkills(resp.Data)
	if d.svc != nil {
		return d.svc.MergeUnionSkillsWithUniversal(proj, initial, false), nil
	}
	return initial, nil
}

// ListUnionProjectSkills returns merged Codex, workspace `.gemini`, universal `.agents`, and Claude skills.
func (d *Driver) ListUnionProjectSkills(ctx context.Context, proj agentproto.Project, forceReload bool) ([]agentproto.SkillMeta, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if d.svc == nil {
			return nil, err
		}
		localSkills := d.svc.ListLocalAndAntigravitySkills(proj.RootPath)
		claudeSkills, _ := d.svc.ProviderSkills(ctx, agentproto.EngineClaude, "", proj.RootPath)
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
		return localSkills, nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, skillsListWaitTimeout)
	defer cancel()

	resp, err := proc.Client.Skills.List(rpcCtx, protocol.SkillsListParams{
		Cwds:        []string{proj.RootPath},
		ForceReload: &forceReload,
	})
	if err != nil {
		return nil, err
	}
	initial := convertProtocolSkills(resp.Data)
	if d.svc == nil {
		return initial, nil
	}
	out := d.svc.MergeUnionSkillsWithUniversal(proj, initial, true)
	seenNames := make(map[string]bool, len(out))
	for _, sk := range out {
		seenNames[sk.Name] = true
	}
	claudeSkills, _ := d.svc.ProviderSkills(ctx, agentproto.EngineClaude, "", proj.RootPath)
	for _, csk := range claudeSkills {
		if !seenNames[csk.Name] {
			seenNames[csk.Name] = true
			out = append(out, csk)
		}
	}
	return out, nil
}

// SearchFiles executes fuzzy file search across workspace roots via codex app-server.
func (d *Driver) SearchFiles(ctx context.Context, roots []string, query string, limit int) ([]agentproto.FuzzyFileHit, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, fuzzyFileSearchWaitTimeout)
	defer cancel()
	if roots == nil {
		roots = []string{}
	}
	token := fmt.Sprintf("kong-search-%d", fuzzySearchTokenSeq.Add(1))
	resp, err := proc.Client.FuzzyFileSearch.Search(rpcCtx, protocol.FuzzyFileSearchParams{
		Query:             strings.TrimSpace(query),
		Roots:             roots,
		CancellationToken: &token,
	})
	if err != nil {
		return nil, err
	}
	out := make([]agentproto.FuzzyFileHit, 0, len(resp.Files))
	for _, f := range resp.Files {
		var indices []int
		if f.Indices != nil {
			indices = make([]int, 0, len(*f.Indices))
			for _, idx := range *f.Indices {
				indices = append(indices, int(idx))
			}
		}
		out = append(out, agentproto.FuzzyFileHit{
			Root:     f.Root,
			Path:     f.Path,
			FileName: f.FileName,
			Score:    int32(f.Score),
			Indices:  indices,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func convertProtocolSkills(entries []protocol.SkillsListEntry) []agentproto.SkillMeta {
	out := make([]agentproto.SkillMeta, 0, len(entries)*4)
	for _, entry := range entries {
		for _, sk := range entry.Skills {
			shortDesc := ""
			brandColor := ""
			if sk.Interface != nil {
				shortDesc = derefStr(sk.Interface.ShortDescription)
				brandColor = derefStr(sk.Interface.BrandColor)
			}
			if shortDesc == "" {
				shortDesc = derefStr(sk.ShortDescription)
			}
			out = append(out, agentproto.SkillMeta{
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
	return out
}
