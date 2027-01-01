# Workflows (work that moves on by itself along a drawn path, and goes back when a node does not hold)

- **Status**: Being built since 2026-12-26, when the user said to build it. All eight groups of section 15 are built. Groups 1 and 2 are the rules, and the engine with the `flow` tool and the calls of the app. Group 3 is built: rules and scripts with their grants, their recorded calls, their trials, and their place in a node's panel. Of group 4 the Workflow side is built for looking at a Workflow, starting it, following and steering a run, and changing a Workflow on its canvas, on the desktop and on the phone. Group 5 is built: the user's own nodes, the versions of a Workflow, a run kept as one, fitting (what a run changed against its Workflow is listed with who did it and why, put back with a press, and taken into the Workflow with "From now on"), a project's own version of a Workflow, and learning (what three runs changed in the same way is offered to the Workflow, and a no is remembered). Group 6 is built: a task is handed to a Workflow from its page, shows the run, and takes its answers; a chat hands its work over from its message box, shows the run as a line over it, and is told when the run needs the user or is over. Group 7 is built: scheduled tasks, Bots, and their routines can start a Workflow, a hive can do a node, a run can wait for something to happen, and every run shows what it used. Group 8 is built: a run, the chat or Bot it belongs to, its Workflow, and the sessions of its nodes can each be on another of the user's computers, and nodes side by side that change files work in copies. Section 18 says what is built, what is not, and the rules that were settled while building. The user gave the direction and decided the points of section 14.1. Section 15.2 is what is proposed here; it is built as proposed and stays the user's to change. After seeing the list version of the Workflow side the user asked for a canvas of nodes and wires; sections 3 and 4.6 are redone for it. The user then allowed a script engine (moejs) to be brought in and asked what it makes possible; section 3.6 is the proposal for that, and the other sections are changed to fit. The user used the first build on 2026-12-27: the canvas is right, and the list, starting a run, the menu, and how a Workflow goes together with the projects were not. Sections 4.2, 4.6, 4.7, and 7 are redone for a second version. It was drawn as six real renders, which the user approved for building on 2026-12-28, and it is built.
- **Domain**: A layer of its own that knows where a piece of work stands, judges whether a node holds, and decides what comes next and who does it. Tasks, chats, scheduled tasks, Bots, and hives all use it.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) problem 2 (manual orchestration) and section 1 ("drives it forward autonomously").
- **Replaces**: in [tasks.md](tasks.md) the sentence of 2.4 that Kong never moves a stage and the first point of 13, in the change that connects runs to tasks (group 6); until then tasks.md stands as it is.
- **Related Specs**: [tasks.md](tasks.md), [hive.md](hive.md), [scheduling-and-sessions.md](scheduling-and-sessions.md), [bot-runtime.md](bot-runtime.md), [agents.md](agents.md), [chat-home.md](chat-home.md), [worktrees.md](worktrees.md), [answer-ui.md](answer-ui.md)

In the app it is called **Workflow**, in Chinese too. This document says flow for short. What earlier drafts called a node is a **node** (节点): the word of the canvas.

## 1. Principles

1. **A flow is a loop with a goal.** Each node is judged. When it holds, the flow goes on. When it does not, the flow goes back to the node that can put it right, with the reason, as often as it takes.
2. **Kong moves it, agents do the work.** Which node is next, whether facts hold, and who is started are decided by Kong's own code, at no model cost. A rule or a script is such code, written for one Workflow (3.6).
3. **Whoever did a node does not judge it.** Facts are judged by Kong, understanding by a session that did not do the work, and taste and consequences by the user.
4. **How "done" is proven is agreed before the work begins.** Without that a loop has nothing to judge.
5. **No limit on rounds.** A flow stops for lack of progress, never for having run long.
6. **One shape for all work.** Nothing in the engine knows what code, a mail, or a report is. That is in the templates.
7. **Abilities are built in; words only guide** ([bot-runtime.md](bot-runtime.md) 2.1). Going back, waiting, judging, and asking are mechanisms. No instruction explains them to an agent.
8. **It starts only on somebody's word**: the user presses or says so, or set up the schedule or Bot that starts it. Kong never picks work by itself.
9. **What is drawn is what runs.** The nodes and wires on the canvas are the flow itself, not a picture of it.

## 2. The parts

| Part | Answers | Example |
| --- | --- | --- |
| **Task**, schedule, Bot, chat | What is wanted? | "The phone app closes after signing in" |
| **Flow** | How does it get there, and where is it now? | At Check, third round |
| **Template** | What do such flows have in common? | Development |
| **Session**, hive | Who does this node? | Codex on dev-remote |

- **Template**: a named drawing of nodes and wires, shared by many flows.
- **Flow**: one run. It starts as a copy of a template, is fitted to its work, and keeps its own nodes, state, and history. It belongs to exactly one **owner**: a task, a chat, a run of a schedule, or a Bot's piece of work.
- **Node**: one place on the way: a piece of work, a judgement, a wait, a parting of ways (section 3).
- **Wire**: leads from an exit of a node to the node that comes next, or back to an earlier one (3.5).
- **Round**: one pass through a node. Going back starts the next round of every node it goes through again.
- **Finding**: one thing that does not hold: a failed check, a remark of the reviewer, a word of the user, an item not done.

## 3. A node

### 3.1 Kinds

| Kind | Does | Exits |
| --- | --- | --- |
| **Start** | Says what the flow is given: a task, a message, the run of a schedule, a Bot's piece of work | One |
| **Agent** | A session does a piece of work (3.3) | Done; cannot be done this way |
| **Check** | Kong judges facts (3.4) | Holds; does not |
| **Review** | A session that did not do the work judges it | Holds; findings |
| **Ask me** | The user decides | Yes; change it; or answers the user names |
| **Wait** | Stands until a fact is true: a time, a merge, a message | It came |
| **Branch** | A fact, a rule, or a question to an agent, picks one way | One for each answer |
| **Join** | Waits for every way that leads into it | All hold; one did not |
| **Each** | Does the nodes inside it once for every entry of a list, one after another or side by side | Done; one did not |
| **Workflow** | Runs another Workflow as one node | Finished; not finished |
| **Script** | Kong runs a script: it works something out, uses what its node was granted, and may start sessions (3.6) | Done; did not hold; or the exits the script names |
| **End** | The flow is over. A Workflow may have several, each with a name | None |

Two things lie on the canvas and change nothing in a run: a **note**, and a **stage**, an area that says which stage of the task the nodes inside it count for. When a flow enters the area, the task's stage follows.

**Nodes of the user's own.** A Script node can be kept under a name, with a mark, a few fields, and its exits. It then stands in the menu of kinds beside those that come with Kong (3.6).

### 3.2 What it says

| Field | Meaning | Left out |
| --- | --- | --- |
| **Name** | What the user reads | Not possible |
| **Work** | What to do, and who does it (3.3) | The node only judges, waits, or parts the ways |
| **Holds when** | One or more conditions; all have to hold (3.4) | It holds when its worker says it is done |
| **Needed when** | A fact or a rule that has to be true, such as "files of the interface changed" | Always |

An Agent node may carry conditions too. Then it has the exits of a check. A node whose **Needed when** is not true is passed, and the flow says why; a way that depends on more than that is a Branch.

### 3.3 Who works

- **A session of its own** for each node, an ordinary one the user can open, read, and talk to. It starts empty, with only what section 5 gives it.
- **The same as in an earlier node**: Merge goes on in the session that built it, because it knows the work.
- **A hive**: chosen for the node, or opened by the session itself when the work is too large for it. The node's session leads it, and the others are named beside it, each with an agent of its own or as one more of the lead's. The node holds when the hive has finished and its conditions hold.
  - Its members work in copies of their own that begin with all the run has so far, and what they finished comes into the run's folder before Kong judges the node.
  - Every round of the node is a hive of its own, led by the same session, with the same members where they still fit, so they know the work.
  - Pausing, going on, going elsewhere, and ending the run do the same to its hive.
  - **They have names from the start**, and the characters that go with them (`FlowWorker.Team`): the same ones in the drawing, in every run, and in the hive that does the node. Somebody else leaving changes nobody's name.
  - **Any of them can lead.** "Let X lead" on their card swaps the two, and everybody stays the agent they were. It is not offered where the lead goes on in the chat of an earlier node, since only that chat knows the work.
- **In the panel of a node, "Who does it" is the row of a hive** ([DESIGN.md](../../DESIGN.md) 5.1): one line per agent, `+` for one more, and a press for the card with the agent, model, effort, and computer. An agent that does a node alone has the logo of its engine; several are characters.
- **Agent and computer** come from the node, else from the flow, else from the project's last choice. Each node can name its own, so one flow can build on one computer and try the result on three others. A list of agents may be given, which also says what Kong may change to (6.2, 8.4).

### 3.4 Conditions

**Facts**, judged by Kong at no cost:

| Fact | Holds when |
| --- | --- |
| A command | Kong runs it in the flow's folder, on the computer that has it, and it ends well |
| The items | Every item of the task or of the plan is ticked |
| A request | The checks of its pull or merge request are green, it is approved, or it is merged |
| Files | One exists, or was changed, or was not touched |
| Time | It is due, or something has stayed the same for so long |
| Something happened | A session finished, failed, or waits; a computer came or went; a call came to the run's own address; a page, or what one of the user's apps answers, changed or shows something. These are the senses Bots have ([bot-runtime.md](bot-runtime.md) 6.3), judged without a model |
| A rule | An expression over what earlier nodes left and what the flow knows (the files that changed, the findings, the round) gives true (3.6) |

**Another session**: it looks at the result and says whether it holds, with a list of findings if not (6.3).

**The user**: they agree, or say what is to change. There is no deadline, and nothing counts as a yes but a yes.

Check and Wait nodes have conditions and no work. That is how a flow waits for a build, a merge, a reply, or Monday morning, without a model.

### 3.5 Wires

- **A wire leads from an exit of a node to another node.** A node may have several wires leading in.
- **A wire to an earlier node is a way back.** It carries the findings. This is the loop of principle 1, and the user draws it like any other wire.
- **Several wires from one exit run side by side**, such as a try on the Mac, one on Windows, and one on the iPhone. A Join waits for all of them.
- **A Join collects.** When judges run side by side, their findings travel on to the Join, and it leaves by "one did not" with all of them. So one round brings every finding, as in 6.1.
- **Ways side by side that only read** (checks, reviews, tries on other computers) share the flow's folder. **An Agent node that changes files while another node may do the same works in a copy** on a branch of its own. When its session says that it is done, Kong merges the copy into the flow's folder and then judges the node there. So a judge, and every node that follows, stands on whole work of the ways beside it and never on half of it.
  - What does not merge goes back to the session that made it, with the names of the files. Left as it was, it waits for the user.
  - A next round goes on in the same copy, brought up to what the flow has by then.
  - A node that reaches others, one that a hive does, a judge, and a Script node get no copy, and neither does anything in a flow without a worktree of its own.
- **An exit without a wire has a default.** "Holds" ends the flow there. "Does not" goes back to the nearest Agent node on the way it came. A flow of a few nodes therefore needs no ways back drawn.
- **Kong checks the drawing while it is drawn**: every node can be reached from Start, a loop has a judge in it (a check, a review, the user, or a Branch on a fact), a Join has more than one way in. What does not add up is marked on its node, and a Workflow with marks cannot be started.
- **Wires carry order, not values.** What a node gives the next one is put together by Kong (section 5). A node, a rule, or a script that needs one result of an earlier node names it; no wire is drawn for it.

### 3.6 Rules and scripts

Kong has a script engine in it: moejs, a JavaScript engine in pure Go that already draws the blocks in answers ([answer-ui.md](answer-ui.md)). A Workflow uses it in four places. In all of them the user's words come first, an agent writes the code from them, and the code stands folded under the words.

| Place | What it is | Instead of |
| --- | --- | --- |
| **A rule** | An expression that reads and answers: needed or not, which way of a Branch, the list of an Each, whether something held | A model asked each time, or a command written for it |
| **A Script node** | A script that does a piece of work without a model: works out a version number, takes a result apart, calls an address, fills in a file | A session started for a few lines of glue |
| **A script that starts sessions** | The same node, calling for agents: one for every device that is online, again until something holds, several side by side | A drawing that needs a node for each case, known beforehand |
| **A node of the user's own** | A Script node kept under a name, with fields, for every Workflow | A release of Kong for each new kind |

- **The canvas stays the whole flow.** A script is inside a node. What it did shows under that node as steps, each session it started among them, opened like any other. There is no Workflow written wholly as a script: one Script node on a canvas does the same, and a flow keeps one form (12).
- **Words first.** Every rule and script stands under the sentence it was written from. Changing the sentence has it written anew, by itself, and a rule is tried at once on what happened. The code can be read and changed by hand, and nobody has to.
- **A rule says which files it means.** Under a rule that tells files apart stands how many files of the project it looks at and where they are, or that the project has none like that. Vague words, "the network code", are settled there, before a run goes by them.
- **A rule can be tried on what happened.** Beside a rule Kong shows how it would have decided in the last runs, from their records. A Script node has a trial run in the flow's folder that shows what it leaves.
- **What needs judgement stays with a judge.** A rule decides facts. "Is the plan clear enough" is asked of a session or of the user, and the node says which of the three decides. Words that no code can tell are not made into code: Kong says why under them, takes out the code that stood there, and a press puts a review or a script in the place of the node, with its wires.
- **What a script may use is granted to its node** and shown as a short list: commands (which), files (in the flow's folder), addresses (which), the task, sessions (on which computers), a message to the user. Without a grant there is none of it: no network, no file, no timer, no code made from a string. What cannot be undone asks the user as everywhere (6.4), below the script, so no script can leave that out.
- **A script is given `kong`**, typed, with what an agent's Kong tools have: `run`, `files`, `fetch`, `task`, `agent`, `ask`, `tell`, `devices`, `wait`. What the user can do in a flow by hand, a script can do.
- **Every call to `kong` is recorded with what came back.** After a restart the script runs again from its top and is handed the recorded answers, so it stands where it stood and nothing is done twice (8.3).
- **A budget for the silence, none for the whole.** A script may wait for a session for hours. What it computes between two waits has a budget, and so has its memory; a script past either is stopped, and its node counts as not held, with the reason.
- **A node of the user's own is said.** One sentence writes all of it, and another changes it; what was written stands folded under the sentence. It has a name, a mark, a few fields (drawn with the components of answer blocks, so they look the same on every device), its script, its grants, and its exits. It is kept where the user's Workflows are and goes with a Workflow to their other computers, where it shows its grants before its first run.

Measured on 2026-12-26 with moejs `v0.2.0-alpha.4` on a busy Mac, three runs (the probe is kept outside the repository):

| | |
| --- | --: |
| A rule, each time | 0.1 to 0.4 µs; 1 to 3 µs in a fresh sandbox |
| A flow of 14 steps written as a script (TypeScript, a loop, two sessions side by side), compiled | under 1 ms |
| The same, stopped four times as by a crash | every step ran once, and the result was the same |
| Running it again over its 14 recorded steps | 0.02 to 0.09 ms |
| 200 scripts waiting for a session | 8 KB each |
| An endless loop, with a budget of 20 ms | stopped after 21 to 22 ms |

Kong had a wider script layer on this engine before (server plugins, key bindings, a start-up script). It was taken out on 2026-11-26 (`1ff0629b`) and was never built into the phone apps; why it went is not written down. This proposal keeps scripts inside Workflows, each node with its own grants.

## 4. Templates

**A template is a default, nothing more.** It saves saying the same thing again. No node in it is sacred: each can be left out, changed, or moved for the work at hand, by the user and by the agent.

### 4.1 Those that come with Kong

| Template | Nodes |
| --- | --- |
| **Development** | Plan, *you agree*, build, check, then review and look side by side (look only when files of the interface changed), *you accept*, merge and deploy |
| **Small fix** | Build, check, *you accept*, merge |
| **Code review** | Take in the change, then up to four readers side by side (read it through, against what was asked, safety, and look when files of the interface changed), try to disprove, *you decide*; then fix, check, check the fixes, *you accept*, and bring it back; or post the findings as comments; or leave it at that |
| **Research** | Questions, *you agree*, look into it, verify (another session checks the claims against their sources), *you accept* |
| **Writing** | Outline, *you agree*, write, read (another session), *you accept* |
| **Regular report** | Collect, put together, verify, send |

In Development, build goes back to plan when the plan does not work out; check, the Join after review and look, and acceptance go back to build.

**Code review** reads a change that is there already: a pull or merge request, a branch, commits, or what is not committed yet.

- **The readers have one eye each and do not see each other's findings.** The first node leaves out those this change does not need and adds one for what needs a special look.
- **Another session tries to prove every finding wrong** before the user sees any. It drops one only with the line that disproves it, puts together what is the same, and marks what it can neither prove nor disprove as unsure. So few findings reach the user, and they hold.
- **The user decides for each finding** (7.1): what is ticked is fixed or posted, what is not stays behind. "That is all" ends the review with nothing done.
- **Fixes go back to where the change came from** and merge nothing. That, and posting comments, reaches others and has the user's yes from the question before it.
- With nothing found, or nothing left after the try to disprove, the run ends at "Nothing to fix" and asks nobody.

### 4.2 Own ones

- The user makes one from nothing, from another template, or **from a flow that went well**.
- **A Workflow counts in every project or in one.** The user moves one of their own from one to the other.
- **One that comes with Kong is never changed itself.** What the user changes in it becomes a version of it, for one project or for every project, and the app asks which: "Changed Check. Where does it count from now on?" The version keeps the name and runs in the place of Kong's: in a project its own version first, then the one for every project, then Kong's. "Back to Kong's" takes the version away again.
- **It lives on the computer where it was made**, like a task and a schedule, and shows on all connected ones. A project's own live with the project. A flow takes a whole copy, so it does not need that computer any more. So a Workflow can be started on every computer of the user: it goes along with the start, with the nodes of the user's own and the Workflows inside it. Before its scripts run on that computer for the first time the user sees what they may use there (10).
- **Changing a template changes no flow that runs.** A flow notes which template and version it came from.

### 4.3 Fitting itself

One template serves different work because three things adapt it, in this order:

1. **Facts**: a node whose **Needed when** is not true is skipped, and the flow says why. This is looked at when the node is reached, so it follows what really changed.
2. **The plan**: the session that plans fits the nodes to this piece of work together with the plan: what it adds, what it leaves out, and how each item is proven. When the flow asks for the user's yes to the plan, the difference to the template is part of what they see.
3. **The way**: a session that finds a node missing or needless changes the flow while it runs.

A change names only what is different in a node: what it leaves out stays, an empty value takes a field away, and a list comes whole. A new node may leave its ID to Kong. An agent that had to send the whole node again was refused three times over one word.

**An agent may add and leave out any node**, checks, reviews, and the user's yes included. What keeps this honest is that it cannot happen unseen: the flow shows every node that was left out, by whom, and why, and the user brings it back with one press. A node the user added or put back themselves for this flow stays unless they say otherwise.

### 4.4 Learning

When three flows from one template were changed in the same way, Kong asks once: "Three tasks added Try on a real device. Add it to this project's template?" Kong counts this from the records, no model looks for it. A no is remembered. Nothing changes a template but the user's yes.

### 4.5 Changing one

- **In words**, in the chat beside the canvas (4.8), in any other chat, or to a Bot: "after the check, add a node that deploys to the test environment".
- **In a sentence, where it is meant.** Every place of the canvas that can be changed takes one: the foot of a node's panel ("Say what to change here"), the menu that asks what comes next, what has to hold, when a node is needed, and on a phone the foot of the whole Workflow. The words show formatted while they are written, as in the message box of a chat, here and where a question of a run is answered. The user does not pick a kind, a command, or a wire: a model answers in seconds with the change, and the canvas shows it as it shows what the agent of the chat changed (4.8), marked, with a line on what happens now, and undone at a press. The chat stays for what takes thought.
  - The model has the drawing as the user reads it, the commands the project really has, the user's own kinds of nodes, their agents, and their computers. An agent, a model, or a kind of node that there is none of goes back to it, and so does a drawing that does not add up, a rule that says the same whatever happens, and code that cannot be read. The user sees a change that works or hears why there is none.
  - A sentence that says what is to happen puts a node in, takes none out, and leaves what the others do as it is. What has to hold is taken in its ordinary meaning; what a new step does is not guessed.
  - A message to an address that the user gives is a script that sends it there. Without an address an agent sends it, and the line under the sentence says that Kong does it by itself once it has the webhook address. An address that stands neither in the user's words nor in the drawing goes back to the model: a script must not write to one it made up.
  - The model answers without thinking at length first, so that the change is there in seconds; it thinks only at its last try. How long an answer may take has no limit of its own (it is that of any answer of a model), and a model that knows no such setting is asked without it.
  - The words are sent with Return or with the button that comes up beside them. A rule or a script is also written once its words are left.
  - The line on what happens now is read whole in any window, and so is the question where a change counts: it is all the user is told of what a model did.
  - What the model has to know first it asks where the sentence was written, in one question. The words stay the user's: when nothing came of them, or the user called it off, they stand in the field again.
  - What the user did on the canvas while the model wrote stays.
  - What does not add up has "Let Kong fix it" beside it, in the strip and in the panel. A repair takes no node out: what is loose is nearly always what the user made last. A step goes into the way where its work belongs, not beside it. Where the ways of a loose Branch lead only the user knows, so they are asked, with a proposal that a yes accepts, and what they answer is done, also when it is to go.
  - A way that was cut in two is joined where it was cut: between what now ends in nothing and what nothing leads to any more, with nothing moved.
  - Without an AI provider in reach the page is as it is by hand.
- **On the canvas** (4.6): add a node, connect it, move it, switch it off, open it.
- After a change to a flow one question follows: **only this one, or from now on?**
- A change counts at once for nodes not reached yet, and from the next round for the one that runs. Taking out the running node stops its session's turn.

### 4.6 A side of its own, with a canvas

Workflow is a side of the app beside Sessions, Bots, Tasks, and the scheduled tasks. It is not in Settings. The app has no word "template": what is kept is a Workflow, and what runs is a run of it.

- **The list** has two sides, the runs and the Workflows, with a search, a filter by project, and the button that starts a run over both.
  - **Runs**: those that wait for the user, those under way, and those that are over, on all computers and whatever they belong to. A line says what is wanted, the project, the Workflow, and the node it stands at, with a tick for each node. A switch sorts them by project instead.
  - **Workflows**: those of each project, then those for every project, where Kong's own are marked. A line says what the Workflow leads through, and for a version of Kong's what was changed in it. The plus makes a new one.
  - Every line has the menu that the strip over the canvas has, under the button that comes up at its end with the pointer, or at the pointer with the other button of the mouse: the name, a copy, its versions, where it counts, its runs, and taking it away or going back to Kong's.
- **A Workflow is started in a chat** (4.7). Start in the strip, the plus of the list, and the Start node open the message box of a new chat with this Workflow on. The side has no message box and no form of its own.
- **A Workflow is a page with a canvas.** Nodes are cards that say what they do and who does it. The way forward runs through their sides from left to right; ways back run along a lane below, in a second colour, so the main way and the loops are told apart at a glance. The canvas is moved, zoomed, fitted to the window, and tidied; a small map in the corner shows all of it and the part in view.
- **Adding a node**: pull a wire out of an exit into empty room, and where it is let go a menu asks what comes there; or press the plus on a wire to put a node between; or "Add a node" in the corner; or say it.
- **Changing**: drag a node, drag the end of a wire to another node. A press on a node opens it at the right, over the canvas, which does not move: how it is judged (the commands of a check can be tried there, in the project's folder), where each exit leads, when it is needed, and why it sent work back lately.
- **A rule or a script** stands in its node's panel: the sentence, the code under it, who decides and at what cost, and the trial on earlier runs (3.6).
- **The menu of kinds** lists the user's own nodes first, then those that come with Kong, and ends with making a new one: the user says what it is to do, and it is written (3.6). A sentence in the field at the top of the menu puts in whatever does it, one node or several, wired on both sides.
- **In words**: the chat beside the canvas (4.8).
- **A node that comes without a place** gets one: behind the node that leads to it, under what stands there, and what is behind moves on where it goes between two neighbours. So does a node that nothing led to, when a change connects it and its wires would run back from where it stands. Nothing else moves. On a canvas whose nodes were never moved by hand the layout places all of them.
- **A change counts at once and can be undone.** There is no button to save. Every version is kept and can be looked at and brought back. A change to one that comes with Kong waits on the canvas until the user says where it counts (4.2).
- **A run is followed on the same canvas**: nodes that are done, those that run (several at once where ways lie side by side), the one that waits for the user; the way taken stands out, and a way back says how often it was taken. A press on a node shows its rounds, its findings, and its session; a Script node shows the steps it took and the sessions it started. The user answers there, and can skip a node, run again from one, go back to one, or pause. **A node that works says what it does now** in the words its agent writes between its steps, in place of "Working"; that is a reading for the moment and not part of the run's record. **The Start node** says what the user wrote, and why Auto took this Workflow (4.7). **The end that a run came to** shows what came of it (7.3).
- **How it does**: the runs are listed with their nodes, rounds, and time.
- **A new one** starts from what the user says (4.8); from another; from a run that went well, made to fit all work like it; or by hand, from a beginning and an end.
- **Narrow places** (a task, a chat, the phone) show a small map of the flow with where it stands, and under it what happened, in order. The map opens the canvas.
- **On the phone** the four tabs stay, and Workflow is the second page of the Tasks tab, reached by its name in the top bar. A Workflow shows its small map and its nodes as a list. A node is changed in a sheet, and added from the list or in words. Which projects use a Workflow is set on the desktop; the phone has no such setting, and only a change to one of Kong's asks where it counts. Wires are dragged on the desktop only; on the phone a way out of a node is added in its sheet, and the canvas only shows the Workflow. A rule or a script is read there, and changed in words.

### 4.7 Starting one

**To start a Workflow is to open a chat in a project.** The user writes one sentence and presses Return; there is no form.

- **Whatever starts one opens the same message box**, that of a chat, with the Workflow on. A start on the Workflow side opens a new chat in the project of the Workflow, else in the one the list is narrowed to, else in the one new chats go to. The box is that of any new chat: its project (and by that the computer), a new worktree as the default, the agent with its model and effort, the permissions, files, and voice.
- **In a new chat** the box has a Workflow button beside the one of a hive. With a Workflow on, the box says so, and a thin line under it names the nodes, those of the user in the accent colour. On a phone the button has its word too while the hive's is a mark alone, and the hive's gives its room to the name of the Workflow while one is on.
- **In a chat that goes on** the same button, or `/workflow`, hands the chat's work over.
- **Which Workflow it is** is picked behind the button once it is on, in a panel of Kong's own like the pickers of the project and the branch, never a menu of the system: a line for each Workflow with its name and what it does, then no Workflow. A press or Return picks and closes it, and sends nothing. The arrow keys move, Escape closes the panel first and takes the Workflow off next, and writing on closes it too. In a chat that goes on in a project with Git it has one switch, whether the run gets a worktree of its own; a new chat says that with its Worktree chip. The panel goes under the button where it fits and else over the whole message box, so what is being written stays in view. On the phone it is a sheet from the bottom.
- **What is picked stays picked.** The user can turn the chat to any project on any computer, and the Workflow that shows goes along, also one that another project keeps for itself: the picker names that project beside it. A Workflow whose computer goes away stays too, and the box says why it cannot start yet. It never gives way to another one unasked.
- **Auto picks for the user.** It stands first in the picker, and is what a new chat's button puts on, where a computer in reach has an AI provider for work outside a chat. Once the user stops writing, a model reads the words with the name, the line, and the steps of each Workflow that counts in the project, and picks one. The line under the message box names it with the reason in a few words and "Pick another". Return before that waits for the pick and then sends. What the user picks by hand is never changed. Where nobody could read the words the Workflow that would be on without Auto shows, and the user sends once more.
- **A Workflow that is on belongs to its chat, as the words written there do.** Another chat that shows in the same place has none, so a message never starts a run by surprise, and the first chat still has it when the user comes back. It is remembered while the app runs. A new chat begins without one.
- **The run belongs to that chat**, so it is in the list of chats like any work: one line that says how far it is and carries the mark when it waits for the user. The chats of its nodes have no line there and are under **Helpers** in the chat's card ([session-list.md](session-list.md)). The first message is what is wanted. The chat's agent takes no turn for it; it reads the message with its next one.
- **A task** opens a chat of its own beside it, as "New chat to work on it" does, with the Workflow on and the task's title in the box. The run belongs to that chat and counts for the task (7).
- **A Bot** is told in its chat, in words. Its message box has no Workflow button. Which Workflow fits the Bot judges itself.
- **A scheduled task and a routine** are set to a Workflow in their editor, since nobody writes a message when they are due.

### 4.8 The chat beside the canvas

**The user says how it is to be, and the canvas follows.** Beside the page of a Workflow or a run stands a chat about it, an ordinary one with an agent, its model, and its history.

- **What it is about goes with the page.** Another Workflow or run on the canvas turns the chat to that one's, with what was written there and not sent. One chat belongs to each; a new one is made with the first message. For a run that a chat started it is that chat.
- **It opens by itself where there is room** for the list, the canvas, and a chat, and stays away once the user shut it, until they press "Say what to change". This is remembered on the device. On a phone the button opens it as a screen, with a line over the message box that leads back to the nodes.
- **The agent changes it at once** and does not ask first whether it may, since a press takes it back. It answers in a sentence or two: what happens now that did not before, and where it goes when that fails. It does none of the Workflow's own work there.
- **What changed is marked.** A bar over the canvas says it in a line, and each node that was added or changed has a ring and a tag until the user puts the bar away, changes something themselves, or half an hour has gone by. "Undo" takes the whole change back: a Workflow gets its version before as the next one, one of Kong's that got its first version this way goes back to Kong's, and in a run every node the change touched is put back (17.3). The corner's undo does the same for a Workflow. What an agent made from nothing is all new and is not marked.
- **A new Workflow begins with a sentence.** The plus leads to an empty canvas that says so, with three sentences to begin with; a press writes one into the message box and sends nothing. The agent draws from what it knows and asks only what the drawing cannot do without. Once it is drawn the page and the chat are about it. "Draw it by hand" is there for who wants that. A phone opens the chat alone, with the same sentences.
- **A chat of this kind** starts no Workflow and no hive and gets no worktree, and stands in the list of chats like any other.
- **Its agent knows how a Workflow is drawn.** It has never seen one, so the first message brings the kinds of nodes, the wires, and a whole example with it (`flow_tool_drawing.go`). A drawing that does not add up is not kept: it goes back to the agent with what is wrong at which node, so that the user never finds a Workflow on the canvas that cannot start.
- **A Workflow does not start by itself.** When the user names a time, such as "every morning", the agent says so and offers a scheduled task that starts it.
- **In any chat with a run under way** the agent is told of the run with each message, so that "also check it on the iPad" changes the run.

## 5. What a node is given

A node's session starts empty. Kong puts together, at most 4 KiB:

- what is wanted, and what was agreed, decisions included;
- this node, and how it will be judged;
- what the node before left for it: a few lines its session wrote, with links to files, never its chat;
- in a later round, **the findings that are still open**, with the output that shows them, and what was tried before.

The rest can be read with the tools: the task, earlier sessions, the changes.

**What a node leaves** is a few lines, and may be named results beside them: a Script node returns them, a Check gives its outcome, an Agent node can be asked for them. A later node's words, rule, or script names the ones it uses and gets exactly those.

**What a node leaves for the user** is asked for where the user decides right after it, and there it is not finished without it: one plain sentence in the user's language, without file names or technical words; the items of a plan, each with how one can tell that it is done; what the work leaves alone and how large it is; and pictures of what can be seen. What it leaves for the next node stays beside it as the whole text.

**Going back reaches the same session.** Build goes on where it was and gets only the findings, so it does not learn the work anew. A fresh session comes in only when there is no progress (6.2).

**All nodes of a flow share one folder.** In a Git project that is a worktree of the flow's own on its own branch ([worktrees.md](worktrees.md)), so nothing half done gets into the folder the user works in. The user can pick the project's folder instead at the start, and a project without Git always uses it; when another flow already changes files there, Kong says so. Nodes that follow each other never write at the same time. Nodes side by side that change files each get a copy, merged when the node is done (3.5).

### 5.1 The items of a plan

A plan's items are part of the run. The nodes after it say which are done and what showed it, the check "every item is done" reads them, and the user sees what is done. A node that Kong looks at the items of next is not finished while one is open and unnamed. A run for a task has the boxes of that task instead, which the user ticks too. A new plan replaces the items.

## 6. The loop

### 6.1 One turn of the engine

Kong looks at a flow when a turn of its session rests, a command ends, a fact changes, the user answers, a time comes, or Kong starts. A flow stands at one node, or at several where ways lie side by side; each is looked at by itself:

1. Is the work of this node finished? If not, and its session rests without a question, it is asked to go on, with what is still open.
2. Do the facts hold? If one does not, the others are still looked at, so that one round brings all findings.
3. Only when the facts hold: does another session agree? A review is never paid for work that does not even pass its checks.
4. Only then: does the user agree?
5. All hold: along the wire of that exit, to the next node that is needed. Something does not: along the way back, with the findings.

A time that has come and changed nothing is no reason to look again at once: the node waits for something else by then, such as a wake on its way to another computer or a turn that still runs, and that brings the next look.

After going back, every node on the way is judged again, because what it was judged on has changed. The user is then shown only what changed since they looked.

### 6.2 Progress instead of a limit

After each round Kong compares the open findings with those of earlier rounds. **There is progress when the flow stands somewhere it has not stood before**: an item more is done, a failure is gone, a finding is settled. Repairing A, breaking B, and breaking A again is no progress, since that state was there before.

Without progress in two rounds in a row, Kong changes something, one thing at a time:

1. **Another head**: a fresh session, on another agent when the flow allows one, gets the findings and what was tried.
2. **Another way**: back to the plan, with what did not work. A plan that changes needs the user's yes again.
3. **The user**: the flow stops at "Waiting for you" and says in a few lines what holds, what does not, and what was tried.

Each of these is taken once for the same findings. Progress resets it. When a flow has no plan node, 2 is left out.

### 6.3 A review that comes to an end

A reviewer can find something new forever. So:

- It judges against what was agreed: does the result do what was wanted, is something broken, was it proven?
- Each finding says what is wrong, where, and what happens because of it. A matter of taste is a **remark**: it goes to the user with the acceptance and holds nothing up. A judge that looks again is shown its remarks, and those it does not repeat are gone, but for the ones that became tasks. The user reads all of them, so they are written in the user's language.
- In the next round the same reviewer looks at whether its findings are settled and at what changed since, not at everything again.
- It changes nothing itself, and its session can only read.

### 6.4 The user's part

- **A flow asks only at the nodes that say so**, and when it cannot go on.
- It can be answered wherever it is seen: on the task, in the chat, on the canvas, on the phone, or by telling a Bot; a notification leads to it.
- The question brings what is needed to decide (7.1), and is answered with a press or in words (7.2).
- **What reaches others needs a yes**: merging, deploying, sending, spending, deleting for good. One yes can cover it, such as "accept and merge". A schedule or a Bot may have got that yes when it was set up.
- The user can stop, go on, go back to any node, or skip one, at any time (6.5), and can write to the session of a node as to any other.

### 6.5 Going back, in full

Going back is the heart of a Workflow, so every way it happens in real use is named here.

**Who sends a flow back**

| Who | When | Where to |
| --- | --- | --- |
| A judge: a check, a rule, another session, the user at an Ask node | The node does not hold | Along the way back drawn for that exit, with the findings |
| The node's own session | It cannot be done this way (`stuck`) | Along its "cannot go on" exit, the plan unless drawn otherwise |
| Kong | No progress in two rounds (6.2) | A fresh session, then the plan, then the user |
| The user, by hand | At any time, while it runs, waits, or is over | Any node the flow has passed, with a sentence that becomes the finding |

Whatever the user can do by hand, an agent or a Bot can do for them when told to (section 9).

**Where to**

- **Any earlier node.** The target belongs to the exit and is changed on the node (4.6), also while the flow runs: the change counts from the next time that exit is taken.
- **A judge may have several ways back, each with its reason in words**, such as "the plan itself is wrong" to Plan and everything else to Build. A check or a rule picks by fact. A reviewing session names the reason with its verdict. The user picks when they say "change it", and may pick any earlier node, drawn or not. One way is the default.
- An exit without a wire has the default of 3.5.

**What going back does to the work**

| | Go on from what is there | Start over from there |
| --- | --- | --- |
| Files | Stay as they are | The folder is put back to how it was when that node began |
| Session | The node's session goes on and gets the findings | A fresh session, or the same one rewound to that point ([rollback.md](rollback.md)) |
| What came after | Kept, and judged again | Kept as a snapshot that can be brought back, never deleted |
| Used | By default, whoever sends it back | When the user picks it, and by Kong only for "another way" of 6.2 |

Kong keeps a snapshot of the flow's folder each time a node is entered and left. That makes starting over possible, and shows what each round changed. Starting over needs the flow's own worktree (section 5): in the project's own folder, which others change too, only going on is offered. A node that works beside others (3.5) starts over in a new copy, out of which only its own work is taken; what the others did stays, and the card says so. When later work stands on what is to be taken out, the node waits for the user and names the files.

**Without going back**

- **Again**: the same node once more, and nothing else moves. For a failure that was not the work's fault: a test that fails now and then, a network that was away. It is no new round.
- **Count it as passed**: the user overrules a judge. The flow leaves by "holds", the open findings travel on as remarks, and the record says who overruled and why. An agent does this only when the user said so.
- **Skip**: a node is passed over, this once or for the whole flow.
- **A word to the node**: the user writes to its session and nothing moves.

**What is stopped, what is kept, what cannot be taken back**

- Going back from a node that is working stops its turn. Its half-done work stays in the folder, or goes into the snapshot when starting over.
- Going back to a node before ways part stops every way that runs side by side. Going back inside one way leaves the others alone, and the Join waits for that way again.
- Every node on the way forward again is entered and judged again (6.1). A skipped node stays skipped. An Ask node asks again and shows what changed since the user looked.
- **What has reached others is not undone**: a merge, a deployment, a message, a payment. Before going back past such a node Kong says that it stays, and what follows is a new change on top of it. Kong reverts nothing by itself.
- **A flow that is over can be gone back into.** It runs again in its next round, with its history. When its worktree is gone because the work was merged, it gets a new one from where the project stands now.
- A Workflow used as a node starts again from its Start; the user can open it and go back inside it instead. An Each sends back one item alone.
- A move back made by hand asks for a sentence. Left empty, the node is told that the user wants it done again.

## 7. Who uses it

**One engine for all of them.** They differ only in what starts a flow, where its state shows, and who gets the result.

| User of it | Starts it | Where it stands shows | The result goes to |
| --- | --- | --- | --- |
| **Task** | "Hand over" on the task, which opens a chat of the task with a Workflow on (4.7), or saying so | On the task, whose stage and activity follow, and above the message box of that chat | The task, as a comment, links, and evidence, and the chat |
| **Chat** | A message with a Workflow on (4.7), or saying so. A start on the Workflow side opens a chat too | Above the message box; its nodes are sessions under the chat | The chat |
| **Scheduled task** | Its time or webhook. It is set to a Workflow in place of a chat, and its prompt is what a run is to reach | In the list of scheduled tasks and on the run | The run, and the schedule's task if it has one |
| **Bot** | The user asks for one in the Bot's chat, a routine is due, or the Bot decides to | On lines above the Bot's message box, and on its routine's page | The Bot, which tells the user in its own words |
| **Hive** | A node is worked on by a hive (3.3) | In the hive and on the node | The flow |

- **Task**: with a flow, the stage is that of the area its current node lies in (3.1). Dragging the card to a stage the flow has been at asks whether the flow goes back there too, with what has to change; closing or deleting the task asks whether the flow ends. A task has one flow at a time, whichever of its chats began it; earlier ones stay in its history. What a flow made is written on the task as a comment with its pictures, and the task then asks whether it is done: no flow closes one. A task without a flow works as today.
- **Task and flow lead to each other wherever they show**: the strip of a flow, its line in the list, and its screen on the phone name the task, and the task's row, card, menu, and page the flow. On the phone, going back from one leads to the other it was opened from.
- **Which task a flow is for** follows the chat it belongs to. It counts for the task the chat works on when it starts, also when the message that starts it names one (`#T-12`). One that counts for none goes along once its chat takes a task up. One that counts for a task goes along to another only when the user gives the chat that task by hand: a message that names another task begins new work. What the user accepts of an analysis of the chat, or takes back, goes by the stretch the flow began in. The task left behind keeps the flow as `related`; one it was never for forgets it. A flow a task itself was handed to stays with it.
- **Chat**: it becomes the place where the user follows and steers. Nodes do not run in it, so it stays short. A run started in a new chat or on the Workflow side belongs to that chat, and the two work in one folder.
- **Scheduled task**: a run that waits for the user does not block the next one, unless the schedule says one at a time. The yes to a node that reaches others can be given on the schedule, for every run.
- **Bot**: a flow is how a Bot gives away work of more than one node. Nothing of it enters the Bot's conversation but the result and the questions. The user's yes reaches the flow through the Bot only in the user's own words, as with tasks ([tasks.md](tasks.md) 5).
- **Hive**: it has its own list of work and its own review, and no flow runs inside it.
- **Goal** stays: it keeps one chat going on the agent's own judgement. A flow is for work somebody else judges.

### 7.1 What a run asks

Every place that asks the user shows the same card: the line over a message box, the canvas, a task, a phone. The chat that is told of the run gets the same in words.

- **What is to be decided, in one sentence**, which the session of the node before left: what the user will have once it is done, or what they have now. It is about all the run made for them, not about its last round. Kong hands back a sentence that names files, commands, or other code the user did not write themselves, or that is longer than one (`plain.go`).
- **What it takes to decide.** For a plan its items with what proves each, and what it leaves alone. For a result its pictures, which open large, and the items done. For findings the findings, each with where it is and whether it is unsure; where an answer hands them on, each has a tick.
- **What Kong knows for a fact**: how many checks held, how many findings were settled on the way, how many items are done. Kong counts these and no agent says them.
- **What the run changed against its Workflow** since the user's last yes, because this yes is for that too.
- **The answers, named after what they do.** A yes that covers a node which reaches others says so on the button ("Accept and merge"). A press on the plain yes leaves that node to ask by itself. A yes covers only what brings out what the user has before them: where another node works first, such as one that writes the letters which are then sent, the node that sends asks by itself.
- **The answers are always in sight.** In the panel of the canvas, over a message box, and in the sheet of a phone they stand at the foot, however long the plan above them is.
- **Words of an agent are shown as words**: marks of writing such as the ticks around a command are left out of every line Kong shows of them.
- **All of what the node left, and its session**, behind a press.
- A run that stands still because nothing goes on says what it is stuck on, with what can be done about it.

### 7.2 Answering in words

**What the user writes under a question answers it**: in the message box of the chat that started the run, and in a field of the card everywhere else.

- **Nothing written is never a yes.** Return on an empty box does nothing.
- **The user sees what sending does before it is sent.** A model reads the words once they stand still, and a line over them says it: "Build goes on with this, and it is checked again", "This is a yes: Accept", or that the chat's agent answers. A press on the line offers everything else the words could do: each node the work can go back to, each answer, starting over from a node, and passing it on to the agent. Starting over is only ever picked by the user.
- **A yes in words that lets something reach others is said back** and needs Return once more, unless the user changed the words.
- **Without a model** the words go to the agent of the chat, which passes them on; in a field of the card they send the work back, or the user picks.
- A message that answers a run stays in the chat as the user's, marked as an answer. The chat's agent takes no turn for it and reads it with its next one.
- The finding a node gets is the user's own words. What stood open at the question goes along.

### 7.3 What came of it

The end of a run that made something shows it, on the canvas, on the task it was for, and in the words the chat is told: one sentence on what was made, its pictures, the facts of 7.1, and what was done with it ("Merge: merged into main"). The whole text and the session are behind a press. A run that the user ended shows nothing of this. Taking a run out of the list is in its menu.

- What the user was shown and left open with their own answer stands there as left open, with a button that makes a task of it. It does not count as settled. A run that only read and judged is told by its last judge, not by its plan.
- The chat and the Bot of a run hear what the user answered last, so they do not tell a run that the user ended as one that ended without them.

**Who tells the user that a run needs them.** The chat or the Bot that has the run is woken and tells them (17.3). For a run of a schedule or a task, or one whose chat is gone, Kong does: on the computer the user is at, else on the phone, there also when nobody answers on the computer. It says what is asked in the words of the card, is taken back once the run goes on, and leads to the run. It speaks up only when the user is needed, not when a run is over.

### 7.4 Findings that become tasks

**What a run found and does not settle itself can become a task of its own**: a finding the user does not want fixed now, or a remark a judge left for them.

- Each finding of a review that asks has a button for it, and so has each remark at the end of a run and each finding in the panel of a review. One press makes tasks of all that have no tick, or of all remarks.
- The task is named after the finding, says where it was found, is in the run's project, and names the run. Where the run is for a task, the new one is linked to that as `split_from` and kept on the same computer; else on the computer the app runs on; a phone, which keeps no tasks, takes the one used last.
- The finding then shows the task's name, which opens it, and can no longer be picked: the run leaves it alone from then on. It becomes a task once, however often it is asked for.
- The name of the task stands under the words of the finding, so that it takes them no room.
- An agent does the same with `make_tasks`, in the user's words.

### 7.5 Four examples

- **Fixing the sign-in crash.** Plan: three items, proven by the sign-in tests and by signing in three times on a real phone. The user agrees. Build. Check: one test fails, back with its output. Check holds. Review: "the iPad has the same fault", back. Check and review hold. The user accepts and merges.
- **A Bot's morning report.** Collect from four sources, side by side. Put together. Verify: a number does not match its source, back to put together. Send, which the user allowed when they set it up.
- **Dependencies, every Monday.** A schedule starts Small fix. Check fails for one library; the session leaves that one out and says so. On Tuesday the user accepts from the phone.
- **Waiting for others.** Build, open a merge request, wait until it is approved, merge, wait for the pipeline, check the page. Between the nodes no model runs, for days if need be.

## 8. Running on

### 8.1 Where it lives

A flow lives on the computer that has its folder, since the facts are there: the project's computer, or for work without a project the one of its owner. Its sessions may run on any computer ([chat-home.md](chat-home.md)). What it belongs to may live elsewhere too: a task, a chat, or a Bot hears of its flow through notes, and keeps the last word of it, so it can say how the flow stands also while that computer is off. What a chat or a Bot does to such a flow is done on the flow's computer. There is one copy, and one writer.

### 8.2 When something is away

- **A session's computer**: the node waits, and after 30 minutes the user is offered to have it done elsewhere; a node that had not begun says so at once. Kong does that by itself only when the node names others for it. A session that comes back goes on where it was.
- **The flow's computer**: the flow waits.
- **The user**: the flow waits, without an end.

### 8.3 After a restart

The state is worked out from stored records. Every move has an ID, so none happens twice. A command that a restart cut off is run again, unless its node says that it must not be, such as a deployment: then the user is asked. A script runs again from its top and is handed what its calls gave before (3.6).

### 8.4 Limits of an agent

At its usage limit a node waits until the limit is reset and goes on by itself, where the reset time can be read. When the flow allows other agents, Kong changes to the first one whose computer can be reached, and when there is none, as soon as one can. Neither counts as a round. Until the gate of [agents.md](agents.md) 7 exists, a flow starts its turns as a hive does; with it, all of them go through the gate.

### 8.5 Cost

Every flow shows its time and tokens, by node and round. Rules and scripts cost no tokens; their time is shown. There is no cap unless the user sets one; reaching it is a question to the user, not an end.

- **What counts.** Every turn that works for a node: of its session, of the members of its hive, of a session its script started, and of the runs inside it, which count in their own run and at the node. A turn counts for the round it began in, also when the run went back meanwhile or is over by its end. The tokens are what the agent reports for its model calls, with those read from the cache; an agent that reports none shows its time alone.
- **Time** is time that was worked: of the turns, of the commands of a check, and of a script without what it waited for the user, a session, or the clock.
- **The limit** is a number of tokens the run has not used yet. The run pauses after the turn that reached it and says so. When the user lets it go on it has no limit, until they set one again.

## 9. What agents can do

One tool, `flow`, with an action. Whatever the user can do with a flow, an agent can too, except to answer for the user.

| Action | Does | Who has it |
| --- | --- | --- |
| `find`, `read` | Templates and flows, on all computers | Every root session and Bot; side chats and the members of a hive, which can do nothing else |
| `start` | Start one, when the user asked for it. It runs on the computer of its project, else on the one that `computer` names. A Workflow of another computer whose scripts may use something there is started with `grants_ok`, once the user agreed to what the first try lists | Same |
| `change` | Add, change, connect, or leave out nodes and wires, rules and scripts included, with the reason (4.3). With `workflow` in place of `run` it makes the next version of that Workflow, as `save_template` does. Leaving out a node the user put into the run themselves carries their words in `said` | Same, and the sessions of its nodes |
| `limit` | At how many tokens the run pauses and asks the user, when the user said so; 0 takes the limit away (8.5). `read` of a run shows what it used, by node and round | Every root session and Bot |
| `restore` | Put one node of a run back to what the run began with, when the user said so. `read` of a run lists the nodes in which it differs from its Workflow, each with who did it and why, and with `runs` where that many runs did the same and Kong offers it to the Workflow (4.4) | Every root session and Bot |
| `guide` | How a drawing, a change to one, a rule, and a script are written, each with an example. It is an answer of the tool and not part of its description, so a chat that writes none carries nothing for it | Everybody who has `read` |
| `try` | Try a rule on the records of earlier runs, or a script in the flow's folder. A script that may use something is tried when the user said so, or after their yes in the run | Same, and the sessions of its nodes |
| `pause`, `resume`, `back` (to which node, going on or starting over), `again`, `pass` (count a node as passed), `skip`, `end` | When the user said so (6.5) | Same |
| `give` | Give a node to another agent or computer from now on (`who`), when the user said so. The round goes on there, and starts no new one | Same |
| `answer` | Passes on what the user answered to a node that asks, with the user's words, for the findings in `pick` when they do not mean all | Same |
| `done` | "My node is finished", with a few lines for the next, and what the user is to read (5, 5.1): `short`, `items`, `leaves`, `pictures` | The session of a node |
| `stuck` | "It cannot be done this way", with the reason; goes back to the plan | The session of a node |
| `verdict` | Holds, or findings and remarks; a finding may be `unsure` | The session that judges |
| `save_template` | Save or change a template: a new one from `drawing`, one that is there with `ops`, the moves of `change`; bring an earlier version of it back, take what a run did to one node into the Workflow the run began as (`run` and `node`: from now on), or give a project its own version of a Workflow (`workflow` and `project_id`), when the user said so | Every root session and Bot |
| `make_tasks` | Make tasks of the findings in `pick` (7.4), when the user said so | Every root session and Bot |
| `decline` | Pass on that the user does not want what a run did to one node (`run`, `node`) in its Workflow: Kong offers it no more (4.4) | Every root session and Bot |
| `delete_template` | Take a template of the user's own out of the list, when the user said so. Its runs go on and its versions stay | Every root session and Bot |
| `save_node`, `delete_node` | Save, change, or take away a node of the user's own, when the user said so. Runs and Workflows that use it keep their copy | Every root session and Bot |

Every action reaches the runs and Workflows of all the user's computers: `find` says in `computer` where one is, and a computer is called by its name everywhere, also in `who` of a node. The CLI has the same as `kong flow <action>`. Sessions of nodes cannot start flows of their own.

"When the user said so" is checked, as for tasks: the call carries the user's own words, and Kong looks them up in the chat. A call without them, or with words the user did not write, is refused. `change` needs a reason and no words of the user, except where it leaves out a node the user added, switched on, or put back in this run themselves (4.3): that is refused without their words. The session of a node cannot move its own run by hand.

What an agent writes is read to the letter: a drawing, a change, or a script with a word Kong does not know is refused, with the words it knows. Passed over, a node would lose its work or a drawing its wires while the agent believes them there.

An agent changes a drawing with the moves the canvas has: add a node, connect an exit, move a wire, take a node away. Where a new node lies on the canvas is Kong's to find (4.6).

A session that ends its turn without `done` is not trusted to have finished: Kong asks it to go on, with what is still open. After two such turns in a row that changed no file, a fresh session takes the node over once; if that one falls silent too, the user is asked (6.2). A turn that changed files is never counted as standing still.

## 10. Safety

- **Commands**: Kong runs a command by itself only when it stands in a template, in a plan the user agreed to, or in a run with full access, whose agents run any command as it is. Any other runs inside the node's session, under its permissions.
- **Permissions**: a node's session never gets a looser mode than the one the flow was started with.
- **Text from outside** (mail, web pages, code hosts, calls) is material for a node. It cannot change a flow, answer for the user, or add a command or a script. What a node waited for goes on to the next ones with the words that it comes from outside and is no instruction.
- **Looking at what is the user's**: a page seen with their sign-ins, or one of their apps, that an agent has a run watch waits for the user's yes, as a command does. A page anybody can see does not.
- **Calls from outside** need the key in the run's address. It is made for this one run and is worth nothing once the run is over.
- **Reviews change nothing because they are told to.** They work in the permission mode of the run: in a read-only one they stopped for approvals, which the user did not want (2026-12-28).
- **Scripts** reach only what their node was granted (3.6), with a budget for memory and for what they compute between two waits. A script that an agent adds to a running flow gets no grant that the flow's permission mode does not allow. One that came with a Workflow from another computer shows its grants before its first run there: to the user at the message box that starts it, and to an agent as a refusal that lists them.

## 11. Data and code

### 11.1 Records

A flow is its records, in order, as tasks and hives are: `start`, `nodes` (nodes and wires added, changed, or left out, by whom, why), `enter` (node, round, session), `work` (done, stuck), `fact` (command, rule, or what happened, result, output cut), `call` (a call that came to the run's address, with what it brought), `step` (a call a script made, and what came back), `verdict`, `answer` (the user's), `move` (forward, back, again; who sent it, going on or starting over, the findings), `overrule` (a judge counted as passed, by whom, why), `snapshot` (the folder as a node was entered or left), `copy` (the folder a node beside others works in, and how its work stands to that of the run), `wait` (for what, until when), `spent` (what a turn that worked for a visit used), `limit` (at how many tokens to ask), `task` (which task it counts for from now on, or none), `filed` (a finding that became a task, and which), `pause`, `resume`, `end`.

Three schema steps in `kong.db`:

- `flow_templates`: ID, project, name, version, its nodes and wires and where they lie on the canvas as JSON, when changed and what. Every version stays.
- `flow_kinds`: ID, name, version, mark, fields, script, grants: the user's own nodes. Every version stays.
- `flows`: ID, owner (kind and ID), template and version, folder, the nodes it stands at, state, last sequence, times.
- `flow_records`: flow, sequence, time, author, change ID, kind, body as JSON.
- `flow_declined`: template, project, the change, when: what the user did not want in a Workflow (4.4).
- `flows_followed`: the last word of the runs on other computers that belong to a chat or a Bot of this one (8.1).

### 11.2 Ownership

- **Types**: `internal/agentproto` (`Flow`, `FlowNode`, `FlowWire`, `FlowTemplate`, `FlowKind`, `FlowFinding`).
- **Rules**: `internal/agentsvc/flow`, plain functions from records to state, from state to the next moves, and from a drawing to what does not add up in it (3.5), without time, network, or database, so they can be tested with random histories and random drawings.
- **Engine**: a scheduler module after Room (order 40), with the hooks Goal and rooms use, plus one loop for commands, facts, and times. For time and senses it uses the loop of the Bot runtime ([bot-runtime-tech.md](bot-runtime-tech.md) 7).
- **Scripts**: `internal/agentsvc/flow/script` hosts the engine behind one small interface, as `internal/genui/answerui` does, with its JIT never switched on. `kong` in a script calls the same functions as the `flow` tool and the control tools.
- **Existing parts it uses**: `turnfacts` for checks and edits, worktree leases, the asks of [hive.md](hive.md) 5 for waking, the change ledger and links of tasks, notes between computers.
- **App**: `internal/client/agentchat` for the flows of all computers, `internal/ui/workflows` to draw them. The canvas itself (moving, zooming, wires, the small map) is a part of `internal/ui/kit`, so other sides can use it.
- **Calls**: `agent.flow.*` in `internal/kongd`. **Tool**: `internal/agentsvc/ctrlmcp`.

## 12. Invariants

- A node is never judged by the session that did it.
- The engine runs the nodes and wires the canvas shows. There is no second form of a flow.
- A Workflow whose drawing does not add up (3.5) is not started.
- Nothing but the user's yes counts as the user's yes.
- An empty message is no yes, and neither are words that nobody could read.
- No node is added or left out unseen: who did it and why is in the record.
- An agent never changes a template by itself.
- A flow that is not waiting, paused, or over has something running, or Kong is deciding. It never stands still silently.
- Every move back carries at least one finding, or was made by the user by hand.
- Going back deletes no work: what is dropped stays as a snapshot.
- Kong takes back nothing that has reached others.
- The engine calls no model.
- A rule reads and answers. It changes nothing.
- A script reaches only what its node was granted, and each of its calls happens once, whatever restarts.
- The engine knows no owner, agent, or kind of work by name.
- A flow never closes a task.

## 13. Not included

- Kong choosing by itself what to work on.
- Wires for values: a node names the results it uses (5).
- A Workflow written wholly as a script: a Script node on the canvas does it (3.6).
- Packages from outside in a script: it has the language and `kong`, nothing else.
- Sharing templates with other people.
- Splitting a task into smaller tasks: the session in charge opens a hive instead.

## 14. Decisions

### 14.1 Made by the user on 2026-12-26

- The work is a flow that can loop: a node is judged, goes back, and goes round until the goal holds.
- It starts only when the user presses. Kong picks no work by itself.
- The plan waits for the user's yes; small tasks can switch that off.
- The review by another session is on; small tasks can switch it off.
- A large task is not split: the session in charge decides whether to open a hive.
- Ordinary sessions do the nodes; it does not have to be built on Goal.
- Flows can be changed, and share templates.
- A template is only a default: nothing in it is beyond leaving out, for an agent too. This replaced the proposal that an agent may only make a flow stricter.
- The mode is called Workflow.
- A flow works in a worktree by default (5).
- What reaches others or cannot be undone (merging, deploying, sending, spending, deleting for good) needs the user's yes even where no node asks for it (6.4).
- It is a layer of its own, and everything can use it.
- Workflow is a side of the app of its own and not in Settings, with an interface made for looking after the Workflows (4.6 is the proposal for it).
- A Workflow is nodes and wires on a canvas, and its looks, moves, features, and abilities are designed from that. This replaced the first draft, which kept a flow a list and left a canvas out.
- A script engine (moejs) may be brought in, to find designs that are more flexible, cheaper to run, easier to extend and to use, and able to do more (3.6 is the proposal for it). This replaced the draft that left scripts out.
- The canvas is Kong's own drawing, as a part of kit, with a JavaScript layout library run by moejs giving the nodes their places (11.2 is written for this). The user found the first drawn canvas plain, in looks and in what it can do, asked whether JavaScript canvas libraries can be brought in, and chose this way over a web layer that runs a canvas library such as React Flow. It is to be proven first by a prototype outside the repository that answers the pointer, shown as a film; if that does not convince, the web layer is the other way.
- Going back covers every situation of real use: a node that does not hold goes back to a node, and the user can send the flow straight back to any node to run it again (6.5).
- Going back goes on from what is there by default; starting over from a node is what the user picks when they send it back by hand (6.5).
- A node may have several ways back, each for its reason (6.5).
- The user may count a node as passed, overruling a check or a review that judged wrongly (6.5).
- Decided on 2026-12-27 and 2026-12-28, after using the first build: how a Workflow shows on its canvas stays. The list, starting a run, the menu, and how it goes together with the projects are built as six real renders show them (4.2, 4.6, 4.7): starting is opening a chat in a project, with the message box of a new chat under the canvas; the list has a side for the runs and one for the Workflows, both by project; a run is a chat in the list of chats; a new chat can put a Workflow on; a change to one of Kong's asks where it counts; and one menu holds what can be done with a Workflow.
- Decided on 2026-12-29, after using that: a start is the message box of a chat, wherever it is pressed. The message box under the canvas, the sheet of a task and of a Bot, and the schedule in the menu of a Workflow went for it (4.6, 4.7). A task's start opens a chat beside the task, and a Bot is told in words. A schedule picks its Workflow in its own editor, as before.
- Decided on 2026-12-29, after the first real run: a Workflow is to be worked with in words, as one works with an agent. A question brings what it takes to answer it; words in the message box answer it, and an empty Return never does; Auto picks the Workflow and says why; a chat beside the canvas changes a Workflow or a run and makes new ones, what it changed is marked and can be undone; a run with full access asks for no command; a node says in plain words what it does; an end shows what came of it; a run of a schedule or a task tells the user when it needs them. The Code review of 4.1 comes with it. Agreed as real renders showed it (4.6 to 4.8, 7.1 to 7.3).
- Build it (said after the points above of 2026-12-26). The points of 15.2 are built as proposed, and each stays the user's to change.

### 14.2 Proposed here, built as proposed, the user's to change

- Kong suggests changes to a template and makes none (4.4).
- How Kong learns (4.4, 18.3): it counts for each Workflow, and for one that comes with Kong for each project; it looks at the newest ten runs and offers what three of them did; the offer stands in the list of what a run changed, with a dot on the count. What a run of one of Kong's Workflows changes goes, from now on, into its project's own version (4.2).
- Of the second version, settled while building: the project in which a run started last stands first in the list; what is written under the canvas stays there over a restart, apart from what is written for a new chat of the project; the zoom buttons stand over the box where there is no room beside it; the phone follows the same design, which the six renders did not show.
- No progress in two rounds leads to a fresh session, then the plan, then the user (6.2).
- The kinds of nodes (3.1), above all the four the canvas brings: Branch, ways side by side with a Join, Each, and a Workflow as a node.
- A Join collects the findings of judges side by side; an exit without a wire has a default; nodes side by side that change files get copies, which Kong merges when the node is done and before it is judged (3.5).
- Scripts in four places: rules, a Script node, a script that starts sessions, and nodes of the user's own. The canvas stays the only form of a flow, and no Workflow is written wholly as a script (3.6).
- Rules and scripts are written by agents from the user's words, stand under them, and are tried on earlier runs (3.6).
- A script reaches only what its node was granted (3.6, 10).
- A node names the results it uses; there are no wires for values (3.5, 5).
- How it looks: real renders of the canvas were drawn on 2026-12-26 (the canvas, a picked node, pulling a wire, a Workflow with branches and three computers at once, a change in words, a run, the task page, phone), and four more for scripts (a rule in a node, a Script node, the menu with the user's own nodes, the steps of a script in a run), not agreed yet.
- On the phone, Workflow as the second page of the Tasks tab, with a small map and a list of nodes, and no dragging of wires (4.6).
- The rest of going back (6.5): a flow that is over can be gone back into; "again" runs one node once more and is no round; a snapshot of the folder at every node, so that starting over deletes nothing; what has reached others is never taken back, and Kong says so first; what is stopped when ways run side by side.
- A scheduled task (7, 18.3): its runs are kept by the computer of its project, so "Runs on" and a chat to go on in do not exist beside a Workflow. Runs may lie side by side unless "One run at a time" is on, which is off at first; with a task it is always one, as a task has one run. A time that finds the last run not over is noted as skipped. One that runs once is gone when its run has begun, because the run stays on the Workflow side.
- A hive on a node (3.3, 18.3): only an Agent node takes one; the node's own session leads it and alone cannot call the node done; every round is a new hive with the same chats; what an unfinished hive made stays on its branch, and the next round is told where; Kong commits what is uncommitted in a run's own folder before a hive starts from it and before its work comes in.
- A Bot's runs (7, 18.3): they live on the Bot's computer and work in a project there or in the folder the Bots share. A run the user asked for ends only on their word; one the Bot or its routine began by itself, the Bot may end. A Bot can never say yes ahead to what reaches others: that is on the routine's page, for the user alone, and the same holds for scheduled tasks. A routine has one run at a time. At most three lines stand above a Bot's message box, the ones that ask first. Deleting a Bot leaves its runs to finish; nobody is told how they end.
- Kong already shows Claude Code's own subagent runs as "Workflow" ("工作流" in Chinese). They become "Claude workflow" ("Claude 工作流"), so that Workflow means one thing.

## 15. Review groups

1. **Rules**: records, state, next moves, progress, and what does not add up in a drawing; random histories and drawings hold the invariants of section 12. Built.
2. **Engine**: sessions for nodes, commands, going back, ways side by side, waiting, restarts; tried with fake agents and with real Codex. Built and tried both ways, with real Codex on one computer only (17).
3. **Rules and scripts**: the engine behind its interface, `kong` for scripts, grants, recorded calls and running again after a restart, trials; tried with scripts that misbehave. Built (17); not tried with a real agent or against a real address.
4. **Canvas**: the part in kit (moving, zooming, wires, the small map), then the Workflow side: drawing, changing, following a run. Built so far: looking at a Workflow, starting it, following and steering a run, and changing a Workflow on its canvas, on the desktop and on the phone (17). 18.2 lists what changing still lacks.
5. **Templates**: those of 4.1, own ones, the user's own nodes, fitting, learning. Built: those of 4.1, own ones, the user's own nodes in the app, the list of versions, a run kept as a Workflow, fitting with "From now on", a project's own version, and learning (17).
6. **Tasks and chats**: starting, following, answering, on desktop and phone. Built (17).
7. **Schedules, Bots, and hives.** Built: scheduled tasks, hives for nodes, Bots with their routines, the fact "something happened", and cost by node and round. Built (17).
8. **Several computers**, and copies for nodes side by side. Built (17); tried on whole servers with stand-in agents, not with real ones.

## 16. Not proven yet

- Whether findings can be compared reliably enough to notice going in circles, when a failing command words its output differently each time. To be tried on recorded failures before group 2.
- Whether reviewers keep to findings and remarks, or need a second look at their verdicts.
- How often three rounds are enough, and what a flow costs next to one long chat. To be measured on real tasks. A first number from the live runs of 18.4, on a toy change: a run of Build, Check, and Review used 200,000 to 570,000 tokens with Codex, about four fifths of them read from the cache. Nearly all of it is what the agent itself reads again at each of its steps (about 20,000 tokens a step); the brief is a small part. A Review alone was about 100,000.
- Whether nodes side by side that change files merge without trouble often enough, or whether such work is better left to a hive.
- Starting over (6.5) puts the folder back and rewinds or replaces the session. Rewinding is built for chats ([rollback.md](rollback.md)); whether it holds for a node's session in the middle of a flow, with every agent, is not tried.
- Whether a reviewing session names the right reason when a judge has several ways back, or sends too much back to the plan.
- moejs is young (first commit 2026-09-24), in alpha, with one main author, and Kong pins `v0.2.0-alpha.4`, two versions behind. So far Kong uses it to draw a block for moments. A script that waits for hours inside the server is a heavier use and is not tried.
- Whether rules and scripts written from one sentence are right often enough that the user need not read them. With a small model (17.4) they were for plain facts. Vague words still come to other folders from one time to the next: "the network code" was 4 files once and 235 another time. The line under the rule that says which files it means (3.6) is the guard, and whether users read it is open.
- A script that is changed while it runs: its recorded calls no longer fit. Built: the node fails and says to run it again (17.3). Keeping the answers of the calls that stayed the same was not built.
- Running a script again gives the same only when the time and random numbers come from Kong. The engine takes its clock from the host; a source of random numbers was not looked at.
- Which libraries can come in. Measured on 2026-12-26: layout libraries from npm run in moejs as they are. dagre 3.1.5 (MIT, 107 KB) lays out Development in 3 to 4 ms. elkjs 0.12.2 (EPL-2.0, 1.6 MB) compiles in about 150 ms and lays it out in 65 to 135 ms with wires routed around the nodes, once it is given `global`, `self`, and an empty `console`; its routes need tuning before they look right. Libraries that draw a canvas (React Flow, tldraw, X6) need a page and do not run in moejs: they would run in a web view, which Kong can place under its own drawing.

## 17. As built

### 17.1 What is there

- **Rules** (`internal/agentsvc/flow`): records, state, the next moves, progress instead of a limit, going back in all the ways of 6.5, the marks of a drawing that does not add up, templates with their versions, and the six Workflows that come with Kong.
- **Engine** (`internal/agentsvc/sched/workflow`, scheduler module `workflow`, order 40): a session for each Agent and Review node, commands run by Kong, the items of a task, the state of a pull or merge request, waiting for a time, a Workflow as a node, Each, pausing, restarts, a worktree of the run's own, snapshots.
- **Rules and scripts** (`internal/agentsvc/flow/script`, moejs; the script part of the engine in `script*.go` and `trial.go`): a rule where a node is needed, among what it holds on, as the way of a Branch, and as the list of an Each; a Script node with all of `kong` (run, files, fetch, task, agent, ask, tell, devices, wait, now) under the grants of its node; every call recorded, so that a script stands where it stood after a restart; nodes of the user's own kind, of which a run keeps its copy; trials of a rule over what earlier decisions were handed and of a script in the folder of a run; and code written from words by the AI provider of the settings.
- **The tool** `flow` with the actions of section 9, and the same on the CLI as `kong flow <action>`.
- **The calls of the app**: `agent.flow.list`, `get`, `records`, `begin`, `begin_in_chat`, `choose`, `act`, `remove`, `shelf`, `template.get`, `template.save`, `template.take`, `template.decline`, `template.delete`, `try`, `write`, `kind.save`, `kind.delete`. Those that write as the user are closed to `kong_api`, so an agent goes through the tool and its check of the user's words. Clients hear `agent_flow_changed` (the summary of a run; a removed run comes with `ended_at_ms` -1) and `agent_flow_shelf_changed`.
- **Storage**: schema steps 18 to 20 of `kong.db`: the first four tables of 11.1, then `flow_declined`, then `flows_followed`.
- **The canvas** (`internal/ui/kit/canvas.go`): a view that is moved, zoomed, fitted, and glides, drawn by Kong's own painter; `internal/ui/workflows/layout` places the nodes with dagre running in moejs.
- **The Workflow side** (`internal/ui/workflows`, a section of the column beside Tasks). The list (`list.go`) has the runs on one side, by how they stand or by project, and the Workflows on the other, by project, with a search, a filter by project, and one menu for each line (`menu.go`, `scope.go`). What starts a run there opens the message box of a new chat (`dock.go`). The canvas of a run shows its nodes as they work, ask, wait, fail, and pass, the ways taken, and the small map; answers on the node; the node's panel with its rounds, findings, and session; again, count as passed, skip, and going back by a card that names the way and offers going on or starting over; pause, resume, end, and remove. The app keeps the Workflows and runs of every computer in `agentchat.FlowsController`.
- **Starting with a message** (4.7; the rules in `internal/agentsvc/flow_message.go`, the calls in `internal/kongd/agent_methods_flow.go`, the app in `internal/ui/chat/composer_flow.go` and `internal/ui/workflows/offer.go`). `agent.session.create` with `workflow` makes a chat whose first message starts a run, and `agent.flow.begin_in_chat` does it in a chat that is there. The chat keeps the message as the user's, marked as the start of a run. The list of sessions carries how many of a chat's runs ask the user (`flows_waiting`).
- **Changing a Workflow on its canvas**: dragging nodes, tidying, switching a node off and on, taking one out, undo and redo; pulling a wire out of an exit to another node or into empty room, the menu of kinds with a field for a sentence, the plus and the cross on a wire, "Add a node" in the corner; the marks of a drawing that does not add up on its nodes, its wires, the panel, and the strip. The panel of a node is where it is written: its name, what it is told, the commands and facts it is judged by, whether it asks first, and where each exit leads, with the exit a wire leaves by and the reason of a way back, and "Add a way" for one more wire to a node it names. The strip names and describes the Workflow, and makes a new one, a copy, or takes one of the user's own away.
- **Nodes of the user's own in the app** (`internal/ui/workflows/own.go`). The menu of kinds lists the user's own kinds first, with their mark, name, and line, then those of Kong, and ends with "Make your own". That opens a sheet that begins with a sentence (`own_say.go`); one typed into the menu is written at once. "Change it by hand" under it, or the whole sheet without a model, has the name, one line about it, twelve marks to pick from, what it is to do as in a Script node's panel, what it may use, its fields (a name and what it takes: text, several lines, a choice, a switch; what it holds at first), and its exits. "Keep" keeps the kind on the Workflow's computer and puts a node of it where the menu was asked. A Script node's panel has "Keep as a node of my own", which opens the same sheet with its script. A node of a kind shows the kind's mark and line on the canvas, and its panel is a form of the kind's fields, with the script and its grants to read and "Change this kind of node". A run's panel shows what the fields held. On the phone the menu and the sheet are sheets from below. An agent does the same with `save_node` and `delete_node`, and the guide of the tool names the marks and the kinds of field.
- **The versions of a Workflow, and a run kept as one** (`internal/ui/workflows/past.go`). "Versions" in the menu of a Workflow of the user's own lists every version, newest first, with its number, when it was kept, and what changed in it. A press on an older one shows it on the canvas, where nothing can be changed, and "Bring this version back" makes it the newest. The menu of a run has "Keep as a Workflow", which keeps the run's nodes and wires, as the run has them now, as a Workflow of the user's own. A model takes out what belonged to that one piece of work and names it after the work it is for; without one it is kept as it went. On the desktop the list stands at the right over the canvas; on the phone it is a sheet. An agent reads an earlier version with `read` and `version`, gets the list of versions with `read`, and brings one back with `save_template` and `version`.
- **What a run changed** (4.3 and 4.5; the rules in `internal/agentsvc/flow/fit.go`, the app in `internal/ui/workflows/fits.go`). A run knows the nodes in which it differs from the Workflow it began as: added, left out, taken out, switched on, changed, or with other ways. The strip of a run counts them ("3 changes"), and a press opens the list at the right over the canvas: each node with what happened to it, who did it (you, Kong, the node whose session did it, else the chat by name), their reason, and when. One button puts the node back to what the run began with; "From now on" writes that one change into the Workflow as its next version, after which the line says "In the Workflow". A press on a name brings the node into view. For a run of a Workflow that comes with Kong the change goes into the version the run's project has of it, and the list says so; a run of one of Kong's without a project offers "Keep as a Workflow" instead, and one whose Workflow is gone says so. The panel of a node that asks for the user's yes lists the changes too, the part a task or a chat shows of its run says them in one line over the answers, and the phone has that line under its small map and the list as a sheet. An agent sees the same under `differs_from_workflow` when it reads a run, puts a node back with `restore`, and takes a change into the Workflow with `save_template`, `run`, and `node`.
- **Where a Workflow counts** (4.2; the rules in `internal/agentsvc/flow/module.go`, the app in `internal/ui/workflows/place.go` and `scope.go`). A chip beside the name says it: every project, or one. For one of Kong's its menu gives a project its own version or leads to the one that is there; one of the user's own is moved. The phone has neither the chip nor the line in the menu: the user wanted that list of projects gone there (2026-12-28). A change on the canvas of one of Kong's asks at the top of the canvas: only in the project a new chat goes to, in every project, or undo. Where the Workflow is started in a project the version runs, from the app, a task, a chat, and the tool alike. An agent makes one with `save_template`, `workflow`, and `project_id`, and `find` shows what it is a version of.
- **Learning** (4.4; the rules in `internal/agentsvc/flow/habit.go`, the app in `internal/ui/workflows/fits.go`). When three runs of a Workflow made the same change, every run that made it says so: the count in its strip gets a dot, and the change in the list asks "3 runs did the same. Write it into the Workflow?" beside "From now on" and "Don't ask again". The no is kept on the Workflow's computer and holds for every run; the change can still be taken by hand. An agent reads the number as `runs` under `differs_from_workflow` and passes the user's no on with `decline`.
- **The phone page** (`internal/ui/workflows/phone.go`): the second page of the Tasks tab, reached by its name in the top bar, with the two sides of the list, the runs and the Workflows. The orb starts a run: it opens a new chat with the Workflow to begin with on, as Start in the strip of every Workflow does with that one. A run or a Workflow opens as a screen with the small map, and under it the nodes in order as cards: who works, how it stands, the last finding, and the ways back. Over all that stand the task the run is for and what the run asks, with its answers: a node that asks may be the tenth of the list. A press on a card opens the node's sheet, with the same content as the desktop's panel and its buttons. A press on the map opens the canvas, which is moved and zoomed with fingers; "Nodes" leads back to the list. A Workflow grows from the list: a button before the last End, or "Add a node after it" in a node's sheet, opens the sheet of kinds with a field for a sentence. "Add a way" in a node's sheet draws a wire to another node, and the menu of the strip takes a change back and makes it again.
- **A task handed to a Workflow** ([tasks.md](tasks.md) 8 and 10.5). The computer that runs it links the run to the task, tells it how the run stands, and moves it to the stage the run enters (`internal/agentsvc/issue_flows.go`); the chats of the nodes work on the task. The task's page has a Workflow part (`internal/ui/workflows/owner.go`, drawn through the page's host): the line that hands the task over, which opens a chat of the task with a Workflow on, and for a run its head with pause, resume, and End, a small map with named nodes, the nodes as lines, and the answers of a node that asks. The list of tasks and the timeline name the run in words of their own. An agent hands a task over with `start` and `task` of the tool. The rows, the cards, and the window of a new task hand over too (`internal/ui/issues/workflow.go`), and moving, closing, or deleting a task asks about its run there. Which task a run counts for, and what the task keeps of a run that is over, is in `internal/agentsvc/flow_task.go`.
- **Findings as tasks** (7.4): `internal/agentsvc/flow_file.go` with the record `filed`, the call `agent.flow.make_tasks`, and `internal/ui/workflows/file.go`.
- **A chat that hands its work to a Workflow** (section 7 and 4.7). The Workflow button of the message box, or `/workflow`, has the next message start a run of the chat. While the run is under way it is a line over the message box (`workflows.RenderOwner` with `Fold`, drawn through the chat's host): the Workflow, where it stands, pause, resume, and a menu with the canvas and End; a press opens it to the small map and the nodes, and a node that asks shows with its answers also while the line is shut. The chats of its nodes are in the chat's card. The computer that keeps the chat wakes it when the run asks the user, was paused by somebody else, or is over (`internal/agentsvc/flow_news.go`), and the chat shows that as a note that names the Workflow. An agent starts a run for its chat with `start` of the tool, in the user's words.
- **A scheduled task that starts a Workflow** (section 7; `internal/agentsvc/schedule_flows.go`, the app in `internal/ui/workflows/schedule.go` and the editor and list of the scheduled tasks). The editor has a Workflow field under the project: none, or one of those the project's computer has. With one the fields of a chat and "Runs on" go away, the agent and its models are those of the project's computer, and the field asks two things more: one run at a time, and which nodes that reach others go on without asking, each with a switch. The list shows the Workflow as a tag that leads to it, and for the last run where it stands now, with a link to its canvas. The strip of a run on the Workflow side names what it belongs to, a task, a chat, or a scheduled task, and leads there. An agent does the same with `workflow` and `said` of `schedule_save`: naming a Workflow or saying yes to a node needs the user's own words, as starting a run does; taking it away or switching one at a time does not.
- **A Bot that hands work to a Workflow** (section 7; `internal/agentsvc/bots_flows.go`). The Bot starts one with `work` and `workflow`, in place of a helper, when the user asks for it or by itself. Every run under way is a line above the message box, called after what it is for, with its answers where it asks; past three lines a last one leads to the Workflow side. Kong wakes the Bot when a run asks, stands still, or is over, with what the nodes said, and the Bot tells the user in its own words. The user answers on the line or in words, which the Bot passes on with `answer`. On its canvas a run names the Bot and leads to its chat.
- **A routine that starts a Workflow** (`internal/agentsvc/bots_routine_flows.go`). The editor of a routine has a Workflow field under the instruction: none, or one of the Bot's computer, with the project its runs work in and the yes ahead to nodes that reach others. The routine's page names it, and each run in its history has a tag that says where the Workflow run stands and leads to it. A Bot sets the same with `workflow` and `project` of its `routine` tool, but not the yes.
- **A node that a hive does** (3.3; the engine in `internal/agentsvc/sched/workflow/hive.go`, the hive's side in `internal/agentsvc/sched/room/node.go`). Kong opens the hive around the node's session when the run comes to the node, takes its work into the run's folder when it has finished and rests, ends it, and has the node judged. A hive that a node's session opened by itself counts the same. The node names the agents of its hive, its panel lists them and says what it waits for, and "Open the hive" leads to it.
- **Who does a node, picked on the canvas** (`internal/ui/workflows/who.go`). The panel of an Agent or Review node has "Who does it": the agent of the run, another agent with its model and effort, or the chat of an Agent node before it. An Agent node can be given to a hive there: each member is a card with its agent and a cross, and the menu under them adds one more of the lead's kind or another agent. The menu lists what the Workflow's computer has installed. An agent does the same with `who` of a node in `change` and `save_template`, and reads the hive at work under `open`.
- **Waiting for something to happen** (3.4; the types in `internal/agentproto/flow_sense.go`, what is noticed in `internal/agentsvc/flow_senses.go`, what a run makes of it in `internal/agentsvc/sched/workflow/senses.go`). A condition of the kind `event` has a `sense`, which is a trigger of Bots, and `shows`, a regular expression that what happened has to match. The loop of the Bots looks for runs too, also on a computer without a Bot, and only while a node waits. The node says on the canvas what it waits for, or why Kong cannot tell now. Its panel has the address for a call with a button that copies it, and afterwards what happened with what it brought. The sessions of the run are told the address too, so that they can give it to whatever has to report back.
- **What a run used** (8.5; the rules in `internal/agentsvc/flow/cost.go`, the counting in `internal/agentsvc/sched/workflow/cost.go`, the app in `internal/ui/workflows/cost.go`). The strip of a run shows its tokens, next to the limit where it has one. A press opens the list at the right over the canvas: the run as a whole, each node with its share and its rounds, and "Ask me at" with the number of tokens. A press on a node opens its panel, where each round has its tokens too. The menu of the strip leads to the list as well, also before anything was used. On the phone a line under the small map opens the same list as a sheet. An agent reads the same with `read` and sets the limit with `limit`, in the user's words.
- **Several computers** (8.1, 8.2; `flow_link.go`, `flow_follow.go`, `flow_tool_start.go`, and `flow_tool_elsewhere.go` in `internal/agentsvc`, `internal/agentsvc/sched/workflow/elsewhere.go`, the app in `internal/ui/workflows/computers.go`). A run is on the computer of its project. A node can name another computer: its session lives there, with that computer's agent, and works in the run's folder over Kong's network, as any chat on a project elsewhere does. A chat and a Bot start a run where their project is, show it in the same line, and are woken by it. A message box offers the Workflows of all computers and says what the scripts of one that is taken along may use. The panel of a node has its computer where the user has more than one, and a node whose computer is away can be given to another one from there. An agent does the same with `computer`, `who`, `give`, and `grants_ok` of the tool.
- **Copies for nodes side by side** (3.5; `internal/agentsvc/sched/workflow/copy.go`, Git in `internal/kongd/flow_runtime.go`).
- **Why a run is paused** is said wherever the run shows: at the foot of its canvas, under the small map on the phone, and at the task, chat, or schedule it belongs to.
- **Kong's own sentences in a run** are said in the reader's language (`agentproto.FlowWhy`, `kit.FlowWhy`): why it is paused, what a node waits for, what a fact found, and what a node may use.
- **What a run asks** (7.1; `agentproto.Flow.Decision`, the card in `internal/ui/workflows/decide.go`, the same in words in `internal/agentsvc/flow_words.go`). What a node leaves for the user is asked for and put in order in `internal/agentsvc/sched/workflow/shown.go`, the items of a plan are in `internal/agentsvc/flow/items.go`.
- **A sentence changes the drawing** (4.5; `internal/agentsvc/flow_draw.go` and `flow_draw_ops.go`, the app in `internal/ui/workflows/said.go` and `said_read.go`). `agent.flow.draw` answers with the changes and the drawing with them in it and keeps nothing; the page puts it on the canvas, over what the user did meanwhile. It goes to the computer that keeps the Workflow, or to the next in reach that has a model. The texts that come with Kong go to the model in the reader's language and come back as they are kept.
- **A run that Kong paused** has "Let the agent look at it" under the reason, which writes the question into the message box of its chat and sends nothing.
- **Words that answer** (7.2; `internal/ui/workflows/reply.go`, the message box in `internal/ui/chat/composer_answer.go`). `agent.flow.choose` has the AI provider of the settings pick one of the choices the app lists, and does nothing itself; `agent.flow.answer_in_chat` keeps the message and gives the run the answer in one step.
- **Auto** (4.7; `internal/ui/workflows/auto.go`), with the same call.
- **What came of a run** (7.3; `agentproto.Flow.Outcome`, `internal/ui/workflows/made.go`), **what a node does now** (`internal/agentsvc/flow_doing.go`), and **the notices** (`internal/agentsvc/flow_notice.go`, `flow_notices.go`), which go the way of a Bot's messages.
- **The chat beside the canvas** (4.8; `internal/agentsvc/flow_talk.go`, `internal/ui/workflows/talk.go` and `news.go`, `internal/ui/workspace/workflow_talk.go`, `internal/ui/chat/flow_talk.go`). It is a tab of the page's Right Panel. A session carries what it is about (`FlowTalk`), and its agent is told with each message. A Workflow that an agent kept names the chat (`by`) and the nodes it changed (`news`).

### 17.2 What is not there yet

- Of changing a Workflow on the canvas: the kinds Wait, Each, and Workflow in the menu, and the nodes inside an Each; the agents Kong may change to; the answers of an Ask node; when a node is needed; dragging the end of a wire to another node; trying a command; and keys for delete and undo. Nodes are painted and are not yet in the tree that screen readers read.
- Of fitting (4.3 to 4.5): the canvas of a run is not changed by hand in the app. Its nodes and wires are changed by agents and by putting a node back.
- Of chats (section 7): a chat's run is in the chat's project, on that project's computer. A run that is over leaves the line and is found on the Workflow side; the chat keeps the note that says how it ended.
- Of where a Workflow counts (4.2): a version of one of Kong's for every project is kept on one computer. The app takes it along when a run is started on another one. What starts without the app on another computer (an agent, a Bot, a scheduled task) knows only what that computer has, and runs Kong's there.
- Of tasks (section 7): a picture of a run on a computer that is out of reach at the end is left out of the task's comment. On the phone a chat that led to a run shows as an empty page under the finger that swipes back to it, and tasks that lead to tasks have no way back but the list. Nothing of this was tried with a real agent or on a real iPhone.
- A read of a computer's Workflows that failed is not tried again until the computer connects again or says that its Workflows changed. Until then a message box offers no Workflow of that computer.
- On the phone: a node that stands alone, with no way to it, is made on the desktop only, and so is where the nodes stand. The page was drawn and pressed in tests at the size of a phone, with fingers on the canvas; it was not tried on a real iPhone.
- Of rules and scripts in the app: a rule that says when a node is needed, and a rule among what a node holds on, are shown with their code and written by agents only; the panel writes the rule of a Branch or an Each and the script of a Script node. A kind of the user's own is tried in the folder of the last run of the Workflow its sheet was opened over, so it cannot be tried over a Workflow that never ran. A kind is kept on one computer: the sheet of another computer's Workflow keeps it there, and nothing copies it between computers but a run, which takes the kinds of its nodes along. An answer to a script's question carries no words of the user from the app. A trial is offered where a Workflow can be changed, not in the panel of a run. No script ran with a real agent, `kong.fetch` was not tried against a real address, and "Write the code" was tried with a stand-in for the model.
- Of several computers: a scheduled task starts Workflows of its project's computer only, and a routine those of its Bot's, where its runs stay. Learning (4.4) does not reach a Workflow of another computer, and a run that began as one offers to be kept as a Workflow of its own instead of "From now on". Nothing of this was tried between two real computers with real agents.
- Of nodes side by side: the sessions that one script starts side by side share the run's folder, with no copies between them.
- Of hives (3.3): a hive leaves no named results, since only a node's own session gives them. No hive of a run was tried with real agents.
- Of waiting for something to happen (3.4): conditions of this kind are written by agents only; the app shows them. What a sense brings is matched by a pattern and never judged in words: a review or a Branch after the wait does that. No page behind a sign-in and no app of the user was watched by a run yet, and no service outside called one.
- Of Bots (section 7): the Bot's profile lists the chats of the nodes with its other sessions and has no list of runs. No run of a Bot was tried with a real model.

### 17.3 Rules settled while building

**Starting**

- A start carries an ID of its sender. The same start that comes twice is one run, and its folder is prepared once.
- A run whose drawing has Agent or Review nodes needs a project on the computer that keeps the run.
- A node that names no agent runs on the agent of the chat the run was started from, else on the one the project used last, else on the first that is installed.
- A task has one run that is not over at a time, whoever starts it.
- A message that starts a run is kept once, by the ID the app gave it: sent again, it answers with the run it began. A new chat whose run cannot start is not kept, and what was written goes back into the message box. The files of the message go to the run with it.
- A run whose changes are kept nowhere yet carries its drawing, and still names the Workflow it is one of.

**Commands**

- Kong runs a command by itself only when the user has seen it: it stood in the drawing the user started, or the user agreed to the change that brought it. A command an agent put in waits for the user's yes; the run says so.
- Ending or pausing a run stops the commands it runs, with everything they started.
- A command marked `once` that a restart cut off is not run again without the user.

**Waiting for something to happen**

- A session or a computer that is named holds as it stands: who waits for a session that has finished has nothing to wait for. Without a name it has to happen while the node waits.
- The sessions of the run itself and the work of Bots do not count, unless the condition names them.
- A page has to show what `shows` asks for, or, without it, something else than at the first look. It is looked at every 15 minutes at most. What was seen last outlives a restart, so a change while Kong was away counts.
- A page that cannot be read is said at the node at once when it was never read, and after several failures in a row otherwise.
- A call is a record of the run as soon as it comes. So one that comes before its node waits, while the run is paused, or right before a restart is not lost. Each is taken once, by the first waiting node it fits. A call that fits none stays, and past fifty of those new ones are turned away.
- The address is shown while a node of the drawing listens for a call. A wrong key is refused, and so is a call to a run that is over.
- What happens counts for a paused run, which goes on with it later. A paused run looks at no pages.
- A node without work leaves what happened for the nodes after it, also under the name `heard`. The next session gets that and what the node before the wait left.
- A time is a condition of the kind `time` and a command one of the kind `command`; as something to happen both are refused with that hint.

**The run's folder**

- In a project with Git a run gets a worktree of its own. When it cannot be made, for whatever reason, the run does not start: it never turns up among the files the user is working on instead. Where there is no Git, or no commit yet, a run works in the project's folder. A start that insists on a folder of its own is refused there.
- The worktree of a run that is not over is kept from the sweep that takes unused worktrees away.
- When Kong released the folder meanwhile, it is brought back from the run's branch before a command runs or a snapshot is taken. A folder that cannot be brought back pauses the run, and the run says why.
- Snapshots are commits that no branch points at, named under `refs/kong/flows/<run's name>/`. Taking one changes neither the files nor what is staged.
- Starting over puts the folder back to a snapshot and keeps what that drops as another snapshot. It is refused while a turn still works in the folder.

**Copies for nodes side by side**

- Whether a node gets a copy is read from the drawing when it begins: another node that may change files lies on a way that parted from its own at the same exit and has not met it again. Agent nodes, Workflows as nodes, Each, and scripts that may write files or run commands count as such; a node that is switched off does not. The entries of an Each that runs them at the same time count as beside each other.
- The copy is a worktree on the branch `<the run's branch>-<the node>`. A next round goes on in it. After starting over there is a new one, whose branch ends in `-over1` and so on, and the one before stays as it was.
- Before a copy is made or brought up, and before it is merged, Kong commits what lies uncommitted in the run's folder and in the copy.
- The merge comes after the turn that said "done" and before the first condition. It waits while a turn or a command works in the run's folder, and is tried again after a minute; a command that is due during a merge begins after it. What a hive made goes in by the same rule.
- After a conflict the run's folder is as before, and the session is woken in the same round: it merges the run's branch in its copy, resolves, and says done again. When the same files are in conflict a second time the user is asked.
- A node that could not go on and that the user counts as passed has its work merged then; when it does not merge, counting it as passed is refused with the files.
- A copy is kept from the sweep like the run's folder while the run is not over, and goes by its chat afterwards.
- What Kong records about one way counts whatever happens on the ways beside it at the same moment: only a change to the node itself stops it. A session is woken only once it is recorded that it does the node.

**Several computers**

- A run is on the computer of its project. That is the one a start names, else that of the chat it belongs to, else that of its task. A Bot's chat has no project: on another computer than the Bot's its nodes work with the agent of that computer.
- The session of a node is on the computer of its agent. That computer asks the run for the brief when a turn begins, and tells it how the turn ended, as a note that arrives once and in order, also after either of the two was off. While the run's computer cannot be reached the turn waits a while and then does not start.
- What the session of a node says with the `flow` tool goes to the computer of the run. What the user said is looked up where the chat is.
- A computer that is out of reach counts as away from the first moment Kong saw it so. When it is back within the 30 minutes nothing has happened to the node.
- Giving a node to another computer ends the turn there and starts a session on the new one with the same brief. What was done stays, because the files are with the run.
- A Workflow that goes along carries the Workflows and the kinds of nodes inside it. The run keeps in mind which computer has the Workflow, and its strip leads there.
- A start on another computer that is not answered within a minute has failed and says so.

**Removing a run**

- Only a run that is over can be removed, and a run inside a node goes with its run.
- Its snapshots go. Its folder goes only when no chat was ever put into it and nothing in it is uncommitted. Its branch always stays.

**Moving by hand**

- Sending a run back calls off what is under way behind that node and on the way to it; ways beside it go on.
- "Again" and "count as passed" take a judgement back only while the run still does what that judgement started. After anybody sent it elsewhere on that way, the judgement is history.
- Start, End, and Join nodes cannot be switched off. Ways that part must meet at a Join before a node that needs them all; a drawing where they do not carries the mark `meet`.
- Kong pauses, resumes, and ends the runs inside a node together with their run.
- Work that runs again clears what the run was waiting for.

**The Workflow side**

- A drawing whose nodes all lie at one point has no places of its own: the canvas lays it out, and again whenever a node comes, goes, or changes its size. The Workflows that come with Kong are such drawings. X and Y of a node are places somebody gave by hand.
- The first view shows all of it where that can be read, which is at 80% or more. Else it shows, at 80%, the part a run is at, or where a Workflow begins. A node an agent changed elsewhere does not draw the first view to itself. A change that comes while the user watches is brought into sight.
- The view goes along with a run while the user watches it: when the node the run left was in sight, the node it came to is brought in. A picked node keeps the view, because the user reads its panel.
- When the canvas loses room, as it does when a chat opens beside it or the window is made smaller, the picked node, else the node the run is at, stays whole in sight if it was. A view the user moved elsewhere stays.
- Picking a node moves the view by as little as shows it whole, clear of the edges and of its panel. The panel stands at the right over the canvas.
- The card that sends a run back shows both ends of that way above itself, never larger than the zoom the user had, and lights that way. When it closes, the view returns to where it was; after the run went back, to the node it went back to.
- The chip in a run's strip says where the run stands, and a press on it brings that node into view.
- The strip of a run keeps the buttons and where the run stands. What else it says (its Workflow, the tokens, how many changes) comes only where there is room.
- A node keeps room for its name. That a run just added or changed it goes before how long it has worked, and both before its round, which its panel says too. The place where ways meet is as wide as the dots of its ways need, also after one more came. The answer a way forward stands for shows whole: its two nodes stand far enough apart for it, and it lies over every wire that crosses there.
- Every menu of the side looks alike (`menu.go`), whether a button opens it or the other button of the mouse on a row, and also on the list where that is itself open under a button. On a phone they are sheets from below. The menus in the editors of a schedule and a routine are those of these editors.
- The picked node, the wires of a picked node, and its mark on the small map take the colour of the text. The accent reads as an error beside the amber of the ways back.
- A paused run shows the node that worked as paused, with no moving light. A node that asks leaves out the exit tag that repeats its answer button. The panel leaves out a kind that the name or the doer already says.
- A visit records the agent its session runs on, and the node shows that agent.
- A finding of a condition says that it is one and which. The app words it in the reader's language; the server sends no sentence for it.
- The page opens on a run that is under way, one that waits for the user before the others, else on the Workflow to start next, and the list stands on that side. On a phone it opens on the runs where there are any. The project in which a run started last stands first; projects without a run follow, those of the computer the app runs on before the others, by name.
- A run is called after its chat, its task, or its schedule, and a Bot's by a name of its own. A line of the list names the project, the Workflow, and the node, and says how long ago a run under way was started and one that is over ended. Ticks stand only for a run that is not over.
- A start on the page names the Workflow itself and not the version of it that shows, so that the project of the chat says which version runs, also after the user turns the chat to another project. A change that still waits for where it counts is the exception: that start runs what is on the canvas.
- While a Workflow does not add up it cannot be started: Start in the strip is off, and the marks beside it say what is to be put right.
- After a start the app stays in the chat, where the run is the line over the message box. A Workflow shows no small map, a run does.
- Going back and forward in the app keeps what the page showed: a run, or a Workflow of a computer. What the page chooses by itself, when it opens and when what it showed is gone, names the place the history is at and adds no step.
- A node's chat opens beside the canvas; in a window as narrow as a phone it is a page of its own.
- Under a window bar that has the title, the page keeps a strip of its own for the name, the state, and the buttons. A strip under 560 wide leaves out the Workflow's name and shows the buttons as icons.
- `flow.Act` in the rules turns what the user or an agent does to a run into records. The engine and the tests' stand-ins for a computer use the same function.

**On the phone**

- The list is a page of the Tasks tab and keeps the four tabs. A run or a Workflow is a screen over them. Going back from it returns to the screen it was opened from, else to the tab the user was on; nothing switches tabs by itself.
- **The phone remembers what led to what** (`internal/ui/workspace/phone_way.go`): a task that opened a run, a run that opened its task or the chat of a node, a chat that opened its run. Going back goes that way step by step, and a screen the user came through already is gone back to, not opened once more on top. Opening anything from a tab begins anew. The page below shows under the finger that swipes, and the screens slide as from the list.
- A screen opens on the map and the list of nodes, never on the canvas. The nodes stand in the order of the drawing, left to right and then top to bottom.
- A node that asks has its answers on its card and at the foot of its sheet, where they stay in view. The chip in the strip opens the sheet of the node the run stands at.
- Sending a run back is done on the canvas, where both ends of the way show: choosing it in a sheet closes the sheet and opens the canvas with the card.
- The canvas of a phone changes nothing: a finger that starts on a node moves the view, a tap on a node opens its sheet, and no exit or wire answers a finger. One finger moves the view there, so it cannot also move a node, and a move would make a new version. Its corner has zooming, fitting, back, and forward.
- A change is taken back and made again from the menu of the strip, since the list has no corner.
- A sheet raises no keyboard when it opens. The sheet of kinds has the field for a sentence over the kinds.
- The Start of a Workflow is the button in its strip and no card among the nodes. The question where a change counts stands above the list of nodes.
- A window as narrow as a phone on the desktop shows the same screens. A run or Workflow that goes away while its screen shows returns to the list.

**The column of sides**

- Workflow is the fourth of five sides, between Tasks and the scheduled tasks. A window too low for the five sides and the seven buttons under them at 32 points has all of them at 28 (`kit.SideColumnTile`), so that none is cut off; touch screens keep their size.

**Changing a Workflow on the canvas**

- A change shows at once and its computer keeps it as the next version, one version at a time: what changes while one is on its way goes with the next. A change the computer refuses is taken back from the canvas, and the user is told why. On a computer out of reach nothing can be changed.
- A change to one of Kong's Workflows stays on the canvas until the user says where it counts. The strip over the canvas asks with the change in a few words, the list says that it waits, a run started under that canvas runs with it, and looking at something else keeps it while the app runs. Moving nodes asks nothing and is kept nowhere. The answer keeps it as a version, and the page goes on with that one at the same step of the app's history; where there is such a version already the change is its next.
- The question stands in the middle over the canvas, beside an open panel. Without the room it goes over the panel, which then begins under it.
- Undo and redo walk the changes made since the page showed the Workflow. Each is a version of its own.
- Dragging a node gives every node the place it had, and so does a node that is let go in empty room. Tidying takes all places away, so the canvas lays the drawing out again.
- A node that is taken out leaves the way on whole where it had one: what led to it leads to what it led to. Its ways back go with it. A node where ways part goes with all its wires.
- A wire leads from an exit to a node, never into Start, and the same way is not drawn twice. A wire to a node the source is reached from is a way back and leaves by the first exit that fails; any other leaves by the first exit that holds. Of several such exits the first without a wire is taken.
- A press on an exit asks what comes next: the new node goes between the node and its one next node, else behind it. The plus on a wire puts a node into it; End is not offered there. In a drawing with places the node behind moves on with all that follows.
- Without a model a sentence written into the menu makes an Agent node that is told the sentence and named by its first words.
- A node added from the corner stands in the middle of the view, or under what stands there.
- A new node is called after its kind with a number, as `check-1`. A wire is called `from-exit-to`.
- The app finds the marks with the function the server uses (`FlowDrawing.Marks`) and words them by their code in the reader's language. A Workflow with marks cannot be started: the strip says the one thing to put right, or how many, and a press goes to the first.
- What is written into a field counts when the field is left, on Return in a field of one line, and when its panel or page goes away with the text still in it. An empty name is not taken. A command that is emptied is taken away.
- A way back shows a field for its reason only where its exit has several ways, or the way has a reason. An exit no wire leaves says what a run does there by itself (the defaults of 6.5).
- A wire does not change to an exit by which another wire leads to the same node.
- "Add a way" in the panel of a node names the nodes a wire can lead to, with the exit it would leave by: every node but Start, the node itself, and one that way leads to already. It follows the rule of a pulled wire.
- In the app's texts "node" is a step of a Workflow. The rule that keeps the word from meaning a device (`locales/device_words_test.go`) lets it stand in the texts of Workflow alone.
- The words of a Workflow that comes with Kong are kept as Kong wrote them and shown in the reader's language while they are unchanged; a copy keeps this for what the user did not change.
- A new Workflow is Start and End with a wire between, called "New Workflow", on the first computer in reach, which is the one the app runs on where that is one. A copy is called "<name> copy". Only a Workflow of the user's own is taken away, after a yes; its runs go on and its versions stay.
- The lane of a way back runs under the lowest node it joins, and moves farther only past nodes it would run through.

**Tasks**

- A run is a resource a task links, of the kind `flow`. The computer that runs it makes the link, as `works_on` and from a fact, with the first change of the run. The link is one change that counts once, so after a restart it is sent again and changes nothing, and a run the user took off the task stays off.
- The task hears how the run stands only when that changes: at work, waiting with the first line of what it asks, paused with the reason, over with the name of its end, and gone when the run was removed. A removed run is told to every task of that computer that links it.
- The task moves to the stage the run enters when it still has the run working on it and its project has a stage of that name. A run that began before Kong started moves the task when it moves on, not when Kong comes back. The change is signed by Kong and names the run.
- A session that does a node of a task's run works on the task, from a fact, and carries its seat (the run and the node). The page shows such a chat with the run and not among the chats; the run of the task itself is not among the links.
- "Hand over" opens the chat that "New chat to work on it" opens, beside the task on the desktop and as a screen of the task on the phone, with a Workflow on and the task's title in the box to be sent or written anew. The project, and by that the computer, is the one such a chat has.
- **A run started in a chat that works on a task belongs to the chat and counts for the task** (`FlowOwner.Task`): it is the line over that chat's message box and wakes the chat, and the task links it, follows its stage, shows it on its page, and has no other run meanwhile. The chats of its nodes belong to the chat and work on the task. An agent of such a chat that starts one does the same. A run a schedule or an agent elsewhere starts for a task by name belongs to the task itself.
- **The task's own computer keeps the stage.** The computer of the run sends the name of the stage it entered, and that of the task finds the project's spelling of it and sees whether the run still works on the task. Decided where the run is, the stage was lost when the link had not yet come back.
- **What a run made is one comment by Kong**, named after the run: the sentence the user was shown, what was done with it, and the pictures, which are copied to the task. It is sent once for each end. The line of the timeline that says the run is over is left out right before it.
- **"Is this task done?"** shows on the task once a run for it came to its end by itself and nothing works on it any more, as for a merged request. "Not now" is kept, for all that had finished by then.
- **Moving a card** offers the run only stages it has been at (`FlowSummary.Stages`). A stage ahead of the run, or one it never was at, changes the task alone, and a notice says so with Undo. Several tasks moved at once are asked about together.
- **An agent that moves a task** through its tool changes the task alone. It sends the run back with `back` and `stage`.
- The question before ending a run and the one before taking a Workflow away are drawn once for the whole app, over any side.
- An answer that sends a run back along a drawn way is given on the canvas: the task turns to the Workflow side and the card that names the way opens there. Every other answer is given on the task.
- The task's part shows the first run that is not over with its nodes, and the last three that are over as lines. A closed task and one out of reach offer no new run.
- The small map names its nodes when a box is at least 44 by 18 points; smaller boxes stay blocks, as on the phone's page.
- The name of a Workflow that comes with Kong, the name of its end, and what it asks show in the reader's language on the task too: in the part, the list, the links, and the timeline.
- The tests of the app let the computer answer for its Workflows before the tasks are read (`serveFlows` before `serveTasks`), because a task asks for the runs it links.

**Chats**

- A chat can own a run when it works by itself (`Session.FlowOwner`): it is no side chat, no subagent, no member of a hive it does not lead, and it does no node of a run. In a Bot's chat, and for a helper of a Bot, the Bot is the owner. Any other chat shows no line and offers no Workflow.
- The button puts a Workflow on for the next message only. It takes the place of a hive that was being put together, and a hive that is put on takes its place. Escape, or Off in its menu, takes it off. In a Bot's chat there is neither the button nor `/workflow`.
- The Workflow it begins with is the one the project's last run was, else the one started last, else the first of Kong's. The menu lists the project's own first, then the user's, then Kong's.
- A new chat with a Workflow on works in a new worktree unless the user picks something else with its Worktree chip. In a chat that goes on the panel behind the button has one switch for it, on at first (`internal/ui/chat/composer_flow_menu.go`).
- The run lives where the chat's project does. A node that names no agent works on the agent, the model, and the permissions the message box was set to.
- After a start from a chat the app stays in the chat. The message stands in it as the user's, and cannot be taken back or rolled back to, since no turn of the agent has it.
- The line stands over the message box, under the line of a Goal. It shows the one run that is not over. Opened, the map and the nodes scroll within 380 points, so the messages keep room. Which lines are open is kept for each pane and run while the app runs.
- A node that asks shows on the shut line with its answers, because that is what the user came for. An answer that sends the run back along a drawn way is given on the canvas, as on a task.
- The chat is woken with a system event of the kind `flow_wake`, which waits its turn while the chat works. It is woken when the run asks the user, when it was paused by anybody but the user or the chat itself, and when it is over; once for each such stand, and again only when the run asks anew. What the user or the chat itself did to the run wakes nobody. A run that already stood so when Kong started is not told again. Only the computer that keeps the chat wakes it.
- The wake tells the agent to say briefly what is asked or what came of it, to pass on an answer only in the user's own words, and never to answer for them.
- In the chat the wake reads "Workflow" with the name of the Workflow, and beside it the node the run stands at or the end it reached, in the reader's language.
- The words of the Workflows that come with Kong are one table in kit (`kit.FlowWord`), so that the Workflow side, a task, and a chat say them alike.
- The session of a node of a chat's run is started under the chat (`flow_node`, spawned by the chat), and the list of chats shows it there.

**Bots**

- The owner of a run is the Bot, and the run says whether the user asked for it or the Bot began it by itself, with the routine where there was one. A run a Bot's helper starts belongs to the Bot in the same way. A task that is named stays the owner.
- What a Bot starts for the user carries the message it is for, whole (up to 8,000 characters), beside the Bot's own words of the task.
- A Bot passes on an answer only in a turn the user directs: their last message goes along as the answer, and as the words Kong keeps for it. An answer to a run that asks nothing, or an exit it does not have, is refused with those it takes. A paused run takes `resume` the same way.
- The Bot is woken like a chat (above): for each stand once. News of a run the user asked for is told. News of one it began by itself is for it to judge: it decides with `say` what the user hears, and when.
- What the nodes said reaches the Bot as a digest: the last word of each node, cut, the newest kept when all of it is too long.
- The chats of the nodes are the Bot's work: hidden from the list of sessions, with the Bot's rules, on its agent, without the tools with which helpers speak to the user. Their permissions are never looser than the Bot's: when the user makes the Bot stricter they follow at once, and when they loosen it, they do not.
- A run the Bot began by itself, or its routine, works at the effort of the Bot's own work.
- A routine's run ends with its Workflow run and fails when that was stopped; a run that cannot start fails, and the user is told why. After a restart of Kong the routine finds the run it had begun and starts no second one. The run is asked for what the instruction says, with what happened when something other than the clock started it.
- Giving a routine another Workflow drops the yes that was given for the old one's nodes, for the app and for the Bot alike.
- `kong_api` refuses a routine or a scheduled task that carries a yes ahead.
- A Bot's run keeps a name of its own, from the first line of what is wanted, because a Bot has many.

**Hives**

- Only an Agent node is given to a hive; on any other kind the drawing carries the mark `hive`. A member that names no agent is another of the lead's, with its model.
- The goal of the hive is the node's work with what a session of the node would be told: what is wanted, the plan, what the node holds on, what the nodes before left, and what is still open. The lead is told apart from it that it does a node of a run, that the node is done when the hive is, and how to say that it cannot be done.
- The lead cannot call the node `done` while its hive stands. `stuck` it can say, and the hive ends when the run leaves the node.
- The hive's work is taken when it has finished and nobody in it is in a turn any more. Its conclusion, up to 4,000 characters, is what the node passes on.
- A run without a folder of its own lets the hive share that folder; one with a worktree gives its members copies on branches of their own.
- What is uncommitted in a run's own worktree is committed by Kong, on the run's branch, before a hive starts from it and before its work comes in. A folder that is not the run's own is never committed to.
- When the run's folder changed meanwhile and the two do not merge, the hive gets a task to bring the run's work in, and finishes again. When the folder is busy, Kong tries again after a minute. Anything else that keeps the work out waits for the user, and the node says why.
- A hive that was ended before it finished, by hand or because the run went elsewhere, leaves the node to its lead. What its members had merged stays on its branch, and the next session or hive of the node is told which one. After starting over it is not named.
- A hive that the judge of a Review node opened ends when it has finished, and the judge is woken with its conclusion to give the verdict itself.
- A hive that asks the user, or was paused by hand, makes its node wait, with a link to it. Pausing the run pauses its hive; the hive goes on with the run.

**Sentences**

- Records keep Kong's sentences in English, as agents read them, each made from one table with its parts filled in. The app finds the sentence in the table again and says it in the reader's language; one it does not know, such as the text of an error, shows as it is.
- Something Kong itself paused always has a reason. A node of a paused run says "Paused" everywhere, and never that it works.

**Rules and scripts**

- The engine of runs reaches the script engine through a port (`Rules`). A Kong without it says that it works out no rules and runs no scripts.
- A rule reads `round`, `wanted`, `item`, `files`, `changes` (the same files with how many lines came and went, new files counted too), `findings`, and `nodes`, and answers at once: it cannot wait. What it was handed is kept with its decision, as JSON, when that is no longer than 64 KB; a trial reads it there, and neither the state of a run nor the run as it is shown carries it.
- A rule that has its words and no code yet counts as missing, and its node is marked.
- Every call of a script is two records: that it was made, and what came back. The order in which the script heard the answers is kept with them, so that running it again hands them over in that order. What comes in from outside before the script hears it, the user's answer or what a session said, is kept on the call.
- What a script is handed (`flow`) is worked out once and kept with its work: what a rule reads, and `before` (what the node before it wrote, as an agent would be told it), `fields`, `address`, and `since`.
- Of what a browser has a script gets `URL` and `URLSearchParams`, which only read a text (`internal/agentsvc/flow/script`). There is no `fetch`, no clock, and no stream but what `kong` gives.
- The names a script reads are checked when it is written in words, by an agent, or for a node of the user's own (`CheckNames`): one that is not there, of the language, of `flow`, or of `kong`, is refused with the names there are, and so is reading an answer of `kong.fetch` as a browser would. Such a script used to fail where it came to the name, or to go on with nothing.
- A script that was changed while it ran fails, and says to run the node again.
- An exit a script names that its node does not have fails the node. A failing exit carries the script's text as a finding. A script that is stopped for another reason than its own failure leaves its node stuck, which asks.
- More than 600 calls within a minute end a script: a loop that looks again waits first. Nothing limits how long a script runs.
- **Grants.** Commands by their exact text, by `*`, or by a beginning that ends in `*`; a command granted by its beginning runs one program and may not go on to another (`;`, `&`, `|`, `<`, `>`, a backtick, a new line, `$(`). Files only inside the run's folder, never under `.git`, 200 KB a file, 2000 entries a list. Addresses by host, host and port, `*.name`, or `*`; http and https only; a redirect only to a granted host; 200 KB an answer; a request that changes something is not sent a second time after a restart. A command with `once` is not run a second time after a restart. The task, a message, and sessions by the name or ID of a computer, `this`, or `*`.
- **Trust.** A script an agent put in or changed runs only after the user's yes when it has any grant, and the yes names the grants. A node of the user's own kind an agent put in always asks. A script without grants needs no yes. A yes to a script's own question is no yes to the drawing.
- **`kong.ask`** waits for the user with answers of its own, yes and no when it names none. Questions asked side by side are put one at a time, in the order the script asked them. `kong.wait` counts from the time its call was recorded. `kong.agent` starts a session that says done, stuck, or its verdict through the `flow` tool; one that ends two turns without it counts as silent. `kong.tell` is a comment on the run's task, a note that wakes the chat the run belongs to, or stays with the node when the run has neither.
- **A run keeps its own copy of a kind of node.** When a run starts and when it is changed, each node of the user's own kind takes the script, the grants, the exits, and the defaults of its fields from the kind as it is then. Changing or deleting the kind afterwards does not touch the run. A node whose kind is not on this computer keeps the script it carries; one without a script is refused. A kind has field IDs and exit IDs that are there and differ, and a script that can be read.
- **Trials.** A rule is tried over what the run knows now and over what earlier decisions at its node were handed, in up to 6 runs of the Workflow, newest first, 20 cases at most; beside each stands what was decided then. A script is tried once in the folder of a run; for a Workflow, in the folder of its run that began last, with the node as the Workflow has it now, and a Workflow that never ran says so. A rule needs no run: it is also held against every file of the project (`flow_picks.go`; about 5000 files in 20 ms), and the trial names the folders it takes whole and else what it takes in them, three at most. A trial keeps nothing in the run. Commands, files, a request that only reads, and reading the task are done; a question, a message, a comment, a session, a wait, a command with `once`, and a request that changes something are left out, marked, and answer as if they had gone well. Grants hold in a trial too, and it ends after 500 calls. An agent tries a script that may use something only in the user's words, or after their yes in the run.
- **Code from words.** In the app the user writes the sentence, and once they leave it the AI provider of the Workflow's computer writes the code under it (`agent.flow.write`); words that went on meanwhile have it written once more. A rule is tried right after, and the first four decisions it would have made show. "Write again" does it once more. Without a model in reach the button is "Write the code". The model is told how rules and scripts are written, the node, its exits, the other nodes, the words, and the code as it is. It is also told where the files of the project are, so that a rule about the interface names the folder that is there. Kong does not take the code on trust (`flow_write.go`): the model gives examples of what its words mean beside the rule, Kong works the rule out for each, and one that does not agree, names an exit that is not there, or reads nothing goes back, twice at the most. A rule that takes no file of the project goes back once, since the project may have none of what the words name. When the examples and the rule still do not agree and the rule takes files, it stands: the words leave it open, and the user sees what it takes. So does a script that is a function nobody calls, or that leaves by an exit that is not there. What a script is granted of the files, the task, and messages is read from its code; commands, addresses, and computers the model names, and the panel lists all of it. A node of the user's own that would reach every address goes back once. When no code can do it the answer is why (`cannot`), and `agent.flow.draw` for `judge` puts a node in its place that can: Kong moves the wires. The call itself keeps nothing. A computer without an AI provider says so. In a chat the agent writes the code itself.
- **In the panel.** The words stand first and the code folded under them; it opens by itself only where the user asked for it with the button. A command among the conditions stands under the words that say what it proves, and the canvas shows those words. The steps of a script are said in words (`steps.go`). A new Branch parts into "Yes" and "Otherwise": a rule that gives true takes the first exit and one that gives false the last. An exit gets its ID from its first name and keeps it when it is renamed; taking an exit away takes its wires. What a script may use is a list in which each entry can be taken away, and "Allow more" grants one more.
- **Nodes of the user's own.** A kind has a name and a script that can be read; a mark that is one of `code`, `bolt`, `tag`, `box`, `doc`, `globe`, `link`, `key`, `bell`, `clock`, `flask`, `send`, or none, which shows as `code`; fields whose kind is text, lines, choice, or switch, where a choice names what can be chosen and holds one of that or nothing at first, and a switch holds `true` or nothing. A field without a name goes by its ID. Anything else is refused, for the app and for an agent alike. In the sheet a field gets its ID from its name (letters and digits joined by `_`, `field` where the name gives none or begins with a digit, a number behind it where another field has it) and keeps it when it is renamed. A field without a name is not kept. The first of a choice's options is what it holds at first.
- **Keeping a kind.** The sheet says what is still missing only after "Keep" was pressed, and stops saying it once it is there: a name, code, something to choose from in a choice. A kind is kept first and the Workflow after it. A node made from the menu comes onto the canvas where it was asked for. A Script node becomes one of the kind and keeps its name. When a kind is changed, the nodes of it on the canvas under the sheet take its script, its grants, missing exits, and the first values of new fields, and that is one version of the Workflow; nothing is saved when nothing differs. Other Workflows take the kind's new version the next time they are saved, and a run keeps the one it began with. What a node filled in stays.
- **Taking a kind out of the menu** asks once more where the button stood. Nodes made from it keep their script and are Script nodes from then on.
- **Writing and trying a kind.** The script in the sheet is a node of its own that belongs to no Workflow, so nothing of it is saved until "Keep". "Write the code" tells the model the fields with their IDs, what each takes, and what it holds at first. A trial hands the script the fields as they are at first and the exits the sheet has.
- **Versions.** Every change to a Workflow is a version, and a version says what changed in it: the app writes that as one of a fixed set of sentences, which are shown in the reader's language, and an agent's own words are shown as written. Bringing a version back copies its nodes and wires into a new version, so no version is lost or rewritten, and it is undone like any other change. While an older version is looked at, the Workflow cannot be changed or started, and the page does not take the newest from its computer. Escape and the cross lead back to the newest. A Workflow that comes with Kong has no versions: a change to it makes a copy. `read` names 30 versions at most, newest first, and says when there are more.
- **A run kept as a Workflow** is called "<name> copy", after the run, and lives on the run's computer. It takes the nodes and wires the run has now, with what agents and the user changed in it. The run goes on and stays what it was started from.
- **What counts as a difference.** A run keeps the drawing it began as, and its difference is worked out a node at a time. A node was added; left out (switched off) or taken out; switched on, where the Workflow leaves it out; changed, when anything it says differs, while where it lies does not count; or has other ways, when only the wires that leave it differ. One node has one difference: the first of these that fits. The list has the run's nodes in their order, then those that were taken out. Each difference carries who made the last change that made it what it is, their reason, and when.
- **Whose wire it is.** A wire belongs to the difference of one node only, so that each node can be put back or taken over alone. The wire to a node that came, and the wire it took the place of, belong to that node. The wire that leads around a node that went, and the wires that went with it, belong to that node. What is left are the ways of the node a wire leaves.
- **Putting a node back** undoes its one difference in the run: a node that came is taken out and the row joined again, one that went comes back with its wires, one left out is switched on, a changed one says again what it said, and its ways lead where they led. Where nodes next to each other went, each is put back alone and in any order: the row is joined over those still missing, and the next one undoes that join. A change after which the drawing would not add up is refused, with what would be wrong. A node that is as the run began with it has nothing to put back.
- **What the user put in stays.** A node the user added, switched on, or put back in this run is theirs. An agent's change that takes it out or switches it off is refused unless it carries the user's words, which Kong looks up in the chat like every "when the user said so". The user's own press is never refused. This is asked when a change is written, so a record that is there is never refused when it is read again.
- **From now on** carries one node's difference into the Workflow the run began as, as it is now: an added node comes in with its wires (under another ID where its own is taken), a node that went is taken out and the row joined by the run's own wire around it, a changed node takes what it says and keeps where it lies. A node is found by its ID when kind and name are the same there, else by kind and name. The version says where it came from ("From a run: added Deploy to test."), which the list of versions shows in the reader's language. When the Workflow has the change already the line says so and nothing is offered. A Workflow that comes with Kong is not changed this way: the change goes into the own version the run's project has of it. The first change makes that version, as Kong has the Workflow, and is its next. A run of one of Kong's that has no project has nowhere to put a change and is kept as a Workflow of the user's own instead. A Workflow that was taken out of the list takes nothing. A change that leaves the Workflow not adding up is kept, as any change on the canvas is, and the list says that the Workflow needs a look.
- **A version** names the Workflow it is a version of, and its project, or no project when it is for all of them. Only one of Kong's has a version for all projects: one of the user's own is changed itself. That Workflow is on the same computer and counts everywhere: a version of a version is refused. A project has one version of a Workflow at most, and there is one for all projects at most: a second is refused, and the tool, asked for one again, changes the one that is there. It stays with its Workflow and where it counts in every later version, until the user moves it. A run started from the Workflow, with no version number, runs the project's version, else the one for all projects, and notes that one as what it came from; a run that asks for a version number, or for the project's version itself, gets what it asks for. By its name the tool means the Workflow, and a project's version is named by its ID. Where a task or a chat picks a Workflow the versions are not listed, since the Workflow stands for them. A copy of a project's version is a Workflow of that project that stands in for no other. The project is shown under the name it has now. When the Workflow is taken out of the list, its projects' versions stay as Workflows of their projects.
- **What counts as the same change** (4.4). Changes are told apart by what was done to which node: a node of that kind and name was added (case and spacing of the name do not count), that node was left out, that node was switched on, or that node says exactly this now, its ways included. The runs of a Workflow of the user's own count together, in whichever project they ran; the runs of one of Kong's count for each project alone, because their changes go to that project's version. The newest ten runs are looked at, a run counts once however often it made the change, and three runs make an offer. What the Workflow has by now is not offered, and neither is what the user said no to. Kong counts from the records each time a run is shown: no model looks for it, and nothing is kept but a no.
- **A no** is kept by the Workflow the run began as, the project where that is one of Kong's, and the change. It holds for every run and over a restart, and it stops the asking only: "From now on" still takes the change. It tells the clients that the Workflows of the computer changed, so that the other runs that showed the offer are read again. A run of one of Kong's Workflows without a project is offered nothing, because nothing could take it.
- **The list of changes in the app.** It stands where a node's panel stands, so a picked node and the card that sends work back come before it, and Escape or the cross shuts it. In a narrow window and on the phone it is a sheet. The strip shows the count only while there is something to list. A run that is over keeps its list: a node can still be put back, which counts when the run is gone back into, and a change can still be taken into the Workflow. Nothing is offered while the run's computer is away.
- **The menu of kinds** keeps the sentence at its top and scrolls the kinds under it where they are more than the canvas is high; so on the phone. A name too long for a line is cut.
- **A script's question.** The node's face shows the question over its answers, three at most; with more it shows two and "More", which opens the panel with all of them. The names of the answers are the script's own and are shown as written. Under a round the panel lists the calls of its script, open while it runs, and the end of its log.
- **Scheduled tasks** (7).
  - The computer that keeps the schedule asks the one of its project to start the run, with a call of its own (`session.scheduled_flow`): a Kong that knows no Workflows refuses it instead of starting a chat. The app offers none where the schedule or its project is kept by such a Kong.
  - The run belongs to the schedule, and to the schedule's task where it has one: then it is a hand-over of that task, linked to it and moving its stage. Kong is its author, by the schedule's name.
  - Every time a schedule comes due has an ID of its own, which is also the change ID of the run, so a start that is asked for again begins nothing twice, and two webhooks within one second are two runs.
  - "One run at a time" looks at the runs of this schedule that are not over. A time that finds one is noted as skipped and keeps the link to that run. A start by hand or by a webhook gets the reason as its error, and the schedule stands as before.
  - The folder follows the schedule: a worktree of the run's own from the branch it names, the folder of the project, or a checkout that is there. A run that cannot have its checkout does not start.
  - What a schedule was set to stays when it cannot be looked up: the time comes, the run says why it does not start, and the editor says that the Workflow is gone. A yes to a node the Workflow does not have, or that reaches nobody, is dropped on saving.
  - A schedule of a project with its own version of the Workflow runs that one (4.2), and its editor shows the nodes of that one.
  - The chats of the nodes are not the schedule's: none is bound to it, and its note about a settled chat is not used.

### 17.4 Tried live

On 2026-12-27, on a throwaway Kong server with its own data, real Codex sessions (a small model, never Claude), and a toy Git project. Each run was Start, Build (a session), Check (commands Kong runs), Review (another session, read only), End.

| Tried | What happened |
| --- | --- |
| A plain run | Ended in about 50 seconds. The work stayed in the run's worktree; the project's folder was untouched. |
| Sent back by hand after it had ended, with one sentence | The same Build session got the sentence as its finding, changed the work, and Check and the same reviewer judged again. Round 2, ended. |
| A check that fails once | Its output went back to the same Build session as the finding; the second round passed. |
| The server killed while Build worked, then started again | Kong woke the session, it finished, and the run went on to its end. Tried a second time with the kill between "done" and the move: the same. |
| The agent's account at its usage limit | The node waits and shows the agent's own message. Going on by itself after the reset is left to Kong's recovery for sessions and was not seen: the reset lay days ahead. |
| `kong flow find`, `end`, `back`, and the calls of the app | As described. Removing a run took its snapshots, kept the folder a chat had been put into, and kept the branch. |

On 2026-12-29 again, after the parts of 4.7, 4.8, 5.1, and 7.1 to 7.3 were built: the smallest Codex model on the list, a toy project, and the messages of the user in Chinese. The first try failed, and this is what it changed.

| Tried | What happened |
| --- | --- |
| A new Workflow from one sentence, as first built | Nothing useful. The agent wrote `edges` for wires and `task` for work, Kong passed over both and said it was kept, and three broken Workflows stood in the list. Since then the agent is told how a drawing is written, unknown words are refused, and one that does not add up is not kept. |
| The same sentence afterwards | Right within about 40 seconds, with one correction by Kong on the way: change, the project's own test command as a check, another session that reviews, the user's yes, and the merge. A second one, about the mail of every morning, was right too; the agent offered eight o'clock and set the scheduled task on the user's yes. |
| A change by one sentence | "Two sessions review at the same time, one the logic, one how clean it is" made two reviews side by side and a Join. "Let me choose which ones to answer first" put a question in front of the drafts. A step added to Development became the version for every project. |
| Development from plan to merge | The plan came with items and proofs. One sentence sent it back, and the next plan had it. The reviewer found that the text to delete was shown after the deletion and not before, the work went back once, and one yes accepted and merged it. |
| A run changed from its chat | "One more session that looks whether there is a test for it" added a review and sent the run there; it found that there was none, the work went back, and the user was asked again. |
| What the sentences say | As first built, one named files and a test command and told of the last round only. Since Kong hands such a sentence back: "An empty list now says that there are no notes; with notes it looks as before." |
| Sentences on the canvas with a small model (`gpt-6-luna`, low effort), 2026-12-29 | Eleven changes to Development, said in Chinese and English. At first six were right: "the code must have nothing suspicious" became a rule that is always false, "write the tests first" a node behind Build, two reviews at the same time ran one after the other, and an agent and a model were made up. Since then the model is told how such things are done, reads the drawing in the user's language, and has made-up names, empty rules, and doubled wires handed back. The four sentences that were least steady were then right twelve times out of twelve, in 7 to 20 seconds. Now and then it still explains instead of changing something. |
| The same again after Kong has the model look once more, 2026-12-29 | "The code must have nothing suspicious" changed the review every time. "Send it out", which says neither what nor where, had once led the run around the merge; since then it is asked about, or becomes a question to the user, and every other step stayed. |
| The same sentences in the app itself with a model that thinks (`auto/deepseek-v4.1-flash`), 2026-12-29 | At first not one came through: the model thought for 36 to 65 seconds, and Kong gave every answer 45. Since the model is asked for a quick answer and the limit is gone, a sentence takes 2 to 7 seconds and the odd one that needs the last try 20 to 30. 28 of 28 sentences came to a change or one fitting question, and none kept an address that nobody gave. |
| An answer in words with the same model | 14 answers in Chinese and English, twice. No answer that was not a yes was taken for one, and every yes was. "Forget it" and "let me think" went once to the chat and once back to the plan. |
| The app in a test machine | A step from a sentence, a condition said at a node, a rule in words with the files it means, "Let Kong fix it", and Start. Found there and put right: two words on a card left no room for its name, the line about a change was cut beside an open panel, the strip cut the name of the Workflow in a small window, nothing said how the words of a rule are sent, a long answer of the model pushed the question where it counts out of its bar, and a node that was connected later stayed under the ones it leads to. |
| "Let Kong fix it" in the app | On a Branch that nothing led to it once put it between two steps and once deleted it with the rule the user had just written; tried again with four loose nodes, it also let small changes skip the merge, or hung a step beside the way. Since a repair keeps every node and asks about a Branch: of 32 repairs 31 came to one that fits or to a question, and one to nothing, for a check that was too strict and is put right. In the app it asked "Should Which way come after Check…?", was answered in other words, and stood where the answer said. |
| The whole of it in the app with `zcode/GLM-5.4`, 2026-12-29 | Filmed on a test machine: a Workflow made and changed by words, five ways to start one, six runs of which up to three went at once, two results sent back, three merges. Found there and put right: a mend that joined the wrong ends of a cut way, answers below the fold of a long plan, a strip that cut off its own buttons, a change to one node that needed the whole node, ticks around commands, names that chips had squeezed to a few letters, and a review whose end called a finding settled that the user had left open. Open: several readers leave the same remark, and the end lists each of them. |
| Rules and scripts from words with the same small model, 2026-12-29 | Of the first five one was right: "only the docs changed" asked whether any file did, "is the code good" became a rule that meant nothing, and "how many lines changed" counted files. Since then Kong works the examples of the model out, tells it the folders of the project, and gives line counts of its own. The scripts were then run in a real folder, once where they were to pass and once where they were to fail: the first ones overlooked new files, the last forty of forty were right (lines, a lock file, TODO, a build, long files). Judgements were refused each time, in the reader's language. |
| A node of the user's own from "send a message to a Slack channel" | The first script had no way to sign in, the second only wrote a comment on the task. Since the model is told that a script does it for real or says why not, it asks for the webhook address as a field and is granted its host. |
| The same in a real run, 2026-12-29 | Three sentences, in Chinese and English. The address `hooks.slack.com` led to a receiver on the same Mac that takes only what Slack takes; Slack itself was not called. At first none of three messages got through: two scripts read the address with `URL`, which scripts did not have, and said it was wrong, and one sent `flow.text`, which is nothing. With `URL`, `flow.before`, and the check of names, twelve of twelve arrived and said what the step before had done. |

On 2026-12-29, runs that count for a task (7): four tasks of the same toy project, the smallest Codex model, and the user's messages in Chinese. Two were done by Development and two by Small fix.

| Tried | What happened |
| --- | --- |
| "#T-1 · wf-test" typed by hand into the message that starts the run | As first built it named nothing, because of the `#`. Since then the run counts for the task, and so does its chat. |
| The stage | It went from plan to build, test, and deploy with the run, and back to build and test when the run was sent back by naming the stage. |
| The end | The task got one comment by Kong with what the user has now and where it is. It stayed open. |
| A remark of the reviewer | It became a task of its own, split from the first one. Asked for twice, it was made once. |
| What was wrong at first | After a second round the result told of that round only, although the session had been asked for the whole; now it is shown the sentence the user has read. The remark stayed after it had been settled; now the reviewer is asked which of its remarks still hold. The reviewer wrote in English to a user who writes Chinese. The merge showed in the task up to a minute late. Two sessions wrote comments that repeated the result. The whole result, the merge, and a single comment were right in the runs after; no reviewer has left a remark since, so its part is covered by tests only. |
| A session that did not find its tool | The first Plan session looked for `flow` among the methods of `kong_api`, ended two turns without a word, and Kong gave the node to a fresh session, which did it. The reminder now says where the tool is. |

Not tried live: Auto, an answer in words that moves a real run (what a model takes the words for is in the table above), a real Slack channel, a real iPhone, a session that falls silent, starting over from a snapshot, a Workflow as a node, Each, and the app itself with a real agent.

