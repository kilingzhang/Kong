package agentsvc

import (
	"path/filepath"
	"testing"
)

const projectDocBudgetWarning = "Combined user instructions use 35287 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."

func TestDismissSessionWarningSurvivesInstructionBudgetRefresh(t *testing.T) {
	svc := &Service{}
	if !svc.appendSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("expected first project doc warning to be recorded")
	}
	if !svc.appendSessionWarning("sess-1", "another warning") {
		t.Fatal("expected unrelated warning to be recorded")
	}
	if !svc.DismissSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("expected dismissal to be recorded")
	}
	warnings := svc.sessionWarnings("sess-1")
	if len(warnings) != 1 || warnings[0] != "another warning" {
		t.Fatalf("dismissal removed the wrong warnings: %v", warnings)
	}

	const refreshed = "Combined user instructions use 35320 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	if svc.appendSessionWarning("sess-2", refreshed) {
		t.Fatal("dismissed project doc warning reappeared in another session")
	}
	if got := svc.sessionWarnings("sess-1"); len(got) != 1 || got[0] != "another warning" {
		t.Fatalf("dismissed warning reappeared in hydration output: %v", got)
	}
	if !svc.appendSessionWarning("sess-2", "different warning") {
		t.Fatal("unrelated warnings should still be recorded after dismissal")
	}
}

func TestAppendSessionWarningDeduplicatesInstructionBudgetByClass(t *testing.T) {
	svc := &Service{}
	if !svc.appendSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("expected first warning to be recorded")
	}
	const refreshed = "Combined user instructions use 35320 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	if svc.appendSessionWarning("sess-1", refreshed) {
		t.Fatal("expected refreshed byte count to dedupe against the same warning class")
	}
	if got := svc.sessionWarnings("sess-1"); len(got) != 1 {
		t.Fatalf("expected one warning, got %v", got)
	}
}

func TestDismissSessionWarningSurvivesSessionRuntimeReset(t *testing.T) {
	svc := &Service{}
	if !svc.appendSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("expected warning to be recorded")
	}
	if !svc.DismissSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("expected dismissal to be recorded")
	}
	svc.clearSessionExtraRuntime("sess-1")
	if svc.appendSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("clearing session runtime should not clear a persisted warning dismissal")
	}
}

func TestDismissedWarningPersistsAcrossStoreReload(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "agent_store.json")
	st, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := st.AddDismissedWarning("codex.project_doc_max_bytes")
	if err != nil || !changed {
		t.Fatalf("AddDismissedWarning = (%v, %v)", changed, err)
	}
	changed, err = st.AddDismissedWarning("codex.project_doc_max_bytes")
	if err != nil || changed {
		t.Fatalf("duplicate AddDismissedWarning = (%v, %v)", changed, err)
	}

	reloaded, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	keys := reloaded.DismissedWarningKeys()
	if len(keys) != 1 || keys[0] != "codex.project_doc_max_bytes" {
		t.Fatalf("dismissed warnings did not reload: %v", keys)
	}
}

func TestServiceLoadsDismissedWarningsAfterRestart(t *testing.T) {
	stateDir := t.TempDir()
	first, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.DismissSessionWarning("sess-1", projectDocBudgetWarning) {
		t.Fatal("expected dismissal to be recorded")
	}
	if !first.DismissSessionWarning("sess-1", "approaching quota") {
		t.Fatal("expected transient dismissal to be recorded")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	const refreshed = "Combined user instructions use 35320 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	if restarted.appendSessionWarning("sess-2", refreshed) {
		t.Fatal("dismissed warning reappeared after service restart")
	}
	if !restarted.appendSessionWarning("sess-2", "approaching quota") {
		t.Fatal("transient warning should not be persisted across restarts")
	}
}

func TestTransientWarningDismissalStaysSessionScoped(t *testing.T) {
	svc := &Service{}
	if !svc.appendSessionWarning("sess-1", "approaching quota") {
		t.Fatal("expected transient warning to be recorded")
	}
	if !svc.DismissSessionWarning("sess-1", "approaching quota") {
		t.Fatal("expected dismissal to be recorded")
	}
	if svc.appendSessionWarning("sess-1", "approaching quota") {
		t.Fatal("dismissed transient warning reappeared in the same session")
	}
	if !svc.appendSessionWarning("sess-2", "approaching quota") {
		t.Fatal("transient warning dismissal should not hide the warning from other sessions")
	}
	if len(svc.dismissedWarnings) != 0 {
		t.Fatalf("transient warnings must not be persisted globally: %v", svc.dismissedWarnings)
	}
}
