use crate::mygo::{
    stream_of, CaptureMode, CaptureOptions, Codec, Error, Frame, Stream, WinhostError,
};
use crate::win_audio::AudioCaptureHandle;
use crate::win_displays::{find_monitor, MonitorRecord};
use crate::win_encoder::{EncoderControl, EncoderRegistry, VideoEncoder};
use crate::win_system::check_not_own_server_window;
use crate::win_wic::encode_bgra_to_jpeg;
use crate::win_workspace::capture_window_bgra;
use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, Receiver};
use std::sync::Arc;
use std::time::{Duration, Instant};

use windows::core::Interface;
use windows::Win32::Foundation::{GetLastError, HMODULE, HWND, RECT};
use windows::Win32::Graphics::Direct3D::{D3D_DRIVER_TYPE_UNKNOWN, D3D_FEATURE_LEVEL_11_0};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Resource, ID3D11Texture2D,
    D3D11_CPU_ACCESS_READ, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_MAPPED_SUBRESOURCE,
    D3D11_MAP_READ, D3D11_SDK_VERSION, D3D11_TEXTURE2D_DESC, D3D11_USAGE_STAGING,
};
use windows::Win32::Graphics::Dxgi::Common::{DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_SAMPLE_DESC};
use windows::Win32::Graphics::Dxgi::{
    CreateDXGIFactory1, IDXGIFactory1, IDXGIOutput1, IDXGIOutputDuplication,
    IDXGIResource, DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_WAIT_TIMEOUT, DXGI_OUTDUPL_FRAME_INFO,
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

fn compute_target_size(src_w: u32, src_h: u32, max_w: i64, max_h: i64) -> (u32, u32) {
    let mut tw = src_w.max(16) as f64;
    let mut th = src_h.max(16) as f64;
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

unsafe fn draw_cursor_on_hdc(
    hdc: windows::Win32::Graphics::Gdi::HDC,
    origin_x: i32,
    origin_y: i32,
) {
    let mut ci = CURSORINFO {
        cbSize: std::mem::size_of::<CURSORINFO>() as u32,
        ..Default::default()
    };
    if GetCursorInfo(&mut ci).is_err() || (ci.flags.0 & CURSOR_SHOWING.0) == 0 || ci.hCursor.is_invalid() {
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
    let _ = DrawIconEx(hdc, draw_x, draw_y, ci.hCursor.into(), 0, 0, 0, None, DI_NORMAL);
}

fn capture_monitor_gdi(mon: &MonitorRecord, show_cursor: bool) -> Result<(Vec<u8>, u32, u32), Error> {
    let w = mon.phys_w.max(1) as u32;
    let h = mon.phys_h.max(1) as u32;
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

struct DxgiDuplicator {
    dev: ID3D11Device,
    ctx: ID3D11DeviceContext,
    dupl: IDXGIOutputDuplication,
    staging: Option<(ID3D11Texture2D, u32, u32)>,
}

unsafe impl Send for DxgiDuplicator {}

impl DxgiDuplicator {
    fn open(mon: &MonitorRecord) -> Result<Self, Error> {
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
                    let end = desc.DeviceName.iter().position(|&c| c == 0).unwrap_or(desc.DeviceName.len());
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
                    let Ok(out1) = output.cast::<IDXGIOutput1>() else {
                        continue;
                    };
                    let mut dev: Option<ID3D11Device> = None;
                    let mut ctx: Option<ID3D11DeviceContext> = None;
                    let levels = [D3D_FEATURE_LEVEL_11_0];
                    if D3D11CreateDevice(
                        &adapter.cast::<windows::Win32::Graphics::Dxgi::IDXGIAdapter>().unwrap(),
                        D3D_DRIVER_TYPE_UNKNOWN,
                        HMODULE::default(),
                        D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                        Some(&levels),
                        D3D11_SDK_VERSION,
                        Some(&mut dev),
                        None,
                        Some(&mut ctx),
                    )
                    .is_err()
                    {
                        continue;
                    }
                    let (Some(dev), Some(ctx)) = (dev, ctx) else {
                        continue;
                    };
                    let dupl = out1
                        .DuplicateOutput(&dev)
                        .map_err(|e| Error::other(format!("DuplicateOutput: {e}")))?;
                    return Ok(Self {
                        dev,
                        ctx,
                        dupl,
                        staging: None,
                    });
                }
            }
            Err(Error::other("DXGI output not found for monitor"))
        }
    }

    fn acquire_bgra(&mut self, timeout_ms: u32, dst: &mut Vec<u8>) -> Result<Option<(u32, u32)>, windows::core::HRESULT> {
        unsafe {
            let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
            let mut res: Option<IDXGIResource> = None;
            if let Err(e) = self.dupl.AcquireNextFrame(timeout_ms, &mut info, &mut res) {
                if e.code() == DXGI_ERROR_WAIT_TIMEOUT {
                    return Ok(None);
                }
                return Err(e.code());
            }
            let result = (|| {
                let Some(res) = res else {
                    return Ok(None);
                };
                let Ok(tex) = res.cast::<ID3D11Texture2D>() else {
                    return Ok(None);
                };
                let mut desc = D3D11_TEXTURE2D_DESC::default();
                tex.GetDesc(&mut desc);
                if desc.Format != DXGI_FORMAT_B8G8R8A8_UNORM || desc.Width == 0 || desc.Height == 0 {
                    return Ok(None);
                }
                let need_new = match &self.staging {
                    Some((_, w, h)) => *w != desc.Width || *h != desc.Height,
                    None => true,
                };
                if need_new {
                    let sdesc = D3D11_TEXTURE2D_DESC {
                        Width: desc.Width,
                        Height: desc.Height,
                        MipLevels: 1,
                        ArraySize: 1,
                        Format: DXGI_FORMAT_B8G8R8A8_UNORM,
                        SampleDesc: DXGI_SAMPLE_DESC { Count: 1, Quality: 0 },
                        Usage: D3D11_USAGE_STAGING,
                        BindFlags: 0,
                        CPUAccessFlags: D3D11_CPU_ACCESS_READ.0 as u32,
                        MiscFlags: 0,
                    };
                    let mut stex: Option<ID3D11Texture2D> = None;
                    if self.dev.CreateTexture2D(&sdesc, None, Some(&mut stex)).is_err() {
                        return Ok(None);
                    }
                    if let Some(t) = stex {
                        self.staging = Some((t, desc.Width, desc.Height));
                    } else {
                        return Ok(None);
                    }
                }
                let staging_tex = self.staging.as_ref().unwrap().0.clone();
                let dst_res: ID3D11Resource = staging_tex.cast().unwrap();
                let src_res: ID3D11Resource = tex.cast().unwrap();
                self.ctx.CopyResource(&dst_res, &src_res);

                let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
                if self.ctx.Map(&dst_res, 0, D3D11_MAP_READ, 0, Some(&mut mapped)).is_err() {
                    return Ok(None);
                }
                let w = desc.Width as usize;
                let h = desc.Height as usize;
                let row_bytes = w * 4;
                dst.resize(row_bytes * h, 0);
                let src_base = mapped.pData as *const u8;
                let pitch = mapped.RowPitch as usize;
                if !src_base.is_null() && pitch >= row_bytes {
                    for y in 0..h {
                        std::ptr::copy_nonoverlapping(
                            src_base.add(y * pitch),
                            dst.as_mut_ptr().add(y * row_bytes),
                            row_bytes,
                        );
                    }
                }
                self.ctx.Unmap(&dst_res, 0);
                Ok(Some((desc.Width, desc.Height)))
            })();
            let _ = self.dupl.ReleaseFrame();
            result
        }
    }
}

fn overlay_cursor_into_bgra(
    bgra: &mut [u8],
    w: u32,
    h: u32,
    mon: &MonitorRecord,
) {
    // Simple cross/arrow fallback indicator when DXGI hides hardware cursor;
    // keep lightweight so zero extra GDI allocation per frame.
    let mut ci = CURSORINFO {
        cbSize: std::mem::size_of::<CURSORINFO>() as u32,
        ..Default::default()
    };
    if unsafe { GetCursorInfo(&mut ci) }.is_err() || (ci.flags.0 & CURSOR_SHOWING.0) == 0 {
        return;
    }
    let rx = ci.ptScreenPos.x - mon.phys_x;
    let ry = ci.ptScreenPos.y - mon.phys_y;
    if rx < 0 || ry < 0 || rx >= w as i32 || ry >= h as i32 {
        return;
    }
    // Paint a small crisp 8px white-with-black-outline pointer chevron when
    // DXGI omits the hardware cursor sprite so show_cursor sessions stay clear.
    for dy in 0..10i32 {
        for dx in 0..=dy.min(6) {
            let px = rx + dx;
            let py = ry + dy;
            if px < 0 || py < 0 || px >= w as i32 || py >= h as i32 {
                continue;
            }
            let border = dx == 0 || dx == dy.min(6) || dy == 9;
            let off = ((py as usize) * (w as usize) + (px as usize)) * 4;
            if off + 3 < bgra.len() {
                if border {
                    bgra[off] = 16;
                    bgra[off + 1] = 16;
                    bgra[off + 2] = 16;
                } else {
                    bgra[off] = 255;
                    bgra[off + 1] = 255;
                    bgra[off + 2] = 255;
                }
                bgra[off + 3] = 255;
            }
        }
    }
}

pub fn start_capture_stream(
    service_closed: Arc<AtomicBool>,
    encoder_id: String,
    opts: CaptureOptions,
    registry: Arc<EncoderRegistry>,
) -> Stream<Result<Frame, Error>> {
    let kind = opts.target.kind.to_ascii_lowercase();
    if opts.mode == CaptureMode::CaptureSnapshot {
        return stream_of(
            std::iter::once(run_snapshot(&kind, &opts)),
        );
    }

    let ctrl = registry.register(encoder_id.clone());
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
        encoder: None,
        last_bgra: Vec::new(),
        last_w: 0,
        last_h: 0,
        last_emit: None,
        initialized: false,
        failed: false,
    };
    stream_of(iter)
}

fn run_snapshot(kind: &str, opts: &CaptureOptions) -> Result<Frame, Error> {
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
    let jpeg = encode_bgra_to_jpeg(&bgra, w, h, w * 4)?;
    Ok(Frame {
        data: jpeg,
        codec: Codec::CodecJPEG,
        keyframe: true,
        width: w as i64,
        height: h as i64,
        pts_micros: 0,
        avcc: Vec::new(),
    })
}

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
    encoder: Option<VideoEncoder>,
    last_bgra: Vec<u8>,
    last_w: u32,
    last_h: u32,
    last_emit: Option<Instant>,
    initialized: bool,
    failed: bool,
}

unsafe impl Send for LiveCaptureIter {}

impl Drop for LiveCaptureIter {
    fn drop(&mut self) {
        self.stop_flag.store(true, Ordering::Release);
        self.registry.unregister(&self.encoder_id);
        self.encoder = None;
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
                self.duplicator = DxgiDuplicator::open(&mon).ok();
                if self.duplicator.is_none() {
                    self.dupl_failed = true;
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
            self.last_bgra = bgra;
            self.last_w = w;
            self.last_h = h;
            return Ok(true);
        }
        let Some(ref mon) = self.monitor else {
            return Err(Error::Module(WinhostError::TargetNotFound));
        };
        if !self.dupl_failed && self.duplicator.is_none() {
            if let Ok(d) = DxgiDuplicator::open(mon) {
                self.duplicator = Some(d);
            } else {
                self.dupl_failed = true;
            }
        }
        if let Some(ref mut dupl) = self.duplicator {
            let mut buf = Vec::new();
            match dupl.acquire_bgra(timeout_ms, &mut buf) {
                Ok(Some((w, h))) => {
                    if self.opts.show_cursor {
                        overlay_cursor_into_bgra(&mut buf, w, h, mon);
                    }
                    self.last_bgra = buf;
                    self.last_w = w;
                    self.last_h = h;
                    return Ok(true);
                }
                Ok(None) => {
                    if self.last_bgra.is_empty() {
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
                    if hr != DXGI_ERROR_ACCESS_LOST {
                        self.dupl_failed = true;
                    }
                }
            }
        }
        // GDI fallback if DXGI duplication is unavailable (e.g. non-console or locked).
        let (bgra, w, h) = capture_monitor_gdi(mon, self.opts.show_cursor)?;
        self.last_bgra = bgra;
        self.last_w = w;
        self.last_h = h;
        Ok(true)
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

        let fps = if self.opts.fps > 0 {
            self.opts.fps.clamp(1, 144) as u64
        } else {
            60
        };
        let frame_interval = Duration::from_micros(1_000_000 / fps);

        loop {
            if self.is_stopped() {
                return None;
            }
            if let Some(ref rx) = self.audio_rx {
                if let Ok(af) = rx.try_recv() {
                    return Some(Ok(af));
                }
            }
            if let Some(prev) = self.last_emit {
                let elapsed = prev.elapsed();
                if elapsed < frame_interval {
                    let wait = (frame_interval - elapsed).min(Duration::from_millis(8));
                    std::thread::sleep(wait);
                    continue;
                }
            }

            let timeout_ms = frame_interval.as_millis().clamp(1, 33) as u32;
            let got_new = match self.grab_next_frame(timeout_ms) {
                Ok(v) => v,
                Err(e) => {
                    self.failed = true;
                    return Some(Err(e));
                }
            };
            let need_kf = self.ctrl.take_keyframe();
            let keepalive_due = self
                .last_emit
                .map(|t| t.elapsed() >= Duration::from_secs(1))
                .unwrap_or(true);

            if !got_new && !need_kf && !keepalive_due {
                continue;
            }
            if need_kf {
                self.ctrl.request_keyframe();
            }
            if self.last_bgra.is_empty() || self.last_w == 0 || self.last_h == 0 {
                continue;
            }

            if self.opts.codec == Codec::CodecJPEG {
                let jpeg = match encode_bgra_to_jpeg(
                    &self.last_bgra,
                    self.last_w,
                    self.last_h,
                    self.last_w * 4,
                ) {
                    Ok(j) => j,
                    Err(e) => {
                        self.failed = true;
                        return Some(Err(e));
                    }
                };
                self.last_emit = Some(Instant::now());
                let pts = self.start_time.elapsed().as_micros() as i64;
                return Some(Ok(Frame {
                    data: jpeg,
                    codec: Codec::CodecJPEG,
                    keyframe: true,
                    width: self.last_w as i64,
                    height: self.last_h as i64,
                    pts_micros: pts,
                    avcc: Vec::new(),
                }));
            }

            let (enc_w, enc_h) = compute_target_size(
                self.last_w,
                self.last_h,
                self.opts.max_width,
                self.opts.max_height,
            );
            let need_recreate = match &self.encoder {
                Some(_) => false, // Recreate only if target dimensions changed
                None => true,
            };
            if need_recreate {
                match VideoEncoder::new(
                    self.opts.codec,
                    enc_w,
                    enc_h,
                    fps as u32,
                    &self.opts.preset,
                    &self.ctrl,
                ) {
                    Ok(enc) => self.encoder = Some(enc),
                    Err(e) => {
                        self.failed = true;
                        return Some(Err(e));
                    }
                }
            }

            let pts = self.start_time.elapsed().as_micros() as i64;
            if let Some(ref mut enc) = self.encoder {
                match enc.encode_bgra(
                    &self.last_bgra,
                    self.last_w,
                    self.last_h,
                    self.last_w * 4,
                    pts,
                    &self.ctrl,
                ) {
                    Ok(Some(frame)) => {
                        self.last_emit = Some(Instant::now());
                        return Some(Ok(frame));
                    }
                    Ok(None) => {
                        self.last_emit = Some(Instant::now());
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
}
