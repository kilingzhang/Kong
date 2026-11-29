package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	resourceDiagnosticRequestPrefix = "KONG_RESOURCE_DIAGNOSTIC_REQUEST "
	resourceDiagnosticVerdictPrefix = "KONG_RESOURCE_DIAGNOSIS "
	legacyResourceDiagnosticLead    = "Kong paused the previous work at "
	legacyResourceDiagnosticReading = " because this session exceeded its resource limit: "
	legacyResourceDiagnosticRules   = ". The original conversation has been reopened for diagnosis only. Do not repeat the interrupted command, make changes, or resume ordinary work. Inspect existing history and evidence to identify the resource use, what operations and side effects already happened, and a corrected next step. If evidence is incomplete or any side effect is uncertain, request human review. Explain your findings, then end with exactly one verdict line:"
)

type AgentResourceDiagnosis = agentchat.ResourceDiagnosis

func currentAgentResourceDiagnosis(resource *agentproto.ResourceProtection) AgentResourceDiagnosis {
	if resource == nil || resource.DiagnosticTurnID == "" || !resourceDiagnosticIncidentID(resource.ID) {
		return AgentResourceDiagnosis{}
	}
	return AgentResourceDiagnosis{TurnID: resource.DiagnosticTurnID, IncidentID: resource.ID}
}

func resourceDiagnosticIncidentID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "resource-")
	return ok && suffix != "" && strings.Trim(suffix, "0123456789abcdef") == ""
}

func ResourceDiagnosticPromptIncident(text string) string {
	marked := strings.HasPrefix(text, resourceDiagnosticRequestPrefix)
	if !marked && !strings.HasPrefix(text, legacyResourceDiagnosticLead) {
		return ""
	}
	head, rest, ok := strings.Cut(strings.TrimRight(text, "\r\n"), "\n"+resourceDiagnosticVerdictPrefix)
	if !ok {
		return ""
	}
	id, reviewLine, ok := strings.Cut(rest, " safe_to_continue\n"+resourceDiagnosticVerdictPrefix)
	if !ok || !resourceDiagnosticIncidentID(id) || reviewLine != id+" needs_review" {
		return ""
	}
	if marked {
		first, _, _ := strings.Cut(head, "\n")
		if first == resourceDiagnosticRequestPrefix+id {
			return id
		}
		return ""
	}
	reading, ok := strings.CutSuffix(strings.TrimPrefix(head, legacyResourceDiagnosticLead), legacyResourceDiagnosticRules)
	if !ok {
		return ""
	}
	at, usage, ok := strings.Cut(reading, legacyResourceDiagnosticReading)
	if _, err := time.Parse(time.RFC3339, at); ok && err == nil && (strings.HasPrefix(usage, "CPU ") || strings.HasPrefix(usage, "physical memory ")) {
		return id
	}
	return ""
}

func resourceDiagnosticCardIncident(item *AgentRenderItem) AgentResourceDiagnosis {
	meta := item.SchedulerEvent
	if meta == nil || meta.Module != "resource_protection" || meta.ResourceUsage == nil || meta.TargetTurnID == "" || meta.TargetTurnID == meta.ResourceUsage.TurnID {
		return AgentResourceDiagnosis{}
	}
	// Settled resource cards target the diagnostic turn when one was started.
	// The interrupted turn remains recorded in the original resource reading.
	phase, ok := strings.CutPrefix(meta.EventKind, "resource_")
	if !ok || (phase != agentproto.ResourceProtectionPaused && phase != agentproto.ResourceProtectionReleased) {
		return AgentResourceDiagnosis{}
	}
	id, ok := strings.CutSuffix(item.ID, "-"+phase)
	if !ok || !resourceDiagnosticIncidentID(id) {
		return AgentResourceDiagnosis{}
	}
	return AgentResourceDiagnosis{TurnID: meta.TargetTurnID, IncidentID: id}
}

func resourceDiagnosticDisplayAnswer(item *AgentRenderItem, id string) string {
	text := strings.TrimRightFunc(item.Text, unicode.IsSpace)
	lastLine := text
	findings := ""
	if newline := strings.LastIndexByte(text, '\n'); newline >= 0 {
		findings, lastLine = text[:newline], text[newline+1:]
	}
	safe := resourceDiagnosticVerdictPrefix + id + " safe_to_continue"
	review := resourceDiagnosticVerdictPrefix + id + " needs_review"
	if lastLine == safe || lastLine == review {
		return strings.TrimRight(findings, "\r\n")
	}
	if (!item.Completed || item.Status == "running") && lastLine != "" && (strings.HasPrefix(safe, lastLine) || strings.HasPrefix(review, lastLine)) {
		// Hold a pending verdict line during streaming. A later delta which
		// proves it is ordinary text makes the original line visible again.
		return strings.TrimRight(findings, "\r\n")
	}
	return item.Text
}

// Project answers without rewriting provider messages or the local history cache.
func ProjectResourceDiagnosticAnswers(items []*AgentRenderItem, current AgentResourceDiagnosis) []*AgentRenderItem {
	var diagnoses map[string]string
	for _, item := range items {
		if item == nil {
			continue
		}
		var diagnosis AgentResourceDiagnosis
		if item.Kind == "user" {
			if id := ResourceDiagnosticPromptIncident(item.Text); id != "" {
				diagnosis = AgentResourceDiagnosis{TurnID: item.TurnID, IncidentID: id}
			}
		} else if item.Kind == "scheduler_event" {
			diagnosis = resourceDiagnosticCardIncident(item)
		}
		if diagnosis.TurnID != "" {
			if diagnoses == nil {
				diagnoses = make(map[string]string)
			}
			diagnoses[diagnosis.TurnID] = diagnosis.IncidentID
		}
	}
	if current.TurnID != "" {
		if diagnoses == nil {
			diagnoses = make(map[string]string)
		}
		diagnoses[current.TurnID] = current.IncidentID
	}
	if len(diagnoses) == 0 {
		return items
	}
	var visible []*AgentRenderItem
	for i, item := range slices.Backward(items) {
		if item == nil || item.Kind != "assistant" || (item.Phase != "" && item.Phase != "final_answer") {
			continue
		}
		id := diagnoses[item.TurnID]
		if id == "" {
			continue
		}
		delete(diagnoses, item.TurnID) // Only the final answer owns the verdict.
		if text := resourceDiagnosticDisplayAnswer(item, id); text != item.Text {
			if visible == nil {
				visible = slices.Clone(items)
			}
			projected := *item
			projected.Text = text
			visible[i] = &projected
		}
		if len(diagnoses) == 0 {
			break
		}
	}
	if visible == nil {
		return items
	}
	return visible
}

// itemTextForTranslation returns the user-visible body of an assistant reply so
// optional translation operates on findings without sending internal verdict lines.
func (a *Controller) ItemTextForTranslation(sessionID string, sv *SessionView, item *AgentRenderItem) string {
	if item == nil {
		return ""
	}
	if item.Kind != "assistant" || !strings.Contains(item.Text, resourceDiagnosticVerdictPrefix) || sv == nil {
		return item.Text
	}
	i := slices.Index(sv.Items, item)
	if i < 0 {
		return item.Text
	}
	sess, _ := a.AgentFindSession(sessionID)
	return ProjectResourceDiagnosticAnswers(sv.Items, currentAgentResourceDiagnosis(sess.ResourceProtection))[i].Text
}
