//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

	"kong/internal/agentproto"
)

var (
	// browser drives the bot's own browser.
	schemaBrowser = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["open","look","read","click","type","select","key","scroll","hover","upload","wait","dialog","back","forward","reload","tab","close"],"description":"open: go to address. look: the page as lines, where what you can use has a ref such as e12; after an action you get what changed by itself. read: the page's text alone, for a long article. click, hover: ref, or x and y in the picture. type: text into ref, replacing what it holds. select: options of a list, by name. key: such as Enter, Escape, or Mod+A. scroll: direction, or to a ref. upload: files to ref, its file field or button. wait: for text to show up, or seconds. dialog: answer a question the page asks in a box. tab: bring a tab to the front. close: a tab, the front one by default."},"address":{"type":"string","description":"open: an http or https address."},"new_tab":{"type":"boolean","description":"open: in a new tab."},"ref":{"type":"string","description":"From the page's lines. look: only that part; with picture, what it looks like."},"x":{"type":"number"},"y":{"type":"number"},"text":{"type":"string","description":"type: what to type. wait: what to wait for. dialog: the answer, when it wants text."},"add":{"type":"boolean","description":"type: keep what the field holds and add to it."},"submit":{"type":"boolean","description":"type: press Enter afterwards."},"options":{"type":"array","items":{"type":"string"}},"key":{"type":"string"},"times":{"type":"integer","minimum":1,"maximum":50,"description":"key, scroll: how often. click: 2 for a double click."},"direction":{"type":"string","enum":["up","down","left","right","top","bottom"]},"files":{"type":"array","items":{"type":"string"},"description":"upload: paths on this computer."},"yes":{"type":"boolean","description":"dialog: true to agree."},"tab":{"type":"integer","minimum":1,"description":"tab, close: its number."},"seconds":{"type":"integer","minimum":1,"maximum":30},"find":{"type":"string","description":"look: only the lines with this text."},"links":{"type":"boolean","description":"look: with the addresses links lead to."},"picture":{"type":"boolean","description":"look: a picture of the screen instead, for what the lines do not say."},"offset":{"type":"integer","minimum":0,"description":"read: where to go on."},"reason":{"type":"string","maxLength":300,"description":"What this step is for, in a sentence, when it changes something."}},"required":["action"],"additionalProperties":false}`)

	// hand_over asks the user to do a step in the browser.
	schemaHandOver = json.RawMessage(`{"type":"object","properties":{"reason":{"type":"string","maxLength":300,"description":"What they should do there, in a sentence in their language, such as Sign in to Airtable."}},"required":["reason"],"additionalProperties":false}`)
)

func browserToolDecls() []ToolDecl {
	// Auto Review checks what these do, or their card is the question, so an
	// engine prompt would ask twice.
	decl := func(name, description string, schema json.RawMessage, review bool) ToolDecl {
		return ToolDecl{
			Name:           name,
			Domain:         "bot",
			Action:         name,
			Description:    description,
			Risk:           agentproto.CapabilityRiskWrite,
			InputSchema:    schema,
			ExposeToModel:  exposeInBotSession,
			TargetCheck:    TargetCallerSelf,
			NoEnginePrompt: true,
			NoReview:       !review,
		}
	}
	browser := decl(ToolBrowser, "Use websites in the browser of this computer, in tabs of your own. It may be the user's own browser, already signed in as them, and it keeps its sign-ins. You work in the background and never touch the user's tabs. The user can watch you. Downloads are saved, and you get their paths.", schemaBrowser, true)
	browser.ResolveRisk = browserRisk
	return []ToolDecl{
		browser,
		decl(ToolHandOver, "Let the user do a step in your browser that only they can do: signing in, a code or a passkey, a CAPTCHA, a QR code, card details, or a bank's check. Open the page first, and see whether it is signed in already. Your browser stays signed in afterwards.", schemaHandOver, false),
	}
}

// browserRisk is read for looking around. Auto Review looks at what the rest does.
func browserRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(args, &in) == nil {
		switch in.Action {
		case "look", "read", "hover", "scroll", "wait", "back", "forward", "reload", "tab", "close":
			return agentproto.CapabilityRiskRead
		}
	}
	return agentproto.CapabilityRiskWrite
}
