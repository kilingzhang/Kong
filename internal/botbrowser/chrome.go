//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	startTimeout = 30 * time.Second
	chromeTabs   = 12
)

// chrome is a browser of this computer that Kong started for bots alone: without
// a window, and with a profile apart from the user's own.
type chrome struct {
	*conn
	cmd     *exec.Cmd
	profile string
}

// chromeAgent is how a browser names itself to websites, kept for the next
// start. Without a window it names itself HeadlessChrome, which many
// websites turn away.
type chromeAgent struct {
	Product string `json:"product"` // the version it belongs to
	Agent   string `json:"agent"`
}

func (b *Browser) startChrome(ctx context.Context, p *process, with installed) error {
	profile := filepath.Join(b.opts.ProfileDir, with.dir)
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	firstPreferences(profile)
	p.downloads = filepath.Join(profile, "Kong Downloads")
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	file := filepath.Join(profile, "Kong User Agent")
	var agent chromeAgent
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &agent)
	}
	for again := false; ; again = true {
		c, err := b.launch(p, with.exe, profile, agent.Agent)
		if err != nil {
			return err
		}
		p.link = c // before the browser reports anything
		var got struct {
			Product string `json:"product"`
			Agent   string `json:"userAgent"`
		}
		err = c.send("", "Browser.getVersion", nil)(ctx, &got)
		if err == nil && got.Product != agent.Product && !again {
			// The first start, or the first one after an update.
			c.finish(ctx)
			c.kill()
			agent = chromeAgent{Product: got.Product, Agent: plainAgent(got.Product, got.Agent)}
			raw, _ := json.Marshal(agent)
			_ = os.WriteFile(file, raw, 0o600)
			continue
		}
		if err == nil {
			err = c.setUp(ctx, p.downloads)
		}
		if err != nil {
			c.kill()
			if errors.Is(err, errGone) && runtime.GOOS == "linux" {
				return errors.New("the browser ended right away. This Linux may lack libraries it needs, or may not allow its sandbox")
			}
			return fmt.Errorf("the browser did not answer: %w", err)
		}
		c.restoreCookies(ctx)
		go func() {
			<-c.done
			b.ended(p)
		}()
		return nil
	}
}

// plainAgent is the name of a browser with a window, of the version in product.
func plainAgent(product, agent string) string {
	_, version, _ := strings.Cut(product, "/")
	major, _, _ := strings.Cut(version, ".")
	fields := strings.Fields(strings.ReplaceAll(agent, "Headless", ""))
	for i, f := range fields {
		if strings.HasPrefix(f, "Chrome/") && major != "" {
			fields[i] = "Chrome/" + major + ".0.0.0"
		}
	}
	return strings.Join(fields, " ")
}

// profileArgs are the arguments of every start with a profile of the bots.
func (b *Browser) profileArgs(profile string) []string {
	lang := "en-US"
	if b.opts.Language != nil && strings.HasPrefix(b.opts.Language(), "zh") {
		lang = "zh-CN"
	}
	return []string{
		"--user-data-dir=" + profile, fmt.Sprintf("--window-size=%d,%d", ScreenWidth, ScreenHeight),
		"--no-first-run", "--no-default-browser-check", "--disable-sync", "--lang=" + lang,
		// The profile's own key, rather than a question of the system's key store.
		"--use-mock-keychain", "--password-store=basic",
	}
}

func (b *Browser) launch(p *process, exe, profile, agent string) (*chrome, error) {
	args := append(b.profileArgs(profile),
		"--headless", "--mute-audio",
		// Screens nobody looks at go on working.
		"--disable-background-timer-throttling", "--disable-renderer-backgrounding", "--disable-backgrounding-occluded-windows",
		// With NativeNotifications macOS asks the user about notifications of the browser.
		"--disable-features=Translate,MediaRouter,OptimizationHints,NativeNotifications",
	)
	if runtime.GOOS == "linux" {
		args = append(args, "--disable-dev-shm-usage")
	}
	if agent != "" {
		args = append(args, "--user-agent="+agent)
	}
	cmd, r, w, err := startPiped(exe, append(append(args, b.opts.Args...), "about:blank"))
	if err != nil {
		return nil, fmt.Errorf("the browser could not start: %w", err)
	}
	c := &chrome{conn: newConn(r, w, p.event), cmd: cmd, profile: profile}
	go func() {
		_ = cmd.Wait()
		_ = r.Close()
	}()
	return c, nil
}

func (c *chrome) setUp(ctx context.Context, downloads string) error {
	if err := c.send("", "Browser.setDownloadBehavior", map[string]any{"behavior": "allowAndName", "downloadPath": downloads, "eventsEnabled": true})(ctx, nil); err != nil {
		return err
	}
	return c.send("", "Target.setAutoAttach", attachFrames)(ctx, nil)
}

// firstPreferences sets up a new profile: PDF files are downloaded, where a
// bot can read them, and the browser offers to save neither passwords nor
// cards, because nobody would see the question.
func firstPreferences(profile string) {
	dir := filepath.Join(profile, "Default")
	file := filepath.Join(dir, "Preferences")
	if _, err := os.Stat(file); err == nil || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = os.WriteFile(file, []byte(`{"plugins":{"always_open_pdf_externally":true},"credentials_enable_service":false,"credentials_enable_autosignin":false,"profile":{"password_manager_enabled":false},"autofill":{"credit_card_enabled":false,"profile_enabled":false}}`), 0o600)
}

func (c *chrome) tabLimit() int { return chromeTabs }

// takeBack has nothing to do: nobody else sees this browser.
func (c *chrome) takeBack(context.Context, *Screen) error { return nil }

func (c *chrome) openTab(ctx context.Context, _ *Screen) (string, error) {
	var got struct {
		TargetID string `json:"targetId"`
	}
	err := c.send("", "Target.createTarget", map[string]any{"url": "about:blank", "width": ScreenWidth, "height": ScreenHeight, "newWindow": true})(ctx, &got)
	return got.TargetID, err
}

func (c *chrome) closeTab(ctx context.Context, target string) error {
	return c.send("", "Target.closeTarget", map[string]any{"targetId": target})(ctx, nil)
}

func (c *chrome) closeScreen(ctx context.Context, _ *Screen, targets []string) {
	for _, target := range targets {
		_ = c.closeTab(ctx, target)
	}
}

// finish closes the browser the way a user would, so that it saves its state.
func (c *chrome) finish(ctx context.Context) {
	_ = c.send("", "Browser.close", nil)(ctx, nil)
	select {
	case <-c.done:
	case <-ctx.Done():
	}
}

func (c *chrome) kill() {
	_ = c.w.Close()
	killTree(c.cmd)
}

func (c *chrome) cookieFile() string { return filepath.Join(c.profile, "Kong Session Cookies") }

// save keeps the cookies a browser drops when it ends, with which many
// websites sign the user in. Everything else is in the profile.
func (c *chrome) save(ctx context.Context) {
	var got struct {
		Cookies []map[string]any `json:"cookies"`
	}
	if c.send("", "Storage.getCookies", nil)(ctx, &got) != nil {
		return
	}
	keep := []map[string]any{}
	for _, cookie := range got.Cookies {
		if session, _ := cookie["session"].(bool); session {
			for _, k := range []string{"session", "size", "expires"} {
				delete(cookie, k)
			}
			keep = append(keep, cookie)
		}
	}
	raw, _ := json.Marshal(keep)
	tmp := c.cookieFile() + ".new"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, c.cookieFile())
	}
}

func (c *chrome) restoreCookies(ctx context.Context) {
	f, err := os.Open(c.cookieFile())
	if err != nil {
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16<<20))
	var cookies []map[string]any
	if err != nil || json.Unmarshal(raw, &cookies) != nil || len(cookies) == 0 {
		return
	}
	if c.send("", "Storage.setCookies", map[string]any{"cookies": cookies})(ctx, nil) == nil {
		return
	}
	// One cookie the browser does not take fails them all.
	for _, cookie := range cookies {
		_ = c.send("", "Storage.setCookies", map[string]any{"cookies": []any{cookie}})(ctx, nil)
	}
}
