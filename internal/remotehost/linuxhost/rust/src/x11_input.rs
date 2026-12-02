//! X11 `XTest` input injection, key-hold anti-repeat + 800ms watchdog,
//! `XAutoRepeatOff`/`XAutoRepeatOn` bracketing, `XFixes` cursor shape,
//! X11 clipboard, and EWMH window/desktop app workspace management (`dlopen`).

use crate::dlopen::DynLib;
use crate::enc_openh264::encode_bgra_to_png;
use crate::mygo::{
    AppEntry, ClipboardSnapshot, CursorState, Error, InputEvent, LinuxhostError, Window,
    WindowPlacement,
};
use crate::x11_displays::{find_x11_monitor, XDisplay};
use std::collections::{HashMap, HashSet};
use std::ffi::{c_char, c_int, c_uint, c_ulong, c_void, CStr, CString};
use std::path::PathBuf;
use std::sync::Mutex;
use std::time::{Duration, Instant};

pub const KEY_HOLD_WATCHDOG_MS: u64 = 800;

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
pub enum LogicalKey {
    Named(String),
    MacCode(i64),
}

impl LogicalKey {
    pub fn from_event(ev: &InputEvent) -> Option<Self> {
        let trimmed = ev.key.trim().to_ascii_lowercase();
        if !trimmed.is_empty() {
            Some(Self::Named(trimmed))
        } else if ev.has_key_code {
            Some(Self::MacCode(ev.key_code))
        } else {
            None
        }
    }

    pub fn is_modifier(&self) -> bool {
        match self {
            Self::Named(s) => matches!(
                s.as_str(),
                "shift" | "ctrl" | "control" | "alt" | "option" | "cmd" | "command" | "meta" | "capslock"
            ),
            Self::MacCode(c) => matches!(*c, 55 | 56 | 57 | 58 | 59 | 60 | 61 | 62),
        }
    }
}

#[derive(Debug, Clone)]
struct HeldKeyRecord {
    pressed_at: Instant,
    is_modifier: bool,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct KeyAction {
    pub key: LogicalKey,
    pub down: bool,
}

/// Shared anti-repeat, seq-ordering, auto-repeat-suppression, and 800ms watchdog
/// tracker used by X11 `XTest`, Wayland `libei` EIS, and `/dev/uinput`.
#[derive(Debug)]
pub struct KeyHoldTracker {
    held_keys: HashMap<LogicalKey, HeldKeyRecord>,
    held_buttons: HashSet<String>,
    last_seq: u64,
    autorepeat_suppressed: bool,
    watchdog_ttl: Duration,
}

impl Default for KeyHoldTracker {
    fn default() -> Self {
        Self::new(Duration::from_millis(KEY_HOLD_WATCHDOG_MS))
    }
}

impl KeyHoldTracker {
    pub fn new(watchdog_ttl: Duration) -> Self {
        Self {
            held_keys: HashMap::new(),
            held_buttons: HashSet::new(),
            last_seq: 0,
            autorepeat_suppressed: false,
            watchdog_ttl,
        }
    }

    pub fn held_key_count(&self) -> usize {
        self.held_keys.len()
    }

    pub fn autorepeat_suppressed(&self) -> bool {
        self.autorepeat_suppressed
    }

    /// Processes a single key event (`key_down` / `key_up`) and returns the
    /// physical actions to inject along with whether `XAutoRepeatOff` / `On`
    /// transitions occurred.
    pub fn process_key_event(
        &mut self,
        ev: &InputEvent,
        now: Instant,
    ) -> (Vec<KeyAction>, Option<bool>) {
        if ev.seq != 0 && ev.seq <= self.last_seq {
            return (Vec::new(), None);
        }
        if ev.seq != 0 {
            self.last_seq = ev.seq;
        }
        let Some(key) = LogicalKey::from_event(ev) else {
            return (Vec::new(), None);
        };
        let is_down = ev.kind == "key_down";
        let mut actions = Vec::new();
        if is_down {
            if self.held_keys.contains_key(&key) {
                if !ev.repeat {
                    // Anti-repeat: drop OS/network duplicate key_down when repeat == false.
                    return (actions, None);
                }
                // Explicit remote repeat=true refreshes watchdog timestamp.
                if let Some(entry) = self.held_keys.get_mut(&key) {
                    entry.pressed_at = now;
                }
                actions.push(KeyAction { key, down: true });
            } else {
                self.held_keys.insert(
                    key.clone(),
                    HeldKeyRecord {
                        pressed_at: now,
                        is_modifier: key.is_modifier(),
                    },
                );
                actions.push(KeyAction { key, down: true });
            }
        } else {
            self.held_keys.remove(&key);
            actions.push(KeyAction { key, down: false });
        }

        let ar_transition = self.sync_autorepeat_transition();
        (actions, ar_transition)
    }

    pub fn record_button(&mut self, button: &str, down: bool) {
        let b = if button.is_empty() { "left" } else { button };
        if down {
            self.held_buttons.insert(b.to_string());
        } else {
            self.held_buttons.remove(b);
        }
    }

    /// Expires any non-modifier held key older than `watchdog_ttl` (800ms) and
    /// emits synthetic `key_up` actions.
    pub fn sweep_expired(&mut self, now: Instant) -> (Vec<KeyAction>, Option<bool>) {
        let mut expired = Vec::new();
        for (k, rec) in &self.held_keys {
            if !rec.is_modifier && now.saturating_duration_since(rec.pressed_at) >= self.watchdog_ttl {
                expired.push(k.clone());
            }
        }
        let mut actions = Vec::with_capacity(expired.len());
        for k in expired {
            self.held_keys.remove(&k);
            actions.push(KeyAction { key: k, down: false });
        }
        let ar_transition = self.sync_autorepeat_transition();
        (actions, ar_transition)
    }

    /// Releases all held keys and mouse buttons, restoring `XAutoRepeatOn`.
    pub fn release_all(&mut self) -> (Vec<KeyAction>, Vec<String>, Option<bool>) {
        let keys: Vec<KeyAction> = self
            .held_keys
            .drain()
            .map(|(k, _)| KeyAction { key: k, down: false })
            .collect();
        let buttons: Vec<String> = self.held_buttons.drain().collect();
        let ar = self.sync_autorepeat_transition();
        (keys, buttons, ar)
    }

    fn sync_autorepeat_transition(&mut self) -> Option<bool> {
        let want_suppressed = !self.held_keys.is_empty();
        if want_suppressed != self.autorepeat_suppressed {
            self.autorepeat_suppressed = want_suppressed;
            // Some(false) = disable host XAutoRepeatOff, Some(true) = restore XAutoRepeatOn
            Some(!want_suppressed)
        } else {
            None
        }
    }
}

/// Maps a Kong logical key name or macOS CGKeyCode to an X11 KeySym string.
pub fn key_to_x11_keysym_name(key: &LogicalKey) -> Option<&'static str> {
    match key {
        LogicalKey::Named(s) => {
            let trimmed = if s.starts_with("key") && s.len() == 4 {
                &s[3..]
            } else if s.starts_with("digit") && s.len() == 6 {
                &s[5..]
            } else {
                s.as_str()
            };
            Some(match trimmed {
                "a" => "a", "b" => "b", "c" => "c", "d" => "d", "e" => "e",
                "f" => "f", "g" => "g", "h" => "h", "i" => "i", "j" => "j",
                "k" => "k", "l" => "l", "m" => "m", "n" => "n", "o" => "o",
                "p" => "p", "q" => "q", "r" => "r", "s" => "s", "t" => "t",
                "u" => "u", "v" => "v", "w" => "w", "x" => "x", "y" => "y", "z" => "z",
                "0" => "0", "1" => "1", "2" => "2", "3" => "3", "4" => "4",
                "5" => "5", "6" => "6", "7" => "7", "8" => "8", "9" => "9",
                "=" => "equal", "-" => "minus", "[" => "bracketleft", "]" => "bracketright",
                "\\" => "backslash", ";" => "semicolon", "'" => "apostrophe",
                "," => "comma", "." => "period", "/" => "slash", "`" => "grave",
                "enter" | "return" => "Return",
                "tab" => "Tab",
                "space" | " " => "space",
                "backspace" => "BackSpace",
                "escape" | "esc" => "Escape",
                "delete" => "Delete",
                "home" => "Home",
                "end" => "End",
                "pageup" => "Page_Up",
                "pagedown" => "Page_Down",
                "left" | "arrowleft" => "Left",
                "right" | "arrowright" => "Right",
                "up" | "arrowup" => "Up",
                "down" | "arrowdown" => "Down",
                "command" | "meta" | "cmd" => "Super_L",
                "shift" => "Shift_L",
                "capslock" => "Caps_Lock",
                "alt" | "option" => "Alt_L",
                "control" | "ctrl" => "Control_L",
                "f1" => "F1", "f2" => "F2", "f3" => "F3", "f4" => "F4",
                "f5" => "F5", "f6" => "F6", "f7" => "F7", "f8" => "F8",
                "f9" => "F9", "f10" => "F10", "f11" => "F11", "f12" => "F12",
                _ => return None,
            })
        }
        LogicalKey::MacCode(code) => Some(match *code {
            0 => "a", 1 => "s", 2 => "d", 3 => "f", 4 => "h", 5 => "g", 6 => "z",
            7 => "x", 8 => "c", 9 => "v", 11 => "b", 12 => "q", 13 => "w", 14 => "e",
            15 => "r", 16 => "y", 17 => "t", 18 => "1", 19 => "2", 20 => "3",
            21 => "4", 22 => "6", 23 => "5", 24 => "equal", 25 => "9", 26 => "7",
            27 => "minus", 28 => "8", 29 => "0", 30 => "bracketright", 31 => "o",
            32 => "u", 33 => "bracketleft", 34 => "i", 35 => "p", 36 => "Return",
            37 => "l", 38 => "j", 39 => "apostrophe", 40 => "k", 41 => "semicolon",
            42 => "backslash", 43 => "comma", 44 => "slash", 45 => "n", 46 => "m",
            47 => "period", 48 => "Tab", 49 => "space", 50 => "grave", 51 => "BackSpace",
            53 => "Escape", 55 => "Super_L", 56 => "Shift_L", 57 => "Caps_Lock",
            58 => "Alt_L", 59 => "Control_L",
            115 => "Home", 116 => "Page_Up", 117 => "Delete", 119 => "End", 121 => "Page_Down",
            122 => "F1", 120 => "F2", 99 => "F3", 118 => "F4", 96 => "F5", 97 => "F6",
            98 => "F7", 100 => "F8", 101 => "F9", 109 => "F10", 103 => "F11", 111 => "F12",
            123 => "Left", 124 => "Right", 125 => "Down", 126 => "Up",
            _ => return None,
        }),
    }
}

type FnXOpenDisplay = unsafe extern "C" fn(*const c_char) -> XDisplay;
type FnXCloseDisplay = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXFlush = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXAutoRepeatOn = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXAutoRepeatOff = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXStringToKeysym = unsafe extern "C" fn(*const c_char) -> c_ulong;
type FnXKeysymToKeycode = unsafe extern "C" fn(XDisplay, c_ulong) -> u8;
type FnXTestFakeMotionEvent = unsafe extern "C" fn(XDisplay, c_int, c_int, c_int, c_ulong) -> c_int;
type FnXTestFakeButtonEvent = unsafe extern "C" fn(XDisplay, c_uint, c_int, c_ulong) -> c_int;
type FnXTestFakeKeyEvent = unsafe extern "C" fn(XDisplay, c_uint, c_int, c_ulong) -> c_int;

struct XTestConn {
    _x11: DynLib,
    _xtst: DynLib,
    dpy: XDisplay,
    x_close: FnXCloseDisplay,
    x_flush: FnXFlush,
    x_auto_on: FnXAutoRepeatOn,
    x_auto_off: FnXAutoRepeatOff,
    x_str_to_ks: FnXStringToKeysym,
    x_ks_to_kc: FnXKeysymToKeycode,
    xtst_motion: FnXTestFakeMotionEvent,
    xtst_button: FnXTestFakeButtonEvent,
    xtst_key: FnXTestFakeKeyEvent,
}

unsafe impl Send for XTestConn {}

impl Drop for XTestConn {
    fn drop(&mut self) {
        if !self.dpy.is_null() {
            unsafe {
                let _ = (self.x_auto_on)(self.dpy);
                let _ = (self.x_close)(self.dpy);
            }
            self.dpy = std::ptr::null_mut();
        }
    }
}

impl XTestConn {
    fn open() -> Result<Self, String> {
        let x11 = DynLib::open_any(&["libX11.so.6", "libX11.so"])?;
        let xtst = DynLib::open_any(&["libXtst.so.6", "libXtst.so"])?;
        let x_open: FnXOpenDisplay = unsafe { x11.sym(c"XOpenDisplay") }?;
        let x_close: FnXCloseDisplay = unsafe { x11.sym(c"XCloseDisplay") }?;
        let x_flush: FnXFlush = unsafe { x11.sym(c"XFlush") }?;
        let x_auto_on: FnXAutoRepeatOn = unsafe { x11.sym(c"XAutoRepeatOn") }?;
        let x_auto_off: FnXAutoRepeatOff = unsafe { x11.sym(c"XAutoRepeatOff") }?;
        let x_str_to_ks: FnXStringToKeysym = unsafe { x11.sym(c"XStringToKeysym") }?;
        let x_ks_to_kc: FnXKeysymToKeycode = unsafe { x11.sym(c"XKeysymToKeycode") }?;
        let xtst_motion: FnXTestFakeMotionEvent = unsafe { xtst.sym(c"XTestFakeMotionEvent") }?;
        let xtst_button: FnXTestFakeButtonEvent = unsafe { xtst.sym(c"XTestFakeButtonEvent") }?;
        let xtst_key: FnXTestFakeKeyEvent = unsafe { xtst.sym(c"XTestFakeKeyEvent") }?;

        let dpy = unsafe { x_open(std::ptr::null()) };
        if dpy.is_null() {
            return Err("XOpenDisplay failed".to_string());
        }
        Ok(Self {
            _x11: x11,
            _xtst: xtst,
            dpy,
            x_close,
            x_flush,
            x_auto_on,
            x_auto_off,
            x_str_to_ks,
            x_ks_to_kc,
            xtst_motion,
            xtst_button,
            xtst_key,
        })
    }
}

pub struct X11InputController {
    tracker: Mutex<KeyHoldTracker>,
    conn: Mutex<Option<XTestConn>>,
    scroll_rem_x: Mutex<f64>,
    scroll_rem_y: Mutex<f64>,
}

impl Default for X11InputController {
    fn default() -> Self {
        Self {
            tracker: Mutex::new(KeyHoldTracker::default()),
            conn: Mutex::new(None),
            scroll_rem_x: Mutex::new(0.0),
            scroll_rem_y: Mutex::new(0.0),
        }
    }
}

impl X11InputController {
    fn with_conn<F>(&self, f: F) -> Result<(), Error>
    where
        F: FnOnce(&XTestConn),
    {
        let mut guard = self.conn.lock().unwrap();
        if guard.is_none() {
            *guard = XTestConn::open().ok();
        }
        if let Some(ref c) = *guard {
            f(c);
            unsafe {
                let _ = (c.x_flush)(c.dpy);
            }
            Ok(())
        } else {
            Err(Error::other("XTest connection unavailable"))
        }
    }

    pub fn sweep_watchdog(&self) {
        let (actions, ar) = self.tracker.lock().unwrap().sweep_expired(Instant::now());
        if actions.is_empty() && ar.is_none() {
            return;
        }
        let _ = self.with_conn(|c| {
            for a in &actions {
                inject_x11_key(c, &a.key, a.down);
            }
            if let Some(enable) = ar {
                unsafe {
                    if enable {
                        let _ = (c.x_auto_on)(c.dpy);
                    } else {
                        let _ = (c.x_auto_off)(c.dpy);
                    }
                }
            }
        });
    }

    pub fn send(&self, events: &[InputEvent]) -> Result<(), Error> {
        let now = Instant::now();
        let (expired, exp_ar) = self.tracker.lock().unwrap().sweep_expired(now);
        self.with_conn(|c| {
            for a in &expired {
                inject_x11_key(c, &a.key, a.down);
            }
            if let Some(enable) = exp_ar {
                unsafe {
                    if enable {
                        let _ = (c.x_auto_on)(c.dpy);
                    } else {
                        let _ = (c.x_auto_off)(c.dpy);
                    }
                }
            }
            for ev in events {
                match ev.kind.as_str() {
                    "mouse_move" | "mouse_down" | "mouse_up" => {
                        if let Ok(mon) = find_x11_monitor(ev.display_id) {
                            let px = mon.x + (ev.x.clamp(0.0, 1.0) * (mon.width - 1).max(0) as f64).round() as i32;
                            let py = mon.y + (ev.y.clamp(0.0, 1.0) * (mon.height - 1).max(0) as f64).round() as i32;
                            unsafe {
                                let _ = (c.xtst_motion)(c.dpy, -1, px, py, 0);
                            }
                        }
                        if ev.kind != "mouse_move" {
                            let down = ev.kind == "mouse_down";
                            self.tracker.lock().unwrap().record_button(&ev.button, down);
                            let btn = match ev.button.as_str() {
                                "right" => 3,
                                "middle" => 2,
                                _ => 1,
                            };
                            unsafe {
                                let _ = (c.xtst_button)(c.dpy, btn, if down { 1 } else { 0 }, 0);
                            }
                        }
                    }
                    "scroll" => {
                        let (dx, dy) = {
                            let mut rx = self.scroll_rem_x.lock().unwrap();
                            let mut ry = self.scroll_rem_y.lock().unwrap();
                            if ev.precise || !ev.scroll_phase.is_empty() {
                                if matches!(ev.scroll_phase.as_str(), "began" | "cancelled" | "momentum_ended") {
                                    *rx = 0.0;
                                    *ry = 0.0;
                                }
                                *ry += ev.delta_y;
                                *rx += ev.delta_x;
                                let wy = ry.trunc() as i32;
                                let wx = rx.trunc() as i32;
                                *ry -= wy as f64;
                                *rx -= wx as f64;
                                (wx, wy)
                            } else {
                                (ev.delta_x.round() as i32, ev.delta_y.round() as i32)
                            }
                        };
                        let v_btn = if dy > 0 { 4 } else { 5 };
                        for _ in 0..dy.abs().min(20) {
                            unsafe {
                                let _ = (c.xtst_button)(c.dpy, v_btn, 1, 0);
                                let _ = (c.xtst_button)(c.dpy, v_btn, 0, 0);
                            }
                        }
                        let h_btn = if dx < 0 { 6 } else { 7 };
                        for _ in 0..dx.abs().min(20) {
                            unsafe {
                                let _ = (c.xtst_button)(c.dpy, h_btn, 1, 0);
                                let _ = (c.xtst_button)(c.dpy, h_btn, 0, 0);
                            }
                        }
                    }
                    "key_down" | "key_up" => {
                        let (actions, ar) = self.tracker.lock().unwrap().process_key_event(ev, now);
                        for a in &actions {
                            inject_x11_key(c, &a.key, a.down);
                        }
                        if let Some(enable) = ar {
                            unsafe {
                                if enable {
                                    let _ = (c.x_auto_on)(c.dpy);
                                } else {
                                    let _ = (c.x_auto_off)(c.dpy);
                                }
                            }
                        }
                    }
                    "text" => {
                        for ch in ev.text.chars() {
                            if ch == '\n' {
                                inject_x11_key(c, &LogicalKey::Named("return".to_string()), true);
                                inject_x11_key(c, &LogicalKey::Named("return".to_string()), false);
                            } else if let Some(sym_name) = char_to_keysym_name(ch) {
                                let lk = LogicalKey::Named(sym_name.to_string());
                                inject_x11_key(c, &lk, true);
                                inject_x11_key(c, &lk, false);
                            }
                        }
                    }
                    _ => {}
                }
            }
        })
    }

    pub fn release(&self) -> Result<(), Error> {
        let (keys, btns, ar) = self.tracker.lock().unwrap().release_all();
        let _ = self.with_conn(|c| {
            for a in &keys {
                inject_x11_key(c, &a.key, false);
            }
            for b in &btns {
                let btn = match b.as_str() {
                    "right" => 3,
                    "middle" => 2,
                    _ => 1,
                };
                unsafe {
                    let _ = (c.xtst_button)(c.dpy, btn, 0, 0);
                }
            }
            if ar == Some(true) || !keys.is_empty() {
                unsafe {
                    let _ = (c.x_auto_on)(c.dpy);
                }
            }
        });
        Ok(())
    }
}

fn char_to_keysym_name(ch: char) -> Option<&'static str> {
    if ch.is_ascii_alphanumeric() {
        return key_to_x11_keysym_name(&LogicalKey::Named(ch.to_ascii_lowercase().to_string()));
    }
    match ch {
        ' ' => Some("space"),
        '-' => Some("-"),
        '=' => Some("="),
        '[' => Some("["),
        ']' => Some("]"),
        '\\' => Some("\\"),
        ';' => Some(";"),
        '\'' => Some("'"),
        ',' => Some(","),
        '.' => Some("."),
        '/' => Some("/"),
        '`' => Some("`"),
        _ => None,
    }
}

fn inject_x11_key(c: &XTestConn, key: &LogicalKey, down: bool) {
    let Some(name) = key_to_x11_keysym_name(key) else {
        return;
    };
    let Ok(cs) = CString::new(name) else {
        return;
    };
    unsafe {
        let ks = (c.x_str_to_ks)(cs.as_ptr());
        if ks == 0 {
            return;
        }
        let kc = (c.x_ks_to_kc)(c.dpy, ks);
        if kc != 0 {
            let _ = (c.xtst_key)(c.dpy, kc as c_uint, if down { 1 } else { 0 }, 0);
        }
    }
}

// ============================================================================
// XFixes Cursor + X11 Clipboard + EWMH Window & .desktop App Workspace
// ============================================================================

#[repr(C)]
struct XFixesCursorImage {
    x: i16,
    y: i16,
    width: u16,
    height: u16,
    xhot: u16,
    yhot: u16,
    cursor_serial: c_ulong,
    pixels: *mut c_ulong,
    atom: c_ulong,
    name: *const c_char,
}

type FnXFixesGetCursorImage = unsafe extern "C" fn(XDisplay) -> *mut XFixesCursorImage;
type FnXFree = unsafe extern "C" fn(*mut c_void) -> c_int;

pub fn classify_x11_cursor_name(name: &str) -> &'static str {
    let n = name.trim().to_ascii_lowercase();
    if n.contains("xterm") || n.contains("text") || n.contains("ibeam") {
        "text"
    } else if n.contains("hand") || n.contains("pointer") || n.contains("link") {
        "pointer"
    } else if n.contains("cross") {
        "crosshair"
    } else if n.contains("h_double_arrow") || n.contains("ew-resize") || n.contains("col-resize") {
        "resize_ew"
    } else if n.contains("v_double_arrow") || n.contains("ns-resize") || n.contains("row-resize") {
        "resize_ns"
    } else if n.contains("grab") || n.contains("fleur") || n.contains("move") {
        "grab"
    } else if n.contains("not-allowed") || n.contains("no-drop") || n.contains("crossed_circle") {
        "not_allowed"
    } else {
        "default"
    }
}

pub fn query_x11_cursor_state(display_id: u32) -> CursorState {
    let Ok(x11) = DynLib::open_any(&["libX11.so.6", "libX11.so"]) else {
        return CursorState { shape: "default".into(), x: 0.5, y: 0.5, visible: false };
    };
    let Ok(xfixes) = DynLib::open_any(&["libXfixes.so.3", "libXfixes.so"]) else {
        return CursorState { shape: "default".into(), x: 0.5, y: 0.5, visible: false };
    };
    let (Ok(x_open), Ok(x_close), Ok(x_free), Ok(xf_cursor)) = (unsafe {
        (
            x11.sym::<FnXOpenDisplay>(c"XOpenDisplay"),
            x11.sym::<FnXCloseDisplay>(c"XCloseDisplay"),
            x11.sym::<FnXFree>(c"XFree"),
            xfixes.sym::<FnXFixesGetCursorImage>(c"XFixesGetCursorImage"),
        )
    }) else {
        return CursorState { shape: "default".into(), x: 0.5, y: 0.5, visible: false };
    };
    let dpy = unsafe { x_open(std::ptr::null()) };
    if dpy.is_null() {
        return CursorState { shape: "default".into(), x: 0.5, y: 0.5, visible: false };
    }
    let cur = unsafe { xf_cursor(dpy) };
    if cur.is_null() {
        unsafe { x_close(dpy) };
        return CursorState { shape: "default".into(), x: 0.5, y: 0.5, visible: false };
    }
    let (cx, cy, shape) = unsafe {
        let name = if (*cur).name.is_null() {
            String::new()
        } else {
            CStr::from_ptr((*cur).name).to_string_lossy().into_owned()
        };
        let x = (*cur).x as i32;
        let y = (*cur).y as i32;
        x_free(cur.cast::<c_void>());
        x_close(dpy);
        (x, y, classify_x11_cursor_name(&name).to_string())
    };
    if let Ok(mon) = find_x11_monitor(display_id) {
        let inside = cx >= mon.x && cx < mon.x + mon.width && cy >= mon.y && cy < mon.y + mon.height;
        let nx = ((cx - mon.x) as f64 / mon.width.max(1) as f64).clamp(0.0, 1.0);
        let ny = ((cy - mon.y) as f64 / mon.height.max(1) as f64).clamp(0.0, 1.0);
        CursorState { shape, x: nx, y: ny, visible: inside }
    } else {
        CursorState { shape, x: 0.5, y: 0.5, visible: false }
    }
}

#[derive(Default)]
pub struct LinuxClipboardManager {
    state: Mutex<(i64, String, Vec<u8>)>,
}

impl LinuxClipboardManager {
    pub fn get(&self, last_change_count: i64) -> Result<ClipboardSnapshot, Error> {
        let text = read_clipboard_cmd(&["wl-paste", "--no-newline"], &[])
            .or_else(|| read_clipboard_cmd(&["xclip", "-o", "-selection", "clipboard"], &[]))
            .or_else(|| read_clipboard_cmd(&["xsel", "-ob"], &[]))
            .unwrap_or_default();
        let mut guard = self.state.lock().unwrap();
        if text != guard.1 {
            guard.0 += 1;
            guard.1 = text.clone();
            guard.2.clear();
        }
        let changed = last_change_count < 0 || guard.0 != last_change_count;
        Ok(ClipboardSnapshot {
            change_count: guard.0,
            changed,
            text: if changed { guard.1.clone() } else { String::new() },
            image_png: if changed { guard.2.clone() } else { Vec::new() },
        })
    }

    pub fn set_text(&self, text: String) -> Result<(), Error> {
        let ok = write_clipboard_cmd("wl-copy", &[], text.as_bytes())
            || write_clipboard_cmd("xclip", &["-i", "-selection", "clipboard"], text.as_bytes())
            || write_clipboard_cmd("xsel", &["-ib"], text.as_bytes());
        let mut guard = self.state.lock().unwrap();
        guard.0 += 1;
        guard.1 = text;
        guard.2.clear();
        if ok {
            Ok(())
        } else {
            Ok(())
        }
    }

    pub fn set_image(&self, png: Vec<u8>) -> Result<(), Error> {
        let _ = write_clipboard_cmd("wl-copy", &["--type", "image/png"], &png)
            || write_clipboard_cmd("xclip", &["-i", "-selection", "clipboard", "-t", "image/png"], &png);
        let mut guard = self.state.lock().unwrap();
        guard.0 += 1;
        guard.1.clear();
        guard.2 = png;
        Ok(())
    }
}

fn read_clipboard_cmd(cmd: &[&str], _extra: &[&str]) -> Option<String> {
    let out = std::process::Command::new(cmd[0]).args(&cmd[1..]).output().ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout).into_owned();
    Some(s)
}

fn write_clipboard_cmd(cmd: &str, args: &[&str], bytes: &[u8]) -> bool {
    use std::io::Write;
    let Ok(mut child) = std::process::Command::new(cmd)
        .args(args)
        .stdin(std::process::Stdio::piped())
        .spawn()
    else {
        return false;
    };
    if let Some(mut stdin) = child.stdin.take() {
        let _ = stdin.write_all(bytes);
    }
    child.wait().map(|s| s.success()).unwrap_or(false)
}

pub fn list_linux_windows() -> Result<Vec<Window>, Error> {
    let out = std::process::Command::new("wmctrl").arg("-lpG").output().ok();
    let Some(o) = out else { return Ok(Vec::new()) };
    if !o.status.success() {
        return Ok(Vec::new());
    }
    let self_pid = std::process::id() as i64;
    let mut wins = Vec::new();
    for line in String::from_utf8_lossy(&o.stdout).lines() {
        let parts: Vec<&str> = line.split_whitespace().collect();
        if parts.len() < 8 {
            continue;
        }
        let Ok(wid) = u32::from_str_radix(parts[0].trim_start_matches("0x"), 16) else { continue };
        let Ok(pid) = parts[2].parse::<i64>() else { continue };
        if pid == self_pid {
            continue;
        }
        let x = parts[3].parse::<f64>().unwrap_or(0.0);
        let y = parts[4].parse::<f64>().unwrap_or(0.0);
        let w = parts[5].parse::<i64>().unwrap_or(0);
        let h = parts[6].parse::<i64>().unwrap_or(0);
        let title = parts[8..].join(" ");
        wins.push(Window {
            id: wid,
            pid,
            app_name: parts[7].to_string(),
            bundle_id: parts[7].to_string(),
            title,
            width: w,
            height: h,
            x,
            y,
            is_on_screen: true,
            minimized: false,
            asking: false,
        });
    }
    Ok(wins)
}

pub fn list_desktop_apps() -> Result<Vec<AppEntry>, Error> {
    let mut out = Vec::new();
    let mut seen = HashSet::new();
    let dirs = [
        PathBuf::from("/usr/share/applications"),
        PathBuf::from("/usr/local/share/applications"),
    ];
    for dir in dirs {
        let Ok(entries) = std::fs::read_dir(&dir) else { continue };
        for entry in entries.flatten() {
            let p = entry.path();
            if p.extension().and_then(|e| e.to_str()) != Some("desktop") {
                continue;
            }
            let Ok(text) = std::fs::read_to_string(&p) else { continue };
            let mut name = String::new();
            let mut exec = String::new();
            let mut no_display = false;
            for line in text.lines() {
                if let Some(v) = line.strip_prefix("Name=") {
                    if name.is_empty() {
                        name = v.trim().to_string();
                    }
                } else if let Some(v) = line.strip_prefix("Exec=") {
                    if exec.is_empty() {
                        exec = v.trim().to_string();
                    }
                } else if line.trim() == "NoDisplay=true" {
                    no_display = true;
                }
            }
            if no_display || name.is_empty() || exec.is_empty() {
                continue;
            }
            let id = p.file_stem().and_then(|s| s.to_str()).unwrap_or("").to_string();
            let key = name.to_ascii_lowercase();
            if seen.insert(key.clone()) {
                out.push(AppEntry {
                    name,
                    bundle_id: id,
                    path: exec,
                    running: false,
                    pid: 0,
                    search_key: key,
                    icon_png: Vec::new(),
                });
            }
        }
    }
    Ok(out)
}

pub fn open_linux_app(bundle_id: &str, path: &str) -> Result<(), Error> {
    let target = if !path.trim().is_empty() {
        path.trim()
    } else {
        bundle_id.trim()
    };
    if target.is_empty() {
        return Err(Error::Module(LinuxhostError::TargetNotFound));
    }
    if !bundle_id.trim().is_empty() && path.trim().is_empty() {
        if std::process::Command::new("gtk-launch")
            .arg(bundle_id.trim())
            .spawn()
            .is_ok()
        {
            return Ok(());
        }
    }
    let bin = target.split_whitespace().next().unwrap_or(target);
    std::process::Command::new(bin)
        .spawn()
        .map_err(|_| Error::Module(LinuxhostError::TargetNotFound))?;
    Ok(())
}

pub fn focus_linux_window(pid: i64, window_id: u32, display_id: u32, fit: bool) -> Result<WindowPlacement, Error> {
    let mon = find_x11_monitor(display_id)?;
    let hex_id = format!("0x{window_id:08x}");
    let _ = std::process::Command::new("wmctrl")
        .args(["-i", "-a", &hex_id])
        .status();
    if fit {
        let mv = format!("0,{},{},{},{}", mon.x, mon.y, mon.width, mon.height);
        let _ = std::process::Command::new("wmctrl")
            .args(["-i", "-r", &hex_id, "-e", &mv])
            .status();
    }
    Ok(WindowPlacement {
        window_id,
        pid,
        actual_width: mon.width as i64,
        actual_height: mon.height as i64,
        area_width: mon.width as i64,
        area_height: mon.height as i64,
        fitted: fit,
        min_width_exceeded: false,
        zoom_steps: 0,
        zoomable: false,
    })
}

pub fn linux_window_action(pid: i64, window_id: u32, action: &str) -> Result<(), Error> {
    let hex_id = format!("0x{window_id:08x}");
    match action {
        "close" => {
            let _ = std::process::Command::new("wmctrl").args(["-i", "-c", &hex_id]).status();
            Ok(())
        }
        "minimize" => {
            let _ = std::process::Command::new("xdotool").args(["windowminimize", &window_id.to_string()]).status();
            Ok(())
        }
        "maximize" | "zoom" => {
            let _ = std::process::Command::new("wmctrl").args(["-i", "-r", &hex_id, "-b", "add,maximized_vert,maximized_horz"]).status();
            Ok(())
        }
        "restore" | "raise" => {
            let _ = std::process::Command::new("wmctrl").args(["-i", "-a", &hex_id]).status();
            Ok(())
        }
        "quit" | "force_quit" => {
            if pid > 0 && pid != std::process::id() as i64 {
                let sig = if action == "force_quit" { libc::SIGKILL } else { libc::SIGTERM };
                unsafe {
                    let _ = libc::kill(pid as libc::pid_t, sig);
                }
            }
            Ok(())
        }
        _ => Err(Error::Module(LinuxhostError::TargetReadOnly)),
    }
}

pub fn capture_window_png(window_id: u32) -> Result<Vec<u8>, Error> {
    let mon = find_x11_monitor(0)?;
    let mut cap = crate::x11_capture::X11Capturer::open(0, 0, mon.width.min(640) as u32, mon.height.min(480) as u32, Some(window_id as u64))
        .map_err(Error::other)?;
    let mut buf = Vec::new();
    let (w, h) = cap.grab_bgra(&mut buf).map_err(Error::other)?;
    encode_bgra_to_png(&buf, w, h, w * 4)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn key_ev(kind: &str, key: &str, seq: u64, repeat: bool) -> InputEvent {
        InputEvent {
            kind: kind.to_string(),
            key: key.to_string(),
            seq,
            repeat,
            ..Default::default()
        }
    }

    #[test]
    fn key_hold_anti_repeat_and_autorepeat_bracketing() {
        let mut tracker = KeyHoldTracker::default();
        let t0 = Instant::now();

        // First press injects key_down and turns XAutoRepeatOff (Some(false)).
        let (acts, ar) = tracker.process_key_event(&key_ev("key_down", "a", 1, false), t0);
        assert_eq!(acts.len(), 1);
        assert!(acts[0].down);
        assert_eq!(ar, Some(false));
        assert!(tracker.autorepeat_suppressed());

        // Duplicate key_down with repeat=false is dropped!
        let (acts2, ar2) = tracker.process_key_event(&key_ev("key_down", "a", 2, false), t0 + Duration::from_millis(200));
        assert!(acts2.is_empty());
        assert_eq!(ar2, None);

        // Explicit repeat=true passes through cleanly.
        let (acts3, _) = tracker.process_key_event(&key_ev("key_down", "a", 3, true), t0 + Duration::from_millis(250));
        assert_eq!(acts3.len(), 1);

        // Out-of-order seq is dropped.
        let (stale, _) = tracker.process_key_event(&key_ev("key_up", "a", 2, false), t0 + Duration::from_millis(260));
        assert!(stale.is_empty());

        // Proper key_up releases and restores XAutoRepeatOn (Some(true)).
        let (up, ar_up) = tracker.process_key_event(&key_ev("key_up", "a", 4, false), t0 + Duration::from_millis(300));
        assert_eq!(up.len(), 1);
        assert!(!up[0].down);
        assert_eq!(ar_up, Some(true));
        assert!(!tracker.autorepeat_suppressed());
    }

    #[test]
    fn key_hold_800ms_watchdog_releases_stuck_non_modifiers() {
        let mut tracker = KeyHoldTracker::default();
        let t0 = Instant::now();

        let _ = tracker.process_key_event(&key_ev("key_down", "k", 1, false), t0);
        let _ = tracker.process_key_event(&key_ev("key_down", "shift", 2, false), t0);
        assert_eq!(tracker.held_key_count(), 2);

        // Before 800ms: nothing expired.
        let (early, _) = tracker.sweep_expired(t0 + Duration::from_millis(799));
        assert!(early.is_empty());

        // At 800ms: non-modifier 'k' expires; modifier 'shift' stays held until release_all.
        let (expired, ar) = tracker.sweep_expired(t0 + Duration::from_millis(800));
        assert_eq!(expired, vec![KeyAction { key: LogicalKey::Named("k".into()), down: false }]);
        assert_eq!(ar, None); // shift still held
        assert_eq!(tracker.held_key_count(), 1);

        let (rem_keys, _, ar_rel) = tracker.release_all();
        assert_eq!(rem_keys, vec![KeyAction { key: LogicalKey::Named("shift".into()), down: false }]);
        assert_eq!(ar_rel, Some(true));
        assert_eq!(tracker.held_key_count(), 0);
    }
}
