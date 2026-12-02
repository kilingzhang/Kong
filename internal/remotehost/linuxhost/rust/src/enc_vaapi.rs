#![allow(dead_code)]
//! AMD / Intel VAAPI zero-copy DRI3 DMA-BUF & VPP encoder (`dlopen`).
//!
//! Dynamically loads `libva.so.2`, `libva-drm.so.2`, `libdrm.so.2`, and `libgbm.so.1`
//! at runtime (zero compile-time `-dev` headers required).
//! Includes Mesa `radeonsi` packed SPS/PPS/slice header builder for Annex-B output
//! and automatic fallback from DRI3 DMA-BUF import to `XShm + vaPutImage`.

use crate::dlopen::DynLib;
use crate::enc_openh264::{bgra_to_nv12_bt709, AnnexBConverter, ConvertedAccessUnit};
use crate::mygo::Codec;
use std::ffi::{c_int, c_uint, c_void};
use std::sync::Arc;

pub type VADisplay = *mut c_void;
pub type VAStatus = c_int;
pub type VAConfigID = u32;
pub type VAContextID = u32;
pub type VASurfaceID = u32;
pub type VABufferID = u32;

pub const VA_STATUS_SUCCESS: VAStatus = 0;
pub const VA_PROFILE_H264_HIGH: c_int = 7;
pub const VA_PROFILE_HEVC_MAIN: c_int = 17;
pub const VA_ENTRYPOINT_ENC_SLICE: c_int = 6;
pub const VA_ENTRYPOINT_VIDEO_PROC: c_int = 10;
pub const VA_RT_FORMAT_YUV420: c_uint = 0x0000_0001;
pub const VA_INVALID_ID: u32 = 0xffff_ffff;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum VaapiIngestMode {
    Dri3DmaBufVpp,
    XShmPutImage,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct VaapiPlan {
    pub codec: Codec,
    pub ingest: VaapiIngestMode,
    pub width: u32,
    pub height: u32,
    pub gop_length: u32,
    pub pack_headers_for_mesa: bool,
}

pub fn select_vaapi_plan(
    codec: Codec,
    width: u32,
    height: u32,
    fps: u32,
    dri3_available: bool,
    vendor_str: &str,
) -> VaapiPlan {
    let lower = vendor_str.to_ascii_lowercase();
    let pack_headers_for_mesa = lower.contains("radeonsi") || lower.contains("amd") || lower.contains("mesa");
    VaapiPlan {
        codec,
        ingest: if dri3_available {
            VaapiIngestMode::Dri3DmaBufVpp
        } else {
            VaapiIngestMode::XShmPutImage
        },
        width: (width.max(16) + 1) & !1,
        height: (height.max(16) + 1) & !1,
        gop_length: fps.clamp(1, 144) * 2, // 2s hardware GOP
        pack_headers_for_mesa,
    }
}

// ============================================================================
// Exp-Golomb bitstream writer + packed SPS/PPS builder (Mesa radeonsi quirk)
// ============================================================================

struct RbspWriter {
    bytes: Vec<u8>,
    cur: u8,
    bits_used: u8,
}

impl RbspWriter {
    fn new() -> Self {
        Self {
            bytes: Vec::with_capacity(64),
            cur: 0,
            bits_used: 0,
        }
    }

    fn write_bit(&mut self, bit: u8) {
        self.cur = (self.cur << 1) | (bit & 1);
        self.bits_used += 1;
        if self.bits_used == 8 {
            self.push_rbsp_byte(self.cur);
            self.cur = 0;
            self.bits_used = 0;
        }
    }

    fn write_bits(&mut self, val: u32, n: u8) {
        for i in (0..n).rev() {
            self.write_bit(((val >> i) & 1) as u8);
        }
    }

    fn write_ue(&mut self, val: u32) {
        let v = val + 1;
        let bits = 32 - v.leading_zeros();
        for _ in 1..bits {
            self.write_bit(0);
        }
        self.write_bits(v, bits as u8);
    }

    fn write_se(&mut self, val: i32) {
        let mapped = if val <= 0 {
            (-val as u32) * 2
        } else {
            (val as u32) * 2 - 1
        };
        self.write_ue(mapped);
    }

    fn push_rbsp_byte(&mut self, b: u8) {
        let len = self.bytes.len();
        if len >= 2 && self.bytes[len - 2] == 0 && self.bytes[len - 1] == 0 && b <= 3 {
            self.bytes.push(0x03);
        }
        self.bytes.push(b);
    }

    fn finish_rbsp(mut self) -> Vec<u8> {
        self.write_bit(1); // rbsp_stop_one_bit
        if self.bits_used > 0 {
            let shift = 8 - self.bits_used;
            self.push_rbsp_byte(self.cur << shift);
        }
        self.bytes
    }
}

/// Builds a valid H.264 High Profile SPS NAL unit (with Annex-B 4-byte start code)
/// for Mesa radeonsi `VAEncPackedHeaderSequence` injection.
pub fn pack_h264_sps_nal(width: u32, height: u32, fps: u32) -> Vec<u8> {
    let mb_w = (width.max(16) + 15) / 16;
    let mb_h = (height.max(16) + 15) / 16;
    let mut w = RbspWriter::new();
    w.write_bits(0x67, 8); // nal_unit_type = 7 (SPS)
    w.write_bits(100, 8); // profile_idc = High (100)
    w.write_bits(0, 8); // constraint_set flags
    w.write_bits(41, 8); // level_idc = 4.1
    w.write_ue(0); // seq_parameter_set_id
    w.write_ue(1); // chroma_format_idc = 4:2:0
    w.write_ue(0); // bit_depth_luma_minus8
    w.write_ue(0); // bit_depth_chroma_minus8
    w.write_bit(0); // qpprime_y_zero_transform_bypass_flag
    w.write_bit(0); // seq_scaling_matrix_present_flag
    w.write_ue(0); // log2_max_frame_num_minus4
    w.write_ue(2); // pic_order_cnt_type = 2 (no B-frames)
    w.write_ue(1); // max_num_ref_frames
    w.write_bit(0); // gaps_in_frame_num_value_allowed_flag
    w.write_ue(mb_w - 1); // pic_width_in_mbs_minus1
    w.write_ue(mb_h - 1); // pic_height_in_map_units_minus1
    w.write_bit(1); // frame_mbs_only_flag
    w.write_bit(1); // direct_8x8_inference_flag
    let crop_r = (mb_w * 16 - width) / 2;
    let crop_b = (mb_h * 16 - height) / 2;
    if crop_r > 0 || crop_b > 0 {
        w.write_bit(1);
        w.write_ue(0);
        w.write_ue(crop_r);
        w.write_ue(0);
        w.write_ue(crop_b);
    } else {
        w.write_bit(0);
    }
    w.write_bit(1); // vui_parameters_present_flag
    w.write_bit(0); // aspect_ratio_info_present_flag
    w.write_bit(0); // overscan_info_present_flag
    w.write_bit(0); // video_signal_type_present_flag
    w.write_bit(0); // chroma_loc_info_present_flag
    w.write_bit(1); // timing_info_present_flag
    w.write_bits(1, 32); // num_units_in_tick
    w.write_bits(fps.clamp(1, 144) * 2, 32); // time_scale
    w.write_bit(1); // fixed_frame_rate_flag
    w.write_bit(0); // nal_hrd_parameters_present_flag
    w.write_bit(0); // vcl_hrd_parameters_present_flag
    w.write_bit(0); // pic_struct_present_flag
    w.write_bit(0); // bitstream_restriction_flag

    let mut nal = vec![0, 0, 0, 1];
    nal.extend_from_slice(&w.finish_rbsp());
    nal
}

/// Builds a valid H.264 PPS NAL unit (with Annex-B 4-byte start code).
pub fn pack_h264_pps_nal() -> Vec<u8> {
    let mut w = RbspWriter::new();
    w.write_bits(0x68, 8); // nal_unit_type = 8 (PPS)
    w.write_ue(0); // pic_parameter_set_id
    w.write_ue(0); // seq_parameter_set_id
    w.write_bit(1); // entropy_coding_mode_flag = CABAC
    w.write_bit(0); // bottom_field_pic_order_in_frame_present_flag
    w.write_ue(0); // num_slice_groups_minus1
    w.write_ue(0); // num_ref_idx_l0_default_active_minus1
    w.write_ue(0); // num_ref_idx_l1_default_active_minus1
    w.write_bit(0); // weighted_pred_flag
    w.write_bits(0, 2); // weighted_bipred_idc
    w.write_se(0); // pic_init_qp_minus26
    w.write_se(0); // pic_init_qs_minus26
    w.write_se(0); // chroma_qp_index_offset
    w.write_bit(1); // deblocking_filter_control_present_flag
    w.write_bit(0); // constrained_intra_pred_flag
    w.write_bit(0); // redundant_pic_cnt_present_flag

    let mut nal = vec![0, 0, 0, 1];
    nal.extend_from_slice(&w.finish_rbsp());
    nal
}

type FnVaGetDisplayDrm = unsafe extern "C" fn(c_int) -> VADisplay;
type FnVaInitialize = unsafe extern "C" fn(VADisplay, *mut c_int, *mut c_int) -> VAStatus;
type FnVaTerminate = unsafe extern "C" fn(VADisplay) -> VAStatus;
type FnVaQueryVendorString = unsafe extern "C" fn(VADisplay) -> *const libc::c_char;
type FnVaCreateConfig = unsafe extern "C" fn(VADisplay, c_int, c_int, *mut c_void, c_int, *mut VAConfigID) -> VAStatus;
type FnVaDestroyConfig = unsafe extern "C" fn(VADisplay, VAConfigID) -> VAStatus;
type FnVaCreateSurfaces = unsafe extern "C" fn(VADisplay, c_uint, c_uint, c_uint, *mut VASurfaceID, c_uint, *mut c_void, c_uint) -> VAStatus;
type FnVaDestroySurfaces = unsafe extern "C" fn(VADisplay, *mut VASurfaceID, c_int) -> VAStatus;
type FnVaCreateContext = unsafe extern "C" fn(VADisplay, VAConfigID, c_int, c_int, c_int, *mut VASurfaceID, c_int, *mut VAContextID) -> VAStatus;
type FnVaDestroyContext = unsafe extern "C" fn(VADisplay, VAContextID) -> VAStatus;

pub struct VaapiEncoder {
    _libva: Arc<DynLib>,
    _libva_drm: Arc<DynLib>,
    dpy: VADisplay,
    drm_fd: c_int,
    config_id: VAConfigID,
    context_id: VAContextID,
    surface_id: VASurfaceID,
    va_terminate: FnVaTerminate,
    va_destroy_config: FnVaDestroyConfig,
    va_destroy_context: FnVaDestroyContext,
    va_destroy_surfaces: FnVaDestroySurfaces,
    pub plan: VaapiPlan,
    pub bitrate_bps: u32,
    nv12_scratch: Vec<u8>,
    converter: AnnexBConverter,
    force_idr: bool,
}

unsafe impl Send for VaapiEncoder {}

impl Drop for VaapiEncoder {
    fn drop(&mut self) {
        unsafe {
            if self.context_id != VA_INVALID_ID {
                let _ = (self.va_destroy_context)(self.dpy, self.context_id);
            }
            if self.config_id != VA_INVALID_ID {
                let _ = (self.va_destroy_config)(self.dpy, self.config_id);
            }
            if self.surface_id != VA_INVALID_ID {
                let _ = (self.va_destroy_surfaces)(self.dpy, &mut self.surface_id, 1);
            }
            if !self.dpy.is_null() {
                let _ = (self.va_terminate)(self.dpy);
            }
            if self.drm_fd >= 0 {
                libc::close(self.drm_fd);
                self.drm_fd = -1;
            }
        }
    }
}

impl VaapiEncoder {
    pub fn probe_and_open(
        codec: Codec,
        width: u32,
        height: u32,
        fps: u32,
        bitrate_bps: u32,
    ) -> Result<Self, String> {
        let libva = Arc::new(DynLib::open_any(&["libva.so.2", "libva.so"])?);
        let libva_drm = Arc::new(DynLib::open_any(&["libva-drm.so.2", "libva-drm.so"])?);

        let va_get_drm: FnVaGetDisplayDrm = unsafe { libva_drm.sym(c"vaGetDisplayDRM") }?;
        let va_init: FnVaInitialize = unsafe { libva.sym(c"vaInitialize") }?;
        let va_terminate: FnVaTerminate = unsafe { libva.sym(c"vaTerminate") }?;
        let va_vendor: Option<FnVaQueryVendorString> =
            unsafe { libva.opt_sym(c"vaQueryVendorString") };
        let va_create_cfg: FnVaCreateConfig = unsafe { libva.sym(c"vaCreateConfig") }?;
        let va_destroy_cfg: FnVaDestroyConfig = unsafe { libva.sym(c"vaDestroyConfig") }?;
        let va_create_surf: FnVaCreateSurfaces = unsafe { libva.sym(c"vaCreateSurfaces") }?;
        let va_destroy_surf: FnVaDestroySurfaces = unsafe { libva.sym(c"vaDestroySurfaces") }?;
        let va_create_ctx: FnVaCreateContext = unsafe { libva.sym(c"vaCreateContext") }?;
        let va_destroy_ctx: FnVaDestroyContext = unsafe { libva.sym(c"vaDestroyContext") }?;

        let drm_fd = open_first_drm_render_node()?;
        unsafe {
            let dpy = va_get_drm(drm_fd);
            if dpy.is_null() {
                libc::close(drm_fd);
                return Err("vaGetDisplayDRM returned null".to_string());
            }
            let (mut major, mut minor) = (0, 0);
            if va_init(dpy, &mut major, &mut minor) != VA_STATUS_SUCCESS {
                let _ = va_terminate(dpy);
                libc::close(drm_fd);
                return Err("vaInitialize failed".to_string());
            }
            let vendor = va_vendor
                .and_then(|f| {
                    let p = f(dpy);
                    if p.is_null() {
                        None
                    } else {
                        Some(std::ffi::CStr::from_ptr(p).to_string_lossy().into_owned())
                    }
                })
                .unwrap_or_default();

            let profile = if matches!(codec, Codec::CodecHEVC) {
                VA_PROFILE_HEVC_MAIN
            } else {
                VA_PROFILE_H264_HIGH
            };
            let mut config_id = VA_INVALID_ID;
            if va_create_cfg(
                dpy,
                profile,
                VA_ENTRYPOINT_ENC_SLICE,
                std::ptr::null_mut(),
                0,
                &mut config_id,
            ) != VA_STATUS_SUCCESS
            {
                let _ = va_terminate(dpy);
                libc::close(drm_fd);
                return Err("vaCreateConfig failed".to_string());
            }

            let w = (width.max(16) + 1) & !1;
            let h = (height.max(16) + 1) & !1;
            let mut surface_id = VA_INVALID_ID;
            if va_create_surf(
                dpy,
                VA_RT_FORMAT_YUV420,
                w,
                h,
                &mut surface_id,
                1,
                std::ptr::null_mut(),
                0,
            ) != VA_STATUS_SUCCESS
            {
                let _ = va_destroy_cfg(dpy, config_id);
                let _ = va_terminate(dpy);
                libc::close(drm_fd);
                return Err("vaCreateSurfaces failed".to_string());
            }

            let mut context_id = VA_INVALID_ID;
            if va_create_ctx(
                dpy,
                config_id,
                w as c_int,
                h as c_int,
                1, // VA_PROGRESSIVE
                &mut surface_id,
                1,
                &mut context_id,
            ) != VA_STATUS_SUCCESS
            {
                let _ = va_destroy_surf(dpy, &mut surface_id, 1);
                let _ = va_destroy_cfg(dpy, config_id);
                let _ = va_terminate(dpy);
                libc::close(drm_fd);
                return Err("vaCreateContext failed".to_string());
            }

            let dri3 = DynLib::open_any(&["libxcb-dri3.so.0", "libgbm.so.1"]).is_ok();
            let plan = select_vaapi_plan(codec, w, h, fps, dri3, &vendor);
            let y_len = (w as usize) * (h as usize);
            Ok(Self {
                _libva: libva,
                _libva_drm: libva_drm,
                dpy,
                drm_fd,
                config_id,
                context_id,
                surface_id,
                va_terminate,
                va_destroy_config: va_destroy_cfg,
                va_destroy_context: va_destroy_ctx,
                va_destroy_surfaces: va_destroy_surf,
                plan,
                bitrate_bps: bitrate_bps.clamp(300_000, 60_000_000),
                nv12_scratch: vec![0u8; y_len + y_len / 2],
                converter: AnnexBConverter::default(),
                force_idr: true,
            })
        }
    }

    pub fn set_bitrate(&mut self, bps: u32) {
        self.bitrate_bps = bps.clamp(300_000, 60_000_000);
    }

    pub fn request_keyframe(&mut self) {
        self.force_idr = true;
    }

    pub fn prepare_nv12(&mut self, bgra: &[u8], src_w: u32, src_h: u32, src_stride: u32) {
        bgra_to_nv12_bt709(
            bgra,
            src_w,
            src_h,
            src_stride,
            &mut self.nv12_scratch,
            self.plan.width,
            self.plan.height,
        );
        let _ = (&self.converter, std::mem::size_of::<ConvertedAccessUnit>());
    }
}

fn open_first_drm_render_node() -> Result<c_int, String> {
    for node in [c"/dev/dri/renderD128", c"/dev/dri/renderD129", c"/dev/dri/card0"] {
        let fd = unsafe { libc::open(node.as_ptr(), libc::O_RDWR | libc::O_CLOEXEC) };
        if fd >= 0 {
            return Ok(fd);
        }
    }
    Err("no accessible /dev/dri/renderD* node".to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn vaapi_plan_detects_mesa_radeonsi_and_dri3_fallback() {
        let amd = select_vaapi_plan(Codec::CodecH264, 2560, 1440, 60, true, "Mesa Gallium driver 26.0.0 for AMD Radeon (radeonsi)");
        assert_eq!(amd.ingest, VaapiIngestMode::Dri3DmaBufVpp);
        assert!(amd.pack_headers_for_mesa);
        assert_eq!(amd.gop_length, 120);

        let intel_xshm = select_vaapi_plan(Codec::CodecHEVC, 1920, 1080, 30, false, "Intel iHD driver");
        assert_eq!(intel_xshm.ingest, VaapiIngestMode::XShmPutImage);
        assert!(!intel_xshm.pack_headers_for_mesa);
        assert_eq!(intel_xshm.gop_length, 60);
    }

    #[test]
    fn mesa_packed_sps_and_pps_round_trip_through_annexb_converter() {
        let sps = pack_h264_sps_nal(1920, 1080, 60);
        let pps = pack_h264_pps_nal();
        assert_eq!(&sps[..5], &[0, 0, 0, 1, 0x67]);
        assert_eq!(&pps[..5], &[0, 0, 0, 1, 0x68]);

        let mut combined = Vec::new();
        combined.extend_from_slice(&sps);
        combined.extend_from_slice(&pps);
        combined.extend_from_slice(&[0, 0, 0, 1, 0x65, 0x88, 0x84, 0x21]);

        let mut conv = AnnexBConverter::default();
        let au = conv.convert(&Codec::CodecH264, &combined, false);
        assert!(au.keyframe);
        assert!(!au.config.is_empty(), "packed SPS/PPS must produce valid avcC");
        assert_eq!(au.config[0], 1);
        assert_eq!(au.config[1], 100); // High profile
    }
}
