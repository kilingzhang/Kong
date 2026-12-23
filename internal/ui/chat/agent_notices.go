package chat

import (
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"

	"github.com/egoist/mygo/ui"
)

const agentNoticeTimeout = 12 * time.Second

// agentNoticeLog remembers what the user was told about an agent, so each fact
// is said once.
type agentNoticeLog struct {
	update map[string]string          // agent -> version already announced
	failed map[string]map[string]bool // agent and version -> failed attempts
	login  map[string]bool            // computer and agent -> expired login announced
}

// noteAgentUpdate tells the user about an update only when it needs them: the
// installation cannot update itself, or the automatic update kept failing.
// Updates that install themselves stay quiet.
func (a *Controller) noteAgentUpdate(st agentproto.ProviderBinaryState) {
	if !st.Installed || kit.BinaryPhaseActive(st.Phase) || st.Config.UpdatePolicy == agentproto.BinaryUpdatePolicyManual {
		return
	}
	log := &a.notices
	name := kit.ExternalCLIRuntimeName(a.Host.Msg(), st.Driver)
	openAgents := func() { a.Host.OpenSettingsCategory("agents") }

	if kit.BinaryInstallFailed(st) && st.TargetVersion != "" && st.OperationID != "" && st.UpdateAvailable {
		key := st.Driver + " " + st.TargetVersion
		if log.failed == nil {
			log.failed = make(map[string]map[string]bool)
		}
		if log.failed[key] == nil {
			log.failed[key] = make(map[string]bool)
		}
		seen := log.failed[key][st.OperationID]
		log.failed[key][st.OperationID] = true
		if !seen && len(log.failed[key]) == 2 {
			a.Host.QueueToastSpec(ui.Toast{
				ID: "agent-update-" + st.Driver, Type: "error",
				Title:       a.Host.Msg().AgentUpdateFailedToast(name),
				Description: a.Host.Msg().AgentUpdateFailedDetail(st.InstalledVersion),
				Action:      a.Host.Msg().AgentNoticeView(), OnAction: openAgents, Timeout: agentNoticeTimeout,
			})
		}
		return
	}

	if !st.UpdateAvailable || st.LatestVersion == "" || st.CanUpdate || log.update[st.Driver] == st.LatestVersion {
		return
	}
	if log.update == nil {
		log.update = make(map[string]string)
	}
	log.update[st.Driver] = st.LatestVersion
	a.Host.QueueToastSpec(ui.Toast{
		ID: "agent-update-" + st.Driver, Type: "info",
		Title:  a.Host.Msg().AgentUpdateFoundToast(name, st.LatestVersion),
		Action: a.Host.Msg().AgentNoticeView(), OnAction: openAgents, Timeout: agentNoticeTimeout,
	})
}

// noteExpiredLogin asks the user to sign in again when a saved login stops
// working on any of their computers: the agent cannot work there until then.
func (a *Controller) noteExpiredLogin(sid, driver string, now agentproto.AccountStatus) {
	log := &a.notices
	key := sid + " " + driver
	if now.SignedIn {
		delete(log.login, key)
	}
	if !now.LoginExpired || log.login[key] {
		return
	}
	if log.login == nil {
		log.login = make(map[string]bool)
	}
	log.login[key] = true
	tx := a.Host.Msg()
	name := kit.ExternalCLIRuntimeName(tx, driver)
	title := tx.AgentLoginExpiredToast(name)
	openAgents := func() { a.Host.OpenSettingsCategory("agents") }
	if sid != gateway.LocalServerID {
		computer := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(sid))
		title = tx.AgentLoginExpiredElsewhereToast(name, computer)
		openAgents = func() { a.Host.OpenDeviceSettingsForHost(sid, "agents") }
	}
	a.Host.QueueToastSpec(ui.Toast{
		ID: "agent-login-" + key, Type: "warning",
		Title:       title,
		Description: tx.AgentLoginExpiredDetail(),
		Action:      tx.AgentLoginExpiredAction(),
		OnAction:    openAgents,
		Timeout:     agentNoticeTimeout,
	})
}
