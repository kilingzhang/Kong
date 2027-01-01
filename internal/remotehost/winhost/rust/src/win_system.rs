use crate::mygo::{Error, Info, SecurityState, WinhostError};
use crate::win_reach;
use std::ffi::c_void;
use std::sync::{Mutex, OnceLock};
use std::time::{SystemTime, UNIX_EPOCH};

use windows::core::PWSTR;
use windows::Win32::Foundation::{CloseHandle, ERROR_ACCESS_DENIED, HANDLE, MAX_PATH};
use windows::Win32::Security::{
    EqualSid, GetSidSubAuthority, GetSidSubAuthorityCount, GetTokenInformation,
    TokenIntegrityLevel, TokenUser, TOKEN_MANDATORY_LABEL, TOKEN_QUERY, TOKEN_USER,
};
use windows::Win32::System::LibraryLoader::GetModuleFileNameW;
use windows::Win32::System::Power::{
    PowerClearRequest, PowerCreateRequest, PowerRequestDisplayRequired, PowerRequestSystemRequired,
    PowerSetRequest,
};
use windows::Win32::System::RemoteDesktop::{
    WTSFreeMemory, WTSQuerySessionInformationW, WTSSessionInfoEx, WTSINFOEXW, WTS_CURRENT_SESSION,
    WTS_SESSIONSTATE_UNLOCK,
};
use windows::Win32::System::Shutdown::LockWorkStation;
use windows::Win32::System::StationsAndDesktops::{
    CloseDesktop, GetUserObjectInformationW, OpenInputDesktop, UOI_NAME,
};
use windows::Win32::System::Threading::{
    GetCurrentProcess, GetCurrentProcessId, OpenProcess, OpenProcessToken,
    QueryFullProcessImageNameW, PROCESS_NAME_WIN32, PROCESS_QUERY_LIMITED_INFORMATION,
    REASON_CONTEXT, REASON_CONTEXT_0, POWER_REQUEST_CONTEXT_SIMPLE_STRING,
};

use windows::Win32::UI::WindowsAndMessaging::{GetForegroundWindow, GetWindowThreadProcessId};

const POWER_REQUEST_CONTEXT_VERSION: u32 = 0;

struct PowerRequestHandle(HANDLE);
unsafe impl Send for PowerRequestHandle {}
unsafe impl Sync for PowerRequestHandle {}

impl Drop for PowerRequestHandle {
    fn drop(&mut self) {
        if !self.0.is_invalid() {
            unsafe {
                let _ = PowerClearRequest(self.0, PowerRequestDisplayRequired);
                let _ = PowerClearRequest(self.0, PowerRequestSystemRequired);
                let _ = CloseHandle(self.0);
            }
        }
    }
}

pub struct KeepAwakeState {
    handle: Mutex<Option<PowerRequestHandle>>,
}

impl Default for KeepAwakeState {
    fn default() -> Self {
        Self {
            handle: Mutex::new(None),
        }
    }
}

impl KeepAwakeState {
    pub fn set_enabled(&self, enabled: bool) -> Result<(), Error> {
        let mut guard = self.handle.lock().unwrap();
        if !enabled {
            *guard = None;
            return Ok(());
        }
        if guard.is_some() {
            return Ok(());
        }
        let reason: Vec<u16> = "Kong remote desktop session\0".encode_utf16().collect();
        let ctx = REASON_CONTEXT {
            Version: POWER_REQUEST_CONTEXT_VERSION,
            Flags: POWER_REQUEST_CONTEXT_SIMPLE_STRING,
            Reason: REASON_CONTEXT_0 {
                SimpleReasonString: PWSTR(reason.as_ptr() as *mut u16),
            },
        };
        let handle = unsafe { PowerCreateRequest(&ctx) }
            .map_err(|e| Error::other(format!("PowerCreateRequest: {e}")))?;
        unsafe {
            let _ = PowerSetRequest(handle, PowerRequestSystemRequired);
            let _ = PowerSetRequest(handle, PowerRequestDisplayRequired);
        }
        *guard = Some(PowerRequestHandle(handle));
        Ok(())
    }
}

static STARTED_AT_UNIX: OnceLock<i64> = OnceLock::new();

pub fn current_exe_path() -> String {
    let mut buf = vec![0u16; MAX_PATH as usize];
    let len = unsafe { GetModuleFileNameW(None, &mut buf) } as usize;
    if len == 0 {
        return String::new();
    }
    String::from_utf16_lossy(&buf[..len])
}

fn fnv1a64_hex(s: &str) -> String {
    let mut h: u64 = 14695981039346656037;
    for b in s.as_bytes() {
        h ^= *b as u64;
        h = h.wrapping_mul(1099511628211);
    }
    format!("{h:016x}")
}

pub fn host_info() -> Info {
    let started = *STARTED_AT_UNIX.get_or_init(|| {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0)
    });
    let exe = current_exe_path();
    let pid = unsafe { GetCurrentProcessId() } as i64;
    Info {
        platform: "windows".to_string(),
        bundle_id: "app.kong.server".to_string(),
        bundle_path: exe.clone(),
        version: String::new(),
        team_id: "windows-user".to_string(),
        cd_hash: fnv1a64_hex(&exe),
        process_id: pid,
        started_at_unix: started,
        hardened_trusted: true,
    }
}

unsafe fn process_user_sid(process: HANDLE) -> Option<Vec<u8>> {
    let mut token = HANDLE::default();
    if OpenProcessToken(process, TOKEN_QUERY, &mut token).is_err() {
        return None;
    }
    let mut needed = 0u32;
    let _ = GetTokenInformation(token, TokenUser, None, 0, &mut needed);
    if needed == 0 {
        let _ = CloseHandle(token);
        return None;
    }
    let mut buf = vec![0u8; needed as usize];
    let ok = GetTokenInformation(
        token,
        TokenUser,
        Some(buf.as_mut_ptr() as *mut c_void),
        needed,
        &mut needed,
    )
    .is_ok();
    let _ = CloseHandle(token);
    if !ok {
        return None;
    }
    Some(buf)
}

pub fn verify_peer_process(pid: i64) -> Result<bool, Error> {
    if pid <= 0 {
        return Ok(false);
    }
    unsafe {
        let proc_h = match OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid as u32) {
            Ok(h) => h,
            Err(_) => return Ok(false),
        };
        let mut name_buf = vec![0u16; MAX_PATH as usize];
        let mut name_len = name_buf.len() as u32;
        let has_name = QueryFullProcessImageNameW(
            proc_h,
            PROCESS_NAME_WIN32,
            PWSTR(name_buf.as_mut_ptr()),
            &mut name_len,
        )
        .is_ok();
        let peer_sid = process_user_sid(proc_h);
        let self_sid = process_user_sid(GetCurrentProcess());
        let _ = CloseHandle(proc_h);

        if !has_name {
            return Ok(false);
        }
        let image_path = String::from_utf16_lossy(&name_buf[..name_len as usize]);
        let base = image_path
            .rsplit(|c| c == '\\' || c == '/')
            .next()
            .unwrap_or("");
        if !base.eq_ignore_ascii_case("kong.exe") {
            return Ok(false);
        }
        match (peer_sid, self_sid) {
            (Some(p_buf), Some(s_buf)) => {
                let p_tu = &*(p_buf.as_ptr() as *const TOKEN_USER);
                let s_tu = &*(s_buf.as_ptr() as *const TOKEN_USER);
                Ok(EqualSid(p_tu.User.Sid, s_tu.User.Sid).is_ok())
            }
            _ => Ok(false),
        }
    }
}

/// The program of a process, by its path. Empty when Windows does not tell.
pub fn program_of(pid: u32) -> String {
    if pid == 0 {
        return String::new();
    }
    unsafe {
        let Ok(process) = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid) else {
            return String::new();
        };
        let mut path = vec![0u16; 1024];
        let mut len = path.len() as u32;
        let ok = QueryFullProcessImageNameW(
            process,
            PROCESS_NAME_WIN32,
            PWSTR(path.as_mut_ptr()),
            &mut len,
        )
        .is_ok();
        let _ = CloseHandle(process);
        if !ok {
            return String::new();
        }
        String::from_utf16_lossy(&path[..len as usize])
    }
}

/// The program of the window that has the keyboard, by its path.
fn foreground_program() -> String {
    let mut pid = 0u32;
    unsafe { GetWindowThreadProcessId(GetForegroundWindow(), Some(&mut pid)) };
    program_of(pid)
}

/// What the screen shows.
#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Desktop {
    /// The windows of the person.
    Ordinary,
    /// Another one that Kong may look at, such as a screen saver.
    Other,
    /// The lock screen, or the question about administrator rights. Only
    /// Kong's helper gets there (win_reach).
    Secure,
}

pub fn desktop() -> Desktop {
    unsafe {
        let Ok(desk) = OpenInputDesktop(
            windows::Win32::System::StationsAndDesktops::DESKTOP_CONTROL_FLAGS(0),
            false,
            windows::Win32::System::StationsAndDesktops::DESKTOP_SWITCHDESKTOP,
        ) else {
            return Desktop::Secure;
        };
        let mut name_buf = [0u16; 128];
        let mut needed = 0u32;
        let ok = GetUserObjectInformationW(
            HANDLE(desk.0),
            UOI_NAME,
            Some(name_buf.as_mut_ptr() as *mut c_void),
            (name_buf.len() * 2) as u32,
            Some(&mut needed),
        )
        .is_ok();
        let _ = CloseDesktop(desk);
        let end = name_buf.iter().position(|&c| c == 0).unwrap_or(name_buf.len());
        let name = String::from_utf16_lossy(&name_buf[..end]);
        if !ok || name.eq_ignore_ascii_case("Winlogon") {
            Desktop::Secure
        } else if name.eq_ignore_ascii_case("Default") {
            Desktop::Ordinary
        } else {
            Desktop::Other
        }
    }
}

/// Whether the computer is locked, or None when Windows does not say. The
/// desktop alone does not tell: the clock of the lock screen is on the ordinary
/// one, and its password field shares the secure one with the question about
/// administrator rights.
fn session_locked() -> Option<bool> {
    unsafe {
        let mut found = PWSTR::null();
        let mut size = 0u32;
        let asked = WTSQuerySessionInformationW(
            None,
            WTS_CURRENT_SESSION,
            WTSSessionInfoEx,
            &mut found,
            &mut size,
        );
        if asked.is_err() || found.is_null() {
            return None;
        }
        let info = &*(found.0 as *const WTSINFOEXW);
        let locked = (info.Level == 1)
            .then(|| info.Data.WTSInfoExLevel1.SessionFlags != WTS_SESSIONSTATE_UNLOCK as i32);
        WTSFreeMemory(found.0 as *mut c_void);
        locked
    }
}

pub fn security_state() -> SecurityState {
    let shown = desktop();
    SecurityState {
        screen_locked: match shown {
            Desktop::Ordinary => session_locked().unwrap_or(false),
            Desktop::Other => true,
            Desktop::Secure => session_locked().unwrap_or(true),
        },
        secure_input: false,
        password_for: match shown {
            Desktop::Secure => win_reach::seen().map(|seen| seen.program).unwrap_or_default(),
            _ => foreground_program(),
        },
        // Such a window stays in front while it checks a password.
        password_open: false,
    }
}

pub fn lock_workstation() -> Result<(), Error> {
    unsafe { LockWorkStation() }
        .map_err(|e| Error::other(format!("LockWorkStation: {e}")))?;
    Ok(())
}

/// How far a program may reach, as Windows ranks it: 0x2000 for ordinary
/// programs, 0x3000 for those an administrator started. None when the program
/// cannot be asked, and u32::MAX when Windows keeps its rank from Kong, which
/// it only does for a higher one.
fn rank_of(process: HANDLE) -> Option<u32> {
    unsafe {
        let mut token = HANDLE::default();
        if let Err(e) = OpenProcessToken(process, TOKEN_QUERY, &mut token) {
            return (e.code() == ERROR_ACCESS_DENIED.to_hresult()).then_some(u32::MAX);
        }
        let mut len = 0u32;
        let _ = GetTokenInformation(token, TokenIntegrityLevel, None, 0, &mut len);
        // Words of eight bytes, since the answer starts with a pointer.
        let mut buf = vec![0u64; (len as usize).div_ceil(8).max(1)];
        let size = (buf.len() * 8) as u32;
        let asked = GetTokenInformation(
            token,
            TokenIntegrityLevel,
            Some(buf.as_mut_ptr() as *mut c_void),
            size,
            &mut len,
        );
        let _ = CloseHandle(token);
        asked.ok()?;
        let sid = (*(buf.as_ptr() as *const TOKEN_MANDATORY_LABEL)).Label.Sid;
        let count = *GetSidSubAuthorityCount(sid);
        (count > 0).then(|| *GetSidSubAuthority(sid, u32::from(count) - 1))
    }
}

/// Windows drops the clicks and keys of an ordinary program for the windows of
/// one with administrator rights, and tells nobody. This tells it beforehand.
pub fn drops_input_of_kong(pid: u32) -> bool {
    if pid == 0 {
        return false;
    }
    unsafe {
        let process = match OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid) {
            Ok(process) => process,
            // Such as one that an administrator with another account started.
            Err(e) => return e.code() == ERROR_ACCESS_DENIED.to_hresult(),
        };
        let theirs = rank_of(process);
        let _ = CloseHandle(process);
        matches!((theirs, rank_of(GetCurrentProcess())), (Some(t), Some(own)) if t > own)
    }
}

pub fn check_not_own_server_window(pid: u32) -> Result<(), Error> {
    if pid != 0 && pid == unsafe { GetCurrentProcessId() } {
        return Err(Error::Module(WinhostError::TargetReadOnly));
    }
    Ok(())
}
