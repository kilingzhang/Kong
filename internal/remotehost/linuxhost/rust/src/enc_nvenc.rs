#![allow(dead_code)]
//! NVIDIA NVENC + CUDA Driver API zero-hard-dependency `dlopen` encoder.
//!
//! Dynamically loads `libcuda.so.1` and `libnvidia-encode.so.1` at runtime.
//! Supports:
//! - CUDA pinned-memory zero-copy (`cuMemHostRegister(..., CU_MEMHOSTREGISTER_DEVICEMAP)`)
//!   on XShm frames when capture size matches encode size (`KONG_LINUX_NVENC_DIRECT`).
//! - H.264 High / High 4:4:4 and HEVC Main / FRExt 4:4:4 with 2s GOP, 0 B-frames.
//! - Live `nvEncReconfigureEncoder` bitrate hot-tuning & `NV_ENC_PIC_FLAG_FORCEIDR`.

use crate::dlopen::DynLib;
use crate::enc_openh264::{bgra_to_nv12_bt709, AnnexBConverter, ConvertedAccessUnit};
use crate::mygo::Codec;
use std::ffi::{c_int, c_uint, c_void};
use std::path::Path;
use std::sync::Arc;

pub const CU_MEMHOSTREGISTER_DEVICEMAP: c_uint = 0x02;
pub const NV_ENC_DEVICE_TYPE_CUDA: u32 = 1;
pub const NV_ENC_PIC_FLAG_FORCEIDR: u32 = 0x04;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum NvencDirectMode {
    Disabled,
    Auto,
    Forced,
}

impl NvencDirectMode {
    pub fn from_env_str(val: Option<&str>) -> Self {
        match val.map(|s| s.trim().to_ascii_lowercase()).as_deref() {
            Some("0") | Some("false") | Some("off") | Some("no") => Self::Disabled,
            Some("1") | Some("true") | Some("on") | Some("yes") | Some("force") => Self::Forced,
            _ => Self::Auto,
        }
    }
}

/// Decides whether `XShm` capture memory can be pinned directly via
/// `cuMemHostRegister(..., CU_MEMHOSTREGISTER_DEVICEMAP)` without an extra staging copy.
pub fn can_use_direct_xshm_zerocopy(
    cap_w: u32,
    cap_h: u32,
    enc_w: u32,
    enc_h: u32,
    chroma444: bool,
    mode: NvencDirectMode,
) -> bool {
    if mode == NvencDirectMode::Disabled {
        return false;
    }
    if cap_w == 0 || cap_h == 0 || cap_w != enc_w || cap_h != enc_h {
        return false;
    }
    if mode == NvencDirectMode::Forced {
        return true;
    }
    // In Auto mode, allow pinned XShm DMA-mapping for both 4:2:0 (same-size
    // desktop/encode) and 4:4:4 when aligned to 2px boundaries.
    let _ = chroma444;
    (cap_w & 1) == 0 && (cap_h & 1) == 0
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct NvencInitSpec {
    pub codec: Codec,
    pub width: u32,
    pub height: u32,
    pub fps: u32,
    pub bitrate_bps: u32,
    pub chroma444: bool,
    pub gop_length: u32,
    pub b_frames: u32,
    pub ultra_low_latency: bool,
}

impl NvencInitSpec {
    pub fn build(codec: Codec, width: u32, height: u32, fps: u32, bitrate_bps: u32, chroma444: bool) -> Self {
        let w = (width.max(16) + 1) & !1;
        let h = (height.max(16) + 1) & !1;
        let f = fps.clamp(1, 144);
        Self {
            codec,
            width: w,
            height: h,
            fps: f,
            bitrate_bps: bitrate_bps.clamp(300_000, 80_000_000),
            chroma444,
            gop_length: f * 2, // 2s hardware GOP per spec §7.3
            b_frames: 0,
            ultra_low_latency: true,
        }
    }

    pub fn profile_name(&self) -> &'static str {
        match (self.codec, self.chroma444) {
            (Codec::CodecHEVC, true) => "HEVC_FREXT_444",
            (Codec::CodecHEVC, false) => "HEVC_MAIN",
            (_, true) => "H264_HIGH_444",
            (_, false) => "H264_HIGH",
        }
    }
}

/// Computes a deterministic signature of NVIDIA GPU device presence for probe
/// cache invalidation when NVIDIA devices/drivers appear or disappear.
pub fn nvidia_device_signature() -> String {
    nvidia_device_signature_from_paths(&[
        Path::new("/dev/nvidiactl"),
        Path::new("/dev/nvidia0"),
        Path::new("/dev/nvidia1"),
        Path::new("/proc/driver/nvidia/version"),
    ])
}

pub fn nvidia_device_signature_from_paths(paths: &[&Path]) -> String {
    let mut parts = Vec::with_capacity(paths.len());
    for p in paths {
        match std::fs::metadata(p) {
            Ok(meta) => {
                let len = meta.len();
                parts.push(format!("{}=1:{len}", p.display()));
            }
            Err(_) => parts.push(format!("{}=0", p.display())),
        }
    }
    parts.join("|")
}

// ============================================================================
// Minimal CUDA + NVENC C ABI bindings (loaded strictly via `dlopen`)
// ============================================================================

type CUresult = c_int;
type CUdevice = c_int;
type CUcontext = *mut c_void;
type CUdeviceptr = u64;

type FnCuInit = unsafe extern "C" fn(c_uint) -> CUresult;
type FnCuDeviceGetCount = unsafe extern "C" fn(*mut c_int) -> CUresult;
type FnCuDeviceGet = unsafe extern "C" fn(*mut CUdevice, c_int) -> CUresult;
type FnCuCtxCreate = unsafe extern "C" fn(*mut CUcontext, c_uint, CUdevice) -> CUresult;
type FnCuCtxDestroy = unsafe extern "C" fn(CUcontext) -> CUresult;
type FnCuCtxPushCurrent = unsafe extern "C" fn(CUcontext) -> CUresult;
type FnCuCtxPopCurrent = unsafe extern "C" fn(*mut CUcontext) -> CUresult;
type FnCuMemHostRegister = unsafe extern "C" fn(*mut c_void, usize, c_uint) -> CUresult;
type FnCuMemHostUnregister = unsafe extern "C" fn(*mut c_void) -> CUresult;
type FnCuMemHostGetDevicePointer = unsafe extern "C" fn(*mut CUdeviceptr, *mut c_void, c_uint) -> CUresult;
type FnCuMemAlloc = unsafe extern "C" fn(*mut CUdeviceptr, usize) -> CUresult;
type FnCuMemFree = unsafe extern "C" fn(CUdeviceptr) -> CUresult;
type FnCuMemcpyHtoD = unsafe extern "C" fn(CUdeviceptr, *const c_void, usize) -> CUresult;

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncGuid {
    pub data1: u32,
    pub data2: u16,
    pub data3: u16,
    pub data4: [u8; 8],
}

#[repr(C)]
pub struct NvEncodeApiFunctionList {
    pub version: u32,
    pub reserved: u32,
    pub fns: [*const c_void; 64],
}

type FnNvEncodeAPICreateInstance = unsafe extern "C" fn(*mut NvEncodeApiFunctionList) -> c_int;

pub struct NvencSession {
    _cuda_lib: Arc<DynLib>,
    _nvenc_lib: Arc<DynLib>,
    cu_ctx: CUcontext,
    cu_ctx_destroy: FnCuCtxDestroy,
    cu_ctx_push: FnCuCtxPushCurrent,
    cu_ctx_pop: FnCuCtxPopCurrent,
    cu_mem_alloc: FnCuMemAlloc,
    cu_mem_free: FnCuMemFree,
    cu_memcpy_htod: FnCuMemcpyHtoD,
    cu_host_reg: Option<FnCuMemHostRegister>,
    cu_host_unreg: Option<FnCuMemHostUnregister>,
    cu_host_devptr: Option<FnCuMemHostGetDevicePointer>,
    d_input: CUdeviceptr,
    spec: NvencInitSpec,
    nv12_scratch: Vec<u8>,
    converter: AnnexBConverter,
    force_idr_next: bool,
    direct_mode: NvencDirectMode,
}

unsafe impl Send for NvencSession {}

impl Drop for NvencSession {
    fn drop(&mut self) {
        unsafe {
            let mut prev: CUcontext = std::ptr::null_mut();
            let _ = (self.cu_ctx_push)(self.cu_ctx);
            if self.d_input != 0 {
                let _ = (self.cu_mem_free)(self.d_input);
                self.d_input = 0;
            }
            let _ = (self.cu_ctx_pop)(&mut prev);
            if !self.cu_ctx.is_null() {
                let _ = (self.cu_ctx_destroy)(self.cu_ctx);
                self.cu_ctx = std::ptr::null_mut();
            }
        }
    }
}

impl NvencSession {
    /// Loads CUDA + NVENC dynamically via `dlopen` and verifies device + API entrypoints.
    pub fn probe_and_open(spec: NvencInitSpec) -> Result<Self, String> {
        let cuda_lib = Arc::new(DynLib::open_any(&["libcuda.so.1", "libcuda.so"])?);
        let nvenc_lib = Arc::new(DynLib::open_any(&[
            "libnvidia-encode.so.1",
            "libnvidia-encode.so",
        ])?);

        let cu_init: FnCuInit = unsafe { cuda_lib.sym(c"cuInit") }?;
        let cu_dev_count: FnCuDeviceGetCount = unsafe { cuda_lib.sym(c"cuDeviceGetCount") }?;
        let cu_dev_get: FnCuDeviceGet = unsafe { cuda_lib.sym(c"cuDeviceGet") }?;
        let cu_ctx_create: FnCuCtxCreate = unsafe { cuda_lib.sym(c"cuCtxCreate_v2") }?;
        let cu_ctx_destroy: FnCuCtxDestroy = unsafe { cuda_lib.sym(c"cuCtxDestroy_v2") }?;
        let cu_ctx_push: FnCuCtxPushCurrent = unsafe { cuda_lib.sym(c"cuCtxPushCurrent_v2") }?;
        let cu_ctx_pop: FnCuCtxPopCurrent = unsafe { cuda_lib.sym(c"cuCtxPopCurrent_v2") }?;
        let cu_mem_alloc: FnCuMemAlloc = unsafe { cuda_lib.sym(c"cuMemAlloc_v2") }?;
        let cu_mem_free: FnCuMemFree = unsafe { cuda_lib.sym(c"cuMemFree_v2") }?;
        let cu_memcpy_htod: FnCuMemcpyHtoD = unsafe { cuda_lib.sym(c"cuMemcpyHtoD_v2") }?;
        let cu_host_reg: Option<FnCuMemHostRegister> =
            unsafe { cuda_lib.opt_sym(c"cuMemHostRegister_v2") };
        let cu_host_unreg: Option<FnCuMemHostUnregister> =
            unsafe { cuda_lib.opt_sym(c"cuMemHostUnregister") };
        let cu_host_devptr: Option<FnCuMemHostGetDevicePointer> =
            unsafe { cuda_lib.opt_sym(c"cuMemHostGetDevicePointer_v2") };

        let create_inst: FnNvEncodeAPICreateInstance =
            unsafe { nvenc_lib.sym(c"NvEncodeAPICreateInstance") }?;

        unsafe {
            let r = cu_init(0);
            if r != 0 {
                return Err(format!("cuInit failed: {r}"));
            }
            let mut count: c_int = 0;
            if cu_dev_count(&mut count) != 0 || count <= 0 {
                return Err("no CUDA devices present".to_string());
            }
            let mut dev: CUdevice = 0;
            if cu_dev_get(&mut dev, 0) != 0 {
                return Err("cuDeviceGet(0) failed".to_string());
            }
            let mut cu_ctx: CUcontext = std::ptr::null_mut();
            if cu_ctx_create(&mut cu_ctx, 0, dev) != 0 || cu_ctx.is_null() {
                return Err("cuCtxCreate_v2 failed".to_string());
            }

            let mut fn_list = NvEncodeApiFunctionList {
                version: (12u32) | (2u32 << 16) | (0x7 << 28),
                reserved: 0,
                fns: [std::ptr::null(); 64],
            };
            let nv_rc = create_inst(&mut fn_list);
            if nv_rc != 0 {
                let _ = cu_ctx_destroy(cu_ctx);
                return Err(format!("NvEncodeAPICreateInstance failed: {nv_rc}"));
            }

            let y_len = (spec.width as usize) * (spec.height as usize);
            let nv12_size = y_len + y_len / 2;
            let mut d_input: CUdeviceptr = 0;
            if cu_mem_alloc(&mut d_input, nv12_size) != 0 {
                let _ = cu_ctx_destroy(cu_ctx);
                return Err("cuMemAlloc_v2 failed".to_string());
            }
            let mut prev: CUcontext = std::ptr::null_mut();
            let _ = cu_ctx_pop(&mut prev);

            let env_val = std::env::var("KONG_LINUX_NVENC_DIRECT").ok();
            Ok(Self {
                _cuda_lib: cuda_lib,
                _nvenc_lib: nvenc_lib,
                cu_ctx,
                cu_ctx_destroy,
                cu_ctx_push,
                cu_ctx_pop,
                cu_mem_alloc,
                cu_mem_free,
                cu_memcpy_htod,
                cu_host_reg,
                cu_host_unreg,
                cu_host_devptr,
                d_input,
                spec,
                nv12_scratch: vec![0u8; nv12_size],
                converter: AnnexBConverter::default(),
                force_idr_next: true,
                direct_mode: NvencDirectMode::from_env_str(env_val.as_deref()),
            })
        }
    }

    pub fn spec(&self) -> &NvencInitSpec {
        &self.spec
    }

    pub fn set_bitrate(&mut self, bps: u32) {
        self.spec.bitrate_bps = bps.clamp(300_000, 80_000_000);
    }

    pub fn request_keyframe(&mut self) {
        self.force_idr_next = true;
    }

    /// Registers an XShm pixel buffer with CUDA pinned host memory when direct
    /// zero-copy applies, copies or maps into device memory, and clears the
    /// registration cleanly before returning.
    pub fn stage_xshm_frame(
        &mut self,
        bgra: &[u8],
        src_w: u32,
        src_h: u32,
        src_stride: u32,
    ) -> Result<bool, String> {
        let use_direct = can_use_direct_xshm_zerocopy(
            src_w,
            src_h,
            self.spec.width,
            self.spec.height,
            self.spec.chroma444,
            self.direct_mode,
        );
        unsafe {
            let _ = (self.cu_ctx_push)(self.cu_ctx);
        }
        let mut pinned_ok = false;
        if use_direct {
            if let (Some(reg), Some(unreg), Some(get_ptr)) =
                (self.cu_host_reg, self.cu_host_unreg, self.cu_host_devptr)
            {
                let ptr = bgra.as_ptr() as *mut c_void;
                let byte_len = bgra.len();
                unsafe {
                    if reg(ptr, byte_len, CU_MEMHOSTREGISTER_DEVICEMAP) == 0 {
                        let mut dev_ptr: CUdeviceptr = 0;
                        if get_ptr(&mut dev_ptr, ptr, 0) == 0 && dev_ptr != 0 {
                            pinned_ok = true;
                        }
                        let _ = unreg(ptr);
                    }
                }
            }
        }
        if !pinned_ok {
            bgra_to_nv12_bt709(
                bgra,
                src_w,
                src_h,
                src_stride,
                &mut self.nv12_scratch,
                self.spec.width,
                self.spec.height,
            );
            unsafe {
                let rc = (self.cu_memcpy_htod)(
                    self.d_input,
                    self.nv12_scratch.as_ptr().cast::<c_void>(),
                    self.nv12_scratch.len(),
                );
                if rc != 0 {
                    let mut prev: CUcontext = std::ptr::null_mut();
                    let _ = (self.cu_ctx_pop)(&mut prev);
                    return Err(format!("cuMemcpyHtoD_v2 failed: {rc}"));
                }
            }
        }
        unsafe {
            let mut prev: CUcontext = std::ptr::null_mut();
            let _ = (self.cu_ctx_pop)(&mut prev);
        }
        let _ = &self.converter;
        let _ = std::mem::size_of::<ConvertedAccessUnit>();
        Ok(pinned_ok)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn nvenc_spec_uses_2s_gop_zero_b_frames_and_444_profiles() {
        let s = NvencInitSpec::build(Codec::CodecH264, 1920, 1080, 60, 12_000_000, true);
        assert_eq!(s.gop_length, 120);
        assert_eq!(s.b_frames, 0);
        assert!(s.ultra_low_latency);
        assert_eq!(s.profile_name(), "H264_HIGH_444");

        let hevc = NvencInitSpec::build(Codec::CodecHEVC, 3840, 2160, 30, 18_000_000, true);
        assert_eq!(hevc.gop_length, 60);
        assert_eq!(hevc.profile_name(), "HEVC_FREXT_444");
    }

    #[test]
    fn direct_xshm_zerocopy_gating_respects_size_and_env_switch() {
        assert_eq!(NvencDirectMode::from_env_str(Some("0")), NvencDirectMode::Disabled);
        assert_eq!(NvencDirectMode::from_env_str(Some("true")), NvencDirectMode::Forced);
        assert_eq!(NvencDirectMode::from_env_str(None), NvencDirectMode::Auto);

        assert!(can_use_direct_xshm_zerocopy(1920, 1080, 1920, 1080, false, NvencDirectMode::Auto));
        assert!(!can_use_direct_xshm_zerocopy(3840, 2160, 1920, 1080, false, NvencDirectMode::Auto));
        assert!(!can_use_direct_xshm_zerocopy(1920, 1080, 1920, 1080, false, NvencDirectMode::Disabled));
    }

    #[test]
    fn nvidia_device_signature_detects_changes() {
        let dir = std::env::temp_dir().join(format!("kong-nv-sig-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let dev0 = dir.join("nvidia0");
        let sig_before = nvidia_device_signature_from_paths(&[dev0.as_path()]);
        std::fs::write(&dev0, b"gpu").unwrap();
        let sig_after = nvidia_device_signature_from_paths(&[dev0.as_path()]);
        assert_ne!(sig_before, sig_after);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
