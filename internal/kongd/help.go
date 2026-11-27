//go:build !ios && !android

package kongd

import (
	"fmt"
	"sort"
	"strings"
)

func builtinMethodDocs() []MethodDoc {
	return []MethodDoc{
		{Name: "server.status", Description: "Report server PID, instance_id, listeners, config generation, and caller identity."},
		{Name: "server.version", Description: "Report server version, control protocol, and API revision range."},
		{Name: "server.whoami", Description: "Report caller Principal credentials and server responsible path."},
		{Name: "server.bootstrap", Description: "Fetch initial server status, agent index, extensions, and mesh state in one call."},
		{Name: "server.stop", Description: "Stop the server cleanly (supports if_idle: true)."},
		{Name: "server.config_reload", Description: "Bump server configuration generation and list active plugins."},
		{Name: "help.all", Description: "Return machine-readable API documentation for all built-in, Go, and extension methods."},
		{Name: "client.perform", Description: "Request a connected UI client to perform a client-side action (reverse RPC)."},
		{Name: "client.reply", Description: "Answer a client_perform_requested reverse RPC without waiting behind ordered methods."},
		{Name: "provider.status", Description: "Inspect unified provider health, authentication readiness, models, and driver-specific detail by driver slug."},
		{Name: "provider.refresh", Description: "Force-refresh provider readiness, authentication state, and model catalog by driver slug."},
		{Name: "provider.configure", Description: "Update provider-level configuration for a driver."},
		{Name: "provider.models.list", Description: "List or refresh available models for any registered provider driver."},
		{Name: "provider.skills.list", Description: "List skills visible to a provider driver and optional instance for a workspace directory."},
		{Name: "provider.runtime_mode_limits", Description: "Inspect supported permission modes and per-directory mode limits for a provider driver."},
		{Name: "provider.binary.list", Description: "List resolved binary status for all managed and external CLI runtimes."},
		{Name: "provider.binary.status", Description: "Inspect resolved CLI executable, version, source, update status, and operation progress for one driver."},
		{Name: "provider.binary.configure", Description: "Configure binary resolution mode, custom path, release channel, or shared auto-update policy for a driver."},
		{Name: "provider.binary.check_updates", Description: "Check upstream release channels or package managers for a driver binary update."},
		{Name: "provider.binary.auto_check", Description: "Run a throttled automatic update check for one driver or all drivers."},
		{Name: "provider.binary.install", Description: "Download, verify, or install a driver CLI runtime."},
		{Name: "provider.binary.update", Description: "Update an installed driver CLI runtime in place."},
		{Name: "provider.binary.cancel", Description: "Cancel an in-flight binary install or update operation for a driver."},
		{Name: "provider.binary.uninstall", Description: "Remove an installed driver CLI binary while keeping credentials and sessions."},
		{Name: "provider.auth.configure", Description: "Configure authentication settings (API key, OAuth mode, cloud project) for a driver."},
		{Name: "provider.auth.login", Description: "Start an interactive sign-in flow for a driver and optional account instance."},
		{Name: "provider.auth.callback", Description: "Submit an OAuth redirect callback URL to complete sign-in for a driver."},
		{Name: "provider.auth.cancel", Description: "Cancel an in-flight interactive sign-in flow for a driver."},
		{Name: "provider.auth.logout", Description: "Sign out a driver or account instance and clear cached credentials."},
		{Name: "provider.external_sessions.list", Description: "List external native CLI sessions matching tracked workspaces for a driver."},
		{Name: "provider.external_sessions.sync", Description: "Import external native CLI sessions matching tracked workspaces for a driver."},
		{Name: "provider.instances.upsert", Description: "Create or update an isolated provider account instance."},
		{Name: "provider.instances.remove", Description: "Remove an isolated provider account instance."},
		{Name: "provider.instances.select", Description: "Select the active provider account instance."},
		{Name: "provider.mcp.status", Description: "Inspect session-scoped MCP server status for a capable driver."},
		{Name: "provider.mcp.reconnect", Description: "Reconnect a session-scoped MCP server for a capable driver."},
		{Name: "provider.mcp.authenticate", Description: "Start OAuth authentication for a session-scoped MCP server."},
		{Name: "provider.mcp.oauth_callback", Description: "Submit an OAuth callback URL for a session-scoped MCP server."},
		{Name: "provider.task.stop", Description: "Stop a background task spawned by a session."},
		{Name: "provider.permissions.list", Description: "List effective session permission rules for a capable driver."},
		{Name: "provider.text.generate", Description: "Run stateless one-shot text generation through a capable driver."},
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
		{Name: "agent.index.archived.list", Description: "List archived agent sessions on demand."},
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
		{Name: "agent.session.unread", Description: "Mark or clear an active session's unread state."},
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
		"methods":             s.allMethodDocs(),
		"plugins":             plugins,
	}
}

func (s *Server) renderLLMsTxt() string {
	var b strings.Builder
	b.WriteString("# Kong Server API Reference\n\n")
	fmt.Fprintf(&b, "- Control WebSocket: `GET /api/control` (subprotocol `%s`, API revisions `%d..%d`)\n", ControlProtocol, MinAPIRevision, CurrentAPIRevision)
	b.WriteString("- Extension Runtime: Built-in Go + Process-Level Extension Bundles\n\n")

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
