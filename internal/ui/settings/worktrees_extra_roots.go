package settings

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) selectedWorktreeProject(st worktreeSettingsViewCtx) (agentproto.Project, bool) {
	if !st.isProjectScope {
		return agentproto.Project{}, false
	}
	for _, proj := range s.host.AgentUserProjects() {
		if proj.ID == st.scopePID || proj.ID == st.scopeRawPID {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (s *Controller) saveProjectExtraRoots(serverID, rawProjectID string, nextRoots []kongproto.ExtraRoot) {
	gw := s.host
	if gw == nil || strings.TrimSpace(rawProjectID) == "" {
		return
	}
	go func() {
		var out struct {
			Project agentproto.Project `json:"project"`
		}
		_ = gw.CallServerNode(context.Background(), serverID, "agent.project.extra_roots.set", map[string]any{
			"project_id":  rawProjectID,
			"extra_roots": nextRoots,
		}, &out)
	}()
}

func detectLocalUnrealEngine(projectRoot string) (uprojectFound bool, suggestedUE string) {
	root := filepath.Clean(strings.TrimSpace(projectRoot))
	if root == "" {
		return false, ""
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, ""
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".uproject") {
			uprojectFound = true
			break
		}
	}
	if !uprojectFound {
		return false, ""
	}
	var bases []string
	switch runtime.GOOS {
	case "darwin":
		bases = append(bases, "/Users/Shared/Epic Games")
	case "windows":
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			bases = append(bases, filepath.Join(pf, "Epic Games"))
		}
	default:
		if home, hErr := os.UserHomeDir(); hErr == nil {
			bases = append(bases, filepath.Join(home, "UnrealEngine"), "/opt/UnrealEngine")
		}
	}
	for _, base := range bases {
		subs, bErr := os.ReadDir(base)
		if bErr != nil {
			continue
		}
		for _, sub := range subs {
			if sub.IsDir() && strings.HasPrefix(sub.Name(), "UE_") {
				return true, filepath.Join(base, sub.Name())
			}
		}
	}
	return true, ""
}

func (s *Controller) renderProjectExtraRootsCard(c *ui.Context, st worktreeSettingsViewCtx, card ui.Color) {
	proj, ok := s.selectedWorktreeProject(st)
	if !ok {
		return
	}
	p, tx := st.p, st.tx
	draft := &s.Worktrees.Draft

	ui.Column(c.Key("wt-extra-roots-wrap")).FillWidth().Children(func() {
		kit.SettingsHeadingRow(c, p, tx.ExtraRootsHeading(), nil)
		kit.SettingsCard(c, card, func() {
			// Check wildcard "*" switch inside standard SettingsRow.
			hasWildcard := false
			for _, er := range proj.ExtraRoots {
				if er.Scope == kongproto.ExtraRootScopeAll {
					hasWildcard = true
					break
				}
			}
			kit.SettingsRow(c, p, tx.ExtraRootsAllowAll(), tx.ExtraRootsDesc(), func() {
				val := hasWildcard
				kit.SettingsSwitchKeyed(c.Key("wt-extra-wildcard"), &val).Label(tx.ExtraRootsAllowAll()).OnChange(func() {
					var next []kongproto.ExtraRoot
					for _, er := range proj.ExtraRoots {
						if er.Scope != kongproto.ExtraRootScopeAll {
							next = append(next, er)
						}
					}
					if val {
						next = append(next, kongproto.ExtraRoot{
							Alias:    "*",
							Scope:    kongproto.ExtraRootScopeAll,
							ReadOnly: true,
						})
					}
					s.saveProjectExtraRoots(st.target, st.scopeRawPID, next)
				})
			})

			// Auto-detect .uproject when local and not yet configured.
			if st.target == kit.LocalServerID && proj.RootPath != "" {
				if isUE, ueDir := detectLocalUnrealEngine(proj.RootPath); isUE && ueDir != "" {
					already := false
					for _, er := range proj.ExtraRoots {
						if filepath.Clean(er.HostPath) == filepath.Clean(ueDir) {
							already = true
							break
						}
					}
					if !already {
						kit.SettingsRule(c, p)
						ui.Row(c.Key("wt-extra-ue-banner")).FillWidth().Padding(10, 0).Gap(12).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, tx.ExtraRootsUnrealBannerFmt(ueDir)).FontSize(kit.FontBody).TextColor(p.Text)
							})
							kit.SettingsButton(c, "wt-extra-ue-allow", p, tx.ExtraRootsUnrealAllowBtn()).OnClick(func() {
								next := append([]kongproto.ExtraRoot(nil), proj.ExtraRoots...)
								next = append(next, kongproto.ExtraRoot{
									Alias:    "ue-engine",
									Scope:    kongproto.ExtraRootScopeDir,
									ReadOnly: true,
									HostPath: ueDir,
								})
								s.saveProjectExtraRoots(st.target, st.scopeRawPID, next)
							})
						})
					}
				}
			}

			// Existing named ExtraRoots styled as clean SettingsRows.
			hasNamed := false
			for idx, er := range proj.ExtraRoots {
				if er.Scope == kongproto.ExtraRootScopeAll {
					continue
				}
				hasNamed = true
				idxCopy := idx
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, er.Alias, er.HostPath, func() {
					kit.SettingsButton(c, "wt-extra-del-"+er.Alias, p, tx.ExplorerDelete()).OnClick(func() {
						var next []kongproto.ExtraRoot
						for i, cur := range proj.ExtraRoots {
							if i != idxCopy {
								next = append(next, cur)
							}
						}
						s.saveProjectExtraRoots(st.target, st.scopeRawPID, next)
					})
				})
			}
			if !hasNamed && !hasWildcard {
				kit.SettingsRule(c, p)
				ui.Row(c.Key("wt-extra-empty-row")).FillWidth().Padding(9, 0).Children(func() {
					ui.Text(c, tx.ExtraRootsEmpty()).FontSize(kit.FontLabel).TextColor(p.Muted)
				})
			}

			// Add new folder row separated by divider rule.
			kit.SettingsRule(c, p)
			ui.Row(c.Key("wt-extra-add-row")).FillWidth().Padding(10, 0).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "wt-extra-alias", &draft.ExtraAliasDraft, tx.ExtraRootsAliasPlaceholder(), tx.ExtraRootsAliasPlaceholder(), 148)
				kit.SettingsTextField(c, "wt-extra-path", &draft.ExtraPathDraft, tx.ExtraRootsPathPlaceholder(), tx.ExtraRootsPathPlaceholder(), 0).Grow(1).MinWidth(0)
				kit.SettingsButton(c, "wt-extra-add-btn", p, tx.ExtraRootsAddBtn()).OnClick(func() {
					alias := strings.TrimSpace(draft.ExtraAliasDraft)
					hostPath := strings.TrimSpace(draft.ExtraPathDraft)
					if hostPath == "" {
						return
					}
					if alias == "" {
						alias = filepath.Base(filepath.Clean(hostPath))
					}
					next := append([]kongproto.ExtraRoot(nil), proj.ExtraRoots...)
					next = append(next, kongproto.ExtraRoot{
						Alias:    alias,
						Scope:    kongproto.ExtraRootScopeDir,
						ReadOnly: true,
						HostPath: hostPath,
					})
					draft.ExtraAliasDraft = ""
					draft.ExtraPathDraft = ""
					s.saveProjectExtraRoots(st.target, st.scopeRawPID, next)
				})
			})
		})
	})
}

var _ locales.Messages
