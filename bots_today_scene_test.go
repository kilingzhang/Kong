//go:build !ios && !android

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// TestBotsTodayScenes draws the pages of a Bot and the check-in times.
func TestBotsTodayScenes(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 720, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			tx := s.a.msg()
			s.gw.Handle("agent.bots.today", func(context.Context, string, json.RawMessage) (any, error) {
				return agentproto.BotTodayResult{
					Running: 1,
					Waiting: []agentproto.BotTodayRow{
						{Kind: agentproto.BotTodayCard, Status: agentproto.BotReportNeedsYou, Title: "Saturday", Text: "Saturday at 3 works. I'll bring the keys.", AtMs: s.at(10, 14)},
						{Kind: agentproto.BotTodaySession, Status: agentproto.BotReportNeedsYou, Title: "Fix release script", Text: "rm -r build/darwin-arm64", AtMs: s.at(9, 50), SessionID: "s1"},
						{Kind: agentproto.BotTodayRoutine, Status: agentproto.BotTodayFailed, Title: "Check the seed shop", Text: "The page did not load.", AtMs: s.at(9, 0)},
					},
					Done: []agentproto.BotTodayRow{
						{Kind: agentproto.BotTodayWork, Status: agentproto.BotReportMessage, Text: "The heat pump comparison is ready: the Vaillant is the quietest of the three, and the cheapest to run.", AtMs: s.at(14, 20)},
						{Kind: agentproto.BotTodayCheckIn, Status: agentproto.BotReportMessage, Text: "Your train is at five, so leave by four.", AtMs: s.at(13, 30)},
						{Kind: agentproto.BotTodayRoutine, Status: agentproto.BotReportMessage, Title: "Morning brief", Text: "The landlord wants an answer about the window.", AtMs: s.at(8, 31)},
					},
					Quiet: []agentproto.BotTodayRow{{Kind: agentproto.BotTodayCheckIn, Status: agentproto.BotReportQuiet, AtMs: s.at(9, 30)}},
				}, nil
			})
			s.gw.Handle("agent.bots.memories", func(context.Context, string, json.RawMessage) (any, error) {
				return agentproto.BotMemoriesResult{
					Memories: []agentproto.BotMemory{
						{ID: "1", Content: "Lives in Osaka since December, before that in Kyoto", SaidAtMs: s.at(9, 0)},
						{ID: "2", Content: "Vegetarian, and black coffee only before three", SaidAtMs: s.at(9, 0) - 9*86_400_000},
						{ID: "3", Content: "Prefers Go over Python, and short answers", SaidAtMs: s.at(9, 0) - 40*86_400_000},
						{ID: "4", Content: "The lease of the old flat ends on 2027-01-31", Temporary: true, SaidAtMs: s.at(9, 0) - 2*86_400_000},
					},
					People: []agentproto.BotPerson{{Name: "Mei", File: "people/Mei.md", Facts: []string{"Sister, lives in Osaka", "Became a vet this year"}}, {Name: "Jonas", File: "people/Jonas.md", Facts: []string{"Landlord of the old flat"}}},
				}, nil
			})
			s.gw.Handle("agent.bots.life", func(context.Context, string, json.RawMessage) (any, error) {
				return agentproto.BotLife{
					Companion: true, Feeling: &agentproto.BotFeeling{Mood: "fond", Energy: 4, Valence: 7, Why: "Still thinking about that bowl."}, Awake: agentproto.BotSleepy, Tiredness: 55,
					Diary: []agentproto.BotDiaryDay{
						{Day: "2026-12-24", File: "diary/2026-12-24.md", Line: "Of all the things they could have told me about losing him, that's the one that got me."},
						{Day: "2026-12-23", File: "diary/2026-12-23.md", Line: "Nothing special today. The beast purred, which is suspicious."},
					},
					Traits: []agentproto.BotTrait{{Day: "2026-12-20", Text: "Calls the build the beast: laugh first, logs second."}},
				}, nil
			})
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
			s.a.botsUI().SetProfileOpen(true)
			s.shot(t, "18-today-row-"+name)
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsToday())
			s.shot(t, "18-today-"+name)
			if !s.tt.HasText(tx.BotsTodayWaitingTitle()) {
				t.Fatalf("the page does not show: %q", s.tt.Texts())
			}
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsBack())
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsMemory())
			s.shot(t, "19-memory-"+name)
			if !s.tt.HasText(tx.BotsMemoryPeople()) {
				t.Fatalf("the memory does not show: %q", s.tt.Texts())
			}
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsBack())
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsLife())
			s.shot(t, "20-life-"+name)
			if !s.tt.HasText(tx.BotsMoodFond()) || !s.tt.HasText(tx.BotsLifeRest()) {
				t.Fatalf("its life does not show: %q", s.tt.Texts())
			}
			e, _ := s.a.bots().Primary()
			s.a.botsUI().OpenCheckIn(e)
			s.shot(t, "18-check-ins-"+name)
			if !s.tt.HasText(tx.BotsCheckInsTimes()) {
				t.Fatalf("the times do not show: %q", s.tt.Texts())
			}
		})
	}
}

// TestBotFaceScenes draws Bots that feel something, a pat, and an answer that
// is still being written.
func TestBotFaceScenes(t *testing.T) {
	for name, open := range map[string]func(t *testing.T, change func(*agentproto.BotView)) *botsScene{
		"mac": func(t *testing.T, change func(*agentproto.BotView)) *botsScene {
			return newBotsScene(t, 1060, 640, change)
		},
		"phone": newPhoneBotsScene,
	} {
		t.Run(name, func(t *testing.T) {
			feels := func(v *agentproto.BotView) { v.Mood, v.Awake = "loving", agentproto.BotAwake }
			s := open(t, feels)
			team := s.team(func(v *agentproto.BotView) {
				feels(v)
				v.Pats = []int64{s.at(8, 35), s.at(9, 0)}
			})
			for i, how := range [][2]string{{"annoyed", ""}, {"", ""}, {"sad", agentproto.BotAwake}, {"calm", agentproto.BotAsleep}} {
				team[i+1].Mood, team[i+1].Awake = how[0], how[1]
			}
			seedPhoneBots(s.a, s.gw, team...)
			if name == "phone" {
				s.shot(t, "21-faces-phone")
			}
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
			s.shot(t, "21-face-"+name)
			patted, at := s.a.msg().BotsPatted("Assistant"), []int(nil)
			for i, text := range s.tt.Texts() {
				if text == patted {
					at = append(at, i)
				}
			}
			if len(at) != 2 {
				t.Fatalf("two pats leave %d lines: %q", len(at), s.tt.Texts())
			}
			s.a.botsUI().SetProfileOpen(true)
			s.shot(t, "21-face-profile-"+name)

			s = open(t, func(v *agentproto.BotView) { v.State = agentproto.BotStateWorking })
			writes := agentproto.HydrateTurn{TurnID: "t3", Status: "in_progress", Items: []agentproto.TurnItem{
				userWrites("t3-user", "And the plumber?", s.at(9, 5)),
				{ID: "t3-last", Kind: "assistant", Status: "running", Text: "He is com", StartedAtMs: s.at(9, 5)},
			}}
			openDesktopBotChat(s.a, s.gw, s.tt, "t3", append(s.morning(), writes)...)
			s.shot(t, "21-writes-"+name)
			if texts := s.tt.Texts(); slices.ContainsFunc(texts, func(x string) bool { return strings.Contains(x, "He is com") }) || !s.tt.HasText(s.a.msg().BotsPresenceTyping()) {
				t.Fatalf("a half written answer shows: %q", texts)
			}
		})
	}
}

// TestBotTripScenes draws a Bot on a trip: photos in its chat, and its page
// with the trip, the album, and the places it was.
func TestBotTripScenes(t *testing.T) {
	folder := t.TempDir()
	photo := func(name string, w, h, tone int) string {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				img.Set(x, y, color.RGBA{uint8(tone + 120*y/h), uint8(90 + 100*x/w), uint8(200 - 130*y/h), 255})
			}
		}
		path := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := jpeg.Encode(f, img, nil); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, open := range map[string]func(t *testing.T, change func(*agentproto.BotView)) *botsScene{
		"mac": func(t *testing.T, change func(*agentproto.BotView)) *botsScene {
			return newBotsScene(t, 1060, 760, change)
		},
		"phone": newPhoneBotsScene,
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t, func(v *agentproto.BotView) { v.Mood, v.Awake, v.Folder = "excited", agentproto.BotAwake, folder })
			tx := s.a.msg()
			took := func(id, file, path string) agentproto.TurnItem {
				it := botUses(id, "bot_photo", "completed", map[string]any{"action": "take", "scene": "x"}, s.at(9, 6))
				raw, _ := json.Marshal(map[string]any{"file": file, "path": path, "shown": true})
				it.Output = string(raw)
				return it
			}
			var album []agentproto.BotPhoto
			for i, tone := range []int{20, 60, 100, 130} {
				file := fmt.Sprintf("selfies/selfie-2026122%d-120000.jpg", i)
				photo(file, 300, 200, tone)
				album = append(album, agentproto.BotPhoto{File: file, AtMs: s.at(9, 0) - int64(i)*86_400_000})
			}
			selfie, view := photo("photos/selfie-20261225-090600.jpg", 300, 200, 40), photo("photos/view-20261225-090700.jpg", 200, 300, 90)
			s.gw.Handle("agent.bots.life", func(context.Context, string, json.RawMessage) (any, error) {
				return agentproto.BotLife{
					Companion: true, Feeling: &agentproto.BotFeeling{Mood: "excited", Energy: 8, Valence: 9, Why: "The light here."}, Awake: agentproto.BotAwake,
					Trip: &agentproto.BotTrip{Destination: "Lisbon, Portugal", DepartedAtMs: s.at(9, 0) - 2*86_400_000, Days: 2, MoneyLeft: 640, File: "travels/a.md",
						Line: "Rode tram 28 up to Graça and missed the stop twice."},
					Trips: []agentproto.BotTrip{
						{Destination: "Ghent, Belgium", DepartedAtMs: s.at(9, 0) - 20*86_400_000, Days: 3, File: "travels/b.md", Line: "Waffles on the Korenlei in the rain, and no regrets."},
						{Destination: "Kanazawa, Japan", DepartedAtMs: s.at(9, 0) - 45*86_400_000, Days: 5, File: "travels/c.md", Line: "The garden was closed. The fish market was not."},
					},
					Album: album,
				}, nil
			})
			turn := agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: []agentproto.TurnItem{
				userWrites("t3-user", "How is Lisbon?", s.at(9, 5)),
				took("t3-one", "photos/selfie-20261225-090600.jpg", selfie),
				took("t3-two", "photos/view-20261225-090700.jpg", view),
				took("t3-gone", "photos/selfie-1.jpg", filepath.Join(folder, "photos", "gone.jpg")),
				botSays("t3-last", "Windy! My hair has given up.", s.at(9, 7)),
			}}
			openDesktopBotChat(s.a, s.gw, s.tt, "", append(s.morning(), turn)...)
			for range 40 {
				s.tt.Frame()
				time.Sleep(5 * time.Millisecond)
			}
			s.shot(t, "22-photos-"+name)
			if !s.tt.HasText(tx.BotsPhotoGone()) {
				t.Errorf("a lost photo does not say so: %q", s.tt.Texts())
			}
			s.a.botsUI().SetProfileOpen(true)
			s.frames(4)
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsLife())
			for range 40 {
				s.tt.Frame()
				time.Sleep(5 * time.Millisecond)
			}
			s.shot(t, "22-trip-"+name)
			if !s.tt.HasText("Lisbon, Portugal") || !s.tt.HasText(tx.BotsAlbum()) {
				t.Fatalf("the trip does not show: %q", s.tt.Texts())
			}
		})
	}
}

// TestBotVoiceScenes draws voice messages, the user's and the Bot's, and the
// dialog that says when a Bot speaks.
func TestBotVoiceScenes(t *testing.T) {
	note := filepath.Join(t.TempDir(), "voice-1-1.wav")
	writeTone(t, note, 6*time.Second)
	levels := func(n int) []int {
		out := make([]int, 32)
		for i := range out {
			out[i] = 15 + (i*n*37)%80
		}
		return out
	}
	for name, open := range map[string]func(t *testing.T, change func(*agentproto.BotView)) *botsScene{
		"mac": func(t *testing.T, change func(*agentproto.BotView)) *botsScene {
			return newBotsScene(t, 1060, 760, change)
		},
		"phone": newPhoneBotsScene,
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t, func(v *agentproto.BotView) { v.Mood, v.Awake = "warm", agentproto.BotAwake })
			tx := s.a.msg()
			mine := userWrites("t3-user", "I just got home. Long day.", s.at(21, 5))
			mine.Media = []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalAudio, Path: note, Name: "voice-1-1.wav", DurationMs: 6000, MimeType: "audio/wav"}}
			read := botShows("t3-voice", agentproto.BotEventVoice, s.at(21, 6), agentproto.BotEventDetail{
				Text: "Shoes off, kettle on. Tell me the worst part first.", Voice: &agentproto.BotSpoken{Path: note, DurationMs: 4200, Levels: levels(1)}})
			read.SchedulerEvent.TargetTurnID = "t3"
			spoke := botUses("t4-say", agentproto.CtrlMCPToolBotVoice, "completed", map[string]any{"action": "say", "text": "x"}, s.at(22, 41))
			raw, _ := json.Marshal(agentproto.BotSpoken{Path: note, DurationMs: 8300, Levels: levels(3),
				Words: "Good night, sleepyhead. Let your shoulders drop, and leave the rest for tomorrow."})
			spoke.Output = string(raw)
			openDesktopBotChat(s.a, s.gw, s.tt, "",
				agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: []agentproto.TurnItem{
					mine, botSays("t3-last", "Shoes off, kettle on. Tell me the worst part first.", s.at(21, 6)), read,
				}},
				agentproto.HydrateTurn{TurnID: "t4", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t4-user", "Wish me good night, with your voice", s.at(22, 40)), spoke,
				}})
			s.frames(20)
			s.shot(t, "23-voice-"+name)
			for _, want := range []string{"0:06", "0:04", "0:08"} {
				if !s.tt.HasText(want) {
					t.Errorf("no recording of %s: %q", want, s.tt.Texts())
				}
			}
			e, ok := s.a.bots().Find(localServerID, "b1")
			if !ok {
				t.Fatal("no Bot")
			}
			s.a.botsUI().OpenVoice(e)
			s.frames(12)
			s.shot(t, "23-voice-when-"+name)
			if !s.tt.HasText(tx.BotsVoiceSmart()) {
				t.Errorf("the dialog does not open: %q", s.tt.Texts())
			}
		})
	}
}

// writeTone writes a WAV file with a quiet tone.
func writeTone(t *testing.T, path string, length time.Duration) {
	t.Helper()
	const rate = 8000
	n := int(length.Seconds() * rate)
	le := binary.LittleEndian
	b := append([]byte("RIFF"), le.AppendUint32(nil, uint32(36+2*n))...)
	b = append(b, "WAVEfmt "...)
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(2 * rate), uint16(2), uint16(16)} {
		b, _ = binary.Append(b, le, v)
	}
	b = le.AppendUint32(append(b, "data"...), uint32(2*n))
	for i := range n {
		b = le.AppendUint16(b, uint16(int16(4000*math.Sin(float64(i)/4)*math.Sin(float64(i)/900))))
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
