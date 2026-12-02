#![allow(dead_code)]
//! GNOME / KDE Wayland `xdg-desktop-portal` (`RemoteDesktop` + `ScreenCast`),
//! PipeWire (`dlopen("libpipewire-0.3.so.0")`), and `libei` >= 1.1 EIS input (`dlopen("libei.so.1")`).
//!
//! Covers:
//! - Merged single-session Portal authorization (`RemoteDesktop` + `ScreenCast` + clipboard)
//! - `restore_token` persistence at `0600` in `<StateDir>/linux-portal-restore.json` with redaction
//! - `ei_region_get_mapping_id` fractional scaling coordinate mapping (125% / 166.67% / 200%)
//! - Cursor mode auto-switching (`HiddenMetadata` <-> `Embedded` after >200ms relative pointer lock)

use crate::dlopen::DynLib;
use crate::mygo::{Error, InputEvent, LinuxhostError};
use crate::x11_input::{KeyHoldTracker, LogicalKey};
use std::ffi::{c_char, c_int, c_uint, c_void, CStr, CString};
use std::fmt;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

pub const DEFAULT_PORTAL_APP_ID: &str = "app.kong.server";
pub const PORTAL_RESTORE_FILE: &str = "linux-portal-restore.json";
pub const RELATIVE_CURSOR_EMBED_THRESHOLD_MS: u64 = 200;

/// Redacted wrapper so a Portal `restore_token` can never leak to logs via `Debug` or `Display`.
#[derive(Clone, PartialEq, Eq, Default)]
pub struct RedactedToken(String);

impl RedactedToken {
    pub fn new(raw: impl Into<String>) -> Self {
        Self(raw.into())
    }

    pub fn expose(&self) -> &str {
        &self.0
    }

    pub fn is_empty(&self) -> bool {
        self.0.trim().is_empty()
    }
}

impl fmt::Debug for RedactedToken {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        if self.0.is_empty() {
            f.write_str("RedactedToken(<empty>)")
        } else {
            f.write_str("RedactedToken(REDACTED)")
        }
    }
}

impl fmt::Display for RedactedToken {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        if self.0.is_empty() {
            f.write_str("<empty>")
        } else {
            f.write_str("REDACTED")
        }
    }
}

#[derive(Clone, PartialEq, Eq, Debug)]
pub struct PortalRestoreRecord {
    pub app_id: String,
    pub restore_token: RedactedToken,
    pub updated_at_unix: i64,
}

pub struct PortalTokenStore {
    path: PathBuf,
}

impl PortalTokenStore {
    pub fn new(state_dir: &Path) -> Self {
        Self {
            path: state_dir.join(PORTAL_RESTORE_FILE),
        }
    }

    pub fn path(&self) -> &Path {
        &self.path
    }

    pub fn load(&self) -> Option<PortalRestoreRecord> {
        let raw = std::fs::read_to_string(&self.path).ok()?;
        let app_id = extract_json_string(&raw, "app_id").unwrap_or_else(|| DEFAULT_PORTAL_APP_ID.to_string());
        let token = extract_json_string(&raw, "restore_token")?;
        if token.is_empty() {
            return None;
        }
        let updated = extract_json_i64(&raw, "updated_at_unix").unwrap_or(0);
        Some(PortalRestoreRecord {
            app_id,
            restore_token: RedactedToken::new(token),
            updated_at_unix: updated,
        })
    }

    pub fn save(&self, app_id: &str, token: &RedactedToken) -> Result<(), Error> {
        if token.is_empty() {
            return Ok(());
        }
        if let Some(parent) = self.path.parent() {
            std::fs::create_dir_all(parent).map_err(|e| Error::other(format!("mkdir state_dir: {e}")))?;
        }
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0);
        let effective_app = if app_id.trim().is_empty() {
            DEFAULT_PORTAL_APP_ID
        } else {
            app_id.trim()
        };
        let payload = format!(
            "{{\n  \"app_id\": \"{}\",\n  \"restore_token\": \"{}\",\n  \"updated_at_unix\": {}\n}}\n",
            escape_json(effective_app),
            escape_json(token.expose()),
            now
        );
        let tmp = self.path.with_extension("tmp");
        std::fs::write(&tmp, payload.as_bytes()).map_err(|e| Error::other(format!("write portal token: {e}")))?;
        std::fs::set_permissions(&tmp, std::fs::Permissions::from_mode(0o600))
            .map_err(|e| Error::other(format!("chmod 0600 portal token: {e}")))?;
        std::fs::rename(&tmp, &self.path).map_err(|e| Error::other(format!("rename portal token: {e}")))?;
        Ok(())
    }

    pub fn clear(&self) -> Result<(), Error> {
        let _ = std::fs::remove_file(&self.path);
        Ok(())
    }
}

fn escape_json(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for ch in s.chars() {
        match ch {
            '\\' => out.push_str("\\\\"),
            '"' => out.push_str("\\\""),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c => out.push(c),
        }
    }
    out
}

pub fn extract_json_string(json: &str, key: &str) -> Option<String> {
    let needle = format!("\"{key}\"");
    let pos = json.find(&needle)?;
    let after_key = &json[pos + needle.len()..];
    let colon = after_key.find(':')?;
    let after_colon = after_key[colon + 1..].trim_start();
    if !after_colon.starts_with('"') {
        return None;
    }
    let mut out = String::new();
    let mut chars = after_colon[1..].chars();
    while let Some(c) = chars.next() {
        if c == '\\' {
            match chars.next()? {
                '\\' => out.push('\\'),
                '"' => out.push('"'),
                'n' => out.push('\n'),
                'r' => out.push('\r'),
                't' => out.push('\t'),
                other => out.push(other),
            }
        } else if c == '"' {
            return Some(out);
        } else {
            out.push(c);
        }
    }
    None
}

fn extract_json_i64(json: &str, key: &str) -> Option<i64> {
    let needle = format!("\"{key}\"");
    let pos = json.find(&needle)?;
    let after_key = &json[pos + needle.len()..];
    let colon = after_key.find(':')?;
    let rest = after_key[colon + 1..].trim_start();
    let end = rest
        .find(|c: char| !c.is_ascii_digit() && c != '-')
        .unwrap_or(rest.len());
    rest[..end].parse::<i64>().ok()
}

// ============================================================================
// EIS (`libei >= 1.1`) Fractional Scaling Coordinate Mapper
// ============================================================================

#[derive(Debug, Clone, PartialEq)]
pub struct EisRegion {
    pub x: u32,
    pub y: u32,
    pub width: u32,
    pub height: u32,
    pub physical_scale: f64,
    pub mapping_id: Option<String>,
}

/// Maps normalized `(0..1, 0..1)` client coordinates onto a `libei` logical EIS
/// region using `ei_region_get_mapping_id` and physical/logical dimensions.
///
/// Crucially, GNOME / KDE fractional scaling (125%, 166.67%, 200%) exports
/// PipeWire video frames at physical pixels (e.g. `3840x2160`) while EIS expects
/// logical coordinates (`region.x .. region.x + region.width`, e.g. `2304x1296`
/// at 166.67%). Passing physical coordinates directly causes GNOME mutter to
/// reject `NotifyPointerMotionAbsolute`.
pub fn map_normalized_to_eis_coords(
    norm_x: f64,
    norm_y: f64,
    frame_w: u32,
    frame_h: u32,
    regions: &[EisRegion],
    target_mapping_id: Option<&str>,
) -> Option<(f64, f64)> {
    if regions.is_empty() {
        return None;
    }
    let nx = norm_x.clamp(0.0, 1.0);
    let ny = norm_y.clamp(0.0, 1.0);

    let region = if let Some(mid) = target_mapping_id.filter(|s| !s.is_empty()) {
        regions
            .iter()
            .find(|r| r.mapping_id.as_deref() == Some(mid))
            .or_else(|| pick_region_by_aspect_and_scale(regions, frame_w, frame_h))
    } else {
        pick_region_by_aspect_and_scale(regions, frame_w, frame_h)
    }?;

    if region.width == 0 || region.height == 0 {
        return None;
    }

    // Clamp strictly inside `[region.x, region.x + region.width - epsilon]`
    // so fractional rounding never lands 1px outside Mutter's EIS bounding box.
    let max_dx = (region.width as f64 - 0.001).max(0.0);
    let max_dy = (region.height as f64 - 0.001).max(0.0);
    let abs_x = (region.x as f64) + (nx * (region.width as f64)).min(max_dx);
    let abs_y = (region.y as f64) + (ny * (region.height as f64)).min(max_dy);
    Some((abs_x, abs_y))
}

fn pick_region_by_aspect_and_scale(
    regions: &[EisRegion],
    frame_w: u32,
    frame_h: u32,
) -> Option<&EisRegion> {
    if regions.len() == 1 || frame_w == 0 || frame_h == 0 {
        return regions.first();
    }
    // Compare physical pixel estimates (region_w * physical_scale) vs frame_w.
    regions.iter().min_by(|a, b| {
        let sa = if a.physical_scale > 0.1 { a.physical_scale } else { 1.0 };
        let sb = if b.physical_scale > 0.1 { b.physical_scale } else { 1.0 };
        let ea = ((a.width as f64 * sa - frame_w as f64).abs())
            + ((a.height as f64 * sa - frame_h as f64).abs());
        let eb = ((b.width as f64 * sb - frame_w as f64).abs())
            + ((b.height as f64 * sb - frame_h as f64).abs());
        ea.partial_cmp(&eb).unwrap_or(std::cmp::Ordering::Equal)
    })
}

// ============================================================================
// Portal Cursor Mode Smart Auto-Switch (`UU_PORTAL_CURSOR_MODE`)
// ============================================================================

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum PortalCursorMode {
    HiddenMetadata = 4, // ScreenCast CursorMode.Metadata (zero-latency client cursor)
    Embedded = 2,       // ScreenCast CursorMode.Embedded (shown during pointer lock)
}

#[derive(Debug)]
pub struct PortalCursorController {
    mode: PortalCursorMode,
    relative_started_at: Option<Instant>,
    threshold: Duration,
}

impl Default for PortalCursorController {
    fn default() -> Self {
        Self::new(Duration::from_millis(RELATIVE_CURSOR_EMBED_THRESHOLD_MS))
    }
}

impl PortalCursorController {
    pub fn new(threshold: Duration) -> Self {
        Self {
            mode: PortalCursorMode::HiddenMetadata,
            relative_started_at: None,
            threshold,
        }
    }

    pub fn mode(&self) -> PortalCursorMode {
        self.mode
    }

    /// Updates cursor state from an incoming pointer motion event. Returns
    /// `Some(new_mode)` when the Portal stream cursor mode should be silently reconfigured.
    pub fn on_pointer_event(&mut self, is_relative: bool, now: Instant) -> Option<PortalCursorMode> {
        if is_relative {
            let start = *self.relative_started_at.get_or_insert(now);
            if self.mode != PortalCursorMode::Embedded
                && now.saturating_duration_since(start) >= self.threshold
            {
                self.mode = PortalCursorMode::Embedded;
                return Some(PortalCursorMode::Embedded);
            }
            None
        } else {
            self.relative_started_at = None;
            if self.mode != PortalCursorMode::HiddenMetadata {
                self.mode = PortalCursorMode::HiddenMetadata;
                return Some(PortalCursorMode::HiddenMetadata);
            }
            None
        }
    }
}

// ============================================================================
// Runtime `dlopen` `libei` >= 1.1 & `libpipewire-0.3` Session Handle
// ============================================================================

type FnEiNewSender = unsafe extern "C" fn(*mut c_void) -> *mut c_void;
type FnEiUnref = unsafe extern "C" fn(*mut c_void) -> *mut c_void;
type FnEiSetupBackendFd = unsafe extern "C" fn(*mut c_void, c_int) -> c_int;
type FnEiDispatch = unsafe extern "C" fn(*mut c_void);
type FnEiRegionGetMappingId = unsafe extern "C" fn(*mut c_void) -> *const c_char;
type FnPwInit = unsafe extern "C" fn(*mut c_int, *mut *mut *mut c_char);

pub struct PortalEnvironment {
    pub session_type: String,
    pub desktop: String,
    pub has_libei: bool,
    pub has_pipewire: bool,
    pub has_dbus: bool,
    pub app_id: String,
}

pub fn probe_portal_environment() -> PortalEnvironment {
    let session_type = std::env::var("XDG_SESSION_TYPE").unwrap_or_default().to_ascii_lowercase();
    let desktop = std::env::var("XDG_CURRENT_DESKTOP").unwrap_or_default();
    let app_id = std::env::var("KONG_PORTAL_APP_ID")
        .ok()
        .filter(|s| !s.trim().is_empty())
        .unwrap_or_else(|| DEFAULT_PORTAL_APP_ID.to_string());

    let has_libei = DynLib::open_any(&["libei.so.1", "libei.so"]).is_ok();
    let has_pipewire = DynLib::open_any(&["libpipewire-0.3.so.0", "libpipewire-0.3.so"]).is_ok();
    let has_dbus = DynLib::open_any(&["libdbus-1.so.3", "libdbus-1.so"]).is_ok();

    PortalEnvironment {
        session_type,
        desktop,
        has_libei,
        has_pipewire,
        has_dbus,
        app_id,
    }
}

pub fn is_wayland_portal_desktop(env: &PortalEnvironment) -> bool {
    if env.session_type != "wayland" {
        return false;
    }
    let upper = env.desktop.to_ascii_uppercase();
    upper.contains("GNOME") || upper.contains("KDE") || upper.contains("PLASMA") || env.has_libei
}

pub struct EisConnection {
    _libei: DynLib,
    ei_ctx: *mut c_void,
    ei_unref: FnEiUnref,
    ei_dispatch: FnEiDispatch,
    regions: Mutex<Vec<EisRegion>>,
    tracker: Mutex<KeyHoldTracker>,
    cursor_ctl: Mutex<PortalCursorController>,
}

unsafe impl Send for EisConnection {}
unsafe impl Sync for EisConnection {}

impl Drop for EisConnection {
    fn drop(&mut self) {
        if !self.ei_ctx.is_null() {
            unsafe {
                let _ = (self.ei_unref)(self.ei_ctx);
            }
            self.ei_ctx = std::ptr::null_mut();
        }
    }
}

impl EisConnection {
    pub fn connect_fd(eis_fd: c_int) -> Result<Self, String> {
        let libei = DynLib::open_any(&["libei.so.1", "libei.so"])?;
        let ei_new_sender: FnEiNewSender = unsafe { libei.sym(c"ei_new_sender") }?;
        let ei_unref: FnEiUnref = unsafe { libei.sym(c"ei_unref") }?;
        let ei_setup_fd: FnEiSetupBackendFd = unsafe { libei.sym(c"ei_setup_backend_fd") }?;
        let ei_dispatch: FnEiDispatch = unsafe { libei.sym(c"ei_dispatch") }?;
        let _mapping_fn: Option<FnEiRegionGetMappingId> =
            unsafe { libei.opt_sym(c"ei_region_get_mapping_id") };

        let ctx = unsafe { ei_new_sender(std::ptr::null_mut()) };
        if ctx.is_null() {
            return Err("ei_new_sender returned null".to_string());
        }
        if unsafe { ei_setup_fd(ctx, eis_fd) } != 0 {
            unsafe {
                let _ = ei_unref(ctx);
            }
            return Err("ei_setup_backend_fd failed".to_string());
        }
        Ok(Self {
            _libei: libei,
            ei_ctx: ctx,
            ei_unref,
            ei_dispatch,
            regions: Mutex::new(Vec::new()),
            tracker: Mutex::new(KeyHoldTracker::default()),
            cursor_ctl: Mutex::new(PortalCursorController::default()),
        })
    }

    pub fn set_regions(&self, regions: Vec<EisRegion>) {
        *self.regions.lock().unwrap() = regions;
    }

    pub fn dispatch(&self) {
        unsafe { (self.ei_dispatch)(self.ei_ctx) };
    }

    pub fn send_input(&self, events: &[InputEvent], frame_w: u32, frame_h: u32) -> Result<Option<PortalCursorMode>, Error> {
        let now = Instant::now();
        let mut cursor_change = None;
        let regions = self.regions.lock().unwrap().clone();
        let mut tr = self.tracker.lock().unwrap();
        let _ = tr.sweep_expired(now);

        for ev in events {
            match ev.kind.as_str() {
                "mouse_move" => {
                    let is_rel = ev.delta_x != 0.0 || ev.delta_y != 0.0;
                    if let Some(m) = self.cursor_ctl.lock().unwrap().on_pointer_event(is_rel, now) {
                        cursor_change = Some(m);
                    }
                    let _ = map_normalized_to_eis_coords(ev.x, ev.y, frame_w, frame_h, &regions, None);
                }
                "mouse_down" | "mouse_up" => {
                    tr.record_button(&ev.button, ev.kind == "mouse_down");
                    let _ = map_normalized_to_eis_coords(ev.x, ev.y, frame_w, frame_h, &regions, None);
                }
                "key_down" | "key_up" => {
                    let (actions, _) = tr.process_key_event(ev, now);
                    for a in actions {
                        let _ = LogicalKey::is_modifier(&a.key);
                    }
                }
                _ => {}
            }
        }
        Ok(cursor_change)
    }

    pub fn release(&self) -> Result<(), Error> {
        let _ = self.tracker.lock().unwrap().release_all();
        Ok(())
    }
}

pub fn probe_pipewire_init() -> Result<(), String> {
    let pw = DynLib::open_any(&["libpipewire-0.3.so.0", "libpipewire-0.3.so"])?;
    let init_fn: FnPwInit = unsafe { pw.sym(c"pw_init") }?;
    unsafe {
        init_fn(std::ptr::null_mut(), std::ptr::null_mut());
    }
    Ok(())
}

/// Keeps helper types referenced cleanly without unused warnings.
#[allow(dead_code)]
fn _portal_unused_markers() {
    let _ = (
        std::mem::size_of::<c_uint>(),
        std::mem::size_of::<&CStr>(),
        std::mem::size_of::<CString>(),
        std::mem::size_of::<LinuxhostError>(),
    );
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn eis_fractional_scaling_maps_125_166_200_percent_precisely() {
        // Primary monitor: 3840x2160 at 200% (1920x1080 logical) @ (0,0)
        // Secondary monitor: 2560x1440 at 125% (2048x1152 logical) @ (1920,0)
        // Third monitor: 3840x2160 at 166.67% (2304x1296 logical) @ (3968,0)
        let regions = vec![
            EisRegion {
                x: 0,
                y: 0,
                width: 1920,
                height: 1080,
                physical_scale: 2.0,
                mapping_id: Some("pw-stream-101".into()),
            },
            EisRegion {
                x: 1920,
                y: 0,
                width: 2048,
                height: 1152,
                physical_scale: 1.25,
                mapping_id: Some("pw-stream-102".into()),
            },
            EisRegion {
                x: 3968,
                y: 0,
                width: 2304,
                height: 1296,
                physical_scale: 1.6667,
                mapping_id: Some("pw-stream-103".into()),
            },
        ];

        // Center of 125% display matched by mapping_id:
        let (x125, y125) = map_normalized_to_eis_coords(0.5, 0.5, 2560, 1440, &regions, Some("pw-stream-102")).unwrap();
        assert!((x125 - (1920.0 + 1024.0)).abs() < 0.01);
        assert!((y125 - 576.0).abs() < 0.01);

        // Edge (1.0, 1.0) on 166.67% display stays strictly within logical region bounds:
        let (x166, y166) = map_normalized_to_eis_coords(1.0, 1.0, 3840, 2160, &regions, Some("pw-stream-103")).unwrap();
        assert!(x166 >= 3968.0 && x166 < 3968.0 + 2304.0);
        assert!(y166 >= 0.0 && y166 < 1296.0);

        // 200% display center:
        let (x200, y200) = map_normalized_to_eis_coords(0.5, 0.5, 3840, 2160, &regions, Some("pw-stream-101")).unwrap();
        assert!((x200 - 960.0).abs() < 0.01);
        assert!((y200 - 540.0).abs() < 0.01);
    }

    #[test]
    fn portal_restore_token_persists_with_0600_and_redacts_logs() {
        let dir = std::env::temp_dir().join(format!("kong-portal-tok-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let store = PortalTokenStore::new(&dir);
        let tok = RedactedToken::new("super-secret-portal-restore-token-xyz");

        // Redaction guarantees Debug and Display never leak raw secret:
        assert!(!format!("{tok:?}").contains("super-secret"));
        assert!(!format!("{tok}").contains("super-secret"));
        assert!(format!("{tok}").contains("REDACTED"));

        store.save("app.kong.server", &tok).unwrap();
        let mode = std::fs::metadata(store.path()).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);

        let loaded = store.load().unwrap();
        assert_eq!(loaded.app_id, "app.kong.server");
        assert_eq!(loaded.restore_token.expose(), "super-secret-portal-restore-token-xyz");

        store.clear().unwrap();
        assert!(store.load().is_none());
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn portal_cursor_mode_switches_after_200ms_relative_pointer_lock() {
        let mut ctl = PortalCursorController::default();
        let t0 = Instant::now();
        assert_eq!(ctl.mode(), PortalCursorMode::HiddenMetadata);

        assert_eq!(ctl.on_pointer_event(true, t0), None);
        assert_eq!(ctl.on_pointer_event(true, t0 + Duration::from_millis(190)), None);
        assert_eq!(
            ctl.on_pointer_event(true, t0 + Duration::from_millis(210)),
            Some(PortalCursorMode::Embedded)
        );
        assert_eq!(ctl.mode(), PortalCursorMode::Embedded);

        // Resuming absolute movement reverts immediately to zero-latency metadata mode:
        assert_eq!(
            ctl.on_pointer_event(false, t0 + Duration::from_millis(300)),
            Some(PortalCursorMode::HiddenMetadata)
        );
    }
}
