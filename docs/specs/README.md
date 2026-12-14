# Kong Specifications

Product vision and confirmed scope: [PRODUCT.md](../../PRODUCT.md). Visual design: [DESIGN.md](../../DESIGN.md).

Each domain spec describes the code as it is: ownership, state boundaries, and invariants. When a change moves a boundary or breaks an invariant, update the spec in the same change. Each file's `Status` line says whether it is active or still a proposal.

## Domains

- [scheduling-and-sessions.md](scheduling-and-sessions.md): sessions across engines, side chats, schedulers, scheduled tasks, MCP and CLI capabilities
- [worktrees.md](worktrees.md): Git worktree creation, setup, handoff, and cleanup
- [resource-protection.md](resource-protection.md): per-session CPU and memory budgets, stall detection
- [creation-and-observability.md](creation-and-observability.md): Creation Mode and `kong inspect`
- [mesh-network.md](mesh-network.md): device links, request lanes, and network evidence
- [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md): remote desktop, Apple Screen Sharing, host permissions
- [mobile-experience.md](mobile-experience.md): iPhone and iPad experience
- [generative-ui.md](generative-ui.md): HTML cards an agent writes, shown inline in a sandboxed page

## Proposals

- [bots.md](bots.md): named, long-lived bots: design and implementation plan (permanent chat, quiet reports, engine-neutral memory, decisions from the user's habits, phone alerts through iCloud)
- [mcp-apps.md](mcp-apps.md): interactive MCP Apps under tool calls, on the generative UI card host
- [remote-attached-workspaces.md](remote-attached-workspaces.md): keep project code on the host machine while running agents on paired devices over an in-memory virtual mount and host-side execution
