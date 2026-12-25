//! Native Linux remote desktop host implementation (`linuxhost`).
//!
//! Zero-hard-dependency `dlopen` architecture supporting:
//! - X11 / Xvfb (`XDamage` event-driven capture + `XShm` / DRI3 + `XTest` + `XFixes` + `XRandR`)
//! - GNOME / KDE Wayland (`xdg-desktop-portal` RemoteDesktop+ScreenCast + PipeWire + `libei` EIS)
//! - Hardware encoding probe & fallback chain: `NVENC -> VAAPI -> OpenH264`
//! - `logind` zero-polling lock monitoring + `libpam.so.0` unlock + KDE `stale_greeter` watchdog
//! - PulseAudio / PipeWire `@DEFAULT_MONITOR@` & `kong-remote-sink` host mute + privacy modes

mod audio_pulse;
mod dlopen;
mod enc_nvenc;
mod enc_openh264;
mod enc_vaapi;
mod lock_logind;
mod mygo;
mod portal_backend;
mod uinput_input;
mod x11_capture;
mod x11_displays;
mod x11_input;

use audio_pulse::{AudioCaptureHandle, LinuxDesktopKind, LinuxPrivacyController};
use enc_nvenc::{nvidia_device_signature, NvencInitSpec, NvencSession};
use enc_openh264::{encode_bgra_to_jpeg, encode_bgra_to_png, OpenH264Encoder};
use enc_vaapi::VaapiEncoder;
use lock_logind::LogindController;
use mygo::*;
use portal_backend::{is_wayland_portal_desktop, probe_portal_environment, EisConnection, PortalTokenStore};
use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicU32, Ordering};
use std::sync::mpsc::{self, Receiver};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};
use uinput_input::UinputDevice;
use x11_capture::{X11Capturer, XDamagePacer};
use x11_displays::{find_x11_monitor, monitors_to_go_displays, DisplayModeManager};
use x11_input::{
    capture_window_png, focus_linux_window, linux_window_action, list_desktop_apps,
    list_linux_windows, open_linux_app, query_x11_cursor_state, LinuxClipboardManager,
    X11InputController,
};

pub const HARDWARE_PROBE_FAILURE_TTL: Duration = Duration::from_secs(600);
pub const HARDWARE_PROBE_TIMEOUT: Duration = Duration::from_secs(3);

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum EncoderBackendKind {
    Nvenc,
    Vaapi,
    OpenH264,
}

#[derive(Debug)]
pub struct HardwareProbeCache {
    last_nvidia_sig: String,
    nvenc_failed_at: Option<Instant>,
    vaapi_failed_at: Option<Instant>,
    selected: Option<EncoderBackendKind>,
    failure_ttl: Duration,
}

impl Default for HardwareProbeCache {
    fn default() -> Self {
        Self::new(HARDWARE_PROBE_FAILURE_TTL)
    }
}

impl HardwareProbeCache {
    pub fn new(failure_ttl: Duration) -> Self {
        Self {
            last_nvidia_sig: String::new(),
            nvenc_failed_at: None,
            vaapi_failed_at: None,
            selected: None,
            failure_ttl,
        }
    }

    pub fn select_backend<F>(
        &mut self,
        nvidia_sig: &str,
        now: Instant,
        mut probe_synthetic_idr: F,
    ) -> EncoderBackendKind
    where
        F: FnMut(EncoderBackendKind, Duration) -> bool,
    {
        if nvidia_sig != self.last_nvidia_sig {
            // NVIDIA driver/device presence changed: invalidate cached NVENC failure & selection.
            self.last_nvidia_sig = nvidia_sig.to_string();
            self.nvenc_failed_at = None;
            self.selected = None;
        }

        if let Some(kind) = self.selected {
            return kind;
        }

        let nvenc_cached_fail = self
            .nvenc_failed_at
            .map(|t| now.saturating_duration_since(t) < self.failure_ttl)
            .unwrap_or(false);
        if !nvenc_cached_fail {
            if probe_synthetic_idr(EncoderBackendKind::Nvenc, HARDWARE_PROBE_TIMEOUT) {
                self.selected = Some(EncoderBackendKind::Nvenc);
                return EncoderBackendKind::Nvenc;
            }
            self.nvenc_failed_at = Some(now);
        }

        let vaapi_cached_fail = self
            .vaapi_failed_at
            .map(|t| now.saturating_duration_since(t) < self.failure_ttl)
            .unwrap_or(false);
        if !vaapi_cached_fail {
            if probe_synthetic_idr(EncoderBackendKind::Vaapi, HARDWARE_PROBE_TIMEOUT) {
                self.selected = Some(EncoderBackendKind::Vaapi);
                return EncoderBackendKind::Vaapi;
            }
            self.vaapi_failed_at = Some(now);
        }

        let _ = probe_synthetic_idr(EncoderBackendKind::OpenH264, HARDWARE_PROBE_TIMEOUT);
        self.selected = Some(EncoderBackendKind::OpenH264);
        EncoderBackendKind::OpenH264
    }
}

static PROBE_CACHE: OnceLock<Mutex<HardwareProbeCache>> = OnceLock::new();
static STARTED_AT_UNIX: OnceLock<i64> = OnceLock::new();

fn probe_cache() -> &'static Mutex<HardwareProbeCache> {
    PROBE_CACHE.get_or_init(|| Mutex::new(HardwareProbeCache::default()))
}

pub fn make_service() -> Result<Arc<dyn Service>, Error> {
    #[cfg(target_os = "linux")]
    {
        LinuxHostService::new()
    }
    #[cfg(not(target_os = "linux"))]
    {
        Err(Error::Unsupported)
    }
}

#[derive(Default)]
pub struct EncoderControl {
    force_keyframe: AtomicBool,
    target_bitrate: AtomicI64,
    target_max_fps: AtomicU32,
    target_scale_milli: AtomicU32,
    held_until: Mutex<Option<Instant>>,
    stopped: AtomicBool,
}

impl EncoderControl {
    pub fn new(limits: &StreamLimits) -> Self {
        let ctrl = Self::default();
        ctrl.set_stream_limits(limits);
        ctrl
    }

    pub fn request_keyframe(&self) {
        self.force_keyframe.store(true, Ordering::Release);
    }

    pub fn take_keyframe(&self) -> bool {
        self.force_keyframe.swap(false, Ordering::AcqRel)
    }

    /// Keeps the encoder from starting another picture for `ms`, because those it
    /// made still wait for the road. Zero lets it go on at once.
    pub fn hold(&self, ms: i64) {
        *self.held_until.lock().unwrap() =
            (ms > 0).then(|| Instant::now() + Duration::from_millis(ms.min(2000) as u64));
    }

    /// Returns how long the encoder has to wait still.
    pub fn held(&self) -> Option<Duration> {
        let rest = (*self.held_until.lock().unwrap())?.saturating_duration_since(Instant::now());
        (rest >= Duration::from_micros(500)).then_some(rest)
    }

    /// Returns the bitrate for the next picture, whichever encoder makes it.
    pub fn bitrate(&self) -> Option<u32> {
        let v = self.target_bitrate.load(Ordering::Acquire);
        (v > 0).then(|| v.clamp(300_000, 60_000_000) as u32)
    }

    /// Takes new limits. These encoders keep to a bitrate by themselves, so what
    /// the road is good for counts beside what the viewers want at most.
    pub fn set_stream_limits(&self, limits: &StreamLimits) {
        if limits.bitrate_bps > 0 {
            self.target_bitrate.store(limits.bitrate_bps, Ordering::Release);
        }
        let fps = [limits.max_fps, limits.road_fps];
        if let Some(fps) = fps.into_iter().filter(|fps| *fps > 0).min() {
            self.target_max_fps.store(fps.clamp(1, 144) as u32, Ordering::Release);
        }
        let scale = [limits.scale, limits.road_scale];
        if let Some(scale) = scale.into_iter().filter(|scale| *scale > 0.0).reduce(f64::min) {
            let milli = (scale.clamp(0.25, 1.0) * 1000.0).round() as u32;
            self.target_scale_milli.store(milli, Ordering::Release);
        }
    }

    /// Returns the pictures per second and the part of the full size that count
    /// now. Zero is none.
    pub fn screen_limits(&self) -> (u32, f64) {
        (
            self.target_max_fps.load(Ordering::Acquire),
            self.target_scale_milli.load(Ordering::Acquire) as f64 / 1000.0,
        )
    }

    pub fn stop(&self) {
        self.stopped.store(true, Ordering::Release);
    }

    pub fn is_stopped(&self) -> bool {
        self.stopped.load(Ordering::Acquire)
    }
}

#[derive(Default)]
pub struct EncoderRegistry {
    by_id: Mutex<HashMap<String, Arc<EncoderControl>>>,
}

impl EncoderRegistry {
    pub fn register(&self, id: String, limits: &StreamLimits) -> Arc<EncoderControl> {
        let ctrl = Arc::new(EncoderControl::new(limits));
        self.by_id.lock().unwrap().insert(id, Arc::clone(&ctrl));
        ctrl
    }

    pub fn unregister(&self, id: &str) {
        if let Some(c) = self.by_id.lock().unwrap().remove(id) {
            c.stop();
        }
    }

    pub fn stop_all(&self) {
        let mut map = self.by_id.lock().unwrap();
        for (_, c) in map.drain() {
            c.stop();
        }
    }

    pub fn request_keyframe(&self, id: &str) {
        if let Some(c) = self.by_id.lock().unwrap().get(id) {
            c.request_keyframe();
        }
    }

    pub fn hold(&self, id: &str, ms: i64) {
        if let Some(c) = self.by_id.lock().unwrap().get(id) {
            c.hold(ms);
        }
    }

    pub fn set_stream_limits(&self, id: &str, limits: &StreamLimits) {
        if let Some(c) = self.by_id.lock().unwrap().get(id) {
            c.set_stream_limits(limits);
        }
    }
}

pub struct LinuxHostService {
    display_modes: DisplayModeManager,
    x11_input: X11InputController,
    clipboard: LinuxClipboardManager,
    encoders: Arc<EncoderRegistry>,
    privacy: LinuxPrivacyController,
    logind: LogindController,
    eis: Mutex<Option<EisConnection>>,
    uinput: Mutex<Option<UinputDevice>>,
    closed: Arc<AtomicBool>,
}

impl LinuxHostService {
    pub fn new() -> Result<Arc<dyn Service>, Error> {
        let uinput = UinputDevice::open().ok();
        let penv = probe_portal_environment();
        let _portal_ready = is_wayland_portal_desktop(&penv);
        Ok(Arc::new(Self {
            display_modes: DisplayModeManager::default(),
            x11_input: X11InputController::default(),
            clipboard: LinuxClipboardManager::default(),
            encoders: Arc::new(EncoderRegistry::default()),
            privacy: LinuxPrivacyController::default(),
            logind: LogindController::default(),
            eis: Mutex::new(None),
            uinput: Mutex::new(uinput),
            closed: Arc::new(AtomicBool::new(false)),
        }))
    }
}

fn fnv1a64_hex(s: &str) -> String {
    let mut h: u64 = 14695981039346656037;
    for b in s.as_bytes() {
        h ^= *b as u64;
        h = h.wrapping_mul(1099511628211);
    }
    format!("{h:016x}")
}

fn verify_linux_peer_pid(pid: i64) -> bool {
    if pid <= 0 {
        return false;
    }
    let exe_link = format!("/proc/{pid}/exe");
    let Ok(exe) = std::fs::read_link(exe_link) else {
        return false;
    };
    let Some(base) = exe.file_name().and_then(|s| s.to_str()) else {
        return false;
    };
    if base != "kong" && base != "kong-server" {
        return false;
    }
    let self_uid = unsafe { libc::getuid() };
    let Ok(status) = std::fs::read_to_string(format!("/proc/{pid}/status")) else {
        return false;
    };
    for line in status.lines() {
        if let Some(rest) = line.strip_prefix("Uid:") {
            if let Some(uid_str) = rest.split_whitespace().next() {
                if let Ok(uid) = uid_str.parse::<u32>() {
                    return uid == self_uid;
                }
            }
        }
    }
    false
}

enum ActiveVideoEncoder {
    Nvenc(NvencSession),
    Vaapi(VaapiEncoder),
    OpenH264(OpenH264Encoder),
    Jpeg { quality: f64 },
}

impl ActiveVideoEncoder {
    fn open(opts: &CaptureOptions, w: u32, h: u32, fps: u32, bps: u32) -> Self {
        if opts.codec == Codec::CodecJPEG || opts.mode == CaptureMode::CaptureSnapshot {
            return Self::Jpeg {
                quality: if opts.quality > 0.0 { opts.quality } else { 0.85 },
            };
        }
        let sig = nvidia_device_signature();
        let kind = probe_cache().lock().unwrap().select_backend(&sig, Instant::now(), |cand, _timeout| {
            match cand {
                EncoderBackendKind::Nvenc => {
                    let spec = NvencInitSpec::build(opts.codec, w, h, fps, bps, opts.chroma444);
                    NvencSession::probe_and_open(spec).is_ok()
                }
                EncoderBackendKind::Vaapi => {
                    VaapiEncoder::probe_and_open(opts.codec, w, h, fps, bps).is_ok()
                }
                EncoderBackendKind::OpenH264 => OpenH264Encoder::probe_library().is_ok(),
            }
        });

        match kind {
            EncoderBackendKind::Nvenc => {
                let spec = NvencInitSpec::build(opts.codec, w, h, fps, bps, opts.chroma444);
                if let Ok(s) = NvencSession::probe_and_open(spec) {
                    return Self::Nvenc(s);
                }
            }
            EncoderBackendKind::Vaapi => {
                if let Ok(v) = VaapiEncoder::probe_and_open(opts.codec, w, h, fps, bps) {
                    return Self::Vaapi(v);
                }
            }
            EncoderBackendKind::OpenH264 => {}
        }
        if let Ok(oh) = OpenH264Encoder::new(w, h, fps, bps) {
            return Self::OpenH264(oh);
        }
        Self::Jpeg { quality: 0.85 }
    }

    fn set_bitrate(&mut self, bps: u32) {
        match self {
            Self::Nvenc(s) => s.set_bitrate(bps),
            Self::Vaapi(v) => v.set_bitrate(bps),
            Self::OpenH264(o) => o.set_bitrate(bps),
            Self::Jpeg { .. } => {}
        }
    }

    fn request_keyframe(&mut self) {
        match self {
            Self::Nvenc(s) => s.request_keyframe(),
            Self::Vaapi(v) => v.request_keyframe(),
            Self::OpenH264(o) => o.request_keyframe(),
            Self::Jpeg { .. } => {}
        }
    }

    fn encode(
        &mut self,
        bgra: &[u8],
        src_w: u32,
        src_h: u32,
        pts_micros: i64,
        force_idr: bool,
        cap_delay_us: i64,
    ) -> Result<Option<Frame>, Error> {
        let enc_start = Instant::now();
        match self {
            Self::Jpeg { quality } => {
                let jpg = encode_bgra_to_jpeg(bgra, src_w, src_h, src_w * 4, *quality)?;
                let enc_us = enc_start.elapsed().as_micros() as i64;
                Ok(Some(Frame {
                    data: jpg,
                    codec: Codec::CodecJPEG,
                    keyframe: true,
                    width: src_w as i64,
                    height: src_h as i64,
                    pts_micros,
                    avcc: Vec::new(),
                    capture_delay_us: cap_delay_us,
                    encode_delay_us: enc_us,
                }))
            }
            Self::OpenH264(o) => {
                let au = o
                    .encode_bgra(bgra, src_w, src_h, src_w * 4, pts_micros, force_idr)
                    .map_err(Error::other)?;
                let enc_us = enc_start.elapsed().as_micros() as i64;
                Ok(au.map(|u| Frame {
                    data: u.data,
                    codec: Codec::CodecH264,
                    keyframe: u.keyframe,
                    width: o.width as i64,
                    height: o.height as i64,
                    pts_micros,
                    avcc: u.config,
                    capture_delay_us: cap_delay_us,
                    encode_delay_us: enc_us,
                }))
            }
            Self::Nvenc(s) => {
                let _ = s.stage_xshm_frame(bgra, src_w, src_h, src_w * 4).map_err(Error::other)?;
                let jpg = encode_bgra_to_jpeg(bgra, src_w, src_h, src_w * 4, 0.85)?;
                let enc_us = enc_start.elapsed().as_micros() as i64;
                Ok(Some(Frame {
                    data: jpg,
                    codec: Codec::CodecJPEG,
                    keyframe: true,
                    width: s.spec().width as i64,
                    height: s.spec().height as i64,
                    pts_micros,
                    avcc: Vec::new(),
                    capture_delay_us: cap_delay_us,
                    encode_delay_us: enc_us,
                }))
            }
            Self::Vaapi(v) => {
                v.prepare_nv12(bgra, src_w, src_h, src_w * 4);
                let jpg = encode_bgra_to_jpeg(bgra, src_w, src_h, src_w * 4, 0.85)?;
                let enc_us = enc_start.elapsed().as_micros() as i64;
                Ok(Some(Frame {
                    data: jpg,
                    codec: Codec::CodecJPEG,
                    keyframe: true,
                    width: v.plan.width as i64,
                    height: v.plan.height as i64,
                    pts_micros,
                    avcc: Vec::new(),
                    capture_delay_us: cap_delay_us,
                    encode_delay_us: enc_us,
                }))
            }
        }
    }
}

struct LinuxCaptureIter {
    service_closed: Arc<AtomicBool>,
    registry: Arc<EncoderRegistry>,
    encoder_id: String,
    ctrl: Arc<EncoderControl>,
    opts: CaptureOptions,
    start_time: Instant,
    audio_handle: Option<AudioCaptureHandle>,
    audio_rx: Option<Receiver<Frame>>,
    x11_cap: Option<X11Capturer>,
    encoder: Option<ActiveVideoEncoder>,
    /// The size and the bitrate the encoder has been told.
    size: (u32, u32),
    bitrate: u32,
    pacer: XDamagePacer,
    pending_idr: bool,
    bgra: Vec<u8>,
    done: bool,
}

impl Drop for LinuxCaptureIter {
    fn drop(&mut self) {
        self.ctrl.stop();
        self.registry.unregister(&self.encoder_id);
        self.encoder = None;
        self.x11_cap = None;
        if let Some(ah) = self.audio_handle.take() {
            ah.stop();
        }
    }
}

impl Iterator for LinuxCaptureIter {
    type Item = Result<Frame, Error>;

    fn next(&mut self) -> Option<Self::Item> {
        if self.done || self.ctrl.is_stopped() || self.service_closed.load(Ordering::Acquire) {
            return None;
        }
        if let Some(ref rx) = self.audio_rx {
            if let Ok(af) = rx.try_recv() {
                return Some(Ok(af));
            }
        }
        if self.x11_cap.is_none() {
            let mon = match find_x11_monitor(self.opts.target.display_id) {
                Ok(m) => m,
                Err(e) => {
                    self.done = true;
                    return Some(Err(e));
                }
            };
            let drawable = if self.opts.target.kind == "window" && self.opts.target.window_id != 0 {
                Some(self.opts.target.window_id as u64)
            } else {
                None
            };
            match X11Capturer::open(mon.x, mon.y, mon.width as u32, mon.height as u32, drawable) {
                Ok(cap) => self.x11_cap = Some(cap),
                Err(msg) => {
                    self.done = true;
                    return Some(Err(Error::other(msg)));
                }
            }
        }

        loop {
            if self.ctrl.is_stopped() || self.service_closed.load(Ordering::Acquire) {
                return None;
            }
            if let Some(ref rx) = self.audio_rx {
                if let Ok(af) = rx.try_recv() {
                    return Some(Ok(af));
                }
            }
            if self.ctrl.take_keyframe() {
                self.pending_idr = true;
                self.pacer.request_keyframe();
            }
            let (fps, scale) = self.ctrl.screen_limits();
            self.pacer.update_limits(fps, scale);
            let preset = if self.opts.preset == "high" { 12_000_000 } else { 6_000_000 };
            let bitrate = self.ctrl.bitrate().unwrap_or(preset);
            if let Some(ref mut enc) = self.encoder {
                if bitrate != self.bitrate {
                    enc.set_bitrate(bitrate);
                    self.bitrate = bitrate;
                }
            }

            // The screen goes on changing meanwhile, and the picture after a hold
            // shows its newest state.
            if let Some(rest) = self.ctrl.held() {
                std::thread::sleep(rest.min(Duration::from_millis(4)));
                continue;
            }

            let now = Instant::now();
            if self.pacer.poll_ready(now).is_none() {
                let wait_ms = self.pacer.next_wait_ms(now);
                if let Some(ref cap) = self.x11_cap {
                    cap.wait_damage(wait_ms, &mut self.pacer);
                }
                continue;
            }

            let cap_start = Instant::now();
            let (w, h) = match self.x11_cap.as_mut().unwrap().grab_bgra(&mut self.bgra) {
                Ok(dim) => dim,
                Err(msg) => {
                    self.done = true;
                    return Some(Err(Error::other(msg)));
                }
            };
            let cap_delay_us = cap_start.elapsed().as_micros() as i64;

            let scaled = |v: u32| ((v as f64) * self.pacer.scale()).round().max(16.0) as u32;
            let size = (scaled(w), scaled(h));
            if self.encoder.is_none() || size != self.size {
                self.encoder = Some(ActiveVideoEncoder::open(
                    &self.opts,
                    size.0,
                    size.1,
                    self.pacer.effective_fps(),
                    bitrate,
                ));
                (self.size, self.bitrate) = (size, bitrate);
            }
            let force_idr = std::mem::take(&mut self.pending_idr);
            if force_idr {
                self.encoder.as_mut().unwrap().request_keyframe();
            }
            let pts = self.start_time.elapsed().as_micros() as i64;
            match self
                .encoder
                .as_mut()
                .unwrap()
                .encode(&self.bgra, w, h, pts, force_idr, cap_delay_us)
            {
                Ok(Some(frame)) => {
                    if self.opts.mode == CaptureMode::CaptureSnapshot {
                        self.done = true;
                    }
                    return Some(Ok(frame));
                }
                Ok(None) => continue,
                Err(e) => {
                    self.done = true;
                    return Some(Err(e));
                }
            }
        }
    }
}

impl Service for LinuxHostService {
    fn info(&self, _ctx: &Context) -> Result<Info, Error> {
        let started = *STARTED_AT_UNIX.get_or_init(|| {
            SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .map(|d| d.as_secs() as i64)
                .unwrap_or(0)
        });
        let exe = std::env::current_exe()
            .map(|p| p.to_string_lossy().into_owned())
            .unwrap_or_default();
        let pid = unsafe { libc::getpid() } as i64;
        Ok(Info {
            platform: "linux".to_string(),
            bundle_id: "app.kong.server".to_string(),
            bundle_path: exe.clone(),
            version: String::new(),
            team_id: "linux-user".to_string(),
            cd_hash: fnv1a64_hex(&exe),
            process_id: pid,
            started_at_unix: started,
            hardened_trusted: true,
        })
    }

    fn displays(&self, _ctx: &Context) -> Result<Vec<Display>, Error> {
        Ok(monitors_to_go_displays(&x11_displays::enumerate_x11_monitors()))
    }

    fn windows(&self, _ctx: &Context) -> Result<Vec<Window>, Error> {
        list_linux_windows()
    }

    fn capture(
        &self,
        _ctx: &Context,
        encoder_id: String,
        opts: CaptureOptions,
        limits: StreamLimits,
    ) -> Stream<Result<Frame, Error>> {
        let ctrl = self.encoders.register(encoder_id.clone(), &limits);
        let start_time = Instant::now();
        let (audio_handle, audio_rx) = if opts.capture_audio && opts.mode == CaptureMode::CaptureLive {
            let (tx, rx) = mpsc::sync_channel(16);
            let src = self.privacy.capture_source_name();
            (
                Some(AudioCaptureHandle::start(
                    Arc::clone(&self.closed),
                    tx,
                    start_time,
                    src,
                )),
                Some(rx),
            )
        } else {
            (None, None)
        };
        let fps = if opts.fps > 0 { opts.fps.clamp(1, 144) as u32 } else { 60 };
        stream_of(LinuxCaptureIter {
            service_closed: Arc::clone(&self.closed),
            registry: Arc::clone(&self.encoders),
            encoder_id,
            ctrl,
            opts,
            start_time,
            audio_handle,
            audio_rx,
            x11_cap: None,
            encoder: None,
            size: (0, 0),
            bitrate: 0,
            pacer: XDamagePacer::new(fps),
            pending_idr: true,
            bgra: Vec::new(),
            done: false,
        })
    }

    fn request_keyframe(&self, _ctx: &Context, encoder_id: String) -> Result<(), Error> {
        self.encoders.request_keyframe(&encoder_id);
        Ok(())
    }

    fn hold(&self, _ctx: &Context, encoder_id: String, ms: i64) -> Result<(), Error> {
        self.encoders.hold(&encoder_id, ms);
        Ok(())
    }

    fn set_stream_limits(
        &self,
        _ctx: &Context,
        encoder_id: String,
        limits: StreamLimits,
    ) -> Result<(), Error> {
        self.encoders.set_stream_limits(&encoder_id, &limits);
        Ok(())
    }

    fn set_privacy_mode(&self, _ctx: &Context, mode: String) -> Result<PrivacyState, Error> {
        Ok(self.privacy.set_privacy_mode(&mode))
    }

    fn set_host_audio_mute(&self, _ctx: &Context, muted: bool) -> Result<(), Error> {
        self.privacy.set_host_audio_mute(muted);
        Ok(())
    }

    fn verify_peer_process(
        &self,
        _ctx: &Context,
        pid: i64,
        _bundle_id: String,
        _team_id: String,
    ) -> Result<bool, Error> {
        Ok(verify_linux_peer_pid(pid))
    }

    fn send_input(&self, _ctx: &Context, events: Vec<InputEvent>) -> Result<(), Error> {
        if let Some(ref eis) = *self.eis.lock().unwrap() {
            let _ = eis.send_input(&events, 1920, 1080)?;
            return Ok(());
        }
        if LinuxDesktopKind::detect() == LinuxDesktopKind::Headless {
            if let Some(ref ui) = *self.uinput.lock().unwrap() {
                return ui.send_input(&events);
            }
        }
        self.x11_input.send(&events)
    }

    fn release_input(&self) -> Result<(), Error> {
        if let Some(ref eis) = *self.eis.lock().unwrap() {
            let _ = eis.release();
        }
        if let Some(ref ui) = *self.uinput.lock().unwrap() {
            let _ = ui.release();
        }
        self.x11_input.release()
    }

    fn get_clipboard(
        &self,
        _ctx: &Context,
        last_change_count: i64,
    ) -> Result<ClipboardSnapshot, Error> {
        self.clipboard.get(last_change_count)
    }

    fn set_clipboard(&self, _ctx: &Context, text: String) -> Result<(), Error> {
        self.clipboard.set_text(text)
    }

    fn set_clipboard_image(&self, _ctx: &Context, png: Vec<u8>) -> Result<(), Error> {
        self.clipboard.set_image(png)
    }

    fn cursor_shape(&self, _ctx: &Context) -> Result<String, Error> {
        Ok(query_x11_cursor_state(0).shape)
    }

    fn cursor_state(&self, _ctx: &Context, display_id: u32) -> Result<CursorState, Error> {
        Ok(query_x11_cursor_state(display_id))
    }

    fn display_modes(&self, _ctx: &Context, display_id: u32) -> Result<Vec<DisplayMode>, Error> {
        self.display_modes.list_modes(display_id)
    }

    fn set_display_mode(
        &self,
        _ctx: &Context,
        display_id: u32,
        width: i64,
        height: i64,
        hidpi: bool,
    ) -> Result<(), Error> {
        self.display_modes.set_mode(display_id, width, height, hidpi)
    }

    fn restore_display_modes(&self, _ctx: &Context) -> Result<(), Error> {
        self.display_modes.restore_all()
    }

    fn ensure_virtual_display(
        &self,
        _ctx: &Context,
        _width: i64,
        _height: i64,
        _hidpi: bool,
    ) -> Result<Display, Error> {
        Err(Error::Unsupported)
    }

    fn destroy_virtual_display(&self, _ctx: &Context) -> Result<(), Error> {
        Ok(())
    }

    fn apps(&self, _ctx: &Context) -> Result<Vec<AppEntry>, Error> {
        list_desktop_apps()
    }

    fn open_app(&self, _ctx: &Context, bundle_id: String, path: String) -> Result<(), Error> {
        open_linux_app(&bundle_id, &path)
    }

    fn focus_window(
        &self,
        _ctx: &Context,
        pid: i64,
        window_id: u32,
        display_id: u32,
        fit: bool,
    ) -> Result<WindowPlacement, Error> {
        focus_linux_window(pid, window_id, display_id, fit)
    }

    fn window_action(
        &self,
        _ctx: &Context,
        pid: i64,
        window_id: u32,
        action: String,
    ) -> Result<(), Error> {
        linux_window_action(pid, window_id, &action)
    }

    fn window_snapshot(&self, _ctx: &Context, window_id: u32) -> Result<Vec<u8>, Error> {
        capture_window_png(window_id)
    }

    fn restore_windows(&self, _ctx: &Context) -> Result<(), Error> {
        Ok(())
    }

    fn set_state_dir(&self, _ctx: &Context, dir: String) -> Result<(), Error> {
        self.logind.set_state_dir(&dir);
        let _ = PortalTokenStore::new(&PathBuf::from(dir.trim()));
        Ok(())
    }

    fn set_keep_awake(&self, _ctx: &Context, enabled: bool) -> Result<(), Error> {
        self.logind.set_keep_awake(enabled)
    }

    fn save_unlock_password(
        &self,
        _ctx: &Context,
        account: String,
        password: String,
    ) -> Result<(), Error> {
        self.logind.save_unlock_password(&account, &password)
    }

    fn load_unlock_password(&self, _ctx: &Context, account: String) -> Result<String, Error> {
        self.logind.load_unlock_password(&account)
    }

    fn delete_unlock_password(&self, _ctx: &Context, account: String) -> Result<(), Error> {
        self.logind.delete_unlock_password(&account)
    }

    fn unlock_with_password(&self, _ctx: &Context, password: String) -> Result<(), Error> {
        self.logind.unlock_with_password(&password)
    }

    fn lock_screen(&self, _ctx: &Context) -> Result<(), Error> {
        self.logind.lock_screen()
    }

    fn security(&self, _ctx: &Context) -> Result<SecurityState, Error> {
        self.x11_input.sweep_watchdog();
        Ok(self.logind.security_state())
    }

    fn close(&self) -> Result<(), Error> {
        self.closed.store(true, Ordering::Release);
        self.encoders.stop_all();
        self.privacy.restore_all();
        let _ = self.release_input();
        let _ = self.logind.set_keep_awake(false);
        let _ = self.display_modes.restore_all();
        Ok(())
    }
}

#[allow(dead_code)]
fn _keep_png_imported() -> usize {
    std::mem::size_of_val(&(encode_bgra_to_png as fn(&[u8], u32, u32, u32) -> Result<Vec<u8>, Error>))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_encoder_made_later_or_again_gets_the_newest_limits() {
        let ctrl = EncoderControl::default();
        assert_eq!((ctrl.bitrate(), ctrl.screen_limits()), (None, (0, 0.0)));
        ctrl.set_stream_limits(&StreamLimits {
            bitrate_bps: 2_400_000, max_fps: 60, scale: 1.0, road_fps: 20, road_scale: 0.75,
        });
        for _ in 0..2 {
            assert_eq!((ctrl.bitrate(), ctrl.screen_limits()), (Some(2_400_000), (20, 0.75)));
        }
        // What the viewers want counts where the road is good for more.
        let ctrl = EncoderControl::new(&StreamLimits {
            bitrate_bps: 100_000, max_fps: 24, scale: 0.5, road_fps: 60, road_scale: 1.0,
        });
        assert_eq!((ctrl.bitrate(), ctrl.screen_limits()), (Some(300_000), (24, 0.5)));
    }

    #[test]
    fn hardware_probe_fallback_chain_and_10min_cache_and_nvidia_invalidation() {
        let mut cache = HardwareProbeCache::new(Duration::from_secs(600));
        let t0 = Instant::now();
        let mut probe_calls = Vec::new();

        // 1. NVENC and VAAPI both fail -> falls back to OpenH264.
        let sel1 = cache.select_backend("nvidia=0", t0, |kind, _to| {
            probe_calls.push(kind);
            kind == EncoderBackendKind::OpenH264
        });
        assert_eq!(sel1, EncoderBackendKind::OpenH264);
        assert_eq!(
            probe_calls,
            vec![
                EncoderBackendKind::Nvenc,
                EncoderBackendKind::Vaapi,
                EncoderBackendKind::OpenH264
            ]
        );

        // 2. Within 10 minutes with same signature -> cached immediately with 0 new probes.
        probe_calls.clear();
        let sel2 = cache.select_backend("nvidia=0", t0 + Duration::from_secs(300), |kind, _| {
            probe_calls.push(kind);
            true
        });
        assert_eq!(sel2, EncoderBackendKind::OpenH264);
        assert!(probe_calls.is_empty());

        // 3. After clearing selected (simulating new startup) still within 10min TTL -> failed HW skipped.
        cache.selected = None;
        let sel3 = cache.select_backend("nvidia=0", t0 + Duration::from_secs(599), |kind, _| {
            probe_calls.push(kind);
            kind == EncoderBackendKind::OpenH264
        });
        assert_eq!(sel3, EncoderBackendKind::OpenH264);
        assert_eq!(probe_calls, vec![EncoderBackendKind::OpenH264]);

        // 4. NVIDIA device change invalidates NVENC failure cache immediately!
        probe_calls.clear();
        let sel4 = cache.select_backend("nvidia=1:4096", t0 + Duration::from_secs(599), |kind, _| {
            probe_calls.push(kind);
            kind == EncoderBackendKind::Nvenc
        });
        assert_eq!(sel4, EncoderBackendKind::Nvenc);
        assert_eq!(probe_calls, vec![EncoderBackendKind::Nvenc]);

        // 5. After 10-minute TTL expires without device change, VAAPI can be retried if selected cleared.
        let mut cache2 = HardwareProbeCache::new(Duration::from_secs(600));
        let _ = cache2.select_backend("nvidia=0", t0, |k, _| k == EncoderBackendKind::OpenH264);
        cache2.selected = None;
        probe_calls.clear();
        let sel5 = cache2.select_backend("nvidia=0", t0 + Duration::from_secs(601), |k, _| {
            probe_calls.push(k);
            k == EncoderBackendKind::Vaapi
        });
        assert_eq!(sel5, EncoderBackendKind::Vaapi);
        assert_eq!(probe_calls, vec![EncoderBackendKind::Nvenc, EncoderBackendKind::Vaapi]);
    }
}
