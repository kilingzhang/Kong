//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/claude"
	"kong/internal/agentsvc/codex"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
	"kong/internal/agentsvc/pi"
	"kong/internal/agentsvc/remote"
	"kong/internal/agentsvc/sched/goal"
	"kong/internal/agentsvc/sched/orchestrator"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/agentsvc/sched/swarm"
	"kong/internal/agentsvc/worktree"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// SchedulingRuntimeOptions configures wiring concrete drivers, worktrees, ctrlmcp gateway,
// HookChain, and built-in Goal/Orchestrator/Swarm scheduler modules onto an *agentsvc.Service.
type SchedulingRuntimeOptions struct {
	KongExecutable         string
	Drivers                map[string]agentsvc.ProviderDriver
	Worktrees              agentsvc.WorktreeManager
	DisableMCPHTTP         bool
	SkipOrphanReclaim      bool
	RemoteDialer           remote.ClientDialer
	ClaudeProbe            agentproto.ClaudeProbeFunc
	AntigravityConnFactory agentproto.AntigravityConnFactory
	// DB is kong.db, where rooms keep their records.
	DB *kongdb.DB
}

// SchedulingRuntime holds the concrete multi-engine scheduling modules wired onto an *agentsvc.Service.
type SchedulingRuntime struct {
	Service      *agentsvc.Service
	Gateway      *ctrlmcp.Gateway
	HookChain    *agentsvc.HookChainRunner
	Worktrees    agentsvc.WorktreeManager
	Goal         *goal.Module
	Orchestrator *orchestrator.Module
	Swarm        *swarm.Module
	Room         *room.Module
}

// AttachSchedulingRuntime wires concrete drivers (codex, claude, acp, remote), worktree pool
// (+ startup orphan reclamation), lazy HTTP ctrlmcp Gateway, HookChainRunner, built-in Goal,
// Orchestrator, and Swarm modules, all 7 control tools, SwarmAuthLookup, slash command routing,
// and user-interjection handling onto svc.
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
				return nil, false
			}
			return &sess, true
		},
	})
	if err != nil {
		return nil, fmt.Errorf("init ctrlmcp gateway: %w", err)
	}
	svc.SetMCPGateway(gw)

	// 3. HookChain + orthogonal built-in scheduler modules (Goal 10 -> Swarm 20 -> Orchestrator 30).
	hc := agentsvc.NewHookChain(svc.ProfileRegistry())
	goalMod := goal.New(svc)
	orcMod := orchestrator.New(svc)
	swarmMod := swarm.New(svc)
	roomMod := room.New(svc, room.Options{DB: opts.DB, StartMember: roomMemberStarter(svc)})

	// Link Goal Guard [32] to Swarm pending work inspector (DeferredToSwarmWake).
	// The hook chain asks every module, so a Goal also sleeps while its room has work.
	goalMod.SetSwarmPendingInspector(swarmMod)

	hc.Register(goalMod)
	hc.Register(swarmMod)
	hc.Register(roomMod)
	hc.Register(orcMod)
	svc.SetHookChain(hc)

	// Wire live Swarm membership & spawn ownership checks into ctrlmcp lock-held TargetCheck validation.
	gw.SetSwarmAuth(swarmAuthAdapter{
		swarmMod: swarmMod,
		svc:      svc,
	})

	kongExe := strings.TrimSpace(opts.KongExecutable)
	if kongExe == "" {
		kongExe, _ = os.Executable()
	}

	// Register all built-in control tool handlers on ctrlmcp Gateway (preserving built-in policy defaults).
	registerBuiltInControlTools(gw, svc, goalMod, orcMod, swarmMod, kongExe)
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
		remote.NewDriver(remote.Options{
			Dial: opts.RemoteDialer,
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

	// 5. All-engine slash commands (/goal, /orchestrator / /orc, /swarm) & Orchestrator user interjection.
	sc := schedulingSlashCtx{Svc: svc, GoalMod: goalMod, OrcMod: orcMod, SwarmMod: swarmMod}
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
		Swarm:        swarmMod,
		Room:         roomMod,
	}, nil
}

func registerBuiltInControlTools(
	gw *ctrlmcp.Gateway,
	svc *agentsvc.Service,
	goalMod *goal.Module,
	orcMod *orchestrator.Module,
	swarmMod *swarm.Module,
	kongExe string,
) {
	registerGoalAndPlanTools(gw, svc, goalMod, orcMod)
	registerSwarmTools(gw, svc, swarmMod)
	registerWorktreeTools(gw, svc)
	registerServiceTools(gw, svc)
	registerScheduleTools(gw, svc)
	registerVisualCardTools(gw, svc, kongExe)
}

func registerGoalAndPlanTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service, goalMod *goal.Module, orcMod *orchestrator.Module) {
	_ = gw.SetToolHandler(ctrlmcp.ToolBotReport, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		if err := svc.RecordBotReport(caller.SessionID, args); err != nil {
			return nil, err
		}
		return json.RawMessage(`{"ok":true}`), nil
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotRoutine, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotRoutine(ctx, caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolBotOffer, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotOffer(caller.SessionID, args)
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
	_ = gw.SetToolHandler(ctrlmcp.ToolHandOver, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleHandOver(caller.SessionID, args)
	})
	_ = gw.SetToolHandler(ctrlmcp.ToolSecretRequest, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleSecretRequest(caller.SessionID, args)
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

func registerSwarmTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service, swarmMod *swarm.Module) {
	_ = gw.SetToolHandler(ctrlmcp.ToolSwarmManage, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return swarmMod.HandleToolCall(ctx, caller.SessionID, ctrlmcp.ToolSwarmManage, args)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSwarmPost, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return swarmMod.HandleToolCall(ctx, caller.SessionID, ctrlmcp.ToolSwarmPost, args)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSwarmBoard, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return swarmMod.HandleToolCall(ctx, caller.SessionID, ctrlmcp.ToolSwarmBoard, args)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolSwarmWait, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		res, err := swarmMod.HandleToolCall(ctx, caller.SessionID, ctrlmcp.ToolSwarmWait, args)
		if err == nil {
			svc.RecordControlSignal(caller.SessionID, ctrlmcp.ToolSwarmWait, args)
		}
		return res, err
	})
}

func registerWorktreeTools(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.SetToolHandler(ctrlmcp.ToolWorktreeStatus, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleWorktreeStatusMCP(ctx, caller.SessionID, args)
	})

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
		return sess != nil && !sess.ActsAsBot() && !sess.IsHiddenChild() && strings.TrimSpace(sess.Lineage.ParentSessionID) == ""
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
		Description:   "List scheduled tasks. Omit project_id for this session's project, or pass \"*\" for every project. Pass a scheduled_task_id to inspect a single task.",
		InputSchema:   json.RawMessage(`{"type":"object","properties":{"project_id":{"type":"string"},"scheduled_task_id":{"type":"string"}}}`),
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
		Description:   "Create or partially update a scheduled task (fixed_time, once, interval, or webhook). Omit scheduled_task_id to create; pass it to update only given fields (enabled=false pauses).",
		InputSchema:   scheduledTaskDeviceSchema(json.RawMessage(`{"type":"object","properties":{"scheduled_task_id":{"type":"string"},"project_id":{"type":"string"},"title":{"type":"string"},"prompt":{"type":"string"},"enabled":{"type":"boolean"},"bind_to_current_session":{"type":"boolean"},"fresh_session":{"type":"boolean"},"client_request_id":{"type":"string"},"schedule":{"type":"object","properties":{"type":{"type":"string","enum":["fixed_time","once","interval","webhook"]},"time_of_day":{"type":"string"},"weekdays":{"type":"array","items":{"type":"integer","minimum":0,"maximum":6}},"run_at":{"type":"string"},"every_ms":{"type":"integer","minimum":60000}},"required":["type"]}}}`)),
		ExposeToModel: exposeScheduledTaskTools,
		ResolveRisk:   scheduleSaveRisk,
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

// scheduleSaveRisk asks the user before a session a bot started saves a
// scheduled task, because tasks spend the user's usage while they are away.
func scheduleSaveRisk(sess *agentproto.Session, _ json.RawMessage) agentproto.CapabilityRisk {
	if sess != nil && sess.BotID != "" {
		return agentproto.CapabilityRiskConfirm
	}
	return agentproto.CapabilityRiskWrite
}

type swarmAuthAdapter struct {
	swarmMod *swarm.Module
	svc      *agentsvc.Service
}

func (a swarmAuthAdapter) LookupMember(swarmID, memberName string) (ctrlmcp.SwarmMemberInfo, bool) {
	if a.swarmMod == nil {
		return ctrlmcp.SwarmMemberInfo{}, false
	}
	rec, found, err := a.swarmMod.Board().FindMember(swarmID, memberName)
	if err != nil || !found {
		return ctrlmcp.SwarmMemberInfo{}, false
	}
	return a.memberInfoFromRecord(swarmID, rec), true
}

func (a swarmAuthAdapter) LookupSessionMember(sessionID string) (ctrlmcp.SwarmMemberInfo, bool) {
	if a.swarmMod == nil || a.svc == nil {
		return ctrlmcp.SwarmMemberInfo{}, false
	}
	sess, _, ok := a.svc.FindSession(sessionID)
	if !ok {
		sess, _, ok = a.svc.FindSessionAny(sessionID)
	}
	if !ok || sess.Schedulers.Swarm == nil || strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) == "" {
		return ctrlmcp.SwarmMemberInfo{}, false
	}
	swarmID := sess.Schedulers.Swarm.SwarmID
	rec, found, err := a.swarmMod.Board().FindMemberBySession(swarmID, sess.ID)
	if err != nil || !found {
		rec, found, err = a.swarmMod.Board().FindMember(swarmID, sess.Schedulers.Swarm.MemberName)
	}
	if err != nil || !found {
		return ctrlmcp.SwarmMemberInfo{}, false
	}
	info := a.memberInfoFromRecord(swarmID, rec)
	if info.ParentSessionID == "" {
		info.ParentSessionID = sess.Lineage.ParentSessionID
	}
	return info, true
}

func (a swarmAuthAdapter) memberInfoFromRecord(swarmID string, rec swarm.MemberRecord) ctrlmcp.SwarmMemberInfo {
	parentSessID := ""
	if a.svc != nil && strings.TrimSpace(rec.SessionID) != "" {
		if sess, _, ok := a.svc.FindSessionAny(rec.SessionID); ok {
			parentSessID = sess.Lineage.ParentSessionID
		}
	}
	return ctrlmcp.SwarmMemberInfo{
		SwarmID:         swarmID,
		SessionID:       rec.SessionID,
		MemberName:      rec.Name,
		Role:            rec.Role,
		SpawnedBy:       rec.SpawnedBy,
		ParentSessionID: parentSessID,
		Killed:          rec.Killed,
	}
}

type schedulingSlashCtx struct {
	Svc      *agentsvc.Service
	GoalMod  *goal.Module
	OrcMod   *orchestrator.Module
	SwarmMod *swarm.Module
}

func handleSchedulingSlashCommand(
	ctx context.Context,
	sc schedulingSlashCtx,
	sessionID string,
	prompt string,
	hasNonText bool,
) (agentsvc.SlashCommandResult, error) {
	svc, goalMod, orcMod, swarmMod := sc.Svc, sc.GoalMod, sc.OrcMod, sc.SwarmMod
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

	// 3. All-engine /swarm command routing.
	trimmed := strings.TrimSpace(prompt)
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "/swarm") {
		rest := trimmed[len("/swarm"):]
		if rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\n' || rest[0] == '\r' {
			return applySwarmSlashCommand(ctx, svc, swarmMod, sessionID, strings.TrimSpace(rest), hasNonText)
		}
	}

	return agentsvc.SlashCommandResult{}, nil
}

func applySwarmSlashCommand(
	ctx context.Context,
	svc *agentsvc.Service,
	swarmMod *swarm.Module,
	sessionID string,
	arg string,
	hasNonText bool,
) (agentsvc.SlashCommandResult, error) {
	fields := strings.Fields(arg)
	if len(fields) == 0 || strings.EqualFold(fields[0], "status") || strings.EqualFold(fields[0], "show") {
		if hasNonText {
			return agentsvc.SlashCommandResult{}, nil
		}
		sess, _, ok := svc.FindSession(sessionID)
		if !ok {
			return agentsvc.SlashCommandResult{Handled: true}, agentsvc.ErrSessionNotFound
		}
		detail := "Swarm collaboration is not active."
		if sess.Schedulers.Swarm != nil && sess.Schedulers.Swarm.SwarmID != "" {
			if snap, err := swarmMod.DeriveSnapshot(sess.Schedulers.Swarm.SwarmID); err == nil {
				detail = fmt.Sprintf("Swarm %s: %d members, head #%d", snap.SwarmID, len(snap.Members), snap.HeadSeq)
			}
		}
		svc.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
			Module:      swarm.ModuleID,
			EventKind:   "swarm_status",
			Title:       "Swarm status",
			Detail:      detail,
			CreatedAtMs: time.Now().UnixMilli(),
		})
		return agentsvc.SlashCommandResult{Handled: true, Session: sess}, nil
	}

	sub := strings.ToLower(fields[0])
	switch sub {
	case "stop", "end", "off":
		if hasNonText {
			return agentsvc.SlashCommandResult{}, nil
		}
		if _, _, ok := svc.FindSession(sessionID); !ok {
			return agentsvc.SlashCommandResult{Handled: true}, agentsvc.ErrSessionNotFound
		}
		if err := swarmMod.EndCollaboration(ctx, sessionID); err != nil {
			return agentsvc.SlashCommandResult{Handled: true}, err
		}
		latest, _, _ := svc.FindSession(sessionID)
		return agentsvc.SlashCommandResult{Handled: true, Session: latest}, nil

	case "mode":
		if hasNonText {
			return agentsvc.SlashCommandResult{}, nil
		}
		if _, _, ok := svc.FindSession(sessionID); !ok {
			return agentsvc.SlashCommandResult{Handled: true}, agentsvc.ErrSessionNotFound
		}
		if len(fields) < 2 {
			return agentsvc.SlashCommandResult{Handled: true}, fmt.Errorf("%w: mode requires adaptive or strict", swarm.ErrInvalidArgument)
		}
		_, err := swarmMod.HandleManage(ctx, sessionID, swarm.ManageArgs{
			Action: "mode",
			Mode:   fields[1],
		})
		if err != nil {
			return agentsvc.SlashCommandResult{Handled: true}, err
		}
		latest, _, _ := svc.FindSession(sessionID)
		return agentsvc.SlashCommandResult{Handled: true, Session: latest}, nil

	case "post":
		if hasNonText {
			return agentsvc.SlashCommandResult{}, nil
		}
		if _, _, ok := svc.FindSession(sessionID); !ok {
			return agentsvc.SlashCommandResult{Handled: true}, agentsvc.ErrSessionNotFound
		}
		text := strings.TrimSpace(arg[len(fields[0]):])
		if text == "" {
			return agentsvc.SlashCommandResult{Handled: true}, fmt.Errorf("%w: message text is required", swarm.ErrInvalidArgument)
		}
		_, err := swarmMod.HandlePostMessage(ctx, sessionID, swarm.PostMessageArgs{Text: text})
		if err != nil {
			return agentsvc.SlashCommandResult{Handled: true}, err
		}
		latest, _, _ := svc.FindSession(sessionID)
		return agentsvc.SlashCommandResult{Handled: true, Session: latest}, nil

	default:
		if _, _, ok := svc.FindSession(sessionID); !ok {
			return agentsvc.SlashCommandResult{Handled: true}, agentsvc.ErrSessionNotFound
		}
		mode := swarm.ModeAdaptive
		var goalWords []string
		for _, tok := range fields {
			switch strings.ToLower(tok) {
			case "--strict":
				mode = swarm.ModeStrict
			case "--adaptive", "--auto":
				mode = swarm.ModeAdaptive
			default:
				goalWords = append(goalWords, tok)
			}
		}
		goalText := strings.TrimSpace(strings.Join(goalWords, " "))
		if goalText == "" {
			return agentsvc.SlashCommandResult{Handled: true}, fmt.Errorf("%w: swarm goal is required", swarm.ErrInvalidArgument)
		}
		_, err := swarmMod.StartCollaboration(ctx, sessionID, swarm.StartOptions{
			Goal: goalText,
			Mode: mode,
		})
		if err != nil {
			return agentsvc.SlashCommandResult{Handled: true}, err
		}
		latest, _, _ := svc.FindSession(sessionID)
		return agentsvc.SlashCommandResult{
			Handled:     true,
			Session:     latest,
			StartPrompt: fmt.Sprintf("Coordinate the Swarm collaboration for this goal: %s", goalText),
			TitleSeed:   goalText,
		}, nil
	}
}

// SwarmBoardDeltaNotification is the wire payload for dirty-checked cursor-paged `agent/swarmBoardDelta` notifications.
type SwarmBoardDeltaNotification struct {
	SessionID string                     `json:"session_id"`
	Delta     agentproto.SwarmBoardDelta `json:"delta"`
}

func marshalBoundedSwarmBoardDeltaNotification(sessionID string, delta agentproto.SwarmBoardDelta) (SwarmBoardDeltaNotification, []byte, bool) {
	notif := SwarmBoardDeltaNotification{
		SessionID: sessionID,
		Delta:     delta,
	}
	raw, err := json.Marshal(notif)
	if err != nil {
		return SwarmBoardDeltaNotification{}, nil, false
	}
	if len(raw) <= swarm.MaxBoardDeltaBytes {
		return notif, raw, true
	}

	// Enforce strict <= 32 KiB per-frame wire ceiling by popping trailing messages one by one,
	// setting HasMore=true and recomputing LastSeq from the last retained message (or 0 if none fit)
	// so the client cursor never skips dropped messages.
	trimmed := delta
	if len(delta.Messages) > 0 {
		trimmed.Messages = append([]agentproto.SwarmBoardMessage(nil), delta.Messages...)
	}
	for len(raw) > swarm.MaxBoardDeltaBytes && len(trimmed.Messages) > 0 {
		trimmed.Messages = trimmed.Messages[:len(trimmed.Messages)-1]
		trimmed.HasMore = true
		if len(trimmed.Messages) > 0 {
			trimmed.LastSeq = trimmed.Messages[len(trimmed.Messages)-1].Seq
		} else {
			trimmed.LastSeq = 0
		}
		notif.Delta = trimmed
		raw, err = json.Marshal(notif)
		if err != nil {
			return SwarmBoardDeltaNotification{}, nil, false
		}
	}
	if len(raw) > swarm.MaxBoardDeltaBytes {
		return SwarmBoardDeltaNotification{}, nil, false
	}
	return notif, raw, true
}

func (s *Server) emitDirtyCheckedSwarmBoardDelta(sessionID string, delta agentproto.SwarmBoardDelta) {
	if sessionID == "" || strings.TrimSpace(delta.SwarmID) == "" {
		return
	}
	_, raw, ok := marshalBoundedSwarmBoardDeltaNotification(sessionID, delta)
	if !ok {
		return
	}

	digest := sha256.Sum256(raw)
	key := sessionID + "\x00" + delta.SwarmID

	s.agentSubState.swarmDeltaMu.Lock()
	if s.agentSubState.swarmDeltaDigests == nil {
		s.agentSubState.swarmDeltaDigests = make(map[string][32]byte)
	}
	if prev, ok := s.agentSubState.swarmDeltaDigests[key]; ok && prev == digest {
		s.agentSubState.swarmDeltaMu.Unlock()
		return
	}
	s.agentSubState.swarmDeltaDigests[key] = digest
	s.agentSubState.swarmDeltaMu.Unlock()

	s.agentSubState.agentSubMu.RLock()
	peers := s.agentSubState.agentSubs[sessionID]
	for cl := range peers {
		cl.enqueueEvent("agent/swarmBoardDelta", raw)
	}
	s.agentSubState.agentSubMu.RUnlock()
}

// Scheduling returns the daemon's wired SchedulingRuntime (Goal, Orchestrator, Swarm, ctrlmcp, Worktrees).
func (s *Server) Scheduling() *SchedulingRuntime {
	return s.sched
}

// AgentService returns the daemon's underlying *agentsvc.Service.
func (s *Server) AgentService() *agentsvc.Service {
	return s.agent
}

// dialRemoteAgentHost connects to a configured paired remote kongd host over kong.control.v1
// for remote.Driver cross-host child execution, preferring the server's live PeerHub connection
// and falling back to host-policy-filtered multi-channel dialing.
func (s *Server) dialRemoteAgentHost(ctx context.Context, serverID string) (remote.ControlClient, error) {
	want := strings.TrimSpace(serverID)
	if s.transports.peerHub != nil {
		if _, ok := s.transports.peerHub.PeerClient(want); ok {
			return &peerControlClient{hub: s.transports.peerHub, nodeID: want}, nil
		}
	}
	if s.transports.hosts == nil {
		return nil, fmt.Errorf("remote host store unavailable for %q", serverID)
	}
	out, err := s.transports.hosts.list()
	if err != nil {
		return nil, err
	}
	var found *kongproto.HostRecord
	for i := range out.Hosts {
		h := out.Hosts[i]
		if h.Disabled {
			continue
		}
		if h.ID == want || h.HostID == want || strings.EqualFold(h.Label, want) {
			cp := h
			found = &cp
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("remote host %q not found", serverID)
	}
	// A device is reached on its link; a server reached only by SSH gets an
	// SSH link the client owns and closes.
	var link meshconn.Link
	endpoint := recordSSHEndpoint(*found)
	if key := recordDeviceKey(*found); key != "" {
		link = s.transports.links.Link(key)
		endpoint = kongproto.FormatIrohP2PEndpoint(key)
	}
	if endpoint == "" {
		return nil, fmt.Errorf("remote host %q has no device key or SSH endpoint", found.Label)
	}
	adapter := &remoteControlClientAdapter{
		subs: make(map[uint64]remoteEventSub),
	}
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:    endpoint,
		Link:        link,
		HostLabel:   found.Label,
		SSHAgent:    found.SSHAgent,
		ClientLabel: "kongd-remote-driver",
		ClientKind:  "agent",
		OnEvent:     adapter.onEvent,
		OnFlood: func(rec kongrpc.FloodRecord) {
			s.recordFlood(peerDeviceID(*found), rec)
		},
		OnPause: func(rec kongrpc.PauseRecord) {
			s.recordPause(peerDeviceID(*found), rec)
		},
		OnRequest: func(rec kongrpc.RequestRecord) {
			s.recordRequest(peerDeviceID(*found), rec)
		},
	})
	if err != nil {
		return nil, err
	}
	adapter.client = cli
	return adapter, nil
}

// peerControlClient reaches a linked computer over the hub. The hub replaces
// its connection whenever the link comes back, so every call asks for the
// current one.
type peerControlClient struct {
	hub    *peerHub
	nodeID string
}

func (c *peerControlClient) Call(ctx context.Context, method string, params any, result any) error {
	cli, ok := c.hub.PeerClient(c.nodeID)
	if !ok {
		return kongproto.ErrLinkLost("the computer that runs the agent is offline")
	}
	return cli.Call(ctx, method, params, result)
}

func (c *peerControlClient) FollowSession(remoteSessionID string, onEvent func(agentproto.SessionEvent), onBack func(turnID string, caughtUp bool)) func() {
	return c.hub.FollowPeerSession(c.nodeID, remoteSessionID, onEvent, onBack)
}

func (c *peerControlClient) Close(context.Context) error { return nil }

type remoteEventSub struct {
	sessionID string
	handler   func(agentproto.SessionEvent)
}

// remoteControlClientAdapter owns a connection to a computer the hub is not
// linked to.
type remoteControlClientAdapter struct {
	client *kongrpc.Client
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]remoteEventSub
}

func (a *remoteControlClientAdapter) Call(ctx context.Context, method string, params any, result any) error {
	err := a.client.Call(ctx, method, params, result)
	return err
}

func (a *remoteControlClientAdapter) FollowSession(remoteSessionID string, handler func(agentproto.SessionEvent), _ func(turnID string, caughtUp bool)) func() {
	a.mu.Lock()
	a.nextID++
	id := a.nextID
	a.subs[id] = remoteEventSub{
		sessionID: strings.TrimSpace(remoteSessionID),
		handler:   handler,
	}
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		delete(a.subs, id)
		a.mu.Unlock()
	}
}

func (a *remoteControlClientAdapter) Close(ctx context.Context) error {
	a.client.Close(ctx)
	return nil
}

func (a *remoteControlClientAdapter) onEvent(ev kongrpc.SequencedEvent) {
	switch ev.Type {
	case "agent_session_event":
		var sev agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			a.dispatch(sev)
		}
	case "agent_session_events_batch":
		var batch []agentproto.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil {
			for _, sev := range batch {
				a.dispatch(sev)
			}
		}
	}
}

func (a *remoteControlClientAdapter) dispatch(sev agentproto.SessionEvent) {
	a.mu.RLock()
	var matched []func(agentproto.SessionEvent)
	for _, sub := range a.subs {
		if sub.sessionID == "" || sub.sessionID == sev.SessionID {
			matched = append(matched, sub.handler)
		}
	}
	a.mu.RUnlock()
	for _, fn := range matched {
		fn(sev)
	}
}
