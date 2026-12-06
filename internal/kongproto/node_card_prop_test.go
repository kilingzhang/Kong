package kongproto

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func propJSON(t interface{ Fatalf(string, ...any) }, v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return string(raw)
}

func propNodeCardGen() *rapid.Generator[NodeCard] {
	lanEndpoint := rapid.SampledFrom([]string{
		"https://10.0.0.8:8421", " https://192.168.1.4:8421 ", "http://studio.local:8421", "tcp://10.0.0.9:9000",
		"https://mac.tail1234.ts.net:8421", "https://mac.tail1234.ts.net.:8421", "https://MAC.Tail1234.TS.net..:8421",
		"https://100.64.0.3:8421", "https://node.ts.corp.example:443", "ftp://10.0.0.8", "https://user@10.0.0.8", "", "not a url",
	})
	directAddr := rapid.SampledFrom([]string{
		"203.0.113.7:4433", " 203.0.113.7:4433", "127.0.0.1:4433", "100.64.0.9:1", "198.18.0.1:5", "10.0.0.8:4433",
		"[2001:db8::1]:4433", "169.254.1.1:9", "garbage", "",
	})
	return rapid.Custom(func(t *rapid.T) NodeCard {
		pad := propPadGen()
		card := NodeCard{
			Version:     rapid.SampledFrom([]int{-1, 0, 1, 2}).Draw(t, "version"),
			HostID:      pad.Draw(t, "pad") + rapid.SampledFrom([]string{"", "hostid:0123456789abcdef0123456789abcdef", "hostid:AA"}).Draw(t, "hostID") + pad.Draw(t, "pad"),
			Label:       pad.Draw(t, "pad") + rapid.SampledFrom([]string{"", "Studio", "MacBook Pro"}).Draw(t, "label"),
			Platform:    rapid.SampledFrom([]string{"", "darwin", "macOS", " Linux ", "WINDOWS", "freebsd"}).Draw(t, "platform"),
			MachineSlot: rapid.SampledFrom([]string{"", "slot-A", " SLOT-b "}).Draw(t, "slot"),
			Labels:      rapid.SliceOfN(rapid.SampledFrom([]string{"GPU", "gpu", " Build ", "", "ǅ", "straße", "STRASSE"}), 0, 4).Draw(t, "labels"),
			UpdatedAtMs: rapid.Int64Range(-5, 5).Draw(t, "updated"),
		}
		card.TLSFP = rapid.OneOf(
			rapid.Just(""),
			rapid.Map(propMixedCaseHexGen(64), func(h string) string { return " SHA256:" + h + " " }),
			rapid.Just(" not-a-fingerprint "),
		).Draw(t, "tlsfp")
		card.Capabilities.OS = rapid.SampledFrom([]string{"", "darwin", "linux"}).Draw(t, "os")
		card.Capabilities.SupportsRemoteDesktop = rapid.Bool().Draw(t, "rdSupport")
		card.Capabilities.RemoteDesktopEnabled = rapid.Bool().Draw(t, "rdEnabled")
		card.Channels.LAN.Enabled = rapid.Bool().Draw(t, "lanEnabled")
		card.Channels.LAN.Endpoints = rapid.SliceOfN(lanEndpoint, 0, 4).Draw(t, "lanEndpoints")
		card.Channels.Tailscale.Enabled = rapid.Bool().Draw(t, "tsEnabled")
		card.Channels.Tailscale.DNSName = rapid.SampledFrom([]string{"", "mac.tail1234.ts.net", " mac.tail1234.ts.net. ", "mac.ts.net..", "mac.ts.net .", ". ."}).Draw(t, "dnsName")
		card.Channels.Tailscale.Endpoints = rapid.SliceOfN(lanEndpoint, 0, 3).Draw(t, "tsEndpoints")
		card.Channels.P2P.Enabled = rapid.Bool().Draw(t, "p2pEnabled")
		card.Channels.P2P.EndpointID = rapid.OneOf(rapid.Just(""), rapid.Map(propMixedCaseHexGen(64), func(h string) string { return " " + h })).Draw(t, "endpointID")
		card.Channels.P2P.RelayURL = rapid.SampledFrom([]string{"", " https://relay.example "}).Draw(t, "relayURL")
		card.Channels.P2P.DirectAddrs = rapid.SliceOfN(directAddr, 0, 4).Draw(t, "directAddrs")
		card.Channels.Relay.Enabled = rapid.Bool().Draw(t, "relayEnabled")
		card.Channels.Relay.Endpoint = rapid.SampledFrom([]string{"", " relay://hostid:abc "}).Draw(t, "relayEndpoint")
		card.Presence = NodePresence{
			State:          NodePresenceState(rapid.SampledFrom([]string{"", "online", " ONLINE ", "Sleeping", "stopped", "offline", "restarting", "zombie"}).Draw(t, "state")),
			Epoch:          pad.Draw(t, "pad") + "e1",
			Reason:         rapid.SampledFrom([]string{"", " shutdown "}).Draw(t, "reason"),
			HeartbeatAtMs:  rapid.Int64Range(-5, 5).Draw(t, "heartbeat"),
			StateChangedMs: rapid.Int64Range(-5, 5).Draw(t, "stateChanged"),
		}
		return card
	})
}

// Normalising a card twice gives the same card as normalising it once, so a
// card that went through storage or the wire keeps its content digest; the
// digest ignores only the three liveness timestamps.
func TestProp_NodeCardNormalizedIsIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		card := propNodeCardGen().Draw(t, "card")
		once := card.Normalized()
		twice := once.Normalized()
		if a, b := propJSON(t, once), propJSON(t, twice); a != b {
			t.Fatalf("Normalized is not idempotent:\n once  %s\n twice %s", a, b)
		}
		if card.ContentDigest() != once.ContentDigest() {
			t.Fatalf("digest changed after normalising %s", propJSON(t, card))
		}
		later := card
		later.UpdatedAtMs += 1000
		later.Presence.HeartbeatAtMs += 1000
		later.Presence.StateChangedMs += 1000
		if later.ContentDigest() != card.ContentDigest() {
			t.Fatal("digest depends on liveness timestamps")
		}
		if once.Channels.Tailscale.DNSName != strings.TrimRight(strings.TrimSpace(once.Channels.Tailscale.DNSName), ". ") {
			t.Fatalf("normalised DNS name %q keeps a trailing dot or space", once.Channels.Tailscale.DNSName)
		}
		for _, ep := range once.AllEndpoints() {
			if ValidateRemoteEndpoint(ep) != nil && !strings.HasPrefix(ep, "tcp://") {
				t.Fatalf("AllEndpoints returned the undialable endpoint %q", ep)
			}
		}
		if got := once.AllEndpoints(); !slices.Equal(got, SortEndpointsByPreference(got)) {
			t.Fatalf("AllEndpoints is not in preference order: %q", got)
		}
	})
}

// Shrunk counterexample found by TestProp_NodeCardNormalizedIsIdempotent: a
// LAN endpoint whose MagicDNS host carries the root dot used to produce a DNS
// name that changed again on the next normalisation, so the stored card and the
// freshly built one had different digests.
func TestNodeCardNormalizedTrailingDotHostIsStable(t *testing.T) {
	card := NodeCard{HostID: "hostid:a", Channels: NodeChannelManifest{LAN: LANChannelInfo{
		Enabled: true, Endpoints: []string{"https://mac.tail1234.ts.net.:8421"},
	}}}
	once := card.Normalized()
	if once.Channels.Tailscale.DNSName != "mac.tail1234.ts.net" {
		t.Fatalf("DNS name = %q, want it without the root dot", once.Channels.Tailscale.DNSName)
	}
	if card.ContentDigest() != once.ContentDigest() {
		t.Fatal("digest changed after one normalisation")
	}
}

// Domain: the 6 declared presence states in 3 spellings each plus 4 unknown
// strings (22 inputs), each evaluated at 5 ages around both timeouts.
// Sleeping, stopped and offline are reported as they are at any age; online is
// never reported for a card last seen longer ago than the stale threshold;
// restarting never outlives its grace period.
func TestProof_NodePresenceStates(t *testing.T) {
	declared := []NodePresenceState{NodePresenceUnknown, NodePresenceOnline, NodePresenceRestarting, NodePresenceSleeping, NodePresenceStopped, NodePresenceOffline}
	var inputs []NodePresenceState
	for _, st := range declared {
		inputs = append(inputs, st, NodePresenceState(strings.ToUpper(string(st))), NodePresenceState(" "+string(st)+"\t"))
	}
	inputs = append(inputs, "zombie", "on line", "online!", "0")
	now := time.UnixMilli(10_000_000_000)
	ages := []time.Duration{0, NodePresenceRestartGrace - time.Second, NodePresenceRestartGrace + time.Second, NodePresenceStaleThreshold - time.Second, NodePresenceStaleThreshold + time.Second}
	for _, in := range inputs {
		norm := NormalizeNodePresenceState(in)
		if !slices.Contains(declared, norm) || NormalizeNodePresenceState(norm) != norm {
			t.Fatalf("NormalizeNodePresenceState(%q) = %q", in, norm)
		}
		if want := NodePresenceState(strings.ToLower(strings.TrimSpace(string(in)))); slices.Contains(declared, want) && norm != want {
			t.Fatalf("declared state %q normalised to %q", in, norm)
		}
		for _, age := range ages {
			seen := now.Add(-age).UnixMilli()
			card := NodeCard{UpdatedAtMs: seen, Presence: NodePresence{State: in, HeartbeatAtMs: seen, StateChangedMs: seen}}
			got, lastSeen, _ := card.EffectivePresence(now)
			if lastSeen != seen {
				t.Fatalf("%q at age %v: last seen %d, want %d", in, age, lastSeen, seen)
			}
			switch {
			case IsDormantPresenceState(norm):
				if got != norm {
					t.Fatalf("dormant state %q reported as %q at age %v", in, got, age)
				}
			case age > NodePresenceStaleThreshold:
				if got != NodePresenceOffline {
					t.Fatalf("%q last seen %v ago reported as %q", in, age, got)
				}
			case norm == NodePresenceRestarting && age > NodePresenceRestartGrace:
				if got != NodePresenceOffline {
					t.Fatalf("restarting for %v reported as %q", age, got)
				}
			default:
				if got != norm {
					t.Fatalf("%q at age %v reported as %q", in, age, got)
				}
			}
		}
	}
}

func propDiscoveredHostGen() *rapid.Generator[DiscoveredHost] {
	return rapid.Custom(func(t *rapid.T) DiscoveredHost {
		return DiscoveredHost{
			HostID:          rapid.SampledFrom([]string{"", "", "hostid:a", "hostid:b", "hostid:c", "hostid:self", "hostid:saved"}).Draw(t, "hostID"),
			Label:           rapid.SampledFrom([]string{"Kong", "Kong", "Studio", "", "Laptop"}).Draw(t, "label"),
			Endpoints:       rapid.SliceOfN(rapid.SampledFrom([]string{"https://10.0.0.1:8421", "https://10.0.0.2:8421", "https://10.0.0.3:8421/", "https://a.ts.net", "https://SAVED.example:8421", "p2p://hostid:a"}), 0, 3).Draw(t, "endpoints"),
			TLSFingerprint:  rapid.SampledFrom([]string{"", "sha256:" + strings.Repeat("ab", 32), "SHA256:" + strings.Repeat("CD", 32), "sha256:short", "garbage"}).Draw(t, "fp"),
			IrohEndpointID:  rapid.SampledFrom([]string{"", strings.Repeat("0a", 32)}).Draw(t, "iroh"),
			IrohDirectAddrs: rapid.SliceOfN(rapid.SampledFrom([]string{"203.0.113.7:1", " 203.0.113.8:1"}), 0, 2).Draw(t, "addrs"),
			Source:          rapid.SampledFrom([]string{"icloud", "ICloud ", "tailscale", "lan", "lan", ""}).Draw(t, "source"),
			RequiresPairing: rapid.Bool().Draw(t, "pairing"),
			Token:           rapid.SampledFrom([]string{"", "tok-1", "tok-2"}).Draw(t, "token"),
			RecordID:        rapid.SampledFrom([]string{"", "rec-1"}).Draw(t, "record"),
			RelayURL:        rapid.SampledFrom([]string{"", "https://relay.example"}).Draw(t, "relay"),
		}
	})
}

// Merging discovery sources is a function of its inputs (the same call always
// returns the same list in the same order), never lists this device or a saved
// host, lists each host once, loses no endpoint, and attaches an iCloud pairing
// credential (token or relay secret) only to a host that iCloud vouched for
// with a valid TLS fingerprint. The CloudKit record id is an identifier, not a
// credential, and is not part of this rule.
func TestProp_DiscoveredHostMerge(t *testing.T) {
	saved := []HostRecord{{HostID: "hostid:saved", Endpoints: []string{"https://saved.example:8421/"}}}
	rapid.Check(t, func(t *rapid.T) {
		lists := rapid.SliceOfN(rapid.SliceOfN(propDiscoveredHostGen(), 0, 5), 1, 3).Draw(t, "lists")
		out := MergeAndFilterDiscoveredHosts("hostid:self", saved, lists...)
		first := propJSON(t, out)
		secrets := func(hosts []DiscoveredHost) []string {
			var s []string
			for _, h := range hosts {
				s = append(s, h.HostID+"|"+h.Token+"|"+h.RecordID+"|"+h.RelayURL)
			}
			return s
		}
		for i := 0; i < 6; i++ {
			again := MergeAndFilterDiscoveredHosts("hostid:self", saved, lists...)
			if propJSON(t, again) != first || !slices.Equal(secrets(again), secrets(out)) {
				t.Fatalf("the same inputs merged differently:\n %s\n %s", first, propJSON(t, again))
			}
		}

		seen := map[string]bool{}
		for i, h := range out {
			if h.HostID == "hostid:self" || h.HostID == "hostid:saved" {
				t.Fatalf("merged list contains excluded host %q", h.HostID)
			}
			if h.HostID != "" {
				if seen[h.HostID] {
					t.Fatalf("host %q listed twice", h.HostID)
				}
				seen[h.HostID] = true
			} else {
				for _, ep := range h.Endpoints {
					if strings.EqualFold(strings.TrimRight(strings.TrimSpace(ep), "/"), "https://saved.example:8421") {
						t.Fatalf("host without an id reuses the saved endpoint %q", ep)
					}
				}
			}
			if h.Token != "" || h.RelayURL != "" {
				fp, ok := NormalizeTLSFingerprint(h.TLSFingerprint)
				if h.Source != "icloud" || h.HostID == "" || !ok || fp == "" || fp != h.TLSFingerprint {
					t.Fatalf("pairing secret attached to an unvouched host: %+v", h)
				}
			}
			if i > 0 {
				prev := out[i-1]
				if prev.RequiresPairing && !h.RequiresPairing {
					t.Fatalf("host needing pairing sorted before a ready one at %d", i)
				}
				if prev.RequiresPairing == h.RequiresPairing && prev.Label > h.Label {
					t.Fatalf("labels out of order at %d: %q > %q", i, prev.Label, h.Label)
				}
			}
		}
		for _, list := range lists {
			for _, in := range list {
				if in.HostID == "" || in.HostID == "hostid:self" || in.HostID == "hostid:saved" {
					continue
				}
				idx := slices.IndexFunc(out, func(h DiscoveredHost) bool { return h.HostID == in.HostID })
				if idx < 0 {
					t.Fatalf("host %q disappeared from the merged list", in.HostID)
				}
				for _, ep := range in.Endpoints {
					if !slices.Contains(out[idx].Endpoints, ep) {
						t.Fatalf("endpoint %q of host %q was lost", ep, in.HostID)
					}
				}
			}
		}
	})
}

// A device that satisfies a request still satisfies it when the request asks
// for less, and a request written in any letter case or padding matches the
// card it was copied from.
func TestProp_DeviceRequirementsMonotone(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		card := NodeCard{
			Platform: rapid.SampledFrom([]string{"macos", "linux", "windows"}).Draw(t, "platform"),
			Hardware: &DeviceHardware{
				Model:       rapid.SampledFrom([]string{"Mac16,1", "ThinkPad X1"}).Draw(t, "model"),
				Chip:        rapid.SampledFrom([]string{"Apple M4", "Ryzen 9"}).Draw(t, "chip"),
				GPU:         rapid.SampledFrom([]string{"Apple M4", "RTX 4090; Intel UHD", ""}).Draw(t, "gpu"),
				CPUCores:    rapid.IntRange(1, 64).Draw(t, "cores"),
				MemoryBytes: rapid.Uint64Range(1, 1<<40).Draw(t, "memory"),
			},
			Labels: NormalizeDeviceLabels(rapid.SliceOfN(rapid.SampledFrom([]string{"gpu", "build", "ci", "Straße"}), 0, 3).Draw(t, "cardLabels")),
		}
		card.Capabilities.Arch = rapid.SampledFrom([]string{"arm64", "amd64"}).Draw(t, "arch")

		spell := func(s string) string {
			if rapid.Bool().Draw(t, "upper") {
				s = strings.ToUpper(s)
			}
			return propPadGen().Draw(t, "pad") + s + " "
		}
		own := DeviceRequirements{
			OS: spell(card.Platform), Arch: spell(card.Capabilities.Arch), Model: spell(card.Hardware.Model), Chip: spell(card.Hardware.Chip),
			MinCPUCores: card.Hardware.CPUCores, MinMemoryBytes: card.Hardware.MemoryBytes,
		}
		if first, _, _ := strings.Cut(card.Hardware.GPU, ";"); first != "" {
			own.GPU = spell(first)
		}
		for _, label := range card.Labels {
			own.Labels = append(own.Labels, spell(label))
		}
		own = own.Normalized()
		if !own.MatchesCard(card) {
			t.Fatalf("card %s does not satisfy the request copied from it: %+v", propJSON(t, card), own)
		}
		if again := own.Normalized(); !reflect.DeepEqual(again, own) {
			t.Fatalf("Normalized is not idempotent: %+v -> %+v", own, again)
		}

		strict := DeviceRequirements{
			OS:             rapid.SampledFrom([]string{"", "macos", "darwin", "linux"}).Draw(t, "os"),
			Arch:           rapid.SampledFrom([]string{"", "arm64", "amd64"}).Draw(t, "reqArch"),
			GPU:            rapid.SampledFrom([]string{"", "rtx 4090", "apple m4", "intel uhd"}).Draw(t, "reqGPU"),
			Labels:         rapid.SliceOfN(rapid.SampledFrom([]string{"gpu", "build", "ci", "missing"}), 0, 3).Draw(t, "reqLabels"),
			MinCPUCores:    rapid.IntRange(0, 80).Draw(t, "reqCores"),
			MinMemoryBytes: rapid.Uint64Range(0, 1<<41).Draw(t, "reqMemory"),
		}.Normalized()
		loose := strict
		switch rapid.IntRange(0, 5).Draw(t, "relax") {
		case 0:
			loose.OS = ""
		case 1:
			loose.Arch = ""
		case 2:
			loose.GPU = ""
		case 3:
			loose.Labels = nil
		case 4:
			loose.MinCPUCores = 0
		case 5:
			loose.MinMemoryBytes = 0
		}
		if strict.MatchesCard(card) && !loose.MatchesCard(card) {
			t.Fatalf("dropping a requirement turned a match into a mismatch: %+v vs %+v", strict, loose)
		}
		if slices.Contains(strict.Labels, "missing") && strict.MatchesCard(card) {
			t.Fatalf("card without the label matched %+v", strict)
		}
		if strict.MinCPUCores > card.Hardware.CPUCores && strict.MatchesCard(card) {
			t.Fatalf("card with %d cores matched a request for %d", card.Hardware.CPUCores, strict.MinCPUCores)
		}
	})
}

// A card that is at least as recent as ours and shares neither our TLS
// certificate nor our Iroh identity is another device, never an old record of
// this installation to clean up; and no card supersedes itself.
func TestProp_SupersededSelfCardNeverClaimsLiveForeignDevice(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		self := propNodeCardGen().Draw(t, "self")
		peer := propNodeCardGen().Draw(t, "peer")
		self.UpdatedAtMs = rapid.Int64Range(0, 100).Draw(t, "selfUpdated")
		peer.UpdatedAtMs = rapid.Int64Range(0, 100).Draw(t, "peerUpdated")
		peerRecordMs := rapid.Int64Range(0, 100).Draw(t, "peerRecord")

		if IsSupersededSelfNodeCard(self, self, peerRecordMs) {
			t.Fatalf("card supersedes itself: %s", propJSON(t, self))
		}
		selfNorm, peerNorm := self.Normalized(), peer.Normalized()
		sharesKey := (selfNorm.TLSFP != "" && strings.EqualFold(selfNorm.TLSFP, peerNorm.TLSFP)) ||
			(selfNorm.Channels.P2P.EndpointID != "" && strings.EqualFold(selfNorm.Channels.P2P.EndpointID, peerNorm.Channels.P2P.EndpointID))
		got := IsSupersededSelfNodeCard(self, peer, peerRecordMs)
		if got && (selfNorm.HostID == "" || peerNorm.HostID == "" || strings.EqualFold(selfNorm.HostID, peerNorm.HostID)) {
			t.Fatalf("superseded without two distinct host ids: self=%q peer=%q", selfNorm.HostID, peerNorm.HostID)
		}
		if got && !sharesKey && max(peer.UpdatedAtMs, peerRecordMs) >= self.UpdatedAtMs {
			t.Fatalf("a record at least as new as ours (peer %d/%d, self %d) with no shared key was treated as our orphan",
				peer.UpdatedAtMs, peerRecordMs, self.UpdatedAtMs)
		}
	})
}

// Domain: the 20 fields of ServerSettings. Changing any single field makes two
// otherwise equal settings unequal, so a settings change is never mistaken for
// "nothing to save"; nil and empty relay lists stay equal.
func TestProof_ServerSettingsEqualCoversEveryField(t *testing.T) {
	typ := reflect.TypeOf(ServerSettings{})
	if typ.NumField() != 20 {
		t.Fatalf("ServerSettings has %d fields; update this proof's stated domain", typ.NumField())
	}
	for i := 0; i < typ.NumField(); i++ {
		var a, b ServerSettings
		field := reflect.ValueOf(&b).Elem().Field(i)
		switch field.Kind() {
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int:
			field.SetInt(1)
		case reflect.String:
			field.SetString("x")
		case reflect.Slice:
			field.Set(reflect.ValueOf([]CustomIrohRelay{{ID: "r", URL: "https://relay.example", Enabled: true}}))
		default:
			t.Fatalf("field %s has unhandled kind %s", typ.Field(i).Name, field.Kind())
		}
		if a.Equal(b) || b.Equal(a) {
			t.Fatalf("Equal ignores field %s", typ.Field(i).Name)
		}
		if !b.Equal(b) {
			t.Fatalf("settings with %s set are not equal to themselves", typ.Field(i).Name)
		}
	}
	if !(ServerSettings{}).Equal(ServerSettings{IrohRelays: []CustomIrohRelay{}}) {
		t.Fatal("nil and empty relay lists must compare equal")
	}
}

// Domain: every ErrCode* constant declared in remotehost_types.go, read from
// the source so a newly added code is covered automatically (17 today). Each
// has its own HTTP status instead of falling through to the generic 400, and
// the API error built from it carries the same code and status.
func TestProof_RemoteHostErrorStatusCoversEveryDeclaredCode(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "remotehost_types.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			if !strings.HasPrefix(name.Name, "ErrCode") || i >= len(spec.Values) {
				continue
			}
			if lit, ok := spec.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				value, uErr := strconv.Unquote(lit.Value)
				if uErr != nil {
					t.Fatal(uErr)
				}
				codes[name.Name] = value
			}
		}
		return true
	})
	if len(codes) < 17 {
		t.Fatalf("found only %d remote host error codes: %v", len(codes), codes)
	}
	seenValues := map[string]string{}
	for name, code := range codes {
		if other, dup := seenValues[code]; dup {
			t.Fatalf("%s and %s share the wire value %q", name, other, code)
		}
		seenValues[code] = name
		status := RemoteHostErrorStatus(code)
		if !slices.Contains([]int{403, 404, 409, 410, 429, 501}, status) {
			t.Fatalf("%s (%q) has no explicit status, got %d", name, code, status)
		}
		apiErr := RemoteHostAPIError(code, "msg")
		if apiErr.Code != code || apiErr.Status != status || apiErr.Message != "msg" {
			t.Fatalf("RemoteHostAPIError(%q) = %+v", code, apiErr)
		}
	}
	if RemoteHostErrorStatus("no_such_code") != 400 {
		t.Fatal("unknown codes must map to 400")
	}
}

// Terminal frames carry a size the decoder can always use: columns and rows
// are clamped into [1, 65535] and the payload bytes are untouched.
func TestProp_TerminalFrameEncoding(t *testing.T) {
	dim := rapid.OneOf(rapid.IntRange(-3, 300), rapid.IntRange(65530, 65540), rapid.Int())
	clamp := func(v, low int) int { return min(max(v, low), 0xFFFF) }
	rapid.Check(t, func(t *rapid.T) {
		cols, rows := dim.Draw(t, "cols"), dim.Draw(t, "rows")
		cellW, cellH := dim.Draw(t, "cellW"), dim.Draw(t, "cellH")
		vt := rapid.SliceOfN(rapid.Byte(), 0, 64).Draw(t, "vt")

		frame := EncodeFrameMsg(cols, rows, vt)
		if len(frame) != 5+len(vt) || frame[0] != OpFrame || string(frame[5:]) != string(vt) {
			t.Fatalf("EncodeFrameMsg(%d, %d, %x) = %x", cols, rows, vt, frame)
		}
		if got := int(binary.BigEndian.Uint16(frame[1:3])); got != clamp(cols, 1) {
			t.Fatalf("frame cols = %d for %d", got, cols)
		}
		if got := int(binary.BigEndian.Uint16(frame[3:5])); got != clamp(rows, 1) {
			t.Fatalf("frame rows = %d for %d", got, rows)
		}

		resize := EncodeResizeMsg(cols, rows, cellW, cellH)
		want := []int{clamp(cols, 1), clamp(rows, 1), clamp(cellW, 0), clamp(cellH, 0)}
		if len(resize) != 9 || resize[0] != OpResize {
			t.Fatalf("EncodeResizeMsg = %x", resize)
		}
		for i, w := range want {
			if got := int(binary.BigEndian.Uint16(resize[1+2*i : 3+2*i])); got != w {
				t.Fatalf("resize field %d = %d, want %d", i, got, w)
			}
		}
		input := EncodeInputMsg(vt)
		if len(input) != 1+len(vt) || input[0] != OpInput || string(input[1:]) != string(vt) {
			t.Fatalf("EncodeInputMsg(%x) = %x", vt, input)
		}
	})
}

// A resolved remote command always has a timeout and an output cap inside the
// published limits, a bounded stdin, valid environment names, and its own
// copies of the caller's slices and maps.
func TestProp_RemoteExecResolveBounds(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := RemoteExecInput{
			Command:        rapid.SliceOfN(rapid.SampledFrom([]string{"ls", " ", "", "echo hi", "-la"}), 0, 3).Draw(t, "command"),
			Shell:          rapid.SampledFrom([]string{"", "", " ", "default", "zsh"}).Draw(t, "shell"),
			Cwd:            rapid.SampledFrom([]string{"", "/tmp", "relative/dir", " /srv/app "}).Draw(t, "cwd"),
			Stdin:          strings.Repeat("x", rapid.SampledFrom([]int{0, 10, RemoteExecMaxStdinBytes, RemoteExecMaxStdinBytes + 1}).Draw(t, "stdin")),
			TimeoutMs:      rapid.OneOf(rapid.IntRange(-10, 2000), rapid.IntRange(599_000, 601_000), rapid.Int()).Draw(t, "timeout"),
			MaxOutputBytes: rapid.OneOf(rapid.IntRange(-10, 2000), rapid.IntRange(RemoteExecMaxOutputBytes-5, RemoteExecMaxOutputBytes+5), rapid.Int()).Draw(t, "maxOutput"),
		}
		if rapid.Bool().Draw(t, "withEnv") {
			in.Env = map[string]string{rapid.SampledFrom([]string{"PATH", "_X1", "1BAD", "A=B", "", "A B", "ok_name"}).Draw(t, "envKey"): "v"}
		}
		def := rapid.SampledFrom([]int{RemoteExecCLIDefaultOutputBytes, RemoteExecSessionDefaultOutputBytes, 0, 1 << 30}).Draw(t, "default")
		got, err := in.Resolve(def)
		if err != nil {
			return
		}
		if got.Timeout < RemoteExecMinTimeoutMs*time.Millisecond || got.Timeout > RemoteExecMaxTimeoutMs*time.Millisecond {
			t.Fatalf("resolved timeout %v outside the limits", got.Timeout)
		}
		if got.MaxOutputBytes < RemoteExecMinOutputBytes || got.MaxOutputBytes > RemoteExecMaxOutputBytes {
			t.Fatalf("resolved output cap %d outside the limits", got.MaxOutputBytes)
		}
		if len(got.Stdin) > RemoteExecMaxStdinBytes || len(got.Command) == 0 || strings.TrimSpace(got.Command[0]) == "" {
			t.Fatalf("resolved an unusable command: %+v", got)
		}
		if got.Shell != "" && len(got.Command) != 1 {
			t.Fatalf("shell mode resolved with %d command elements", len(got.Command))
		}
		if got.Cwd != "" && !strings.HasPrefix(got.Cwd, "/") {
			t.Fatalf("resolved a relative working directory %q", got.Cwd)
		}
		for key := range got.Env {
			if key == "" || strings.ContainsAny(key, "= ") || (key[0] >= '0' && key[0] <= '9') {
				t.Fatalf("resolved invalid environment name %q", key)
			}
			got.Env[key] = "changed"
			if in.Env[key] != "v" {
				t.Fatal("resolved environment aliases the caller's map")
			}
		}
		got.Command[0] = "changed"
		if in.Command[0] == "changed" {
			t.Fatal("resolved command aliases the caller's slice")
		}
	})
}

// Hosts without an ID that share a label tie on every visible sort key, so their
// order used to come from map iteration and the list reshuffled between identical
// calls. Any number of tied hosts, in any input order, must merge to one order.
func TestProp_Regression_TiedDiscoveredHostsKeepOneOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(2, 6).Draw(t, "n")
		pairing := rapid.Bool().Draw(t, "pairing")
		hosts := make([]DiscoveredHost, n)
		for i := range hosts {
			hosts[i] = DiscoveredHost{
				Label:           "Mac",
				Endpoints:       []string{fmt.Sprintf("https://10.0.0.%d:8421", i+1)},
				Source:          "lan",
				RequiresPairing: pairing,
			}
		}
		first := propJSON(t, MergeAndFilterDiscoveredHosts("", nil, hosts))
		for i := 0; i < 8; i++ {
			shuffled := slices.Clone(hosts)
			perm := rapid.Permutation(shuffled).Draw(t, fmt.Sprintf("perm-%d", i))
			if got := propJSON(t, MergeAndFilterDiscoveredHosts("", nil, perm)); got != first {
				t.Fatalf("tied hosts merged in a different order:\n %s\n %s", first, got)
			}
		}
	})
}
