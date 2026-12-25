# Agents: One Description, One Readiness List, One Way to Start Work

- **Status**: Proposal (2026-12-25), not approved, nothing built. Section 9 lists what the user has to decide.
- **Domain**: How Kong describes each agent, knows what it can do and whether it is ready, equips it, and decides when and where its work runs.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) problems 2 (manual orchestration) and 5 (fragmented devices and models).
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md), [hive.md](hive.md), [bots.md](bots.md), [tasks.md](tasks.md), [chat-home.md](chat-home.md), [resource-protection.md](resource-protection.md)

An **agent** here is a program such as Codex or Claude. In code it is an engine.

## 1. What is there today

Already unified, and kept: one driver contract (`ProviderDriver`, `ProviderSession`), one tool gateway (`ctrlmcp.Gateway`), one chat that can change agents, one queue per chat, and one inbox for system events (`PendingSystemEvents`).

Read in the code on 2026-12-25:

| Finding | Evidence |
| --- | --- |
| What an agent can do is written by hand, apart from the driver that does it | `DefaultCapabilitiesForEngine` in `internal/agentproto/capabilities.go`; the Codex, Claude, and Pi drivers return that table |
| Four of its flags are read by no production code | `SupportsNativeFork`, `SupportsTurnRollback`, `SupportsBackgroundTasks`, `SupportsExternalHistoryImport` |
| At least one flag is wrong, with an effect | Pi takes a message into a running turn (`pi/driver.go`, `SteerTurn`), but its flag says no, so `sendInternalSteer` drops what a scheduler tells a running Pi turn |
| An unknown agent counts as Codex | `NormalizeEngine` falls back to `EngineCodex`, with all of its abilities |
| Facts about one agent are spread out | More than 40 files outside the drivers name a specific agent: labels, icons, models, sign-in, history, titles |
| **Let Kong pick** does not look at the agent | `selectTaskDevice` checks hardware, labels, memory, disk, folder access, and running turns; not whether the agent is installed, signed in, or at its limit |
| Nothing limits how many turns run on one computer | `EnqueueTurn` looks only at its own chat and that chat's resource pause |
| Going on after a usage limit works for two agents | `eligibleForUsageLimitRecovery` accepts Claude and Codex only |
| Work starts from many places, each with its own waiting | Scheduled tasks, routines, asks, Goal, Orchestrator, hives, usage limit recovery |

## 2. Principles

1. **One fact, one owner.** A driver states what its agent is and can do. Nobody else keeps a list.
2. **Ability is shown, not claimed.** What Kong offers follows from what the driver implements and what the installed version reports.
3. **The user comes first.** A message the user sends never waits for automatic work.
4. **Work that waits says why, and until when.**
5. **No silent swap.** Kong never changes the agent, account, or model on its own unless the user allowed it for that work.
6. **No model decides scheduling.** Kong's own code does, at no model cost.
7. **Each computer decides for itself.** There is no central scheduler that has to be online.

## 3. One description of each agent

`AgentDescriptor` is supplied by the driver and registered once. It holds:

- **Identity**: ID, accepted aliases, name, icon.
- **Program**: how it is found, installed, updated, and removed.
- **Account**: how sign-in is checked and started, and whether several accounts are possible.
- **Limits**: how remaining use and the reset time are read, or that they cannot be.
- **History**: where its chats are stored and whether outside chats can be imported.
- **Equipment**: how it takes instructions, skills, tool servers, hooks, and permission modes (section 6).
- **Abilities**: section 4.

The ACP driver supplies one descriptor per profile (Cursor, Kimi, Grok, OpenCode). Apps get descriptors from the computer that runs the agent, so an app shows an agent it was not built with. An unknown agent is an error that names it, never Codex.

`archlint` refuses agent names outside the drivers, the registration, and tests.

## 4. Abilities

Each ability has one of three levels:

| Level | Meaning | Example |
| --- | --- | --- |
| `native` | The agent does it | Codex forks its own thread |
| `kong` | Kong does it for the agent, with the same result for the user | A fork that starts from a digest of the chat |
| `none` | Not possible; the control is not shown, and a tool call is refused with the reason | |

- The level comes from the interfaces the driver implements. The installed version or the live session may lower it, never raise it.
- Everybody asks through one call: the interface, the schedulers, and the agents' tools.
- The compliance suite runs every ability that a driver states as `native` or `kong` against its recorded or fake agent. A stated ability that fails, or a working one that is not stated, fails the test.

## 5. One readiness list

An entry is **an agent, with an account, on a computer**, which is what a hive member already is ([hive.md](hive.md), group 12). Each computer keeps its own entries and sends changes to the user's other devices:

- installed, and which version;
- signed in, or signed out, or not known;
- use left and when it resets, or not known;
- models and effort levels;
- turns running and waiting.

It answers one question, "can this run now, and if not, why and until when?", for the model picker, **Let Kong pick**, hives, scheduled tasks, Bots, and the agents' tools. A value that is not known is shown as not known and does not rule the entry out.

## 6. One set of equipment

The user sets up skills, instructions, tool servers, and hooks once. Each driver turns that set into what its agent understands when a chat opens.

- **Skills and rules** come from the shared `.agents` folders and the project, as today.
- **Tool servers** the user adds in Kong reach every agent that can use them.
- **What an agent cannot take** is listed for that agent, for example "Hooks: not used by Pi". Nothing is left out in silence.
- **Kong does not write the shared set into an agent's own settings.** The agent's own settings stay valid and are shown as its own.
- **A permission "for this session" stays with Kong**, which answers the agent once each time. Agents may store "always" for a whole project or forever.

## 7. One way to start work

Every start goes through one gate on the computer that runs the chat. What asks for work keeps its own rules: when a schedule is due, who takes a hive's task, whether a goal is reached. The gate decides only whether it starts now.

**A request** says who asks and for whom, the chat or the new chat, the agent (a given one, or any from a list the user allowed), the computer (a given one, or let Kong pick), and the latest useful start.

**The answer** is `started`, `waiting` with a reason and a time where one is known, or `refused` with a reason.

**Reasons to wait**: the chat is busy, the computer is full, the computer is short of memory, the agent is at its limit, it is signed out, the computer is away, the folder is away, or the user paused it.

**Order**:

1. The user's own messages. They take no place and never wait for one.
2. Work the user is waiting for: answers to asks, and hives and goals started from an open chat.
3. Scheduled tasks and routines.
4. Check-ins and other work Kong starts by itself.

Within a rank the oldest goes first. A request that has waited an hour moves up one rank, but never to the first.

- **Places**: a computer has a number of places for automatic turns (section 9). A turn gives its place back when it ends. An agent that asks another one ends its turn and is woken by the answer, so it holds no place while it waits and two cannot block each other. Subagents an agent starts inside its own turn are not counted.
- **Memory**: when the system reports pressure, no new automatic turn starts. Running ones go on.
- **Limits**: a turn that hits a limit becomes a waiting request with the reset time, for every agent whose reset time can be read. Without one, the user is asked.
- **Let Kong pick** first drops the computers where the readiness list says the agent cannot run, then applies today's rules.
- **Restart**: waiting requests are stored. Each has an ID, so none starts twice.
- **One record per run**: who asked, what for, agent, account, computer, when it waited and why, start, end, result, and use. Task history, routine history, and usage read from it.

The user sees one list of what runs and what waits, on all computers, and can start, stop, or pause each. Agents get the same through their tools, except that they cannot move their work ahead of the user's. How it looks is agreed from real renders first.

## 8. What goes away

- `DefaultCapabilitiesForEngine`, the four flags nobody reads, and the fallback to Codex.
- Lists and switches by agent name in the settings, chat, title, history, and limit code.
- The separate usage limit recovery worker, and the private waiting of scheduled tasks and routines. Their schedules stay.

**Not part of this**: merging Goal, Orchestrator, hives, and Bots into one feature; they differ in who decides what comes next. Also not: team types, ranks, or a model that routes work.

## 9. To be decided by the user

| Question | Recommendation |
| --- | --- |
| May Kong go on with another agent when one is at its limit? | Wait by default and offer the change. The user can allow a list of agents for a scheduled task, a hive, or a goal |
| How many automatic turns may run on one computer? | 4, changeable per computer. The number is a starting guess and is to be checked against real use |
| May equipment be switched off for a single agent? | Yes, one switch per item and agent; everything is on by default |

## 10. Review groups

| Group | Sections | Accepted when |
| --- | --- | --- |
| 1. Descriptions and abilities | 3, 4 | No agent name outside the drivers; the ability test covers every driver; a scheduler's note reaches a running Pi turn |
| 2. Readiness | 5 | **Let Kong pick** never chooses a computer where the agent is known to be missing, signed out, or at its limit |
| 3. The gate | 7 | Every automatic start has a run record; the user's message starts at once while all places are taken; a restart loses and repeats nothing |
| 4. Equipment | 6 | One skill and one tool server, added once, work in every agent that states them |
| 5. The list of runs, and the tools for agents | 7 | Agreed as renders, then checked on the Mac and the iPhone |

Group 2 needs 1, group 3 needs 2, and group 5 needs 3. Group 4 needs only 1. Each group replaces the old code in the same change.
