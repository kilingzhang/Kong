package chat

import (
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// agentSlashCommand is one "/command" Kong itself acts on.
type agentSlashCommand struct {
	id    AgentSlashCmdID
	alias string // a second name the command answers to
	// pairs names a command that may be written right after this one.
	pairs AgentSlashCmdID
	desc  func(locales.Messages) string
	// keywords are extra words the popup search finds the command by.
	keywords string
	// offered reports whether the popup lists the command here. Nil is always.
	offered func(agentSlashScope) bool
	// takesArgument leaves "/name " in the draft for the person to finish.
	// Without it, choosing the command empties the draft and runs it at once.
	takesArgument bool
	// opensSurface leaves focus with the popover run opens.
	opensSurface bool
	run          func(a *Controller, c *ui.Context, args AgentComposerTriggerArgs)
}

// agentSlashScope is what the chat a command would run in allows.
type agentSlashScope struct {
	a           *Controller
	blk         *kit.UIBlock
	pv          *PaneView
	engine      string
	hasSession  bool
	rootWork    bool // can run Goal or Orchestrator
	hive        bool // can start a hive
	workflow    bool // can start a Workflow
	botChat     bool
	hiddenChild bool
}

// page reports whether the box only starts the Workflow its page shows.
func (s agentSlashScope) page() bool { return s.pv != nil && s.pv.Flow.Page }

func (s agentSlashScope) supports(capability func(serverID, engine string) bool) bool {
	return s.a.paneSupports(s.blk, s.pv, s.engine, capability)
}

// agentSlashCommands is the only place a built-in command is declared, in the
// order the popup lists them. The popup, the inline chip and its tooltip, what
// choosing a command does, and the names a provider may not take all read it.
var agentSlashCommands []agentSlashCommand

// The table is filled in init because running a command reaches code that reads
// the table again, which Go rejects in a variable initializer.
func init() {
	agentSlashCommands = []agentSlashCommand{
		{
			id:   AgentSlashCompact,
			desc: locales.Messages.AgentSlashCompactDesc,
			offered: func(s agentSlashScope) bool {
				return s.hasSession && s.supports(s.a.Host.SupportsManualCompactionForServer)
			},
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				engine := a.effectivePaneEngine(args.Blk, args.Pv)
				if args.Blk.SessionID != "" && a.paneSupports(args.Blk, args.Pv, engine, a.Host.SupportsManualCompactionForServer) {
					a.agentCompactSession(args.Blk.SessionID)
				}
			},
		},
		{
			id:      agentSlashNew,
			desc:    locales.Messages.AgentSlashNewDesc,
			offered: func(s agentSlashScope) bool { return !s.botChat && !s.page() },
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				a.AgentCreateSession(args.Proj.ID, args.Blk.ID)
			},
		},
		{
			id:   agentSlashClear,
			desc: locales.Messages.AgentSlashClearDesc,
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				args.Pv.ClearDraftAll()
				args.Pv.ComposerSelProject = ""
				a.ClearPersistedComposerDraftForPane(args.Blk, args.Pv)
			},
		},
		{
			id:   AgentSlashReview,
			desc: locales.Messages.AgentSlashReviewDesc,
			offered: func(s agentSlashScope) bool {
				return s.hasSession && !s.botChat && s.supports(s.a.Host.SupportsNativeReviewForServer)
			},
			opensSurface: true,
			run: func(a *Controller, c *ui.Context, args AgentComposerTriggerArgs) {
				engine := a.effectivePaneEngine(args.Blk, args.Pv)
				if args.Blk.SessionID != "" && a.paneSupports(args.Blk, args.Pv, engine, a.Host.SupportsNativeReviewForServer) {
					a.AgentOpenReviewPopover(args.Pv, c.Now())
				}
			},
		},
		{
			id:           AgentSlashHooks,
			desc:         locales.Messages.AgentSlashHooksDesc,
			keywords:     "hooks",
			offered:      func(s agentSlashScope) bool { return s.supports(s.a.Host.SupportsHooksForServer) },
			opensSurface: true,
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				engine := a.effectivePaneEngine(args.Blk, args.Pv)
				if a.paneSupports(args.Blk, args.Pv, engine, a.Host.SupportsHooksForServer) {
					a.AgentOpenHooksPopover(args.Blk, args.Pv)
				}
			},
		},
		{
			id:      AgentSlashFork,
			desc:    locales.Messages.AgentSlashForkDesc,
			offered: func(s agentSlashScope) bool { return s.hasSession && !s.botChat && !s.hiddenChild },
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				if args.Blk.SessionID != "" {
					a.AgentForkSession(args.Blk.SessionID, "")
				}
			},
		},
		{
			id:            agentSlashBtw,
			desc:          locales.Messages.AgentSlashBtwDesc,
			offered:       func(s agentSlashScope) bool { return !s.botChat && !s.hiddenChild && !s.page() },
			takesArgument: true,
		},
		{
			id:      AgentSlashRollback,
			desc:    locales.Messages.AgentSlashRollbackDesc,
			offered: func(s agentSlashScope) bool { return s.hasSession && !s.botChat },
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				a.agentExecuteSlashRollback(args.Blk)
			},
		},
		// A bot schedules its own work, so its chat offers no Goal,
		// Orchestrator, or hive.
		{
			id:            AgentSlashGoal,
			pairs:         AgentSlashHive,
			desc:          locales.Messages.AgentSlashGoalDesc,
			offered:       func(s agentSlashScope) bool { return s.rootWork },
			takesArgument: true,
		},
		{
			id:            AgentSlashOrchestrator,
			alias:         "orc",
			desc:          locales.Messages.AgentSlashOrchestratorDesc,
			keywords:      "orc",
			offered:       func(s agentSlashScope) bool { return s.rootWork },
			takesArgument: true,
			run: func(_ *Controller, c *ui.Context, args AgentComposerTriggerArgs) {
				args.Pv.PickerUI.ModelPickerOpen = true
				args.Pv.PickerUI.ModelListOpen = true
				args.Pv.PickerUI.ModelPickerScope = ComposerScopeOrchestration
				args.Pv.PickerUI.ModelPickerOpenedAt = c.Now()
			},
		},
		{
			id:            AgentSlashHive,
			pairs:         AgentSlashGoal,
			desc:          locales.Messages.AgentSlashHiveDesc,
			keywords:      "room team together",
			offered:       func(s agentSlashScope) bool { return s.hive },
			takesArgument: true,
		},
		// A Workflow belongs to the chat it is started from, or to the Bot
		// whose chat that is, so a chat that does a node of a run or is a part
		// of another chat offers none.
		{
			id:           AgentSlashWorkflow,
			desc:         locales.Messages.AgentSlashWorkflowDesc,
			keywords:     "flow loop nodes",
			offered:      func(s agentSlashScope) bool { return s.workflow || s.botChat },
			opensSurface: true,
			run: func(a *Controller, _ *ui.Context, args AgentComposerTriggerArgs) {
				a.useWorkflowCommand(args.Blk, args.Pv)
			},
		},
	}
}

// agentBuiltinSlashCommand finds a command by its name or alias.
func agentBuiltinSlashCommand(name string) (agentSlashCommand, bool) {
	i := slices.IndexFunc(agentSlashCommands, func(cmd agentSlashCommand) bool {
		return name != "" && (string(cmd.id) == name || cmd.alias == name)
	})
	if i < 0 {
		return agentSlashCommand{}, false
	}
	return agentSlashCommands[i], true
}

// agentSlashPartner is the command that may follow before, when before is one
// command that pairs with another.
func agentSlashPartner(before string) (AgentSlashCmdID, bool) {
	name, ok := strings.CutPrefix(strings.TrimSpace(before), "/")
	cmd, known := agentBuiltinSlashCommand(strings.ToLower(name))
	if !ok || !known || cmd.pairs == "" {
		return "", false
	}
	return cmd.pairs, true
}

// acceptBuiltinSlashCommand does what choosing cmd in the popup does.
func (a *Controller) acceptBuiltinSlashCommand(c *ui.Context, cmd agentSlashCommand, args AgentComposerTriggerArgs) {
	if cmd.takesArgument {
		args.Pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
			Start: args.Trig.Start,
			End:   args.Trig.End,
			Text:  "/" + string(cmd.id) + " ",
		}
		args.Pv.CompFocus.ComposerHandle.Focus(c)
	} else {
		args.Pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	}
	if cmd.run != nil {
		cmd.run(a, c, args)
	}
}
