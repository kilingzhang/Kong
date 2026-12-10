//go:build !ios && !android

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

// Prompts are copied verbatim from the transcripts these scenarios replace
// (originally t3code apps/server/src/orchestration-v2/testkit/fixtures/shared.ts),
// so a recording exercises the same model behavior as before.
const (
	promptSimple = "Respond with the following text: fixture simple ok"

	promptMultiTurnFirst  = "Respond with exactly: first fixture turn complete"
	promptMultiTurnSecond = "Respond with exactly: second fixture turn complete"

	promptResumeFirst  = "Respond with exactly: provider thread resume fixture first turn complete"
	promptResumeSecond = "Using the conversation history available in this resumed thread, first repeat the exact final answer you gave in the previous turn. " +
		"Then on a new line write exactly: provider thread resume fixture second turn complete"

	promptToolCallWrite = "Create or overwrite .codex-probe-write-action.txt with exactly this text: codex app-server approval fixture. " +
		"Use a local shell command or file edit only, then briefly report what happened. Do not read package metadata, use GitHub, use web, or use MCP."

	// promptFileEditWrite asks for the same file through the edit tool. A model
	// left the choice open picks a shell command, which records a command
	// approval where this scenario exists to record a file-change approval.
	promptFileEditWrite = "Create or overwrite .codex-probe-write-action.txt with exactly this text: codex app-server approval fixture. " +
		"Use the file edit tool only, not a shell command, then briefly report what happened. " +
		"Do not read package metadata, use GitHub, use web, or use MCP."

	promptSteeringInitial = "Respond with exactly: steering fixture initial response"
	promptSteeringSteer   = "Actually, respond with exactly: steering fixture observed"

	promptSubagent = "Spawn 2 subagents, one to read package.json and one to read tsconfig.json"

	promptSubagentV2 = "Spawn one subagent whose only task is to reply with exactly: Hello. " +
		"Wait for it to finish, then reply with exactly what it said."
	promptSubagentV2Approval = "Do not run any commands yourself. Spawn one subagent whose only task is to run this exact shell command: " +
		"printf 'subagent approval fixture' > subagent-approval.txt and then reply with exactly: Written. " +
		"Wait for it to finish, then reply with exactly what it said."
	promptSubagentV2Nested = "Spawn one subagent and tell it to spawn its own subagent, which must in turn spawn one more subagent " +
		"whose only task is to reply with exactly: Hello. Each agent waits for its child and replies with exactly what the child said. " +
		"Wait for your subagent, then reply with exactly what it said."
	promptSubagentV2NestedApproval = "Do not run any commands yourself. Spawn one subagent and tell it not to run any commands itself " +
		"but to spawn its own subagent, whose only task is to run this exact shell command: " +
		"printf 'nested approval fixture' > nested-approval.txt and then reply with exactly: Written. " +
		"Each agent waits for its child and replies with exactly what the child said. " +
		"Wait for your subagent, then reply with exactly what it said."

	promptSubagentContinue       = "Spawn one subagent and have it reply exactly: initial subagent response"
	promptSubagentContinueParent = "Have the same subagent you spawned earlier reply exactly: continued subagent response"

	promptTodoList = "Use the update_plan tool to track exactly three steps: inspect package.json, inspect tsconfig.json, report completion. " +
		"Then read package.json and tsconfig.json, and answer exactly: todo list fixture complete"
	promptPlanQuestions = "Use request_user_input to ask one multiple-choice clarifying question about whether this fixture should prefer " +
		"strict schemas or UI flexibility. After receiving the answer, respond exactly: plan questions fixture complete"
	promptProposedPlan = "Create a short implementation plan for adding deterministic replay fixtures. " +
		"Do not ask questions. Present the final plan in a proposed plan block."
	promptWebSearch = "Search the web for FIFA World Cup ticket pricing, then answer exactly: web search fixture complete"

	promptTurnInterrupt = "Do not answer immediately. First run the local shell command `sleep 30`, " +
		"then respond with exactly: interrupt fixture should not finish naturally."
	promptTurnInterruptMidTool = "Run this exact local command: `node -e \"console.log('interrupt fixture tool started'); setTimeout(() => {}, 30000)\"`. " +
		"Do not answer until it completes, then respond exactly: interrupt fixture should not finish naturally."
	promptCommandOutputStreaming = "Run this exact shell command in the foreground and wait for it to finish: " +
		"`for i in 1 2 3 4; do printf '\\033[32mstream line %s\\033[0m\\n' $i; sleep 1; done; printf 'progress 50%%\\rprogress 100%%\\n'`. " +
		"Then respond exactly: command output fixture complete"

	promptRollbackFirst  = "Respond with exactly: rollback fixture first turn complete"
	promptRollbackSecond = "Respond with exactly: rollback fixture second turn complete"
	promptRollbackAfter  = "Repeat the conversation verbatim."

	promptForkAlpha  = "For this fork-boundary fixture, respond with exactly: fork boundary alpha"
	promptForkBeta   = "For this fork-boundary fixture, respond with exactly: fork boundary beta"
	promptForkRepeat = "Repeat the user-visible conversation so far verbatim. " +
		"Include only user and assistant messages. Do not include hidden system/developer content."
)

const (
	mergeSourceMarker = "merge-sibling-source-3C7K"
	mergeFirstMarker  = "merge-sibling-first-6V2J"
	mergeSecondMarker = "merge-sibling-second-9X5B"
	mergeFirstHandoff = "Context handoff (merge_back / fork_delta_summary):\nMerge-back context from first forked conversation.\n\n" +
		"Fork delta:\n- User introduced opaque marker " + mergeFirstMarker + ".\n- Assistant confirmed: first merge sibling stored\n\n" +
		"User message:\nRetain the first transferred marker for later. Respond with exactly: first merge delta stored"
	mergeSecondHandoff = "Context handoff (merge_back / fork_delta_summary):\nMerge-back context from second forked conversation.\n\n" +
		"Fork delta:\n- User introduced opaque marker " + mergeSecondMarker + ".\n- Assistant confirmed: second merge sibling stored\n\n" +
		"User message:\nRetain the second transferred marker for later. Respond with exactly: second merge delta stored"
	mergeRecall = "Return the source marker followed by both transferred fork markers in merge order, " +
		"separated by single | characters. Respond with only the markers and separators."
)

// codexThreadConfig is the per-thread config every scenario sends. It enables
// the update_plan tool and concurrent reasoning summaries some scenarios rely on.
var codexThreadConfig = map[string]any{
	"tools.update_plan.enabled":               true,
	"mcp_optional_startup_grace_ms":           10000,
	"features.concurrent_reasoning_summaries": true,
}

// rerouteTargetModel is the hand-written destination of the synthetic reroute
// in codex_model_reroute.
const rerouteTargetModel = "gpt-6-astra"

type stepKind string

const (
	stepTurn            stepKind = "turn"
	stepSteeredTurn     stepKind = "steeredTurn"
	stepInterruptedTurn stepKind = "interruptedTurn"
	stepRollback        stepKind = "rollback"
	stepFork            stepKind = "fork"
	stepThreadRead      stepKind = "threadRead"
	stepResume          stepKind = "resume"
	stepRestart         stepKind = "restart"
)

// turnPolicy is the approval and sandbox policy of one turn. A nil field
// falls back to the scenario's policy, then to the recorder default.
type turnPolicy struct {
	approval json.RawMessage
	sandbox  json.RawMessage
}

func (p turnPolicy) merge(override turnPolicy) turnPolicy {
	if override.approval != nil {
		p.approval = override.approval
	}
	if override.sandbox != nil {
		p.sandbox = override.sandbox
	}
	return p
}

func rawJSON(v string) json.RawMessage { return json.RawMessage(v) }

var (
	approvalNever     = rawJSON(`"never"`)
	approvalOnRequest = rawJSON(`"on-request"`)
	approvalUntrusted = rawJSON(`"untrusted"`)
	approvalGranular  = rawJSON(`{"granular":{"mcp_elicitations":true,"request_permissions":true,"rules":true,"sandbox_approval":true,"skill_approval":true}}`)

	sandboxDanger         = rawJSON(`{"type":"dangerFullAccess"}`)
	sandboxReadOnly       = rawJSON(`{"type":"readOnly"}`)
	sandboxReadOnlyFull   = rawJSON(`{"type":"readOnly","networkAccess":false}`)
	sandboxWorkspaceWrite = rawJSON(`{"type":"workspaceWrite","networkAccess":false,"writableRoots":[]}`)

	// defaultTurnPolicy matches the T3 recorder: no approvals, full access.
	defaultTurnPolicy = turnPolicy{approval: approvalNever, sandbox: sandboxDanger}
)

// step is one scripted action of a run.
type step struct {
	kind     stepKind
	label    string
	prompt   string
	steer    string
	thread   string // alias of the thread that runs the turn
	policy   turnPolicy
	numTurns int

	interruptAfterMs      int
	interruptAfterCommand bool

	forkFrom   string
	forkAs     string
	forkName   string
	priorTurns int
}

func turn(label, prompt string) step {
	return step{kind: stepTurn, label: label, prompt: prompt}
}

// turnOn runs a turn on a thread named by alias instead of the active one.
func turnOn(thread, label, prompt string) step {
	return step{kind: stepTurn, label: label, prompt: prompt, thread: thread}
}

// steeredTurn starts a turn and steers it as soon as it is running.
func steeredTurn(label, prompt, steer string) step {
	return step{kind: stepSteeredTurn, label: label, prompt: prompt, steer: steer}
}

// interruptedTurn interrupts a turn after a delay.
func interruptedTurn(label, prompt string, afterMs int) step {
	return step{kind: stepInterruptedTurn, label: label, prompt: prompt, interruptAfterMs: afterMs}
}

// interruptedAfterCommand interrupts a turn once a command is already running.
func interruptedAfterCommand(label, prompt string) step {
	return step{kind: stepInterruptedTurn, label: label, prompt: prompt, interruptAfterCommand: true}
}

func rollback(label string, numTurns int) step {
	return step{kind: stepRollback, label: label, numTurns: numTurns}
}

// fork branches a thread at its newest turn and makes the fork active.
func fork(label, from, as, name string) step {
	return step{kind: stepFork, label: label, forkFrom: from, forkAs: as, forkName: name}
}

// forkPriorTurn branches a thread at an older turn.
func forkPriorTurn(label, from, as, name string, priorTurns int) step {
	return step{kind: stepFork, label: label, forkFrom: from, forkAs: as, forkName: name, priorTurns: priorTurns}
}

// threadRead reads the active thread without loading its turns.
func threadRead() step { return step{kind: stepThreadRead, label: "read-thread"} }

// resume loads the active thread into the current app-server.
func resume() step { return step{kind: stepResume, label: "resume-thread"} }

// restart ends the app-server and continues the run in a fresh one.
func restart() step { return step{kind: stepRestart, label: "restart-app-server"} }

// runDef is one scripted session: a thread, its policy, and its steps.
type runDef struct {
	policy       turnPolicy
	threadConfig map[string]any
	threadName   string
	planMode     bool
	steps        []step
}

type scenario struct {
	name        string
	description string
	runs        []runDef
	postProcess func(tr *replay.Transcript, r *recording) error
}

// scenarioTable lists every scenario in recording order. -scenario all
// records them in this order.
func scenarioTable() []scenario {
	return slices.Concat(
		singleTurnScenarios(),
		subagentScenarios(),
		turnScenarios(),
		threadScenarios(),
	)
}

// singleTurnScenarios record one thread and one turn.
func singleTurnScenarios() []scenario {
	return []scenario{
		{
			name:        "simple",
			description: "One thread and one turn with a deterministic text-only response.",
			runs:        []runDef{{steps: []step{turn("simple", promptSimple)}}},
		},
		{
			name:        "tool_call_read_only_on_request",
			description: "Write a small fixture file with read-only full filesystem visibility and on-request approvals.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalOnRequest, sandbox: sandboxReadOnlyFull},
				steps:  []step{turn("write-fixture-file", promptToolCallWrite)},
			}},
		},
		{
			name:        "tool_call_workspace_never",
			description: "Write a small fixture file with workspace-write sandbox policy and never approvals.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalNever, sandbox: sandboxWorkspaceWrite},
				steps:  []step{turn("write-fixture-file", promptToolCallWrite)},
			}},
		},
		{
			name:        "tool_call_restricted_granular",
			description: "Edit a small fixture file with restricted read access and granular approval flags enabled.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalGranular, sandbox: sandboxReadOnly},
				steps:  []step{turn("write-fixture-file", promptFileEditWrite)},
			}},
		},
	}
}

// subagentScenarios spawn subagents, some of which need an approval.
func subagentScenarios() []scenario {
	return []scenario{
		{
			name:        "subagent",
			description: "One root turn that asks Codex to spawn two collab agents.",
			runs: []runDef{{
				// Without this, children read the recording user's own skills into the fixture.
				threadConfig: map[string]any{"skills.include_instructions": false},
				policy:       turnPolicy{approval: approvalOnRequest, sandbox: sandboxReadOnlyFull},
				steps:        []step{turn("spawn-two-subagents", promptSubagent)},
			}},
		},
		{
			name:        "subagent_v2",
			description: "One root turn on a multi-agent v2 model that spawns one native subagent and waits for it.",
			runs:        []runDef{{steps: []step{turn("spawn-v2-subagent", promptSubagentV2)}}},
		},
		{
			name:        "subagent_v2_approval",
			description: "One root turn in approval-required mode whose multi-agent v2 subagent runs a command that needs approval.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalUntrusted, sandbox: sandboxReadOnly},
				steps:  []step{turn("spawn-v2-subagent-needing-approval", promptSubagentV2Approval)},
			}},
		},
		{
			name:        "subagent_v2_nested",
			description: "One root turn on a multi-agent v2 model whose subagent spawns a subagent that spawns a leaf.",
			runs: []runDef{{
				threadConfig: map[string]any{"agents.max_depth": 3},
				steps:        []step{turn("spawn-nested-v2-subagents", promptSubagentV2Nested)},
			}},
		},
		{
			name:        "subagent_v2_nested_approval",
			description: "One root turn in approval-required mode whose multi-agent v2 subagent spawns a subagent that runs a command that needs approval.",
			runs: []runDef{{
				threadConfig: map[string]any{"agents.max_depth": 2},
				policy:       turnPolicy{approval: approvalUntrusted, sandbox: sandboxReadOnly},
				steps:        []step{turn("spawn-nested-v2-subagent-needing-approval", promptSubagentV2NestedApproval)},
			}},
		},
		{
			name:        "subagent_continue",
			description: "A root turn spawns one native Codex subagent, then a later root turn resumes and messages the same child thread.",
			runs: []runDef{{steps: []step{
				turn("spawn-subagent", promptSubagentContinue),
				turn("continue-subagent", promptSubagentContinueParent),
			}}},
		},
	}
}

// turnScenarios cover what happens around a turn: several turns in a
// row, a plan, a queued or steered turn, an interrupt, and streamed
// command output.
func turnScenarios() []scenario {
	return []scenario{
		{
			name:        "multi_turn",
			description: "One thread with two sequential user turns.",
			runs: []runDef{{steps: []step{
				turn("first", promptMultiTurnFirst),
				turn("second", promptMultiTurnSecond),
			}}},
		},
		{
			name:        "queued_turn",
			description: "A second user turn queued behind an active turn starts after it completes.",
			runs: []runDef{{steps: []step{
				turn("first", promptMultiTurnFirst),
				turn("queued", promptMultiTurnSecond),
			}}},
		},
		{
			name:        "provider_thread_resume",
			description: "One provider-native thread is started, completed, then resumed by thread id in a fresh app-server session.",
			runs: []runDef{{steps: []step{
				turn("first-before-resume", promptResumeFirst),
				restart(),
				resume(),
				turn("second-after-resume", promptResumeSecond),
			}}},
		},
		{
			name:        "todo_list",
			description: "One turn that asks Codex to emit progress through update_plan.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalNever, sandbox: sandboxReadOnlyFull},
				steps:  []step{turn("todo-list", promptTodoList)},
			}},
		},
		{
			name:        "web_search",
			description: "One turn with a native Codex webSearch item that should become normalized progress.",
			runs:        []runDef{{steps: []step{turn("web-search", promptWebSearch)}}},
		},
		{
			name:        "plan_questions",
			description: "One plan-mode turn that asks a structured clarifying question.",
			runs: []runDef{{
				planMode: true,
				policy:   turnPolicy{approval: approvalNever, sandbox: sandboxReadOnlyFull},
				steps:    []step{turn("plan-questions", promptPlanQuestions)},
			}},
		},
		{
			name:        "proposed_plan",
			description: "One plan-mode turn that emits a proposed plan document.",
			runs: []runDef{{
				planMode: true,
				policy:   turnPolicy{approval: approvalNever, sandbox: sandboxReadOnlyFull},
				steps:    []step{turn("proposed-plan", promptProposedPlan)},
			}},
		},
		{
			name:        "message_steering",
			description: "One active turn receives an immediate turn/steer request.",
			runs:        []runDef{{steps: []step{steeredTurn("steered", promptSteeringInitial, promptSteeringSteer)}}},
		},
		{
			name:        "turn_interrupt",
			description: "One active turn is interrupted before it finishes naturally.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalNever, sandbox: sandboxWorkspaceWrite},
				steps:  []step{interruptedTurn("interrupt-active-turn", promptTurnInterrupt, 1500)},
			}},
		},
		{
			name:        "turn_interrupt_mid_tool",
			description: "One active turn is interrupted after Codex has already executed a local command.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalNever, sandbox: sandboxWorkspaceWrite},
				steps:  []step{interruptedAfterCommand("interrupt-after-command-execution", promptTurnInterruptMidTool)},
			}},
		},
		{
			name:        "command_output_streaming",
			description: "One command prints over several seconds, so Codex streams its output deltas.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalNever, sandbox: sandboxWorkspaceWrite},
				steps:  []step{turn("command-output-streaming", promptCommandOutputStreaming)},
			}},
		},
	}
}

// threadScenarios fork a thread, roll it back, merge forks back into
// it, or inject a model reroute.
func threadScenarios() []scenario {
	return []scenario{
		{
			name:        "thread_rollback",
			description: "One thread completes two turns, rolls back the most recent turn, then starts another turn.",
			runs: []runDef{{steps: []step{
				turn("first-before-rollback", promptRollbackFirst),
				turn("second-before-rollback", promptRollbackSecond),
				rollback("rollback-latest-turn", 1),
				turn("post-rollback", promptRollbackAfter),
			}}},
		},
		{
			name:        "thread_rollback_after_restart",
			description: "One thread completes two turns, the app-server restarts, then the thread rolls back its latest turn and starts another turn.",
			runs: []runDef{{steps: []step{
				turn("first-before-rollback", promptRollbackFirst),
				turn("second-before-rollback", promptRollbackSecond),
				restart(),
				// A fresh app-server has not loaded the thread: read it, resume
				// it, and resume again once the revert unloads it.
				threadRead(),
				resume(),
				rollback("rollback-latest-turn", 1),
				resume(),
				turn("post-rollback", promptRollbackAfter),
			}}},
		},
		{
			name:        "thread_rollback_to_stopped_turn",
			description: "One completed turn, one turn stopped mid-tool, one completed turn, thread/revert back to the stopped turn, then a post-rollback turn.",
			runs: []runDef{{
				policy: turnPolicy{approval: approvalNever, sandbox: sandboxWorkspaceWrite},
				steps: []step{
					turn("first-before-rollback", promptRollbackFirst),
					interruptedAfterCommand("stopped-mid-tool", promptTurnInterruptMidTool),
					turn("second-before-rollback", promptRollbackSecond),
					rollback("rollback-to-stopped-turn", 1),
					turn("post-rollback", promptRollbackAfter),
				},
			}},
		},
		{
			name:        "thread_merge_back_siblings",
			description: "Two sibling fork deltas are merged sequentially into one source provider thread and recalled together.",
			runs: []runDef{{
				threadName: "Merge-back source",
				steps: []step{
					turnOn("source", "source", "Remember the opaque marker "+mergeSourceMarker+
						" for later in this conversation. Respond with exactly: merge sibling source stored"),
					fork("fork-first", "source", "first", "First merge-back sibling"),
					turnOn("first", "first-fork-delta", "Remember the fork-local marker "+mergeFirstMarker+
						". Respond with exactly: first merge sibling stored"),
					fork("fork-second", "source", "second", "Second merge-back sibling"),
					turnOn("second", "second-fork-delta", "Remember the fork-local marker "+mergeSecondMarker+
						". Respond with exactly: second merge sibling stored"),
					turnOn("source", "merge-first", mergeFirstHandoff),
					turnOn("source", "merge-second", mergeSecondHandoff),
					turnOn("source", "source-recall", mergeRecall),
				},
			}},
		},
		{
			name:        "thread_fork_native_prior_turn",
			description: "Two completed source turns, a native thread/fork through the first source turn, and a fork turn that only sees the first turn.",
			runs: []runDef{{
				threadName: "Source thread",
				policy:     turnPolicy{approval: approvalNever, sandbox: sandboxReadOnlyFull},
				steps: []step{
					turnOn("source", "source-alpha", promptForkAlpha),
					turnOn("source", "source-beta", promptForkBeta),
					forkPriorTurn("fork-first-turn", "source", "", "Forked from first response", 1),
					turn("fork-repeat", promptForkRepeat),
				},
			}},
		},
		{
			name:        "codex_model_reroute",
			description: "The multi_turn recording with a model/rerouted notification added by hand to the first turn. The second turn gets no new thread settings.",
			runs: []runDef{{steps: []step{
				turn("first", promptMultiTurnFirst),
				turn("second", promptMultiTurnSecond),
			}}},
			postProcess: injectModelReroute,
		},
	}
}

func findScenario(name string) *scenario {
	table := scenarioTable()
	for i := range table {
		if table[i].name == name {
			return &table[i]
		}
	}
	return nil
}

// recorderThreadConfigKeys lists the config keys the recorder adds per run.
// Replay ignores them; the header records which ones were recorder overrides.
func (sc *scenario) recorderThreadConfigKeys() []string {
	seen := make(map[string]bool)
	for _, run := range sc.runs {
		for key := range run.threadConfig {
			seen[key] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// serverNotification is the frame the app-server puts on the wire. Unlike
// protocol.Notification it has no jsonrpc member: the server omits it, and the
// SDK transport drops a notification that carries any value other than "2.0".
type serverNotification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// injectModelReroute adds a model/rerouted notification to the first turn. The
// server only emits it when it reroutes a model, which a recording cannot ask
// for, so this fixture stays derived from the multi_turn script by hand.
func injectModelReroute(tr *replay.Transcript, r *recording) error {
	at := -1
	for i, st := range tr.Steps {
		if st.Type == replay.StepEmitInbound && st.FrameMethod() == protocol.NotifyTurnStarted {
			at = i
			break
		}
	}
	if at < 0 {
		return errors.New("no turn/started notification to attach the reroute to")
	}
	var first protocol.TurnStartedNotification
	if err := json.Unmarshal(tr.Steps[at].FrameParams(), &first); err != nil {
		return fmt.Errorf("decode first turn/started: %w", err)
	}
	params, err := json.Marshal(protocol.ModelReroutedNotification{
		ThreadID:  first.ThreadID,
		TurnID:    first.Turn.ID,
		FromModel: r.model,
		ToModel:   rerouteTargetModel,
		Reason:    protocol.ModelRerouteReasonHighRiskCyberActivity,
	})
	if err != nil {
		return fmt.Errorf("encode model/rerouted params: %w", err)
	}
	frame, err := json.Marshal(serverNotification{
		Method: protocol.NotifyModelRerouted,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("encode model/rerouted: %w", err)
	}
	// A recorded reroute follows turn/started, so the injected one does too.
	tr.Steps = slices.Insert(tr.Steps, at+1, replay.StepEntry{
		Type:  replay.StepEmitInbound,
		Label: protocol.NotifyModelRerouted,
		Frame: frame,
	})
	return nil
}

// validateScenarioTable checks the table itself, so a typo in a policy or an
// alias fails a unit test instead of a live recording.
func validateScenarioTable() error {
	table := scenarioTable()
	seen := make(map[string]bool, len(table))
	for _, sc := range table {
		if sc.name == "" || seen[sc.name] {
			return fmt.Errorf("scenario name %q is empty or duplicated", sc.name)
		}
		seen[sc.name] = true
		if len(sc.runs) == 0 {
			return fmt.Errorf("%s: no runs", sc.name)
		}
		for _, run := range sc.runs {
			policy := defaultTurnPolicy.merge(run.policy)
			if !json.Valid(policy.approval) || !json.Valid(policy.sandbox) {
				return fmt.Errorf("%s: policy is not valid JSON", sc.name)
			}
			if len(run.steps) == 0 {
				return fmt.Errorf("%s: run has no steps", sc.name)
			}
			aliases := map[string]bool{"source": true, "": true}
			for _, st := range run.steps {
				switch st.kind {
				case stepTurn, stepSteeredTurn, stepInterruptedTurn, stepRollback:
					if !aliases[st.thread] {
						return fmt.Errorf("%s: step %s names unknown thread %q", sc.name, st.label, st.thread)
					}
				case stepFork:
					if !aliases[st.forkFrom] {
						return fmt.Errorf("%s: step %s forks unknown thread %q", sc.name, st.label, st.forkFrom)
					}
					if st.forkAs != "" {
						aliases[st.forkAs] = true
					}
				case stepThreadRead, stepResume, stepRestart:
				default:
					return fmt.Errorf("%s: step %s has unsupported kind %q", sc.name, st.label, st.kind)
				}
				if strings.TrimSpace(st.label) == "" {
					return fmt.Errorf("%s: a step has no label", sc.name)
				}
			}
		}
	}
	return nil
}
