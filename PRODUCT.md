# Kong Product Document

> The product name is unified as **Kong** (Chinese: **空**).
> This document records only discussed and confirmed content, updated incrementally; do not add new sections or expand scope without explicit confirmation.

## 1. Product Vision

Let **Kong** manage your entire AI production workflow so your attention stays truly free.

Instead of babysitting a dozen terminal windows, context-switching constantly, and clicking confirmations one by one, you face one quiet, always-on **Kong**:

- You state the goal clearly; Kong breaks it down, delegates the work to the best-suited machines and models on hand, and drives it forward autonomously.
- In the background, it advances tasks continuously or on a cadence, follows rules with full auditability, runs self-checks that produce real evidence, and keeps global status up to date.
- Whenever you check back—whether glancing mid-day or returning the next morning—the latest progress and pending decisions are already laid out in front of you without waiting for an on-demand summary; you only handle the calls that genuinely require your judgment.
- Whenever you want to dive into something yourself, you can jump straight into any machine's single-session workbench in one second and take over directly.

The current workbench is laying the foundation for this end state.

## 2. Core Scenarios

1. **At your desk, driving multiple parallel tracks**
   Advance multiple tasks across repositories, machines, and engines simultaneously. Glance at the live-updated global progress or drop a new thought to Kong without opening a dozen individual sessions to assign work one by one. Tasks run on the device that holds their project by default. You can choose another device you own or ask Kong to pick one by hardware, available resources, and custom labels. For example, a build can request a Mac labeled `ios-build` with enough free memory.
2. **Away from desk and checking in anytime (meetings, commuting, off work, sleeping)**
   Tasks keep moving while you are away, with background workers digesting each output and refreshing the latest status. Open Kong on your phone/iPad on the go, or sit back down at your desk to see current progress and the decision queue immediately—no waiting for ad-hoc summaries.
3. **Diving into a single task on demand**
   For core architecture, tricky bugs, or UI polish, drill from the global view into the specific session (including remote terminal, Diff, and shared desktop), steer or switch models directly, and hand it back to Kong once things are on track.
4. **Cross-engine collaboration and long-term personal customization**
   Models from different providers hand off, run in parallel, and cross-verify each other; the client stays native, lightweight, resident without distraction, and continuously customizable to your workflow. Creation Mode is off by default. Its instructions apply only in dedicated chats after you enable it on the Mac, and its projects and chats stay hidden until then.

## 3. Core Problems to Solve

1. **Losing the big picture across many sessions**
   Once a dozen AI sessions are open, it is hard to tell who is working on which requirement, how far along each one is, who is stuck, and who is waiting on you.
2. **Heavy manual orchestration overhead**
   Splitting tasks, creating `git worktree`s, picking machines and engines, syncing context, and matching scattered sessions to requirements/branches/PRs all fall on manual effort.
3. **Work stalls when you step away, and catching up takes effort**
   When no one is watching, sessions either stall or drift with unaccountable changes; when you return, you either piece together dozens of screens of chat history or wait for a tool to generate a catch-up summary from scratch.
4. **"Done" relies on the model's word alone**
   Without verification evidence backed by real checks and independent review, the human still has to re-verify everything from top to bottom.
5. **Fragmented interfaces, devices, and models**
   Closing a window drops context; vendor CLIs operate in silos and cannot switch smoothly when hitting rate limits or stalls; coordinating across multiple Macs and mobile devices is disjointed.
6. **Tools themselves are heavy and noisy**
   High background resource usage and constant pop-up notifications interrupt focus—turning the tool itself into another attention tax.
