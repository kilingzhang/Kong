package agentproto

import (
	"strings"
	"testing"
)

func TestClassifyApprovalRiskAndProjectRuleMatching(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		req          PendingRequest
		wantLevel    ApprovalRiskLevel
		wantReason   string
		wantPattern  string
		wantRemember bool
	}{
		{
			name: "read-only git status",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "git status -sb",
			},
			wantLevel:    ApprovalRiskLow,
			wantReason:   RiskReasonReadOnly,
			wantPattern:  "cmd:git status",
			wantRemember: true,
		},
		{
			name: "local go test with env prefix",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "env -u KONG_SERVER_SOCK CI=true go test ./internal/agentproto",
			},
			wantLevel:    ApprovalRiskLow,
			wantReason:   RiskReasonLocalBuildTest,
			wantPattern:  "cmd:go test",
			wantRemember: true,
		},
		{
			name: "codesign force is local build step not destructive",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "codesign --force --deep --options runtime build/Kong.app",
			},
			wantLevel:    ApprovalRiskLow,
			wantReason:   RiskReasonLocalBuildTest,
			wantPattern:  "cmd:codesign",
			wantRemember: true,
		},
		{
			name: "chained command cannot be remembered",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "go test ./... && echo ok",
			},
			wantLevel:    ApprovalRiskMedium,
			wantReason:   RiskReasonLocalCommand,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "sh -c cannot be remembered",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "bash -c 'echo hi'",
			},
			wantLevel:    ApprovalRiskMedium,
			wantReason:   RiskReasonLocalCommand,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "destructive rm -rf is high risk",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "rm -rf /tmp/build",
			},
			wantLevel:    ApprovalRiskHigh,
			wantReason:   RiskReasonDestructiveCommand,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "git push force is high risk",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "git push --force origin feat",
			},
			wantLevel:    ApprovalRiskHigh,
			wantReason:   RiskReasonDestructiveCommand,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "publish-release is external publish",
			req: PendingRequest{
				Kind:    PendingRequestCommandExecution,
				Command: "./script/publish-release.sh --publish",
			},
			wantLevel:    ApprovalRiskHigh,
			wantReason:   RiskReasonExternalPublish,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "permissions escalation is high risk",
			req: PendingRequest{
				Kind:   PendingRequestPermissions,
				Reason: "Allow writing outside workspace",
			},
			wantLevel:    ApprovalRiskHigh,
			wantReason:   RiskReasonPrivilegeEscalation,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "ctrlmcp confirm tool is high risk",
			req: PendingRequest{
				Kind:          PendingRequestDynamicToolCall,
				ToolNamespace: "kong-ctrlmcp",
				ToolName:      "session_delete",
			},
			wantLevel:    ApprovalRiskHigh,
			wantReason:   RiskReasonConfirmTool,
			wantPattern:  "",
			wantRemember: false,
		},
		{
			name: "file change is medium and rememberable",
			req: PendingRequest{
				Kind:    PendingRequestFileChange,
				Changes: []FileChangeMeta{{Path: "main.go", Kind: "update"}},
			},
			wantLevel:    ApprovalRiskMedium,
			wantReason:   RiskReasonFileWrite,
			wantPattern:  "file_change:workspace",
			wantRemember: true,
		},
		{
			name: "user input cannot be remembered",
			req: PendingRequest{
				Kind:      PendingRequestUserInput,
				Questions: []PendingQuestion{{ID: "q1", Question: "Proceed?"}},
			},
			wantLevel:    ApprovalRiskMedium,
			wantReason:   RiskReasonUserInput,
			wantPattern:  "",
			wantRemember: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lvl, reason, pat, remember := ClassifyApprovalRisk(tc.req)
			if lvl != tc.wantLevel || reason != tc.wantReason || pat != tc.wantPattern || remember != tc.wantRemember {
				t.Fatalf("got (%q, %q, %q, %v), want (%q, %q, %q, %v)",
					lvl, reason, pat, remember, tc.wantLevel, tc.wantReason, tc.wantPattern, tc.wantRemember)
			}
		})
	}

	rule := ProjectApprovalRule{
		ID:      "rule-1",
		Kind:    PendingRequestCommandExecution,
		Pattern: "cmd:go test",
	}
	if !MatchesProjectApprovalRule(rule, PendingRequest{Kind: PendingRequestCommandExecution, Command: "go test ./internal/ui/chat"}) {
		t.Fatal("expected rule to match safe go test command")
	}
	if MatchesProjectApprovalRule(rule, PendingRequest{Kind: PendingRequestCommandExecution, Command: "go test ./... && rm -rf /"}) {
		t.Fatal("chained destructive command must never match remembered rule")
	}
}

func TestSummarizePendingRequestAndParseDiffStatsAndWireProjection(t *testing.T) {
	t.Parallel()

	req := PendingRequest{
		ID:      "req-1",
		Kind:    PendingRequestCommandExecution,
		Command: "go test ./...",
		Cwd:     "/repo",
	}
	sum := SummarizePendingRequestForIndex(req)
	if sum == nil || !sum.CanQuickApprove || !sum.CanRememberRule || sum.RiskLevel != ApprovalRiskLow {
		t.Fatalf("unexpected pending summary: %+v", sum)
	}

	inputReq := PendingRequest{
		ID:        "req-2",
		Kind:      PendingRequestUserInput,
		Questions: []PendingQuestion{{ID: "q1", Question: "Which branch?"}},
	}
	inputSum := SummarizePendingRequestForIndex(inputReq)
	if inputSum == nil || inputSum.CanQuickApprove || inputSum.CanRememberRule || inputSum.Reason != "Which branch?" {
		t.Fatalf("unexpected user input summary: %+v", inputSum)
	}
	if !PendingRequestIsUserInput(inputReq) || !PendingSummaryIsUserInput(inputSum) {
		t.Fatalf("expected user input helpers true for PendingRequestUserInput")
	}
	if PendingRequestIsUserInput(req) || PendingSummaryIsUserInput(sum) {
		t.Fatalf("expected user input helpers false for command approval")
	}
	elicitReq := PendingRequest{
		ID:                "req-3",
		Kind:              PendingRequestMcpElicitation,
		ElicitationFields: []ElicitationField{{Name: "token", Title: "Token"}},
	}
	elicitSum := SummarizePendingRequestForIndex(elicitReq)
	if !PendingRequestIsUserInput(elicitReq) || !PendingSummaryIsUserInput(elicitSum) || elicitSum.CanQuickApprove {
		t.Fatalf("expected MCP elicitation with fields treated as user input, got %+v", elicitSum)
	}

	diff := strings.Join([]string{
		"diff --git a/a.go b/a.go",
		"index 111..222 100644",
		"--- a/a.go",
		"+++ b/a.go",
		"@@ -1,3 +1,4 @@",
		" package a",
		"-old1",
		"+new1",
		"+new2",
		"diff --git a/b.go b/b.go",
		"--- a/b.go",
		"+++ b/b.go",
		"@@ -5,2 +5,1 @@",
		"-removed",
	}, "\n")
	files, added, deleted := ParseDiffLineStats(diff)
	if files != 2 || added != 2 || deleted != 2 {
		t.Fatalf("got diff stats (%d, %d, %d), want (2, 2, 2)", files, added, deleted)
	}

	snap := IndexSnapshot{
		Projects: []Project{{
			ID:            "p1",
			ApprovalRules: []ProjectApprovalRule{{ID: "r1", Kind: PendingRequestCommandExecution, Pattern: "cmd:go test"}},
		}},
		Sessions: []Session{{
			ID: "s1",
			Triage: &SessionTriageState{
				Tier:      TriageTierDecision,
				PlanReady: true,
				Summary:   strings.Repeat("a", 500),
				LoopAlert: &SessionLoopAlert{Kind: LoopAlertRepeatCommandFail, Target: strings.Repeat("b", 300), Reason: strings.Repeat("c", 400)},
			},
			TopPending: sum,
		}},
	}
	wired := ProjectIndexForWire(snap)
	if len(wired.Projects[0].ApprovalRules) != 1 {
		t.Fatalf("expected approval rules preserved in wire projection: %+v", wired.Projects[0].ApprovalRules)
	}
	if len(wired.Sessions[0].Triage.Summary) > 360 {
		t.Fatalf("expected triage summary bounded, got %d bytes", len(wired.Sessions[0].Triage.Summary))
	}
	if !wired.Sessions[0].Triage.PlanReady {
		t.Fatal("expected PlanReady preserved in wire projection")
	}
	wired.Projects[0].ApprovalRules[0].Pattern = "mutated"
	if snap.Projects[0].ApprovalRules[0].Pattern == "mutated" {
		t.Fatal("ProjectIndexForWire shared ApprovalRules slice with source")
	}
}
