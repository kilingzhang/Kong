package remotedesktop

import (
	"bytes"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"hash/fnv"
	"image/png"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// remoteDesktopAppIconBitmap lazily decodes and caches macOS app icon PNG bytes.
func (r *Controller) remoteDesktopAppIconBitmap(st *remoteDesktopState, key string, raw []byte) *ui.Bitmap {
	key = strings.ToLower(strings.TrimSpace(key))
	if len(raw) == 0 || key == "" {
		return nil
	}
	if st.appLib.appIconCache == nil {
		st.appLib.appIconCache = map[string]*ui.Bitmap{}
	}
	if bmp, ok := st.appLib.appIconCache[key]; ok {
		return bmp
	}
	if r != nil && r.host != nil && st.gen != 0 && mygo.App.IsReady() {
		if st.appLib.appIconPending == nil {
			st.appLib.appIconPending = map[string]struct{}{}
		}
		if _, pending := st.appLib.appIconPending[key]; !pending {
			st.appLib.appIconPending[key] = struct{}{}
			gen := st.gen
			rawCopy := raw
			go func() {
				var bmp *ui.Bitmap
				if img, err := png.Decode(bytes.NewReader(rawCopy)); err == nil {
					bmp = ui.NewBitmap(img)
				}
				r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					delete(cur.appLib.appIconPending, key)
					if cur.appLib.appIconCache == nil {
						cur.appLib.appIconCache = map[string]*ui.Bitmap{}
					}
					cur.appLib.appIconCache[key] = bmp
				})
			}()
		}
		return nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		st.appLib.appIconCache[key] = nil
		return nil
	}
	bmp := ui.NewBitmap(img)
	st.appLib.appIconCache[key] = bmp
	return bmp
}

func rdMonogramColor(sp rdAppModePalette, name string) ui.Color {
	if len(sp.monogramTheme) == 0 {
		return sp.tint
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(name))))
	return sp.monogramTheme[int(h.Sum32())%len(sp.monogramTheme)]
}

func snugFirstGlyph(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return "?"
	}
	r, _ := utf8.DecodeRuneInString(s)
	return strings.ToUpper(string(r))
}

func renderSnugAppIcon(c *ui.Context, sp rdAppModePalette, name string, bmp *ui.Bitmap, size float32) {
	if bmp != nil {
		// Real macOS app icons already carry native squircle shape and alpha shadow.
		ui.Box(c).Size(size, size).Shrink(0).Center().Children(func() {
			ui.Image(c, bmp).Fill().Fit(ui.Contain)
		})
		return
	}
	radius := size * 0.225
	bg := rdMonogramColor(sp, name)
	ui.Box(c).Size(size, size).Radius(radius).Shrink(0).Center().
		Background(bg).Border(0.5, sp.sep).Children(func() {
		ui.Text(c, snugFirstGlyph(name)).FontSize(size * 0.45).FontWeight(kit.WeightStrong).TextColor(sp.tintOnSolid).SingleLine()
	})
}

type rdRunningAppGroup struct {
	key       string
	appName   string
	bundleID  string
	path      string
	pid       int
	searchKey string
	iconPNG   []byte
	windows   []kongproto.RemoteHostWindow
}

// rdCanQuitApp matches Snug AppList.canQuit: Finder has no Quit action on macOS
// (terminating it removes desktop icons), while Kong.app remains controllable.
func rdCanQuitApp(bundleID string) bool {
	return !strings.EqualFold(strings.TrimSpace(bundleID), "com.apple.finder")
}

func rdNormalizeSearch(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range strings.ToLower(text) {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rdAppSearchScore mirrors Snug SearchKeys.score: prefix match = 2, substring = 1, none = 0.
func rdAppSearchScore(normQuery string, fields ...string) int {
	if normQuery == "" {
		return 1
	}
	best := 0
	for _, f := range fields {
		if f == "" {
			continue
		}
		norm := rdNormalizeSearch(f)
		if strings.HasPrefix(norm, normQuery) {
			return 2
		}
		// Also check whitespace-delimited tokens (e.g. searchKey "备忘录 notes beiwanglu bwl").
		for _, tok := range strings.Fields(strings.ToLower(f)) {
			if strings.HasPrefix(tok, normQuery) {
				return 2
			}
			if best < 1 && strings.Contains(tok, normQuery) {
				best = 1
			}
		}
		if best < 1 && strings.Contains(norm, normQuery) {
			best = 1
		}
	}
	return best
}

func rdKeepWindowOrder(shown []uint32, fresh []kongproto.RemoteHostWindow) []kongproto.RemoteHostWindow {
	if len(shown) == 0 || len(fresh) <= 1 {
		return fresh
	}
	byID := make(map[uint32]kongproto.RemoteHostWindow, len(fresh))
	for _, w := range fresh {
		byID[w.ID] = w
	}
	seen := make(map[uint32]struct{}, len(shown))
	out := make([]kongproto.RemoteHostWindow, 0, len(fresh))
	for _, id := range shown {
		if w, ok := byID[id]; ok {
			out = append(out, w)
			seen[id] = struct{}{}
		}
	}
	for _, w := range fresh {
		if _, ok := seen[w.ID]; !ok {
			out = append(out, w)
		}
	}
	return out
}

func rdKeepAppGroupOrder(shown []string, shownWins map[string][]uint32, fresh []rdRunningAppGroup) []rdRunningAppGroup {
	if len(shown) == 0 {
		return fresh
	}
	byKey := make(map[string]rdRunningAppGroup, len(fresh))
	for _, g := range fresh {
		byKey[g.key] = g
	}
	seen := make(map[string]struct{}, len(shown))
	out := make([]rdRunningAppGroup, 0, len(fresh))
	for _, k := range shown {
		if g, ok := byKey[k]; ok {
			if shownWins != nil {
				g.windows = rdKeepWindowOrder(shownWins[k], g.windows)
			}
			out = append(out, g)
			seen[k] = struct{}{}
		}
	}
	for _, g := range fresh {
		if _, ok := seen[g.key]; !ok {
			out = append(out, g)
		}
	}
	return out
}

// rdIsSystemDaemonWindow filters macOS non-app system UI daemons (widgets,
// wallpaper, input switcher, menu bar, dock) as client-side defense-in-depth
// even when connected to an older Kong Server build.
func rdIsSystemDaemonWindow(w kongproto.RemoteHostWindow) bool {
	bid := strings.ToLower(strings.TrimSpace(w.BundleID))
	switch bid {
	case "com.apple.notificationcenterui",
		"com.apple.windowmanager",
		"com.apple.textinputswitcher",
		"com.apple.controlcenter",
		"com.apple.dock",
		"com.apple.systemuiserver",
		"com.apple.spotlight",
		"com.apple.screencaptureui",
		"com.apple.loginwindow",
		"com.apple.universalcontrol",
		"com.apple.inputmethod.scim",
		"com.apple.inputmethod.tcim",
		"com.apple.pressandhold",
		"app.kong.server":
		return true
	}
	if strings.HasPrefix(bid, "com.apple.wallpaper") || strings.HasPrefix(bid, "com.apple.notificationcenter") {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(w.AppName))
	switch name {
	case "notification center", "windowmanager", "textinputswitcher", "control center",
		"dock", "systemuiserver", "spotlight", "wallpaper", "kong server":
		return true
	}
	return false
}

// rdGroupRunningWindowsOrdered groups running apps and windows preserving host
// front-to-back MRU order (Snug AppList.ordered), includes running apps with 0
// open windows after windowed apps, locks visual order while the library is open
// (Snug AppList.keepingOrder), and scores search queries (prefix before contains).
func rdGroupRunningWindowsOrdered(
	windows []kongproto.RemoteHostWindow,
	apps []kongproto.RemoteHostApp,
	query string,
	shownOrder []string,
	shownWinOrder map[string][]uint32,
	orderLocked bool,
) []rdRunningAppGroup {
	normQ := rdNormalizeSearch(query)
	appByBundle := make(map[string]kongproto.RemoteHostApp, len(apps))
	appByPID := make(map[int]kongproto.RemoteHostApp, len(apps))
	appByName := make(map[string]kongproto.RemoteHostApp, len(apps))
	runningBundles := make(map[string]bool)
	runningPIDs := make(map[int]bool)
	hasRunningApps := false
	for _, ap := range apps {
		if ap.BundleID != "" {
			appByBundle[strings.ToLower(ap.BundleID)] = ap
		}
		if ap.PID > 0 {
			appByPID[ap.PID] = ap
		}
		if ap.Name != "" {
			appByName[strings.ToLower(ap.Name)] = ap
		}
		if ap.Running {
			hasRunningApps = true
			if ap.BundleID != "" {
				runningBundles[strings.ToLower(ap.BundleID)] = true
			}
			if ap.PID > 0 {
				runningPIDs[ap.PID] = true
			}
		}
	}

	byKey := map[string]*rdRunningAppGroup{}
	scoreByKey := map[string]int{}
	var order []string
	for _, w := range windows {
		if w.Width < 80 || w.Height < 60 || rdIsSystemDaemonWindow(w) {
			continue
		}
		if hasRunningApps {
			bidLower := strings.ToLower(strings.TrimSpace(w.BundleID))
			if !((bidLower != "" && runningBundles[bidLower]) || (w.PID > 0 && runningPIDs[w.PID])) {
				continue
			}
		}
		appName := strings.TrimSpace(w.AppName)
		if appName == "" {
			appName = w.BundleID
		}
		if appName == "" {
			continue
		}
		var meta kongproto.RemoteHostApp
		if w.BundleID != "" {
			meta = appByBundle[strings.ToLower(w.BundleID)]
		}
		if len(meta.IconPNG) == 0 && w.PID > 0 {
			if byPID, ok := appByPID[w.PID]; ok {
				meta = byPID
			}
		}
		if len(meta.IconPNG) == 0 && appName != "" {
			if byName, ok := appByName[strings.ToLower(appName)]; ok {
				meta = byName
			}
		}
		sc := rdAppSearchScore(normQ, appName, w.Title, w.BundleID, meta.SearchKey, meta.Name)
		if sc == 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(w.BundleID))
		if key == "" {
			key = fmt.Sprintf("pid:%d", w.PID)
		}
		grp := byKey[key]
		if grp == nil {
			displayName := appName
			if strings.TrimSpace(meta.Name) != "" {
				displayName = strings.TrimSpace(meta.Name)
			}
			grp = &rdRunningAppGroup{
				key:       key,
				appName:   displayName,
				bundleID:  w.BundleID,
				path:      meta.Path,
				pid:       w.PID,
				searchKey: meta.SearchKey,
				iconPNG:   meta.IconPNG,
			}
			byKey[key] = grp
			order = append(order, key)
		} else if len(grp.iconPNG) == 0 && len(meta.IconPNG) > 0 {
			grp.iconPNG = meta.IconPNG
		}
		if sc > scoreByKey[key] {
			scoreByKey[key] = sc
		}
		grp.windows = append(grp.windows, w)
	}

	// Include running apps that currently have 0 open windows (e.g. red close button
	// clicked while the app stays running, matching Snug RunningApp), placed after
	// apps with active windows.
	for _, ap := range apps {
		if !ap.Running {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(ap.BundleID))
		if key == "" && ap.PID > 0 {
			key = fmt.Sprintf("pid:%d", ap.PID)
		}
		if key == "" || byKey[key] != nil {
			continue
		}
		sc := rdAppSearchScore(normQ, ap.Name, ap.BundleID, ap.SearchKey)
		if sc == 0 {
			continue
		}
		byKey[key] = &rdRunningAppGroup{
			key:       key,
			appName:   ap.Name,
			bundleID:  ap.BundleID,
			path:      ap.Path,
			pid:       ap.PID,
			searchKey: ap.SearchKey,
			iconPNG:   ap.IconPNG,
		}
		scoreByKey[key] = sc
		order = append(order, key)
	}

	out := make([]rdRunningAppGroup, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}

	if normQ != "" {
		sort.SliceStable(out, func(i, j int) bool {
			return scoreByKey[out[i].key] > scoreByKey[out[j].key]
		})
		return out
	}
	if orderLocked {
		return rdKeepAppGroupOrder(shownOrder, shownWinOrder, out)
	}
	return out
}

func rdFilterAllApps(apps []kongproto.RemoteHostApp, query string) []kongproto.RemoteHostApp {
	normQ := rdNormalizeSearch(query)
	type scoredApp struct {
		app   kongproto.RemoteHostApp
		score int
	}
	scored := make([]scoredApp, 0, len(apps))
	for _, item := range apps {
		sc := rdAppSearchScore(normQ, item.Name, item.BundleID, item.SearchKey)
		if sc == 0 {
			continue
		}
		scored = append(scored, scoredApp{app: item, score: sc})
	}
	if normQ != "" {
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
	}
	out := make([]kongproto.RemoteHostApp, len(scored))
	for i, s := range scored {
		out[i] = s.app
	}
	return out
}

// rdOrderGroupActiveWindowFirst matches Snug AppCatalog.app(of:): ensures the
// currently placed window always sorts at index 0 inside its AppCard.
func rdOrderGroupActiveWindowFirst(grp rdRunningAppGroup, activeID uint32) rdRunningAppGroup {
	if activeID == 0 || len(grp.windows) <= 1 {
		return grp
	}
	idx := -1
	for i, w := range grp.windows {
		if w.ID == activeID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return grp
	}
	reordered := make([]kongproto.RemoteHostWindow, 0, len(grp.windows))
	reordered = append(reordered, grp.windows[idx])
	for i, w := range grp.windows {
		if i != idx {
			reordered = append(reordered, w)
		}
	}
	grp.windows = reordered
	return grp
}

type rdAppLetterGroup struct {
	Letter string
	Apps   []kongproto.RemoteHostApp
}

// rdAppSortLetter extracts the uppercase ASCII initial (A..Z or #) from the
// leading Mandarin-Pinyin token in SearchKey (falling back to Name), matching
// Snug AppList.grouped.
func rdAppSortLetter(ap kongproto.RemoteHostApp) string {
	src := strings.TrimSpace(ap.SearchKey)
	if fields := strings.Fields(src); len(fields) > 0 {
		src = fields[0]
	}
	if src == "" {
		src = strings.TrimSpace(ap.Name)
	}
	for _, r := range src {
		if r >= 'a' && r <= 'z' {
			return string(r - 'a' + 'A')
		}
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
		return "#"
	}
	return "#"
}

// rdGroupAppsByLetter groups apps alphabetically A..Z with "#" last (Snug AppList.grouped).
func rdGroupAppsByLetter(apps []kongproto.RemoteHostApp) []rdAppLetterGroup {
	buckets := map[string][]kongproto.RemoteHostApp{}
	for _, ap := range apps {
		l := rdAppSortLetter(ap)
		buckets[l] = append(buckets[l], ap)
	}
	letters := make([]string, 0, len(buckets))
	for l := range buckets {
		letters = append(letters, l)
	}
	sort.Slice(letters, func(i, j int) bool {
		if letters[i] == "#" {
			return false
		}
		if letters[j] == "#" {
			return true
		}
		return letters[i] < letters[j]
	})
	out := make([]rdAppLetterGroup, 0, len(letters))
	for _, l := range letters {
		list := buckets[l]
		sort.SliceStable(list, func(i, j int) bool {
			ki := strings.ToLower(strings.TrimSpace(list[i].SearchKey))
			if ki == "" {
				ki = strings.ToLower(list[i].Name)
			}
			kj := strings.ToLower(strings.TrimSpace(list[j].SearchKey))
			if kj == "" {
				kj = strings.ToLower(list[j].Name)
			}
			return ki < kj
		})
		out = append(out, rdAppLetterGroup{Letter: l, Apps: list})
	}
	return out
}

type rdSearchResult struct {
	Apps    []kongproto.RemoteHostApp
	Windows []kongproto.RemoteHostWindow
}

// rdSearchAppsAndWindows matches Snug AppList.search: searches BOTH installed apps
// AND running apps not in standard /Applications directories (e.g. dev builds /
// Downloads apps), plus matching window titles, scoring prefix matches ahead of contains.
func rdSearchAppsAndWindows(query string, installed []kongproto.RemoteHostApp, windows []kongproto.RemoteHostWindow) rdSearchResult {
	normQ := rdNormalizeSearch(query)
	if normQ == "" {
		return rdSearchResult{}
	}
	seenBundles := make(map[string]bool, len(installed))
	seenPIDs := make(map[int]bool, len(installed))
	candidates := make([]kongproto.RemoteHostApp, 0, len(installed)+8)
	runningBundles := make(map[string]bool)
	runningPIDs := make(map[int]bool)
	hasRunningApps := false
	for _, ap := range installed {
		if ap.BundleID != "" {
			seenBundles[strings.ToLower(ap.BundleID)] = true
		}
		if ap.PID > 0 {
			seenPIDs[ap.PID] = true
		}
		if ap.Running {
			hasRunningApps = true
			if ap.BundleID != "" {
				runningBundles[strings.ToLower(ap.BundleID)] = true
			}
			if ap.PID > 0 {
				runningPIDs[ap.PID] = true
			}
		}
		candidates = append(candidates, ap)
	}
	// Include running apps discovered via windows that aren't in installed list.
	for _, w := range windows {
		if w.Width < 80 || w.Height < 60 || rdIsSystemDaemonWindow(w) {
			continue
		}
		bidLower := strings.ToLower(strings.TrimSpace(w.BundleID))
		if hasRunningApps && !((bidLower != "" && runningBundles[bidLower]) || (w.PID > 0 && runningPIDs[w.PID])) {
			continue
		}
		if (bidLower != "" && seenBundles[bidLower]) || (w.PID > 0 && seenPIDs[w.PID]) {
			continue
		}
		name := strings.TrimSpace(w.AppName)
		if name == "" {
			name = w.BundleID
		}
		if name == "" {
			continue
		}
		if bidLower != "" {
			seenBundles[bidLower] = true
		}
		if w.PID > 0 {
			seenPIDs[w.PID] = true
		}
		candidates = append(candidates, kongproto.RemoteHostApp{
			Name:     name,
			BundleID: w.BundleID,
			Running:  true,
			PID:      w.PID,
		})
	}
	apps := rdFilterAllApps(candidates, query)
	var matchedWins []kongproto.RemoteHostWindow
	for _, w := range windows {
		if w.Width < 80 || w.Height < 60 || rdIsSystemDaemonWindow(w) {
			continue
		}
		if hasRunningApps {
			bidLower := strings.ToLower(strings.TrimSpace(w.BundleID))
			if !((bidLower != "" && runningBundles[bidLower]) || (w.PID > 0 && runningPIDs[w.PID])) {
				continue
			}
		}
		if rdAppSearchScore(normQ, w.Title, w.AppName, w.BundleID) > 0 {
			matchedWins = append(matchedWins, w)
		}
	}
	return rdSearchResult{Apps: apps, Windows: matchedWins}
}

func rdWindowCountSummary(tx locales.Messages, count int) string {
	switch count {
	case 0:
		return tx.RemoteDesktopAppNoWindows()
	case 1:
		return tx.RemoteDesktopAppOneWindow()
	default:
		return fmt.Sprintf(tx.RemoteDesktopAppWindowCount(), count)
	}
}

// renderRDAppLibrary renders the Snug-aligned App Library home screen on mobile,
// styled strictly with Kong's active theme palette (DESIGN.md §2.3 & §4).
func (r *Controller) renderRDAppLibrary(c *ui.Context, p kit.Palette, ch rdChromePalette, tx locales.Messages, isMobile bool, closePanel func()) {
	st := r.remoteDesktopState()
	// Ensure apps are fetched automatically once the control client connects
	// and keep the 1.5s live refresh loop active while the App Library is shown.
	if st.client != nil && st.appLib.appRefresh == nil {
		if len(st.appLib.remoteApps) == 0 && !st.appLib.appsLoading {
			r.remoteDesktopRefreshAppLibrarySession(st)
		}
		r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
	}
	sp := rdAppModeColors(p, c.Theme().Dark)
	top, right, bottom, left := c.SafeArea()
	padTop := max(float32(14), top+10)
	if r.isEmbeddedRemoteDesktop() {
		padTop = 12
	}
	padBot := max(float32(18), bottom+12)
	padLeft := max(float32(14), left+12)
	padRight := max(float32(14), right+12)
	viewW, _ := c.Size()
	twoCol := viewW >= 680

	ui.Box(c.Key("rd-app-library-overlay")).Absolute().Fill().
		Background(sp.bg).
		OnClick(func() {}).Children(func() {
		libArgs := rdSnugLibraryArgs{sp: sp, tx: tx, st: st, viewW: viewW, padTop: padTop, padRight: padRight, padBot: padBot, padLeft: padLeft, closePanel: closePanel}
		if twoCol {
			r.renderSnugLandscapeLibrary(c, libArgs)
		} else {
			r.renderSnugPortraitLibrary(c, libArgs)
		}
	})
}

func (r *Controller) renderRDAppBusyOverlay(c *ui.Context, p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	if st == nil || st.appStage.appBusyLabel == "" {
		return
	}
	sp := rdAppModeColors(p, c.Theme().Dark)
	statusText := st.appStage.appBusyStatus
	if statusText == "" {
		statusText = tx.RemoteDesktopAppOpening()
	}
	var busyBmp *ui.Bitmap
	if key := strings.ToLower(strings.TrimSpace(st.appStage.appBusyIconKey)); key != "" && st.appLib.appIconCache != nil {
		busyBmp = st.appLib.appIconCache[key]
	}
	ui.Box(c.Key("rd-app-busy-backdrop")).Absolute().Fill().
		Background(sp.bg.Alpha(0.94)).Center().OnClick(func() {}).Children(func() {
		ui.Column(c).MaxWidth(280).Padding(24, 28).Gap(12).Radius(18).AlignItems(ui.Center).
			Background(sp.cardBg).Border(0.5, sp.sep).Shadow(0, 8, 24, 0, sp.shadow).Children(func() {
			renderSnugAppIcon(c, sp, st.appStage.appBusyLabel, busyBmp, 56)
			ui.Column(c).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Text(c, st.appStage.appBusyLabel).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine().MaxWidth(220).Ellipsis("…")
				if st.appStage.appBusySubtitle != "" {
					ui.Text(c, st.appStage.appBusySubtitle).FontSize(kit.FontBody).TextColor(sp.secondary).SingleLine().MaxWidth(220).Ellipsis("…")
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 16, c.Theme().Dark, p, r.host.MotionDisabled(c))
				ui.Text(c, statusText).FontSize(kit.FontBody).TextColor(sp.secondary).SingleLine()
			})
		})
	})
}

func (r *Controller) renderSnugSearchField(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	ui.Row(c.Key("rd-snug-search-wrap")).FillWidth().Height(36).Padding(0, 10).Gap(7).Radius(10).
		Background(sp.fieldBg).Border(0.5, sp.sep).AlignItems(ui.Center).Children(func() {
		kit.SearchIcon.StandardView(c, sp.secondary).Shrink(0)
		ui.TextInputBase(c.Key("rd-app-search"), &st.appLib.appSearch).
			Grow(1).FillHeight().FontSize(kit.FontReading).TextColor(sp.label).
			Placeholder(tx.RemoteDesktopAppSearchPlaceholder()).
			OnChange(func() {
				st.appLib.appConfirmKind = ""
				st.appLib.appConfirmKey = ""
				r.host.InvalidateAllWindows()
			})
		if st.appLib.appSearch != "" {
			clr := ui.ButtonBase(c.Key("rd-app-search-clear")).Size(20, 20).Radius(10).Center().
				Background(sp.pillBg).Label(tx.RemoteDesktopAppConfirmCancel())
			clr.Children(func() { kit.CloseIcon.StandardView(c, sp.secondary) })
			clr.OnClick(func() {
				st.appLib.appSearch = ""
				r.host.InvalidateAllWindows()
			})
		}
	})
}

func (r *Controller) renderSnugTabPicker(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	activeTab := st.appLib.appTab
	if activeTab == "" {
		activeTab = "running"
	}
	ui.Row(c.Key("rd-snug-tab-picker")).FillWidth().Height(32).Padding(2).Gap(2).Radius(10).
		Background(sp.fieldBg).Border(0.5, sp.sep).AlignItems(ui.Center).Children(func() {
		tabBtn := func(id, lbl string) {
			sel := activeTab == id
			tb := ui.ButtonBase(c.Key("rd-app-tab-" + id)).Grow(1).Height(27).Radius(8).Center().
				Label(lbl).AccessSelected(sel)
			if sel {
				tb.Background(sp.segActive).Border(0.5, sp.borderStrong).Shadow(0, 1, 3, 0, sp.shadow)
			}
			fg := sp.secondary
			if sel {
				fg = sp.label
			}
			tb.Children(func() {
				ui.Text(c, lbl).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
			})
			tb.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.appLib.appTab = id
				st.appLib.appConfirmKind = ""
				st.appLib.appConfirmKey = ""
				r.host.InvalidateAllWindows()
			})
		}
		tabBtn("running", tx.RemoteDesktopAppTabRunning())
		tabBtn("all", tx.RemoteDesktopAppTabAll())
	})
}

func (r *Controller) renderSnugBackCapsule(c *ui.Context, sp rdAppModePalette, st *remoteDesktopState) {
	if st.appLib.activeAppWindow == nil {
		return
	}
	name := strings.TrimSpace(st.appLib.activeAppWindow.AppName)
	if name == "" {
		name = r.host.Msg().RemoteDesktopAppBackToLibrary()
	}
	backBtn := ui.ButtonBase(c.Key("rd-snug-back-active")).Height(30).Padding(0, 11, 0, 8).Radius(15).
		Background(sp.tintBg).Border(0.5, sp.tintBorder).AlignItems(ui.Center).Label(name).Shrink(1).MinWidth(0)
	backBtn.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			kit.BackIcon.StandardView(c, sp.tintOnBg).Shrink(0)
			ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(sp.tintOnBg).SingleLine().MaxWidth(140).Ellipsis("…")
		})
	})
	backBtn.OnClick(func() {
		kit.PlayTouchHapticLight(c)
		r.remoteDesktopReturnToPlaced()
	})
}

// renderSnugNoticeBanner renders Snug's top NoticeBanner for placement errors,
// missing Accessibility permission, or stalled Quit with Force Quit action.
func (r *Controller) renderSnugNoticeBanner(c *ui.Context, sp rdAppModePalette, tx locales.Messages, st *remoteDesktopState) {
	if st.appStage.appNoticeTitle == "" {
		return
	}
	ui.Column(c.Key("rd-snug-notice-banner")).FillWidth().Padding(11, 13).Gap(8).Radius(13).
		Background(sp.cardBg).Border(0.5, sp.borderStrong).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, st.appStage.appNoticeTitle).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(sp.label)
				if st.appStage.appNoticeDetail != "" {
					ui.Text(c, st.appStage.appNoticeDetail).FontSize(kit.FontLabel).LineHeight(1.35).TextColor(sp.secondary)
				}
			})
			if st.appStage.appNoticeKind != "quit_stalled" {
				dis := ui.ButtonBase(c.Key("rd-snug-notice-dismiss")).Size(24, 24).Radius(12).Center().
					Background(sp.pillBg).Label(tx.RemoteDesktopClose()).Shrink(0)
				dis.Children(func() { kit.CloseIcon.StandardView(c, sp.secondary) })
				dis.OnClick(func() {
					remoteDesktopClearAppNotice(st)
					r.host.InvalidateAllWindows()
				})
			}
		})
		if st.appStage.appNoticeKind == "quit_stalled" && st.appStage.appNoticePID > 0 {
			pid := st.appStage.appNoticePID
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				laterBtn := ui.ButtonBase(c.Key("rd-snug-notice-later")).Height(28).Padding(0, 12).Radius(14).Center().
					Background(sp.pillBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppLater())
				laterBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppLater()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine()
				})
				laterBtn.OnClick(func() {
					remoteDesktopClearAppNotice(st)
					r.host.InvalidateAllWindows()
				})

				fqBtn := ui.ButtonBase(c.Key("rd-snug-notice-force-quit")).Height(28).Padding(0, 12).Radius(14).Center().
					Background(sp.danger).Label(tx.RemoteDesktopAppForceQuit())
				fqBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopAppForceQuit()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.tintOnSolid).SingleLine()
				})
				fqBtn.OnClick(func() {
					kit.PlayTouchHapticLight(c)
					r.remoteDesktopRunWindowAction(pid, 0, "force_quit")
				})
			})
		}
	})
}

func (r *Controller) renderSnugPortraitLibrary(c *ui.Context, args rdSnugLibraryArgs) {
	sp, tx, st, viewW, padTop, padRight, padBot, padLeft :=
		args.sp, args.tx, args.st, args.viewW, args.padTop, args.padRight, args.padBot, args.padLeft
	ui.Column(c).Fill().Padding(padTop, padRight, padBot, padLeft).Gap(12).Children(func() {
		// 1. Top Navigation Row: Back capsule (if an app is placed) or Title + Desktop / Refresh / More / Close.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if st.appLib.activeAppWindow != nil {
				r.renderSnugBackCapsule(c, sp, st)
				ui.Box(c).Grow(1)
			} else {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, tx.RemoteDesktopAppLibraryTitle()).FontSize(kit.FontDisplay).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine()
					if st.label != "" {
						ui.Text(c, st.label).FontSize(kit.FontLabel).TextColor(sp.secondary).SingleLine().Ellipsis("…")
					}
				})
			}

			deskBtn := ui.ButtonBase(c.Key("rd-app-to-desktop")).Height(30).Padding(0, 11).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopViewModeDesktop()).Shrink(0)
			deskBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopViewModeDesktop()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(sp.label).SingleLine()
			})
			deskBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.remoteDesktopSetViewMode(rdViewModeDesktop)
			})

			refBtn := ui.ButtonBase(c.Key("rd-app-refresh")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopAppRefresh()).Disabled(st.appLib.appsLoading).Shrink(0)
			refBtn.Children(func() { kit.RefreshIcon.StandardView(c, sp.secondary) })
			refBtn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				r.remoteDesktopRefreshAppLibrary()
			})

			moreBtn := ui.ButtonBase(c.Key("rd-app-mobile-more")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopMoreControls()).Shrink(0)
			moreBtn.Children(func() { kit.RDMoreIcon.StandardView(c, sp.secondary) })
			moreBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.openMobileControlSheet(c, st)
			})

			closeBtn := ui.ButtonBase(c.Key("rd-app-mobile-close")).Size(30, 30).Radius(15).Center().
				Background(sp.cardBg).Border(0.5, sp.sep).Label(tx.RemoteDesktopClose()).Shrink(0)
			closeBtn.Children(func() { kit.CloseIcon.StandardView(c, sp.secondary) })
			closeBtn.OnClick(func() {
				if args.closePanel != nil {
					args.closePanel()
				} else {
					r.closeRemoteDesktop(true)
				}
			})
		})

		// 2. Search Bar + Notice Banner + Segmented TabPicker (hidden while searching).
		r.renderSnugSearchField(c, sp, tx, st)
		r.renderSnugNoticeBanner(c, sp, tx, st)
		if rdNormalizeSearch(st.appLib.appSearch) != "" {
			r.renderSnugUnifiedSearchResults(c, sp, tx, st)
			return
		}
		r.renderSnugTabPicker(c, sp, tx, st)

		// 3. Content Area.
		activeTab := st.appLib.appTab
		if activeTab == "" {
			activeTab = "running"
		}
		if activeTab == "all" {
			contentW := max(float32(280), viewW-padLeft-padRight)
			r.renderSnugAllAppsSpringBoard(c, sp, tx, st, contentW, 4)
		} else {
			r.renderSnugPortraitRunningCards(c, sp, tx, st)
		}
	})
}
