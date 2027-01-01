//! Asks Kong's helper for what Windows keeps from an ordinary program: input
//! for the windows of programs with administrator rights, and all of the lock
//! screen and of the question about those rights. The other side, and why, is
//! in internal/remotehost/reach.

use std::fs::{File, OpenOptions};
use std::io::{Read, Write};
use std::os::windows::fs::OpenOptionsExt;
use std::os::windows::io::AsRawHandle;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use windows::core::BOOL;
use windows::Win32::Foundation::{ERROR_PIPE_BUSY, HANDLE};
use windows::Win32::Security::{
    GetKernelObjectSecurity, GetSecurityDescriptorOwner, IsWellKnownSid, WinLocalSystemSid,
    OWNER_SECURITY_INFORMATION, PSECURITY_DESCRIPTOR, PSID,
};
use windows::Win32::Storage::FileSystem::SECURITY_IDENTIFICATION;
use windows::Win32::UI::Input::KeyboardAndMouse::INPUT;

const PIPE: &str = r"\\.\pipe\KongReach";
const VERSION: i64 = 1;

const ASK_STATE: u32 = 1;
const ASK_INPUT: u32 = 2;
const ASK_PICTURE: u32 = 3;
const ASK_ATTENTION: u32 = 4;

/// How long a missing helper is taken as missing, so that moving the pointer
/// does not look for it a hundred times a second.
const MISSING_FOR: Duration = Duration::from_millis(500);

#[derive(Default)]
struct Line {
    pipe: Option<File>,
    missed: Option<Instant>,
}

static LINE: Mutex<Line> = Mutex::new(Line { pipe: None, missed: None });

/// What the helper sees on the screen.
pub struct Seen {
    pub locked: bool,
    /// The lock screen's password field, or the question about rights.
    pub secure: bool,
    pub program: String,
}

/// True when the helper answers. `fresh` also looks for one that was missing
/// a moment ago.
pub fn ready(fresh: bool) -> bool {
    if fresh {
        LINE.lock().unwrap().missed = None;
    }
    seen().is_some()
}

pub fn seen() -> Option<Seen> {
    let line = String::from_utf8(ask(ASK_STATE, &[]).ok()?).ok()?;
    let mut parts = line.splitn(4, ' ');
    if parts.next()?.parse::<i64>().ok()? != VERSION {
        return None;
    }
    let locked = parts.next()? == "true";
    let secure = parts.next()? == "true";
    Some(Seen { locked, secure, program: parts.next()?.to_string() })
}

/// Passes on input, and tells how much of it Windows took.
pub fn send(inputs: &[INPUT]) -> Result<usize, String> {
    let bytes = unsafe {
        std::slice::from_raw_parts(inputs.as_ptr() as *const u8, std::mem::size_of_val(inputs))
    };
    let taken = ask(ASK_INPUT, bytes)?;
    Ok(u32::from_le_bytes(taken.as_slice().try_into().map_err(|_| "no count")?) as usize)
}

/// Presses Ctrl+Alt+Delete.
pub fn attention() -> Result<(), String> {
    ask(ASK_ATTENTION, &[]).map(|_| ())
}

/// A part of the screen as rows of BGRA from the top.
pub fn picture(x: i32, y: i32, width: i32, height: i32) -> Result<Vec<u8>, String> {
    let mut area = Vec::with_capacity(16);
    for n in [x, y, width, height] {
        area.extend_from_slice(&n.to_le_bytes());
    }
    let bgra = ask(ASK_PICTURE, &area)?;
    if bgra.len() != width as usize * height as usize * 4 {
        return Err("a picture of another size".to_string());
    }
    Ok(bgra)
}

/// One question at a time. A line that broke is opened again for the next one:
/// this one may have been heard, and a click must not come twice.
fn ask(kind: u32, body: &[u8]) -> Result<Vec<u8>, String> {
    let mut line = LINE.lock().unwrap();
    if line.pipe.is_none() {
        if line.missed.is_some_and(|at| at.elapsed() < MISSING_FOR) {
            return Err("no helper".to_string());
        }
        match open() {
            Ok(pipe) => *line = Line { pipe: Some(pipe), missed: None },
            Err(e) => {
                line.missed = Some(Instant::now());
                return Err(e);
            }
        }
    }
    let answer = talk(line.pipe.as_mut().unwrap(), kind, body);
    match answer {
        Ok(answer) => answer,
        Err(e) => {
            line.pipe = None;
            Err(e.to_string())
        }
    }
}

fn talk(pipe: &mut File, kind: u32, body: &[u8]) -> std::io::Result<Result<Vec<u8>, String>> {
    let mut out = Vec::with_capacity(8 + body.len());
    out.extend_from_slice(&kind.to_le_bytes());
    out.extend_from_slice(&(body.len() as u32).to_le_bytes());
    out.extend_from_slice(body);
    pipe.write_all(&out)?;
    let mut head = [0u8; 8];
    pipe.read_exact(&mut head)?;
    let failed = u32::from_le_bytes([head[0], head[1], head[2], head[3]]) != 0;
    let size = u32::from_le_bytes([head[4], head[5], head[6], head[7]]) as usize;
    let mut answer = vec![0u8; size];
    pipe.read_exact(&mut answer)?;
    Ok(if failed { Err(String::from_utf8_lossy(&answer).into_owned()) } else { Ok(answer) })
}

fn open() -> Result<File, String> {
    let mut last = String::new();
    for _ in 0..5 {
        // The helper may learn who Kong is, and never act as Kong.
        let opened = OpenOptions::new()
            .read(true)
            .write(true)
            .security_qos_flags(SECURITY_IDENTIFICATION.0)
            .open(PIPE);
        match opened {
            Ok(pipe) => {
                return if is_our_helper(&pipe) {
                    Ok(pipe)
                } else {
                    Err("another program took the helper's name".to_string())
                };
            }
            Err(e) if e.raw_os_error() == Some(ERROR_PIPE_BUSY.0 as i32) => {
                last = e.to_string();
                std::thread::sleep(Duration::from_millis(20));
            }
            Err(e) => return Err(e.to_string()),
        }
    }
    Err(last)
}

/// Any program may open a pipe of this name while the helper does not run, and
/// would get to read passwords. Only the system itself can own one, and only an
/// administrator can put a program there. (Windows does not tell an ordinary
/// program which program runs as the system.)
fn is_our_helper(pipe: &File) -> bool {
    let handle = HANDLE(pipe.as_raw_handle());
    let what = OWNER_SECURITY_INFORMATION.0;
    unsafe {
        let mut size = 0u32;
        let _ = GetKernelObjectSecurity(handle, what, None, 0, &mut size);
        // Words, so that it lies where Windows wants it.
        let mut held = vec![0u64; (size as usize).div_ceil(8)];
        let descriptor = PSECURITY_DESCRIPTOR(held.as_mut_ptr() as *mut _);
        if size == 0 || GetKernelObjectSecurity(handle, what, Some(descriptor), size, &mut size).is_err() {
            return false;
        }
        let mut owner = PSID::default();
        let mut by_default = BOOL::default();
        GetSecurityDescriptorOwner(descriptor, &mut owner, &mut by_default).is_ok()
            && !owner.is_invalid()
            && IsWellKnownSid(owner, WinLocalSystemSid).as_bool()
    }
}
