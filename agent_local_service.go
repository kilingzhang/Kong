package main

import (
	"context"
	"kong/internal/agentsvc"
)

// localCodexService supports the desktop fallback used by headless UI tests.
type localAgentService interface {
	FirstUserMessages(context.Context, []string) agentsvc.FirstUserMessagesResult
	AddKongCLIToPath(ctx context.Context) (agentsvc.KongCLICommandState, error)
	AddProject(name, rootPath string) (agentsvc.Project, agentsvc.IndexSnapshot, error)
	AntigravityBinaryStatus(ctx context.Context) agentsvc.CodexBinaryState
	AntigravityStatus(ctx context.Context) agentsvc.AntigravityStatus
	ArchivePolicy() agentsvc.ArchivePolicyConfig
	ArchiveSession(ctx context.Context, sessionID string) (agentsvc.IndexSnapshot, error)
	AuthenticateClaudeMCPServer(ctx context.Context, sessionID, serverName string) (string, error)
	CancelAntigravityBinaryInstall(ctx context.Context, operationID string) (agentsvc.CodexBinaryState, error)
	CancelAntigravityLogin(ctx context.Context) (agentsvc.AntigravityStatus, error)
	CancelClaudeLogin(ctx context.Context) (agentsvc.ClaudeStatus, error)
	CancelCodexBinaryInstall(ctx context.Context, operationID string) (agentsvc.CodexBinaryState, error)
	CancelExternalCLIBinaryOp(ctx context.Context, driver, operationID string) (agentsvc.CodexBinaryState, error)
	CheckAntigravityBinaryUpdates(ctx context.Context) (agentsvc.CodexBinaryState, error)
	CheckCodexBinaryUpdates(ctx context.Context) (agentsvc.CodexBinaryState, error)
	CheckExternalCLIBinaryUpdates(ctx context.Context, driver string) (agentsvc.CodexBinaryState, error)
	ClaudeMCPServerStatus(ctx context.Context, sessionID string) ([]agentsvc.ClaudeMCPServerStatus, error)
	ClaudePermissionRules(ctx context.Context, sessionID string) ([]agentsvc.ClaudePermissionRule, error)
	ClaudeStatus(ctx context.Context) agentsvc.ClaudeStatus
	CloseSideChat(ctx context.Context, sessionID string) (agentsvc.IndexSnapshot, bool, error)
	CodexBinaryStatus(ctx context.Context) agentsvc.CodexBinaryState
	CompactSession(ctx context.Context, sessionID string) error
	ConfigureAntigravityAuth(ctx context.Context, cfg agentsvc.AntigravityAuthConfig) (agentsvc.AntigravityStatus, error)
	ConfigureAntigravityBinary(ctx context.Context, cfg agentsvc.CodexBinaryConfig) (agentsvc.CodexBinaryState, error)
	ConfigureArchivePolicy(ctx context.Context, cfg agentsvc.ArchivePolicyConfig) agentsvc.ArchivePolicyConfig
	ConfigureClaude(ctx context.Context, cfg agentsvc.ClaudeConfig) (agentsvc.ClaudeStatus, error)
	ConfigureCodexBinary(ctx context.Context, cfg agentsvc.CodexBinaryConfig) (agentsvc.CodexBinaryState, error)
	ConfigureExternalCLIBinary(ctx context.Context, driver string, cfg agentsvc.CodexBinaryConfig) (agentsvc.CodexBinaryState, error)
	ConfigureExternalCLISharedPolicy(ctx context.Context, policy string, intervalHours float64) map[string]agentsvc.CodexBinaryState
	CreateSessionWithOptions(opts agentsvc.CreateSessionOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	CreateSideChat(opts agentsvc.CreateSideChatOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	DeleteProfile(id string) (agentsvc.IndexSnapshot, error)
	DeleteSession(ctx context.Context, sessionID string) (agentsvc.IndexSnapshot, error)
	DismissSessionWarning(sessionID, msg string) bool
	EnqueueTurn(ctx context.Context, opts agentsvc.StartTurnOptions) (agentsvc.EnqueueTurnResult, error)
	ExternalCLIBinaryStatus(ctx context.Context, driver string) (agentsvc.CodexBinaryState, error)
	ExternalCLIRuntimesStatus(ctx context.Context) map[string]agentsvc.CodexBinaryState
	ExternalEngineModels(ctx context.Context, engine string, refresh bool) ([]agentsvc.ModelOption, error)
	ForkSession(ctx context.Context, opts agentsvc.ForkSessionOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	GenerateClaudeText(ctx context.Context, req agentsvc.ClaudeTextGenRequest) (agentsvc.ClaudeTextGenResult, error)
	HydrateSession(ctx context.Context, sessionID string) (agentsvc.HydrateResult, error)
	Index() agentsvc.IndexSnapshot
	InstallKongCLI(ctx context.Context) (agentsvc.KongCLICommandState, error)
	InterruptTurn(ctx context.Context, sessionID string) error
	KongCLIStatus(ctx context.Context) agentsvc.KongCLICommandState
	ListSkills(ctx context.Context, projectID string, forceReload bool) ([]agentsvc.SkillMeta, error)
	LoadCodexWireTrace(ctx context.Context, sessionID string, afterOffset int64, limit int) (agentsvc.CodexWireTraceSnapshot, error)
	LoadCodexWireTraceTurn(ctx context.Context, sessionID string, turnIndex int) (agentsvc.CodexWireTurnDetailResult, error)
	LoadItemDetail(ctx context.Context, sessionID, turnID, itemID string, offset, maxBytes int) (agentsvc.ItemDetailChunkResult, error)
	LoadOlderTurns(ctx context.Context, sessionID, beforeTurnID string, budget int) (agentsvc.OlderTurnsResult, error)
	LoadTurnItems(ctx context.Context, sessionID, turnID, beforeItemID string, budget int) (agentsvc.TurnItemsPageResult, error)
	LogoutAntigravity(ctx context.Context) (agentsvc.AntigravityStatus, error)
	LogoutClaude(ctx context.Context) (agentsvc.ClaudeStatus, error)
	MarkSessionRead(sessionID string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	MaybeAutoCheckAntigravityBinary(ctx context.Context, force bool) (agentsvc.CodexBinaryState, error)
	MaybeAutoCheckCodexBinary(ctx context.Context, force bool) (agentsvc.CodexBinaryState, error)
	MaybeAutoCheckExternalCLIBinaries(ctx context.Context, force bool) map[string]agentsvc.CodexBinaryState
	MergeBackSideChat(ctx context.Context, sessionID string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	MovePinnedSession(sessionID string, delta int) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	MoveQueuedTurn(sessionID, queueID, targetID string, before bool) error
	Profiles() []agentsvc.ExecutionProfile
	PromoteSideChat(sessionID string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	RefreshAntigravityModels(ctx context.Context) (agentsvc.AntigravityStatus, error)
	RefreshClaudeModels(ctx context.Context) (agentsvc.ClaudeStatus, error)
	RefreshClaudeStatus(ctx context.Context, force bool) (agentsvc.ClaudeStatus, error)
	ReconnectClaudeMCPServer(ctx context.Context, sessionID, serverName string) error
	RegenerateSessionTitle(ctx context.Context, sessionID string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	RemoveClaudeInstance(ctx context.Context, id string) (agentsvc.ClaudeStatus, error)
	RemoveProject(projectID string) (agentsvc.IndexSnapshot, error)
	RemoveQueuedTurn(sessionID, queueID string) (agentsvc.QueuedTurn, []agentsvc.QueuedTurn, bool, error)
	RenameSession(ctx context.Context, sessionID, title string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	RespondRequest(ctx context.Context, sessionID, requestID string, decision agentsvc.RequestDecision) error
	RevertSession(ctx context.Context, sessionID, beforeTurnID string) (agentsvc.HydrateResult, error)
	RollbackSession(ctx context.Context, sessionID string, numTurns uint32) (agentsvc.HydrateResult, error)
	SearchFiles(ctx context.Context, projectID, query string, limit int) ([]agentsvc.FuzzyFileHit, error)
	SelectClaudeInstance(ctx context.Context, id string) (agentsvc.ClaudeStatus, error)
	SetProjectPinned(projectID string, pinned bool) (agentsvc.Project, agentsvc.IndexSnapshot, error)
	SetProjectScripts(projectID string, scripts []agentsvc.ProjectScript) (agentsvc.Project, agentsvc.IndexSnapshot, error)
	SetPromptSuggestionsEnabled(enabled bool)
	SetSessionPinned(sessionID string, pinned bool) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	SetSessionSelection(sessionID, engine, model, effort, serviceTier string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	SetSessionSelectionFull(sessionID string, upd agentsvc.SessionSelectionUpdate) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	SetSessionSettled(sessionID string, settled bool) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	StartAntigravityBinaryInstall(ctx context.Context, opts agentsvc.CodexInstallOptions) (agentsvc.CodexBinaryState, error)
	StartAntigravityBinaryUpdate(ctx context.Context) (agentsvc.CodexBinaryState, error)
	StartAntigravityLogin(ctx context.Context) (agentsvc.AntigravityStatus, error)
	StartClaudeLogin(ctx context.Context) (agentsvc.ClaudeStatus, error)
	StartCodexBinaryInstall(ctx context.Context, opts agentsvc.CodexInstallOptions) (agentsvc.CodexBinaryState, error)
	StartCodexBinaryUpdate(ctx context.Context) (agentsvc.CodexBinaryState, error)
	StartExternalCLIBinaryInstall(ctx context.Context, driver string) (agentsvc.CodexBinaryState, error)
	StartExternalCLIBinaryUpdate(ctx context.Context, driver string) (agentsvc.CodexBinaryState, error)
	StartReview(ctx context.Context, opts agentsvc.ReviewStartOptions) (agentsvc.Session, string, error)
	StartTurnWithOptions(ctx context.Context, sessionID, prompt string, opts agentsvc.TurnOptions) (agentsvc.Session, string, error)
	Status(ctx context.Context) agentsvc.DaemonStatus
	SteerQueuedTurn(ctx context.Context, sessionID, queueID string) (agentsvc.SteerQueuedTurnResult, error)
	SteerTurnDetailed(ctx context.Context, opts agentsvc.StartTurnOptions) (agentsvc.Session, string, bool, error)
	StopClaudeTask(ctx context.Context, sessionID, taskID string) error
	SubmitAntigravityAuthCallback(ctx context.Context, rawCallbackURL string) (agentsvc.AntigravityStatus, error)
	SubmitClaudeMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error
	SyncExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentsvc.IndexSnapshot, error)
	SyncExternalClaudeThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentsvc.IndexSnapshot, error)
	SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool) (int, agentsvc.IndexSnapshot, error)
	UnarchiveSession(ctx context.Context, sessionID string) (agentsvc.Session, agentsvc.IndexSnapshot, error)
	UninstallAntigravityBinary(ctx context.Context) (agentsvc.CodexBinaryState, error)
	UninstallCLIRuntime(ctx context.Context, driver string) (agentsvc.CodexBinaryState, error)
	UninstallCodexBinary(ctx context.Context) (agentsvc.CodexBinaryState, error)
	UninstallKongCLI(ctx context.Context) (agentsvc.KongCLICommandState, error)
	UpsertClaudeInstance(ctx context.Context, inst agentsvc.ClaudeAccountInstance) (agentsvc.ClaudeStatus, error)
	UpsertProfile(profile agentsvc.ExecutionProfile) (agentsvc.ExecutionProfile, agentsvc.IndexSnapshot, error)
	ListScheduledTasks() agentsvc.ScheduledTaskListResult
	UpsertScheduledTask(ctx context.Context, input agentsvc.ScheduledTaskUpsertInput) (agentsvc.ScheduledTask, error)
	SetScheduledTaskEnabled(input agentsvc.ScheduledTaskSetEnabledInput) (agentsvc.ScheduledTask, error)
	DeleteScheduledTask(id string) error
	RunScheduledTaskNow(ctx context.Context, id string) (agentsvc.ScheduledTaskRunNowResult, error)
	RotateScheduledTaskWebhookToken(id string) (agentsvc.ScheduledTask, error)
	ListScheduledTaskWebhookDeliveries(taskID string) (agentsvc.ScheduledTaskListWebhookDeliveriesResult, error)
	GetScheduledTaskWebhookDelivery(taskID, deliveryID string) (agentsvc.ScheduledTaskGetWebhookDeliveryResult, error)
}
