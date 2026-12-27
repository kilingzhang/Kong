//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/claude"
	"kong/internal/agentsvc/codex"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
	"kong/internal/agentsvc/pi"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/agentsvc/sched/workflow"
	"kong/internal/agentsvc/worktree"
	"kong/internal/kongproto"
)

// SchedulingRuntimeOptions configures wiring concrete drivers, worktrees, ctrlmcp gateway,
// HookChain, and built-in Goal/Room/Orchestrator scheduler modules onto an *agentsvc.Service.
type SchedulingRuntimeOptions struct {
	KongExecutable         string
	Drivers                map[string]agentsvc.ProviderDriver
	Worktrees              agentsvc.WorktreeManager
	DisableMCPHTTP         bool
	SkipOrphanReclaim      bool
	ClaudeProbe            agentproto.ClaudeProbeFunc
	AntigravityConnFactory agentproto.AntigravityConnFactory
	Rooms                  RoomRuntimeOptions
}

// SchedulingRuntime holds the concrete multi-engine scheduling modules wired onto an *agentsvc.Service.
type SchedulingRuntime struct {
	Service      *agentsvc.Service
	Gateway      *ctrlmcp.Gateway
	HookChain    *agentsvc.HookChainRunner
	Worktrees    agentsvc.WorktreeManager
	Goal         *goal.Module
	Orchestrator *orchestrator.Module
	Room         *room.Module
	// Workflow is the engine of Workflows, nil when this computer keeps no runs.
	Workflow *workflow.Module
}

// AttachSchedulingRuntime wires concrete drivers (codex, claude, acp), worktree pool
// (+ startup orphan reclamation), lazy HTTP ctrlmcp Gateway, HookChainRunner, built-in Goal,
// Room, and Orchestrator modules, the control tools, slash command routing, and user-interjection
// handling onto svc.
func AttachSchedulingRuntime(svc *agentsvc.Service, opts SchedulingRuntimeOptions) (*SchedulingRuntime, error) {
	if svc == nil {
		return nil, errors.New("agentsvc service is required")
	}

	// 1. WorktreeManager + safe startup ReclaimOrphans (preserving dirty worktrees).
	wtMgr := opts.Worktrees
	if wtMgr == nil && strings.TrimSpace(svc.StateDir()) != "" {
		mgr, err := worktree.NewManager(worktree.Options{StateDir: svc.StateDir()})
		if err != nil {
			return nil, fmt.Errorf("init worktree manager: %w", err)
		}
		wtMgr = mgr
	}
	if wtMgr != nil {
		svc.SetWorktrees(wtMgr)
		if !opts.SkipOrphanReclaim {
			activeLeaseIDs := svc.AllWorktreeLeaseIDs()
			for id := range flowLeases(svc, wtMgr) {
				activeLeaseIDs[id] = true
			}
			reclaimCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = wtMgr.ReclaimOrphans(reclaimCtx, activeLeaseIDs)
			cancel()
		}
	}

	// 2. Dynamically scoped control MCP gateway with lazy HTTP startup (zero sockets for default chat).
	gw, err := ctrlmcp.NewGateway(ctrlmcp.Options{
		LazyHTTP:         true,
		DisableHTTP:      opts.DisableMCPHTTP,
		WorktreeEligible: svc.IsSessionEligibleForWorktreeMCP,
		SessionLookup: func(sessionID string) (*agentproto.Session, bool) {
			sess, _, ok := svc.FindSessionAny(sessionID)
			if !ok {
				// A chat on another computer runs what belongs to the folder
				// it works in here.
				sess, _, ok = svc.LentSession(sessionID)
			}
			return &sess, ok
		},
	})
	if err != nil {
		return nil, fmt.Errorf("init ctrlmcp gateway: %w", err)
	}
	svc.SetMCPGateway(gw)

	// 3. HookChain + orthogonal built-in scheduler modules (Goal 10 -> Room 20 -> Orchestrator 30).
	// The hook chain asks every module for pending work, so a Goal sleeps while its room has work.
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	var roomMod *room.Module
	var flowMod *workflow.Module
	goalMod := goal.New(svc, goal.WithHold(func(sessionID string) string {
		if roomMod.HoldsGoal(sessionID) {
			return "the hive still has work: finish your part and end your turn, and Kong wakes you when the hive finishes"
		}
		return ""
	}))
	orcMod := orchestrator.New(svc)
	roomMod = newRoomModule(svc, goalMod, opts, func(roomID string) {
		if flowMod != nil {
			flowMod.HiveMoved(roomID) // a node of a run may be done by it
		}
	}, func(roomID, sessionID string, end agentproto.RoomTurnEnd) {
		if flowMod != nil {
			flowMod.HiveRested(roomID, sessionID, end)
		}
	})
	svc.SetBotRooms(roomMod.BotRoomLines)

	flowMod, err = newFlowEngine(svc, roomMod)
	if err != nil {
		return nil, fmt.Errorf("init workflow engine: %w", err)
	}

	hc.Register(goalMod)
	hc.Register(roomMod)
	hc.Register(orcMod)
	if flowMod != nil {
		hc.Register(flowMod)
		svc.SetFlowEngine(flowMod)
	}
	svc.SetHookChain(hc)

	kongExe := strings.TrimSpace(opts.KongExecutable)
	if kongExe == "" {
		kongExe, _ = os.Executable()
	}

	// Register all built-in control tool handlers on ctrlmcp Gateway (preserving built-in policy defaults).
	registerBuiltInControlTools(gw, svc, goalMod, orcMod, kongExe)
	registerRoomTools(gw, roomMod)

	// 4. Register concrete ProviderDrivers (codex, claude, acp, pi, remote, fake) plus any caller overrides.
	var fakeAssetsDir string
	if strings.TrimSpace(svc.StateDir()) != "" {
		fakeAssetsDir = filepath.Join(svc.StateDir(), "fake-demo-assets")
	}
	defaultDrivers := []agentsvc.ProviderDriver{
		codex.NewDriver(codex.Options{Service: svc}),
		antigravity.NewDriver(antigravity.Options{
			Service:     svc,
			ConnFactory: opts.AntigravityConnFactory,
		}),
		claude.NewDriver(claude.Options{
			Service:                 svc,
			ProbeFunc:               opts.ClaudeProbe,
			ModelCatalog:            agentproto.BuiltInClaudeModels(),
			WaitForFirstProbeOnBoot: true,
		}),
		acp.NewDriver(acp.Options{
			Service:              svc,
			KongExecutable:       kongExe,
			ClientVersion:        kongproto.Version,
			SkillCatalogProvider: svc.ListUniversalSkills,
			ResolveExecutablePath: func(ctx context.Context, backend string) string {
				return svc.ResolveExternalCLIBinaryPath(ctx, backend)
			},
		}),
		pi.NewDriver(pi.Options{
			Service:              svc,
			SkillCatalogProvider: svc.ListUniversalSkills,
			ResolveExecutablePath: func(ctx context.Context) string {
				return svc.ResolveExternalCLIBinaryPath(ctx, agentproto.EnginePi)
			},
			RuntimePath: func(ctx context.Context) string {
				return svc.MergedRuntimePath(ctx)
			},
		}),
		fake.NewDemoDriver(svc, fakeAssetsDir, 75*time.Millisecond),
	}
	for _, drv := range defaultDrivers {
		if drv != nil {
			svc.RegisterDriver(drv)
		}
	}
	for name, drv := range opts.Drivers {
		if drv == nil {
			continue
		}
		_ = name
		svc.RegisterDriver(drv)
	}

	// 5. All-engine slash commands (/goal, /orchestrator / /orc) & Orchestrator user interjection.
	sc := schedulingSlashCtx{Svc: svc, GoalMod: goalMod, OrcMod: orcMod}
	svc.RegisterSlashCommandHandler(func(ctx context.Context, sessionID, prompt string, hasNonText bool) (agentsvc.SlashCommandResult, error) {
		return handleSchedulingSlashCommand(ctx, sc, sessionID, prompt, hasNonText)
	})
	svc.RegisterUserInterjectionHandler(orcMod.NotifyUserInterjection)

	return &SchedulingRuntime{
		Service:      svc,
		Gateway:      gw,
		HookChain:    hc,
		Worktrees:    wtMgr,
		Goal:         goalMod,
		Orchestrator: orcMod,
		Room:         roomMod,
		Workflow:     flowMod,
	}, nil
}

func registerBuiltInControlTools(
	gw *ctrlmcp.Gateway,
	svc *agentsvc.Service,
	goalMod *goal.Module,
	orcMod *orchestrator.Module,
	kongExe string,
) {
	registerGoalAndPlanTools(gw, svc, goalMod, orcMod)
	registerWorktreeTools(gw, svc)
	registerServiceTools(gw, svc)
	registerScheduleTools(gw, svc)
	registerVisualCardTools(gw, svc, kongExe)
}

func registerGoalAndPlanTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service, goalMod *goal.Module, orcMod *orchestrator.Module) {
	_ = gw.SetToolHandler(ctrlmcp.ToolBotSay, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotSay(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotWork, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotWork(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotGlance, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotGlance(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotRecall, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotRecall(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotKeep, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotKeep(ctx, caller.SessionID, args)
	})
	// Every Kong tool call of a bot begins after the place it last read to and
	// carries what the user did about its subjects; glance reads through the
	// handlers of the helpers' tools.
	gw.SetBotToolWrap(svc.BotToolCall)
	svc.SetBotInnerTool(gw.ReadForBot)
	_ = gw.SetToolHandler(ctrlmcp.ToolBotRoutine, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotRoutine(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotReact, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotReact(caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotProgress, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotProgress(caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotMemory, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotMemory(caller.SessionID, args)
	})
	registerBotLifeTool(gw, svc)
	registerBotPhotoTool(gw, svc)
	registerBotVoiceTool(gw, svc)
	_ = gw.SetToolHandler(ctrlmcp.ToolBotOffer, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotOffer(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotApps, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotApps(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotAppCall, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotAppCall(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolPersonalApps, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandlePersonalApps(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBrowser, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBrowser(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolHandOver, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleHandOver(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolSecretRequest, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleSecretRequest(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolSecretRun, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleSecretRun(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolGoalComplete, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := goalMod.HandleGoalComplete(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolGoalComplete, args)
			if latest, _, ok := svc.FindSession(caller.SessionID); ok {
				svc.EmitGoalState(caller.SessionID, latest.Schedulers.Goal)
			}
		}
		return res, err
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolPlanExit, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := orcMod.HandleExitPlanMode(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolPlanExit, args)
		}
		return res, err
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolPlanEnter, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := orcMod.HandleEnterPlanMode(ctx, caller.SessionID, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolPlanEnter, args)
		}
		return res, err
	})
}

func registerWorktreeTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.SetToolHandler(ctrlmcp.ToolWorktreeHandoff, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleWorktreeHandoffMCP(ctx, caller.SessionID, args)
	})
}

func registerServiceTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	mapServiceErr := func(toolName string, err error) error {
		if errors.Is(err, agentsvc.ErrSessionServiceReadOnly) {
			return &ctrlmcp.GatewayError{
				Code:    ctrlmcp.ErrCodeCapabilityDenied,
				Message: err.Error(),
				Tool:    toolName,
			}
		}
		return err
	}

	_ = gw.SetToolHandler(ctrlmcp.ToolServiceStart, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var req agentproto.SessionServiceStartRequest
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, err
		}
		res, err := svc.StartSessionService(ctx, caller.SessionID, req)
		if err != nil {
			return nil, mapServiceErr(ctrlmcp.ToolServiceStart, err)
		}
		return json.Marshal(res)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolServiceStop, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			Service string `json:"service"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		service, err := svc.StopSessionService(ctx, caller.SessionID, in.Service)
		if err != nil {
			return nil, mapServiceErr(ctrlmcp.ToolServiceStop, err)
		}
		return json.Marshal(agentproto.SessionServiceStopResult{Service: service})
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolServiceList, func(_ context.Context, caller ctrlmcp.CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(agentproto.SessionServiceListResult{Services: svc.ListSessionServices(caller.SessionID)})
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolServiceLogs, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			Service string `json:"service"`
			Tail    int    `json:"tail"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		logText, truncated, err := svc.SessionServiceLogs(caller.SessionID, in.Service, in.Tail)
		if err != nil {
			return nil, mapServiceErr(ctrlmcp.ToolServiceLogs, err)
		}
		return json.Marshal(agentproto.SessionServiceLogsResult{Log: logText, Truncated: truncated})
	})
}

func registerScheduleTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	exposeScheduledTaskTools := func(sess *agentproto.Session) bool {
		// A bot's chat has routines of its own (the routine tool) instead.
		return sess != nil && !sess.IsBotChat() && !sess.IsHiddenChild() && strings.TrimSpace(sess.Lineage.ParentSessionID) == ""
	}
	mapSchedMCPErr := func(toolName string, err error) error {
		if errors.Is(err, agentsvc.ErrScheduledTaskPermissionDenied) {
			return &ctrlmcp.GatewayError{
				Code:    ctrlmcp.ErrCodeCapabilityDenied,
				Message: err.Error(),
				Tool:    toolName,
			}
		}
		return err
	}

	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:          ctrlmcp.ToolScheduleList,
		Domain:        "schedule",
		Action:        "list",
		Risk:          agentproto.CapabilityRiskRead,
		CLIExposed:    true,
		Description:   "List scheduled tasks with everything set for them, those on the user's other computers included (computer names the one that keeps it). Omit project_id for this session's project, or pass \"*\" for every project. Pass a scheduled_task_id to inspect a single task, wherever it is: that also tells a webhook's address, and with deliveries the requests it got.",
		InputSchema:   schemaScheduleList,
		ExposeToModel: exposeScheduledTaskTools,
		TargetCheck:   ctrlmcp.TargetCallerSelf,
	}, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleListScheduledTasksMCP(ctx, caller.SessionID, args)
		return res, mapSchedMCPErr(ctrlmcp.ToolScheduleList, err)
	})

	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:          ctrlmcp.ToolScheduleSave,
		Domain:        "schedule",
		Action:        "save",
		Risk:          agentproto.CapabilityRiskWrite,
		CLIExposed:    true,
		Description:   "Create or partially update a scheduled task, with everything the user can set by hand. Omit scheduled_task_id to create; pass it to change only the given fields (enabled=false pauses).",
		InputSchema:   scheduledTaskDeviceSchema(schemaScheduleSave),
		ExposeToModel: exposeScheduledTaskTools,
		TargetCheck:   ctrlmcp.TargetCallerSelf,
	}, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleScheduleTaskMCP(ctx, caller.SessionID, args)
		return res, mapSchedMCPErr(ctrlmcp.ToolScheduleSave, err)
	})

	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:          ctrlmcp.ToolScheduleRun,
		Domain:        "schedule",
		Action:        "run",
		Risk:          agentproto.CapabilityRiskWrite,
		CLIExposed:    true,
		Description:   "Run one timed scheduled task now. Needs workspace-write or full-access caller permissions. Returns its session_id and run status.",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"scheduled_task_id":{"type":"string"}},"required":["scheduled_task_id"]}`),
		ExposeToModel: exposeScheduledTaskTools,
		TargetCheck:   ctrlmcp.TargetCallerSelf,
	}, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleRunScheduledTaskNowMCP(ctx, caller.SessionID, args)
		return res, mapSchedMCPErr(ctrlmcp.ToolScheduleRun, err)
	})

	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:          ctrlmcp.ToolScheduleDelete,
		Domain:        "schedule",
		Action:        "delete",
		Risk:          agentproto.CapabilityRiskConfirm,
		CLIExposed:    true,
		Description:   "Delete one scheduled task by scheduled_task_id. It stops at once. To pause instead, use schedule_save with enabled=false.",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"scheduled_task_id":{"type":"string"}},"required":["scheduled_task_id"]}`),
		ExposeToModel: exposeScheduledTaskTools,
		TargetCheck:   ctrlmcp.TargetCallerSelf,
	}, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := svc.HandleDeleteScheduledTaskMCP(ctx, caller.SessionID, args)
		return res, mapSchedMCPErr(ctrlmcp.ToolScheduleDelete, err)
	})
}

type schedulingSlashCtx struct {
	Svc     *agentsvc.Service
	GoalMod *goal.Module
	OrcMod  *orchestrator.Module
}

func handleSchedulingSlashCommand(
	ctx context.Context,
	sc schedulingSlashCtx,
	sessionID string,
	prompt string,
	hasNonText bool,
) (agentsvc.SlashCommandResult, error) {
	svc, goalMod, orcMod := sc.Svc, sc.GoalMod, sc.OrcMod
	// 1. All-engine /goal command routing.
	if gCmd, err := goal.ParseCommand(prompt, hasNonText); err != nil {
		return agentsvc.SlashCommandResult{Handled: true}, err
	} else if gCmd != nil {
		curStatus := ""
		if curSess, _, ok := svc.FindSession(sessionID); ok && curSess.Schedulers.Goal != nil {
			curStatus = curSess.Schedulers.Goal.Status
		}
		res, err := goalMod.ApplyCommand(ctx, sessionID, gCmd)
		if err != nil {
			return agentsvc.SlashCommandResult{Handled: true}, err
		}
		svc.EmitGoalState(sessionID, res.Goal)
		return agentsvc.SlashCommandResult{
			Handled:       true,
			Session:       res.Session,
			StartPrompt:   res.StartPrompt,
			TitleSeed:     gCmd.Objective,
			StopActiveRun: goal.CommandStopsActiveRun(gCmd, curStatus),
		}, nil
	}

	// 2. All-engine /orchestrator (/orc) command routing.
	if oCmd, err := orchestrator.ParseCommand(prompt, hasNonText); err != nil {
		return agentsvc.SlashCommandResult{Handled: true}, err
	} else if oCmd != nil {
		sess, _, ok := svc.FindSession(sessionID)
		if !ok {
			return agentsvc.SlashCommandResult{Handled: true}, agentsvc.ErrSessionNotFound
		}
		switch oCmd.Type {
		case orchestrator.CommandEnable:
			if err := orcMod.Enable(&sess, oCmd.PlannerSlot, oCmd.ExecutorSlot); err != nil {
				return agentsvc.SlashCommandResult{Handled: true}, err
			}
		case orchestrator.CommandDisable:
			if err := orcMod.Disable(&sess); err != nil {
				return agentsvc.SlashCommandResult{Handled: true}, err
			}
		case orchestrator.CommandForceReview:
			if err := orcMod.ForceReview(&sess); err != nil {
				return agentsvc.SlashCommandResult{Handled: true}, err
			}
		case orchestrator.CommandShow:
			detail := "Orchestrator is disabled."
			if sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
				detail = fmt.Sprintf("Orchestrator active: phase=%s planner=%s executor=%s",
					sess.Schedulers.Orchestrator.Phase,
					sess.Schedulers.Orchestrator.PlannerSlot,
					sess.Schedulers.Orchestrator.ExecutorSlot,
				)
			}
			svc.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
				Module:      orchestrator.ModuleID,
				EventKind:   "orchestrator_status",
				Title:       "Orchestrator status",
				Detail:      detail,
				CreatedAtMs: time.Now().UnixMilli(),
			})
		}
		latest, _, _ := svc.FindSession(sessionID)
		return agentsvc.SlashCommandResult{
			Handled: true,
			Session: latest,
		}, nil
	}

	return agentsvc.SlashCommandResult{}, nil
}

// Scheduling returns the daemon's wired SchedulingRuntime (Goal, Room, Orchestrator, ctrlmcp, Worktrees).
func (s *Server) Scheduling() *SchedulingRuntime {
	return s.sched
}

// AgentService returns the daemon's underlying *agentsvc.Service.
func (s *Server) AgentService() *agentsvc.Service {
	return s.agent
}
