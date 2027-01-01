use crate::mygo::{Error, PrivacyState};
use crate::win_audio::{is_host_output_muted, set_host_output_mute};
use crate::win_system::{lock_workstation, security_state};
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering};
use std::sync::mpsc::{self, SyncSender};
use std::sync::{Arc, Mutex, OnceLock};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use windows::core::{w, PCWSTR};
use windows::Win32::Foundation::{COLORREF, HANDLE, HWND, LPARAM, LRESULT, RECT, WPARAM};
use windows::Win32::Graphics::Gdi::{
    BeginPaint, CreateSolidBrush, DeleteObject, DrawTextW, EndPaint, FillRect, SetBkMode,
    SetTextColor, DT_CENTER, DT_SINGLELINE, DT_VCENTER, PAINTSTRUCT, TRANSPARENT,
};
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::System::Threading::GetCurrentThreadId;
use windows::Win32::UI::Input::KeyboardAndMouse::{
    GetAsyncKeyState, VK_CONTROL, VK_ESCAPE, VK_LWIN, VK_MENU, VK_RWIN,
};
use windows::Win32::UI::WindowsAndMessaging::{
    CallNextHookEx, CreateWindowExW, DefWindowProcW, DestroyWindow, DispatchMessageW,
    GetClientRect, GetMessageW, GetSystemMetrics, PostQuitMessage, PostThreadMessageW,
    RegisterClassW, SendMessageTimeoutW, SetLayeredWindowAttributes, SetPropW, SetWindowDisplayAffinity,
    SetWindowPos, SetWindowsHookExW, ShowWindow, TranslateMessage, UnhookWindowsHookEx, CW_USEDEFAULT, HHOOK,
    HWND_BROADCAST, HWND_TOPMOST, KBDLLHOOKSTRUCT, LLKHF_INJECTED, LWA_ALPHA, MSG, SC_MONITORPOWER,
    SMTO_ABORTIFHUNG, SM_CXSCREEN, SM_CXVIRTUALSCREEN, SM_CYSCREEN, SM_CYVIRTUALSCREEN,
    SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN, SWP_NOACTIVATE, SW_SHOWNOACTIVATE, WDA_EXCLUDEFROMCAPTURE,
    WH_KEYBOARD_LL, WM_APP, WM_DESTROY, WM_DISPLAYCHANGE, WM_KEYDOWN, WM_PAINT, WM_QUIT, WM_SYSCOMMAND,
    WM_SYSKEYDOWN, WNDCLASSW, WS_EX_LAYERED, WS_EX_NOACTIVATE, WS_EX_TOOLWINDOW, WS_EX_TOPMOST,
    WS_EX_TRANSPARENT, WS_POPUP, WS_VISIBLE,
};

const SUPPORTED_MODES: [&str; 3] = ["off", "curtain", "screen_off"];
const WM_APP_ESCAPE: u32 = WM_APP + 71;

fn supported_mode_list() -> Vec<String> {
    SUPPORTED_MODES.iter().map(|s| (*s).to_string()).collect()
}

struct CurtainHandle {
    thread_id: u32,
    join: Option<JoinHandle<()>>,
}

struct MonitorOffHandle {
    stop_tx: SyncSender<()>,
    join: Option<JoinHandle<()>>,
}

struct PrivacyRuntime {
    mode: String,
    curtain: Option<CurtainHandle>,
    monitor: Option<MonitorOffHandle>,
}

impl Default for PrivacyRuntime {
    fn default() -> Self {
        Self {
            mode: "off".to_string(),
            curtain: None,
            monitor: None,
        }
    }
}

static PRIVACY_RUNTIME: OnceLock<Mutex<PrivacyRuntime>> = OnceLock::new();
static ACTIVE_CURTAIN_THREAD_ID: AtomicU32 = AtomicU32::new(0);
static ESCAPE_TIMESTAMPS: Mutex<Vec<Instant>> = Mutex::new(Vec::new());

fn runtime_lock() -> &'static Mutex<PrivacyRuntime> {
    PRIVACY_RUNTIME.get_or_init(|| Mutex::new(PrivacyRuntime::default()))
}

pub fn set_privacy_mode(mode: &str) -> Result<PrivacyState, Error> {
    let norm = mode.trim().to_ascii_lowercase();
    if norm.is_empty() {
        let rt = runtime_lock().lock().unwrap_or_else(|e| e.into_inner());
        return Ok(PrivacyState {
            mode: rt.mode.clone(),
            host_muted: is_host_output_muted(),
            supported_modes: supported_mode_list(),
        });
    }
    if !SUPPORTED_MODES.contains(&norm.as_str()) {
        return Err(Error::other(format!("unsupported privacy mode: {mode}")));
    }

    let (taken_curtain, taken_monitor, result_mode) = {
        let mut rt = runtime_lock().lock().unwrap_or_else(|e| e.into_inner());
        if norm == "off" {
            let mon = take_monitor_off(&mut rt);
            let cur = take_curtain(&mut rt);
            rt.mode = "off".to_string();
            (cur, mon, rt.mode.clone())
        } else {
            if rt.curtain.is_none() {
                rt.curtain = Some(start_curtain_thread()?);
            }
            let mon = if norm == "screen_off" {
                if rt.monitor.is_none() {
                    rt.monitor = Some(start_monitor_off_thread());
                }
                None
            } else {
                take_monitor_off(&mut rt)
            };
            rt.mode = norm.clone();
            (None, mon, norm)
        }
    };
    finish_monitor_stop(taken_monitor);
    finish_curtain_stop(taken_curtain);

    Ok(PrivacyState {
        mode: result_mode,
        host_muted: is_host_output_muted(),
        supported_modes: supported_mode_list(),
    })
}

pub fn set_host_audio_mute(muted: bool) -> Result<(), Error> {
    set_host_output_mute(muted)
}

fn take_curtain(rt: &mut PrivacyRuntime) -> Option<CurtainHandle> {
    ACTIVE_CURTAIN_THREAD_ID.store(0, Ordering::Release);
    let handle = rt.curtain.take();
    if let Some(ref h) = handle {
        unsafe {
            let _ = PostThreadMessageW(h.thread_id, WM_QUIT, WPARAM(0), LPARAM(0));
        }
    }
    handle
}

fn finish_curtain_stop(handle: Option<CurtainHandle>) {
    if let Some(mut h) = handle {
        if let Some(join) = h.join.take() {
            let _ = join.join();
        }
    }
}

fn take_monitor_off(rt: &mut PrivacyRuntime) -> Option<MonitorOffHandle> {
    let handle = rt.monitor.take();
    if let Some(ref h) = handle {
        let _ = h.stop_tx.try_send(());
    }
    handle
}

fn finish_monitor_stop(handle: Option<MonitorOffHandle>) {
    if let Some(mut h) = handle {
        if let Some(join) = h.join.take() {
            let _ = join.join();
        }
        set_monitor_power(-1);
    }
}

fn set_monitor_power(state: isize) {
    unsafe {
        let _ = SendMessageTimeoutW(
            HWND_BROADCAST,
            WM_SYSCOMMAND,
            WPARAM(SC_MONITORPOWER as usize),
            LPARAM(state),
            SMTO_ABORTIFHUNG,
            500,
            None,
        );
    }
}

fn start_monitor_off_thread() -> MonitorOffHandle {
    set_monitor_power(2);
    let (tx, rx) = mpsc::sync_channel::<()>(1);
    let join = std::thread::Builder::new()
        .name("kong-privacy-monitor-off".to_string())
        .spawn(move || loop {
            match rx.recv_timeout(Duration::from_secs(2)) {
                Ok(()) | Err(mpsc::RecvTimeoutError::Disconnected) => break,
                Err(mpsc::RecvTimeoutError::Timeout) => set_monitor_power(2),
            }
        })
        .ok();
    MonitorOffHandle { stop_tx: tx, join }
}

fn start_curtain_thread() -> Result<CurtainHandle, Error> {
    let (ready_tx, ready_rx) = mpsc::sync_channel::<Result<u32, String>>(1);
    let join = std::thread::Builder::new()
        .name("kong-privacy-curtain".to_string())
        .spawn(move || run_curtain_message_loop(ready_tx))
        .map_err(|e| Error::other(format!("spawn privacy curtain thread: {e}")))?;

    match ready_rx.recv_timeout(Duration::from_secs(3)) {
        Ok(Ok(tid)) => Ok(CurtainHandle {
            thread_id: tid,
            join: Some(join),
        }),
        Ok(Err(msg)) => {
            let _ = join.join();
            Err(Error::other(msg))
        }
        Err(e) => Err(Error::other(format!("curtain startup timeout: {e}"))),
    }
}

fn run_curtain_message_loop(ready_tx: SyncSender<Result<u32, String>>) {
    unsafe {
        let tid = GetCurrentThreadId();
        ACTIVE_CURTAIN_THREAD_ID.store(tid, Ordering::Release);
        {
            let mut times = ESCAPE_TIMESTAMPS.lock().unwrap_or_else(|e| e.into_inner());
            times.clear();
        }

        let class_name = w!("KongPrivacyCurtainWindow");
        let hinst = GetModuleHandleW(PCWSTR::null()).unwrap_or_default();
        let wc = WNDCLASSW {
            lpfnWndProc: Some(curtain_wnd_proc),
            hInstance: hinst.into(),
            lpszClassName: class_name,
            ..Default::default()
        };
        let _ = RegisterClassW(&wc);

        let (x, y, w, h) = all_screens();

        let ex_style =
            WS_EX_LAYERED | WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_TRANSPARENT | WS_EX_NOACTIVATE;
        let hwnd = match CreateWindowExW(
            ex_style,
            class_name,
            w!("Kong Privacy Curtain"),
            WS_POPUP | WS_VISIBLE,
            if w > 0 { x } else { CW_USEDEFAULT },
            if h > 0 { y } else { CW_USEDEFAULT },
            if w > 0 { w } else { 1920 },
            if h > 0 { h } else { 1080 },
            None,
            None,
            Some(hinst.into()),
            None,
        ) {
            Ok(hwnd) => hwnd,
            Err(e) => {
                ACTIVE_CURTAIN_THREAD_ID.store(0, Ordering::Release);
                let _ = ready_tx.send(Err(format!("CreateWindowExW: {e}")));
                return;
            }
        };

        // Windows sinks the taskbar below the other windows for a program that
        // fills the screen. The one in control still needs it.
        let _ = SetPropW(hwnd, w!("NonRudeHWND"), Some(HANDLE(1 as *mut _)));
        let _ = SetLayeredWindowAttributes(hwnd, COLORREF(0), 255, LWA_ALPHA);
        if let Err(e) = SetWindowDisplayAffinity(hwnd, WDA_EXCLUDEFROMCAPTURE) {
            let _ = DestroyWindow(hwnd);
            ACTIVE_CURTAIN_THREAD_ID.store(0, Ordering::Release);
            let _ = ready_tx.send(Err(format!("SetWindowDisplayAffinity: {e}")));
            return;
        }
        let _ = ShowWindow(hwnd, SW_SHOWNOACTIVATE);

        let hook: Option<HHOOK> =
            SetWindowsHookExW(WH_KEYBOARD_LL, Some(low_level_escape_hook), None, 0).ok();

        let _ = ready_tx.send(Ok(tid));

        let mut msg = MSG::default();
        let escaped = Arc::new(AtomicBool::new(false));
        while GetMessageW(&mut msg, None, 0, 0).as_bool() {
            if msg.message == WM_APP_ESCAPE {
                escaped.store(true, Ordering::Release);
                lock_under_cover();
                break;
            }
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }

        if let Some(hhk) = hook {
            let _ = UnhookWindowsHookEx(hhk);
        }
        let _ = DestroyWindow(hwnd);
        ACTIVE_CURTAIN_THREAD_ID.store(0, Ordering::Release);

        if escaped.load(Ordering::Acquire) {
            let taken_monitor = {
                let mut rt = runtime_lock().lock().unwrap_or_else(|e| e.into_inner());
                rt.curtain = None;
                rt.mode = "off".to_string();
                take_monitor_off(&mut rt)
            };
            finish_monitor_stop(taken_monitor);
            let _ = set_host_output_mute(false);
        }
    }
}

/// How long the computer may take to lock before the cover comes off anyway, for
/// the person who asked for it at the computer.
const LOCK_WAIT: Duration = Duration::from_secs(3);

/// Locks the computer, so that whoever pressed the keys needs its password.
fn lock_under_cover() {
    if lock_workstation().is_err() {
        return;
    }
    let end = Instant::now() + LOCK_WAIT;
    while !security_state().screen_locked && Instant::now() < end {
        std::thread::sleep(Duration::from_millis(50));
    }
}

/// All screens together: left, top, width, height.
fn all_screens() -> (i32, i32, i32, i32) {
    unsafe {
        (
            GetSystemMetrics(SM_XVIRTUALSCREEN),
            GetSystemMetrics(SM_YVIRTUALSCREEN),
            GetSystemMetrics(SM_CXVIRTUALSCREEN).max(GetSystemMetrics(SM_CXSCREEN)),
            GetSystemMetrics(SM_CYVIRTUALSCREEN).max(GetSystemMetrics(SM_CYSCREEN)),
        )
    }
}

unsafe extern "system" fn curtain_wnd_proc(
    hwnd: HWND,
    msg: u32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    match msg {
        WM_PAINT => {
            let mut ps = PAINTSTRUCT::default();
            let hdc = BeginPaint(hwnd, &mut ps);
            if !hdc.is_invalid() {
                let mut rect = RECT::default();
                let _ = GetClientRect(hwnd, &mut rect);
                let black_brush = CreateSolidBrush(COLORREF(0));
                let _ = FillRect(hdc, &rect, black_brush);
                let _ = DeleteObject(black_brush.into());

                let _ = SetBkMode(hdc, TRANSPARENT);
                let _ = SetTextColor(hdc, COLORREF(0x00AF_A5A5));
                let mut text: Vec<u16> =
                    "Kong covers this screen. Press Esc three times to lock this PC, then unlock it to use it here."
                        .encode_utf16()
                        .collect();
                let _ = DrawTextW(
                    hdc,
                    &mut text,
                    &mut rect,
                    DT_CENTER | DT_VCENTER | DT_SINGLELINE,
                );
            }
            let _ = EndPaint(hwnd, &ps);
            LRESULT(0)
        }
        // A screen was plugged in, left, or moved.
        WM_DISPLAYCHANGE => {
            let (x, y, w, h) = all_screens();
            if w > 0 && h > 0 {
                let _ = SetWindowPos(hwnd, Some(HWND_TOPMOST), x, y, w, h, SWP_NOACTIVATE);
            }
            LRESULT(0)
        }
        WM_DESTROY => {
            PostQuitMessage(0);
            LRESULT(0)
        }
        _ => DefWindowProcW(hwnd, msg, wparam, lparam),
    }
}

unsafe extern "system" fn low_level_escape_hook(
    ncode: i32,
    wparam: WPARAM,
    lparam: LPARAM,
) -> LRESULT {
    if ncode >= 0 && (wparam.0 as u32 == WM_KEYDOWN || wparam.0 as u32 == WM_SYSKEYDOWN) {
        let kb = &*(lparam.0 as *const KBDLLHOOKSTRUCT);
        if (kb.flags.0 & LLKHF_INJECTED.0) == 0 && kb.vkCode == VK_ESCAPE.0 as u32 {
            let ctrl = GetAsyncKeyState(VK_CONTROL.0 as i32) < 0;
            let alt = GetAsyncKeyState(VK_MENU.0 as i32) < 0;
            let win =
                GetAsyncKeyState(VK_LWIN.0 as i32) < 0 || GetAsyncKeyState(VK_RWIN.0 as i32) < 0;
            let mut triggered = ctrl && alt && win;
            if !triggered {
                let now = Instant::now();
                let mut times = ESCAPE_TIMESTAMPS.lock().unwrap_or_else(|e| e.into_inner());
                times.retain(|t| now.duration_since(*t) <= Duration::from_millis(1200));
                times.push(now);
                if times.len() >= 3 {
                    times.clear();
                    triggered = true;
                }
            }
            if triggered {
                let tid = ACTIVE_CURTAIN_THREAD_ID.load(Ordering::Acquire);
                if tid != 0 {
                    let _ = PostThreadMessageW(tid, WM_APP_ESCAPE, WPARAM(0), LPARAM(0));
                }
            }
        } else if (kb.flags.0 & LLKHF_INJECTED.0) == 0 && kb.vkCode != VK_ESCAPE.0 as u32 {
            let mut times = ESCAPE_TIMESTAMPS.lock().unwrap_or_else(|e| e.into_inner());
            times.clear();
        }
    }
    CallNextHookEx(None, ncode, wparam, lparam)
}
