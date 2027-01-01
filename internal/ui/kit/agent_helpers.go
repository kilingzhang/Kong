package kit

import (
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	Completed         s.Color
	Failed            s.Color
	Running           s.Color
	Pending           s.Color
	PendingBackground s.Color
	PlanReady         s.Color
}

// What a picker of projects answers instead of the ID of one: PickNewProject
// asks for a folder of this computer to open as a project, and
// PickRemoteProject, followed by its ID, for one of another computer.
const (
	PickNewProject    = "__add_project__"
	PickRemoteProject = "__add_remote_project__:"
)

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
func ProjectBadgeColors(dark bool, p Palette, name string) (bg, fg s.Color) {
	def := Colors(dark)
	if p.Canvas.A == 0 {
		p = def
	}
	pick := func(v, fb s.Color) s.Color {
		if v.A == 0 {
			return fb
		}
		return v
	}
	_, secondary, tertiary := PixelAccents(dark, p)
	seeds := [6]s.Color{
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
		fg = seed.Mix(s.Hex("#ffffff"), 0.28)
	} else {
		bg = p.Canvas.Mix(seed, 0.14)
		fg = seed.Mix(pick(p.Text, def.Text), 0.14)
	}
	bg.A = 255
	fg.A = 255
	return bg, fg
}

// RenderProjectMonogram renders a project badge square with its deterministic monogram.
func RenderProjectMonogram(opts ProjectMonogramOpts) {
	dark, p, name, size, radius, errState := opts.Dark, opts.P, opts.Name, opts.Size, opts.Radius, opts.ErrState
	bg, fg := ProjectBadgeColors(dark, p, name)
	if errState {
		bg = p.DangerContainer
		fg = p.Danger
	}
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(bg)).Children(func() {
		ui.Text(ProjectMonogram(name)).Style(s.FontSize(monogramLetters(size)), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(fg), s.SingleLine(true))
	})
}

// monogramLetters is the size of a badge's one or two letters.
func monogramLetters(badge float32) float32 { return 3.4 + badge*.3 }

// RenderMutedProjectMonogram renders a subtle monochrome monogram badge for inactive compact rows.
func RenderMutedProjectMonogram(p Palette, name string, size, radius float32) {
	bg := p.Text.Alpha(0.06)
	fg := p.Text.Alpha(0.42)
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(bg)).Children(func() {
		ui.Text(ProjectMonogram(name)).Style(s.FontSize(monogramLetters(size)), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(fg), s.SingleLine(true))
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
func SidebarChromeIconTone(material int, t *ui.Theme, p Palette, active bool) s.Color {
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
			Completed:         s.Hex("#34d399"),
			Failed:            s.Hex("#f87171"),
			Running:           s.Hex("#60a5fa"),
			Pending:           s.Hex("#fbbf24"),
			PendingBackground: s.Hex("#35270f"),
			PlanReady:         s.Hex("#c4b5fd"),
		}
	}
	return SidebarSessionColors{
		Completed:         s.Hex("#15803d"),
		Failed:            s.Hex("#b82835"),
		Running:           s.Hex("#1d5ebd"),
		Pending:           s.Hex("#8a560d"),
		PendingBackground: s.Hex("#fff1ce"),
		PlanReady:         s.Hex("#7c3aed"),
	}
}

// SidebarStatusSpritePalette wraps a status color as a pixel-sprite palette.
func SidebarStatusSpritePalette(color s.Color) Palette {
	return Palette{Accent: color, PixelSecondary: color, PixelTertiary: color}
}

// RenderAgentTraceChevron draws the small chevron of a trace's header: it points
// right, and turns down while open, unless nil, holds.
func RenderAgentTraceChevron[V s.ColorValue](open func() bool, color V) {
	turning(chevron(AgentTraceChevronRight, 11, UIIconSize, 0.70, color), open)
}

// RenderAgentTraceCompactChevron is RenderAgentTraceChevron for the chip of a
// step and the headers of a dense timeline, whose rows it makes no higher.
func RenderAgentTraceCompactChevron[V s.ColorValue](open func() bool, color V) {
	turning(chevron(AgentTraceChevronRight, 10, 12, 0.68, color), open)
}

// RenderAgentTraceExternalArrow renders the subtle diagonal arrow used on rows that open a child session.
func RenderAgentTraceExternalArrow[V s.ColorValue](color V) {
	chevron(AgentTraceExternalIcon, 10, 13, 0.76, color)
}

// AgentTraceLabelColor returns the primary label color for trace headers.
func AgentTraceLabelColor(dark bool, p Palette, active bool) s.Color {
	if active {
		return p.Text.Alpha(0.84)
	}
	if dark {
		return p.Text.Alpha(0.54)
	}
	return p.Text.Alpha(0.52)
}

// AgentTraceMetaColor returns the secondary metadata color for trace headers.
func AgentTraceMetaColor(dark bool, p Palette, active bool) s.Color {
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
	if !sidebarPreview {
		return
	}
	in := el.InView(ui.InViewOptions{})
	out := func() bool { return !in.Get() }
	el.IgnoreInput(out).AccessHidden(out)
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
	LabelColor     s.Color
	IconColor      s.Color
	Shrink         float32
	TextTranslateY float32
	IconTranslateY float32
	Tooltip        string
}

// RenderSessionCheckoutTag renders a compact branch indicator or worktree ("wt") badge + label.
func RenderSessionCheckoutTag(opts SessionCheckoutTagOpts) {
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
	row := ui.Row().Style(s.Gap(rowGap), s.Align(s.Center), s.Shrink(shrink), s.MinWidth(0))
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
			pill := ui.Box().Style(s.Height(pillH), s.Padding(0, 4.5), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(pillBg))
			if opts.TextTranslateY != 0 {
				pill.Style(s.Y(opts.TextTranslateY * 0.5))
			}
			pill.Children(func() {
				ui.Text("wt").Style(s.FontSize(FontMicro), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(opts.Palette.Accent), s.SingleLine(true))
			})
			if disp.Label != "" {
				txt := ui.Text(disp.Label).Style(s.FontSize(fontSize), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(labelColor), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				if opts.TextTranslateY != 0 {
					txt.Style(s.Y(opts.TextTranslateY))
				}
			}
			return
		}
		ic := GitIcon.DrawView(iconSize, iconColor, 0, true).Style(s.NoShrink(true))
		if opts.IconTranslateY != 0 {
			ic.Style(s.Y(opts.IconTranslateY))
		} else if opts.TextTranslateY != 0 {
			ic.Style(s.Y(opts.TextTranslateY * 0.25))
		}
		txt := ui.Text(disp.Label).Style(s.FontSize(fontSize), s.FontWeight(s.Weight(WeightRegular)), s.TextColor(labelColor), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		if opts.TextTranslateY != 0 {
			txt.Style(s.Y(opts.TextTranslateY))
		}
	})
}
