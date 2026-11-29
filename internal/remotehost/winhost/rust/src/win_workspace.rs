use crate::mygo::{AppEntry, Error, Window, WindowPlacement, WinhostError};
use crate::win_displays::find_monitor;
use crate::win_wic::encode_bgra_to_png;
use std::collections::{HashMap, HashSet};
use std::ffi::c_void;
use std::path::PathBuf;
use std::sync::Mutex;

use windows::core::{w, BOOL, HSTRING, PCWSTR, PWSTR};
use windows::Win32::Foundation::{CloseHandle, HWND, LPARAM, MAX_PATH, RECT, WPARAM};
use windows::Win32::Graphics::Dwm::{DwmGetWindowAttribute, DWMWA_CLOAKED};
use windows::Win32::Graphics::Gdi::{
    BitBlt, CreateCompatibleBitmap, CreateCompatibleDC, DeleteDC, DeleteObject, GetDIBits,
    GetWindowDC, ReleaseDC, SelectObject, BITMAPINFO, BITMAPINFOHEADER, BI_RGB, DIB_RGB_COLORS,
    SRCCOPY,
};
use windows::Win32::Storage::Xps::PrintWindow;
use windows::Win32::System::Threading::{
    GetCurrentProcessId, OpenProcess, QueryFullProcessImageNameW, TerminateProcess,
    PROCESS_NAME_WIN32, PROCESS_QUERY_LIMITED_INFORMATION, PROCESS_TERMINATE,
};
use windows::Win32::UI::Shell::ShellExecuteW;
use windows::Win32::UI::WindowsAndMessaging::{
    EnumWindows, GetClassNameW, GetWindowLongW, GetWindowRect, GetWindowTextLengthW,
    GetWindowTextW, GetWindowThreadProcessId, IsIconic, IsWindow, IsWindowVisible, PostMessageW,
    PW_RENDERFULLCONTENT, SetForegroundWindow, SetWindowPos, ShowWindow, GWL_EXSTYLE, HWND_TOP,
    SWP_NOACTIVATE, SWP_NOZORDER, SWP_SHOWWINDOW, SW_MAXIMIZE, SW_MINIMIZE, SW_RESTORE,
    SW_SHOWNORMAL, WM_CLOSE, WS_EX_TOOLWINDOW,
};

struct SavedWindowRect {
    hwnd: isize,
    rect: RECT,
    was_minimized: bool,
}

#[derive(Default)]
pub struct WorkspaceManager {
    saved_rects: Mutex<HashMap<u32, SavedWindowRect>>,
}

unsafe fn window_title(hwnd: HWND) -> String {
    let len = GetWindowTextLengthW(hwnd);
    if len <= 0 {
        return String::new();
    }
    let mut buf = vec![0u16; (len as usize) + 1];
    let got = GetWindowTextW(hwnd, &mut buf);
    String::from_utf16_lossy(&buf[..got as usize])
}

unsafe fn window_class(hwnd: HWND) -> String {
    let mut buf = [0u16; 128];
    let got = GetClassNameW(hwnd, &mut buf);
    String::from_utf16_lossy(&buf[..got as usize])
}

unsafe fn process_exe_info(pid: u32) -> (String, String, String) {
    let Ok(h) = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid) else {
        return (String::new(), String::new(), String::new());
    };
    let mut buf = vec![0u16; MAX_PATH as usize];
    let mut size = buf.len() as u32;
    let ok = QueryFullProcessImageNameW(h, PROCESS_NAME_WIN32, PWSTR(buf.as_mut_ptr()), &mut size)
        .is_ok();
    let _ = CloseHandle(h);
    if !ok {
        return (String::new(), String::new(), String::new());
    }
    let full = String::from_utf16_lossy(&buf[..size as usize]);
    let base = full.rsplit(|c| c == '\\' || c == '/').next().unwrap_or("");
    let stem = base.strip_suffix(".exe").or_else(|| base.strip_suffix(".EXE")).unwrap_or(base);
    (stem.to_string(), base.to_ascii_lowercase(), full)
}

unsafe fn is_cloaked(hwnd: HWND) -> bool {
    let mut cloaked: u32 = 0;
    let hr = DwmGetWindowAttribute(
        hwnd,
        DWMWA_CLOAKED,
        &mut cloaked as *mut u32 as *mut c_void,
        std::mem::size_of::<u32>() as u32,
    );
    hr.is_ok() && cloaked != 0
}

unsafe extern "system" fn enum_windows_cb(hwnd: HWND, lparam: LPARAM) -> BOOL {
    let list = &mut *(lparam.0 as *mut Vec<Window>);
    if !IsWindowVisible(hwnd).as_bool() || is_cloaked(hwnd) {
        return BOOL(1);
    }
    let ex_style = GetWindowLongW(hwnd, GWL_EXSTYLE) as u32;
    if (ex_style & WS_EX_TOOLWINDOW.0) != 0 {
        return BOOL(1);
    }
    let mut pid = 0u32;
    GetWindowThreadProcessId(hwnd, Some(&mut pid));
    if pid == 0 || pid == GetCurrentProcessId() {
        return BOOL(1);
    }
    let class = window_class(hwnd);
    if class == "Progman" || class == "WorkerW" || class == "Shell_TrayWnd" {
        return BOOL(1);
    }
    let title = window_title(hwnd);
    let minimized = IsIconic(hwnd).as_bool();
    let mut rc = RECT::default();
    if GetWindowRect(hwnd, &mut rc).is_err() {
        return BOOL(1);
    }
    let w = (rc.right - rc.left) as i64;
    let h = (rc.bottom - rc.top) as i64;
    if !minimized && (w < 80 || h < 60) {
        return BOOL(1);
    }
    if title.is_empty() && !minimized && (w < 160 || h < 120) {
        return BOOL(1);
    }
    let (app_name, bundle_id, _) = process_exe_info(pid);
    if app_name.is_empty() || bundle_id == "textinputhost.exe" || bundle_id == "searchhost.exe" {
        return BOOL(1);
    }
    list.push(Window {
        id: (hwnd.0 as usize) as u32,
        pid: pid as i64,
        app_name,
        bundle_id,
        title,
        width: w.max(0),
        height: h.max(0),
        x: rc.left as f64,
        y: rc.top as f64,
        is_on_screen: !minimized,
        minimized,
        asking: false,
    });
    BOOL(1)
}

pub fn list_windows() -> Result<Vec<Window>, Error> {
    let mut list = Vec::new();
    unsafe {
        let ptr = (&mut list as *mut Vec<Window>) as isize;
        let _ = EnumWindows(Some(enum_windows_cb), LPARAM(ptr));
    }
    Ok(list)
}

fn find_hwnd(window_id: u32) -> Result<(HWND, u32), Error> {
    if window_id == 0 {
        return Err(Error::Module(WinhostError::TargetNotFound));
    }
    let hwnd = HWND(window_id as usize as *mut c_void);
    unsafe {
        if !IsWindow(Some(hwnd)).as_bool() {
            return Err(Error::Module(WinhostError::TargetNotFound));
        }
        let mut pid = 0u32;
        GetWindowThreadProcessId(hwnd, Some(&mut pid));
        if pid == GetCurrentProcessId() {
            return Err(Error::Module(WinhostError::TargetReadOnly));
        }
        Ok((hwnd, pid))
    }
}

pub fn capture_window_bgra(hwnd: HWND) -> Result<(Vec<u8>, u32, u32), Error> {
    unsafe {
        if !IsWindow(Some(hwnd)).as_bool() {
            return Err(Error::Module(WinhostError::TargetNotFound));
        }
        let mut rc = RECT::default();
        GetWindowRect(hwnd, &mut rc)
            .map_err(|_| Error::Module(WinhostError::TargetNotFound))?;
        let w = (rc.right - rc.left).max(0) as u32;
        let h = (rc.bottom - rc.top).max(0) as u32;
        if w == 0 || h == 0 {
            return Err(Error::Module(WinhostError::TargetNotFound));
        }
        let hdc_src = GetWindowDC(Some(hwnd));
        if hdc_src.is_invalid() {
            return Err(Error::Module(WinhostError::TargetNotFound));
        }
        let hdc_mem = CreateCompatibleDC(Some(hdc_src));
        let hbmp = CreateCompatibleBitmap(hdc_src, w as i32, h as i32);
        let old = SelectObject(hdc_mem, hbmp.into());

        let ok_pw = PrintWindow(hwnd, hdc_mem, windows::Win32::Storage::Xps::PRINT_WINDOW_FLAGS(PW_RENDERFULLCONTENT)).as_bool();
        if !ok_pw {
            let _ = BitBlt(hdc_mem, 0, 0, w as i32, h as i32, Some(hdc_src), 0, 0, SRCCOPY);
        }

        let mut bi = BITMAPINFO {
            bmiHeader: BITMAPINFOHEADER {
                biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: w as i32,
                biHeight: -(h as i32), // top-down BGRA
                biPlanes: 1,
                biBitCount: 32,
                biCompression: BI_RGB.0,
                ..Default::default()
            },
            ..Default::default()
        };
        let mut bgra = vec![0u8; (w as usize) * (h as usize) * 4];
        let lines = GetDIBits(
            hdc_mem,
            hbmp,
            0,
            h,
            Some(bgra.as_mut_ptr() as *mut c_void),
            &mut bi,
            DIB_RGB_COLORS,
        );
        SelectObject(hdc_mem, old);
        let _ = DeleteObject(hbmp.into());
        let _ = DeleteDC(hdc_mem);
        ReleaseDC(Some(hwnd), hdc_src);

        if lines == 0 {
            return Err(Error::other("GetDIBits failed for window capture"));
        }
        for px in bgra.chunks_exact_mut(4) {
            px[3] = 255;
        }
        Ok((bgra, w, h))
    }
}

fn collect_start_menu_shortcuts(dir: PathBuf, out: &mut Vec<(String, String)>, depth: usize) {
    if depth > 3 {
        return;
    }
    let Ok(entries) = std::fs::read_dir(&dir) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        if path.is_dir() {
            collect_start_menu_shortcuts(path, out, depth + 1);
            continue;
        }
        if let Some(ext) = path.extension().and_then(|e| e.to_str()) {
            if ext.eq_ignore_ascii_case("lnk") {
                if let Some(stem) = path.file_stem().and_then(|s| s.to_str()) {
                    let lower = stem.to_ascii_lowercase();
                    if lower.contains("uninstall") || lower.contains("help") || lower.contains("readme") {
                        continue;
                    }
                    out.push((stem.to_string(), path.to_string_lossy().to_string()));
                }
            }
        }
    }
}

impl WorkspaceManager {
    pub fn focus_window(
        &self,
        _pid: i64,
        window_id: u32,
        display_id: u32,
        fit: bool,
    ) -> Result<WindowPlacement, Error> {
        let (hwnd, pid) = find_hwnd(window_id)?;
        let mon = find_monitor(display_id)?;
        unsafe {
            let was_min = IsIconic(hwnd).as_bool();
            let mut prev_rect = RECT::default();
            let _ = GetWindowRect(hwnd, &mut prev_rect);
            if was_min {
                let _ = ShowWindow(hwnd, SW_RESTORE);
            }
            if fit {
                self.saved_rects.lock().unwrap().entry(window_id).or_insert(SavedWindowRect {
                    hwnd: hwnd.0 as isize,
                    rect: prev_rect,
                    was_minimized: was_min,
                });
                let _ = SetWindowPos(
                    hwnd,
                    Some(HWND_TOP),
                    mon.work_x,
                    mon.work_y,
                    mon.work_w,
                    mon.work_h,
                    SWP_SHOWWINDOW | SWP_NOZORDER,
                );
            }
            let _ = SetForegroundWindow(hwnd);
            let mut cur_rect = RECT::default();
            let _ = GetWindowRect(hwnd, &mut cur_rect);
            Ok(WindowPlacement {
                window_id,
                pid: pid as i64,
                actual_width: (cur_rect.right - cur_rect.left) as i64,
                actual_height: (cur_rect.bottom - cur_rect.top) as i64,
                area_width: mon.work_w as i64,
                area_height: mon.work_h as i64,
                fitted: fit,
                min_width_exceeded: (cur_rect.right - cur_rect.left) > mon.work_w,
                zoom_steps: 0,
                zoomable: false,
            })
        }
    }

    pub fn window_action(&self, pid: i64, window_id: u32, action: &str) -> Result<(), Error> {
        match action {
            "close" => {
                let (hwnd, _) = find_hwnd(window_id)?;
                unsafe {
                    let _ = PostMessageW(Some(hwnd), WM_CLOSE, WPARAM(0), LPARAM(0));
                }
                Ok(())
            }
            "minimize" => {
                let (hwnd, _) = find_hwnd(window_id)?;
                unsafe {
                    let _ = ShowWindow(hwnd, SW_MINIMIZE);
                }
                Ok(())
            }
            "maximize" | "zoom" => {
                let (hwnd, _) = find_hwnd(window_id)?;
                unsafe {
                    let _ = ShowWindow(hwnd, SW_MAXIMIZE);
                    let _ = SetForegroundWindow(hwnd);
                }
                Ok(())
            }
            "restore" | "raise" => {
                let (hwnd, _) = find_hwnd(window_id)?;
                unsafe {
                    let _ = ShowWindow(hwnd, SW_RESTORE);
                    let _ = SetForegroundWindow(hwnd);
                }
                Ok(())
            }
            "force_quit" | "quit" => {
                let target_pid = if pid > 0 {
                    pid as u32
                } else {
                    find_hwnd(window_id)?.1
                };
                if target_pid == 0 || target_pid == unsafe { GetCurrentProcessId() } {
                    return Err(Error::Module(WinhostError::TargetReadOnly));
                }
                if action == "quit" && window_id != 0 {
                    if let Ok((hwnd, _)) = find_hwnd(window_id) {
                        unsafe {
                            let _ = PostMessageW(Some(hwnd), WM_CLOSE, WPARAM(0), LPARAM(0));
                        }
                        return Ok(());
                    }
                }
                unsafe {
                    let h = OpenProcess(PROCESS_TERMINATE, false, target_pid)
                        .map_err(|_| Error::Module(WinhostError::TargetReadOnly))?;
                    let res = TerminateProcess(h, 1);
                    let _ = CloseHandle(h);
                    res.map_err(|_| Error::Module(WinhostError::TargetReadOnly))?;
                }
                Ok(())
            }
            _ => Err(Error::Module(WinhostError::TargetReadOnly)),
        }
    }

    pub fn window_snapshot(&self, window_id: u32) -> Result<Vec<u8>, Error> {
        let (hwnd, _) = find_hwnd(window_id)?;
        let (bgra, w, h) = capture_window_bgra(hwnd)?;
        encode_bgra_to_png(&bgra, w, h, w * 4)
    }

    pub fn restore_windows(&self) -> Result<(), Error> {
        let items: Vec<SavedWindowRect> = {
            let mut guard = self.saved_rects.lock().unwrap();
            guard.drain().map(|(_, v)| v).collect()
        };
        for item in items {
            let hwnd = HWND(item.hwnd as *mut c_void);
            unsafe {
                if !IsWindow(Some(hwnd)).as_bool() {
                    continue;
                }
                let _ = SetWindowPos(
                    hwnd,
                    None,
                    item.rect.left,
                    item.rect.top,
                    item.rect.right - item.rect.left,
                    item.rect.bottom - item.rect.top,
                    SWP_NOZORDER | SWP_NOACTIVATE,
                );
                if item.was_minimized {
                    let _ = ShowWindow(hwnd, SW_MINIMIZE);
                }
            }
        }
        Ok(())
    }

    pub fn list_apps(&self) -> Result<Vec<AppEntry>, Error> {
        let wins = list_windows()?;
        let mut seen = HashSet::new();
        let mut out = Vec::new();
        for w in wins {
            if w.pid <= 0 {
                continue;
            }
            let (_, _, exe_path) = unsafe { process_exe_info(w.pid as u32) };
            let key = w.app_name.to_ascii_lowercase();
            if seen.insert(key.clone()) {
                out.push(AppEntry {
                    name: w.app_name,
                    bundle_id: w.bundle_id,
                    path: exe_path,
                    running: true,
                    pid: w.pid,
                    search_key: key,
                    icon_png: Vec::new(),
                });
            }
        }
        let mut shortcuts = Vec::new();
        if let Ok(pd) = std::env::var("ProgramData") {
            collect_start_menu_shortcuts(
                PathBuf::from(pd).join("Microsoft\\Windows\\Start Menu\\Programs"),
                &mut shortcuts,
                0,
            );
        }
        if let Ok(ad) = std::env::var("APPDATA") {
            collect_start_menu_shortcuts(
                PathBuf::from(ad).join("Microsoft\\Windows\\Start Menu\\Programs"),
                &mut shortcuts,
                0,
            );
        }
        for (name, path) in shortcuts {
            let key = name.to_ascii_lowercase();
            if seen.insert(key.clone()) {
                out.push(AppEntry {
                    name,
                    bundle_id: key.clone(),
                    path,
                    running: false,
                    pid: 0,
                    search_key: key,
                    icon_png: Vec::new(),
                });
            }
        }
        Ok(out)
    }

    pub fn open_app(&self, bundle_id: &str, path: &str) -> Result<(), Error> {
        let target = if !path.trim().is_empty() {
            path.trim()
        } else {
            bundle_id.trim()
        };
        if target.is_empty() {
            return Err(Error::Module(WinhostError::TargetNotFound));
        }
        let file = HSTRING::from(target);
        let hinst = unsafe {
            ShellExecuteW(
                None,
                w!("open"),
                PCWSTR(file.as_ptr()),
                None,
                None,
                SW_SHOWNORMAL,
            )
        };
        if (hinst.0 as isize) <= 32 {
            return Err(Error::Module(WinhostError::TargetNotFound));
        }
        Ok(())
    }
}
