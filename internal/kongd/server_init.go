//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/devicesvc"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
	"kong/internal/termsvc"
	"kong/internal/usagesvc"
	"kong/internal/wsfsmount"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
)

func (s *Server) buildAgentServiceOptions(
	db *kongdb.DB,
	resolved daemonctl.Config,
	exePath string,
	recordResource func(resourcediag.Event),
) agentsvc.Options {
	s.creationModeEnabled()
	var markers *resourcediag.SessionMarkers
	if s.protection != nil {
		markers = s.protection.markers
	}
	var sessionActivity func(string) (resourcediag.SessionActivity, bool)
	if s.resources != nil {
		sessionActivity = s.resources.SessionActivity
	}
	return agentsvc.Options{
		SelectTaskDevice:        s.selectTaskDevice,
		CreationModeEnabled:     s.creationModeEnabled,
		AIProviders:             s.aiProviders,
		DB:                      db,
		ResourceEvent:           recordResource,
		ResourceMarkers:         markers,
		ResourceToolHelper:      exePath,
		SessionResourceActivity: sessionActivity,
		StateDir:                resolved.StateDir,
		ServerSocketPath:        resolved.SocketPath,
		ServerEndpoint:          resolved.Endpoint,
		Version:                 kongproto.Version,
		CodexTransportFactory:   s.deps.CodexTransportFactory,
		OnIndexChanged:          s.publishAgentIndex,
		OnSessionIndexChanged:   s.publishAgentSessionIndex,
		OnSessionArchived: func(sessionID string) {
			s.dropSessionSubscribers(sessionID)
			if s.terms != nil {
				s.terms.CloseByAgentSession(sessionID)
			}
			if s.transports.aiProxy != nil {
				s.transports.aiProxy.UnregisterSession(sessionID)
			}
			s.ReleaseWorkspaceAttachmentBySession(sessionID)
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if s.overlays != nil {
				if ev.Type == "request_opened" && ev.Request != nil {
					s.overlays.HydratePendingRequest(ev.SessionID, ev.Request)
				}
				if ev.Item != nil && (ev.Item.Kind == "user" || ev.Item.Kind == agentproto.TurnItemKindAnsweredInput) {
					tmp := []agentproto.TurnItem{*ev.Item}
					s.overlays.HydrateTurnItems(ev.SessionID, tmp)
					if len(tmp[0].ExtensionOverlays) > 0 {
						ev.Item = &tmp[0]
						if ev.Item.ID != "" {
							if ov := ev.Item.ExtensionOverlays[kongrpc.TranslationPluginID]; ov != nil {
								_ = s.overlays.Put(kongrpc.TranslationPluginID, ev.SessionID, ev.Item.ID, "", *ov)
							}
						}
					}
				}
			}
			s.emitAgentSessionEvent(ev)
			s.handleAgentSessionEventForCreation(ev)
			if s.translator != nil {
				s.translator.ObserveSessionEvent(ev)
			}
			if s.transports.liveActivity != nil {
				s.transports.liveActivity.NotifySessionEvent(ev)
			}
		},
		OnTitleEvent: func(ev agentproto.TitleEvent) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_title_event", ev)
			s.mu.Unlock()
		},
		// Field diagnostics land in the server log, which the app's diagnostics
		// bundle already ships. Records carry ids, kinds, counts, and statuses
		// only, never message text.
		Diag: s.logDiagnostic,
		OnBinaryStateChanged: func(st agentproto.ProviderBinaryState) {
			if st.Driver == "" {
				st.Driver = agentproto.EngineCodex
			}
			s.mu.Lock()
			s.broadcastAllLocked("provider_binary_changed", st)
			s.mu.Unlock()
		},
		OnCodexStatusChanged: func(st agentproto.DaemonStatus) {
			s.mu.Lock()
			s.broadcastAllLocked("provider_status_changed", agentproto.BuildCodexProviderStatusSnapshot(st))
			s.mu.Unlock()
		},
		OnProviderStatusChanged: func(snap agentproto.ProviderStatusSnapshot) {
			s.mu.Lock()
			s.broadcastAllLocked("provider_status_changed", snap)
			s.mu.Unlock()
		},
		OnExternalCLIBinaryStateChanged: func(st agentproto.ProviderBinaryState) {
			s.mu.Lock()
			s.broadcastAllLocked("provider_binary_changed", st)
			s.mu.Unlock()
		},
		OnKongCLIStateChanged: func(st agentproto.KongCLICommandState) {
			s.mu.Lock()
			s.broadcastAllLocked("kong_cli_changed", st)
			s.mu.Unlock()
		},
		OnRateLimitsUpdated: func(lim kongproto.ProviderAccountLimits) {
			s.mu.Lock()
			s.recordAccountLimitsLocked(lim)
			s.broadcastAllLocked("account_rate_limits_updated", lim)
			s.mu.Unlock()
		},
		OnScheduledTasksChanged: func(res agentproto.ScheduledTaskListResult) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_scheduled_tasks_changed", res)
			s.mu.Unlock()
		},
		OnBotsChanged: func(res agentproto.BotListResult) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_bots_changed", res)
			s.mu.Unlock()
		},
		OnBotNotice: func(n agentproto.BotNotice) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_bot_notice", n)
			s.mu.Unlock()
		},
		OnBotDeviceCall: func(call agentproto.BotDeviceCall) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_bot_device_call", call)
			s.mu.Unlock()
		},
		OnBotScreen: func(scr agentproto.BotScreen) {
			s.mu.Lock()
			s.broadcastAllLocked("agent_bot_screen", scr)
			s.mu.Unlock()
		},
		SendBotAlert: s.sendBotAlert,
		OnDraftChanged: func(ev agentproto.DraftEvent) {
			s.mu.Lock()
			s.broadcastAllLocked("draft_changed", ev)
			s.mu.Unlock()
		},
		WebhookBaseURLFunc: s.scheduledTaskWebhookBaseURL,
		Locale:             s.currentLocale,
	}
}

func (s *Server) initUsageAndTerminalServices(
	resolved daemonctl.Config,
	hostID string,
	recordResource func(resourcediag.Event),
) error {
	agentSvc := s.agent
	usageSvc, err := usagesvc.New(usagesvc.Options{
		StateDir:          resolved.StateDir,
		HostID:            hostID,
		AllowNetworkFetch: s.deps.CodexTransportFactory == nil,
		ClaudeBinaryResolver: func(ctx context.Context) string {
			return agentSvc.ResolveExternalCLIBinaryPath(ctx, agentproto.EngineClaude)
		},
		ClaudeConfigDirs: func() []string {
			return agentSvc.ConfigDirsForDriver(agentproto.DriverClaude)
		},
		GrokBinaryResolver: func(ctx context.Context) string {
			return agentSvc.ResolveExternalCLIBinaryPath(ctx, agentproto.EngineGrok)
		},
		ServiceTierResolver: func(sessionID, turnID, model string) kongproto.Speed {
			return agentSvc.ResolveTurnSpeed(sessionID, turnID, model)
		},
		LimitsProvider: func(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
			var (
				codexLim kongproto.ProviderAccountLimits
				probed   []kongproto.ProviderAccountLimits
				wg       sync.WaitGroup
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				codexLim = agentSvc.UsageLimits(ctx, refresh)
			}()
			go func() {
				defer wg.Done()
				probed = agentSvc.ProbeDriverUsageLimits(ctx, refresh)
			}()
			wg.Wait()
			list := make([]kongproto.ProviderAccountLimits, 0, 1+len(probed))
			list = append(list, codexLim)
			if len(probed) > 0 {
				list = append(list, probed...)
			}
			return list
		},
		CodexRedeemFunc: func(ctx context.Context, requestID string) (string, error) {
			return agentSvc.ConsumeResetCredit(ctx, requestID)
		},
	})
	if err != nil {
		return err
	}
	s.usage = usageSvc
	s.terms = termsvc.NewServiceWithResourceEvents(
		func(list []kongproto.SessionInfo) {
			s.mu.Lock()
			s.broadcastAllLocked("terminal_index_changed", map[string]any{"terminals": list})
			s.mu.Unlock()
		},
		func(ev kongproto.Event) {
			s.mu.Lock()
			s.broadcastAllLocked("terminal_event", ev)
			s.mu.Unlock()
		},
		recordResource,
	)
	if s.protection != nil {
		s.terms.ConfigureToolLaunch(s.resourceTerminalCommand, s.resources.RecordToolLimitExit)
	}
	return nil
}

func (s *Server) registerCoreModulesAndDevices(db *kongdb.DB, resolved daemonctl.Config, logger *log.Logger) {
	agentSvc := s.agent
	for _, mod := range []ServerModule{
		newFuncServerModule("resource_protection", func(srv *Server) error { srv.registerResourceProtectionMethods(); return nil }, nil),
		newFuncServerModule("terminal", func(srv *Server) error { srv.registerTerminalMethods(); return nil }, nil),
		newFuncServerModule("worktree", func(srv *Server) error { srv.wireWorktreeRuntime(); srv.registerWorktreeMethods(); return nil }, nil),
		newFuncServerModule("hosts", func(srv *Server) error { srv.registerHostMethods(); return nil }, nil),
		newFuncServerModule("fs", func(srv *Server) error { srv.registerFSMethods(); return nil }, nil),
		newFuncServerModule("ssh", func(srv *Server) error { srv.registerSSHMethods(); return nil }, nil),
		newFuncServerModule("p2p", func(srv *Server) error { srv.registerP2PMethods(); return nil }, nil),
		newFuncServerModule("config", func(srv *Server) error { srv.registerConfigMethods(); return nil }, nil),
		newFuncServerModule("drafts", func(srv *Server) error { srv.registerDraftMethods(); return nil }, nil),
		newFuncServerModule("capabilities", func(srv *Server) error {
			srv.registerCapabilityMethods()
			srv.registerSessionCapabilityHandlers()
			return nil
		}, nil),
		newRemoteExecModule(s),
		newDevicesModule(s),
	} {
		_ = s.RegisterModule(mod)
	}
	s.transports.peerHub = newPeerHub(s)
	s.translator = newTranslatePlugin(s)
	if s.agent != nil {
		s.agent.SetPeerSessions(s.transports.peerHub.peerSessionLists)
		s.agent.SetBotDevices(s.transports.peerHub.botDevices)
		s.agent.SetBotComputers(agentsvc.BotComputers{Find: s.findBotComputer, Access: s.botAccessElsewhere})
		s.agent.SetPeerSessionSearch(s.transports.peerHub.searchSessionsOnPeers)
		s.agent.SetWorktreeTurnDispatcher(func(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) error {
			if s.translator != nil {
				origPrompt := prompt
				var transformed bool
				var tErr error
				prompt, transformed, tErr = s.translator.BeforeTurnSend(ctx, sessionID, opts.Engine, prompt, opts.SkipTranslation)
				if tErr != nil {
					return tErr
				}
				if transformed && strings.TrimSpace(opts.TitleSeed) == "" {
					opts.TitleSeed = origPrompt
				}
			}
			_, _, err := s.agent.StartTurnWithOptions(ctx, sessionID, prompt, opts)
			return err
		})
		s.agent.SetQueuedTurnPromptTransform(func(ctx context.Context, sessionID, engine, prompt string, skipTranslation bool) (string, bool, error) {
			if s.translator == nil {
				return prompt, false, nil
			}
			sentPrompt, transformed, tErr := s.translator.BeforeTurnSend(ctx, sessionID, engine, prompt, skipTranslation)
			if tErr != nil {
				return prompt, false, kongproto.NewAPIError(kongproto.ErrCodeTranslationFailed, 502, tErr.Error())
			}
			return sentPrompt, transformed, nil
		})
	}
	s.docs.onMeshProfileUpdated = func(p kongproto.MeshProfile) {
		if s.transports.peerHub != nil {
			s.transports.peerHub.BroadcastMeshProfile(p)
		}
	}
	_ = s.RegisterModule(newFuncServerModule("peer", func(srv *Server) error { srv.registerPeerMethods(); return nil }, func() error {
		if s.transports.peerHub != nil {
			s.transports.peerHub.Stop()
		}
		return nil
	}))
	_ = s.RegisterModule(newFuncServerModule("translation", func(srv *Server) error { srv.registerTranslationMethods(); return nil }, nil))
	_ = s.RegisterModule(newFuncServerModule("ai_providers", func(srv *Server) error { srv.registerAIProviderMethods(); return nil }, nil))
	if s.transports.aiProxy == nil {
		s.transports.aiProxy = newAIProxyModule(s)
	}
	_ = s.RegisterModule(s.transports.aiProxy)
	if s.transports.wsfs == nil {
		s.transports.wsfs = newWSFSModule(s)
	}
	_ = s.RegisterModule(s.transports.wsfs)
	if s.transports.wsfsMounts == nil {
		s.transports.wsfsMounts = newRunnerMountManager(s, nil)
	}
	if s.agent != nil {
		s.agent.SetSessionExtraEnvProvider(s.resolveAIProxySessionExtraEnv)
		s.agent.SetAttachedWorkspaceHooks(s.buildAttachedWorkspaceHooks())
	}
	_ = s.RegisterModule(newFuncServerModule("wsfs_runner_mounts", func(srv *Server) error {
		wsfsmount.CleanOrphanMounts(srv.cfg.StateDir)
		return nil
	}, func() error {
		if s.transports.wsfsMounts != nil {
			s.transports.wsfsMounts.closeAll()
		}
		return nil
	}))
	s.transports.loopbackTickets = newLoopbackTicketStore()
	_ = s.RegisterModule(newFuncServerModule("workspace_ports", func(srv *Server) error { srv.registerWorkspacePortMethods(); return nil }, nil))
	_ = s.RegisterModule(newFuncServerModule("browse", func(srv *Server) error { srv.registerBrowseMethods(); return nil }, nil))
	_ = s.RegisterModule(newFuncServerModule("node_proxy", func(srv *Server) error { srv.registerNodeProxyMethods(); return nil }, nil))
	s.transports.liveActivity = newLiveActivityPusher(s)
	_ = s.RegisterModule(newFuncServerModule("live_activity", func(srv *Server) error { srv.registerLiveActivityMethods(); return nil }, func() error {
		if s.transports.liveActivity != nil {
			s.transports.liveActivity.Close()
		}
		return nil
	}))
	s.transports.deviceTickets = newDeviceHubTicketStore()
	if devSvc, dErr := devicesvc.NewService(devicesvc.ServiceOptions{
		StateDir: resolved.StateDir,
		DB:       db,
		Logger:   logger,
		BaseEnvFunc: func() []string {
			env := os.Environ()
			if merged := strings.TrimSpace(agentSvc.MergedRuntimePath(context.Background())); merged != "" {
				for i, entry := range env {
					if k, _, ok := strings.Cut(entry, "="); ok && (k == "PATH" || (runtime.GOOS == "windows" && strings.EqualFold(k, "PATH"))) {
						env[i] = k + "=" + merged
						return env
					}
				}
				env = append(env, "PATH="+merged)
			}
			return env
		},
		OnStateChange: func(snap kongproto.ServiceState) {
			s.mu.Lock()
			s.broadcastAllLocked("device_state_changed", snap)
			s.mu.Unlock()
		},
	}); dErr == nil {
		s.devices = devSvc
		s.registerDeviceMethods()
	} else {
		logger.Printf("warning: failed to initialize device service: %v", dErr)
	}
}

func (s *Server) initNetworkServices(resolved daemonctl.Config, logger *log.Logger) error {
	s.network.State = "disabled"
	s.transports.links = newLinkService(s)
	s.transports.tailnet = newTailnetService(s)
	s.transports.pairing = newPairingService(s.cfg.StateDir)
	remoteHostEnv := kongproto.RemoteHostEnvironment{}
	if s.deps.RemoteHostEnv != nil {
		remoteHostEnv = *s.deps.RemoteHostEnv
	}
	if remoteHostEnv.Backend == nil {
		remoteHostEnv.Backend = remoteHostBackendFor(s.deps)
	}
	localUIVerifier := s.deps.LocalUIVerifier
	if localUIVerifier == nil {
		localUIVerifier = newRemoteHostLocalUIVerifier(remoteHostEnv.Backend)
	}
	if remoteHostEnv.Permissions == nil {
		remoteHostEnv.Permissions = remoteHostDefaultPermissions()
	}
	if remoteHostEnv.Indicator == nil {
		remoteHostEnv.Indicator = remoteHostDefaultIndicator(resolved.ServerUI)
	}
	remoteHostMgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:        resolved.StateDir,
		ServerDir:       resolved.ServerDir(),
		ServerUI:        resolved.ServerUI,
		Env:             remoteHostEnv,
		Logger:          logger,
		LocalUIVerifier: localUIVerifier,
		DeviceLookup:    s.transports.pairing.pairedCredentialByID,
	})
	if err != nil {
		return err
	}
	s.remoteHost = remoteHostMgr
	s.registerRemoteHostMethods()
	if overlayStore, oErr := NewOverlayStore(resolved.StateDir, defaultOverlayMaxEntries); oErr == nil {
		s.overlays = overlayStore
	} else {
		logger.Printf("warning: failed to initialize overlay store: %v", oErr)
	}
	s.commandResults = make(map[string]kongproto.CommandResult)
	return nil
}
