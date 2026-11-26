//go:build !ios && !android

package kongd

import (
	"fmt"
	"sort"
	"strings"
)

var orderedMethods = map[string]bool{
	"client.action": true,
	"client.key":    true,
	"state.patch":   true,
	"state.set":     true,
}

func builtinMethodDocs() []MethodDoc {
	return []MethodDoc{
		{Name: "server.status", Description: "Report server PID, instance_id, listeners, config generation, and caller identity."},
		{Name: "server.version", Description: "Report server version, control protocol, API revision range, and script runtime."},
		{Name: "server.whoami", Description: "Report caller Principal credentials and server responsible path."},
		{Name: "server.bootstrap", Description: "Fetch initial server status, shared state snapshot, and registered plugins in one call."},
		{Name: "server.stop", Description: "Stop the server cleanly (supports if_idle: true)."},
		{Name: "server.config_reload", Description: "Reload init.ts/init.js script and hot-reload moejs plugins."},
		{Name: "server.tailscale.enable", Description: "Enable Tailscale networking (tsnet or host tailscaled mode) for same-user local peers."},
		{Name: "server.tailscale.disable", Description: "Disable Tailscale networking for same-user local peers."},
		{Name: "server.tailscale.login", Description: "Start interactive Tailscale login and return the authentication URL."},
		{Name: "server.tailscale.logout", Description: "Sign out of Tailscale and disable remote serving."},
		{Name: "server.tailscale.rename", Description: "Update the preferred Tailscale node hostname."},
		{Name: "state.get", Description: "Read the server's current shared JSON state snapshot and revision."},
		{Name: "state.set", Description: "Replace the server's shared JSON state and broadcast state_changed.", Ordered: true},
		{Name: "state.patch", Description: "Patch keys on the server's shared JSON state and broadcast state_changed.", Ordered: true},
		{Name: "plugin.list", Description: "List all registered Go and moejs plugins and diagnostics."},
		{Name: "plugin.reload", Description: "Hot-reload moejs JS/TS plugins from <state_dir>/plugins."},
		{Name: "help.all", Description: "Return machine-readable API documentation for all built-in, Go, and moejs methods."},
		{Name: "client.list", Description: "List connected and grace-period clients on this server."},
		{Name: "client.inspect", Description: "Inspect one client's identity and capabilities."},
		{Name: "client.set_label", Description: "Update this client's human-readable label."},
		{Name: "client.set_script", Description: "Load sandboxed moejs JS/TS scripts and key bindings for this client."},
		{Name: "client.keymap", Description: "Return effective key bindings across builtin, server config, and client scripts."},
		{Name: "client.key", Description: "Dispatch a key press through client and server moejs keymaps.", Ordered: true},
		{Name: "client.action", Description: "Execute a server or moejs script action.", Ordered: true},
		{Name: "client.perform", Description: "Request a connected UI client to perform a client-side action (reverse RPC)."},
		{Name: "client.reply", Description: "Answer a client_perform_requested reverse RPC without waiting behind ordered methods."},
		{Name: "codex.status", Description: "Inspect shared Codex app-server health, account info, and available models."},
		{Name: "codex.binary.status", Description: "Inspect resolved Codex CLI executable, version, source, update status, and operation progress."},
		{Name: "codex.binary.configure", Description: "Configure Codex CLI resolution mode, custom binary path, release channel, and auto-update toggle."},
		{Name: "codex.binary.check_updates", Description: "Check for the latest available Codex CLI release."},
		{Name: "codex.binary.auto_check", Description: "Run a throttled automatic update check (and idle update if configured) for Codex CLI."},
		{Name: "codex.binary.install", Description: "Download, verify, and install the Kong-managed Codex CLI runtime."},
		{Name: "codex.binary.cancel", Description: "Cancel an in-flight Codex CLI installation or update operation."},
		{Name: "codex.binary.update", Description: "Update the active Codex CLI runtime (managed release or package manager)."},
		{Name: "codex.binary.uninstall", Description: "Remove the active Codex CLI installation, including detected Homebrew or package-manager installs, while keeping auth and sessions."},
		{Name: "antigravity.status", Description: "Inspect Antigravity ACP runtime health, auth configuration, sign-in flow state, account readiness, and models."},
		{Name: "antigravity.auth.configure", Description: "Configure Antigravity authentication method, API key, and Google Cloud project/location."},
		{Name: "antigravity.auth.login", Description: "Start an interactive Google Antigravity sign-in flow and return the authorization URL."},
		{Name: "antigravity.auth.callback", Description: "Forward a pasted loopback OAuth redirect URL to complete Antigravity sign-in on remote hosts."},
		{Name: "antigravity.auth.cancel", Description: "Cancel an in-flight interactive Antigravity sign-in flow."},
		{Name: "antigravity.auth.logout", Description: "Clear Antigravity credentials and stop any active Antigravity ACP runtime."},
		{Name: "antigravity.models.refresh", Description: "Refresh available Antigravity models and per-model thinking effort options via ACP."},
		{Name: "antigravity.session.list_external", Description: "List external Antigravity conversations matching tracked workspaces without importing them."},
		{Name: "antigravity.session.sync_external", Description: "Import external Antigravity conversations matching tracked workspaces (optionally filtered by thread_ids)."},
		{Name: "antigravity.binary.status", Description: "Inspect resolved Antigravity CLI (agy) executable, version, source, update status, and operation progress."},
		{Name: "antigravity.binary.configure", Description: "Configure Antigravity CLI resolution mode, custom binary path, release channel, and auto-update toggle."},
		{Name: "antigravity.binary.check_updates", Description: "Check Google's Antigravity CLI manifest or Homebrew for newer releases."},
		{Name: "antigravity.binary.auto_check", Description: "Run a throttled automatic update check (and idle update if configured) for Antigravity CLI."},
		{Name: "antigravity.binary.install", Description: "Adopt an installed agy CLI or download, verify, and install a single managed Antigravity CLI runtime."},
		{Name: "antigravity.binary.cancel", Description: "Cancel an in-flight Antigravity CLI installation or update operation."},
		{Name: "antigravity.binary.update", Description: "Update the single active Antigravity CLI runtime in place."},
		{Name: "antigravity.binary.uninstall", Description: "Remove the active Antigravity CLI installation while keeping credentials and sessions."},
		{Name: "claude.status", Description: "Inspect Claude Code CLI health, auth status, subscription/endpoint metadata, discovered models, and slash commands."},
		{Name: "claude.refresh", Description: "Run a zero-token local Claude Code CLI initialization probe to refresh auth, models, effort caps, and slash commands."},
		{Name: "claude.models.refresh", Description: "Force-refresh available Claude Code models and effort options via local CLI probe."},
		{Name: "claude.configure", Description: "Configure Claude Code integration settings such as custom CLAUDE_CONFIG_DIR and custom models."},
		{Name: "claude.auth.login", Description: "Start an interactive `claude auth login` flow and capture the browser authorization URL."},
		{Name: "claude.auth.cancel", Description: "Cancel an in-flight Claude Code sign-in flow."},
		{Name: "claude.auth.logout", Description: "Sign out of Claude Code and refresh status."},
		{Name: "claude.session.list_external", Description: "List external Claude Code CLI sessions matching tracked workspaces without importing them."},
		{Name: "claude.session.sync_external", Description: "Import external Claude Code CLI sessions matching tracked workspaces (optionally filtered by thread_ids)."},
		{Name: "cli.runtime.list", Description: "Inspect resolved status for all managed external CLI runtimes (claude, cursor, pi, opencode, grok, kimi)."},
		{Name: "cli.runtime.status", Description: "Inspect resolved status for one external CLI runtime driver."},
		{Name: "cli.runtime.models", Description: "Discover available models for an external coding-agent CLI runtime (cursor, pi, opencode, grok, kimi)."},
		{Name: "cli.runtime.configure", Description: "Configure custom binary path or shared auto-update policy for external CLI runtimes."},
		{Name: "cli.runtime.check_updates", Description: "Check upstream release channel or package manager for an external CLI runtime update."},
		{Name: "cli.runtime.auto_check", Description: "Run a throttled automatic update check (and idle update if configured) across installed external CLI runtimes."},
		{Name: "cli.runtime.install", Description: "Install an external CLI runtime using its official installer or package manager."},
		{Name: "cli.runtime.update", Description: "Update an installed external CLI runtime using its detected updater or package manager."},
		{Name: "cli.runtime.uninstall", Description: "Remove an installed external CLI runtime through its detected package manager or native installer layout while keeping credentials and sessions."},
		{Name: "cli.runtime.cancel", Description: "Cancel an in-flight install or update operation for an external CLI runtime."},
		{Name: "kong.cli.status", Description: "Inspect whether Kong's `kong` command-line tool is linked in ~/.local/bin and on PATH."},
		{Name: "kong.cli.install", Description: "Link Kong's `kong` command-line tool into ~/.local/bin without overwriting foreign binaries."},
		{Name: "kong.cli.uninstall", Description: "Remove Kong's `kong` command-line symlink from user bin directories."},
		{Name: "kong.cli.add_to_path", Description: "Append the installed `kong` folder to the user's shell startup PATH configuration."},
		{Name: "agent.experimental.status", Description: "Inspect active Codex experimental switches and negotiated runtime support."},
		{Name: "agent.experimental.configure", Description: "Persist and apply experimental Codex switches such as opt-in prompt suggestions."},
		{Name: "agent.archive_policy.status", Description: "Inspect automatic archive retention settings for settled sessions."},
		{Name: "agent.archive_policy.configure", Description: "Persist and apply automatic archive retention settings for settled sessions."},
		{Name: "agent.scheduled_tasks.list", Description: "List scheduled tasks and the server's local time zone."},
		{Name: "agent.scheduled_tasks.upsert", Description: "Create or update a scheduled task (fixed time, one-time, interval, or webhook)."},
		{Name: "agent.scheduled_tasks.set_enabled", Description: "Pause or resume a scheduled task."},
		{Name: "agent.scheduled_tasks.delete", Description: "Delete a scheduled task and its webhook history."},
		{Name: "agent.scheduled_tasks.run_now", Description: "Trigger a timed scheduled task immediately."},
		{Name: "agent.scheduled_tasks.rotate_webhook_token", Description: "Rotate the bearer token for a webhook scheduled task."},
		{Name: "agent.scheduled_tasks.webhook_deliveries.list", Description: "List recent webhook deliveries for a webhook scheduled task."},
		{Name: "agent.scheduled_tasks.webhook_deliveries.get", Description: "Inspect the redacted request and rendered prompt for one webhook delivery."},
		{Name: "agent.scheduled_tasks.webhook_deliveries.delete", Description: "Delete one, selected, or all webhook delivery records for a webhook scheduled task."},
		{Name: "agent.index.list", Description: "List active Codex workspace projects and sessions."},
		{Name: "agent.session.first_user_messages", Description: "Read the first user message for each requested session."},
		{Name: "agent.project.add", Description: "Register a project directory path in the persistent Codex workspace index."},
		{Name: "agent.project.pin", Description: "Pin or unpin an active Codex project."},
		{Name: "agent.project.scripts.set", Description: "Replace the configured project scripts for an active project."},
		{Name: "agent.project.remove", Description: "Archive a project and its child sessions from active views."},
		{Name: "agent.session.create", Description: "Create a new Codex session inside a registered project."},
		{Name: "agent.session.rename", Description: "Rename an active Codex session."},
		{Name: "agent.session.regenerate_title", Description: "Generate a new title for a Codex session from its conversation."},
		{Name: "agent.session.pin", Description: "Pin or unpin an active Codex session."},
		{Name: "agent.session.settle", Description: "Mark or clear a Codex session's settled state."},
		{Name: "agent.session.pin_move", Description: "Reorder a pinned Codex session up or down within the pinned section."},
		{Name: "agent.session.archive", Description: "Archive a Codex session and clear active subscriptions."},
		{Name: "agent.session.attach", Description: "Subscribe this connection to live events for a session and optionally hydrate turn history."},
		{Name: "agent.session.refresh", Description: "Force-fetch the latest turn history and session state while ensuring live event subscription."},
		{Name: "agent.session.older_turns", Description: "Load a transport-sized page of persisted turns older than a given turn."},
		{Name: "agent.session.turn_items", Description: "Load a transport-sized page of omitted steps inside a turn."},
		{Name: "agent.session.item_detail", Description: "Load a bounded byte slice of a persisted turn item's full payload."},
		{Name: "agent.session.detach", Description: "Unsubscribe this connection from session live events."},
		{Name: "agent.session.dismiss_warning", Description: "Dismiss a warning; stable configuration warnings stay dismissed across sessions and restarts."},
		{Name: "agent.turn.start", Description: "Start a multi-turn Codex prompt in the target session."},
		{Name: "agent.turn.interrupt", Description: "Interrupt an active turn in the target session."},
		{Name: "creation.status", Description: "Inspect Creation Mode slot, toolchain, build, and creation patch status."},
		{Name: "creation.open_session", Description: "Open the isolated creation Codex session (bootstraps local source when available)."},
		{Name: "creation.source.setup", Description: "Download, verify, and unpack or migrate the official Kong source workspace on demand."},
		{Name: "creation.toolchain.setup", Description: "Download and verify the portable Go + Zig + sysroot toolchain (and source archive if needed)."},
		{Name: "creation.build", Description: "Run Gates 0-2 verification and compile a pending creation slot."},
		{Name: "creation.feature.toggle", Description: "Enable or disable a FeaturePatch in the creation stack."},
		{Name: "creation.feature.export_patch", Description: "Export a sanitized upstream .patch and GateReceipt bundle."},
		{Name: "creation.migration.adapt", Description: "Generate an AI adaptation prompt and open the creation session for a conflicted patch."},
		{Name: "creation.version.save", Description: "Save a built or active creation slot as a named SavedVersion."},
		{Name: "creation.version.rename", Description: "Rename a saved creation version."},
		{Name: "creation.version.delete", Description: "Delete a saved creation version and its cached binaries."},
		{Name: "creation.version.checkout", Description: "Switch creation/repo cleanly to a SavedVersion or Factory baseline and open the customization session."},
		{Name: "creation.version.stage_activate", Description: "Stage a saved version for instant hot-swap or rebuild it against the current release."},
	}
}

func (s *Server) allMethodDocs() []MethodDoc {
	docs := builtinMethodDocs()
	s.mu.Lock()
	for name, entry := range s.goMethods {
		docs = append(docs, MethodDoc{
			Name:        name,
			Description: entry.description,
			Ordered:     entry.ordered,
		})
	}
	plugins := s.listPluginsLocked()
	s.mu.Unlock()

	for _, p := range plugins {
		for mName, desc := range p.Methods {
			docs = append(docs, MethodDoc{
				Name:        p.Name + "." + mName,
				Description: desc,
			})
		}
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Name < docs[j].Name })
	return docs
}

func (s *Server) buildHelpObject() map[string]any {
	s.mu.Lock()
	plugins := s.listPluginsLocked()
	s.mu.Unlock()
	return map[string]any{
		"protocol":            ControlProtocol,
		"api_min_revision":    MinAPIRevision,
		"api_server_revision": CurrentAPIRevision,
		"script_engine":       "github.com/MoeForge/moejs",
		"methods":             s.allMethodDocs(),
		"plugins":             plugins,
	}
}

func (s *Server) renderLLMsTxt() string {
	var b strings.Builder
	b.WriteString("# Kong Server API Reference\n\n")
	fmt.Fprintf(&b, "- Control WebSocket: `GET /api/control` (subprotocol `%s`, API revisions `%d..%d`)\n", ControlProtocol, MinAPIRevision, CurrentAPIRevision)
	b.WriteString("- Plugin & Scripting Runtime: Built-in Go + `github.com/MoeForge/moejs` (ES Modules & TypeScript)\n\n")

	b.WriteString("## Control Methods\n\n")
	for _, m := range s.allMethodDocs() {
		ord := ""
		if m.Ordered {
			ord = " *(ordered)*"
		}
		fmt.Fprintf(&b, "### `%s`%s\n\n%s\n\n", m.Name, ord, m.Description)
	}

	s.mu.Lock()
	plugins := s.listPluginsLocked()
	s.mu.Unlock()
	if len(plugins) > 0 {
		b.WriteString("## Registered Plugins\n\n")
		for _, p := range plugins {
			fmt.Fprintf(&b, "### `%s` (`%s`)\n\n%s\n\n", p.Name, p.Runtime, p.Description)
			for mName, desc := range p.Methods {
				fmt.Fprintf(&b, "- `%s.%s`: %s\n", p.Name, mName, desc)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
