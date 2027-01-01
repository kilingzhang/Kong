package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"testing"
	"time"
)

func TestAutoArchiveDefersHiddenFamilyUntilWorkClears(t *testing.T) {
	for _, activity := range []string{"foreground", "startup", "startup_slot", "provider_tasks", "provider_wakeup", "driver_tasks", "driver_wakeup", "awaiting_input"} {
		t.Run(activity, func(t *testing.T) {
			svc, driver, project := newLifecycleService(t)
			parent := createArchiveFamilySession(t, svc, project.ID, "", agentproto.LineageKindRoot)
			child := createArchiveFamilySession(t, svc, project.ID, parent.ID, agentproto.LineageKindSideChatFleeting)
			grandchild, provider := newLifecycleSession(t, svc, driver, project)
			_, _, err := svc.store.UpdateSession(grandchild.ID, func(st *agentproto.Session) {
				st.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: child.ID}
			})
			if err != nil {
				t.Fatal(err)
			}
			if activity != "foreground" {
				provider.finishTurn("completed")
			}
			var pending *pendingTurnStart
			var slotEpoch uint64
			var answerRequest func()
			switch activity {
			case "startup":
				pending = svc.beginTurnStart(grandchild.ID)
			case "startup_slot":
				slotEpoch = svc.markTurnSlotActive(grandchild.ID)
			case "awaiting_input":
				answerRequest = startArchiveFamilyRequest(t, svc, grandchild.ID)
			default:
				setLifecycleBackground(driver, provider, grandchild.ID, activity, true)
			}
			markArchiveExpired(t, svc, parent.ID)
			if count := svc.SweepExpiredSettledSessions(context.Background()); count != 0 {
				t.Fatalf("archived busy family: %d", count)
			}
			assertArchiveFamily(t, svc, false, parent.ID, child.ID, grandchild.ID)
			storedParent, _, _ := svc.store.FindSession(parent.ID)
			if storedParent.Status != "idle" || storedParent.HasActiveWork() || storedParent.SettledAt == nil || !provider.Alive() {
				t.Fatalf("deferral changed independent idle parent or provider: %+v", storedParent)
			}
			for _, indexed := range svc.Index().Sessions {
				if indexed.ID == parent.ID && (indexed.Status != "idle" || indexed.HasActiveWork()) {
					t.Fatalf("hidden work must not project activity onto parent: %+v", indexed)
				}
			}
			svc.archiveSweep.autoArchiveMu.Lock()
			timer := svc.archiveSweep.autoArchiveTimer
			svc.archiveSweep.autoArchiveMu.Unlock()
			if timer != nil {
				t.Fatal("blocked overdue family must not keep an immediate timer")
			}
			switch activity {
			case "foreground":
				provider.finishTurn("completed")
			case "startup":
				svc.abortTurnStart(grandchild.ID, pending)
			case "startup_slot":
				svc.releaseTurnSlotIfEpoch(grandchild.ID, slotEpoch)
			case "awaiting_input":
				answerRequest()
			default:
				setLifecycleBackground(driver, provider, grandchild.ID, activity, false)
				svc.handleDriverSessionEvent(grandchild.ID, agentproto.SessionEvent{Type: "background_tasks_changed"})
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				current, _, _ := svc.store.FindSessionAny(parent.ID)
				if current.ArchivedAt != nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("clearing activity did not automatically archive the deferred family")
				}
				time.Sleep(time.Millisecond)
			}
			assertArchiveFamily(t, svc, true, parent.ID, child.ID, grandchild.ID)
			if provider.Alive() {
				t.Fatal("expired idle family did not close provider")
			}
		})
	}
}

func startArchiveFamilyRequest(t *testing.T, svc *Service, sessionID string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		_, err := svc.waitPendingRequest(ctx, agentproto.PendingRequest{
			ID: "archive-family-input", SessionID: sessionID, Kind: agentproto.PendingRequestUserInput,
		}, "cancelled", func(agentproto.RequestDecision) (any, string, error) {
			return "ok", "answered", nil
		})
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for svc.pendingCountForSession(sessionID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("pending input request did not open")
		}
		time.Sleep(time.Millisecond)
	}
	return func() {
		if err := svc.RespondRequest(ctx, sessionID, "archive-family-input", agentproto.RequestDecision{}); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("pending input request did not complete")
		}
	}
}

func createArchiveFamilySession(t *testing.T, svc *Service, projectID, parentID, kind string) agentproto.Session {
	t.Helper()
	sess, _, err := svc.store.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: projectID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Lineage = agentproto.SessionLineage{Kind: kind, ParentSessionID: parentID}
	})
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func markArchiveExpired(t *testing.T, svc *Service, id string) {
	t.Helper()
	expired := time.Now().Add(-4 * 24 * time.Hour).UnixMilli()
	if _, _, err := svc.store.UpdateSession(id, func(st *agentproto.Session) { st.SettledAt = &expired }); err != nil {
		t.Fatal(err)
	}
}

func assertArchiveFamily(t *testing.T, svc *Service, archived bool, ids ...string) {
	t.Helper()
	for _, id := range ids {
		sess, _, found := svc.store.FindSessionAny(id)
		if !found || (sess.ArchivedAt != nil) != archived {
			t.Fatalf("session %s: expected archived=%v, found=%v session=%+v", id, archived, found, sess)
		}
	}
}

func TestAutoArchiveVisibleFamilyDeferralAndDetach(t *testing.T) {
	t.Run("active_grouped_visible_child_defers_parent_without_disturbing_child", func(t *testing.T) {
		for _, mode := range []string{"fork_running", "settled_while_running", "manual_group_running"} {
			t.Run(mode, func(t *testing.T) {
				svc, driver, project := newLifecycleService(t)
				parent := createArchiveFamilySession(t, svc, project.ID, "", agentproto.LineageKindRoot)
				child, provider := newLifecycleSession(t, svc, driver, project)
				switch mode {
				case "fork_running":
					if _, _, err := svc.store.UpdateSession(child.ID, func(st *agentproto.Session) { st.Lineage.ForkedFromID = parent.ID }); err != nil {
						t.Fatal(err)
					}
				case "settled_while_running":
					expired := time.Now().Add(-4 * 24 * time.Hour).UnixMilli()
					if _, _, err := svc.store.UpdateSession(child.ID, func(st *agentproto.Session) {
						st.Lineage.SpawnedBySessionID, st.Lineage.ReportsBack = parent.ID, true
						st.SettledAt = &expired
					}); err != nil {
						t.Fatal(err)
					}
				case "manual_group_running":
					svc.SetSidebarSessionGroups(map[string]string{child.ID: parent.ID})
				}
				markArchiveExpired(t, svc, parent.ID)
				if count := svc.SweepExpiredSettledSessions(context.Background()); count != 0 {
					t.Fatalf("expected busy visible child (%s) to defer parent auto-archive, archived=%d", mode, count)
				}
				assertArchiveFamily(t, svc, false, parent.ID, child.ID)
				if !provider.Alive() || svc.activeTurn(child.ID) == "" {
					t.Fatal("deferral disturbed running visible child")
				}

				provider.finishTurn("completed")
				deadline := time.Now().Add(3 * time.Second)
				for {
					current, _, _ := svc.store.FindSessionAny(parent.ID)
					if current.ArchivedAt != nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("clearing visible child (%s) work did not auto-archive parent", mode)
					}
					time.Sleep(time.Millisecond)
				}
				assertArchiveFamily(t, svc, true, parent.ID)
				if mode != "settled_while_running" {
					assertArchiveFamily(t, svc, false, child.ID)
				}
			})
		}
	})

	t.Run("detached_fork_does_not_defer_parent", func(t *testing.T) {
		svc, driver, project := newLifecycleService(t)
		parent := createArchiveFamilySession(t, svc, project.ID, "", agentproto.LineageKindRoot)
		fork, provider := newLifecycleSession(t, svc, driver, project)
		if _, _, err := svc.store.UpdateSession(fork.ID, func(st *agentproto.Session) { st.Lineage.ForkedFromID = parent.ID }); err != nil {
			t.Fatal(err)
		}
		svc.SetSidebarSessionGroups(map[string]string{fork.ID: "-"})
		markArchiveExpired(t, svc, parent.ID)
		if count := svc.SweepExpiredSettledSessions(context.Background()); count != 1 {
			t.Fatalf("idle parent with detached fork: archived=%d", count)
		}
		assertArchiveFamily(t, svc, true, parent.ID)
		assertArchiveFamily(t, svc, false, fork.ID)
		if !provider.Alive() || svc.activeTurn(fork.ID) == "" {
			t.Fatal("archiving parent disturbed detached fork")
		}
	})

	t.Run("explicit_archive_still_closes_busy_descendants", func(t *testing.T) {
		svc, driver, project := newLifecycleService(t)
		parent := createArchiveFamilySession(t, svc, project.ID, "", agentproto.LineageKindRoot)
		child, provider := newLifecycleSession(t, svc, driver, project)
		if _, _, err := svc.store.UpdateSession(child.ID, func(st *agentproto.Session) {
			st.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: parent.ID}
		}); err != nil {
			t.Fatal(err)
		}
		provider.wake.Store(true)
		if _, err := svc.ArchiveSession(context.Background(), parent.ID); err != nil {
			t.Fatal(err)
		}
		assertArchiveFamily(t, svc, true, parent.ID, child.ID)
		if provider.Alive() {
			t.Fatal("explicit archive no longer closes busy hidden provider")
		}
	})
}

func TestAutoArchiveSkipsSessionsWithRunningServices(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*agentproto.Session)
		clear  func(*agentproto.Session)
	}{
		{
			name:   "detached_service",
			mutate: func(st *agentproto.Session) { st.ActiveServiceCount = 1 },
			clear:  func(st *agentproto.Session) { st.ActiveServiceCount = 0 },
		},
		{
			name:   "pinned_unmanaged_service",
			mutate: func(st *agentproto.Session) { st.PinnedByService = true },
			clear:  func(st *agentproto.Session) { st.PinnedByService = false },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, project := newLifecycleService(t)
			sess := createArchiveFamilySession(t, svc, project.ID, "", agentproto.LineageKindRoot)
			if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
				tc.mutate(st)
			}); err != nil {
				t.Fatal(err)
			}
			markArchiveExpired(t, svc, sess.ID)
			if count := svc.SweepExpiredSettledSessions(context.Background()); count != 0 {
				t.Fatalf("archived session with running service: %d", count)
			}
			assertArchiveFamily(t, svc, false, sess.ID)

			if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
				tc.clear(st)
			}); err != nil {
				t.Fatal(err)
			}
			if count := svc.SweepExpiredSettledSessions(context.Background()); count != 1 {
				t.Fatalf("idle session without services: archived=%d", count)
			}
			assertArchiveFamily(t, svc, true, sess.ID)
		})
	}
}
