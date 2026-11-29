use crate::mygo::{CursorState, Error};
use crate::win_displays::find_monitor;
use std::collections::HashMap;
use std::sync::Mutex;

use windows::Win32::UI::WindowsAndMessaging::{
    GetCursorInfo, LoadCursorW, CURSORINFO, CURSOR_SHOWING, HCURSOR, IDC_ARROW, IDC_CROSS,
    IDC_HAND, IDC_IBEAM, IDC_NO, IDC_SIZEALL, IDC_SIZENESW, IDC_SIZENS, IDC_SIZENWSE,
    IDC_SIZEWE, IDC_WAIT,
};

pub struct CursorTracker {
    known: Mutex<Option<HashMap<isize, &'static str>>>,
}

impl Default for CursorTracker {
    fn default() -> Self {
        Self {
            known: Mutex::new(None),
        }
    }
}

impl CursorTracker {
    fn ensure_map(&self) -> HashMap<isize, &'static str> {
        let mut guard = self.known.lock().unwrap();
        if let Some(ref existing) = *guard {
            return existing.clone();
        }
        let mut map = HashMap::new();
        let pairs = [
            (IDC_ARROW, "default"),
            (IDC_HAND, "pointer"),
            (IDC_IBEAM, "text"),
            (IDC_CROSS, "crosshair"),
            (IDC_SIZEWE, "resize_ew"),
            (IDC_SIZENS, "resize_ns"),
            (IDC_SIZENWSE, "resize_ew"),
            (IDC_SIZENESW, "resize_ew"),
            (IDC_SIZEALL, "grab"),
            (IDC_NO, "not_allowed"),
            (IDC_WAIT, "default"),
        ];
        unsafe {
            for (id, shape) in pairs {
                if let Ok(h) = LoadCursorW(None, id) {
                    if !h.is_invalid() {
                        map.insert(h.0 as isize, shape);
                    }
                }
            }
        }
        *guard = Some(map.clone());
        map
    }

    fn classify(&self, hcursor: HCURSOR) -> &'static str {
        if hcursor.is_invalid() {
            return "default";
        }
        let map = self.ensure_map();
        map.get(&(hcursor.0 as isize)).copied().unwrap_or("default")
    }

    pub fn current_shape(&self) -> Result<String, Error> {
        let mut ci = CURSORINFO {
            cbSize: std::mem::size_of::<CURSORINFO>() as u32,
            ..Default::default()
        };
        if unsafe { GetCursorInfo(&mut ci) }.is_err() {
            return Ok("default".to_string());
        }
        Ok(self.classify(ci.hCursor).to_string())
    }

    pub fn cursor_state(&self, display_id: u32) -> Result<CursorState, Error> {
        let mon = find_monitor(display_id)?;
        let mut ci = CURSORINFO {
            cbSize: std::mem::size_of::<CURSORINFO>() as u32,
            ..Default::default()
        };
        if unsafe { GetCursorInfo(&mut ci) }.is_err() {
            return Ok(CursorState {
                shape: "default".to_string(),
                x: 0.5,
                y: 0.5,
                visible: false,
            });
        }
        let shape = self.classify(ci.hCursor).to_string();
        let showing = (ci.flags.0 & CURSOR_SHOWING.0) != 0;
        let px = ci.ptScreenPos.x;
        let py = ci.ptScreenPos.y;
        let inside = px >= mon.phys_x
            && px < mon.phys_x + mon.phys_w
            && py >= mon.phys_y
            && py < mon.phys_y + mon.phys_h;
        let nx = ((px - mon.phys_x) as f64 / (mon.phys_w.max(1) as f64)).clamp(0.0, 1.0);
        let ny = ((py - mon.phys_y) as f64 / (mon.phys_h.max(1) as f64)).clamp(0.0, 1.0);
        Ok(CursorState {
            shape,
            x: nx,
            y: ny,
            visible: showing && inside,
        })
    }
}
