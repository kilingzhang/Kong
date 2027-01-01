//! Opens the lock screen with the password of the account, through Kong's
//! helper, and keeps that password in the Credential Manager of the account.

use crate::mygo::{Error, WinhostError};
use crate::win_input::{key_press, text_inputs};
use crate::win_reach;
use std::time::Duration;

use windows::core::{HSTRING, PCWSTR, PWSTR};
use windows::Win32::Foundation::ERROR_NOT_FOUND;
use windows::Win32::Security::Credentials::{
    CredDeleteW, CredFree, CredReadW, CredWriteW, CREDENTIALW, CRED_PERSIST_LOCAL_MACHINE,
    CRED_TYPE_GENERIC,
};
use windows::Win32::UI::Input::KeyboardAndMouse::{VK_A, VK_BACK, VK_LCONTROL, VK_RETURN, VK_SPACE};

/// How long the clock takes to slide away from the field for the password.
const CURTAIN: Duration = Duration::from_millis(1200);

pub fn unlock(password: &str) -> Result<(), Error> {
    if password.is_empty() || password.contains(['\r', '\n']) {
        return Err(Error::Module(WinhostError::PermissionDenied));
    }
    match win_reach::seen() {
        None => return Err(Error::Module(WinhostError::PermissionRequired)),
        Some(seen) if !seen.locked => return Ok(()),
        Some(_) => {}
    }
    let send = |inputs: Vec<_>| -> Result<(), Error> {
        match win_reach::send(&inputs) {
            Ok(taken) if taken == inputs.len() => Ok(()),
            Ok(_) => Err(Error::Module(WinhostError::ScreenLocked)),
            Err(e) => Err(Error::other(e)),
        }
    };
    send(key_press(VK_SPACE, None))?;
    std::thread::sleep(CURTAIN);
    // A computer of a company may show the field only after Ctrl+Alt+Delete.
    if win_reach::seen().is_some_and(|seen| seen.locked && !seen.secure) {
        win_reach::attention().map_err(Error::other)?;
        std::thread::sleep(CURTAIN);
    }
    // Whatever stood in the field before, also the space above.
    send(key_press(VK_A, Some(VK_LCONTROL)))?;
    send(key_press(VK_BACK, None))?;
    send(text_inputs(password))?;
    send(key_press(VK_RETURN, None))
}

fn name_of(account: &str) -> HSTRING {
    HSTRING::from(format!("Kong/unlock/{account}"))
}

pub fn save(account: &str, password: &str) -> Result<(), Error> {
    let target = name_of(account);
    let user = HSTRING::from(account);
    let mut secret: Vec<u8> = password.encode_utf16().flat_map(u16::to_le_bytes).collect();
    let credential = CREDENTIALW {
        Type: CRED_TYPE_GENERIC,
        TargetName: PWSTR(target.as_ptr() as *mut u16),
        UserName: PWSTR(user.as_ptr() as *mut u16),
        CredentialBlobSize: secret.len() as u32,
        CredentialBlob: secret.as_mut_ptr(),
        // On this computer only: another one has another password.
        Persist: CRED_PERSIST_LOCAL_MACHINE,
        ..Default::default()
    };
    let saved = unsafe { CredWriteW(&credential, 0) };
    secret.fill(0);
    saved.map_err(|e| Error::other(format!("CredWrite: {e}")))
}

/// The saved password, or nothing when none is.
pub fn load(account: &str) -> Result<String, Error> {
    unsafe {
        let mut found: *mut CREDENTIALW = std::ptr::null_mut();
        match CredReadW(PCWSTR(name_of(account).as_ptr()), CRED_TYPE_GENERIC, None, &mut found) {
            Err(e) if e.code() == ERROR_NOT_FOUND.to_hresult() => return Ok(String::new()),
            Err(e) => return Err(Error::other(format!("CredRead: {e}"))),
            Ok(()) => {}
        }
        let credential = &*found;
        let bytes = if credential.CredentialBlob.is_null() {
            &[][..]
        } else {
            std::slice::from_raw_parts(credential.CredentialBlob, credential.CredentialBlobSize as usize)
        };
        let units: Vec<u16> = bytes.chunks_exact(2).map(|b| u16::from_le_bytes([b[0], b[1]])).collect();
        CredFree(found as *const _);
        String::from_utf16(&units).map_err(|_| Error::other("the saved password cannot be read"))
    }
}

pub fn delete(account: &str) -> Result<(), Error> {
    match unsafe { CredDeleteW(PCWSTR(name_of(account).as_ptr()), CRED_TYPE_GENERIC, None) } {
        Err(e) if e.code() != ERROR_NOT_FOUND.to_hresult() => Err(Error::other(format!("CredDelete: {e}"))),
        _ => Ok(()),
    }
}
