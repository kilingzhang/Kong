package settings

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type CLIRuntimesUIState struct {
	AddExpanded bool // the agents that are not installed are listed
	// Uninstalling is the agent the user is asked about before Kong removes it.
	Uninstalling     string
	UninstallingOpen bool
}

// checkUpdatesTimeout leaves room for a refresh of Homebrew's package lists.
const checkUpdatesTimeout = 2 * time.Minute

// cliRuntimeWords are what the installation of an agent is called.
type cliRuntimeWords struct {
	key, title, install string
	icon                kit.IconRef
	// What assistive technology says of its buttons, where that is not what
	// they show.
	retry, check, cancel, uninstall string
	update                          func(ver string) string
}

func runtimeWords(tx locales.Messages, driver string) cliRuntimeWords {
	switch driver {
	case agentproto.EngineCodex:
		return cliRuntimeWords{key: "codex-bin", icon: kit.CodexBrandIcon, title: tx.CodexBinTitle(), install: tx.CodexBinInstallAction()}
	case agentproto.EngineAntigravity:
		return cliRuntimeWords{key: "agy-bin", icon: kit.AntigravityBrandIcon, title: tx.AgyBinTitle(), install: tx.AgyBinInstallAction(),
			retry: tx.AgyBinRetryActionAria(), check: tx.AgyBinCheckUpdatesAria(), update: tx.AgyBinUpdateActionAriaFmt,
			cancel: tx.AgyBinCancelActionAria(), uninstall: tx.AgyBinUninstallActionAria()}
	}
	var w cliRuntimeWords
	switch driver {
	case agentproto.EngineClaude:
		w = cliRuntimeWords{key: "claude-bin", icon: kit.ClaudeCodeBrandIcon, title: tx.ClaudeBinTitle(), install: tx.ClaudeBinInstallAction()}
	case agentproto.EngineOpenCode:
		w = cliRuntimeWords{key: "opencode-bin", icon: kit.OpenCodeBrandIcon, title: tx.OpenCodeBinTitle(), install: tx.OpenCodeBinInstallAction()}
	case agentproto.EngineGrok:
		w = cliRuntimeWords{key: "grok-bin", icon: kit.GrokBrandIcon, title: tx.GrokBinTitle(), install: tx.GrokBinInstallAction()}
	case agentproto.EnginePi:
		w = cliRuntimeWords{key: "pi-bin", icon: kit.PiBrandIcon, title: tx.PiBinTitle(), install: tx.PiBinInstallAction()}
	case agentproto.EngineCursor:
		w = cliRuntimeWords{key: "cursor-bin", icon: kit.CursorBrandIcon, title: tx.CursorBinTitle(), install: tx.CursorBinInstallAction()}
	case agentproto.EngineKimi:
		w = cliRuntimeWords{key: "kimi-bin", icon: kit.KimiBrandIcon, title: tx.KimiBinTitle(), install: tx.KimiBinInstallAction()}
	}
	w.retry, w.check = tx.ExtCliRetryActionAriaFmt(w.title), tx.ExtCliCheckUpdatesAriaFmt(w.title)
	w.cancel, w.uninstall = tx.ExtCliCancelActionAriaFmt(w.title), tx.ExtCliUninstallActionAriaFmt(w.title)
	w.update = func(ver string) string { return tx.ExtCliUpdateActionAriaFmt(w.title, ver) }
	return w
}

// cliRuntime is how an agent is installed on target.
func (s *Controller) cliRuntime(target, driver string) CLIRuntimeBinarySnapshot {
	snap := s.cliRuntimeBinarySnapshotForServer(target, driver)
	st := &snap.State
	if st.Driver == "" {
		st.Driver, st.Phase = driver, agentproto.BinaryPhaseIdle
	}
	if driver == agentproto.EnginePi {
		if pi := s.piProviderStateFor(target); pi.Loaded && pi.Status.Installed {
			st.Installed = true
			st.ExecutablePath = kit.FirstNonEmptyString(st.ExecutablePath, pi.Status.BinaryPath)
			st.InstalledVersion = kit.FirstNonEmptyString(st.InstalledVersion, pi.Status.Version)
			st.AuthStatus = kit.FirstNonEmptyString(st.AuthStatus, pi.Status.AuthStatus)
		}
	}
	return snap
}

// cliRuntimeSays sums up an installation in a line, and tells what went wrong
// with it.
func cliRuntimeSays(tx locales.Messages, title string, st agentproto.ProviderBinaryState) (summary, problem string) {
	switch st.Driver {
	case agentproto.EngineCodex:
		return kit.CodexBinStatusSummary(tx, st), kit.CodexBinErrorMessage(tx, st)
	case agentproto.EngineAntigravity:
		return kit.AgyBinStatusSummary(tx, st), kit.AgyBinErrorMessage(tx, st)
	}
	return kit.ExtCliStatusSummary(tx, title, st), kit.ExtCliErrorMessage(tx, title, st)
}

func (s *Controller) runBinaryRPC(driver, action string, timeout time.Duration, more ...string) {
	params := map[string]any{"driver": driver}
	for i := 0; i+1 < len(more); i += 2 {
		params[more[i]] = more[i+1]
	}
	s.RunTargetBinaryRPC(driver, "provider.binary."+action, params, timeout)
}

// ConfirmUninstall asks before Kong removes an agent from the device.
func (s *Controller) ConfirmUninstall(driver string) {
	s.CLIRuntimes.Uninstalling, s.CLIRuntimes.UninstallingOpen = driver, true
}

func (s *Controller) uninstallConfirmation(p kit.Palette) {
	tx := s.host.Tx()
	st := &s.CLIRuntimes
	shut := func() { st.UninstallingOpen = false }
	question{
		key: "runtime-uninstall-confirm", open: live.Field(func() *bool { return &st.UninstallingOpen }), shut: shut,
		words: func() (string, string) {
			switch driver := st.Uninstalling; {
			case s.removesItself(driver):
				name := kit.ExternalCLIRuntimeName(tx, driver)
				return tx.ExtCliUninstallConfirmTitleFmt(name), tx.ExtCliUninstallConfirmDetailFmt(name)
			case driver == agentproto.EngineCodex:
				return tx.CodexBinUninstallConfirmTitle(), tx.CodexBinUninstallConfirmDetail()
			}
			return tx.AgyBinUninstallConfirmTitle(), tx.AgyBinUninstallConfirmDetail()
		},
		more: func() {
			if s.removesItself(st.Uninstalling) {
				s.commandBox(p, s.cliRuntime(s.EffectiveSettingsTarget(), st.Uninstalling).State.RemoveCommand)
			}
		},
		answers: func(size style.Attr) {
			driver := st.Uninstalling
			kit.SettingsButton("runtime-uninstall-cancel", p, tx.CodexBinCancelAction()).Style(size).OnClick(shut)
			word := tx.CodexBinUninstallConfirmBtn()
			if s.removesItself(driver) {
				word = tx.ExtCliUninstallConfirmBtn()
			}
			btn := kit.SettingsDangerButton("runtime-uninstall", p, word).Style(size).OnClick(func() {
				shut()
				s.runBinaryRPC(driver, "uninstall", 2*time.Minute)
			})
			if s.removesItself(driver) {
				btn.Label(tx.ExtCliUninstallConfirmActionAriaFmt(kit.ExternalCLIRuntimeName(tx, driver)))
			}
		},
	}.show(p)
}

// removesItself reports whether an agent is removed by a command of its own, and
// not by Kong taking away a copy that Kong keeps.
func (s *Controller) removesItself(driver string) bool {
	if driver != agentproto.EngineCodex && driver != agentproto.EngineAntigravity {
		return true
	}
	st := s.cliRuntime(s.EffectiveSettingsTarget(), driver).State
	return st.CanRemove && st.Source != agentproto.BinarySourceManaged
}

// kongCLIShows reports whether the page can say anything about the kong command
// of its device, and has it looked up.
func (s *page) kongCLIShows() func() bool {
	live.Ask(func() string {
		if s.host.KongCLIStatusForServer(s.target).SupportedTarget && s.host.HasControlBackendFor(s.target) {
			return s.target
		}
		return ""
	}, func(sid string) {
		if snap := s.host.KongCLIStatusForServer(sid); !snap.Loaded && !snap.Loading {
			s.host.RefreshKongCLIStatusAsync(sid, false)
		}
	})
	return live.Of(func() bool {
		snap := s.host.KongCLIStatusForServer(s.target)
		return snap.SupportedTarget && snap.Loaded && snap.State.Supported
	})
}

func (s *page) kongCLISettingsRow(p kit.Palette) {
	tx := s.host.Tx()
	snap := live.Memo(func() KongCLIStatusSnapshot { return s.host.KongCLIStatusForServer(s.target) })
	st := func() agentproto.KongCLICommandState { return snap().State }
	stopped := live.Of(func() bool { return snap().Loading || snap().ReqBusy || !s.host.HasControlBackendFor(s.target) })
	run := func(method string) func() { return func() { s.host.RunKongCLIRPC(s.target, method) } }

	ui.Row().Style(style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(9, 0), style.Gap(16)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).
			Tooltip(func() string {
				return pathfmt.ShortenHome(kit.FirstNonEmptyString(st().InstalledPath, st().LauncherPath))
			}).Children(func() {
			ui.Row().Style(style.Gap(6)).Children(func() {
				ui.Text(tx.KongCliTitle()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true))
				ui.Show(func() bool { return st().InstalledPath != "" && st().OnPath }, func() { kit.SettingsTagBadge(p, "PATH") })
			})
			ui.Text(func() string { return kongCLIDetail(tx, st()) }).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		})
		ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(func() {
			ui.Show(func() bool {
				st := st()
				return st.InstalledPath != "" && !st.OnPath && st.ShadowedBy == "" && st.PathSetup != nil && !st.PathSetup.Added
			}, func() {
				kit.SettingsButton("kong-cli-add-path", p, tx.KongCliAddToPathAction()).Disabled(stopped).OnClick(run("kong.cli.add_to_path"))
			})
			ui.Show(func() bool { return st().InstalledPath != "" }, func() {
				kit.SettingsButton("kong-cli-uninstall", p, tx.KongCliRemoveAction()).Disabled(stopped).OnClick(run("kong.cli.uninstall"))
			}, func() {
				kit.SettingsPrimaryButton("kong-cli-install", p, tx.KongCliInstallAction()).
					Disabled(func() bool { return stopped() || st().ShadowedBy != "" }).OnClick(run("kong.cli.install"))
			})
		})
	})
	problem := func() string { return kit.KongCLIErrorMessage(tx, st(), snap().ErrFallback) }
	ui.Show(func() bool { return problem() != "" }, func() {
		ui.Text(problem).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.PaddingBottom(8)).Selectable()
	})
}

// kongCLIDetail says where the kong command is, and what keeps a terminal from
// finding it.
func kongCLIDetail(tx locales.Messages, st agentproto.KongCLICommandState) string {
	path := pathfmt.ShortenHome(st.InstalledPath)
	switch {
	case st.ShadowedBy != "":
		return tx.KongCliDescShadowedFmt(pathfmt.ShortenHome(st.ShadowedBy))
	case st.InstalledPath == "":
		return tx.KongCliDescNotInstalled()
	case st.OnPath:
		return tx.KongCliDescReadyFmt(path)
	case st.PathSetup != nil && st.PathSetup.Added:
		return tx.KongCliDescPathAddedFmt(path, st.PathSetup.File)
	}
	return tx.KongCliDescNeedsPathFmt(path)
}

// cliRuntimeCard shows an agent's installation on its own page: where it came
// from, its version, and updating or removing it.
func (s *page) cliRuntimeCard(p kit.Palette, card style.Color, driver string) {
	kit.SettingsCard(card, func() {
		tx := s.host.Tx()
		w := runtimeWords(tx, driver)
		snap := live.Memo(func() CLIRuntimeBinarySnapshot { return s.cliRuntime(s.target, driver) })
		st := func() agentproto.ProviderBinaryState { return snap().State }
		active := func() bool { return kit.BinaryPhaseActive(st().Phase) }
		summary, problem := func() string { sum, _ := cliRuntimeSays(tx, w.title, st()); return sum }, func() string { _, err := cliRuntimeSays(tx, w.title, st()); return err }
		still, dark := kit.MotionContextDisabled(), kit.IsDark()
		_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())

		ui.Row().Key(w.key+"-row").Style(style.Padding(10, 0), style.Gap(10)).Children(func() {
			ui.Box().Style(style.Width(30), style.Height(30), style.Radius(8), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center),
				style.Background(track), style.BorderWidth(1), style.BorderColor(style.Palette.Text.Alpha(.08))).Children(func() { w.icon.StandardView(p.Text) })
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Tooltip(func() string { return pathfmt.ShortenHome(st().ExecutablePath) }).Children(func() {
				ui.Row().Style(style.Gap(6)).Children(func() {
					ui.Text(w.title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
					ui.DynamicOn(func() string {
						if !st().Installed {
							return ""
						}
						return kit.CodexBinSourceLabel(tx, st().Source)
					}, func(from string) {
						if from != "" {
							kit.SettingsTagBadge(p, from)
						}
					})
					ui.Show(func() bool { return st().Installed && st().Compatibility == "legacy" }, func() {
						kit.CodexBinBadge(p, tx.CodexBinCompatLegacyBadge(), p.WarningContainer, p.WarningOnContainer)
					})
				})
				ui.Row().Style(style.Gap(6)).Children(func() {
					ui.Show(active, func() { kit.RenderPixelOrbitSpinner(11, dark, p, still) }, func() {
						ui.DynamicOn(func() style.Color { return kit.CodexBinStatusDotColor(p, st()) }, func(col style.Color) {
							kit.RenderPixelStateDot(8, col, col.Mix(style.Hex("#ffffff"), 0.28), false, still)
						})
					})
					ui.Text(summary).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Shrink(1))
				})
			})
			ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(func() { s.cliRuntimeButtons(p, tx, w, driver, snap) })
		})

		loads := func() bool { return st().Phase == agentproto.BinaryPhaseDownloading && st().TotalBytes > 0 }
		line := func() string {
			if active() {
				return st().ProgressLine
			}
			return problem()
		}
		ui.Show(func() bool { return loads() || line() != "" }, func() {
			ui.Column().Style(style.PaddingBottom(8), style.Gap(4)).Children(func() {
				ui.Show(loads, func() {
					kit.RenderHD2DDitherProgressBar(w.key+"-progress-bar", p, pixelart.DitherProgressBarSpec{Height: 7, Dark: dark, DisableMotion: still,
						Frac: func() float32 { return clamp01(float32(st().DownloadedBytes) / float32(max(1, st().TotalBytes))) }})
				})
				says := func() string { return pathfmt.ShortenHomeInText(line()) }
				ui.Show(func() bool { return line() != "" }, func() {
					ui.Show(active, func() {
						ui.Text(says).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.SingleLine(true))
					}, func() {
						ui.Text(says).Style(style.FontSize(kit.FontLabel), style.TextColor(func() style.Color {
							if st().ErrorKind == "cancelled" {
								return p.Muted
							}
							return p.Danger
						})).Selectable()
					})
				})
			})
		})
	})
}

// cliRuntimeButtons are what can be done with an installation as it stands.
func (s *page) cliRuntimeButtons(p kit.Palette, tx locales.Messages, w cliRuntimeWords, driver string, snap func() CLIRuntimeBinarySnapshot) {
	st := func() agentproto.ProviderBinaryState { return snap().State }
	reaches := live.Of(func() bool { return s.host.HasControlBackendFor(s.target) })
	stopped := func() bool {
		return !reaches() || kit.BinaryPhaseActive(st().Phase) || snap().ReqBusy || snap().Loading
	}
	named := func(btn ui.Element, label string) {
		if label != "" {
			btn.Label(label)
		}
	}
	type buttons struct {
		cancel, install, again, check, uninstall bool
		update                                   string // the version there is
	}
	live.From(func() (b buttons) {
		st := st()
		switch {
		case kit.BinaryPhaseActive(st.Phase):
			b.cancel = st.Phase == agentproto.BinaryPhaseDownloading || st.Phase == agentproto.BinaryPhaseUpdating
			return b
		case !st.Installed:
			b.install, b.again = true, st.Phase == agentproto.BinaryPhaseFailed || st.Phase == agentproto.BinaryPhaseCancelled
			return b
		case st.UpdateAvailable && st.CanUpdate:
			b.update = kit.FirstNonEmptyString(st.LatestVersion, "latest")
		default:
			b.check = reaches()
		}
		b.uninstall = st.CanRemoveManaged || st.CanRemove
		return b
	}, func(b buttons) {
		if b.cancel {
			named(kit.SettingsButton(w.key+"-cancel", p, tx.CodexBinCancelAction()).Disabled(func() bool { return snap().ReqBusy || !reaches() }).
				OnClick(func() { s.runBinaryRPC(driver, "cancel", 10*time.Second, "operation_id", st().OperationID) }), w.cancel)
		}
		if b.install {
			word, label := w.install, ""
			if b.again {
				word, label = tx.CodexBinRetryAction(), w.retry
			}
			named(kit.SettingsPrimaryButton(w.key+"-install", p, word).Disabled(func() bool { return stopped() || !st().CanInstallManaged }).
				OnClick(func() { s.runBinaryRPC(driver, "install", 15*time.Second) }), label)
		}
		if b.update != "" {
			btn := kit.SettingsPrimaryButton(w.key+"-update", p, tx.CodexBinUpdateActionFmt(b.update)).Disabled(stopped).
				OnClick(func() { s.runBinaryRPC(driver, "update", 15*time.Second) })
			if w.update != nil {
				btn.Label(w.update(b.update))
			}
		}
		if b.check {
			named(kit.SettingsButton(w.key+"-check", p, tx.CodexBinCheckUpdates()).Disabled(stopped).
				OnClick(func() { s.runBinaryRPC(driver, "check_updates", checkUpdatesTimeout) }), w.check)
		}
		if b.uninstall {
			named(kit.SettingsDangerButton(w.key+"-uninstall", p, tx.CodexBinUninstallAction()).Disabled(func() bool { return stopped() || st().ActiveSessionCount > 0 }).
				OnClick(func() { s.ConfirmUninstall(driver) }), w.uninstall)
		}
	})
}

func clamp01(v float32) float32 { return max(0, min(1, v)) }
