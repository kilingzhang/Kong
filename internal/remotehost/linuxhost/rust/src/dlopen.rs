#![allow(dead_code)]
//! Zero-hard-dependency runtime dynamic library loader (`dlopen` / `dlsym`).
//!
//! Keeps `liblinuxhost.so` free of compile-time `DT_NEEDED` dependencies on
//! GPU, display, audio, or PAM libraries so the same binary runs on headless
//! CPU-only servers as well as full NVIDIA/AMD/Intel desktop workstations.

use std::ffi::{c_void, CStr, CString};
use std::marker::PhantomData;
use std::mem;
use std::ptr::NonNull;

pub struct DynLib {
    handle: NonNull<c_void>,
    soname: String,
    // Ensure !Send/!Sync is overridden cleanly only when safe; ELF dlopen handles
    // are process-wide thread-safe reference-counted handles on Linux/macOS.
    _marker: PhantomData<*const c_void>,
}

unsafe impl Send for DynLib {}
unsafe impl Sync for DynLib {}

impl DynLib {
    /// Opens a shared library by exact path or SONAME using `RTLD_LAZY | RTLD_LOCAL`.
    pub fn open(soname: &str) -> Result<Self, String> {
        let c_name = CString::new(soname)
            .map_err(|_| format!("invalid library name with interior NUL: {soname:?}"))?;
        let raw = unsafe { libc::dlopen(c_name.as_ptr(), libc::RTLD_LAZY | libc::RTLD_LOCAL) };
        let Some(handle) = NonNull::new(raw) else {
            let err = last_dlerror();
            return Err(format!("dlopen({soname}): {err}"));
        };
        Ok(Self {
            handle,
            soname: soname.to_string(),
            _marker: PhantomData,
        })
    }

    /// Tries candidate SONAMEs in order and returns the first library that loads.
    pub fn open_any(candidates: &[&str]) -> Result<Self, String> {
        let mut errors = Vec::new();
        for name in candidates {
            match Self::open(name) {
                Ok(lib) => return Ok(lib),
                Err(err) => errors.push(err),
            }
        }
        if errors.is_empty() {
            Err("no candidate shared libraries provided".to_string())
        } else {
            Err(errors.join("; "))
        }
    }

    pub fn soname(&self) -> &str {
        &self.soname
    }

    /// Resolves a typed symbol pointer (function pointer or global symbol).
    ///
    /// # Safety
    /// Caller must ensure `T` matches the exact C ABI signature of `symbol`.
    pub unsafe fn sym<T: Copy>(&self, symbol: &CStr) -> Result<T, String> {
        assert_eq!(
            mem::size_of::<T>(),
            mem::size_of::<*mut c_void>(),
            "dlopen symbol type must be pointer-sized"
        );
        let _ = libc::dlerror();
        let ptr = libc::dlsym(self.handle.as_ptr(), symbol.as_ptr());
        if ptr.is_null() {
            let err = last_dlerror();
            return Err(format!(
                "dlsym({}, {:?}): {err}",
                self.soname,
                symbol.to_string_lossy()
            ));
        }
        Ok(mem::transmute_copy::<*mut c_void, T>(&ptr))
    }

    /// Resolves an optional symbol without failing the caller if absent.
    ///
    /// # Safety
    /// Caller must ensure `T` matches the exact C ABI signature of `symbol`.
    pub unsafe fn opt_sym<T: Copy>(&self, symbol: &CStr) -> Option<T> {
        self.sym::<T>(symbol).ok()
    }
}

impl Drop for DynLib {
    fn drop(&mut self) {
        unsafe {
            let _ = libc::dlclose(self.handle.as_ptr());
        }
    }
}

fn last_dlerror() -> String {
    unsafe {
        let err = libc::dlerror();
        if err.is_null() {
            "unknown error".to_string()
        } else {
            CStr::from_ptr(err).to_string_lossy().into_owned()
        }
    }
}

/// Evaluates SONAME fallback candidates against an injectable loader callback.
pub fn probe_candidates_with<T, F>(candidates: &[&str], mut loader: F) -> Result<T, String>
where
    F: FnMut(&str) -> Result<T, String>,
{
    let mut errs = Vec::new();
    for &c in candidates {
        match loader(c) {
            Ok(v) => return Ok(v),
            Err(e) => errs.push(format!("{c}: {e}")),
        }
    }
    Err(if errs.is_empty() {
        "no candidates".to_string()
    } else {
        errs.join("; ")
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn open_any_empty_and_missing_fail_gracefully() {
        assert!(DynLib::open_any(&[]).is_err());
        let err = DynLib::open_any(&["libkong_nonexistent_1.so", "libkong_nonexistent_2.so"])
            .err()
            .unwrap();
        assert!(err.contains("libkong_nonexistent_1.so"));
        assert!(err.contains("libkong_nonexistent_2.so"));
    }

    #[test]
    fn open_interior_nul_rejected() {
        let err = DynLib::open("libfoo\0.so").err().unwrap();
        assert!(err.contains("NUL"));
    }

    #[test]
    fn probe_candidates_selects_first_working_soname() {
        let res = probe_candidates_with(&["libcuda.so.1", "libcuda.so"], |name| {
            if name == "libcuda.so" {
                Ok("loaded_fallback")
            } else {
                Err("missing".to_string())
            }
        });
        assert_eq!(res.unwrap(), "loaded_fallback");
    }
}
