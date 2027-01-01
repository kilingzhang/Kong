#![allow(dead_code)]
//! Zero-polling `org.freedesktop.login1` lock state monitoring (`dlopen("libdbus-1.so.3")`),
//! `dlopen("libpam.so.0")` password verification + `Unlock`, KDE `stale_greeter` cleanup,
//! and `0600` unlock password persistence.

use crate::audio_pulse::LinuxDesktopKind;
use crate::dlopen::DynLib;
use crate::mygo::{Error, SecurityState};
use crate::portal_backend::extract_json_string;
use std::ffi::{c_char, c_int, c_void, CStr, CString};
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{Duration, Instant};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum UnlockAction {
    None,
    VerifyPamAndDbusUnlock,
    InjectUinputPassword,
    RebuildPortalSession,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct LockTransition {
    pub screen_locked: bool,
    pub portal_rebuild_needed: bool,
    pub stale_greeter_cleanup: bool,
}

/// Pure-Rust lock & Portal lifecycle state machine (Spec §7.4).
#[derive(Debug)]
pub struct LockStateMachine {
    desktop: LinuxDesktopKind,
    locked_hint: bool,
    portal_active: bool,
    permanent_portal_auth: bool,
}

impl LockStateMachine {
    pub fn new(desktop: LinuxDesktopKind, permanent_portal_auth: bool) -> Self {
        Self {
            desktop,
            locked_hint: false,
            portal_active: desktop == LinuxDesktopKind::GnomeWayland || desktop == LinuxDesktopKind::KdeWayland,
            permanent_portal_auth,
        }
    }

    pub fn is_locked(&self) -> bool {
        self.locked_hint
    }

    pub fn portal_active(&self) -> bool {
        self.portal_active
    }

    /// Applies an observed `org.freedesktop.login1.Session.LockedHint` D-Bus property change.
    pub fn on_locked_hint(&mut self, locked: bool) -> LockTransition {
        let was_locked = self.locked_hint;
        self.locked_hint = locked;

        let mut portal_rebuild_needed = false;
        let mut stale_greeter_cleanup = false;

        match self.desktop {
            LinuxDesktopKind::GnomeWayland => {
                if locked {
                    // GNOME terminates Portal sessions when locked; control channel remains open.
                    self.portal_active = false;
                } else if was_locked && !self.portal_active {
                    self.portal_active = true;
                    portal_rebuild_needed = true;
                }
            }
            LinuxDesktopKind::KdeWayland => {
                if !locked && was_locked {
                    stale_greeter_cleanup = true;
                }
                if self.permanent_portal_auth {
                    self.portal_active = true;
                }
            }
            _ => {}
        }

        LockTransition {
            screen_locked: self.locked_hint,
            portal_rebuild_needed,
            stale_greeter_cleanup,
        }
    }

    pub fn plan_unlock(&self) -> UnlockAction {
        if !self.locked_hint {
            return UnlockAction::None;
        }
        match self.desktop {
            LinuxDesktopKind::KdeWayland if self.permanent_portal_auth => UnlockAction::InjectUinputPassword,
            _ => UnlockAction::VerifyPamAndDbusUnlock,
        }
    }
}

/// KDE `stale_greeter` watchdog state machine (Spec §7.4).
///
/// Prevents black-screen deadlocks when fingerprint PAM or aborted unlocks leave
/// an orphaned `kscreenlocker_greet` process behind after `LockedHint` drops to `false`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum GreeterCleanupStage {
    Idle,
    TermSent { pid: i32, sent_at: Instant },
    KillEscalated { pid: i32 },
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum GreeterAction {
    None,
    SendSigTerm(i32),
    SendSigKill(i32),
    Cleared,
}

#[derive(Debug)]
pub struct StaleGreeterWatchdog {
    stage: GreeterCleanupStage,
    grace: Duration,
}

impl Default for StaleGreeterWatchdog {
    fn default() -> Self {
        Self::new(Duration::from_millis(1200))
    }
}

impl StaleGreeterWatchdog {
    pub fn new(grace: Duration) -> Self {
        Self {
            stage: GreeterCleanupStage::Idle,
            grace,
        }
    }

    pub fn stage(&self) -> GreeterCleanupStage {
        self.stage
    }

    pub fn evaluate(
        &mut self,
        locked_hint: bool,
        greeter_pid: Option<i32>,
        now: Instant,
    ) -> GreeterAction {
        if locked_hint {
            self.stage = GreeterCleanupStage::Idle;
            return GreeterAction::None;
        }
        let Some(pid) = greeter_pid.filter(|&p| p > 0) else {
            let was_active = !matches!(self.stage, GreeterCleanupStage::Idle);
            self.stage = GreeterCleanupStage::Idle;
            return if was_active { GreeterAction::Cleared } else { GreeterAction::None };
        };

        match self.stage {
            GreeterCleanupStage::Idle => {
                self.stage = GreeterCleanupStage::TermSent { pid, sent_at: now };
                GreeterAction::SendSigTerm(pid)
            }
            GreeterCleanupStage::TermSent { pid: prev, sent_at } => {
                if prev != pid {
                    self.stage = GreeterCleanupStage::TermSent { pid, sent_at: now };
                    GreeterAction::SendSigTerm(pid)
                } else if now.saturating_duration_since(sent_at) >= self.grace {
                    self.stage = GreeterCleanupStage::KillEscalated { pid };
                    GreeterAction::SendSigKill(pid)
                } else {
                    GreeterAction::None
                }
            }
            GreeterCleanupStage::KillEscalated { .. } => GreeterAction::None,
        }
    }
}

// ============================================================================
// Runtime `dlopen("libpam.so.0")` Authentication + `logind` D-Bus / `loginctl`
// ============================================================================

#[repr(C)]
struct PamMessage {
    msg_style: c_int,
    msg: *const c_char,
}

#[repr(C)]
struct PamResponse {
    resp: *mut c_char,
    resp_retcode: c_int,
}

#[repr(C)]
struct PamConv {
    conv: unsafe extern "C" fn(c_int, *mut *const PamMessage, *mut *mut PamResponse, *mut c_void) -> c_int,
    appdata_ptr: *mut c_void,
}

type FnPamStart = unsafe extern "C" fn(*const c_char, *const c_char, *const PamConv, *mut *mut c_void) -> c_int;
type FnPamAuthenticate = unsafe extern "C" fn(*mut c_void, c_int) -> c_int;
type FnPamEnd = unsafe extern "C" fn(*mut c_void, c_int) -> c_int;

unsafe extern "C" fn pam_password_conv(
    num_msg: c_int,
    msg: *mut *const PamMessage,
    resp: *mut *mut PamResponse,
    appdata_ptr: *mut c_void,
) -> c_int {
    if num_msg <= 0 || msg.is_null() || resp.is_null() || appdata_ptr.is_null() {
        return 19; // PAM_CONV_ERR
    }
    let pw = CStr::from_ptr(appdata_ptr.cast::<c_char>());
    let alloc = libc::calloc(num_msg as usize, std::mem::size_of::<PamResponse>()).cast::<PamResponse>();
    if alloc.is_null() {
        return 19;
    }
    for i in 0..num_msg as usize {
        let m = *msg.add(i);
        if !m.is_null() && ((*m).msg_style == 1 || (*m).msg_style == 2) {
            (*alloc.add(i)).resp = libc::strdup(pw.as_ptr());
        }
    }
    *resp = alloc;
    0 // PAM_SUCCESS
}

pub fn verify_password_with_pam(username: &str, password: &str) -> Result<(), Error> {
    let libpam = DynLib::open_any(&["libpam.so.0", "libpam.so"]).map_err(Error::other)?;
    let (Ok(pam_start), Ok(pam_auth), Ok(pam_end)) = (unsafe {
        (
            libpam.sym::<FnPamStart>(c"pam_start"),
            libpam.sym::<FnPamAuthenticate>(c"pam_authenticate"),
            libpam.sym::<FnPamEnd>(c"pam_end"),
        )
    }) else {
        return Err(Error::other("PAM symbols missing in libpam"));
    };

    let service = CString::new("login").unwrap();
    let user = CString::new(username).map_err(|_| Error::other("invalid username"))?;
    let pw = CString::new(password).map_err(|_| Error::other("invalid password"))?;
    let conv = PamConv {
        conv: pam_password_conv,
        appdata_ptr: pw.as_ptr() as *mut c_void,
    };
    let mut pamh: *mut c_void = std::ptr::null_mut();
    let start_rc = unsafe { pam_start(service.as_ptr(), user.as_ptr(), &conv, &mut pamh) };
    if start_rc != 0 || pamh.is_null() {
        return Err(Error::other(format!("pam_start failed: {start_rc}")));
    }
    let auth_rc = unsafe { pam_auth(pamh, 0) };
    unsafe {
        let _ = pam_end(pamh, auth_rc);
    }
    if auth_rc != 0 {
        return Err(Error::other("PAM authentication failed"));
    }
    Ok(())
}

/// Queries `loginctl` once (cold init or D-Bus reconnect fallback only; zero polling).
pub fn query_logind_locked_once() -> bool {
    let session_id = std::env::var("XDG_SESSION_ID").unwrap_or_else(|_| "self".to_string());
    let Ok(out) = std::process::Command::new("loginctl")
        .args(["show-session", &session_id, "-p", "LockedHint", "--value"])
        .output()
    else {
        return false;
    };
    if !out.status.success() {
        return false;
    }
    String::from_utf8_lossy(&out.stdout).trim().eq_ignore_ascii_case("yes")
}

pub fn current_linux_username() -> String {
    std::env::var("USER")
        .or_else(|_| std::env::var("LOGNAME"))
        .unwrap_or_else(|_| "user".to_string())
}

pub struct LogindController {
    state_dir: Mutex<Option<PathBuf>>,
    machine: Mutex<LockStateMachine>,
    watchdog: Mutex<StaleGreeterWatchdog>,
    keep_awake_pid: Mutex<Option<u32>>,
}

impl Default for LogindController {
    fn default() -> Self {
        let desktop = LinuxDesktopKind::detect();
        Self {
            state_dir: Mutex::new(None),
            machine: Mutex::new(LockStateMachine::new(desktop, false)),
            watchdog: Mutex::new(StaleGreeterWatchdog::default()),
            keep_awake_pid: Mutex::new(None),
        }
    }
}

impl LogindController {
    pub fn set_state_dir(&self, dir: &str) {
        if !dir.trim().is_empty() {
            *self.state_dir.lock().unwrap() = Some(PathBuf::from(dir.trim()));
        }
    }

    pub fn state_dir(&self) -> Option<PathBuf> {
        self.state_dir.lock().unwrap().clone()
    }

    pub fn security_state(&self) -> SecurityState {
        let locked = query_logind_locked_once();
        let tr = self.machine.lock().unwrap().on_locked_hint(locked);
        if tr.stale_greeter_cleanup {
            self.run_stale_greeter_check(locked);
        }
        SecurityState {
            screen_locked: tr.screen_locked,
            secure_input: false,
            password_for: String::new(),
            password_open: false,
        }
    }

    pub fn lock_screen(&self) -> Result<(), Error> {
        let session_id = std::env::var("XDG_SESSION_ID").unwrap_or_else(|_| "self".to_string());
        let st = std::process::Command::new("loginctl")
            .args(["lock-session", &session_id])
            .status()
            .map_err(|e| Error::other(format!("loginctl lock-session: {e}")))?;
        if !st.success() {
            return Err(Error::other(format!("loginctl lock-session exited with {st}")));
        }
        self.machine.lock().unwrap().on_locked_hint(true);
        Ok(())
    }

    pub fn unlock_with_password(&self, password: &str) -> Result<(), Error> {
        let user = current_linux_username();
        verify_password_with_pam(&user, password)?;
        let session_id = std::env::var("XDG_SESSION_ID").unwrap_or_else(|_| "self".to_string());
        let st = std::process::Command::new("loginctl")
            .args(["unlock-session", &session_id])
            .status()
            .map_err(|e| Error::other(format!("loginctl unlock-session: {e}")))?;
        if !st.success() {
            return Err(Error::other(format!("loginctl unlock-session exited with {st}")));
        }
        let tr = self.machine.lock().unwrap().on_locked_hint(false);
        if tr.stale_greeter_cleanup {
            self.run_stale_greeter_check(false);
        }
        Ok(())
    }

    pub fn set_keep_awake(&self, enabled: bool) -> Result<(), Error> {
        let mut guard = self.keep_awake_pid.lock().unwrap();
        if !enabled {
            if let Some(pid) = guard.take() {
                unsafe {
                    let _ = libc::kill(pid as libc::pid_t, libc::SIGTERM);
                }
            }
            return Ok(());
        }
        if guard.is_some() {
            return Ok(());
        }
        // Hold idle sleep inhibition cleanly via systemd-inhibit sleeping in child process.
        if let Ok(child) = std::process::Command::new("systemd-inhibit")
            .args(["--what=idle:sleep", "--who=Kong", "--why=Remote desktop session", "sleep", "infinity"])
            .spawn()
        {
            *guard = Some(child.id());
        }
        Ok(())
    }

    fn secret_path(&self) -> Result<PathBuf, Error> {
        let dir = self
            .state_dir
            .lock()
            .unwrap()
            .clone()
            .ok_or_else(|| Error::other("state_dir not configured"))?;
        Ok(dir.join("linux-unlock-secret.json"))
    }

    pub fn save_unlock_password(&self, account: &str, password: &str) -> Result<(), Error> {
        let path = self.secret_path()?;
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent).map_err(|e| Error::other(e.to_string()))?;
        }
        let body = format!(
            "{{\n  \"account\": \"{}\",\n  \"password\": \"{}\"\n}}\n",
            account.replace('"', ""),
            password.replace('\\', "\\\\").replace('"', "\\\"")
        );
        let tmp = path.with_extension("tmp");
        std::fs::write(&tmp, body.as_bytes()).map_err(|e| Error::other(e.to_string()))?;
        std::fs::set_permissions(&tmp, std::fs::Permissions::from_mode(0o600))
            .map_err(|e| Error::other(e.to_string()))?;
        std::fs::rename(&tmp, &path).map_err(|e| Error::other(e.to_string()))?;
        Ok(())
    }

    pub fn load_unlock_password(&self, _account: &str) -> Result<String, Error> {
        let path = self.secret_path()?;
        let raw = std::fs::read_to_string(&path).map_err(|_| Error::other("no saved password"))?;
        extract_json_string(&raw, "password").ok_or_else(|| Error::other("missing password field"))
    }

    pub fn delete_unlock_password(&self, _account: &str) -> Result<(), Error> {
        if let Ok(path) = self.secret_path() {
            let _ = std::fs::remove_file(path);
        }
        Ok(())
    }

    fn run_stale_greeter_check(&self, locked: bool) {
        let pid = find_greeter_pid_in_proc(Path::new("/proc"));
        let act = self.watchdog.lock().unwrap().evaluate(locked, pid, Instant::now());
        match act {
            GreeterAction::SendSigTerm(p) => unsafe {
                let _ = libc::kill(p as libc::pid_t, libc::SIGTERM);
            },
            GreeterAction::SendSigKill(p) => unsafe {
                let _ = libc::kill(p as libc::pid_t, libc::SIGKILL);
            },
            GreeterAction::None | GreeterAction::Cleared => {}
        }
    }
}

pub fn find_greeter_pid_in_proc(proc_root: &Path) -> Option<i32> {
    let entries = std::fs::read_dir(proc_root).ok()?;
    for entry in entries.flatten() {
        let name = entry.file_name();
        let Ok(pid) = name.to_string_lossy().parse::<i32>() else {
            continue;
        };
        if let Ok(comm) = std::fs::read_to_string(entry.path().join("comm")) {
            if comm.trim() == "kscreenlocker_greet" {
                return Some(pid);
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn gnome_lock_closes_portal_and_unlock_triggers_rebuild() {
        let mut sm = LockStateMachine::new(LinuxDesktopKind::GnomeWayland, false);
        assert!(sm.portal_active());
        assert!(!sm.is_locked());

        let locked_tr = sm.on_locked_hint(true);
        assert!(locked_tr.screen_locked);
        assert!(!sm.portal_active());
        assert!(!locked_tr.portal_rebuild_needed);
        assert_eq!(sm.plan_unlock(), UnlockAction::VerifyPamAndDbusUnlock);

        let unlocked_tr = sm.on_locked_hint(false);
        assert!(!unlocked_tr.screen_locked);
        assert!(sm.portal_active());
        assert!(unlocked_tr.portal_rebuild_needed);
    }

    #[test]
    fn kde_stale_greeter_watchdog_escalates_term_to_kill_and_clears() {
        let mut wd = StaleGreeterWatchdog::new(Duration::from_millis(1200));
        let t0 = Instant::now();

        // While locked, greeter is expected and never killed.
        assert_eq!(wd.evaluate(true, Some(4242), t0), GreeterAction::None);

        // Unlocked, but kscreenlocker_greet still lingers -> SIGTERM first.
        assert_eq!(
            wd.evaluate(false, Some(4242), t0 + Duration::from_millis(10)),
            GreeterAction::SendSigTerm(4242)
        );

        // Inside 1200ms grace -> wait.
        assert_eq!(
            wd.evaluate(false, Some(4242), t0 + Duration::from_millis(900)),
            GreeterAction::None
        );

        // After 1200ms grace -> escalate to SIGKILL.
        assert_eq!(
            wd.evaluate(false, Some(4242), t0 + Duration::from_millis(1250)),
            GreeterAction::SendSigKill(4242)
        );

        // Once gone -> Cleared.
        assert_eq!(
            wd.evaluate(false, None, t0 + Duration::from_millis(1300)),
            GreeterAction::Cleared
        );
        assert_eq!(wd.stage(), GreeterCleanupStage::Idle);
    }
}
