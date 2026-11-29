use crate::mygo::{Display, DisplayMode, Error, WinhostError};
use std::collections::HashMap;
use std::ffi::c_void;
use std::sync::{Mutex, Once};

use windows::core::PCWSTR;
use windows::Win32::Foundation::{LPARAM, RECT};
use windows::Win32::Graphics::Gdi::{
    ChangeDisplaySettingsExW, EnumDisplayDevicesW, EnumDisplayMonitors, EnumDisplaySettingsW,
    GetMonitorInfoW, CDS_UPDATEREGISTRY, DEVMODEW, DISP_CHANGE_SUCCESSFUL, DISPLAY_DEVICEW,
    ENUM_CURRENT_SETTINGS, HDC, HMONITOR, MONITORINFOEXW,
};

const MONITORINFOF_PRIMARY: u32 = 1;
use windows::Win32::UI::HiDpi::{
    GetDpiForMonitor, SetProcessDpiAwarenessContext, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
    MDT_EFFECTIVE_DPI,
};

static DPI_INIT: Once = Once::new();

pub fn ensure_dpi_aware() {
    DPI_INIT.call_once(|| unsafe {
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    });
}

#[derive(Clone, Debug)]
pub struct MonitorRecord {
    pub id: u32,
    pub device_name: String,
    pub device_utf16: [u16; 32],
    pub friendly_name: String,
    pub phys_x: i32,
    pub phys_y: i32,
    pub phys_w: i32,
    pub phys_h: i32,
    pub work_x: i32,
    pub work_y: i32,
    pub work_w: i32,
    pub work_h: i32,
    pub logical_w: i64,
    pub logical_h: i64,
    pub scale: f64,
    pub is_main: bool,
}

fn wide_to_string(buf: &[u16]) -> String {
    let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    String::from_utf16_lossy(&buf[..end])
}

fn monitor_id_from_name(name: &str) -> u32 {
    if let Some(rest) = name
        .rsplit('\\')
        .next()
        .and_then(|s| s.strip_prefix("DISPLAY"))
    {
        if let Ok(n) = rest.parse::<u32>() {
            if n != 0 {
                return n;
            }
        }
    }
    let mut hash: u32 = 2166136261;
    for b in name.as_bytes() {
        hash ^= *b as u32;
        hash = hash.wrapping_mul(16777619);
    }
    if hash == 0 {
        1
    } else {
        hash
    }
}

unsafe fn query_monitor_friendly_name(device_utf16: &[u16; 32]) -> String {
    let mut dd = DISPLAY_DEVICEW::default();
    dd.cb = std::mem::size_of::<DISPLAY_DEVICEW>() as u32;
    if EnumDisplayDevicesW(PCWSTR(device_utf16.as_ptr()), 0, &mut dd, 0).as_bool() {
        let s = wide_to_string(&dd.DeviceString);
        if !s.trim().is_empty() {
            return s.trim().to_string();
        }
    }
    String::new()
}

unsafe extern "system" fn enum_monitor_cb(
    hmon: HMONITOR,
    _hdc: HDC,
    _lprc: *mut RECT,
    lparam: LPARAM,
) -> windows::core::BOOL {
    let list = &mut *(lparam.0 as *mut Vec<MonitorRecord>);
    let mut info = MONITORINFOEXW::default();
    info.monitorInfo.cbSize = std::mem::size_of::<MONITORINFOEXW>() as u32;
    if !GetMonitorInfoW(hmon, &mut info.monitorInfo as *mut _ as *mut _).as_bool() {
        return windows::core::BOOL(1);
    }
    let dev_name = wide_to_string(&info.szDevice);
    let mut dev_mode = DEVMODEW::default();
    dev_mode.dmSize = std::mem::size_of::<DEVMODEW>() as u16;
    let has_mode = EnumDisplaySettingsW(
        PCWSTR(info.szDevice.as_ptr()),
        ENUM_CURRENT_SETTINGS,
        &mut dev_mode,
    )
    .as_bool();

    let (phys_x, phys_y, phys_w, phys_h) = if has_mode && dev_mode.dmPelsWidth > 0 && dev_mode.dmPelsHeight > 0 {
        let pos = dev_mode.Anonymous1.Anonymous2.dmPosition;
        (
            pos.x,
            pos.y,
            dev_mode.dmPelsWidth as i32,
            dev_mode.dmPelsHeight as i32,
        )
    } else {
        let r = info.monitorInfo.rcMonitor;
        (r.left, r.top, (r.right - r.left).max(1), (r.bottom - r.top).max(1))
    };

    let mut dpi_x: u32 = 96;
    let mut dpi_y: u32 = 96;
    let scale = if GetDpiForMonitor(hmon, MDT_EFFECTIVE_DPI, &mut dpi_x, &mut dpi_y).is_ok() && dpi_x > 0 {
        (dpi_x as f64) / 96.0
    } else {
        1.0
    };
    let rc_work = info.monitorInfo.rcWork;
    let mut work_w = rc_work.right - rc_work.left;
    let mut work_h = rc_work.bottom - rc_work.top;
    if work_w <= 0 || work_h <= 0 {
        work_w = phys_w;
        work_h = phys_h;
    }

    let friendly = query_monitor_friendly_name(&info.szDevice);
    let mut id = monitor_id_from_name(&dev_name);
    while id == 0 || list.iter().any(|m| m.id == id) {
        id = id.wrapping_add(1);
    }

    let is_main = (info.monitorInfo.dwFlags & MONITORINFOF_PRIMARY) != 0;
    list.push(MonitorRecord {
        id,
        device_name: dev_name,
        device_utf16: info.szDevice,
        friendly_name: friendly,
        phys_x,
        phys_y,
        phys_w,
        phys_h,
        work_x: rc_work.left,
        work_y: rc_work.top,
        work_w,
        work_h,
        logical_w: ((phys_w as f64) / scale).round().max(1.0) as i64,
        logical_h: ((phys_h as f64) / scale).round().max(1.0) as i64,
        scale,
        is_main,
    });
    windows::core::BOOL(1)
}

pub fn enumerate_monitors() -> Vec<MonitorRecord> {
    ensure_dpi_aware();
    let mut list: Vec<MonitorRecord> = Vec::new();
    unsafe {
        let ptr = (&mut list as *mut Vec<MonitorRecord>) as isize;
        let _ = EnumDisplayMonitors(None, None, Some(enum_monitor_cb), LPARAM(ptr));
    }
    list.sort_by_key(|m| (!m.is_main, m.id));
    list
}

pub fn find_monitor(display_id: u32) -> Result<MonitorRecord, Error> {
    let mons = enumerate_monitors();
    if display_id == 0 {
        return mons
            .into_iter()
            .next()
            .ok_or_else(|| Error::Module(WinhostError::TargetNotFound));
    }
    mons.into_iter()
        .find(|m| m.id == display_id)
        .ok_or_else(|| Error::Module(WinhostError::TargetNotFound))
}

pub fn to_go_displays() -> Vec<Display> {
    enumerate_monitors()
        .into_iter()
        .map(|m| {
            let name = if !m.friendly_name.is_empty() {
                m.friendly_name
            } else {
                format!("Display {}", m.id)
            };
            Display {
                id: m.id,
                width: m.logical_w,
                height: m.logical_h,
                scale: m.scale,
                x: (m.phys_x as f64) / m.scale,
                y: (m.phys_y as f64) / m.scale,
                is_main: m.is_main,
                name,
            }
        })
        .collect()
}

pub struct DisplayModeManager {
    saved_modes: Mutex<HashMap<u32, ([u16; 32], DEVMODEW)>>,
}

impl Default for DisplayModeManager {
    fn default() -> Self {
        Self {
            saved_modes: Mutex::new(HashMap::new()),
        }
    }
}

impl DisplayModeManager {
    pub fn list_modes(&self, display_id: u32) -> Result<Vec<DisplayMode>, Error> {
        let mon = find_monitor(display_id)?;
        let mut cur = DEVMODEW::default();
        cur.dmSize = std::mem::size_of::<DEVMODEW>() as u16;
        let has_cur = unsafe {
            EnumDisplaySettingsW(
                PCWSTR(mon.device_utf16.as_ptr()),
                ENUM_CURRENT_SETTINGS,
                &mut cur,
            )
            .as_bool()
        };
        let cur_w = if has_cur { cur.dmPelsWidth as i64 } else { mon.phys_w as i64 };
        let cur_h = if has_cur { cur.dmPelsHeight as i64 } else { mon.phys_h as i64 };

        let mut best: HashMap<(i64, i64), DisplayMode> = HashMap::new();
        let mut idx = 0u32;
        loop {
            let mut mode = DEVMODEW::default();
            mode.dmSize = std::mem::size_of::<DEVMODEW>() as u16;
            let ok = unsafe {
                EnumDisplaySettingsW(
                    PCWSTR(mon.device_utf16.as_ptr()),
                    windows::Win32::Graphics::Gdi::ENUM_DISPLAY_SETTINGS_MODE(idx),
                    &mut mode,
                )
                .as_bool()
            };
            if !ok {
                break;
            }
            idx += 1;
            let w = mode.dmPelsWidth as i64;
            let h = mode.dmPelsHeight as i64;
            if w < 800 || h < 600 {
                continue;
            }
            let hz = if mode.dmDisplayFrequency > 0 {
                mode.dmDisplayFrequency as f64
            } else {
                60.0
            };
            let is_current = w == cur_w && h == cur_h;
            let candidate = DisplayMode {
                width: w,
                height: h,
                refresh_rate: hz,
                hi_dpi: false,
                current: is_current,
            };
            match best.get_mut(&(w, h)) {
                Some(existing) => {
                    if candidate.current || (!existing.current && candidate.refresh_rate > existing.refresh_rate) {
                        *existing = candidate;
                    }
                }
                None => {
                    best.insert((w, h), candidate);
                }
            }
        }
        let mut out: Vec<DisplayMode> = best.into_values().collect();
        out.sort_by(|a, b| b.width.cmp(&a.width).then_with(|| b.height.cmp(&a.height)));
        Ok(out)
    }

    pub fn set_mode(&self, display_id: u32, width: i64, height: i64) -> Result<(), Error> {
        let mon = find_monitor(display_id)?;
        let mut cur = DEVMODEW::default();
        cur.dmSize = std::mem::size_of::<DEVMODEW>() as u16;
        let has_cur = unsafe {
            EnumDisplaySettingsW(
                PCWSTR(mon.device_utf16.as_ptr()),
                ENUM_CURRENT_SETTINGS,
                &mut cur,
            )
            .as_bool()
        };

        let mut chosen: Option<DEVMODEW> = None;
        let mut best_hz = 0u32;
        let mut idx = 0u32;
        loop {
            let mut mode = DEVMODEW::default();
            mode.dmSize = std::mem::size_of::<DEVMODEW>() as u16;
            let ok = unsafe {
                EnumDisplaySettingsW(
                    PCWSTR(mon.device_utf16.as_ptr()),
                    windows::Win32::Graphics::Gdi::ENUM_DISPLAY_SETTINGS_MODE(idx),
                    &mut mode,
                )
                .as_bool()
            };
            if !ok {
                break;
            }
            idx += 1;
            if mode.dmPelsWidth as i64 == width && mode.dmPelsHeight as i64 == height {
                if mode.dmDisplayFrequency >= best_hz {
                    best_hz = mode.dmDisplayFrequency;
                    chosen = Some(mode);
                }
            }
        }
        let target_mode = chosen.ok_or_else(|| Error::Module(WinhostError::TargetNotFound))?;
        if has_cur {
            let mut saved = self.saved_modes.lock().unwrap();
            saved.entry(mon.id).or_insert((mon.device_utf16, cur));
        }
        let rc = unsafe {
            ChangeDisplaySettingsExW(
                PCWSTR(mon.device_utf16.as_ptr()),
                Some(&target_mode),
                None,
                CDS_UPDATEREGISTRY,
                None::<*const c_void>,
            )
        };
        if rc != DISP_CHANGE_SUCCESSFUL {
            return Err(Error::Module(WinhostError::TargetReadOnly));
        }
        Ok(())
    }

    pub fn restore_all(&self) -> Result<(), Error> {
        let items: Vec<(u32, ([u16; 32], DEVMODEW))> = {
            let mut saved = self.saved_modes.lock().unwrap();
            saved.drain().collect()
        };
        for (_, (dev_utf16, mode)) in items {
            unsafe {
                let _ = ChangeDisplaySettingsExW(
                    PCWSTR(dev_utf16.as_ptr()),
                    Some(&mode),
                    None,
                    CDS_UPDATEREGISTRY,
                    None::<*const c_void>,
                );
            }
        }
        Ok(())
    }
}
