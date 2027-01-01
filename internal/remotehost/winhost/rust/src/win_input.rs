use crate::mygo::{Error, InputCount, InputEvent, WinhostError};
use crate::win_displays::find_monitor;
use crate::win_reach;
use crate::win_system::{check_not_own_server_window, desktop, drops_input_of_kong, Desktop};
use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Condvar, Mutex};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use windows::Win32::Foundation::{HWND, POINT};
use windows::Win32::UI::Input::KeyboardAndMouse::{
    MapVirtualKeyW, SendInput, INPUT, INPUT_0, INPUT_KEYBOARD, INPUT_MOUSE, KEYBDINPUT,
    KEYBD_EVENT_FLAGS, KEYEVENTF_EXTENDEDKEY, KEYEVENTF_KEYUP, KEYEVENTF_UNICODE,
    MAPVK_VK_TO_VSC, MOUSEEVENTF_ABSOLUTE, MOUSEEVENTF_HWHEEL, MOUSEEVENTF_LEFTDOWN,
    MOUSEEVENTF_LEFTUP, MOUSEEVENTF_MIDDLEDOWN, MOUSEEVENTF_MIDDLEUP, MOUSEEVENTF_MOVE,
    MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP, MOUSEEVENTF_VIRTUALDESK, MOUSEEVENTF_WHEEL,
    MOUSEINPUT, MOUSE_EVENT_FLAGS, VIRTUAL_KEY, VK_0, VK_1, VK_2, VK_3, VK_4, VK_5, VK_6, VK_7,
    VK_8, VK_9, VK_A, VK_B, VK_BACK, VK_C, VK_CAPITAL, VK_D, VK_DELETE, VK_DOWN, VK_E, VK_END,
    VK_ESCAPE, VK_F, VK_F1, VK_F10, VK_F11, VK_F12, VK_F2, VK_F3, VK_F4, VK_F5, VK_F6, VK_F7,
    VK_F8, VK_F9, VK_G, VK_H, VK_HOME, VK_I, VK_J, VK_K, VK_L, VK_LCONTROL, VK_LEFT, VK_LMENU,
    VK_LSHIFT, VK_LWIN, VK_M, VK_N, VK_NEXT, VK_O, VK_OEM_1, VK_OEM_2, VK_OEM_3, VK_OEM_4,
    VK_OEM_5, VK_OEM_6, VK_OEM_7, VK_OEM_COMMA, VK_OEM_MINUS, VK_OEM_PERIOD, VK_OEM_PLUS, VK_P,
    VK_PRIOR, VK_Q, VK_R, VK_RETURN, VK_RIGHT, VK_S, VK_SPACE, VK_T, VK_TAB, VK_U, VK_UP, VK_V,
    VK_W, VK_X, VK_Y, VK_Z,
};
use windows::Win32::UI::WindowsAndMessaging::{
    GetForegroundWindow, GetSystemMetrics, GetWindowThreadProcessId, WindowFromPoint,
    SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN, SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN,
};

#[derive(Clone, Copy, PartialEq, Eq, Hash)]
enum MouseBtn {
    Left,
    Right,
    Middle,
}

impl MouseBtn {
    fn from_str(s: &str) -> Result<Self, Error> {
        match s {
            "" | "left" => Ok(MouseBtn::Left),
            "right" => Ok(MouseBtn::Right),
            "middle" => Ok(MouseBtn::Middle),
            _ => Err(Error::Module(WinhostError::TargetReadOnly)),
        }
    }

    fn down_flag(self) -> MOUSE_EVENT_FLAGS {
        match self {
            MouseBtn::Left => MOUSEEVENTF_LEFTDOWN,
            MouseBtn::Right => MOUSEEVENTF_RIGHTDOWN,
            MouseBtn::Middle => MOUSEEVENTF_MIDDLEDOWN,
        }
    }

    fn up_flag(self) -> MOUSE_EVENT_FLAGS {
        match self {
            MouseBtn::Left => MOUSEEVENTF_LEFTUP,
            MouseBtn::Right => MOUSEEVENTF_RIGHTUP,
            MouseBtn::Middle => MOUSEEVENTF_MIDDLEUP,
        }
    }
}

pub(crate) const STUCK_KEY_TIMEOUT_MS: u64 = 800;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) struct HeldKeyInfo {
    pub extended: bool,
    pub modifier: bool,
    pub last_down_at: Instant,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum KeyTransition {
    EmitPress,
    IgnoreDuplicate,
    EmitRelease,
}

#[derive(Default)]
pub(crate) struct KeyHoldTracker {
    held: HashMap<u16, HeldKeyInfo>,
}

impl KeyHoldTracker {
    pub fn on_key_event(
        &mut self,
        vk: u16,
        extended: bool,
        modifier: bool,
        down: bool,
        repeat: bool,
        now: Instant,
    ) -> KeyTransition {
        if down {
            if let Some(entry) = self.held.get_mut(&vk) {
                if !repeat {
                    return KeyTransition::IgnoreDuplicate;
                }
                entry.extended = extended;
                entry.last_down_at = now;
                return KeyTransition::EmitPress;
            }
            self.held.insert(
                vk,
                HeldKeyInfo {
                    extended,
                    modifier,
                    last_down_at: now,
                },
            );
            KeyTransition::EmitPress
        } else {
            self.held.remove(&vk);
            KeyTransition::EmitRelease
        }
    }

    pub fn is_held(&self, vk: u16) -> bool {
        self.held.contains_key(&vk)
    }

    pub fn next_stuck_deadline(&self, timeout: Duration) -> Option<Instant> {
        self.held
            .values()
            .filter(|info| !info.modifier)
            .map(|info| info.last_down_at + timeout)
            .min()
    }

    pub fn expire_stuck(&mut self, now: Instant, timeout: Duration) -> Vec<(u16, bool)> {
        let mut expired = Vec::new();
        self.held.retain(|&vk, info| {
            if !info.modifier && now.saturating_duration_since(info.last_down_at) >= timeout {
                expired.push((vk, info.extended));
                false
            } else {
                true
            }
        });
        expired
    }

    pub fn drain_all(&mut self) -> Vec<(u16, bool)> {
        self.held
            .drain()
            .map(|(vk, info)| (vk, info.extended))
            .collect()
    }
}

#[derive(Default)]
struct InputState {
    key_tracker: KeyHoldTracker,
    held_buttons: HashSet<MouseBtn>,
    closed: bool,
    scroll_rem_x: f64,
    scroll_rem_y: f64,
}

pub struct InputController {
    shared: Arc<(Mutex<InputState>, Condvar)>,
    watchdog: Mutex<Option<JoinHandle<()>>>,
}

impl Default for InputController {
    fn default() -> Self {
        Self {
            shared: Arc::new((Mutex::new(InputState::default()), Condvar::new())),
            watchdog: Mutex::new(None),
        }
    }
}

impl Drop for InputController {
    fn drop(&mut self) {
        self.close();
        if let Some(handle) = self.watchdog.lock().unwrap().take() {
            let _ = handle.join();
        }
    }
}

fn key_spec(key: &str) -> Option<(VIRTUAL_KEY, bool)> {
    let lower = key.trim().to_ascii_lowercase();
    let trimmed = if lower.starts_with("key") && lower.len() == 4 {
        &lower[3..]
    } else if lower.starts_with("digit") && lower.len() == 6 {
        &lower[5..]
    } else {
        lower.as_str()
    };
    let res = match trimmed {
        "a" => (VK_A, false),
        "b" => (VK_B, false),
        "c" => (VK_C, false),
        "d" => (VK_D, false),
        "e" => (VK_E, false),
        "f" => (VK_F, false),
        "g" => (VK_G, false),
        "h" => (VK_H, false),
        "i" => (VK_I, false),
        "j" => (VK_J, false),
        "k" => (VK_K, false),
        "l" => (VK_L, false),
        "m" => (VK_M, false),
        "n" => (VK_N, false),
        "o" => (VK_O, false),
        "p" => (VK_P, false),
        "q" => (VK_Q, false),
        "r" => (VK_R, false),
        "s" => (VK_S, false),
        "t" => (VK_T, false),
        "u" => (VK_U, false),
        "v" => (VK_V, false),
        "w" => (VK_W, false),
        "x" => (VK_X, false),
        "y" => (VK_Y, false),
        "z" => (VK_Z, false),
        "0" => (VK_0, false),
        "1" => (VK_1, false),
        "2" => (VK_2, false),
        "3" => (VK_3, false),
        "4" => (VK_4, false),
        "5" => (VK_5, false),
        "6" => (VK_6, false),
        "7" => (VK_7, false),
        "8" => (VK_8, false),
        "9" => (VK_9, false),
        "=" => (VK_OEM_PLUS, false),
        "-" => (VK_OEM_MINUS, false),
        "[" => (VK_OEM_4, false),
        "]" => (VK_OEM_6, false),
        "\\" => (VK_OEM_5, false),
        ";" => (VK_OEM_1, false),
        "'" => (VK_OEM_7, false),
        "," => (VK_OEM_COMMA, false),
        "." => (VK_OEM_PERIOD, false),
        "/" => (VK_OEM_2, false),
        "`" => (VK_OEM_3, false),
        "enter" | "return" => (VK_RETURN, false),
        "tab" => (VK_TAB, false),
        "space" | " " => (VK_SPACE, false),
        "backspace" => (VK_BACK, false),
        "escape" | "esc" => (VK_ESCAPE, false),
        "delete" => (VK_DELETE, true),
        "home" => (VK_HOME, true),
        "end" => (VK_END, true),
        "pageup" => (VK_PRIOR, true),
        "pagedown" => (VK_NEXT, true),
        "left" | "arrowleft" => (VK_LEFT, true),
        "right" | "arrowright" => (VK_RIGHT, true),
        "up" | "arrowup" => (VK_UP, true),
        "down" | "arrowdown" => (VK_DOWN, true),
        "command" | "meta" | "cmd" => (VK_LWIN, true),
        "shift" => (VK_LSHIFT, false),
        "capslock" => (VK_CAPITAL, false),
        "alt" | "option" => (VK_LMENU, false),
        "control" | "ctrl" => (VK_LCONTROL, false),
        "f1" => (VK_F1, false),
        "f2" => (VK_F2, false),
        "f3" => (VK_F3, false),
        "f4" => (VK_F4, false),
        "f5" => (VK_F5, false),
        "f6" => (VK_F6, false),
        "f7" => (VK_F7, false),
        "f8" => (VK_F8, false),
        "f9" => (VK_F9, false),
        "f10" => (VK_F10, false),
        "f11" => (VK_F11, false),
        "f12" => (VK_F12, false),
        _ => return None,
    };
    Some(res)
}

fn mac_keycode_to_vk(code: i64) -> Option<(VIRTUAL_KEY, bool)> {
    let pair = match code {
        0 => (VK_A, false),
        1 => (VK_S, false),
        2 => (VK_D, false),
        3 => (VK_F, false),
        4 => (VK_H, false),
        5 => (VK_G, false),
        6 => (VK_Z, false),
        7 => (VK_X, false),
        8 => (VK_C, false),
        9 => (VK_V, false),
        11 => (VK_B, false),
        12 => (VK_Q, false),
        13 => (VK_W, false),
        14 => (VK_E, false),
        15 => (VK_R, false),
        16 => (VK_Y, false),
        17 => (VK_T, false),
        18 => (VK_1, false),
        19 => (VK_2, false),
        20 => (VK_3, false),
        21 => (VK_4, false),
        22 => (VK_6, false),
        23 => (VK_5, false),
        24 => (VK_OEM_PLUS, false),
        25 => (VK_9, false),
        26 => (VK_7, false),
        27 => (VK_OEM_MINUS, false),
        28 => (VK_8, false),
        29 => (VK_0, false),
        30 => (VK_OEM_6, false),
        31 => (VK_O, false),
        32 => (VK_U, false),
        33 => (VK_OEM_4, false),
        34 => (VK_I, false),
        35 => (VK_P, false),
        36 => (VK_RETURN, false),
        37 => (VK_L, false),
        38 => (VK_J, false),
        39 => (VK_OEM_7, false),
        40 => (VK_K, false),
        41 => (VK_OEM_1, false),
        42 => (VK_OEM_5, false),
        43 => (VK_OEM_COMMA, false),
        44 => (VK_OEM_2, false),
        45 => (VK_N, false),
        46 => (VK_M, false),
        47 => (VK_OEM_PERIOD, false),
        48 => (VK_TAB, false),
        49 => (VK_SPACE, false),
        50 => (VK_OEM_3, false),
        51 => (VK_BACK, false),
        53 => (VK_ESCAPE, false),
        55 => (VK_LWIN, true),
        56 => (VK_LSHIFT, false),
        57 => (VK_CAPITAL, false),
        58 => (VK_LMENU, false),
        59 => (VK_LCONTROL, false),
        96 => (VK_F5, false),
        97 => (VK_F6, false),
        98 => (VK_F7, false),
        99 => (VK_F3, false),
        100 => (VK_F8, false),
        101 => (VK_F9, false),
        103 => (VK_F11, false),
        109 => (VK_F10, false),
        111 => (VK_F12, false),
        115 => (VK_HOME, true),
        116 => (VK_PRIOR, true),
        117 => (VK_DELETE, true),
        118 => (VK_F4, false),
        119 => (VK_END, true),
        120 => (VK_F2, false),
        121 => (VK_NEXT, true),
        122 => (VK_F1, false),
        123 => (VK_LEFT, true),
        124 => (VK_RIGHT, true),
        125 => (VK_DOWN, true),
        126 => (VK_UP, true),
        _ => return None,
    };
    Some(pair)
}

fn modifier_vk(name: &str) -> Option<(VIRTUAL_KEY, bool)> {
    match name {
        "cmd" => Some((VK_LWIN, true)),
        "ctrl" => Some((VK_LCONTROL, false)),
        "alt" => Some((VK_LMENU, false)),
        "shift" => Some((VK_LSHIFT, false)),
        "fn" => None,
        _ => None,
    }
}

fn is_modifier_vk(vk: u16) -> bool {
    matches!(
        VIRTUAL_KEY(vk),
        VK_LWIN | VK_LCONTROL | VK_LMENU | VK_LSHIFT | VK_CAPITAL
    )
}

fn make_key_input(vk: VIRTUAL_KEY, extended: bool, down: bool) -> INPUT {
    let scan = unsafe { MapVirtualKeyW(vk.0 as u32, MAPVK_VK_TO_VSC) } as u16;
    let mut flags = KEYBD_EVENT_FLAGS(0);
    if extended {
        flags |= KEYEVENTF_EXTENDEDKEY;
    }
    if !down {
        flags |= KEYEVENTF_KEYUP;
    }
    INPUT {
        r#type: INPUT_KEYBOARD,
        Anonymous: INPUT_0 {
            ki: KEYBDINPUT {
                wVk: vk,
                wScan: scan,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

fn make_mouse_input(dx: i32, dy: i32, data: u32, flags: MOUSE_EVENT_FLAGS) -> INPUT {
    INPUT {
        r#type: INPUT_MOUSE,
        Anonymous: INPUT_0 {
            mi: MOUSEINPUT {
                dx,
                dy,
                mouseData: data,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

fn resolve_abs_point(display_id: u32, x: f64, y: f64) -> Result<(POINT, i32, i32), Error> {
    let mon = find_monitor(display_id)?;
    let nx = x.clamp(0.0, 1.0);
    let ny = y.clamp(0.0, 1.0);
    let px = mon.phys_x
        + (nx * ((mon.phys_w - 1).max(0) as f64)).round() as i32;
    let py = mon.phys_y
        + (ny * ((mon.phys_h - 1).max(0) as f64)).round() as i32;

    let vx = unsafe { GetSystemMetrics(SM_XVIRTUALSCREEN) };
    let vy = unsafe { GetSystemMetrics(SM_YVIRTUALSCREEN) };
    let vw = unsafe { GetSystemMetrics(SM_CXVIRTUALSCREEN) }.max(1);
    let vh = unsafe { GetSystemMetrics(SM_CYVIRTUALSCREEN) }.max(1);

    let abs_x = (((px - vx) as f64 * 65535.0) / ((vw - 1).max(1) as f64))
        .round()
        .clamp(0.0, 65535.0) as i32;
    let abs_y = (((py - vy) as f64 * 65535.0) / ((vh - 1).max(1) as f64))
        .round()
        .clamp(0.0, 65535.0) as i32;
    Ok((POINT { x: px, y: py }, abs_x, abs_y))
}

const OWN_WINDOW: &str = "a window of Kong";
const ADMIN_WINDOW: &str = "a window of a program with administrator rights";
const ATTENTION: &str = "Windows takes Ctrl+Alt+Delete from no program";
const NO_WINDOW: &str = "the screen is locked, or Windows shows a question that only a person can answer";

/// What the computer did not take so far, and why the last time.
#[derive(Default)]
struct Refusals {
    count: i64,
    why: &'static str,
    /// When the helper would have got it through, and was missing.
    for_helper: Option<Instant>,
}

static REFUSALS: Mutex<Refusals> = Mutex::new(Refusals { count: 0, why: "", for_helper: None });

/// How long ago a window may have asked for the missing helper.
const JUST_NOW: Duration = Duration::from_secs(5);

/// True when input just failed that Kong's helper gets through.
pub fn missed_helper() -> bool {
    REFUSALS.lock().unwrap().for_helper.is_some_and(|at| at.elapsed() < JUST_NOW)
}

fn note_refused(why: &'static str) {
    let mut refusals = REFUSALS.lock().unwrap();
    refusals.count += 1;
    refusals.why = why;
}

pub fn input_count() -> InputCount {
    let refusals = REFUSALS.lock().unwrap();
    InputCount { refused: refusals.count, why: refusals.why.to_string() }
}

/// How input gets to a window.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Way {
    /// A window of Kong's own never gets any.
    Never,
    Directly,
    /// Windows keeps it from Kong, and lets Kong's helper through.
    ByHelper,
}

fn way_to(window: impl FnOnce() -> HWND, pressing: bool) -> Way {
    if desktop() == Desktop::Secure {
        return by_helper(NO_WINDOW, pressing);
    }
    let hwnd = window();
    if hwnd.is_invalid() {
        return Way::Directly;
    }
    let mut pid = 0u32;
    unsafe { GetWindowThreadProcessId(hwnd, Some(&mut pid)) };
    if check_not_own_server_window(pid).is_err() {
        if pressing {
            note_refused(OWN_WINDOW);
        }
        return Way::Never;
    }
    if drops_input_of_kong(pid) {
        return by_helper(ADMIN_WINDOW, pressing);
    }
    Way::Directly
}

/// Without a helper the input still goes out, in case Windows changes its mind,
/// but it counts as refused.
fn by_helper(why: &'static str, pressing: bool) -> Way {
    if win_reach::ready(false) {
        return Way::ByHelper;
    }
    if pressing {
        note_refused(why);
        REFUSALS.lock().unwrap().for_helper = Some(Instant::now());
    }
    Way::Directly
}

fn way_to_point(pt: POINT, pressing: bool) -> Way {
    let way = way_to(|| unsafe { WindowFromPoint(pt) }, pressing);
    if way != Way::Directly {
        return way;
    }
    // While a window of a higher program is in front, Windows also drops a
    // click into an ordinary one beside it.
    let mut front = 0u32;
    unsafe { GetWindowThreadProcessId(GetForegroundWindow(), Some(&mut front)) };
    if front != 0 && drops_input_of_kong(front) {
        return by_helper(ADMIN_WINDOW, pressing);
    }
    way
}

fn way_to_keyboard(pressing: bool) -> Way {
    way_to(|| unsafe { GetForegroundWindow() }, pressing)
}

fn dispatch_inputs(inputs: &[INPUT], way: Way) {
    if inputs.is_empty() {
        return;
    }
    let taken = match way {
        Way::ByHelper => win_reach::send(inputs).unwrap_or(0),
        _ => unsafe { SendInput(inputs, std::mem::size_of::<INPUT>() as i32) as usize },
    };
    if taken < inputs.len() {
        note_refused(NO_WINDOW);
    }
}

/// A key pressed and let go, with another one held if there is one.
pub(crate) fn key_press(key: VIRTUAL_KEY, with: Option<VIRTUAL_KEY>) -> Vec<INPUT> {
    let mut out = Vec::with_capacity(4);
    out.extend(with.map(|held| make_key_input(held, false, true)));
    out.push(make_key_input(key, false, true));
    out.push(make_key_input(key, false, false));
    out.extend(with.map(|held| make_key_input(held, false, false)));
    out
}

/// A text as it is, whatever the keyboard has.
pub(crate) fn text_inputs(text: &str) -> Vec<INPUT> {
    let unit = |unit: u16, up: KEYBD_EVENT_FLAGS| INPUT {
        r#type: INPUT_KEYBOARD,
        Anonymous: INPUT_0 {
            ki: KEYBDINPUT {
                wVk: VIRTUAL_KEY(0),
                wScan: unit,
                dwFlags: KEYEVENTF_UNICODE | up,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    };
    text.encode_utf16()
        .flat_map(|u| [unit(u, KEYBD_EVENT_FLAGS(0)), unit(u, KEYEVENTF_KEYUP)])
        .collect()
}

impl InputController {
    fn ensure_watchdog_started(&self) {
        let mut slot = self.watchdog.lock().unwrap();
        if slot.is_some() {
            return;
        }
        let shared = Arc::clone(&self.shared);
        let timeout = Duration::from_millis(STUCK_KEY_TIMEOUT_MS);
        let handle = std::thread::Builder::new()
            .name("winhost-key-watchdog".to_string())
            .spawn(move || {
                let (lock, cvar) = &*shared;
                let mut state = lock.lock().unwrap();
                loop {
                    if state.closed {
                        break;
                    }
                    let Some(deadline) = state.key_tracker.next_stuck_deadline(timeout) else {
                        state = cvar.wait(state).unwrap();
                        continue;
                    };
                    let now = Instant::now();
                    if now < deadline {
                        let (next_state, _) = cvar.wait_timeout(state, deadline - now).unwrap();
                        state = next_state;
                        continue;
                    }
                    let expired = state.key_tracker.expire_stuck(now, timeout);
                    if expired.is_empty() {
                        continue;
                    }
                    let batch: Vec<INPUT> = expired
                        .into_iter()
                        .map(|(vk, ext)| make_key_input(VIRTUAL_KEY(vk), ext, false))
                        .collect();
                    drop(state);
                    dispatch_inputs(&batch, way_to_keyboard(false));
                    state = lock.lock().unwrap();
                }
            })
            .ok();
        *slot = handle;
    }

    pub fn send(&self, events: Vec<InputEvent>) -> Result<(), Error> {
        let (lock, cvar) = &*self.shared;
        let mut state = lock.lock().unwrap();
        if state.closed {
            return Err(Error::other("input controller closed"));
        }
        let mut batch: Vec<INPUT> = Vec::with_capacity(events.len() * 2);
        let mut need_watchdog = false;
        let mut attention = false;
        // One event for the helper takes all of them there, in their order.
        let mut way = Way::Directly;

        for ev in events {
            match ev.kind.as_str() {
                "mouse_move" | "mouse_down" | "mouse_up" => {
                    let (pt, abs_x, abs_y) = match resolve_abs_point(ev.display_id, ev.x, ev.y) {
                        Ok(v) => v,
                        Err(_) => continue,
                    };
                    match way_to_point(pt, ev.kind == "mouse_down") {
                        Way::Never if ev.kind != "mouse_move" => continue,
                        Way::ByHelper => way = Way::ByHelper,
                        _ => {}
                    }
                    let mut flags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
                    match ev.kind.as_str() {
                        "mouse_down" => {
                            let Ok(btn) = MouseBtn::from_str(&ev.button) else {
                                continue;
                            };
                            flags |= btn.down_flag();
                            state.held_buttons.insert(btn);
                        }
                        "mouse_up" => {
                            let Ok(btn) = MouseBtn::from_str(&ev.button) else {
                                continue;
                            };
                            flags |= btn.up_flag();
                            state.held_buttons.remove(&btn);
                        }
                        _ => {}
                    }
                    batch.push(make_mouse_input(abs_x, abs_y, 0, flags));
                }
                "scroll" => {
                    let (pt, abs_x, abs_y) = match resolve_abs_point(ev.display_id, ev.x, ev.y) {
                        Ok(v) => v,
                        Err(_) => continue,
                    };
                    match way_to_point(pt, true) {
                        Way::Never => continue,
                        Way::ByHelper => way = Way::ByHelper,
                        Way::Directly => {}
                    }
                    let (dx, dy) = if ev.precise || !ev.scroll_phase.is_empty() {
                        if ev.scroll_phase == "began"
                            || ev.scroll_phase == "cancelled"
                            || ev.scroll_phase == "momentum_ended"
                        {
                            state.scroll_rem_x = 0.0;
                            state.scroll_rem_y = 0.0;
                        }
                        state.scroll_rem_y += ev.delta_y * 10.0;
                        state.scroll_rem_x += -ev.delta_x * 10.0;
                        let wy = state.scroll_rem_y.trunc();
                        let wx = state.scroll_rem_x.trunc();
                        state.scroll_rem_y -= wy;
                        state.scroll_rem_x -= wx;
                        (wx as i32, wy as i32)
                    } else {
                        let scale = 12.0;
                        ((-ev.delta_x * scale).round() as i32, (ev.delta_y * scale).round() as i32)
                    };
                    if ev.x > 0.0 || ev.y > 0.0 {
                        batch.push(make_mouse_input(
                            abs_x,
                            abs_y,
                            0,
                            MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK,
                        ));
                    }
                    if dy != 0 {
                        batch.push(make_mouse_input(0, 0, dy as u32, MOUSEEVENTF_WHEEL));
                    }
                    if dx != 0 {
                        batch.push(make_mouse_input(0, 0, dx as u32, MOUSEEVENTF_HWHEEL));
                    }
                }
                "key_down" | "key_up" => {
                    let down = ev.kind == "key_down";
                    match way_to_keyboard(down && !ev.repeat) {
                        Way::Never => continue,
                        Way::ByHelper => way = Way::ByHelper,
                        Way::Directly => {}
                    }
                    let spec = key_spec(&ev.key).or_else(|| {
                        if ev.has_key_code {
                            mac_keycode_to_vk(ev.key_code)
                        } else {
                            None
                        }
                    });
                    let Some((vk, extended)) = spec else {
                        continue;
                    };
                    let now = Instant::now();
                    let modifier = is_modifier_vk(vk.0);
                    if modifier {
                        match state.key_tracker.on_key_event(
                            vk.0,
                            extended,
                            true,
                            down,
                            ev.repeat,
                            now,
                        ) {
                            KeyTransition::IgnoreDuplicate => continue,
                            KeyTransition::EmitPress | KeyTransition::EmitRelease => {
                                batch.push(make_key_input(vk, extended, down));
                            }
                        }
                    } else {
                        let transition = state.key_tracker.on_key_event(
                            vk.0,
                            extended,
                            false,
                            down,
                            ev.repeat,
                            now,
                        );
                        match transition {
                            KeyTransition::IgnoreDuplicate => continue,
                            KeyTransition::EmitPress => {
                                let held = |key: VIRTUAL_KEY| {
                                    state.key_tracker.is_held(key.0)
                                        || ev.modifiers.iter().filter_map(|m| modifier_vk(m)).any(|(m, _)| m == key)
                                };
                                if vk == VK_DELETE && held(VK_LCONTROL) && held(VK_LMENU) {
                                    attention = by_helper(ATTENTION, true) == Way::ByHelper;
                                    continue;
                                }
                                let mut transient_mods = Vec::new();
                                for m in &ev.modifiers {
                                    if let Some((mvk, mext)) = modifier_vk(m) {
                                        if !state.key_tracker.is_held(mvk.0) {
                                            transient_mods.push((mvk, mext));
                                        }
                                    }
                                }
                                for &(mvk, mext) in &transient_mods {
                                    batch.push(make_key_input(mvk, mext, true));
                                }
                                batch.push(make_key_input(vk, extended, true));
                                for &(mvk, mext) in transient_mods.iter().rev() {
                                    batch.push(make_key_input(mvk, mext, false));
                                }
                                need_watchdog = true;
                            }
                            KeyTransition::EmitRelease => {
                                batch.push(make_key_input(vk, extended, false));
                            }
                        }
                    }
                }
                "text" => {
                    if ev.text.is_empty() {
                        continue;
                    }
                    match way_to_keyboard(true) {
                        Way::Never => continue,
                        Way::ByHelper => way = Way::ByHelper,
                        Way::Directly => {}
                    }
                    batch.extend(text_inputs(&ev.text));
                }
                _ => {}
            }
        }
        drop(state);
        dispatch_inputs(&batch, way);
        if attention && win_reach::attention().is_err() {
            note_refused(ATTENTION);
        }
        if need_watchdog {
            self.ensure_watchdog_started();
            cvar.notify_one();
        }
        Ok(())
    }

    pub fn release(&self) -> Result<(), Error> {
        let (lock, cvar) = &*self.shared;
        let batch = {
            let mut state = lock.lock().unwrap();
            take_release_inputs(&mut state)
        };
        cvar.notify_one();
        dispatch_inputs(&batch, way_to_keyboard(false));
        Ok(())
    }

    pub fn close(&self) {
        let (lock, cvar) = &*self.shared;
        let batch = {
            let mut state = lock.lock().unwrap();
            state.closed = true;
            take_release_inputs(&mut state)
        };
        cvar.notify_all();
        dispatch_inputs(&batch, way_to_keyboard(false));
    }
}

fn take_release_inputs(state: &mut InputState) -> Vec<INPUT> {
    let mut batch = Vec::new();
    for (vk_raw, ext) in state.key_tracker.drain_all() {
        batch.push(make_key_input(VIRTUAL_KEY(vk_raw), ext, false));
    }
    for &btn in &state.held_buttons {
        batch.push(make_mouse_input(0, 0, 0, btn.up_flag()));
    }
    state.held_buttons.clear();
    batch
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn anti_repeat_blocks_duplicate_non_repeat_key_down_and_allows_repeat() {
        let mut tracker = KeyHoldTracker::default();
        let t0 = Instant::now();

        assert_eq!(
            tracker.on_key_event(0x41, false, false, true, false, t0),
            KeyTransition::EmitPress
        );
        assert!(tracker.is_held(0x41));

        // Duplicate key_down with repeat=false must be suppressed and not refresh timestamp.
        let t1 = t0 + Duration::from_millis(500);
        assert_eq!(
            tracker.on_key_event(0x41, false, false, true, false, t1),
            KeyTransition::IgnoreDuplicate
        );
        assert_eq!(
            tracker.next_stuck_deadline(Duration::from_millis(STUCK_KEY_TIMEOUT_MS)),
            Some(t0 + Duration::from_millis(STUCK_KEY_TIMEOUT_MS))
        );

        // Legitimate repeat=true refreshes the stuck-key timestamp and emits press.
        let t2 = t0 + Duration::from_millis(600);
        assert_eq!(
            tracker.on_key_event(0x41, false, false, true, true, t2),
            KeyTransition::EmitPress
        );
        assert_eq!(
            tracker.next_stuck_deadline(Duration::from_millis(STUCK_KEY_TIMEOUT_MS)),
            Some(t2 + Duration::from_millis(STUCK_KEY_TIMEOUT_MS))
        );

        assert_eq!(
            tracker.on_key_event(0x41, false, false, false, false, t2),
            KeyTransition::EmitRelease
        );
        assert!(!tracker.is_held(0x41));
    }

    #[test]
    fn stuck_key_watchdog_expires_non_modifiers_at_800ms_and_keeps_modifiers() {
        let mut tracker = KeyHoldTracker::default();
        let t0 = Instant::now();
        let timeout = Duration::from_millis(STUCK_KEY_TIMEOUT_MS);

        assert_eq!(
            tracker.on_key_event(0x57, false, false, true, false, t0), // 'W'
            KeyTransition::EmitPress
        );
        assert_eq!(
            tracker.on_key_event(0xA0, false, true, true, false, t0), // LSHIFT modifier
            KeyTransition::EmitPress
        );

        assert!(tracker
            .expire_stuck(t0 + Duration::from_millis(799), timeout)
            .is_empty());
        let expired = tracker.expire_stuck(t0 + Duration::from_millis(800), timeout);
        assert_eq!(expired, vec![(0x57, false)]);
        assert!(!tracker.is_held(0x57));
        assert!(tracker.is_held(0xA0));

        let remaining = tracker.drain_all();
        assert_eq!(remaining, vec![(0xA0, false)]);
    }
}
