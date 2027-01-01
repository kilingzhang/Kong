use crate::mygo::{
    stream_of, CaptureMode, CaptureOptions, Codec, Error, Frame, Stream, StreamLimits,
    WinhostError,
};
use crate::win_audio::AudioCaptureHandle;
use crate::win_d3d_vpp::{
    converts, enable_multithread_protection, input_color_space_for_format, select_vpp_output_format,
};
use crate::win_displays::{find_monitor, MonitorRecord};
use crate::win_encoder::{EncoderControl, EncoderParams, EncoderRegistry, VideoEncoder};
use crate::win_reach;
use crate::win_system::{check_not_own_server_window, desktop, Desktop};
use crate::win_wic::encode_bgra_to_jpeg;
use crate::win_workspace::capture_window_bgra;
use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, Receiver};
use std::sync::Arc;
use std::time::{Duration, Instant};

use windows::core::Interface;
use windows::Win32::Foundation::{GetLastError, HMODULE, HWND, RECT};
use windows::Win32::Graphics::Direct3D::{
    D3D_DRIVER_TYPE_UNKNOWN, D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_11_1,
};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Resource, ID3D11Texture2D,
    D3D11_BIND_RENDER_TARGET, D3D11_BIND_SHADER_RESOURCE, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
    D3D11_CREATE_DEVICE_VIDEO_SUPPORT, D3D11_RESOURCE_MISC_GDI_COMPATIBLE, D3D11_SDK_VERSION,
    D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT,
};
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020, DXGI_COLOR_SPACE_TYPE, DXGI_FORMAT,
    DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_FORMAT_R10G10B10A2_UNORM,
    DXGI_FORMAT_R16G16B16A16_FLOAT, DXGI_SAMPLE_DESC,
};
use windows::Win32::Graphics::Dxgi::{
    CreateDXGIFactory1, IDXGIAdapter, IDXGIFactory1, IDXGIOutput1, IDXGIOutput5, IDXGIOutput6,
    IDXGIOutputDuplication, IDXGIResource, IDXGISurface1, DXGI_ERROR_ACCESS_LOST,
    DXGI_ERROR_WAIT_TIMEOUT, DXGI_OUTDUPL_FRAME_INFO,
};
use windows::Win32::Graphics::Gdi::{
    BitBlt, CreateCompatibleBitmap, CreateCompatibleDC, DeleteDC, DeleteObject, GetDC, GetDIBits,
    ReleaseDC, SelectObject, BITMAPINFO, BITMAPINFOHEADER, BI_RGB, CAPTUREBLT, DIB_RGB_COLORS,
    SRCCOPY,
};
use windows::Win32::UI::WindowsAndMessaging::{
    DrawIconEx, GetCursorInfo, GetIconInfo, GetWindowThreadProcessId, IsWindow, CURSORINFO,
    CURSOR_SHOWING, DI_NORMAL, ICONINFO,
};

pub(crate) fn compute_scaled_size(
    src_w: u32,
    src_h: u32,
    max_w: i64,
    max_h: i64,
    scale: f64,
) -> (u32, u32) {
    let clamped_scale = if scale.is_finite() && scale > 0.0 {
        scale.clamp(0.25, 1.0)
    } else {
        1.0
    };
    let mut tw = (src_w.max(16) as f64) * clamped_scale;
    let mut th = (src_h.max(16) as f64) * clamped_scale;
    if max_w > 0 && tw > max_w as f64 {
        let ratio = (max_w as f64) / tw;
        tw *= ratio;
        th *= ratio;
    }
    if max_h > 0 && th > max_h as f64 {
        let ratio = (max_h as f64) / th;
        tw *= ratio;
        th *= ratio;
    }
    let w = (((tw.round() as u32).max(16)) + 1) & !1;
    let h = (((th.round() as u32).max(16)) + 1) & !1;
    (w, h)
}

pub(crate) fn frame_interval_for_fps(fps: u64) -> Duration {
    let clamped = fps.clamp(1, 144);
    Duration::from_micros(1_000_000 / clamped)
}

pub(crate) fn should_skip_idle_frame(got_new: bool, need_kf: bool, emitted_first: bool, coarse: bool) -> bool {
    !got_new && !need_kf && emitted_first && !coarse
}

pub(crate) fn is_dxgi_frame_active(
    accumulated_frames: u32,
    pointer_shape_bytes: u32,
    last_mouse_update_time: i64,
    prev_pos: Option<(i32, i32, bool)>,
    cur_pos: (i32, i32, bool),
) -> bool {
    if accumulated_frames > 0 || pointer_shape_bytes > 0 {
        return true;
    }
    last_mouse_update_time != 0 && prev_pos != Some(cur_pos)
}

unsafe fn draw_cursor_on_hdc(
    hdc: windows::Win32::Graphics::Gdi::HDC,
    origin_x: i32,
    origin_y: i32,
) {
    let mut ci = CURSORINFO {
        cbSize: std::mem::size_of::<CURSORINFO>() as u32,
        ..Default::default()
    };
    if GetCursorInfo(&mut ci).is_err()
        || (ci.flags.0 & CURSOR_SHOWING.0) == 0
        || ci.hCursor.is_invalid()
    {
        return;
    }
    let mut ii = ICONINFO::default();
    let (hot_x, hot_y) = if GetIconInfo(ci.hCursor.into(), &mut ii).is_ok() {
        if !ii.hbmMask.is_invalid() {
            let _ = DeleteObject(ii.hbmMask.into());
        }
        if !ii.hbmColor.is_invalid() {
            let _ = DeleteObject(ii.hbmColor.into());
        }
        (ii.xHotspot as i32, ii.yHotspot as i32)
    } else {
        (0, 0)
    };
    let draw_x = ci.ptScreenPos.x - origin_x - hot_x;
    let draw_y = ci.ptScreenPos.y - origin_y - hot_y;
    let _ = DrawIconEx(
        hdc,
        draw_x,
        draw_y,
        ci.hCursor.into(),
        0,
        0,
        0,
        None,
        DI_NORMAL,
    );
}

fn cursor_near_monitor(mon: &MonitorRecord, w: u32, h: u32) -> bool {
    let mut ci = CURSORINFO {
        cbSize: std::mem::size_of::<CURSORINFO>() as u32,
        ..Default::default()
    };
    if unsafe { GetCursorInfo(&mut ci) }.is_err() || (ci.flags.0 & CURSOR_SHOWING.0) == 0 {
        return false;
    }
    let rx = ci.ptScreenPos.x - mon.phys_x;
    let ry = ci.ptScreenPos.y - mon.phys_y;
    rx >= -64 && ry >= -64 && rx <= (w as i32 + 64) && ry <= (h as i32 + 64)
}

fn capture_monitor_gdi(mon: &MonitorRecord, show_cursor: bool) -> Result<(Vec<u8>, u32, u32), Error> {
    let w = mon.phys_w.max(1) as u32;
    let h = mon.phys_h.max(1) as u32;
    if desktop() == Desktop::Secure {
        if let Ok(bgra) = win_reach::picture(mon.phys_x, mon.phys_y, w as i32, h as i32) {
            return Ok((bgra, w, h));
        }
    }
    unsafe {
        let hdc_screen = GetDC(None);
        if hdc_screen.is_invalid() {
            return Err(Error::other(format!("GetDC failed: {:?}", GetLastError())));
        }
        let hdc_mem = CreateCompatibleDC(Some(hdc_screen));
        let hbmp = CreateCompatibleBitmap(hdc_screen, w as i32, h as i32);
        let old = SelectObject(hdc_mem, hbmp.into());

        let blt = BitBlt(
            hdc_mem,
            0,
            0,
            w as i32,
            h as i32,
            Some(hdc_screen),
            mon.phys_x,
            mon.phys_y,
            SRCCOPY | CAPTUREBLT,
        );
        if blt.is_ok() && show_cursor {
            draw_cursor_on_hdc(hdc_mem, mon.phys_x, mon.phys_y);
        }

        let mut bi = BITMAPINFO {
            bmiHeader: BITMAPINFOHEADER {
                biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: w as i32,
                biHeight: -(h as i32),
                biPlanes: 1,
                biBitCount: 32,
                biCompression: BI_RGB.0,
                ..Default::default()
            },
            ..Default::default()
        };
        let mut bgra = vec![0u8; (w as usize) * (h as usize) * 4];
        let lines = GetDIBits(
            hdc_mem,
            hbmp,
            0,
            h,
            Some(bgra.as_mut_ptr() as *mut c_void),
            &mut bi,
            DIB_RGB_COLORS,
        );
        SelectObject(hdc_mem, old);
        let _ = DeleteObject(hbmp.into());
        let _ = DeleteDC(hdc_mem);
        ReleaseDC(None, hdc_screen);

        if blt.is_err() || lines == 0 {
            return Err(Error::other("GDI monitor capture failed"));
        }
        for px in bgra.chunks_exact_mut(4) {
            px[3] = 255;
        }
        Ok((bgra, w, h))
    }
}

#[derive(Clone)]
struct GpuFrame {
    tex: ID3D11Texture2D,
    width: u32,
    height: u32,
    format: DXGI_FORMAT,
    color_space: DXGI_COLOR_SPACE_TYPE,
}

enum AcquireOutcome {
    Frame(GpuFrame),
    NoChange,
    TimedOut,
}

struct DxgiDuplicator {
    dev: ID3D11Device,
    ctx: ID3D11DeviceContext,
    dupl: IDXGIOutputDuplication,
    mon: MonitorRecord,
    source_is_hdr: bool,
    desktop_cache: Option<(ID3D11Texture2D, u32, u32, DXGI_FORMAT)>,
    cursor_surface: Option<(ID3D11Texture2D, u32, u32)>,
    last_pointer_pos: Option<(i32, i32, bool)>,
}

unsafe impl Send for DxgiDuplicator {}

impl DxgiDuplicator {
    /// Opens the picture of a display. `hdr` asks for its full brightness, if it
    /// has one and the card can pass it on.
    fn open(mon: &MonitorRecord, hdr: bool) -> Result<Self, Error> {
        unsafe {
            let factory: IDXGIFactory1 = CreateDXGIFactory1()
                .map_err(|e| Error::other(format!("CreateDXGIFactory1: {e}")))?;
            let mut adapter_idx = 0u32;
            while let Ok(adapter) = factory.EnumAdapters1(adapter_idx) {
                adapter_idx += 1;
                let mut out_idx = 0u32;
                while let Ok(output) = adapter.EnumOutputs(out_idx) {
                    out_idx += 1;
                    let Ok(desc) = output.GetDesc() else {
                        continue;
                    };
                    let end = desc
                        .DeviceName
                        .iter()
                        .position(|&c| c == 0)
                        .unwrap_or(desc.DeviceName.len());
                    let name = String::from_utf16_lossy(&desc.DeviceName[..end]);
                    let rc: RECT = desc.DesktopCoordinates;
                    let matches = name.eq_ignore_ascii_case(&mon.device_name)
                        || (rc.left == mon.phys_x
                            && rc.top == mon.phys_y
                            && (rc.right - rc.left) == mon.phys_w
                            && (rc.bottom - rc.top) == mon.phys_h);
                    if !matches {
                        continue;
                    }

                    let hdr_desktop = output
                        .cast::<IDXGIOutput6>()
                        .ok()
                        .and_then(|o6| o6.GetDesc1().ok())
                        .map(|d1| d1.ColorSpace == DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020)
                        .unwrap_or(false);

                    let Ok(dxgi_adapter) = adapter.cast::<IDXGIAdapter>() else {
                        continue;
                    };
                    let (dev, ctx) = Self::create_adapter_device(&dxgi_adapter)?;
                    enable_multithread_protection(&dev);

                    // Windows turns a desktop in any other format into one of these.
                    let to = select_vpp_output_format(false, hdr, hdr_desktop, true);
                    let mut formats = vec![DXGI_FORMAT_R16G16B16A16_FLOAT, DXGI_FORMAT_R10G10B10A2_UNORM];
                    formats.retain(|f| converts(&dev, (*f, input_color_space_for_format(*f, hdr_desktop)), to));
                    let source_is_hdr = hdr_desktop && !formats.is_empty();
                    formats.push(DXGI_FORMAT_B8G8R8A8_UNORM);

                    let dupl = if let Ok(out5) = output.cast::<IDXGIOutput5>() {
                        out5.DuplicateOutput1(&dev, 0, &formats).or_else(|_| {
                            let out1 = output.cast::<IDXGIOutput1>()?;
                            out1.DuplicateOutput(&dev)
                        })
                    } else {
                        let out1 = output
                            .cast::<IDXGIOutput1>()
                            .map_err(|e| Error::other(format!("IDXGIOutput1: {e}")))?;
                        out1.DuplicateOutput(&dev)
                    }
                    .map_err(|e| Error::other(format!("DuplicateOutput: {e}")))?;

                    return Ok(Self {
                        dev,
                        ctx,
                        dupl,
                        mon: mon.clone(),
                        source_is_hdr,
                        desktop_cache: None,
                        cursor_surface: None,
                        last_pointer_pos: None,
                    });
                }
            }
            Err(Error::other("DXGI output not found for monitor"))
        }
    }

    unsafe fn create_adapter_device(
        adapter: &IDXGIAdapter,
    ) -> Result<(ID3D11Device, ID3D11DeviceContext), Error> {
        let levels = [D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0];
        for flags in [
            D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT,
        ] {
            let mut dev: Option<ID3D11Device> = None;
            let mut ctx: Option<ID3D11DeviceContext> = None;
            if D3D11CreateDevice(
                adapter,
                D3D_DRIVER_TYPE_UNKNOWN,
                HMODULE::default(),
                flags,
                Some(&levels),
                D3D11_SDK_VERSION,
                Some(&mut dev),
                None,
                Some(&mut ctx),
            )
            .is_ok()
            {
                if let (Some(d), Some(c)) = (dev, ctx) {
                    return Ok((d, c));
                }
            }
        }
        Err(Error::other("D3D11CreateDevice on DXGI adapter failed"))
    }

    fn device_and_context(&self) -> (ID3D11Device, ID3D11DeviceContext) {
        (self.dev.clone(), self.ctx.clone())
    }

    fn source_is_hdr(&self) -> bool {
        self.source_is_hdr
    }

    fn update_desktop_cache(
        &mut self,
        src_tex: &ID3D11Texture2D,
        w: u32,
        h: u32,
        fmt: DXGI_FORMAT,
    ) -> Result<ID3D11Texture2D, Error> {
        unsafe {
            let need_new = match &self.desktop_cache {
                Some((_, cw, ch, cf)) => *cw != w || *ch != h || *cf != fmt,
                None => true,
            };
            if need_new {
                let desc = D3D11_TEXTURE2D_DESC {
                    Width: w,
                    Height: h,
                    MipLevels: 1,
                    ArraySize: 1,
                    Format: fmt,
                    SampleDesc: DXGI_SAMPLE_DESC {
                        Count: 1,
                        Quality: 0,
                    },
                    Usage: D3D11_USAGE_DEFAULT,
                    BindFlags: (D3D11_BIND_SHADER_RESOURCE.0 | D3D11_BIND_RENDER_TARGET.0) as u32,
                    CPUAccessFlags: 0,
                    MiscFlags: 0,
                };
                let mut tex: Option<ID3D11Texture2D> = None;
                self.dev
                    .CreateTexture2D(&desc, None, Some(&mut tex))
                    .map_err(|e| Error::other(format!("CreateTexture2D(cache): {e}")))?;
                let tex = tex.ok_or_else(|| Error::other("CreateTexture2D(cache) null"))?;
                self.desktop_cache = Some((tex, w, h, fmt));
            }
            let cache_tex = self.desktop_cache.as_ref().unwrap().0.clone();
            let dst_res: ID3D11Resource = cache_tex
                .cast()
                .map_err(|e| Error::other(format!("cache dst cast: {e}")))?;
            let src_res: ID3D11Resource = src_tex
                .cast()
                .map_err(|e| Error::other(format!("cache src cast: {e}")))?;
            self.ctx.CopyResource(&dst_res, &src_res);
            Ok(cache_tex)
        }
    }

    fn composite_cursor_if_needed(
        &mut self,
        base_tex: &ID3D11Texture2D,
        w: u32,
        h: u32,
        fmt: DXGI_FORMAT,
        show_cursor: bool,
    ) -> ID3D11Texture2D {
        if !show_cursor
            || fmt != DXGI_FORMAT_B8G8R8A8_UNORM
            || !cursor_near_monitor(&self.mon, w, h)
        {
            return base_tex.clone();
        }
        unsafe {
            let need_new = match &self.cursor_surface {
                Some((_, cw, ch)) => *cw != w || *ch != h,
                None => true,
            };
            if need_new {
                let desc = D3D11_TEXTURE2D_DESC {
                    Width: w,
                    Height: h,
                    MipLevels: 1,
                    ArraySize: 1,
                    Format: DXGI_FORMAT_B8G8R8A8_UNORM,
                    SampleDesc: DXGI_SAMPLE_DESC {
                        Count: 1,
                        Quality: 0,
                    },
                    Usage: D3D11_USAGE_DEFAULT,
                    BindFlags: (D3D11_BIND_RENDER_TARGET.0 | D3D11_BIND_SHADER_RESOURCE.0) as u32,
                    CPUAccessFlags: 0,
                    MiscFlags: D3D11_RESOURCE_MISC_GDI_COMPATIBLE.0 as u32,
                };
                let mut tex: Option<ID3D11Texture2D> = None;
                if self.dev.CreateTexture2D(&desc, None, Some(&mut tex)).is_err() {
                    return base_tex.clone();
                }
                let Some(tex) = tex else {
                    return base_tex.clone();
                };
                self.cursor_surface = Some((tex, w, h));
            }
            let Some((ref cursor_tex, _, _)) = self.cursor_surface else {
                return base_tex.clone();
            };
            let (Ok(dst_res), Ok(src_res)) = (
                cursor_tex.cast::<ID3D11Resource>(),
                base_tex.cast::<ID3D11Resource>(),
            ) else {
                return base_tex.clone();
            };
            self.ctx.CopyResource(&dst_res, &src_res);
            if let Ok(surf1) = cursor_tex.cast::<IDXGISurface1>() {
                if let Ok(hdc) = surf1.GetDC(false) {
                    draw_cursor_on_hdc(hdc, self.mon.phys_x, self.mon.phys_y);
                    let _ = surf1.ReleaseDC(None);
                    return cursor_tex.clone();
                }
            }
            base_tex.clone()
        }
    }

    fn cached_frame(&mut self, show_cursor: bool) -> Option<GpuFrame> {
        let (tex, w, h, fmt) = self.desktop_cache.as_ref()?.clone();
        let out_tex = self.composite_cursor_if_needed(&tex, w, h, fmt, show_cursor);
        Some(GpuFrame {
            tex: out_tex,
            width: w,
            height: h,
            format: fmt,
            color_space: input_color_space_for_format(fmt, self.source_is_hdr),
        })
    }

    fn acquire_frame(
        &mut self,
        timeout_ms: u32,
        show_cursor: bool,
    ) -> Result<AcquireOutcome, windows::core::HRESULT> {
        unsafe {
            let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
            let mut res: Option<IDXGIResource> = None;
            if let Err(e) = self.dupl.AcquireNextFrame(timeout_ms, &mut info, &mut res) {
                if e.code() == DXGI_ERROR_WAIT_TIMEOUT {
                    return Ok(AcquireOutcome::TimedOut);
                }
                return Err(e.code());
            }

            let cur_pos = (
                info.PointerPosition.Position.x,
                info.PointerPosition.Position.y,
                info.PointerPosition.Visible.as_bool(),
            );
            let active = is_dxgi_frame_active(
                info.AccumulatedFrames,
                info.PointerShapeBufferSize,
                info.LastMouseUpdateTime,
                self.last_pointer_pos,
                cur_pos,
            );
            if self.last_pointer_pos.is_none() || info.LastMouseUpdateTime != 0 {
                self.last_pointer_pos = Some(cur_pos);
            }

            let outcome = if !active && self.desktop_cache.is_some() {
                // Zero desktop updates and zero pointer changes -> 0% idle work.
                AcquireOutcome::NoChange
            } else if info.AccumulatedFrames == 0
                && self.desktop_cache.is_none()
                && info.LastPresentTime == 0
            {
                AcquireOutcome::TimedOut
            } else if let Some(res) = res {
                if let Ok(tex) = res.cast::<ID3D11Texture2D>() {
                    let mut desc = D3D11_TEXTURE2D_DESC::default();
                    tex.GetDesc(&mut desc);
                    if desc.Width > 0 && desc.Height > 0 {
                        if let Ok(cache_tex) =
                            self.update_desktop_cache(&tex, desc.Width, desc.Height, desc.Format)
                        {
                            let final_tex = self.composite_cursor_if_needed(
                                &cache_tex,
                                desc.Width,
                                desc.Height,
                                desc.Format,
                                show_cursor,
                            );
                            AcquireOutcome::Frame(GpuFrame {
                                tex: final_tex,
                                width: desc.Width,
                                height: desc.Height,
                                format: desc.Format,
                                color_space: input_color_space_for_format(
                                    desc.Format,
                                    self.source_is_hdr,
                                ),
                            })
                        } else {
                            AcquireOutcome::TimedOut
                        }
                    } else {
                        AcquireOutcome::TimedOut
                    }
                } else {
                    AcquireOutcome::TimedOut
                }
            } else if active {
                // Pointer-only update after initial desktop frame is cached in VRAM.
                match self.cached_frame(show_cursor) {
                    Some(frame) => AcquireOutcome::Frame(frame),
                    None => AcquireOutcome::TimedOut,
                }
            } else {
                AcquireOutcome::NoChange
            };

            let _ = self.dupl.ReleaseFrame();
            Ok(outcome)
        }
    }
}

pub fn start_capture_stream(
    service_closed: Arc<AtomicBool>,
    encoder_id: String,
    opts: CaptureOptions,
    limits: StreamLimits,
    registry: Arc<EncoderRegistry>,
) -> Stream<Result<Frame, Error>> {
    let kind = opts.target.kind.to_ascii_lowercase();
    if opts.mode == CaptureMode::CaptureSnapshot {
        return stream_of(std::iter::once(run_snapshot(&kind, &opts)));
    }

    let ctrl = registry.register(encoder_id.clone(), &limits);
    let stop_flag = Arc::new(AtomicBool::new(false));
    let start_time = Instant::now();
    let audio_pair: Option<(AudioCaptureHandle, Receiver<Frame>)> = if opts.capture_audio {
        let (tx, rx) = mpsc::sync_channel(8);
        Some((AudioCaptureHandle::start(Arc::clone(&stop_flag), tx, start_time), rx))
    } else {
        None
    };

    let (audio_handle, audio_rx) = match audio_pair {
        Some((h, r)) => (Some(h), Some(r)),
        None => (None, None),
    };

    let iter = LiveCaptureIter {
        service_closed,
        stop_flag,
        encoder_id,
        opts,
        registry,
        ctrl,
        start_time,
        audio_handle,
        audio_rx,
        monitor: None,
        window_hwnd: None,
        duplicator: None,
        dupl_failed: false,
        last_secure: None,
        encoder: None,
        last_gpu: None,
        last_bgra: Vec::new(),
        last_w: 0,
        last_h: 0,
        last_start: None,
        last_new: start_time,
        emitted_first: false,
        initialized: false,
        failed: false,
    };
    stream_of(iter)
}

fn run_snapshot(kind: &str, opts: &CaptureOptions) -> Result<Frame, Error> {
    let cap_start = Instant::now();
    let (bgra, w, h) = match kind {
        "display" => {
            let mon = find_monitor(opts.target.display_id)?;
            capture_monitor_gdi(&mon, opts.show_cursor)?
        }
        "window" => {
            if opts.target.window_id == 0 {
                return Err(Error::Module(WinhostError::TargetNotFound));
            }
            let hwnd = HWND(opts.target.window_id as usize as *mut c_void);
            unsafe {
                if !IsWindow(Some(hwnd)).as_bool() {
                    return Err(Error::Module(WinhostError::TargetNotFound));
                }
                let mut pid = 0u32;
                GetWindowThreadProcessId(hwnd, Some(&mut pid));
                check_not_own_server_window(pid)?;
            }
            capture_window_bgra(hwnd)?
        }
        _ => return Err(Error::Module(WinhostError::TargetNotFound)),
    };
    let capture_delay_us = cap_start.elapsed().as_micros() as i64;
    let enc_start = Instant::now();
    let jpeg = encode_bgra_to_jpeg(&bgra, w, h, w * 4)?;
    let encode_delay_us = enc_start.elapsed().as_micros() as i64;
    Ok(Frame {
        data: jpeg,
        codec: Codec::CodecJPEG,
        keyframe: true,
        width: w as i64,
        height: h as i64,
        pts_micros: 0,
        avcc: Vec::new(),
        capture_delay_us,
        encode_delay_us,
    })
}

/// Such a screen hardly moves, and its pictures are large.
const SECURE_INTERVAL: Duration = Duration::from_millis(100);

struct LiveCaptureIter {
    service_closed: Arc<AtomicBool>,
    stop_flag: Arc<AtomicBool>,
    encoder_id: String,
    opts: CaptureOptions,
    registry: Arc<EncoderRegistry>,
    ctrl: Arc<EncoderControl>,
    start_time: Instant,
    audio_handle: Option<AudioCaptureHandle>,
    audio_rx: Option<Receiver<Frame>>,
    monitor: Option<MonitorRecord>,
    window_hwnd: Option<HWND>,
    duplicator: Option<DxgiDuplicator>,
    dupl_failed: bool,
    /// When the helper last gave a picture of a screen that Kong cannot see.
    last_secure: Option<Instant>,
    encoder: Option<VideoEncoder>,
    last_gpu: Option<GpuFrame>,
    last_bgra: Vec<u8>,
    last_w: u32,
    last_h: u32,
    /// When the last picture was begun. Counted from its end, the time an encoder
    /// needs would come on top of every interval.
    last_start: Option<Instant>,
    /// When the screen last showed something new.
    last_new: Instant,
    emitted_first: bool,
    initialized: bool,
    failed: bool,
}

unsafe impl Send for LiveCaptureIter {}

impl Drop for LiveCaptureIter {
    fn drop(&mut self) {
        self.stop_flag.store(true, Ordering::Release);
        self.registry.unregister(&self.encoder_id);
        self.encoder = None;
        self.last_gpu = None;
        self.duplicator = None;
        if let Some(h) = self.audio_handle.take() {
            h.stop();
        }
    }
}

impl LiveCaptureIter {
    fn is_stopped(&self) -> bool {
        self.stop_flag.load(Ordering::Acquire) || self.service_closed.load(Ordering::Acquire)
    }

    fn init_target(&mut self) -> Result<(), Error> {
        self.initialized = true;
        match self.opts.target.kind.to_ascii_lowercase().as_str() {
            "display" => {
                let mon = find_monitor(self.opts.target.display_id)?;
                self.duplicator = DxgiDuplicator::open(&mon, self.opts.hdr).ok();
                if self.duplicator.is_none() {
                    self.dupl_failed = desktop() != Desktop::Secure;
                }
                self.monitor = Some(mon);
                Ok(())
            }
            "window" => {
                if self.opts.target.window_id == 0 {
                    return Err(Error::Module(WinhostError::TargetNotFound));
                }
                let hwnd = HWND(self.opts.target.window_id as usize as *mut c_void);
                unsafe {
                    if !IsWindow(Some(hwnd)).as_bool() {
                        return Err(Error::Module(WinhostError::TargetNotFound));
                    }
                    let mut pid = 0u32;
                    GetWindowThreadProcessId(hwnd, Some(&mut pid));
                    check_not_own_server_window(pid)?;
                }
                self.window_hwnd = Some(hwnd);
                Ok(())
            }
            _ => Err(Error::Module(WinhostError::TargetNotFound)),
        }
    }

    fn grab_next_frame(&mut self, timeout_ms: u32) -> Result<bool, Error> {
        if let Some(hwnd) = self.window_hwnd {
            let (bgra, w, h) = capture_window_bgra(hwnd)?;
            self.last_gpu = None;
            self.last_bgra = bgra;
            self.last_w = w;
            self.last_h = h;
            return Ok(true);
        }

        // The lock screen and the question about rights come from the helper,
        // which copies them pixel by pixel. The fast way is back after them.
        let secure = self.duplicator.is_none() && desktop() == Desktop::Secure;
        if secure && self.last_secure.is_some_and(|at| at.elapsed() < SECURE_INTERVAL) {
            return Ok(false);
        }
        self.last_secure = secure.then(Instant::now);

        if !secure && !self.dupl_failed && self.duplicator.is_none() {
            let refreshed = find_monitor(self.opts.target.display_id).ok();
            if let Some(m) = refreshed {
                self.monitor = Some(m);
            }
            if let Some(ref mon) = self.monitor {
                if let Ok(d) = DxgiDuplicator::open(mon, self.opts.hdr) {
                    self.duplicator = Some(d);
                    // Bind encoder cleanly to the newly opened D3D11 device.
                    self.encoder = None;
                    self.last_gpu = None;
                } else {
                    self.dupl_failed = true;
                }
            }
        }

        if let Some(ref mut dupl) = self.duplicator {
            match dupl.acquire_frame(timeout_ms, self.opts.show_cursor) {
                Ok(AcquireOutcome::Frame(gpu)) => {
                    self.last_w = gpu.width;
                    self.last_h = gpu.height;
                    self.last_gpu = Some(gpu);
                    self.last_bgra.clear();
                    return Ok(true);
                }
                Ok(AcquireOutcome::NoChange) => return Ok(false),
                Ok(AcquireOutcome::TimedOut) => {
                    if self.emitted_first || self.last_gpu.is_some() || !self.last_bgra.is_empty()
                    {
                        return Ok(false);
                    }
                    // Initial frame timeout: capture once via GDI so client gets an immediate IDR.
                    if let Some(ref mon) = self.monitor {
                        if let Ok((bgra, w, h)) = capture_monitor_gdi(mon, self.opts.show_cursor) {
                            self.last_bgra = bgra;
                            self.last_w = w;
                            self.last_h = h;
                            return Ok(true);
                        }
                    }
                    return Ok(false);
                }
                Err(hr) => {
                    self.duplicator = None;
                    self.last_gpu = None;
                    self.encoder = None;
                    if hr != DXGI_ERROR_ACCESS_LOST {
                        self.dupl_failed = true;
                    } else {
                        return Ok(false);
                    }
                }
            }
        }

        let Some(ref mon) = self.monitor else {
            return Err(Error::Module(WinhostError::TargetNotFound));
        };
        let (bgra, w, h) = capture_monitor_gdi(mon, self.opts.show_cursor)?;
        self.last_gpu = None;
        self.last_bgra = bgra;
        self.last_w = w;
        self.last_h = h;
        Ok(true)
    }

    fn has_cached_source(&self) -> bool {
        self.last_w > 0
            && self.last_h > 0
            && (self.last_gpu.is_some() || !self.last_bgra.is_empty())
    }
}

impl Iterator for LiveCaptureIter {
    type Item = Result<Frame, Error>;

    fn next(&mut self) -> Option<Self::Item> {
        if self.failed || self.is_stopped() {
            return None;
        }
        if let Some(ref rx) = self.audio_rx {
            if let Ok(af) = rx.try_recv() {
                return Some(Ok(af));
            }
        }
        if !self.initialized {
            if let Err(e) = self.init_target() {
                self.failed = true;
                return Some(Err(e));
            }
        }

        loop {
            if self.is_stopped() {
                return None;
            }
            if let Some(ref rx) = self.audio_rx {
                if let Ok(af) = rx.try_recv() {
                    return Some(Ok(af));
                }
            }

            // The screen goes on changing meanwhile, and the picture after a hold
            // shows its newest state.
            if let Some(rest) = self.ctrl.held() {
                std::thread::sleep(rest.min(Duration::from_millis(4)));
                continue;
            }

            let eff_fps = self.ctrl.effective_fps(self.opts.fps);
            let frame_interval = frame_interval_for_fps(eff_fps);
            if let Some(prev) = self.last_start {
                let elapsed = prev.elapsed();
                if elapsed < frame_interval {
                    let wait = (frame_interval - elapsed).min(Duration::from_millis(8));
                    std::thread::sleep(wait);
                    continue;
                }
            }

            let timeout_ms = frame_interval.as_millis().clamp(1, 50) as u32;
            let cap_start = Instant::now();
            let got_new = match self.grab_next_frame(timeout_ms) {
                Ok(v) => v,
                Err(e) => {
                    self.failed = true;
                    return Some(Err(e));
                }
            };
            let capture_delay_us = cap_start.elapsed().as_micros() as i64;

            let need_kf = self.ctrl.take_keyframe();
            if got_new {
                self.last_new = cap_start;
            }
            let still = self.last_new.elapsed();
            let coarse = self.encoder.as_ref().is_some_and(|enc| enc.needs_sharpening(still));
            if should_skip_idle_frame(got_new, need_kf, self.emitted_first, coarse) {
                continue;
            }
            if !self.has_cached_source() {
                if need_kf {
                    self.ctrl.request_keyframe();
                }
                continue;
            }
            if need_kf {
                self.ctrl.request_keyframe();
            }

            if self.opts.codec == Codec::CodecJPEG {
                let bgra = if !self.last_bgra.is_empty() {
                    self.last_bgra.clone()
                } else if let Some(ref mon) = self.monitor {
                    match capture_monitor_gdi(mon, self.opts.show_cursor) {
                        Ok((b, w, h)) => {
                            self.last_w = w;
                            self.last_h = h;
                            b
                        }
                        Err(e) => {
                            self.failed = true;
                            return Some(Err(e));
                        }
                    }
                } else {
                    continue;
                };
                let enc_start = Instant::now();
                let jpeg = match encode_bgra_to_jpeg(&bgra, self.last_w, self.last_h, self.last_w * 4)
                {
                    Ok(j) => j,
                    Err(e) => {
                        self.failed = true;
                        return Some(Err(e));
                    }
                };
                let encode_delay_us = enc_start.elapsed().as_micros() as i64;
                self.emitted_first = true;
                self.last_start = Some(cap_start);
                let pts = self.start_time.elapsed().as_micros() as i64;
                return Some(Ok(Frame {
                    data: jpeg,
                    codec: Codec::CodecJPEG,
                    keyframe: true,
                    width: self.last_w as i64,
                    height: self.last_h as i64,
                    pts_micros: pts,
                    avcc: Vec::new(),
                    capture_delay_us,
                    encode_delay_us,
                }));
            }

            let eff_scale = self.ctrl.effective_scale();
            let (enc_w, enc_h) = compute_scaled_size(
                self.last_w,
                self.last_h,
                self.opts.max_width,
                self.opts.max_height,
                eff_scale,
            );
            let need_recreate = match &self.encoder {
                Some(e) => e.width() != enc_w || e.height() != enc_h,
                None => true,
            };
            if need_recreate {
                let source_is_hdr = self
                    .duplicator
                    .as_ref()
                    .map(|d| d.source_is_hdr())
                    .unwrap_or(false);
                let shared_d3d = self.duplicator.as_ref().map(|d| d.device_and_context());
                let params = EncoderParams {
                    requested: self.opts.codec,
                    src_width: self.last_w,
                    src_height: self.last_h,
                    width: enc_w,
                    height: enc_h,
                    fps: eff_fps as u32,
                    preset: self.opts.preset.clone(),
                    chroma444: self.opts.chroma444,
                    hdr: self.opts.hdr,
                    source_is_hdr,
                };
                match VideoEncoder::new_with_device(params, &self.ctrl, shared_d3d) {
                    Ok(enc) => self.encoder = Some(enc),
                    Err(e) => {
                        self.failed = true;
                        return Some(Err(e));
                    }
                }
            }

            let pts = self.start_time.elapsed().as_micros() as i64;
            let enc_start = Instant::now();
            let enc_result = if let Some(ref mut enc) = self.encoder {
                if let Some(ref gpu) = self.last_gpu {
                    enc.encode_texture(
                        &gpu.tex,
                        gpu.width,
                        gpu.height,
                        gpu.format,
                        gpu.color_space,
                        pts,
                        &self.ctrl,
                    )
                } else {
                    enc.encode_bgra(
                        &self.last_bgra,
                        self.last_w,
                        self.last_h,
                        self.last_w * 4,
                        pts,
                        &self.ctrl,
                    )
                }
            } else {
                Ok(None)
            };
            let encode_delay_us = enc_start.elapsed().as_micros() as i64;

            match enc_result {
                Ok(Some(mut frame)) => {
                    frame.capture_delay_us = capture_delay_us;
                    frame.encode_delay_us = encode_delay_us;
                    self.ctrl.count_picture();
                    self.emitted_first = true;
                    self.last_start = Some(cap_start);
                    return Some(Ok(frame));
                }
                Ok(None) => {
                    self.last_start = Some(cap_start);
                    continue;
                }
                Err(e) => {
                    self.failed = true;
                    return Some(Err(e));
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn compute_scaled_size_even_alignment_and_bounds() {
        assert_eq!(compute_scaled_size(1920, 1080, 0, 0, 1.0), (1920, 1080));
        assert_eq!(compute_scaled_size(1920, 1080, 0, 0, 0.5), (960, 540));
        assert_eq!(compute_scaled_size(2560, 1440, 1280, 720, 1.0), (1280, 720));
        assert_eq!(compute_scaled_size(1919, 1079, 0, 0, 1.0), (1920, 1080));
        assert_eq!(compute_scaled_size(100, 100, 0, 0, 0.05), (26, 26));
    }

    #[test]
    fn pacing_math_clamps_fps() {
        assert_eq!(frame_interval_for_fps(0), Duration::from_secs(1));
        assert_eq!(frame_interval_for_fps(60), Duration::from_micros(16_666));
        assert_eq!(frame_interval_for_fps(120), Duration::from_micros(8_333));
        assert_eq!(frame_interval_for_fps(240), Duration::from_micros(6_944));
    }

    #[test]
    fn idle_skip_respects_first_frame_and_force_keyframe() {
        assert!(!should_skip_idle_frame(false, false, false, false));
        assert!(should_skip_idle_frame(false, false, true, false));
        assert!(!should_skip_idle_frame(false, true, true, false));
        assert!(!should_skip_idle_frame(true, false, true, false));
        assert!(!should_skip_idle_frame(false, false, true, true));
    }

    #[test]
    fn dxgi_idle_detection_distinguishes_updates_and_pointer_motion() {
        assert!(!is_dxgi_frame_active(
            0,
            0,
            0,
            Some((100, 200, true)),
            (100, 200, true)
        ));
        assert!(is_dxgi_frame_active(
            1,
            0,
            0,
            Some((100, 200, true)),
            (100, 200, true)
        ));
        assert!(is_dxgi_frame_active(
            0,
            128,
            0,
            Some((100, 200, true)),
            (100, 200, true)
        ));
        assert!(is_dxgi_frame_active(
            0,
            0,
            12345,
            Some((100, 200, true)),
            (101, 200, true)
        ));
        assert!(!is_dxgi_frame_active(
            0,
            0,
            12345,
            Some((100, 200, true)),
            (100, 200, true)
        ));
    }
}
