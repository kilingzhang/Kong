package locales

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// deviceWordsEN and deviceWordsZH are the words docs/specs/devices.md 3.1
// keeps out of the interface: it says device and names the device.
var (
	deviceWordsEN = regexp.MustCompile(`(?i)\b(pair(?:ed|ing|s)?|trust(?:ed|ing|s)?|credentials?|tokens?|grant(?:ed|s)?|machines?|hosts?|nodes?|local(?:ly)?|ingress|mesh|p2p|iroh|udp|target devices?|execution devices?)\b`)
	deviceWordsZH = regexp.MustCompile(`(?i)配对|主机|节点|组网|目标设备|执行设备|入口|凭据|令牌|机器|\b(?:ingress|mesh|p2p|iroh|udp)\b`)
	// icuArgName matches the name of an ICU argument such as {host} or
	// {hosts, plural, ...}: a placeholder, not a word the user reads.
	icuArgName = regexp.MustCompile(`\{\s*[A-Za-z_][A-Za-z0-9_]*`)
	// zhOtherWords are longer words that contain a scanned one: host name,
	// robot, and "enter the passphrase".
	zhOtherWords = strings.NewReplacer("主机名", "", "机器人", "", "输入口令", "")
)

// deviceWordAllowance lets the words matching words appear in the keys
// matching keys, where they mean something other than a device.
type deviceWordAllowance struct {
	keys, words string
	why         string
}

var deviceWordAllowances = []deviceWordAllowance{
	{`^searchKeywords`, `.`, "search keeps the old words so a search for them still lands"},
	{`^(filePreview|agentContext|agentGoal|usage|agyAccountAutoCompact|schedGoal|wireInspector|claudeAccount|claudeBanner|botsUsage|botsApps|systemOneTokenLabel|flowCost|flowWhySpent)`, `^(tokens?|令牌)$`, "model tokens and access tokens"},
	{`^(claudeAccount|agyAccountVerifyAction|extCli|codexBin|agyBin|feedbackPrivacyNote|usageLimitsAntigravityAuthUnavailable)`, `^(credentials?|凭据)$`, "sign-in credentials"},
	{`^(sshPrompt|remoteSSHImport|remoteImportSelected|remoteImportConfig|remoteFieldEndpointsHint|proxyManualNoProxy)`, `^(hosts?|主机|local|trust(ing)?)$`, "SSH and network host names"},
	{`^(agentHooks|agentSlashHooksDesc|codexHooks)`, `^trust`, "trusting a workspace's hooks"},
	{`^(sysNotifAnswerWellbeing|sysWellbeingNote)`, `^(local|trust)$`, "the crisis helpline note"},
	{`^(creationToolchainMissing|creationSetupAllNeeded|agentErrLocalGateway|extTransBaseURLDesc|wtSet|mobileNewTaskWorktreeDesc|decisionDeckRiskLocal|aiProvidersEmptyHint|aiProvidersNamePlaceholder|rpBrowserEmptyTitle|mdToken|permLocalNet)`, `^local(ly)?$`, "local files, branches, time, proxies, and Apple's Local Network permission"},
	{`^(devPermGrant|permStatusGranted|remoteHostGranted|remoteHostNotGranted)$`, `^grant`, "granting a system permission"},
	{`^claudeAccountEnvDesc$`, `^pairs$`, "KEY=VALUE pairs"},
	{`^resourceDiagnosticPromptBody$`, `^(machines?|机器)$`, "machine-readable, in a prompt for the agent"},
	{`^flow`, `^(nodes?|节点)$`, "a node of a Workflow: a step on its canvas, never a device"},
}

// TestDeviceWordsStayOutOfTheInterface holds the Words group of
// docs/specs/devices.md: no text in either locale uses a word of 3.1
// outside the keys where it means something else. Connection Details and
// Copy Report, where 3.1 lets them appear, use none of them today.
func TestDeviceWordsStayOutOfTheInterface(t *testing.T) {
	type allowance struct{ keys, words *regexp.Regexp }
	allows := make([]allowance, len(deviceWordAllowances))
	for i, a := range deviceWordAllowances {
		allows[i] = allowance{regexp.MustCompile(a.keys), regexp.MustCompile(a.words)}
	}
	allowed := func(key, word string) bool {
		for _, a := range allows {
			if a.keys.MatchString(key) && a.words.MatchString(word) {
				return true
			}
		}
		return false
	}
	used := make([]bool, len(allows))
	scan := func(file string, words *regexp.Regexp, clean func(string) string) {
		msgs := readLocaleMap(t, file)
		keys := make([]string, 0, len(msgs))
		for k := range msgs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, key := range keys {
			text := clean(icuArgName.ReplaceAllString(msgs[key], "{"))
			for _, m := range words.FindAllString(text, -1) {
				word := strings.ToLower(m)
				if allowed(key, word) {
					for i, a := range allows {
						if a.keys.MatchString(key) && a.words.MatchString(word) {
							used[i] = true
						}
					}
					continue
				}
				t.Errorf("%s %q says %q; say device and name it (docs/specs/devices.md 3.1): %s", file, key, m, msgs[key])
			}
		}
	}
	scan("en.json", deviceWordsEN, func(s string) string { return s })
	scan("zh-Hans.json", deviceWordsZH, zhOtherWords.Replace)
	for i, u := range used {
		if !u {
			t.Errorf("allowance %q (%s) matches nothing; delete it", deviceWordAllowances[i].keys, deviceWordAllowances[i].why)
		}
	}
}
