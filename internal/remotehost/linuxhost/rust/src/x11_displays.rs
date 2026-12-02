//! X11 / Xvfb XRandR multi-monitor enumeration, mode switching, and exit restore (`dlopen`).

use crate::dlopen::DynLib;
use crate::mygo::{Display, DisplayMode, Error, LinuxhostError};
use std::collections::HashMap;
use std::ffi::{c_char, c_int, c_long, c_uchar, c_uint, c_ulong, c_void, CStr, CString};
use std::sync::{Arc, Mutex};

pub type XDisplay = *mut c_void;
pub type XWindow = c_ulong;
pub type RROutput = c_ulong;
pub type RRCrtc = c_ulong;
pub type RRMode = c_ulong;
pub type Atom = c_ulong;

#[derive(Clone, Debug, PartialEq)]
pub struct XMonitorInfo {
    pub id: u32,
    pub name: String,
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    pub scale: f64,
    pub is_main: bool,
    pub output_id: u64,
}

#[derive(Clone, Debug)]
struct SavedCrtcMode {
    output_name: String,
    width: i64,
    height: i64,
    refresh_hz: f64,
}

#[derive(Default)]
pub struct DisplayModeManager {
    saved: Mutex<HashMap<u32, SavedCrtcMode>>,
}

#[repr(C)]
struct XRRMonitorInfo {
    name: Atom,
    primary: c_int,
    automatic: c_int,
    noutput: c_int,
    x: c_int,
    y: c_int,
    width: c_int,
    height: c_int,
    mwidth: c_int,
    mheight: c_int,
    outputs: *mut RROutput,
}

type FnXOpenDisplay = unsafe extern "C" fn(*const c_char) -> XDisplay;
type FnXCloseDisplay = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXDefaultRootWindow = unsafe extern "C" fn(XDisplay) -> XWindow;
type FnXDisplayWidth = unsafe extern "C" fn(XDisplay, c_int) -> c_int;
type FnXDisplayHeight = unsafe extern "C" fn(XDisplay, c_int) -> c_int;
type FnXGetAtomName = unsafe extern "C" fn(XDisplay, Atom) -> *mut c_char;
type FnXFree = unsafe extern "C" fn(*mut c_void) -> c_int;
type FnXRRGetMonitors = unsafe extern "C" fn(XDisplay, XWindow, c_int, *mut c_int) -> *mut XRRMonitorInfo;
type FnXRRFreeMonitors = unsafe extern "C" fn(*mut XRRMonitorInfo);

pub fn display_id_from_name(name: &str) -> u32 {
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

/// Computes effective HiDPI scale factor from Xft.dpi / physical mm dimensions.
pub fn compute_monitor_scale(px_w: i32, mm_w: i32, xft_dpi: Option<f64>) -> f64 {
    if let Some(dpi) = xft_dpi {
        if dpi >= 96.0 && dpi <= 480.0 {
            return (dpi / 96.0 * 100.0).round() / 100.0;
        }
    }
    if mm_w > 0 && px_w >= 2560 {
        let ppi = (px_w as f64) / ((mm_w as f64) / 25.4);
        if ppi >= 150.0 {
            return 2.0;
        }
    }
    1.0
}

pub fn monitors_to_go_displays(monitors: &[XMonitorInfo]) -> Vec<Display> {
    monitors
        .iter()
        .map(|m| Display {
            id: m.id,
            width: ((m.width as f64) / m.scale).round().max(1.0) as i64,
            height: ((m.height as f64) / m.scale).round().max(1.0) as i64,
            scale: m.scale,
            x: (m.x as f64) / m.scale,
            y: (m.y as f64) / m.scale,
            is_main: m.is_main,
            name: if m.name.is_empty() {
                format!("Display {}", m.id)
            } else {
                m.name.clone()
            },
        })
        .collect()
}

pub fn enumerate_x11_monitors() -> Vec<XMonitorInfo> {
    let Ok(x11) = DynLib::open_any(&["libX11.so.6", "libX11.so"]) else {
        return Vec::new();
    };
    let (Ok(x_open), Ok(x_close), Ok(x_root), Ok(x_w), Ok(x_h), Ok(x_atom), Ok(x_free)) = (unsafe {
        (
            x11.sym::<FnXOpenDisplay>(c"XOpenDisplay"),
            x11.sym::<FnXCloseDisplay>(c"XCloseDisplay"),
            x11.sym::<FnXDefaultRootWindow>(c"XDefaultRootWindow"),
            x11.sym::<FnXDisplayWidth>(c"XDisplayWidth"),
            x11.sym::<FnXDisplayHeight>(c"XDisplayHeight"),
            x11.sym::<FnXGetAtomName>(c"XGetAtomName"),
            x11.sym::<FnXFree>(c"XFree"),
        )
    }) else {
        return Vec::new();
    };

    let dpy = unsafe { x_open(std::ptr::null()) };
    if dpy.is_null() {
        return Vec::new();
    }
    let root = unsafe { x_root(dpy) };
    let mut out = Vec::new();

    if let Ok(xrandr) = DynLib::open_any(&["libXrandr.so.2", "libXrandr.so"]) {
        if let (Ok(get_mons), Ok(free_mons)) = unsafe {
            (
                xrandr.sym::<FnXRRGetMonitors>(c"XRRGetMonitors"),
                xrandr.sym::<FnXRRFreeMonitors>(c"XRRFreeMonitors"),
            )
        } {
            let mut n = 0;
            let ptr = unsafe { get_mons(dpy, root, 1, &mut n) };
            if !ptr.is_null() && n > 0 {
                let slice = unsafe { std::slice::from_raw_parts(ptr, n as usize) };
                for (idx, m) in slice.iter().enumerate() {
                    let name = unsafe {
                        let np = x_atom(dpy, m.name);
                        if np.is_null() {
                            format!("Output-{}", idx + 1)
                        } else {
                            let s = CStr::from_ptr(np).to_string_lossy().into_owned();
                            x_free(np.cast::<c_void>());
                            s
                        }
                    };
                    let mut id = display_id_from_name(&name);
                    while id == 0 || out.iter().any(|e: &XMonitorInfo| e.id == id) {
                        id = id.wrapping_add(1);
                    }
                    let scale = compute_monitor_scale(m.width, m.mwidth, None);
                    out.push(XMonitorInfo {
                        id,
                        name,
                        x: m.x,
                        y: m.y,
                        width: m.width.max(1),
                        height: m.height.max(1),
                        scale,
                        is_main: m.primary != 0 || idx == 0,
                        output_id: if m.noutput > 0 && !m.outputs.is_null() {
                            unsafe { *m.outputs }
                        } else {
                            0
                        },
                    });
                }
                unsafe { free_mons(ptr) };
            }
        }
    }

    if out.is_empty() {
        let w = unsafe { x_w(dpy, 0) }.max(1);
        let h = unsafe { x_h(dpy, 0) }.max(1);
        out.push(XMonitorInfo {
            id: 1,
            name: "X11-Screen-0".to_string(),
            x: 0,
            y: 0,
            width: w,
            height: h,
            scale: 1.0,
            is_main: true,
            output_id: 0,
        });
    }
    unsafe { x_close(dpy) };
    out.sort_by_key(|m| (!m.is_main, m.id));
    out
}

pub fn find_x11_monitor(display_id: u32) -> Result<XMonitorInfo, Error> {
    let mons = enumerate_x11_monitors();
    if display_id == 0 {
        return mons
            .into_iter()
            .next()
            .ok_or_else(|| Error::Module(LinuxhostError::TargetNotFound));
    }
    mons.into_iter()
        .find(|m| m.id == display_id)
        .ok_or_else(|| Error::Module(LinuxhostError::TargetNotFound))
}

/// Parses `xrandr --query` text output into available display modes for `output_name`.
pub fn parse_xrandr_modes_text(output_name: &str, text: &str) -> Vec<DisplayMode> {
    let mut in_target = false;
    let mut best: HashMap<(i64, i64), DisplayMode> = HashMap::new();
    for line in text.lines() {
        let trimmed = line.trim();
        if !line.starts_with(' ') && !line.starts_with('\t') {
            in_target = line.starts_with(&format!("{output_name} "))
                || (output_name.is_empty() && line.contains(" connected"));
            continue;
        }
        if !in_target {
            continue;
        }
        let mut parts = trimmed.split_whitespace();
        let Some(res) = parts.next() else { continue };
        let Some((ws, hs)) = res.split_once('x') else { continue };
        let (Ok(w), Ok(h)) = (ws.parse::<i64>(), hs.parse::<i64>()) else {
            continue;
        };
        if w < 800 || h < 600 {
            continue;
        }
        for tok in parts {
            let clean = tok.trim_end_matches(['*', '+']);
            let Ok(hz) = clean.parse::<f64>() else { continue };
            let is_cur = tok.contains('*');
            let entry = DisplayMode {
                width: w,
                height: h,
                refresh_rate: hz,
                hi_dpi: w >= 2560,
                current: is_cur,
            };
            match best.get(&(w, h)) {
                Some(prev) if !is_cur && (prev.current || prev.refresh_rate >= hz) => {}
                _ => {
                    best.insert((w, h), entry);
                }
            }
        }
    }
    let mut out: Vec<DisplayMode> = best.into_values().collect();
    out.sort_by_key(|m| (std::cmp::Reverse(m.width), std::cmp::Reverse(m.height)));
    out
}

impl DisplayModeManager {
    pub fn list_modes(&self, display_id: u32) -> Result<Vec<DisplayMode>, Error> {
        let mon = find_x11_monitor(display_id)?;
        let out = std::process::Command::new("xrandr")
            .arg("--query")
            .output()
            .ok();
        if let Some(o) = out {
            if o.status.success() {
                let parsed = parse_xrandr_modes_text(&mon.name, &String::from_utf8_lossy(&o.stdout));
                if !parsed.is_empty() {
                    return Ok(parsed);
                }
            }
        }
        Ok(vec![DisplayMode {
            width: mon.width as i64,
            height: mon.height as i64,
            refresh_rate: 60.0,
            hi_dpi: mon.scale > 1.0,
            current: true,
        }])
    }

    pub fn set_mode(&self, display_id: u32, width: i64, height: i64, _hidpi: bool) -> Result<(), Error> {
        let mon = find_x11_monitor(display_id)?;
        let mode_str = format!("{width}x{height}");
        self.saved.lock().unwrap().entry(mon.id).or_insert(SavedCrtcMode {
            output_name: mon.name.clone(),
            width: mon.width as i64,
            height: mon.height as i64,
            refresh_hz: 60.0,
        });
        let status = std::process::Command::new("xrandr")
            .args(["--output", &mon.name, "--mode", &mode_str])
            .status()
            .map_err(|e| Error::other(format!("xrandr set mode: {e}")))?;
        if !status.success() {
            return Err(Error::other(format!("xrandr exited with {status}")));
        }
        Ok(())
    }

    pub fn restore_all(&self) -> Result<(), Error> {
        let entries: Vec<SavedCrtcMode> = self
            .saved
            .lock()
            .unwrap()
            .drain()
            .map(|(_, v)| v)
            .collect();
        for s in entries {
            let mode_str = format!("{}x{}", s.width, s.height);
            let _ = std::process::Command::new("xrandr")
                .args([
                    "--output",
                    &s.output_name,
                    "--mode",
                    &mode_str,
                    "--rate",
                    &format!("{:.2}", s.refresh_hz),
                ])
                .status();
        }
        Ok(())
    }
}

#[allow(dead_code)]
fn _keep_types_used(_a: Arc<DynLib>, _b: c_long, _c: c_uchar, _d: c_uint, _e: RRCrtc, _f: RRMode, _g: CString) {}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_xrandr_extracts_modes_and_current() {
        let sample = "\
Screen 0: minimum 320 x 200, current 3840 x 2160, maximum 16384 x 16384
DP-1 connected primary 2560x1440+0+0 (normal left inverted right x axis y axis) 597mm x 336mm
   2560x1440    143.97*+  59.95
   1920x1080     60.00    50.00
HDMI-1 connected 1280x720+2560+0
   1280x720      60.00*
";
        let modes = parse_xrandr_modes_text("DP-1", sample);
        assert_eq!(modes.len(), 2);
        assert_eq!(modes[0].width, 2560);
        assert!(modes[0].current);
        assert!((modes[0].refresh_rate - 143.97).abs() < 0.01);
        assert_eq!(modes[1].width, 1920);
        assert!(!modes[1].current);
    }

    #[test]
    fn multi_monitor_offset_and_scale_conversion() {
        let mons = vec![
            XMonitorInfo {
                id: 10,
                name: "DP-1".into(),
                x: 0,
                y: 0,
                width: 3840,
                height: 2160,
                scale: 2.0,
                is_main: true,
                output_id: 1,
            },
            XMonitorInfo {
                id: 20,
                name: "HDMI-1".into(),
                x: 3840,
                y: 0,
                width: 1920,
                height: 1080,
                scale: 1.0,
                is_main: false,
                output_id: 2,
            },
        ];
        let go_disps = monitors_to_go_displays(&mons);
        assert_eq!(go_disps[0].width, 1920);
        assert_eq!(go_disps[0].height, 1080);
        assert_eq!(go_disps[1].x, 3840.0);
        assert_eq!(compute_monitor_scale(3840, 600, Some(144.0)), 1.5);
    }
}
