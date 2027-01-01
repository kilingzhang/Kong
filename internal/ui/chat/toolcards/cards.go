package toolcards

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// card is the card of one step while it shows.
type card struct {
	CardArgs
	ctrl *Controller
	cardID
	ct kit.CardPalette
	st *CardState
	// box is the whole card, over says that the pointer is on it, and at is how far
	// it is open.
	box  ui.Element
	over func() bool
	at   *ui.Animated
	// code and tiny are the looks of code and of the numbers beside it, and high is
	// about how high a line of code is.
	code, tiny s.Attr
	high       float32
}

// cardID is what a card stays the same for: its key and step, and whether it shows
// what a command printed.
type cardID struct {
	key, id string
	shell   bool
}

// RenderToolCard draws what the tool of a step did: the short of it, with a button
// for the rest where there is more.
func (ctrl *Controller) RenderToolCard(args CardArgs) {
	live.From(func() cardID {
		item := args.Item()
		kind, _ := ClassifyCommandCard(item)
		return cardID{item.key(), item.ID, item.Kind == "command" && kind == "command"}
	}, func(id cardID) {
		size := ctrl.host.ScaledCardMonoFont(kit.FontCaption)
		card{
			CardArgs: args, ctrl: ctrl, cardID: id,
			ct:   ctrl.host.CardColors(args.P, args.Tones),
			st:   args.Session.ToolCard(id.key),
			code: ctrl.mono(kit.FontCaption), tiny: ctrl.mono(kit.FontMicro),
			high: max(16, size*1.45+2),
		}.draw()
	})
}

// mono is the look of code of a size.
func (ctrl *Controller) mono(size float32) s.Attr {
	return s.Of(s.Font(ctrl.host.MonoFontFamily()), s.FontSize(ctrl.host.ScaledCardMonoFont(size)))
}

func (c card) draw() {
	p, dark := c.P, kit.IsDark()
	ground, edge := c.Tones.CardBg, c.Tones.CardBorder
	if c.shell {
		ground, edge = p.Text.Alpha(kit.MapBoolFloat(dark, .028, .016)), p.Text.Alpha(kit.MapBoolFloat(dark, .11, .08))
	}
	c.box = ui.Column().Key("tool-card-"+c.key).Style(s.Radius(12), s.MinHeight(30), s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.Clip),
		s.Background(ground), s.BorderWidth(.5), s.BorderColor(edge))
	if !dark {
		c.box.Style(s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(15, 18, 30, .032)}))
	}
	c.over, c.at = kit.Over(c.box), kit.Progress(c.full)
	c.box.Children(func() { live.From(c.steady, c.content) })
}

// full reports whether the user opened the card.
func (c card) full() bool { return c.Session.IsToolFullExpanded(c.key, c.id) }

// opened reports whether it shows all there is, as it does until it is closed again.
func (c card) opened() bool { return live.Of(c.full)() || c.at.Get() > .005 }

// steady is the step without what its command printed, which the lines of the card
// follow by themselves while it still runs.
func (c card) steady() Item {
	item := c.Item()
	if c.shell && strings.TrimRight(item.Output, "\r\n") != "" {
		item.Output = "…"
	}
	return item
}

func (c card) content(item Item) {
	c.outcome(item)
	var prep CardPrep
	if !answeredSecret(item) {
		prep = c.prepare(item)
	}
	if prep.RenderHeader != nil {
		prep.RenderHeader()
	}
	switch {
	case prep.RenderBody != nil:
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			c.body(prep, prep.RenderHeader == nil && strings.TrimSpace(item.ApprovalOutcome) == "")
			c.corner(prep)
		})
	case item.DetailTruncated:
		c.pulling("tool-empty-", s.Of(s.Padding(6, 10)))
	}
	if item.Completed && !item.failed() && len(item.Media) == 0 && (item.Kind == "command" || item.Kind == "mcp_tool") {
		c.outputMedia()
	}
	if item.DetailTruncated && prep.RenderBody != nil {
		c.rule()
		c.pulling("tool-foot-", s.Of(s.Padding(3, 10), s.Background(c.ct.FooterBg)))
	}
	if prep.HasMore {
		c.footer(prep, item)
	}
	if prep.RenderBody == nil {
		c.corner(prep)
	}
}

// answeredSecret reports whether a step is of a secret the user typed, which the
// card does not repeat.
func answeredSecret(item Item) bool {
	return item.ApprovalOutcome == "answered" && (item.Kind == "user_input" || item.Kind == "userInput" ||
		strings.Contains(strings.ToLower(item.Query), `"issecret":true`))
}

// pulling says that more of the output is on its way.
func (c card) pulling(key string, look s.Attr) {
	ui.Box().Style(look, s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		c.Session.RenderItemPullStatus(PullStatusArgs{P: c.P, Tones: c.Tones, Tx: c.Tx, SessionID: c.ctrl.host.BlockSessionID(c.BlockID), Key: key + c.key})
	})
}

func (c card) prepare(item Item) CardPrep {
	if c.Image != nil {
		return c.picture(item)
	}
	switch item.Kind {
	case "command":
		switch kind, act := ClassifyCommandCard(item); kind {
		case "search":
			return c.search(item, act)
		case "read":
			return c.read(item, act)
		case "list_files":
			return c.listing(item, act)
		default:
			return c.command(item)
		}
	case "file_change":
		return c.changes(item)
	case "mcp_tool":
		return c.mcp(item)
	case "web_search":
		return c.webSearch(item)
	case "image_view":
		return CardPrep{}
	case "plan":
		return c.plan(item)
	case "collab":
		return c.collab(item)
	}
	md := c.markdown()
	args := TraceStepCardArgs{MarkdownOptsArgs: c.markdownArgs(), CardMdOpts: md, Item: item}
	if prep, ok := c.ctrl.host.PrepareTraceStepCard(args); ok {
		return prep
	}
	return GenericCard(c.Tones, md, item)
}

func (c card) markdownArgs() MarkdownOptsArgs {
	return MarkdownOptsArgs{P: c.P, Tones: c.Tones, CardPalette: c.ct, Tx: c.Tx, BlockID: c.BlockID, ProjectRoot: c.ProjectRoot}
}

func (c card) markdown() *markdown.Options { return c.ctrl.host.CardMarkdownOptions(c.markdownArgs()) }

// body draws the short body, or all of it in a view that scrolls once the card is
// opened, and grows from one to the other. A body that is alone in the card stands
// in its middle.
func (c card) body(prep CardPrep, alone bool) {
	clip := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true))
	if alone && !prep.HasMore {
		clip.Style(s.MinHeight(30), s.Justify(s.Center))
	}
	if prep.ScrollAlways {
		clip.Children(func() { c.scroller(prep) })
		return
	}
	high := ui.NewSignal[float32](0)
	clip.Style(s.Dynamic(func() s.Attr {
		at, low, high := c.at.Get(), c.st.low.Get(), high.Get()
		switch {
		case !c.opened() || at >= .999 || low <= 0 || high > 0 && high <= low:
			return s.Of()
		case high <= 0:
			return s.Of(s.Overflow(s.ClipY), s.Height(low))
		default:
			return s.Of(s.Overflow(s.ClipY), s.Height(low+(high-low)*at))
		}
	})).Children(func() {
		live.Show(c.opened, func() {
			ui.Watch(c.scroller(prep).Size().Get, func(size, _ ui.Size) { high.Set(size.Height) })
		}, func() {
			low := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() { prep.RenderBody(false) })
			ui.Watch(low.Size().Get, func(size, _ ui.Size) { c.st.low.Set(size.Height) })
		})
	})
}

func (c card) scroller(prep CardPrep) ui.Element {
	tallest := ScrollMaxHeight
	if c.shell {
		tallest = shellMaxHeight
	}
	// Its edges do not fade: a mask would have everything round in it drawn by the
	// processor for every frame.
	return ui.ScrollView().Key("tool-body-scroll-"+c.key).TrackScroll(&c.st.scroll).
		ScrollbarAxes(false, true).KeepScrollbars(true).ScrollbarInsets(s.Pad(4, 1, 4, 0)).
		ScrollbarStyle(ui.ScrollbarStyle{
			TrackWidth: 9, ThumbWidth: 4, Radius: 2, MinLength: 24,
			Thumb: c.Tones.Tertiary.Alpha(.46), Hover: c.Tones.Secondary.Alpha(.72), Active: c.Tones.Secondary.Alpha(.92),
		}).
		Style(s.Width(s.Fill), s.NoShrink(true), s.MaxHeight(tallest)).
		Children(func() { prep.RenderBody(true) })
}

// footer is the button that opens and closes the card.
func (c card) footer(prep CardPrep, item Item) {
	c.rule()
	label := live.Of(func() string {
		switch {
		case c.full():
			return c.Tx.AgentToolShowLess()
		case prep.HiddenLines > 0:
			return c.Tx.AgentToolShowMoreLines(prep.HiddenLines)
		default:
			return c.Tx.AgentToolShowMore()
		}
	})
	btn := ui.ButtonBase().Key("tool-more-btn-"+c.key).Label(label).Style(s.Height(kit.WorkspaceControlSize(26)), s.Width(s.Fill), s.PaddingX(10), s.Gap(5),
		s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0), s.Background(c.ct.FooterBg), kit.Hovered(s.Background(c.P.Hover)), s.Pressed(s.Background(c.P.Pressed)))
	kit.ApplyHoverColorTransition(btn)
	btn.Children(func() {
		kit.SwappingIcon(c.full,
			func() { kit.AgentMoreChevDn.StandardView(c.Tones.Secondary) },
			func() { kit.AgentMoreChevUp.StandardView(c.Tones.Secondary) })
		kit.ApplyContentMorphTransition(ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(c.Tones.Secondary),
			s.FontFeatures("tnum"), s.SingleLine(true), s.MinWidth(0)))
	})
	btn.OnClick(func() {
		opens := !c.full()
		c.ctrl.host.HoldCard(c.BlockID)
		c.Session.SetToolFullExpanded(c.key, c.id, opens)
		c.st.Rest()
		if sess := c.ctrl.host.BlockSessionID(c.BlockID); opens && item.DetailTruncated && sess != "" {
			c.Session.PullItemDetail(sess, item.TurnID, item.ID)
		}
	})
}

// ToolItemHasDetailsBelow reports whether a card says more than how its approval
// went.
func ToolItemHasDetailsBelow(item Item) bool {
	if answeredSecret(item) {
		return false
	}
	switch item.Kind {
	case "file_change":
		return len(item.Changes) > 0
	case "mcp_tool", "web_search", "plan", "collab":
		return true
	case "image_view":
		return strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != ""
	default:
		return strings.TrimSpace(item.Command) != "" || strings.TrimSpace(item.Output) != "" || strings.TrimSpace(item.Text) != ""
	}
}

// RanByItself reports an action Kong let a Bot run, which reads like one
// nobody had to approve.
func RanByItself(outcome, attribution string) bool {
	return attribution == agentproto.HandledByKong && strings.HasPrefix(outcome, "accepted")
}

// outcome says how the approval of the step went, and who gave it.
func (c card) outcome(item Item) {
	outcome := strings.TrimSpace(item.ApprovalOutcome)
	if outcome == "" || RanByItself(outcome, item.HandlerAttribution) {
		return
	}
	p, tx := c.P, c.Tx
	type look struct {
		icon                 kit.IconRef
		mark                 s.Color
		label                string
		ground, edge, letter s.Color
	}
	accepted := func(label string) look {
		return look{kit.StatusDoneIcon, p.Success, label, p.SuccessContainer, p.Success.Alpha(.28), p.SuccessOnContainer}
	}
	var is look
	switch outcome {
	case "accepted":
		is = accepted(tx.AgentReqOutcomeAccepted())
	case "acceptedForSession":
		is = accepted(tx.AgentReqOutcomeAcceptedSession())
	case "acceptedWithRule":
		is = accepted(tx.AgentReqOutcomeAcceptedRule())
	case "declined":
		is = look{kit.StatusBlockedIcon, p.Warning, tx.AgentReqOutcomeDeclined(), p.WarningContainer, p.Warning.Alpha(.30), p.WarningOnContainer}
	case "cancelled":
		is = look{kit.CloseIcon, c.Tones.Secondary, tx.AgentReqOutcomeCancelled(), c.ct.BadgeBg, c.ct.BadgeBorder, c.Tones.Secondary}
	case "answered":
		is = look{kit.StatusDoneIcon, p.Accent, tx.AgentReqOutcomeAnswered(), p.AccentContainer, p.Accent.Alpha(.28), p.AccentOnContainer}
	default:
		is = look{kit.InfoIcon, c.Tones.Secondary, outcome, c.ct.BadgeBg, c.ct.BadgeBorder, c.Tones.Secondary}
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(6), s.Background(c.ct.SubHeaderBg), s.MinWidth(0)).Children(func() {
		is.icon.StandardView(is.mark)
		kit.RenderToolCardBadge(is.ground, is.edge, is.letter, is.label, false)
		switch item.HandlerAttribution {
		case "dispatcher":
			kit.RenderToolCardBadge(p.InfoContainer, p.Info.Alpha(.26), p.InfoOnContainer, tx.AgentReqAttrByDispatcher(), false)
		case "user":
			kit.RenderToolCardBadge(c.ct.BadgeBg, c.ct.BadgeBorder, c.Tones.Secondary, tx.AgentReqAttrByUser(), false)
		}
	})
	if ToolItemHasDetailsBelow(item) {
		c.rule()
	}
}

// ClassifyCommandCard says what a command did ("search", "read", "list_files", or
// "command") and with what.
func ClassifyCommandCard(item Item) (string, *agentproto.CommandActionMeta) {
	kind := agentproto.CommandStepKind(item.Actions)
	if kind == "command" {
		return kind, nil
	}
	return kind, &item.Actions[0]
}
