package settings

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (w *worktreeSettings) saveExtraRoots(roots []kongproto.ExtraRoot) {
	project := w.projectID()
	if project == "" {
		return
	}
	go func() {
		var out struct {
			Project agentproto.Project `json:"project"`
		}
		_ = w.host.CallServerNode(context.Background(), w.target, "agent.project.extra_roots.set", map[string]any{
			"project_id":  project,
			"extra_roots": roots,
		}, &out)
	}()
}

// detectLocalUnrealEngine is the folder of the Unreal Engine on this computer,
// for a project made with it.
func detectLocalUnrealEngine(projectRoot string) string {
	entries, err := os.ReadDir(filepath.Clean(projectRoot))
	if err != nil || !slices.ContainsFunc(entries, func(ent os.DirEntry) bool {
		return !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".uproject")
	}) {
		return ""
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
				return filepath.Join(base, sub.Name())
			}
		}
	}
	return ""
}

// extraRoots are the folders outside the chosen project that its chats may read.
func (w *worktreeSettings) extraRoots(card style.Color) {
	p, tx, draft := w.p, w.tx, w.draft
	project := live.Memo(func() (project agentproto.Project) {
		if all := w.host.AgentUserProjects(); w.ofProject() {
			if i := slices.IndexFunc(all, func(proj agentproto.Project) bool { return proj.ID == w.project() || proj.ID == w.projectID() }); i >= 0 {
				project = all[i]
			}
		}
		return project
	})
	everywhere := func(root kongproto.ExtraRoot) bool { return root.Scope == kongproto.ExtraRootScopeAll }
	roots := func() []kongproto.ExtraRoot { return project().ExtraRoots }
	named := live.Memo(func() []kongproto.ExtraRoot { return slices.DeleteFunc(slices.Clone(roots()), everywhere) })
	add := func(root kongproto.ExtraRoot) {
		root.ReadOnly = true
		w.saveExtraRoots(append(slices.Clone(roots()), root))
	}
	ui.Show(func() bool { return project().ID != "" }, func() {
		kit.SettingsHeadingRow(p, tx.ExtraRootsHeading(), nil)
		kit.SettingsCard(card, func() {
			toggleRow(p, "wt-extra-wildcard", tx.ExtraRootsAllowAll(), tx.ExtraRootsDesc(), func() bool { return slices.ContainsFunc(roots(), everywhere) }, func(on bool) {
				next := slices.Clone(named())
				if on {
					next = append(next, kongproto.ExtraRoot{Alias: "*", Scope: kongproto.ExtraRootScopeAll, ReadOnly: true})
				}
				w.saveExtraRoots(next)
			})
			ui.DynamicOn(func() string { return project().RootPath }, func(root string) {
				if w.target != kit.LocalServerID || root == "" {
					return
				}
				engine := detectLocalUnrealEngine(root)
				if engine == "" {
					return
				}
				ui.Show(func() bool {
					return !slices.ContainsFunc(roots(), func(r kongproto.ExtraRoot) bool { return filepath.Clean(r.HostPath) == filepath.Clean(engine) })
				}, func() {
					kit.SettingsRule(p)
					ui.Row().Key("wt-extra-ue-banner").Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(12)).Children(func() {
						ui.Text(tx.ExtraRootsUnrealBannerFmt(engine)).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0))
						kit.SettingsButton("wt-extra-ue-allow", p, tx.ExtraRootsUnrealAllowBtn()).OnClick(func() {
							add(kongproto.ExtraRoot{Alias: "ue-engine", Scope: kongproto.ExtraRootScopeDir, HostPath: engine})
						})
					})
				})
			})
			live.Each(named, func(root kongproto.ExtraRoot) [2]string { return [2]string{root.Alias, root.HostPath} }, func(key [2]string, _ func() kongproto.ExtraRoot) {
				kit.SettingsRule(p)
				kit.SettingsRow(p, key[0], key[1], func() {
					kit.SettingsButton("wt-extra-del-"+key[0], p, tx.ExplorerDelete()).OnClick(func() {
						w.saveExtraRoots(slices.DeleteFunc(slices.Clone(roots()), func(r kongproto.ExtraRoot) bool { return r.Alias == key[0] && r.HostPath == key[1] }))
					})
				})
			})
			ui.Show(func() bool { return len(roots()) == 0 }, func() {
				kit.SettingsRule(p)
				ui.Text(tx.ExtraRootsEmpty()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.Padding(9, 0))
			})
			kit.SettingsRule(p)
			ui.Row().Key("wt-extra-add-row").Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(8)).Children(func() {
				kit.SettingsTextField("wt-extra-alias", live.Field(func() *string { return &draft.ExtraAliasDraft }), tx.ExtraRootsAliasPlaceholder(), tx.ExtraRootsAliasPlaceholder(), 148)
				kit.SettingsTextField("wt-extra-path", live.Field(func() *string { return &draft.ExtraPathDraft }), tx.ExtraRootsPathPlaceholder(), tx.ExtraRootsPathPlaceholder(), 0).
					Style(style.Grow(1), style.MinWidth(0))
				kit.SettingsButton("wt-extra-add-btn", p, tx.ExtraRootsAddBtn()).OnClick(func() {
					name, folder := strings.TrimSpace(draft.ExtraAliasDraft), strings.TrimSpace(draft.ExtraPathDraft)
					if folder == "" {
						return
					}
					if name == "" {
						name = filepath.Base(filepath.Clean(folder))
					}
					draft.ExtraAliasDraft, draft.ExtraPathDraft = "", ""
					add(kongproto.ExtraRoot{Alias: name, Scope: kongproto.ExtraRootScopeDir, HostPath: folder})
				})
			})
		})
	})
}
