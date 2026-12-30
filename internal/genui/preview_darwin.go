//go:build darwin && !ios

package genui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type pvPoint struct{ X, Y float64 }
type pvSize struct{ Width, Height float64 }
type pvRect struct {
	Origin pvPoint
	Size   pvSize
}

const previewProbeScript = `(() => {
  const isTop = window.top === window;
  const maxLogs = 40;
  const push = (level, text) => {
    const msg = { level: String(level || "log"), text: String(text || "").slice(0, 600) };
    if (isTop) {
      window.__kongPreviewLogs = window.__kongPreviewLogs || [];
      if (window.__kongPreviewLogs.length < maxLogs) window.__kongPreviewLogs.push(msg);
      return;
    }
    try { window.parent.postMessage({ type: "kong-preview-log", msg }, "*"); } catch {}
  };
  const fmt = (args) => Array.from(args).map((v) => {
    if (v instanceof Error) return v.stack || v.message || String(v);
    if (typeof v === "object" && v !== null) {
      try { return JSON.stringify(v); } catch { return String(v); }
    }
    return String(v);
  }).join(" ");
  for (const level of ["log", "info", "warn", "error"]) {
    const orig = console[level];
    if (typeof orig === "function") {
      console[level] = function (...args) {
        push(level === "warn" ? "warning" : level, fmt(args));
        return orig.apply(this, args);
      };
    }
  }
  window.addEventListener("error", (ev) => {
    push("error", ev.message || (ev.error && (ev.error.stack || ev.error.message)) || "Uncaught error");
  });
  window.addEventListener("unhandledrejection", (ev) => {
    const r = ev.reason;
    push("error", "Unhandled rejection: " + (r instanceof Error ? (r.stack || r.message) : String(r)));
  });
  if (!isTop) {
    // Layout problems a screenshot hides at a glance: text touching the
    // card's edge, text too small to read, and text cut off.
    const layoutWarnings = () => {
      const width = window.innerWidth;
      const quote = (el) => JSON.stringify((el.textContent || "").trim().replace(/\s+/g, " ").slice(0, 40));
      const scrolls = (el) => {
        for (let node = el.parentElement; node && node !== document.body; node = node.parentElement) {
          if (getComputedStyle(node).overflowX !== "visible") return true;
        }
        return false;
      };
      const edge = [], small = [], clipped = [];
      const seen = new Set();
      const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        const el = node.parentElement;
        if (!el || !node.nodeValue.trim() || el.closest("script, style, template, .tooltip")) continue;
        const range = document.createRange();
        range.selectNodeContents(node);
        const r = range.getBoundingClientRect();
        if (r.width === 0 || r.height === 0) continue;
        const cs = getComputedStyle(el);
        if (cs.visibility === "hidden" || cs.opacity === "0") continue;
        if ((r.left < 4 || r.right > width - 4) && !scrolls(el)) edge.push(quote(el));
        if (seen.has(el)) continue;
        seen.add(el);
        let size = parseFloat(cs.fontSize) || 0;
        const ctm = el instanceof SVGGraphicsElement ? el.getScreenCTM() : null;
        if (ctm) size *= Math.hypot(ctm.a, ctm.b);
        // Initials in an avatar or a single glyph are badges, not reading text.
        const words = (el.textContent || "").replace(/\s+/g, "").length >= 3;
        if (words && size > 0 && size < 11) small.push(quote(el) + " " + size.toFixed(1) + "px");
        if (el instanceof HTMLElement && el.scrollWidth > el.clientWidth + 1 && cs.overflowX !== "visible" && cs.overflowX !== "auto" && cs.overflowX !== "scroll") {
          clipped.push(quote(el));
        }
      }
      const list = (items) => Array.from(new Set(items)).slice(0, 3).join(", ");
      const out = [];
      if (document.documentElement.dataset.gutter === "self") {
        out.push("The fragment pads its one outer block, so the card dropped its own inner spacing: remove that outer padding.");
      }
      if (edge.length) out.push("Text touches the card's edge: " + list(edge) + ". Keep text inside the card's spacing; drop negative margins.");
      if (small.length) out.push("Text smaller than 11px at this width: " + list(small) + ".");
      if (clipped.length) out.push("Text cut off: " + list(clipped) + ". Let it wrap, or shorten it.");
      return out;
    };
    const reportTelemetry = () => {
      const missing = [];
      for (const img of document.images || []) {
        if (img.complete && img.naturalWidth === 0) {
          missing.push(img.getAttribute("src") || img.alt || "(image)");
        }
      }
      const root = document.documentElement;
      const overflowX = !!(root && root.scrollWidth > root.clientWidth + 1);
      let warnings = [];
      try { warnings = layoutWarnings(); } catch (err) { warnings = ["Layout check failed: " + String(err)]; }
      try {
        window.parent.postMessage({ type: "kong-preview-telemetry", missing, overflowX, warnings }, "*");
      } catch {}
    };
    window.addEventListener("load", () => {
      const fonts = document.fonts && document.fonts.ready ? document.fonts.ready : Promise.resolve();
      fonts.then(() => setTimeout(reportTelemetry, 60)).catch(() => setTimeout(reportTelemetry, 60));
    });
    setTimeout(reportTelemetry, 800);
    return;
  }
  window.__kongPreviewLogs = [];
  window.__kongPreviewTelemetry = { missing: [], overflowX: false, warnings: [], ready: false };
  window.addEventListener("message", (ev) => {
    const d = ev.data;
    if (!d || typeof d !== "object") return;
    if (d.type === "kong-preview-log" && d.msg && window.__kongPreviewLogs.length < maxLogs) {
      window.__kongPreviewLogs.push(d.msg);
    }
    if (d.type === "kong-preview-telemetry") {
      window.__kongPreviewTelemetry = {
        missing: Array.isArray(d.missing) ? d.missing : [],
        overflowX: !!d.overflowX,
        warnings: Array.isArray(d.warnings) ? d.warnings.slice(0, 8).map(String) : [],
        ready: true,
      };
      fetch("preview-done", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          logs: window.__kongPreviewLogs,
          missing: window.__kongPreviewTelemetry.missing,
          overflowX: window.__kongPreviewTelemetry.overflowX,
          warnings: window.__kongPreviewTelemetry.warnings,
        }),
      }).catch(() => {});
    }
  });
})();`

type previewTelemetryPayload struct {
	Logs      []PreviewConsoleMessage `json:"logs"`
	Missing   []string                `json:"missing"`
	OverflowX bool                    `json:"overflowX"`
	Warnings  []string                `json:"warnings"`
}

type previewServerState struct {
	mu        sync.Mutex
	height    int
	telemetry previewTelemetryPayload
	gotHeight bool
	gotDone   bool
	doneCh    chan struct{}
}

func (s *previewServerState) signalReady() {
	s.mu.Lock()
	ready := s.gotHeight && s.gotDone
	s.mu.Unlock()
	if ready {
		select {
		case s.doneCh <- struct{}{}:
		default:
		}
	}
}

func startPreviewHTTPServer(doc *Document) (*http.Server, net.Listener, *previewServerState, error) {
	st := &previewServerState{doneCh: make(chan struct{}, 1)}
	srvMux := http.NewServeMux()
	srvMux.HandleFunc("/shell", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(doc.Shell))
	})
	srvMux.HandleFunc("/height", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Height float64 `json:"height"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCardBodyBytes)).Decode(&body) == nil {
			h := max(0, min(maxCardHeight, int(body.Height)))
			st.mu.Lock()
			st.height = h
			st.gotHeight = true
			st.mu.Unlock()
			st.signalReady()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srvMux.HandleFunc("/preview-done", func(w http.ResponseWriter, r *http.Request) {
		var body previewTelemetryPayload
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body) == nil {
			st.mu.Lock()
			st.telemetry = body
			st.gotDone = true
			st.mu.Unlock()
			st.signalReady()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srvMux.HandleFunc("/open-external", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srvMux.HandleFunc("/follow-up", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, nil, err
	}
	srv := &http.Server{Handler: srvMux}
	go func() { _ = srv.Serve(ln) }()
	return srv, ln, st, nil
}

func pumpPreviewRunLoop(ctx context.Context, pv *previewObjC, app objc.ID, deadline time.Time, stopEarly <-chan struct{}) {
	defaultMode := pv.nsString("kCFRunLoopDefaultMode")
	for time.Now().Before(deadline) {
		if stopEarly != nil {
			select {
			case <-stopEarly:
				return
			case <-ctx.Done():
				return
			default:
			}
		}
		until := pv.dateSince(pv.cls("NSDate"), pv.sel("dateWithTimeIntervalSinceNow:"), 0.03)
		ev := pv.nextEvent(app, pv.sel("nextEventMatchingMask:untilDate:inMode:dequeue:"),
			^uint64(0), until, defaultMode, true)
		if ev != 0 {
			pv.send(app, pv.sel("sendEvent:"), uintptr(ev))
		}
	}
}

func capturePreviewSnapshot(ctx context.Context, pv *previewObjC, app, web objc.ID) []byte {
	var snapPNG []byte
	var snapOnce sync.Once
	snapDone := make(chan struct{})
	blk := objc.NewBlock(func(_ objc.Block, img objc.ID, snapErr objc.ID) {
		if snapErr == 0 && img != 0 {
			snapPNG = pv.pngFromImage(img)
		}
		snapOnce.Do(func() { close(snapDone) })
	})
	defer blk.Release()
	pv.send(web, pv.sel("takeSnapshotWithConfiguration:completionHandler:"), 0, uintptr(blk))
	pumpPreviewRunLoop(ctx, pv, app, time.Now().Add(3*time.Second), snapDone)
	return snapPNG
}

// PreviewHTML renders an HTML fragment off-screen in a real WKWebView on macOS
// and returns measured height, console output, missing images, and a PNG snapshot.
// Callers in long-lived daemons should invoke it through RunPreviewSubprocess so
// AppKit runs on the subprocess main thread.
func PreviewHTML(ctx context.Context, req PreviewRequest) (PreviewResult, error) {
	norm, err := NormalizePreviewRequest(req)
	if err != nil {
		return PreviewResult{}, err
	}
	doc, err := BuildDocument(norm.HTML, DocumentOptions{Title: norm.Title, Dark: norm.Dark})
	if err != nil {
		return PreviewResult{}, err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	srv, ln, st, err := startPreviewHTTPServer(doc)
	if err != nil {
		return PreviewResult{}, err
	}
	defer func() { _ = srv.Close() }()

	pv, err := initPreviewObjC()
	if err != nil {
		return PreviewResult{
			Available: false, Note: err.Error(), Width: norm.Width,
			ConsoleMessages: []PreviewConsoleMessage{},
		}, nil
	}

	pool := pv.send(pv.cls("NSAutoreleasePool"), pv.sel("new"))
	defer pv.send(pool, pv.sel("drain"))

	app := pv.send(pv.cls("NSApplication"), pv.sel("sharedApplication"))
	const activationPolicyProhibited = 2
	pv.send(app, pv.sel("setActivationPolicy:"), activationPolicyProhibited)

	const initH = 480.0
	const styleBorderless = 0
	const backingBuffered = 2
	rect := pvRect{Origin: pvPoint{-20000, -20000}, Size: pvSize{float64(norm.Width), initH}}
	win := pv.initWindow(pv.send(pv.cls("NSWindow"), pv.sel("alloc")), pv.sel("initWithContentRect:styleMask:backing:defer:"),
		rect, styleBorderless, backingBuffered, false)
	if win == 0 {
		return PreviewResult{}, errors.New("genui: failed to create offscreen preview window")
	}
	defer pv.send(win, pv.sel("close"))

	cfg := pv.send(pv.send(pv.cls("WKWebViewConfiguration"), pv.sel("alloc")), pv.sel("init"))
	ucc := pv.send(cfg, pv.sel("userContentController"))
	script := pv.send(pv.send(pv.cls("WKUserScript"), pv.sel("alloc")),
		pv.sel("initWithSource:injectionTime:forMainFrameOnly:"), uintptr(pv.nsString(previewProbeScript)), 0, 0)
	pv.send(ucc, pv.sel("addUserScript:"), uintptr(script))

	web := pv.initFrameConfig(pv.send(pv.cls("WKWebView"), pv.sel("alloc")),
		pv.sel("initWithFrame:configuration:"), pvRect{Origin: pvPoint{0, 0}, Size: pvSize{float64(norm.Width), initH}}, cfg)
	if web == 0 {
		return PreviewResult{}, errors.New("genui: failed to create offscreen WKWebView")
	}
	pv.send(win, pv.sel("setContentView:"), uintptr(web))

	targetURL := fmt.Sprintf("http://%s/shell", ln.Addr().String())
	nsURL := pv.send(pv.cls("NSURL"), pv.sel("URLWithString:"), uintptr(pv.nsString(targetURL)))
	pv.send(web, pv.sel("loadRequest:"), uintptr(pv.send(pv.cls("NSURLRequest"), pv.sel("requestWithURL:"), uintptr(nsURL))))

	pumpPreviewRunLoop(ctx, pv, app, time.Now().Add(4*time.Second), st.doneCh)
	st.mu.Lock()
	finalH := st.height
	st.mu.Unlock()
	if finalH <= 0 {
		finalH = 240
	}
	capH := max(80, min(MaxPreviewCaptureHeight, finalH))
	pv.setFrame(web, pv.sel("setFrame:"), pvRect{Origin: pvPoint{0, 0}, Size: pvSize{float64(norm.Width), float64(capH)}})
	pv.setContentSize(win, pv.sel("setContentSize:"), pvSize{float64(norm.Width), float64(capH)})
	pumpPreviewRunLoop(ctx, pv, app, time.Now().Add(200*time.Millisecond), nil)

	png := capturePreviewSnapshot(ctx, pv, app, web)
	st.mu.Lock()
	resLogs := append([]PreviewConsoleMessage(nil), st.telemetry.Logs...)
	resMissing := append([]string(nil), st.telemetry.Missing...)
	resOverflowX := st.telemetry.OverflowX
	resWarnings := append([]string(nil), st.telemetry.Warnings...)
	resH := st.height
	st.mu.Unlock()
	if resLogs == nil {
		resLogs = []PreviewConsoleMessage{}
	}

	res := PreviewResult{
		Available: true, Width: norm.Width, ContentHeight: resH, CapturedHeight: capH,
		OverflowX: resOverflowX, ConsoleMessages: resLogs, MissingImages: resMissing,
		LayoutWarnings: append(resWarnings, blockedPictures(resMissing)...), ScreenshotPNG: png,
	}
	if len(png) > 0 {
		res.ScreenshotB64 = base64.StdEncoding.EncodeToString(png)
	}
	return res, nil
}

type previewObjC struct {
	msgSendAddr   uintptr
	msgInitWin    func(obj objc.ID, sel objc.SEL, r pvRect, style uint, backing uint, deferFlag bool) objc.ID
	msgInitFrmCfg func(obj objc.ID, sel objc.SEL, r pvRect, cfg objc.ID) objc.ID
	msgSetFrame   func(obj objc.ID, sel objc.SEL, r pvRect)
	msgSetSize    func(obj objc.ID, sel objc.SEL, s pvSize)
	msgNextEvent  func(app objc.ID, sel objc.SEL, mask uint64, until objc.ID, mode objc.ID, dequeue bool) objc.ID
	msgDateSince  func(cls objc.ID, sel objc.SEL, seconds float64) objc.ID
	msgSendPtr    func(obj objc.ID, sel objc.SEL, args ...uintptr) objc.ID
}

var (
	pvOnce sync.Once
	pvInst *previewObjC
	pvErr  error
)

func initPreviewObjC() (*previewObjC, error) {
	pvOnce.Do(func() {
		libObjC, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			pvErr = err
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			pvErr = err
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			pvErr = err
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/WebKit.framework/WebKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			pvErr = err
			return
		}
		addr, err := purego.Dlsym(libObjC, "objc_msgSend")
		if err != nil {
			pvErr = err
			return
		}
		p := &previewObjC{msgSendAddr: addr}
		purego.RegisterFunc(&p.msgInitWin, addr)
		purego.RegisterFunc(&p.msgInitFrmCfg, addr)
		purego.RegisterFunc(&p.msgSetFrame, addr)
		purego.RegisterFunc(&p.msgSetSize, addr)
		purego.RegisterFunc(&p.msgNextEvent, addr)
		purego.RegisterFunc(&p.msgDateSince, addr)
		purego.RegisterFunc(&p.msgSendPtr, addr)
		pvInst = p
	})
	return pvInst, pvErr
}

func (p *previewObjC) cls(name string) objc.ID  { return objc.ID(objc.GetClass(name)) }
func (p *previewObjC) sel(name string) objc.SEL { return objc.RegisterName(name) }

func (p *previewObjC) send(obj objc.ID, sel objc.SEL, args ...any) objc.ID {
	return obj.Send(sel, args...)
}

func (p *previewObjC) initWindow(obj objc.ID, sel objc.SEL, r pvRect, style, backing uint, deferFlag bool) objc.ID {
	return p.msgInitWin(obj, sel, r, style, backing, deferFlag)
}

func (p *previewObjC) initFrameConfig(obj objc.ID, sel objc.SEL, r pvRect, cfg objc.ID) objc.ID {
	return p.msgInitFrmCfg(obj, sel, r, cfg)
}

func (p *previewObjC) setFrame(obj objc.ID, sel objc.SEL, r pvRect) {
	p.msgSetFrame(obj, sel, r)
}

func (p *previewObjC) setContentSize(obj objc.ID, sel objc.SEL, s pvSize) {
	p.msgSetSize(obj, sel, s)
}

func (p *previewObjC) nextEvent(app objc.ID, sel objc.SEL, mask uint64, until, mode objc.ID, dequeue bool) objc.ID {
	return p.msgNextEvent(app, sel, mask, until, mode, dequeue)
}

func (p *previewObjC) dateSince(cls objc.ID, sel objc.SEL, seconds float64) objc.ID {
	return p.msgDateSince(cls, sel, seconds)
}

func (p *previewObjC) nsString(s string) objc.ID {
	b := append([]byte(s), 0)
	return p.send(p.cls("NSString"), p.sel("stringWithUTF8String:"), uintptr(unsafe.Pointer(&b[0])))
}

func (p *previewObjC) pngFromImage(img objc.ID) []byte {
	tiff := p.send(img, p.sel("TIFFRepresentation"))
	if tiff == 0 {
		return nil
	}
	rep := p.send(p.cls("NSBitmapImageRep"), p.sel("imageRepWithData:"), uintptr(tiff))
	if rep == 0 {
		return nil
	}
	emptyDict := p.send(p.cls("NSDictionary"), p.sel("dictionary"))
	data := p.send(rep, p.sel("representationUsingType:properties:"), 4, uintptr(emptyDict))
	if data == 0 {
		return nil
	}
	length := int(p.send(data, p.sel("length")))
	if length <= 0 {
		return nil
	}
	out := make([]byte, length)
	p.send(data, p.sel("getBytes:length:"), uintptr(unsafe.Pointer(&out[0])), uintptr(length))
	return out
}
