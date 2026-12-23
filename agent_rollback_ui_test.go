//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
)

// The dialog says when the agent goes on from a summary, a bar above the
// composer offers Undo, and Undo brings the messages back and takes the
// restored message out of the composer again.
func TestAgentRollbackOffersUndo(t *testing.T) {
	for _, tc := range []struct {
		name, lang    string
		w, h          int
		dark, summary bool
		files         int  // how many go back
		native        bool // the agent cannot take the messages back
	}{
		{"desktop-en", "en", 1360, 840, false, true, 3, false},
		{"desktop-zh", "zh-Hans", 1360, 840, true, false, 120, true},
		{"phone-en", "en", 393, 852, true, true, 3, true},
		{"phone-zh", "zh-Hans", 393, 852, false, true, 0, false},
		{"tablet-zh", "zh-Hans", 820, 1180, false, false, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			phone := tc.w < 1000
			a := newApp()
			gw := newFakeGateway("host:rollback")
			a.setTestGateway(gw)
			desktop := !phone
			a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
			a.prefs.Interface.Language = tc.lang
			a.setLanguage(tc.lang)
			a.prefs.Interface.Scheme = 1
			if tc.dark {
				a.prefs.Interface.Scheme = 2
			}
			a.invalidateThemeCache()
			tx, ctrl := a.msg(), a.chatCtrl()

			project := agentproto.Project{ID: "proj-rb", Name: "demo", RootPath: t.TempDir()}
			sess := agentproto.Session{ID: "sess-rb", ProjectID: project.ID, Title: "Tidy the parser", Status: "idle", WorktreePath: "/work/demo-2", UpdatedAt: time.Now().UnixMilli(),
				UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "", "")}
			turn := func(id, ask, reply string) agentproto.HydrateTurn {
				return agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: []agentproto.TurnItem{
					{ID: "u-" + id, Kind: "user", Status: "completed", Text: ask},
					{ID: "a-" + id, Kind: "assistant", Status: "completed", Text: reply},
				}}
			}
			turns := []agentproto.HydrateTurn{turn("t1", "Split the parser into two files", "Done, both files build."), turn("t2", "Now rename the lexer", "Renamed it everywhere.")}
			seq := uint64(10)
			reply := func(rolledBack bool) agentproto.HydrateResult {
				seq++
				res := agentproto.HydrateResult{Session: sess, Turns: turns, LastSeq: seq}
				if rolledBack || tc.native {
					res.Turns = turns[:1]
				}
				if rolledBack {
					res.Session.Rollback = &agentproto.SessionRollback{ID: "rb1", Messages: 1, AtMs: time.Now().UnixMilli(), Summary: tc.summary,
						Final: tc.native, Files: tc.files, FilesID: "restore-1"}
				}
				return res
			}
			var beforeTurn, sentFiles string
			preview := agentproto.RollbackPreview{Messages: 1, Summary: tc.summary, Files: agentproto.RollbackFiles{Reason: agentproto.RollbackFilesConflict, Path: "/work/demo-2/parser/lexer.go", Root: "/work/demo-2"}}
			if tc.files > 0 {
				preview.Files = agentproto.RollbackFiles{Token: "from-to", Count: tc.files, Root: "/work/demo-2"}
				for i := range tc.files {
					ch := agentproto.FileChangeMeta{Path: fmt.Sprintf("/work/demo-2/parser/f%03d.go", i), Kind: []string{"update", "add", "delete"}[i%3], Additions: 1, Deletions: 1, Diff: "@@ -1 +1 @@\n-renamed\n+lexer"}
					preview.Files.Changes = append(preview.Files.Changes, ch)
				}
			}
			var checking func() // looks at the dialog before the server answers
			gw.Handle("agent.session.rollback.preview", func(context.Context, string, json.RawMessage) (any, error) {
				checking()
				return preview, nil
			})
			gw.Handle("agent.session.rollback.apply", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
				var in struct {
					BeforeTurnID string `json:"before_turn_id"`
					Files        string `json:"files"`
				}
				err := json.Unmarshal(raw, &in)
				beforeTurn, sentFiles = in.BeforeTurnID, in.Files
				return reply(true), err
			})
			gw.Handle("agent.session.rollback.undo", func(context.Context, string, json.RawMessage) (any, error) { return reply(false), nil })
			gw.Handle("agent.session.attach", func(context.Context, string, json.RawMessage) (any, error) {
				return agentproto.HydrateResult{Session: sess, Replayed: true, LastSeq: seq}, nil
			})

			ctrl.ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{project}, Sessions: []agentproto.Session{sess}, Revision: 1})
			ctrl.BindActivePaneToSession(sess.ID)
			ctrl.ApplyAgentHydrateResult(agentproto.HydrateResult{Session: sess, Turns: turns, LastSeq: seq})
			ctrl.State.Attached[sess.ID] = true
			prefs := ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}
			if phone {
				prefs.Pointer, prefs.NoHover = ui.PointerCoarse, true
			}
			tt := ui.NewTesterWith(a.view, tc.w, tc.h, ui.TesterOptions{Preferences: prefs, Dark: tc.dark})
			if phone {
				tt.SetInsets(59, 0, 34, 0)
			}
			shows := func(what string, want bool, texts ...string) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for _, text := range texts {
					for tt.HasText(text) != want {
						if time.Now().After(deadline) {
							t.Fatalf("%s: %q shown = %v, want %v; texts=%v", what, text, !want, want, tt.Texts())
						}
						time.Sleep(5 * time.Millisecond)
						tt.Frame()
					}
				}
			}
			shot := func(step string) {
				saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), "rollback-"+tc.name+"-"+step, tt)
			}
			tt.Frame()

			_, blk := ctrl.EnsureChatTargetInActiveWindow()
			sv := ctrl.State.EnsureSessionView(sess.ID)
			checked := false
			checking = func() {
				checked = true
				tt.Frame()
				shows("dialog", true, tx.AgentRollbackConfirmTitle(), tx.AgentRollbackForgetsNote(), tx.AgentRollbackFilesChecking())
				if b, ok := tt.AccessByRole(ui.RoleButton, tx.AgentRollbackConfirmAction()); !ok || !b.Disabled {
					t.Error("the rollback can start before the files were checked")
				}
			}
			ctrl.AgentOpenRollbackConfirm(blk.ID, sv, sv.LookupRenderItem("t2", "u-t2"))
			if !checked {
				t.Fatal("the server was not asked")
			}
			shows("dialog", false, tx.AgentRollbackFilesChecking())
			shows("dialog", tc.summary, tx.AgentRollbackSummaryNote())
			both, _ := tt.AccessByRole(ui.RoleRadio, tx.AgentRollbackScopeFiles())
			if both.Disabled != (tc.files == 0) {
				t.Fatalf("messages and files: disabled = %v with %d files", both.Disabled, tc.files)
			}
			if tc.files == 0 {
				shows("no files", true, tx.AgentRollbackFilesConflict("parser/lexer.go"))
			} else {
				shows("files", true, tx.AgentRollbackScopeFilesNote(tc.files), "parser/f000.go", tx.AgentRollbackFileReturns(), tx.AgentRollbackFileRemoved())
				st := &ctrl.State.MediaModals.RollbackConfirm
				for i := range st.Files {
					if st.Files[i].RowsLoaded {
						t.Fatalf("file %d parsed its diff before it was opened", i)
					}
				}
				clickNamed(t, tt, ui.RoleRadio, tx.AgentRollbackScopeMessages())
				shows("messages only", false, "parser/f000.go")
				shot("0-messages-only")
				clickNamed(t, tt, ui.RoleRadio, tx.AgentRollbackScopeFiles())
				clickNamed(t, tt, ui.RoleButton, "parser/f000.go")
				shows("open file", true, "+lexer", "-renamed")
			}
			shot("1-dialog")

			bar := tx.AgentRolledBack(1)
			if tc.summary {
				bar = tx.AgentRolledBackSummary(1)
			}
			if tc.files > 0 {
				if tc.lang == "en" {
					bar += " "
				}
				bar += tx.AgentRolledBackFiles(tc.files)
			}
			clickNamed(t, tt, ui.RoleButton, tx.AgentRollbackConfirmAction())
			shows("after rollback", true, bar)
			shows("after rollback", false, "Renamed it everywhere.", tx.AgentRollbackConfirmTitle())
			pv := ctrl.State.EnsurePaneView(blk.ID)
			if pv.Draft != "Now rename the lexer" || beforeTurn != "t2" {
				t.Fatalf("draft %q, rolled back before %q", pv.Draft, beforeTurn)
			}
			if (sentFiles == "from-to") != (tc.files > 0) {
				t.Fatalf("files = %q", sentFiles)
			}
			shot("2-bar")

			if tc.native {
				clickNamed(t, tt, ui.RoleButton, tx.AgentRollbackUndoFiles())
				shows("after undoing the files", false, bar)
				return
			}
			clickNamed(t, tt, ui.RoleButton, tx.AgentRollbackUndo())
			shows("after undo", true, "Renamed it everywhere.")
			shows("after undo", false, bar)
			if pv.Draft != "" {
				t.Fatalf("the composer kept %q", pv.Draft)
			}
			shot("3-undone")
		})
	}
}
