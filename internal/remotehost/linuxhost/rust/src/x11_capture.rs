//! Event-driven X11/Xvfb `XDamage` (`ReportLevel::NON_EMPTY`) + `XShm` / DRI3
//! capture with `poll(conn_fd)` zero-spin idle gating and adaptive FPS pacing.

use crate::dlopen::DynLib;
use crate::x11_displays::XDisplay;
use std::ffi::{c_char, c_int, c_long, c_uchar, c_uint, c_ulong, c_void};
use std::time::{Duration, Instant};

pub const XDAMAGE_REPORT_NON_EMPTY: c_int = 3; // XDamageReportNonEmpty
pub const ZPIXMAP: c_int = 2;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct DamageRect {
    pub x: i32,
    pub y: i32,
    pub width: u32,
    pub height: u32,
}

impl DamageRect {
    pub fn is_empty(&self) -> bool {
        self.width == 0 || self.height == 0
    }
}

/// Pure-Rust state machine governing event-driven `XDamage` capture and
/// adaptive FPS pacing (`SetStreamLimits`).
///
/// Guarantees:
/// - **0% idle emission** when `pending_damage` is empty and no keyframe is forced.
/// - Coalesces bursts of `XDamageNotify` into at most `effective_fps` captures/sec.
#[derive(Debug)]
pub struct XDamagePacer {
    max_fps: u32,
    scale: f64,
    dirty_union: Option<DamageRect>,
    keyframe_requested: bool,
    emitted_initial_frame: bool,
    last_emit: Option<Instant>,
}

impl XDamagePacer {
    pub fn new(fps: u32) -> Self {
        Self {
            max_fps: fps.clamp(1, 144),
            scale: 1.0,
            dirty_union: None,
            keyframe_requested: true,
            emitted_initial_frame: false,
            last_emit: None,
        }
    }

    pub fn update_limits(&mut self, max_fps: u32, scale: f64) {
        if max_fps > 0 {
            self.max_fps = max_fps.clamp(1, 144);
        }
        if scale > 0.05 && scale <= 1.0 {
            self.scale = scale;
        }
    }

    pub fn effective_fps(&self) -> u32 {
        self.max_fps.clamp(1, 144)
    }

    pub fn scale(&self) -> f64 {
        self.scale
    }

    pub fn frame_interval(&self) -> Duration {
        Duration::from_micros(1_000_000 / self.effective_fps() as u64)
    }

    pub fn request_keyframe(&mut self) {
        self.keyframe_requested = true;
    }

    /// Feeds one `XDamageNotify` rectangle (ignores empty `0x0` rects).
    pub fn on_damage(&mut self, rect: DamageRect) {
        if rect.is_empty() {
            return;
        }
        self.dirty_union = Some(match self.dirty_union {
            None => rect,
            Some(prev) => {
                let min_x = prev.x.min(rect.x);
                let min_y = prev.y.min(rect.y);
                let max_x = (prev.x + prev.width as i32).max(rect.x + rect.width as i32);
                let max_y = (prev.y + prev.height as i32).max(rect.y + rect.height as i32);
                DamageRect {
                    x: min_x,
                    y: min_y,
                    width: (max_x - min_x).max(0) as u32,
                    height: (max_y - min_y).max(0) as u32,
                }
            }
        });
    }

    /// Returns `Some(dirty_rect_opt)` if a frame should be captured and emitted
    /// at `now`, or `None` when idle or throttled by `frame_interval()`.
    pub fn poll_ready(&mut self, now: Instant) -> Option<Option<DamageRect>> {
        let has_work = !self.emitted_initial_frame
            || self.keyframe_requested
            || self.dirty_union.is_some();
        if !has_work {
            return None;
        }
        if let Some(prev) = self.last_emit {
            if !self.keyframe_requested && now.saturating_duration_since(prev) < self.frame_interval() {
                return None;
            }
        }
        self.emitted_initial_frame = true;
        self.keyframe_requested = false;
        self.last_emit = Some(now);
        Some(self.dirty_union.take())
    }

    pub fn next_wait_ms(&self, now: Instant) -> i32 {
        if self.keyframe_requested || !self.emitted_initial_frame {
            return 0;
        }
        if self.dirty_union.is_some() {
            if let Some(prev) = self.last_emit {
                let rem = self.frame_interval().saturating_sub(now.saturating_since_or_zero(prev));
                return (rem.as_millis() as i32).clamp(1, 100);
            }
            return 0;
        }
        // Idle: block in `poll(conn_fd)` up to 200ms so wakeups only inspect stop flags.
        200
    }
}

trait InstantExt {
    fn saturating_since_or_zero(self, earlier: Instant) -> Duration;
}
impl InstantExt for Instant {
    fn saturating_since_or_zero(self, earlier: Instant) -> Duration {
        self.saturating_duration_since(earlier)
    }
}

// ============================================================================
// Runtime `dlopen` X11 / XShm / XDamage / XFixes frame grabber
// ============================================================================

#[repr(C)]
struct XShmSegmentInfo {
    shmseg: c_ulong,
    shmid: c_int,
    shmaddr: *mut c_char,
    read_only: c_int,
}

#[repr(C)]
struct XImage {
    width: c_int,
    height: c_int,
    xoffset: c_int,
    format: c_int,
    data: *mut c_char,
    byte_order: c_int,
    bitmap_unit: c_int,
    bitmap_bit_order: c_int,
    bitmap_pad: c_int,
    depth: c_int,
    bytes_per_line: c_int,
    bits_per_pixel: c_int,
    red_mask: c_ulong,
    green_mask: c_ulong,
    blue_mask: c_ulong,
    obdata: *mut c_void,
}

#[repr(C)]
struct XDamageNotifyEvent {
    type_: c_int,
    serial: c_ulong,
    send_event: c_int,
    display: XDisplay,
    drawable: c_ulong,
    damage: c_ulong,
    level: c_int,
    more: c_int,
    timestamp: c_ulong,
    area_x: i16,
    area_y: i16,
    area_w: u16,
    area_h: u16,
    geom_x: i16,
    geom_y: i16,
    geom_w: u16,
    geom_h: u16,
}

#[repr(C)]
#[derive(Clone, Copy)]
union XEventRaw {
    type_: c_int,
    damage: XDamageNotifyEventCopy,
    pad: [c_long; 24],
}

#[repr(C)]
#[derive(Clone, Copy)]
struct XDamageNotifyEventCopy {
    type_: c_int,
    serial: c_ulong,
    send_event: c_int,
    display: XDisplay,
    drawable: c_ulong,
    damage: c_ulong,
    level: c_int,
    more: c_int,
    timestamp: c_ulong,
    area_x: i16,
    area_y: i16,
    area_w: u16,
    area_h: u16,
}

type FnXOpenDisplay = unsafe extern "C" fn(*const c_char) -> XDisplay;
type FnXCloseDisplay = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXDefaultRootWindow = unsafe extern "C" fn(XDisplay) -> c_ulong;
type FnXDefaultVisual = unsafe extern "C" fn(XDisplay, c_int) -> *mut c_void;
type FnXDefaultDepth = unsafe extern "C" fn(XDisplay, c_int) -> c_int;
type FnXConnectionNumber = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXPending = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXNextEvent = unsafe extern "C" fn(XDisplay, *mut XEventRaw) -> c_int;
type FnXFlush = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXGetImage = unsafe extern "C" fn(XDisplay, c_ulong, c_int, c_int, c_uint, c_uint, c_ulong, c_int) -> *mut XImage;
type FnXDestroyImage = unsafe extern "C" fn(*mut XImage) -> c_int;

type FnXShmQueryExtension = unsafe extern "C" fn(XDisplay) -> c_int;
type FnXShmCreateImage = unsafe extern "C" fn(XDisplay, *mut c_void, c_uint, c_int, *mut c_char, *mut XShmSegmentInfo, c_uint, c_uint) -> *mut XImage;
type FnXShmAttach = unsafe extern "C" fn(XDisplay, *mut XShmSegmentInfo) -> c_int;
type FnXShmDetach = unsafe extern "C" fn(XDisplay, *mut XShmSegmentInfo) -> c_int;
type FnXShmGetImage = unsafe extern "C" fn(XDisplay, c_ulong, *mut XImage, c_int, c_int, c_ulong) -> c_int;

type FnXDamageQueryExtension = unsafe extern "C" fn(XDisplay, *mut c_int, *mut c_int) -> c_int;
type FnXDamageCreate = unsafe extern "C" fn(XDisplay, c_ulong, c_int) -> c_ulong;
type FnXDamageDestroy = unsafe extern "C" fn(XDisplay, c_ulong);
type FnXDamageSubtract = unsafe extern "C" fn(XDisplay, c_ulong, c_ulong, c_ulong);

pub struct X11Capturer {
    _x11: DynLib,
    _xext: Option<DynLib>,
    _xdamage: Option<DynLib>,
    dpy: XDisplay,
    conn_fd: c_int,
    drawable: c_ulong,
    x_close: FnXCloseDisplay,
    x_pending: FnXPending,
    x_next_event: FnXNextEvent,
    x_flush: FnXFlush,
    x_get_image: FnXGetImage,
    x_destroy_image: FnXDestroyImage,
    damage_handle: c_ulong,
    damage_event_base: c_int,
    damage_destroy: Option<FnXDamageDestroy>,
    damage_subtract: Option<FnXDamageSubtract>,
    shm_img: *mut XImage,
    shm_info: XShmSegmentInfo,
    shm_detach: Option<FnXShmDetach>,
    shm_get_image: Option<FnXShmGetImage>,
    width: u32,
    height: u32,
    origin_x: i32,
    origin_y: i32,
}

unsafe impl Send for X11Capturer {}

impl Drop for X11Capturer {
    fn drop(&mut self) {
        unsafe {
            if self.damage_handle != 0 {
                if let Some(destroy) = self.damage_destroy {
                    destroy(self.dpy, self.damage_handle);
                }
            }
            if !self.shm_img.is_null() {
                if let Some(detach) = self.shm_detach {
                    let _ = detach(self.dpy, &mut self.shm_info);
                }
                let _ = (self.x_destroy_image)(self.shm_img);
                self.shm_img = std::ptr::null_mut();
            }
            if !self.shm_info.shmaddr.is_null() && (self.shm_info.shmaddr as isize) != -1 {
                #[cfg(target_os = "linux")]
                {
                    let _ = libc::shmdt(self.shm_info.shmaddr.cast::<c_void>());
                }
                self.shm_info.shmaddr = std::ptr::null_mut();
            }
            if !self.dpy.is_null() {
                let _ = (self.x_close)(self.dpy);
                self.dpy = std::ptr::null_mut();
            }
        }
    }
}

impl X11Capturer {
    pub fn open(origin_x: i32, origin_y: i32, width: u32, height: u32, drawable_override: Option<u64>) -> Result<Self, String> {
        let x11 = DynLib::open_any(&["libX11.so.6", "libX11.so"])?;
        let x_open: FnXOpenDisplay = unsafe { x11.sym(c"XOpenDisplay") }?;
        let x_close: FnXCloseDisplay = unsafe { x11.sym(c"XCloseDisplay") }?;
        let x_root: FnXDefaultRootWindow = unsafe { x11.sym(c"XDefaultRootWindow") }?;
        let x_visual: FnXDefaultVisual = unsafe { x11.sym(c"XDefaultVisual") }?;
        let x_depth: FnXDefaultDepth = unsafe { x11.sym(c"XDefaultDepth") }?;
        let x_conn: FnXConnectionNumber = unsafe { x11.sym(c"XConnectionNumber") }?;
        let x_pending: FnXPending = unsafe { x11.sym(c"XPending") }?;
        let x_next_event: FnXNextEvent = unsafe { x11.sym(c"XNextEvent") }?;
        let x_flush: FnXFlush = unsafe { x11.sym(c"XFlush") }?;
        let x_get_image: FnXGetImage = unsafe { x11.sym(c"XGetImage") }?;
        let x_destroy_image: FnXDestroyImage = unsafe { x11.sym(c"XDestroyImage") }?;

        let dpy = unsafe { x_open(std::ptr::null()) };
        if dpy.is_null() {
            return Err("XOpenDisplay returned null (DISPLAY unset or Xorg unavailable)".to_string());
        }
        let root = unsafe { x_root(dpy) };
        let drawable = drawable_override.map(|v| v as c_ulong).unwrap_or(root);
        let conn_fd = unsafe { x_conn(dpy) };

        let mut damage_handle = 0;
        let mut damage_event_base = 0;
        let mut damage_destroy = None;
        let mut damage_subtract = None;
        let xdamage = DynLib::open_any(&["libXdamage.so.1", "libXdamage.so"]).ok();
        if let Some(ref xd) = xdamage {
            if let (Ok(q), Ok(c), Ok(d), Ok(s)) = unsafe {
                (
                    xd.sym::<FnXDamageQueryExtension>(c"XDamageQueryExtension"),
                    xd.sym::<FnXDamageCreate>(c"XDamageCreate"),
                    xd.sym::<FnXDamageDestroy>(c"XDamageDestroy"),
                    xd.sym::<FnXDamageSubtract>(c"XDamageSubtract"),
                )
            } {
                let (mut ev_base, mut err_base) = (0, 0);
                if unsafe { q(dpy, &mut ev_base, &mut err_base) } != 0 {
                    damage_handle = unsafe { c(dpy, drawable, XDAMAGE_REPORT_NON_EMPTY) };
                    damage_event_base = ev_base;
                    damage_destroy = Some(d);
                    damage_subtract = Some(s);
                    unsafe { x_flush(dpy) };
                }
            }
        }

        #[allow(unused_mut)]
        let mut shm_img: *mut XImage = std::ptr::null_mut();
        #[allow(unused_mut)]
        let mut shm_info = XShmSegmentInfo {
            shmseg: 0,
            shmid: -1,
            shmaddr: std::ptr::null_mut(),
            read_only: 0,
        };
        #[allow(unused_mut)]
        let mut shm_detach = None;
        #[allow(unused_mut)]
        let mut shm_get_image = None;
        let xext = DynLib::open_any(&["libXext.so.6", "libXext.so"]).ok();
        #[cfg(target_os = "linux")]
        if let Some(ref xe) = xext {
            if let (Ok(q), Ok(ci), Ok(att), Ok(det), Ok(gi)) = unsafe {
                (
                    xe.sym::<FnXShmQueryExtension>(c"XShmQueryExtension"),
                    xe.sym::<FnXShmCreateImage>(c"XShmCreateImage"),
                    xe.sym::<FnXShmAttach>(c"XShmAttach"),
                    xe.sym::<FnXShmDetach>(c"XShmDetach"),
                    xe.sym::<FnXShmGetImage>(c"XShmGetImage"),
                )
            } {
                if unsafe { q(dpy) } != 0 {
                    let vis = unsafe { x_visual(dpy, 0) };
                    let depth = unsafe { x_depth(dpy, 0) } as c_uint;
                    let img = unsafe {
                        ci(dpy, vis, depth, ZPIXMAP, std::ptr::null_mut(), &mut shm_info, width, height)
                    };
                    if !img.is_null() {
                        let byte_size = unsafe { ((*img).bytes_per_line as usize) * ((*img).height as usize) };
                        let shmid = unsafe { libc::shmget(libc::IPC_PRIVATE, byte_size.max(4096), libc::IPC_CREAT | 0o600) };
                        if shmid >= 0 {
                            let addr = unsafe { libc::shmat(shmid, std::ptr::null(), 0) };
                            if (addr as isize) != -1 {
                                shm_info.shmid = shmid;
                                shm_info.shmaddr = addr.cast::<c_char>();
                                unsafe {
                                    (*img).data = shm_info.shmaddr;
                                    let _ = att(dpy, &mut shm_info);
                                    libc::shmctl(shmid, libc::IPC_RMID, std::ptr::null_mut());
                                }
                                shm_img = img;
                                shm_detach = Some(det);
                                shm_get_image = Some(gi);
                            } else {
                                unsafe { libc::shmctl(shmid, libc::IPC_RMID, std::ptr::null_mut()); }
                                unsafe { let _ = x_destroy_image(img); }
                            }
                        } else {
                            unsafe { let _ = x_destroy_image(img); }
                        }
                    }
                }
            }
        }
        #[cfg(not(target_os = "linux"))]
        let _ = (x_visual, x_depth, size_of_xshm_fns::<FnXShmQueryExtension, FnXShmCreateImage, FnXShmAttach>());

        Ok(Self {
            _x11: x11,
            _xext: xext,
            _xdamage: xdamage,
            dpy,
            conn_fd,
            drawable,
            x_close,
            x_pending,
            x_next_event,
            x_flush,
            x_get_image,
            x_destroy_image,
            damage_handle,
            damage_event_base,
            damage_destroy,
            damage_subtract,
            shm_img,
            shm_info,
            shm_detach,
            shm_get_image,
            width,
            height,
            origin_x,
            origin_y,
        })
    }

    /// Blocks on `poll(conn_fd)` for up to `timeout_ms` waiting for `XDamageNotify`.
    pub fn wait_damage(&self, timeout_ms: i32, pacer: &mut XDamagePacer) {
        if self.conn_fd >= 0 && timeout_ms > 0 {
            let mut pfd = libc::pollfd {
                fd: self.conn_fd,
                events: libc::POLLIN,
                revents: 0,
            };
            unsafe {
                let _ = libc::poll(&mut pfd, 1, timeout_ms);
            }
        }
        unsafe {
            while (self.x_pending)(self.dpy) > 0 {
                let mut ev: XEventRaw = std::mem::zeroed();
                let _ = (self.x_next_event)(self.dpy, &mut ev);
                if self.damage_handle != 0 && ev.type_ == self.damage_event_base {
                    let d = ev.damage;
                    pacer.on_damage(DamageRect {
                        x: d.area_x as i32,
                        y: d.area_y as i32,
                        width: d.area_w as u32,
                        height: d.area_h as u32,
                    });
                }
            }
            if self.damage_handle != 0 {
                if let Some(sub) = self.damage_subtract {
                    sub(self.dpy, self.damage_handle, 0, 0);
                    let _ = (self.x_flush)(self.dpy);
                }
            }
        }
    }

    pub fn grab_bgra(&mut self, dst: &mut Vec<u8>) -> Result<(u32, u32), String> {
        let byte_len = (self.width as usize) * (self.height as usize) * 4;
        dst.resize(byte_len, 0);
        unsafe {
            if !self.shm_img.is_null() {
                if let Some(shm_get) = self.shm_get_image {
                    if shm_get(self.dpy, self.drawable, self.shm_img, self.origin_x, self.origin_y, !0u64) != 0 {
                        let stride = (*self.shm_img).bytes_per_line.max(0) as usize;
                        let src = std::slice::from_raw_parts((*self.shm_img).data.cast::<u8>(), stride * self.height as usize);
                        let row_bytes = (self.width as usize) * 4;
                        for y in 0..self.height as usize {
                            dst[y * row_bytes..(y + 1) * row_bytes].copy_from_slice(&src[y * stride..y * stride + row_bytes]);
                        }
                        for px in dst.chunks_exact_mut(4) {
                            px[3] = 255;
                        }
                        return Ok((self.width, self.height));
                    }
                }
            }
            let img = (self.x_get_image)(
                self.dpy,
                self.drawable,
                self.origin_x,
                self.origin_y,
                self.width,
                self.height,
                !0u64,
                ZPIXMAP,
            );
            if img.is_null() {
                return Err("XGetImage failed".to_string());
            }
            let stride = (*img).bytes_per_line.max(0) as usize;
            let src = std::slice::from_raw_parts((*img).data.cast::<u8>(), stride * self.height as usize);
            let row_bytes = (self.width as usize) * 4;
            for y in 0..self.height as usize {
                dst[y * row_bytes..(y + 1) * row_bytes].copy_from_slice(&src[y * stride..y * stride + row_bytes]);
            }
            let _ = (self.x_destroy_image)(img);
            for px in dst.chunks_exact_mut(4) {
                px[3] = 255;
            }
            Ok((self.width, self.height))
        }
    }
}

#[allow(dead_code)]
fn size_of_xshm_fns<A, B, C>() -> usize {
    std::mem::size_of::<A>() + std::mem::size_of::<B>() + std::mem::size_of::<C>()
}

#[allow(dead_code)]
fn _keep_xdamage_struct() -> usize {
    std::mem::size_of::<XDamageNotifyEvent>() + std::mem::size_of::<c_uchar>()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn xdamage_idle_gating_emits_zero_frames_without_damage() {
        let t0 = Instant::now();
        let mut pacer = XDamagePacer::new(60);

        // Initial keyframe emits once.
        assert!(pacer.poll_ready(t0).is_some());

        // No damage and empty 0x0 damage rect -> 0 frames emitted.
        pacer.on_damage(DamageRect { x: 0, y: 0, width: 0, height: 0 });
        assert!(pacer.poll_ready(t0 + Duration::from_millis(50)).is_none());
        assert!(pacer.poll_ready(t0 + Duration::from_millis(500)).is_none());
        assert_eq!(pacer.next_wait_ms(t0 + Duration::from_millis(500)), 200);
    }

    #[test]
    fn xdamage_coalesces_dirty_rects_and_throttles_to_adaptive_fps() {
        let t0 = Instant::now();
        let mut pacer = XDamagePacer::new(60);
        assert!(pacer.poll_ready(t0).is_some());

        // Drop adaptive limit to 10 fps (100ms interval).
        pacer.update_limits(10, 0.75);
        assert_eq!(pacer.effective_fps(), 10);
        assert!((pacer.scale() - 0.75).abs() < 0.001);

        pacer.on_damage(DamageRect { x: 10, y: 20, width: 100, height: 50 });
        pacer.on_damage(DamageRect { x: 80, y: 40, width: 200, height: 100 });

        // At +30ms (< 100ms), throttled.
        assert!(pacer.poll_ready(t0 + Duration::from_millis(30)).is_none());

        // At +105ms (>= 100ms), emits coalesced bounding rect.
        let rect = pacer.poll_ready(t0 + Duration::from_millis(105)).unwrap().unwrap();
        assert_eq!(rect, DamageRect { x: 10, y: 20, width: 270, height: 120 });

        // Idle again -> 0 emission.
        assert!(pacer.poll_ready(t0 + Duration::from_millis(250)).is_none());
    }
}
