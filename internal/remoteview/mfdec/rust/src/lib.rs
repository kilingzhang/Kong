mod mygo;

#[cfg(target_os = "windows")]
mod mf_poster;
#[cfg(target_os = "windows")]
mod mf_windows;

use mygo::*;
use std::sync::Arc;

#[cfg(target_os = "windows")]
pub fn make_decoder() -> Result<Arc<dyn Decoder>, Error> {
    mf_windows::make_windows_decoder()
}

#[cfg(not(target_os = "windows"))]
pub fn make_decoder() -> Result<Arc<dyn Decoder>, Error> {
    Err(Error::Unsupported)
}
