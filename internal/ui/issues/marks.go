package issues

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func icon(symbol, svg string) kit.IconRef {
	return kit.IconRef{Symbol: symbol, Weight: sfsymbols.Medium, SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` + svg + `</svg>`))}
}

var (
	backIcon     = icon("chevron.left", `<path d="M10 3.5L5.5 8l4.5 4.5"/>`)
	forwardIcon  = icon("chevron.right", `<path d="M6 3.5L10.5 8 6 12.5"/>`)
	upIcon       = icon("chevron.up", `<path d="M3.5 10L8 5.5l4.5 4.5"/>`)
	downIcon     = icon("chevron.down", `<path d="M3.5 6L8 10.5 12.5 6"/>`)
	moreIcon     = icon("ellipsis", `<path d="M3.5 8h.01M8 8h.01M12.5 8h.01" stroke-width="2"/>`)
	displayIcon  = icon("slider.horizontal.3", `<path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11"/><circle cx="6" cy="4.5" r="1.3"/><circle cx="10.5" cy="8" r="1.3"/><circle cx="5" cy="11.5" r="1.3"/>`)
	listIcon     = icon("list.bullet", `<path d="M6 4h7.5M6 8h7.5M6 12h7.5M2.8 4h.01M2.8 8h.01M2.8 12h.01"/>`)
	boardIcon    = icon("rectangle.split.3x1", `<rect x="1.8" y="3" width="12.4" height="10" rx="1.8"/><path d="M6 3v10M10 3v10"/>`)
	computerIcon = icon("laptopcomputer", `<rect x="3" y="3" width="10" height="7.2" rx="1.2"/><path d="M1.5 12.6h13"/>`)
	crossIcon    = icon("xmark", `<path d="M4 4l8 8M12 4l-8 8"/>`)
	trashIcon    = icon("trash", `<path d="M2.8 4.2h10.4M6 4V2.6h4V4M4 4.2l.6 9.2h6.8l.6-9.2M6.7 6.8v4M9.3 6.8v4"/>`)
	labelIcon    = icon("tag", `<path d="M2.2 7.4V2.9c0-.4.3-.7.7-.7h4.5l6.2 6.2a1 1 0 0 1 0 1.4l-3.8 3.8a1 1 0 0 1-1.4 0z"/><circle cx="5.2" cy="5.2" r=".8"/>`)
	nowIcon      = icon("bolt", `<path d="M9 1.8L3.6 9H8l-1 5.2L12.4 7H8z"/>`)
	editIcon     = icon("pencil", `<path d="M3 13l.7-3L10.8 2.9a1 1 0 0 1 1.4 0l.9.9a1 1 0 0 1 0 1.4L6 12.3z"/>`)
	treeIcon     = icon("folder.badge.gearshape", `<path d="M2 4.2c0-.6.4-1 1-1h3l1.4 1.6H13c.6 0 1 .4 1 1v6c0 .6-.4 1-1 1H3c-.6 0-1-.4-1-1z"/><path d="M5.5 9h5"/>`)
	awayIcon     = icon("wifi.slash", `<path d="M2 2l12 12M8 12.6h.01M5.6 10.2a3.4 3.4 0 0 1 4.2-.4M3.4 7.6a6.6 6.6 0 0 1 2.4-1.5M8.6 5.6a6.6 6.6 0 0 1 4 2"/>`)
)

// mark is a task's: a ring in the pixels of Kong's own sign. How much of it is
// filled says how far the task is through its stages; its color says what is
// happening right now.
type mark struct {
	kind     pixelart.RingKind
	step, of int
}

// markSide is how large a mark is where it stands among words.
const markSide = float32(14)

// stageMarkOf shows a stage among the ones of a project.
func stageMarkOf(stage string, stages []string) mark {
	if stage == "" {
		return mark{kind: pixelart.RingNew}
	}
	if i := slices.Index(stages, stage); i >= 0 {
		return mark{kind: pixelart.RingPart, step: i + 1, of: len(stages)}
	}
	return mark{kind: pixelart.RingOpen}
}

func (m mark) draw(c *ui.Context, size float32, tone ui.Color) ui.Element {
	if m.kind == pixelart.RingPart {
		return kit.RenderRingPart(c, m.step, m.of, size, tone)
	}
	return kit.RenderRingMark(c, m.kind, size, tone)
}

// pen has the app's look for one frame. What draws with it is given the frame's
// context.
type pen struct {
	ctl   *Controller
	th    *ui.Theme
	p     kit.Palette
	tx    locales.Messages
	tones kit.AgentTones
	side  kit.AgentSidebarTones
	surf  kit.AgentSurfaceSpec
	st    kit.SidebarSessionColors
	now   time.Time
	// still leaves out motion.
	still bool
	touch bool
	phone bool
}

func (ctl *Controller) pen(c *ui.Context, th *ui.Theme, p kit.Palette, tx locales.Messages) *pen {
	return &pen{
		ctl: ctl, th: th, p: p, tx: tx, tones: ctl.host.AgentTones(th, p),
		side: kit.AgentSidebarTextTones(th, p), surf: kit.AgentSurfaces(ctl.host.Material(), th, p), st: kit.SidebarSessionStatusColors(th.Dark),
		now: ctl.now(), still: kit.MotionDisabled(ctl.host.Motion(), c), touch: kit.UsesTouchControls(c), phone: kit.IsPhoneWorkspace(c),
	}
}

func (d *pen) text(c *ui.Context, s string, size float32, weight int, col ui.Color) ui.Element {
	return ui.Text(c, s).FontSize(size).FontWeight(weight).TextColor(col)
}

func (d *pen) line(c *ui.Context, s string, size float32, weight int, col ui.Color) ui.Element {
	return d.text(c, s, size, weight, col).SingleLine().Ellipsis("…")
}

// tone is the colour of what a task is doing.
func (d *pen) tone(act string) ui.Color {
	switch act {
	case agentproto.IssueWaiting:
		return d.st.Pending
	case agentproto.IssueWorking:
		return d.st.Running
	case agentproto.IssueBlocked:
		return d.p.Danger
	case agentproto.IssueInReview:
		return d.st.PlanReady
	case agentproto.IssueCompleted:
		return d.p.Success
	}
	return d.p.Text.Alpha(.55)
}

// ring draws a task's mark.
func (d *pen) ring(c *ui.Context, key any, t *task, size float32) {
	m := stageMarkOf(t.Stage, d.ctl.stagesOf(t.Project))
	switch t.act {
	case actGone:
		d.actMark(c, key, actGone)
		return
	case agentproto.IssueCompleted:
		m.kind = pixelart.RingDone
	case agentproto.IssueNotPlanned:
		m.kind = pixelart.RingDropped
	case agentproto.IssueDuplicate:
		m.kind = pixelart.RingSame
	default:
		if t.Stage == "" && t.act != agentproto.IssueNotStarted {
			m.kind = pixelart.RingOpen
		}
	}
	ui.Box(c.Key(key)).Shrink(0).Children(func() { m.draw(c, size, d.tone(t.act)) })
}

// actMark is the small mark of an activity or an ending, as the bands show it.
func (d *pen) actMark(c *ui.Context, key any, act string) {
	p := d.p
	ui.Box(c.Key(key)).Size(16, 16).Center().Shrink(0).Children(func() {
		m := mark{kind: pixelart.RingNew}
		switch act {
		case agentproto.IssueWaiting:
			kit.RenderPixelPendingBeacon(c, markSide, d.st.Pending)
			return
		case agentproto.IssueWorking:
			kit.RenderPixelOrbitSpinner(c, 11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
			return
		case agentproto.IssueInReview:
			kit.WSPullRequestIcon.DrawView(c, 13, d.st.PlanReady, 0, true)
			return
		case actGone:
			trashIcon.DrawView(c, 12, p.Text.Alpha(.5), sfsymbols.Medium, true)
			return
		case agentproto.IssueBlocked:
			m.kind = pixelart.RingBlocked
		case agentproto.IssueStopped:
			m.kind = pixelart.RingStopped
		case agentproto.IssueCompleted:
			m.kind = pixelart.RingDone
		case agentproto.IssueNotPlanned:
			m.kind = pixelart.RingDropped
		case agentproto.IssueDuplicate:
			m.kind = pixelart.RingSame
		}
		m.draw(c, markSide, d.tone(act))
	})
}

// stageMark shows a stage without a task.
func (d *pen) stageMark(c *ui.Context, stage string, stages []string, tone ui.Color) {
	stageMarkOf(stage, stages).draw(c, 16, tone)
}

// bars draw a priority as three bars; Urgent has them all in red.
func (d *pen) bars(c *ui.Context, key any, priority string) {
	p := d.p
	level := len(agentproto.IssuePriorities) - 1 - priorityRank(priority)
	ui.Row(c.Key(key)).Size(14, 12).Gap(2).AlignItems(ui.End).Justify(ui.Center).Shrink(0).Children(func() {
		for i, h := range []float32{5, 8, 11} {
			col := p.Text.Alpha(.22)
			if i < level {
				col = p.Text.Alpha(.72)
			}
			if priority == agentproto.IssuePriorityUrgent {
				col = p.Danger
			}
			ui.Box(c.Key(i)).Size(3, h).Radius(1).Background(col)
		}
	})
}

func (d *pen) monogram(c *ui.Context, name string, size float32) {
	kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: d.th.Dark, P: d.p, Name: name, Size: size, Radius: 3.5})
}

func (d *pen) engine(c *ui.Context, key any, engine string, size float32) {
	ui.Box(c.Key(key)).Size(size+2, size+2).Center().Shrink(0).Children(func() {
		kit.EngineBrandIcon(engine).DrawView(c, size, kit.EngineBrandColor(engine, d.th.Dark, d.side.Meta, true, false), 0, false)
	})
}

// agents draws the marks of the agents that work on a task, three at most.
func (d *pen) agents(c *ui.Context, key any, engines []string, w float32) {
	row := ui.Row(c.Key(key)).Gap(1).AlignItems(ui.Center).Justify(ui.End).Shrink(0)
	if w > 0 {
		row.Width(w)
	}
	row.Children(func() {
		for i, e := range engines[:min(3, len(engines))] {
			d.engine(c, i, e, 13)
		}
	})
}

func (d *pen) checkbox(c *ui.Context, key any, on bool) {
	p := d.p
	b := ui.Box(c.Key(key)).Size(15, 15).Radius(4.5).Center().Shrink(0)
	if on {
		b.Background(p.Accent).Children(func() { kit.CheckIcon.DrawView(c, 9, p.AccentOnSolid, sfsymbols.Bold, false) })
		return
	}
	b.Border(1.2, p.BorderStrong)
}

// pill is a small rounded tag with a thin line around it.
func (d *pen) pill(c *ui.Context, key any, body func()) ui.Element {
	return ui.Row(c.Key(key)).Height(22).Padding(0, 8).Radius(11).Gap(5).AlignItems(ui.Center).Shrink(0).
		Border(.5, d.p.Text.Alpha(.16)).Children(body)
}

// iconButton is a small button with an icon alone, named by label.
func (d *pen) iconButton(c *ui.Context, key any, ic kit.IconRef, size, glyph float32, label string, tone ui.Color) ui.Element {
	return kit.PageIconButton(c, key, d.p, kit.PageIcon{Icon: ic, Size: size, Glyph: glyph, Tone: tone}, label)
}

// reach is the size of something to press, larger for a finger.
func (d *pen) reach(size float32) float32 {
	if d.touch {
		return max(size, 34)
	}
	return size
}

// rule is a thin line across.
func (d *pen) rule(c *ui.Context, key any) {
	ui.Box(c.Key(key)).FillWidth().Height(0.5).Background(d.p.Text.Alpha(.08)).Shrink(0)
}
