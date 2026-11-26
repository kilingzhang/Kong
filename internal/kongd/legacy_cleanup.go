//go:build !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"strings"
)

// pruneObsoletePreSQLiteFiles removes leftover pre-SQLite JSON state files,
// legacy session directories, and temporary migration backups once kong.db
// holds the authoritative node identity and state.
func (s *Server) pruneObsoletePreSQLiteFiles() {
	if s == nil || s.db == nil {
		return
	}
	idRow, hasID, err := s.db.GetNodeIdentity()
	if err != nil || !hasID || strings.TrimSpace(idRow.HostID) == "" {
		return
	}

	stateDir := strings.TrimSpace(s.cfg.StateDir)
	if stateDir != "" {
		for _, name := range []string{
			"preferences.json",
			"codex_store.json",
			"codex_experimental.json",
			"remotehost.json",
			"remotehost-workspace.json",
			"worktree_settings.json",
			"agent_archive_policy.json",
			"agent_experimental.json",
			"antigravity_auth_config.json",
			"antigravity_binary_config.json",
			"antigravity_models_cache.json",
			"claude-config.json",
			"model-manifest.json",
			"codex_binary_config.json",
			"codex_models_cache.json",
			"ext_models_cache.json",
			"external-clis.json",
			"remote_hosts_cache.json",
			"settings.json",
			"updater.json",
			"host_id",
			"farm.json",
			"hostcap.json",
			"feedback-dispatch.json",
			"icloud-registry.json",
			"icloud-mesh-token.json",
			"icloud-mesh-identity",
		} {
			_ = os.Remove(filepath.Join(stateDir, name))
		}

		// Remove migrated table files once kong.db has loaded or replaced them.
		if st, sErr := s.db.LoadAgentStore(); sErr == nil && (len(st.Projects) > 0 || len(st.Sessions) > 0 || st.Meta.Revision > 0) {
			_ = os.Remove(filepath.Join(stateDir, "agent_store.json"))
			for _, dirName := range []string{"antigravity_sessions", "claude_sessions", "acp_sessions", "scheduler_events"} {
				_ = os.RemoveAll(filepath.Join(stateDir, dirName))
			}
		}
		if peers, pErr := s.db.ListPeerNodes(); pErr == nil && len(peers) > 0 {
			_ = os.Remove(filepath.Join(stateDir, "hosts.json"))
		}
		if tasks, _, tErr := s.db.LoadScheduledTasksState(); tErr == nil && len(tasks) > 0 {
			_ = os.Remove(filepath.Join(stateDir, "scheduled_tasks.json"))
		}
		_ = os.Remove(filepath.Join(stateDir, "worktrees", "leases.json"))
		_ = os.RemoveAll(filepath.Join(stateDir, "extensions-data", "overlays"))

		if entries, rErr := os.ReadDir(stateDir); rErr == nil {
			for _, ent := range entries {
				if strings.HasPrefix(ent.Name(), "kong.db.pre-migrate.") {
					_ = os.Remove(filepath.Join(stateDir, ent.Name()))
				}
			}
		}
	}

	serverDir := strings.TrimSpace(s.cfg.ServerDir())
	if serverDir != "" {
		for _, name := range []string{
			"mesh_profile.json",
			"node_config.json",
			"node_secrets.json",
			"workspace_layout.json",
			"resource_protection.json",
			"state.json",
			"settings.json",
			"schema_v2.migrated",
		} {
			_ = os.Remove(filepath.Join(serverDir, name))
		}
		if strings.TrimSpace(idRow.IrohSecretHex) != "" {
			_ = os.Remove(filepath.Join(serverDir, "iroh-secret.key"))
		}
		if strings.TrimSpace(idRow.TLSCertPEM) != "" && strings.TrimSpace(idRow.TLSKeyPEM) != "" {
			_ = os.Remove(filepath.Join(serverDir, "mesh-tls.crt"))
			_ = os.Remove(filepath.Join(serverDir, "mesh-tls.key"))
		}
		if paired, pErr := s.db.ListPairedDevices(); pErr == nil && len(paired) > 0 {
			_ = os.Remove(filepath.Join(serverDir, "paired-clients.json"))
		}
	}
}
