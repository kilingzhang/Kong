package chat

import (
	"context"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// paneSkills returns the skills the pane's agent has: those of the project, and
// the personal ones of the computer that runs the agent.
func (a *Controller) paneSkills(blk *kit.UIBlock, pv *PaneView, projectID, engine string) []agentproto.SkillMeta {
	skills := a.ensureProjectSkillsLoaded(projectID, engine)
	target := a.paneTargetServerID(blk, pv)
	if target == "" {
		return skills
	}
	out := make([]agentproto.SkillMeta, 0, len(skills))
	known := make(map[string]bool, len(skills))
	for _, sk := range skills {
		if sk.Scope == "repo" || sk.Scope == "project" {
			known[strings.ToLower(sk.Name)] = true
			out = append(out, sk)
		}
	}
	for _, sk := range a.ensurePersonalSkillsLoaded(target, engine) {
		if !known[strings.ToLower(sk.Name)] {
			// Its file is not on the computer that opens the pane's files.
			sk.Path = ""
			out = append(out, sk)
		}
	}
	return out
}

func (a *Controller) paneSkillsLoading(blk *kit.UIBlock, pv *PaneView, projectID, engine string) bool {
	loading := a.State.StatCaches.SkillsLoading
	target := a.paneTargetServerID(blk, pv)
	return loading[skillsCacheKey(projectID, engine)] || target != "" && loading[personalSkillsCacheKey(target, engine)]
}

func skillsCacheKey(projectID, engine string) string {
	if strings.TrimSpace(engine) == "" {
		return projectID
	}
	return projectID + "\x00" + agentproto.NormalizeEngine(engine)
}

// personalSkillsCacheKey has the shape of a project's key, so that losing the
// link to the computer clears its pending requests like those of its projects.
func personalSkillsCacheKey(serverID, engine string) string {
	return skillsCacheKey(kit.QualifyServerEntityID(serverID, "personal-skills"), engine)
}

func (a *Controller) ensureProjectSkillsLoaded(projectID, engine string) []agentproto.SkillMeta {
	if projectID == "" {
		return nil
	}
	key := skillsCacheKey(projectID, engine)
	if cached, ok := a.State.StatCaches.SkillsByProject[key]; ok {
		return cached
	}
	sid, _ := kit.SplitServerEntityID(projectID)
	params := map[string]any{"project_id": projectID}
	if strings.TrimSpace(engine) != "" {
		params["engine"] = agentproto.NormalizeEngine(engine)
	}
	a.loadSkills(sid, key, params, nil)
	if got, ok := a.State.StatCaches.SkillsByProject[key]; ok {
		return got
	}
	// The list for every agent stands in while the one for this agent loads.
	return a.State.StatCaches.SkillsByProject[projectID]
}

// ensurePersonalSkillsLoaded returns the skills an agent has on a computer
// without any project.
func (a *Controller) ensurePersonalSkillsLoaded(serverID, engine string) []agentproto.SkillMeta {
	key := personalSkillsCacheKey(serverID, engine)
	if cached, ok := a.State.StatCaches.SkillsByProject[key]; ok {
		return cached
	}
	// A computer that cannot list them offers none, instead of being asked again
	// with every frame.
	a.loadSkills(serverID, key, map[string]any{"engine": agentproto.NormalizeEngine(engine)}, []agentproto.SkillMeta{})
	return a.State.StatCaches.SkillsByProject[key]
}

// loadSkills asks a computer for a skill list and keeps it under key, or keeps
// onError, when given, if the computer refuses.
func (a *Controller) loadSkills(serverID, key string, params map[string]any, onError []agentproto.SkillMeta) {
	caches := &a.State.StatCaches
	if caches.SkillsByProject == nil {
		caches.SkillsByProject = make(map[string][]agentproto.SkillMeta)
	}
	if caches.SkillsLoading == nil {
		caches.SkillsLoading = make(map[string]bool)
	}
	if caches.SkillsLoading[key] || a.gwMgr == nil {
		return
	}
	caches.SkillsLoading[key] = true
	gen := a.gwMgr.ServerGenFor(serverID)
	a.gwMgr.RunAgentRPC(func() {
		var out struct {
			Skills []agentproto.SkillMeta `json:"skills"`
		}
		_, err := a.gwMgr.CallAgentRPC(context.Background(), serverID, "agent.skills.list", params, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(serverID) != gen {
				return
			}
			delete(caches.SkillsLoading, key)
			switch {
			case err == nil:
				caches.SkillsByProject[key] = append([]agentproto.SkillMeta{}, out.Skills...)
			case onError != nil:
				caches.SkillsByProject[key] = onError
			}
			a.Host.InvalidateAllWindows()
		})
	})
}
