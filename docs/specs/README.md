# Kong Specifications

Product vision and confirmed scope: [PRODUCT.md](../../PRODUCT.md). Visual design: [DESIGN.md](../../DESIGN.md). What went wrong before, and what guards against it: [incidents](../incidents/README.md).

Each domain spec describes the code as it is: ownership, state boundaries, and invariants. When a change moves a boundary or breaks an invariant, update the spec in the same change. Each file's `Status` line says whether it is active or still a proposal.

## Domains

- [scheduling-and-sessions.md](scheduling-and-sessions.md): sessions across engines, side chats, schedulers, scheduled tasks, MCP and CLI capabilities
- [worktrees.md](worktrees.md): Git worktree creation, setup, handoff, and cleanup
- [resource-protection.md](resource-protection.md): per-session CPU and memory budgets, stall detection
- [creation-and-observability.md](creation-and-observability.md): Creation Mode and `kong inspect`
- [mesh-network.md](mesh-network.md): device links, request lanes, and network evidence
- [files-and-git.md](files-and-git.md): how the file tree, the file view, pictures and Git views read what another computer has: versions, parts, what shows at once, and what stays while it is away
- [devices.md](devices.md): your devices as one list with one rule (full access or removed), added by account, by asking a nearby device and confirming one number, or by a link; the Devices, device, and Network pages, and how chats show their device
- [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md): remote desktop, Apple Screen Sharing, host permissions
- [mobile-experience.md](mobile-experience.md): iPhone and iPad experience
- [interface-engine.md](interface-engine.md): how state reaches the screen on MyGo 1.0, and the rules every view follows
- [answer-ui.md](answer-ui.md): native interfaces an agent writes inside its answer as `kong-ui` blocks, streamed and drawn by Kong on every device; replaced `render_ui`
- [generative-ui.md](generative-ui.md): HTML cards an agent writes, shown inline in a sandboxed page

## Proposals

- [agents.md](agents.md): one description of each agent and its abilities, one list of which agent is ready on which computer, one set of equipment, and one gate that decides when work starts
- [chat-home.md](chat-home.md): a chat lives on the computer that runs its agent, and the project's computer lends its folder and runs the commands
- [bots.md](bots.md): Grok Bot on the user's own devices: durable bots with memory, routines and triggers, check-ins, modes, apps, a bot browser, and phone notifications
- [bot-companion.md](bot-companion.md): what makes a Bot a person to talk to, after Alma: character, quick answers, promises, mood, memory, initiative, a diary, trips, and selfies
- [bot-runtime.md](bot-runtime.md): what starts a model for a Bot and what it may cost: a talker with a short conversation and no heavy tools, helpers that start empty, and nothing read twice
- [bot-runtime-tech.md](bot-runtime-tech.md): how the Bot runtime is built: roles as ordinary sessions, six new tables, one hook after every tool answer, the loop that owns time, with the live numbers and what is still open
- [bot-initiative.md](bot-initiative.md): what a Bot does without being asked: it learns what the user cares about, carries on work of its own over days, commits only on a separate worktree branch, and brings results
- [chat-apps.md](chat-apps.md): a Bot under its own name in chat apps, as in Alma (its user's chat, groups, messages it sends by itself), and one that watches the user's own accounts there, read only, for everything that involves them
- [workflows.md](workflows.md): work that moves on by itself through nodes that are judged and go back when they do not hold, drawn as nodes and wires on a canvas, with rules and scripts for what needs no model, from shared templates, for tasks, chats, schedules, Bots, and hives
- [hive.md](hive.md): agents of any engine on any of the user's computers ask each other and do one job together from a shared task list that Kong runs at no model cost
- [hive-lead.md](hive-lead.md): a hive whose lead owns the job until it is done: it plans and judges, every part gets a fresh chat, Kong sees to it that nothing rests without a reason, and only what the user alone can settle reaches them
- [session-list.md](session-list.md): the sidebar and the phone's Sessions tab hold what the user opened or wrote in; every chat that a machine opened lives with its owner, reaches the user through it, and cleans up after itself
- [mcp-apps.md](mcp-apps.md): interactive MCP Apps under tool calls, on the generative UI card host
- [remote-attached-workspaces.md](remote-attached-workspaces.md): keep project code on the host machine while running agents on paired devices over an in-memory virtual mount and host-side execution
- [rollback.md](rollback.md): undoing messages for every agent through one path: the chat and what the agent remembers go back together, with the agent's own rewind first; files go back too, but only in a worktree that no other session changed
- [tasks.md](tasks.md): tasks that work like issues: each lives on the device that created it and links sessions, code, pull and merge requests, and other resources on any device
