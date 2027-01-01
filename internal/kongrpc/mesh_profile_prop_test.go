package kongrpc

import (
	"encoding/json"
	"fmt"
	"testing"

	"kong/internal/kongproto"

	"pgregory.net/rapid"
)

func propProfileJSON(t interface{ Fatalf(string, ...any) }, v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return string(raw)
}

func propSmallMapGen[V any](keys []string, values *rapid.Generator[V]) *rapid.Generator[map[string]V] {
	return rapid.Custom(func(t *rapid.T) map[string]V {
		out := map[string]V{}
		for _, key := range keys {
			if rapid.Bool().Draw(t, "has-"+key) {
				out[key] = values.Draw(t, "value-"+key)
			}
		}
		if len(out) == 0 && rapid.Bool().Draw(t, "nil") {
			return nil
		}
		return out
	})
}

func propMeshProfileGen() *rapid.Generator[kongproto.MeshProfile] {
	theme := rapid.Custom(func(t *rapid.T) kongproto.MeshCustomTheme {
		return kongproto.MeshCustomTheme{
			ID:   rapid.SampledFrom([]string{"t1", "t2", "t3", " t1 ", ""}).Draw(t, "id"),
			Data: json.RawMessage(fmt.Sprintf(`{"v":%d}`, rapid.IntRange(0, 2).Draw(t, "data"))),
		}
	})
	selection := rapid.Custom(func(t *rapid.T) kongproto.MeshComposerProjectSelection {
		return kongproto.MeshComposerProjectSelection{
			Engine:      rapid.SampledFrom([]string{"codex", "claude"}).Draw(t, "engine"),
			Model:       rapid.SampledFrom([]string{"m1", "m2"}).Draw(t, "model"),
			ServiceTier: rapid.SampledFrom([]string{"", "fast"}).Draw(t, "speed"),
		}
	})
	return rapid.Custom(func(t *rapid.T) kongproto.MeshProfile {
		p := kongproto.MeshProfile{
			Version:         rapid.SampledFrom([]int{0, 2}).Draw(t, "version"),
			Revision:        rapid.Uint64Range(0, 4).Draw(t, "revision"),
			UpdatedAtUnixMs: rapid.Int64Range(0, 4).Draw(t, "updatedAt"),
			OriginHostID:    rapid.SampledFrom([]string{"", "hostid:a", "hostid:b", "hostid:c"}).Draw(t, "origin"),
		}
		p.Interface = kongproto.MeshInterfaceConfig{
			Language:                 rapid.SampledFrom([]string{"en", "zh-Hans"}).Draw(t, "language"),
			Scheme:                   rapid.IntRange(-1, 3).Draw(t, "scheme"),
			Motion:                   rapid.IntRange(0, 4).Draw(t, "motion"),
			StreamRevealEffect:       rapid.SampledFrom([]string{"", "soft_edge", "blur", "DECODE", "pixel_trail", "rise", "off", "bogus"}).Draw(t, "streamRevealEffect"),
			StreamRevealUnit:         rapid.SampledFrom([]string{"", "auto", "letter", "word", "phrase", "bogus"}).Draw(t, "streamRevealUnit"),
			FontSize:                 rapid.SampledFrom([]float64{0, 11, 14, 15.4, 30}).Draw(t, "fontSize"),
			LineHeight:               rapid.SampledFrom([]float64{0, 1.5, 1.627, 9}).Draw(t, "lineHeight"),
			OnboardingCompleted:      rapid.Bool().Draw(t, "onboarded"),
			DefaultGitAction:         rapid.SampledFrom([]string{"", "commit", " Create_PR ", "push"}).Draw(t, "gitAction"),
			FollowUpBehavior:         rapid.SampledFrom([]string{"", "steer", "QUEUE"}).Draw(t, "followUp"),
			ThreadDetailsItems:       propSmallMapGen([]string{"diff", "plan"}, rapid.Bool()).Draw(t, "details"),
			PreferredScriptByProject: propSmallMapGen([]string{"p1", "p2"}, rapid.SampledFrom([]string{"dev", "test"})).Draw(t, "scripts"),
			SidebarSessionGroups: propSmallMapGen([]string{"s1", "s2", "@srv/s1", " s3 "},
				rapid.SampledFrom([]string{"parent-1", "parent-2", "-", "s1", "@srv/parent-1", ""})).Draw(t, "groups"),
			SidebarSessionGroupsUpdatedAtMs: rapid.Int64Range(-1, 3).Draw(t, "groupsAt"),
		}
		p.Themes = kongproto.MeshThemesConfig{
			LightID:    rapid.SampledFrom([]string{"light", "t1"}).Draw(t, "light"),
			DarkID:     rapid.SampledFrom([]string{"dark", "t2"}).Draw(t, "dark"),
			Custom:     rapid.SliceOfN(theme, 0, 3).Draw(t, "custom"),
			DeletedIDs: propSmallMapGen([]string{"t1", "t2", " t3 "}, rapid.Int64Range(-1, 4)).Draw(t, "deleted"),
		}
		p.Terminal = kongproto.MeshTerminalConfig{
			FontSize:    rapid.SampledFrom([]float64{0, 8, 13, 40}).Draw(t, "termFont"),
			CursorStyle: rapid.SampledFrom([]string{"", "bar", "BLOCK", "underline"}).Draw(t, "cursor"),
			CursorBlink: rapid.Bool().Draw(t, "blink"),
		}
		p.Developer.Enabled = rapid.Bool().Draw(t, "developer")
		p.Usage = kongproto.MeshUsageConfig{
			Metric:     rapid.SampledFrom([]string{"", "cost", "Tokens", "limits", "magpie"}).Draw(t, "metric"),
			WindowDays: rapid.SampledFrom([]int{0, 1, 7, 30, 31, 90}).Draw(t, "window"),
		}
		p.Archive.AutoArchiveSettledAfter = rapid.SampledFrom([]string{"", "3d", "never", "bogus"}).Draw(t, "archive")
		p.Composer.Projects = propSmallMapGen([]string{"p1", "p2", "p3"}, selection).Draw(t, "projects")
		if rapid.Bool().Draw(t, "relays") {
			p.Network.IrohRelays = []kongproto.CustomIrohRelay{{
				ID: "relay-1", Name: "Home", URL: rapid.SampledFrom([]string{"https://relay1.example", "https://relay2.example"}).Draw(t, "relayURL"), Enabled: true,
			}}
		}
		p.Network.IrohDisableDefaultRelays = rapid.Bool().Draw(t, "noDefaultRelays")
		p.Network.IrohRelaysUpdatedAtUnix = rapid.Int64Range(-1, 3).Draw(t, "relaysAt")
		return p
	})
}

func propNormalized(p kongproto.MeshProfile) kongproto.MeshProfile {
	NormalizeMeshProfile(&p)
	return p
}

// Normalising a profile, a sidebar folder map or a node config twice gives the
// same result as once. Change detection compares normalised copies, so anything
// else would make an unchanged profile look edited on every sync.
func TestProp_MeshProfileNormalizationIsIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propMeshProfileGen().Draw(t, "profile")
		once := propNormalized(p)
		twice := propNormalized(once)
		if a, b := propProfileJSON(t, once), propProfileJSON(t, twice); a != b {
			t.Fatalf("NormalizeMeshProfile is not idempotent:\n once  %s\n twice %s", a, b)
		}
		if once.Interface.OnboardingCompleted || once.Interface.FavoriteModels != nil {
			t.Fatal("per-device fields survived profile normalisation")
		}
		for child, parent := range once.Interface.SidebarSessionGroups {
			if child == "" || parent == "" || child == parent || child == kongproto.SidebarSessionGroupDetached {
				t.Fatalf("normalised sidebar folders keep the invalid entry %q -> %q", child, parent)
			}
		}
		if len(once.Interface.SidebarSessionGroups) > maxSidebarSessionGroups {
			t.Fatalf("sidebar folders exceed the cap: %d", len(once.Interface.SidebarSessionGroups))
		}
		for id, ts := range once.Themes.DeletedIDs {
			if ts <= 0 || id == "" {
				t.Fatalf("normalised tombstone %q=%d is not a deletion", id, ts)
			}
		}
		for _, th := range once.Themes.Custom {
			if once.Themes.DeletedIDs[th.ID] > 0 {
				t.Fatalf("theme %q is both present and deleted", th.ID)
			}
		}

		cfg := kongproto.NodeConfig{}
		cfg.Integrations.RuntimeUpdatePolicy = rapid.SampledFrom([]string{"", "auto", "MANUAL", "notify", "weird"}).Draw(t, "policy")
		cfg.Integrations.RuntimeCheckIntervalHours = rapid.SampledFrom([]float64{-1, 0, 0.4, 6.5, 99}).Draw(t, "interval")
		cfg.Integrations.AgentChannel = rapid.SampledFrom([]string{"", "beta", "Pre-Release", "stable"}).Draw(t, "channel")
		cfg.Integrations.FavoriteModels = rapid.SliceOfN(rapid.SampledFrom([]string{"gpt", "GPT", " gpt ", "", "opus"}), 0, 4).Draw(t, "favorites")
		cfg.Usage.LimitsRefreshMinutes = rapid.SampledFrom([]int{-1, 0, 1, 5, 90, 99999}).Draw(t, "limitsRefresh")
		cfg.Terminal.ShellMode = rapid.SampledFrom([]string{"", "ZSH", "fish", "custom"}).Draw(t, "shell")
		cfg.Proxy.Mode = rapid.SampledFrom([]string{"", "OFF", "manual", "auto"}).Draw(t, "proxy")
		cfg.Translation.Plugin.AgentOverrides = propSmallMapGen([]string{"codex", "Claude", "bogus-engine", ""}, rapid.Bool()).Draw(t, "agentOverrides")
		cfg.Translation.Plugin.SessionOverrides = propSmallMapGen([]string{"s1", "@srv/s1", " "}, rapid.Bool()).Draw(t, "sessionOverrides")
		NormalizeNodeConfig(&cfg)
		first := propProfileJSON(t, cfg)
		NormalizeNodeConfig(&cfg)
		if second := propProfileJSON(t, cfg); second != first {
			t.Fatalf("NormalizeNodeConfig is not idempotent:\n once  %s\n twice %s", first, second)
		}
	})
}

// Merging a profile with itself changes nothing; when a merge reports "no
// change" the result really is the local profile (so nothing is silently
// dropped); and receiving the same peer profile a second time is a no-op (so
// two devices cannot ping-pong forever).
func TestProp_MeshProfileMergeIsIdempotentAndAbsorbing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		local := propMeshProfileGen().Draw(t, "local")
		incoming := propMeshProfileGen().Draw(t, "incoming")

		self, changed := MergeMeshProfiles(local, local)
		if changed || propProfileJSON(t, self) != propProfileJSON(t, propNormalized(local)) {
			t.Fatalf("merging a profile with itself: changed=%v\n got  %s\n want %s", changed, propProfileJSON(t, self), propProfileJSON(t, propNormalized(local)))
		}

		merged, changed := MergeMeshProfiles(local, incoming)
		if !changed && propProfileJSON(t, merged) != propProfileJSON(t, propNormalized(local)) {
			t.Fatalf("merge reported no change but the result differs from local:\n local  %s\n merged %s", propProfileJSON(t, propNormalized(local)), propProfileJSON(t, merged))
		}
		again, changedAgain := MergeMeshProfiles(merged, incoming)
		if changedAgain || propProfileJSON(t, again) != propProfileJSON(t, merged) {
			t.Fatalf("receiving the same profile twice changed the result again (changed=%v):\n first  %s\n second %s", changedAgain, propProfileJSON(t, merged), propProfileJSON(t, again))
		}
	})
}

// Two devices that exchange profiles end up with the same profile, whichever
// of them merges first. This is stated for profiles the precedence rule can
// tell apart (different time, revision or origin); two different profiles
// carrying the same three stamps have no defined winner.
func TestProp_MeshProfileMergeConverges(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := propMeshProfileGen().Draw(t, "a")
		b := propMeshProfileGen().Draw(t, "b")
		if a.UpdatedAtUnixMs == b.UpdatedAtUnixMs && a.Revision == b.Revision && a.OriginHostID == b.OriginHostID {
			b.Revision++
		}
		ab, _ := MergeMeshProfiles(a, b)
		ba, _ := MergeMeshProfiles(b, a)
		if x, y := propProfileJSON(t, ab), propProfileJSON(t, ba); x != y {
			t.Fatalf("the two devices disagree after exchanging profiles:\n a<-b %s\n b<-a %s", x, y)
		}
	})
}

// A client that sends back exactly the profile it started from changes nothing
// on the server; a client that was up to date gets exactly what it sent; and a
// client that edited one section leaves every other section as the server has
// it.
func TestProp_MeshProfileReconcileKeepsUnrelatedServerState(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cur := propMeshProfileGen().Draw(t, "server")
		base := propMeshProfileGen().Draw(t, "base")

		untouched := ReconcileClientMeshProfileSet(cur, &base, base)
		if !meshProfileNormalizedContentEqual(untouched, cur) {
			t.Fatalf("a client that changed nothing altered the server profile:\n server %s\n result %s", propProfileJSON(t, propNormalized(cur)), propProfileJSON(t, untouched))
		}

		next := propMeshProfileGen().Draw(t, "next")
		upToDate := ReconcileClientMeshProfileSet(cur, &cur, next)
		if propProfileJSON(t, upToDate) != propProfileJSON(t, propNormalized(next)) {
			t.Fatalf("an up-to-date client did not get its own profile back:\n sent   %s\n result %s", propProfileJSON(t, propNormalized(next)), propProfileJSON(t, upToDate))
		}

		edited := base
		edited.Terminal.CursorBlink = !base.Terminal.CursorBlink
		edited.Terminal.CursorStyle = "underline"
		result := ReconcileClientMeshProfileSet(cur, &base, edited)
		want := propNormalized(cur)
		if propProfileJSON(t, result.Terminal) != propProfileJSON(t, propNormalized(edited).Terminal) {
			t.Fatalf("the edited terminal section was not applied: %s", propProfileJSON(t, result.Terminal))
		}
		for name, pair := range map[string][2]any{
			"interface": {result.Interface, want.Interface},
			"themes":    {result.Themes, want.Themes},
			"developer": {result.Developer, want.Developer},
			"usage":     {result.Usage, want.Usage},
			"archive":   {result.Archive, want.Archive},
			"composer":  {result.Composer, want.Composer},
			"network":   {result.Network, want.Network},
		} {
			if got, expect := propProfileJSON(t, pair[0]), propProfileJSON(t, pair[1]); got != expect {
				if propProfileJSON(t, propNormalized(base)) == propProfileJSON(t, propNormalized(cur)) {
					continue
				}
				t.Fatalf("editing only the terminal section changed %s:\n server %s\n result %s", name, expect, got)
			}
		}
	})
}
