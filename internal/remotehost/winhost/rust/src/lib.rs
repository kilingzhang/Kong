mod annexb;
mod mygo;

#[cfg(target_os = "windows")]
mod win_audio;
#[cfg(target_os = "windows")]
mod win_capture;
#[cfg(target_os = "windows")]
mod win_clipboard;
#[cfg(target_os = "windows")]
mod win_cursor;
#[cfg(target_os = "windows")]
mod win_d3d_vpp;
#[cfg(target_os = "windows")]
mod win_displays;
#[cfg(target_os = "windows")]
mod win_encoder;
#[cfg(target_os = "windows")]
mod win_input;
#[cfg(target_os = "windows")]
mod win_nvenc;
#[cfg(target_os = "windows")]
mod win_privacy;
#[cfg(target_os = "windows")]
mod win_reach;
#[cfg(target_os = "windows")]
mod win_service;
#[cfg(target_os = "windows")]
mod win_system;
#[cfg(target_os = "windows")]
mod win_unlock;
#[cfg(target_os = "windows")]
mod win_video_maker;
#[cfg(target_os = "windows")]
mod win_virtual_display;
#[cfg(target_os = "windows")]
mod win_wic;
#[cfg(target_os = "windows")]
mod win_workspace;

use mygo::*;
use std::sync::Arc;

pub fn make_service() -> Result<Arc<dyn Service>, Error> {
    #[cfg(target_os = "windows")]
    {
        win_service::WinHostService::new()
    }
    #[cfg(not(target_os = "windows"))]
    {
        Err(Error::Unsupported)
    }
}

pub fn make_video_maker() -> Result<Arc<dyn VideoMaker>, Error> {
    #[cfg(target_os = "windows")]
    {
        Ok(Arc::new(win_video_maker::FileVideoMaker))
    }
    #[cfg(not(target_os = "windows"))]
    {
        Err(Error::Unsupported)
    }
}
