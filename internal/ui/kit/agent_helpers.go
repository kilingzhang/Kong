package kit

import (
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
)

const AgentSidebarPreviewControlHeight = 26

// ProjectMonogramOpts configures a project badge monogram tile.
type ProjectMonogramOpts struct {
	Dark     bool
	P        Palette
	Name     string
	Size     float32
	Radius   float32
	ErrState bool
}

// SidebarSessionColors holds status badge colors for session rows and timelines.
type SidebarSessionColors struct {
	Completed         ui.Color
	Failed            ui.Color
	Running           ui.Color
	Pending           ui.Color
	PendingBackground ui.Color
	AwaitingInput     ui.Color
	PlanReady         ui.Color
}

// ProjectDisplayName returns the localized user-facing label for proj.
func ProjectDisplayName(tx locales.Messages, proj agentproto.Project) string {
	if proj.IsCreation() {
		return tx.CreationSessionTitle()
	}
	if name := strings.TrimSpace(proj.Name); name != "" {
		return name
	}
	if proj.RootPath != "" {
		return RemotePathBase(proj.RootPath)
	}
	return tx.AgentProjectFolder()
}

// ProjectMonogram extracts a compact 1–2 character monogram from a project name.
func ProjectMonogram(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "•"
	}
	parts := strings.FieldsFunc(clean, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || unicode.IsSpace(r)
	})
	if len(parts) >= 2 {
		r1, _ := utf8.DecodeRuneInString(parts[0])
		r2, _ := utf8.DecodeRuneInString(parts[1])
		if r1 != utf8.RuneError && r2 != utf8.RuneError && r1 < 0x80 && r2 < 0x80 {
			return strings.ToUpper(string(r1) + string(r2))
		}
	}
	runes := []rune(clean)
	if runes[0] >= 0x80 {
		return string(runes[0])
	}
	if len(runes) == 1 {
		return strings.ToUpper(string(runes[0]))
	}
	for _, r := range runes[1:] {
		if (r >= 'A' && r <= 'Z') || unicode.IsDigit(r) {
			return strings.ToUpper(string([]rune{runes[0], r}))
		}
	}
	if runes[1] < 0x80 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[0]))
}

// ProjectBadgeColors derives deterministic badge background and foreground colors from name.
func ProjectBadgeColors(dark bool, p Palette, name string) (bg, fg ui.Color) {
	def := Colors(dark)
	if p.Canvas.A == 0 {
		p = def
	}
	pick := func(v, fb ui.Color) ui.Color {
		if v.A == 0 {
			return fb
		}
		return v
	}
	_, secondary, tertiary := PixelAccents(dark, p)
	seeds := [6]ui.Color{
		pick(p.Success, def.Success),
		pick(p.Info, def.Info),
		secondary,
		pick(p.Accent, def.Accent),
		pick(p.Warning, def.Warning),
		tertiary,
	}
	key := strings.ToLower(strings.TrimSpace(name))
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	seed := seeds[int(h%uint32(len(seeds)))]
	if dark {
		bg = p.Canvas.Mix(seed, 0.20)
		fg = seed.Mix(ui.Hex("#ffffff"), 0.28)
	} else {
		bg = p.Canvas.Mix(seed, 0.14)
		fg = seed.Mix(pick(p.Text, def.Text), 0.14)
	}
	bg.A = 255
	fg.A = 255
	return bg, fg
}

// RenderProjectMonogram renders a project badge square with its deterministic monogram.
func RenderProjectMonogram(c *ui.Context, opts ProjectMonogramOpts) {
	dark, p, name, size, radius, errState := opts.Dark, opts.P, opts.Name, opts.Size, opts.Radius, opts.ErrState
	bg, fg := ProjectBadgeColors(dark, p, name)
	if errState {
		bg = p.DangerContainer
		fg = p.Danger
	}
	ui.Box(c).Size(size, size).Radius(radius).Center().Shrink(0).Background(bg).Children(func() {
		ui.Text(c, ProjectMonogram(name)).FontSize(monogramLetters(size)).FontWeight(WeightStrong).TextColor(fg).SingleLine()
	})
}

// monogramLetters is the size of a badge's one or two letters.
func monogramLetters(badge float32) float32 { return 3.4 + badge*.3 }

// RenderMutedProjectMonogram renders a subtle monochrome monogram badge for inactive compact rows.
func RenderMutedProjectMonogram(c *ui.Context, p Palette, name string, size, radius float32) {
	bg := p.Text.Alpha(0.06)
	fg := p.Text.Alpha(0.42)
	ui.Box(c).Size(size, size).Radius(radius).Center().Shrink(0).Background(bg).Children(func() {
		ui.Text(c, ProjectMonogram(name)).FontSize(monogramLetters(size)).FontWeight(WeightStrong).TextColor(fg).SingleLine()
	})
}

// FormatSidebarDuration formats an elapsed turn or stall duration for sidebar badges and banners.
func FormatSidebarDuration(tx locales.Messages, elapsed time.Duration) string {
	sec := int(elapsed.Seconds())
	if sec < 0 {
		sec = 0
	}
	if sec < 60 {
		return tx.SidebarDurationSeconds(strconv.Itoa(sec))
	}
	mins := sec / 60
	if mins < 60 {
		return tx.SidebarDurationMinutes(strconv.Itoa(mins))
	}
	hours := mins / 60
	return tx.SidebarDurationHoursMinutes(strconv.Itoa(hours), strconv.Itoa(mins%60))
}

// SidebarChromeIconTone returns the icon foreground tint for chrome buttons.
func SidebarChromeIconTone(material int, t *ui.Theme, p Palette, active bool) ui.Color {
	if active {
		return p.Text
	}
	if material == 0 {
		return p.Text.Alpha(ChromeMuted(t.Dark))
	}
	return p.Muted
}

// SidebarSessionStatusColors returns light/dark status hues for session rows and trace banners.
func SidebarSessionStatusColors(dark bool) SidebarSessionColors {
	if dark {
		return SidebarSessionColors{
			Completed:         ui.Hex("#34d399"),
			Failed:            ui.Hex("#f87171"),
			Running:           ui.Hex("#60a5fa"),
			Pending:           ui.Hex("#fbbf24"),
			PendingBackground: ui.Hex("#35270f"),
			AwaitingInput:     ui.Hex("#a5b4fc"),
			PlanReady:         ui.Hex("#c4b5fd"),
		}
	}
	return SidebarSessionColors{
		Completed:         ui.Hex("#15803d"),
		Failed:            ui.Hex("#b82835"),
		Running:           ui.Hex("#1d5ebd"),
		Pending:           ui.Hex("#8a560d"),
		PendingBackground: ui.Hex("#fff1ce"),
		AwaitingInput:     ui.Hex("#4f46e5"),
		PlanReady:         ui.Hex("#7c3aed"),
	}
}

// SidebarStatusSpritePalette wraps a status color as a pixel-sprite palette.
func SidebarStatusSpritePalette(color ui.Color) Palette {
	return Palette{Accent: color, PixelSecondary: color, PixelTertiary: color}
}

// RenderAgentTraceChevron renders the small disclosure chevron used on trace headers.
func RenderAgentTraceChevron(c *ui.Context, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(11, UIIconSize).Center().Shrink(0).Scale(0.70, 0.70)
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		AgentTraceChevronRight.StandardView(c, color)
	})
}

// RenderAgentTraceCompactChevron renders a vertically compact disclosure chevron
// for step chips and dense timeline headers without bloating row height.
func RenderAgentTraceCompactChevron(c *ui.Context, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(10, 12).Center().Shrink(0).Scale(0.68, 0.68)
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		AgentTraceChevronRight.StandardView(c, color)
	})
}

// RenderAgentTraceExternalArrow renders the subtle diagonal arrow used on rows that open a child session.
func RenderAgentTraceExternalArrow(c *ui.Context, color ui.Color) {
	ui.Box(c).Size(10, 13).Center().Shrink(0).Scale(0.76, 0.76).Children(func() {
		AgentTraceExternalIcon.StandardView(c, color)
	})
}

// AgentTraceLabelColor returns the primary label color for trace headers.
func AgentTraceLabelColor(dark bool, p Palette, active bool) ui.Color {
	if active {
		return p.Text.Alpha(0.84)
	}
	if dark {
		return p.Text.Alpha(0.54)
	}
	return p.Text.Alpha(0.52)
}

// AgentTraceMetaColor returns the secondary metadata color for trace headers.
func AgentTraceMetaColor(dark bool, p Palette, active bool) ui.Color {
	if active {
		return p.Text.Alpha(0.68)
	}
	if dark {
		return p.Text.Alpha(0.46)
	}
	return p.Text.Alpha(0.44)
}

// KeepPreviewControlInView hides off-screen controls inside sidebar hover previews from input and accessibility.
func KeepPreviewControlInView(el ui.Element, sidebarPreview bool) {
	if sidebarPreview && !el.InView() {
		el.IgnoreInput(true).AccessHidden(true)
	}
}

// SessionHasActiveWork reports whether sess is actively executing or waiting on background work.
func SessionHasActiveWork(sess agentproto.Session) bool {
	return agentproto.SessionHasActiveWork(sess)
}

// AgentSessionServerID returns the computer that keeps sess. The one of its
// project counts when the ID of the session names none.
func AgentSessionServerID(sess agentproto.Session) string {
	sid, _ := SplitServerEntityID(sess.ID)
	if sid == LocalServerID && sess.ProjectHost == "" {
		sid, _ = SplitServerEntityID(sess.ProjectID)
	}
	return sid
}

// SessionFilesServerID returns the computer with the folder sess works in: its
// files, changes, terminals and ports are there.
func SessionFilesServerID(sess agentproto.Session) string {
	if sess.ProjectHost != "" {
		sid, _ := SplitServerEntityID(sess.ProjectID)
		return sid
	}
	return AgentSessionServerID(sess)
}

// SessionHasActiveTurnStall reports whether sess has an active stalled turn without stalled background tasks.
func SessionHasActiveTurnStall(sess agentproto.Session) bool {
	return agentproto.SessionHasActiveTurnStall(sess)
}

// SessionHasPendingApproval reports whether sess has at least one pending approval request.
func SessionHasPendingApproval(sess agentproto.Session, effectivePending, effectiveApprovals int) bool {
	return effectiveApprovals > 0 || sess.PendingApprovalCount > 0 ||
		(effectivePending > 0 && (sess.TopPending == nil || !agentproto.PendingSummaryIsUserInput(sess.TopPending)))
}

// SessionHasPendingUserInput reports whether sess has open pending requests and all of them wait on user input.
func SessionHasPendingUserInput(sess agentproto.Session, effectivePending, effectiveApprovals int) bool {
	return effectivePending > 0 && !SessionHasPendingApproval(sess, effectivePending, effectiveApprovals)
}

// SessionHasPlanReady reports whether an idle unread session finished its latest turn with a proposed plan ready.
func SessionHasPlanReady(sess agentproto.Session) bool {
	return !SessionHasActiveWork(sess) && sess.HasUnread && sess.Status != "error" &&
		sess.Triage != nil && sess.Triage.PlanReady
}

// SessionCheckoutDisplay describes a session's active Git branch or isolated worktree label.
type SessionCheckoutDisplay struct {
	Label        string
	IsWorktree   bool
	WorktreePath string
}

// RemotePathBase returns the final path segment of raw, splitting on both '/' and '\\'
// so remote Windows/Linux worktree paths format cleanly on Darwin/iOS clients.
func RemotePathBase(raw string) string {
	clean := strings.TrimSpace(raw)
	clean = strings.TrimRight(clean, "/\\")
	if clean == "" {
		return ""
	}
	if idx := strings.LastIndexAny(clean, "/\\"); idx >= 0 {
		clean = clean[idx+1:]
	}
	if clean == "" || clean == "." {
		return ""
	}
	return clean
}

// ResolveSessionCheckoutDisplay resolves the concise branch or worktree label for sess.
// Worktree sessions prefer sess.Branch (avoiding hash-suffixed directory noise) and fall
// back to the worktree folder basename; direct sessions use sess.Branch or projectBranch.
func ResolveSessionCheckoutDisplay(sess agentproto.Session, projectBranch string) SessionCheckoutDisplay {
	wt := strings.TrimSpace(sess.WorktreePath)
	br := strings.TrimSpace(sess.Branch)
	if wt != "" {
		lbl := br
		if lbl == "" {
			lbl = RemotePathBase(wt)
		}
		return SessionCheckoutDisplay{
			Label:        lbl,
			IsWorktree:   true,
			WorktreePath: wt,
		}
	}
	if br != "" {
		return SessionCheckoutDisplay{Label: br}
	}
	return SessionCheckoutDisplay{Label: strings.TrimSpace(projectBranch)}
}

// SessionCheckoutTooltip returns a localized tooltip describing disp. Lists
// ask for it for every row each frame, as it is also the tag's accessible
// description, so recent tooltips are kept rather than formatted again.
func SessionCheckoutTooltip(tx locales.Messages, disp SessionCheckoutDisplay) string {
	key := checkoutTooltipKey{tx, disp}
	checkoutTooltips.Lock()
	tip, ok := checkoutTooltips.m[key]
	checkoutTooltips.Unlock()
	if ok {
		return tip
	}
	tip = formatSessionCheckoutTooltip(tx, disp)
	checkoutTooltips.Lock()
	if checkoutTooltips.m == nil || len(checkoutTooltips.m) >= maxCheckoutTooltips {
		checkoutTooltips.m = make(map[checkoutTooltipKey]string, 64)
	}
	checkoutTooltips.m[key] = tip
	checkoutTooltips.Unlock()
	return tip
}

type checkoutTooltipKey struct {
	tx   locales.Messages
	disp SessionCheckoutDisplay
}

// maxCheckoutTooltips bounds the kept tooltips well above the branches a list
// shows; the cache starts over when full.
const maxCheckoutTooltips = 512

var checkoutTooltips struct {
	sync.Mutex
	m map[checkoutTooltipKey]string
}

func formatSessionCheckoutTooltip(tx locales.Messages, disp SessionCheckoutDisplay) string {
	if disp.IsWorktree {
		if disp.WorktreePath != "" {
			return tx.WtModeLockedTooltipFmt(disp.WorktreePath)
		}
		if disp.Label != "" {
			return tx.WtModeExistingFmt(disp.Label)
		}
		return tx.WtBadgeWorktree()
	}
	if disp.Label != "" {
		return tx.AgentGitBranchTooltip(disp.Label)
	}
	return ""
}

// SessionCheckoutTagOpts configures rendering a session's Git branch or worktree tag.
type SessionCheckoutTagOpts struct {
	Dark           bool
	Palette        Palette
	Display        SessionCheckoutDisplay
	FontSize       float32
	IconSize       float32
	PillHeight     float32
	LabelColor     ui.Color
	IconColor      ui.Color
	Shrink         float32
	TextTranslateY float32
	IconTranslateY float32
	Tooltip        string
}

// RenderSessionCheckoutTag renders a compact branch indicator or worktree ("wt") badge + label.
func RenderSessionCheckoutTag(c *ui.Context, opts SessionCheckoutTagOpts) {
	disp := opts.Display
	if !disp.IsWorktree && disp.Label == "" {
		return
	}
	fontSize := opts.FontSize
	if fontSize <= 0 {
		fontSize = FontLabel
	}
	iconSize := opts.IconSize
	if iconSize <= 0 {
		iconSize = max(10, fontSize-1)
	}
	labelColor := opts.LabelColor
	if labelColor.A == 0 {
		labelColor = opts.Palette.Muted
	}
	iconColor := opts.IconColor
	if iconColor.A == 0 {
		iconColor = labelColor.Alpha(0.85)
	}
	shrink := opts.Shrink
	if shrink <= 0 {
		shrink = 2
	}
	rowGap := float32(3)
	if disp.IsWorktree {
		rowGap = 4
	}
	row := ui.Row(c).Gap(rowGap).AlignItems(ui.Center).Shrink(shrink).MinWidth(0)
	if strings.TrimSpace(opts.Tooltip) != "" {
		row.Tooltip(opts.Tooltip)
	}
	row.Children(func() {
		if disp.IsWorktree {
			pillH := opts.PillHeight
			if pillH <= 0 {
				pillH = max(14, fontSize+4)
			}
			pillBg := opts.Palette.Accent.Alpha(0.12)
			if opts.Dark {
				pillBg = opts.Palette.Accent.Alpha(0.18)
			}
			pill := ui.Box(c).Height(pillH).Padding(0, 4.5).Radius(4).Center().Shrink(0).Background(pillBg)
			if opts.TextTranslateY != 0 {
				pill.Translate(0, opts.TextTranslateY*0.5)
			}
			pill.Children(func() {
				ui.Text(c, "wt").FontSize(FontMicro).FontWeight(WeightStrong).TextColor(opts.Palette.Accent).SingleLine()
			})
			if disp.Label != "" {
				txt := ui.Text(c, disp.Label).FontSize(fontSize).FontWeight(WeightMedium).TextColor(labelColor).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if opts.TextTranslateY != 0 {
					txt.Translate(0, opts.TextTranslateY)
				}
			}
			return
		}
		ic := GitIcon.DrawView(c, iconSize, iconColor, 0, true).Shrink(0)
		if opts.IconTranslateY != 0 {
			ic.Translate(0, opts.IconTranslateY)
		} else if opts.TextTranslateY != 0 {
			ic.Translate(0, opts.TextTranslateY*0.25)
		}
		txt := ui.Text(c, disp.Label).FontSize(fontSize).FontWeight(WeightRegular).TextColor(labelColor).
			SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if opts.TextTranslateY != 0 {
			txt.Translate(0, opts.TextTranslateY)
		}
	})
}
