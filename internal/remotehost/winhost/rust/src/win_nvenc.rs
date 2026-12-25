//! Runtime-loaded NVIDIA NVENC hardware video encoder (`nvEncodeAPI64.dll`).
//! Uses `LoadLibraryW` + `GetProcAddress` exclusively (zero static SDK `.lib`
//! imports) with direct D3D11 GPU texture registration (`NV_ENC_DEVICE_TYPE_DIRECTX`),
//! supporting 8-bit 4:2:0 (NV12), 4:4:4 (ARGB/AYUV), 10-bit HDR10 PQ (P010),
//! hot bitrate reconfiguration (`nvEncReconfigureEncoder`), and on-demand IDR
//! (`NV_ENC_PIC_FLAG_FORCEIDR`).

use crate::annexb::AnnexBConverter;
use crate::mygo::{Codec, Error, Frame};
use crate::win_d3d_vpp::VppOutputFormat;
use std::ffi::c_void;
use std::sync::OnceLock;

use windows::core::{w, Interface, GUID, PCSTR};
use windows::Win32::Foundation::HMODULE;
use windows::Win32::Graphics::Direct3D11::{ID3D11Device, ID3D11Texture2D};
use windows::Win32::System::LibraryLoader::{GetProcAddress, LoadLibraryW};

pub const NVENCAPI_MAJOR_VERSION: u32 = 12;
pub const NVENCAPI_MINOR_VERSION: u32 = 1;
pub const NVENC_INFINITE_GOPLENGTH: u32 = 0xffff_ffff;

pub const fn nvenc_api_version(major: u32, minor: u32) -> u32 {
    major | (minor << 24)
}

pub const fn nvenc_struct_version(api_version: u32, ver: u32) -> u32 {
    api_version | (ver << 16) | (0x7 << 28)
}

#[allow(dead_code)]
pub const NVENCAPI_VERSION: u32 = nvenc_api_version(NVENCAPI_MAJOR_VERSION, NVENCAPI_MINOR_VERSION);

pub const NV_ENC_CODEC_H264_GUID: GUID =
    GUID::from_values(0x6bc8_2762, 0x4e63, 0x4ca4, [0xaa, 0x85, 0x1e, 0x50, 0xf3, 0x21, 0xf6, 0xbf]);
pub const NV_ENC_CODEC_HEVC_GUID: GUID =
    GUID::from_values(0x790c_dc88, 0x4522, 0x4d7b, [0x94, 0x25, 0xbd, 0xa9, 0x97, 0x5f, 0x76, 0x03]);

#[allow(dead_code)]
pub const NV_ENC_H264_PROFILE_MAIN_GUID: GUID =
    GUID::from_values(0x60b5_c1d4, 0x67fe, 0x4790, [0x94, 0xd5, 0xc4, 0x72, 0x6d, 0x7b, 0x6e, 0x6d]);
pub const NV_ENC_H264_PROFILE_HIGH_GUID: GUID =
    GUID::from_values(0xe7cb_c309, 0x4f7a, 0x4b89, [0xaf, 0x2a, 0xd5, 0x37, 0xc9, 0x2b, 0xe3, 0x10]);
pub const NV_ENC_H264_PROFILE_HIGH_444_GUID: GUID =
    GUID::from_values(0x7ac6_63cb, 0xa598, 0x4960, [0xb8, 0x44, 0x33, 0x9b, 0x26, 0x1a, 0x7d, 0x52]);

pub const NV_ENC_HEVC_PROFILE_MAIN_GUID: GUID =
    GUID::from_values(0xb514_c39a, 0xb55b, 0x40fa, [0x87, 0x8f, 0xf1, 0x25, 0x3b, 0x4d, 0xfd, 0xec]);
pub const NV_ENC_HEVC_PROFILE_MAIN10_GUID: GUID =
    GUID::from_values(0xfa4d_2b6c, 0x3a5b, 0x411a, [0x80, 0x18, 0x0a, 0x3f, 0x5e, 0x3c, 0x9b, 0xe5]);
pub const NV_ENC_HEVC_PROFILE_FREXT_GUID: GUID =
    GUID::from_values(0x51ec_32b5, 0x1b4c, 0x453c, [0x9c, 0xbd, 0xb6, 0x16, 0xbd, 0x62, 0x13, 0x41]);

pub const NV_ENC_PRESET_P4_GUID: GUID =
    GUID::from_values(0x90a7_b826, 0xdf06, 0x4862, [0xb9, 0xd2, 0xcd, 0x6d, 0x73, 0xa0, 0x86, 0x81]);

pub const NV_ENC_SUCCESS: u32 = 0;
const NV_ENC_ERR_INVALID_VERSION: u32 = 15;
#[allow(dead_code)]
pub const NV_ENC_PIC_FLAG_FORCEINTRA: u32 = 0x1;
pub const NV_ENC_PIC_FLAG_FORCEIDR: u32 = 0x2;
pub const NV_ENC_PIC_FLAG_OUTPUT_SPSPPS: u32 = 0x4;

pub const NV_ENC_DEVICE_TYPE_DIRECTX: u32 = 0;
pub const NV_ENC_INPUT_RESOURCE_TYPE_DIRECTX: u32 = 0;
pub const NV_ENC_INPUT_IMAGE: u32 = 0;
pub const NV_ENC_PIC_STRUCT_FRAME: u32 = 1;
pub const NV_ENC_PIC_TYPE_IDR: u32 = 3;
pub const NV_ENC_PARAMS_FRAME_FIELD_MODE_FRAME: u32 = 1;
pub const NV_ENC_PARAMS_RC_CBR: u32 = 2;
pub const NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY: u32 = 3;

pub const NV_ENC_BUFFER_FORMAT_NV12: u32 = 0x0000_0001;
pub const NV_ENC_BUFFER_FORMAT_YUV420_10BIT: u32 = 0x0001_0000;
pub const NV_ENC_BUFFER_FORMAT_ARGB: u32 = 0x0100_0000;
pub const NV_ENC_BUFFER_FORMAT_AYUV: u32 = 0x0400_0000;

#[allow(dead_code)]
pub const NV_ENC_CAPS_SUPPORT_DYN_BITRATE_CHANGE: u32 = 21;
pub const NV_ENC_CAPS_SUPPORT_YUV444_ENCODE: u32 = 33;
pub const NV_ENC_CAPS_SUPPORT_10BIT_ENCODE: u32 = 38;

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncQp {
    pub qp_inter_p: u32,
    pub qp_inter_b: u32,
    pub qp_intra: u32,
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncRcParams {
    pub version: u32,
    pub rate_control_mode: u32,
    pub const_qp: NvEncQp,
    pub average_bit_rate: u32,
    pub max_bit_rate: u32,
    pub vbv_buffer_size: u32,
    pub vbv_initial_delay: u32,
    pub bit_fields: u32,
    pub min_qp: NvEncQp,
    pub max_qp: NvEncQp,
    pub initial_rc_qp: NvEncQp,
    pub temporal_layer_idx_mask: u32,
    pub temporal_layer_qp: [u8; 8],
    pub target_quality: u8,
    pub target_quality_lsb: u8,
    pub lookahead_depth: u16,
    pub low_delay_key_frame_scale: u8,
    pub y_dc_qp_index_offset: i8,
    pub u_dc_qp_index_offset: i8,
    pub v_dc_qp_index_offset: i8,
    pub qp_map_mode: u32,
    pub multi_pass: u32,
    pub alpha_layer_bitrate_ratio: u32,
    pub cb_qp_index_offset: i8,
    pub cr_qp_index_offset: i8,
    pub reserved2: u16,
    pub reserved: [u32; 4],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncConfigVuiParameters {
    pub overscan_info_present_flag: u32,
    pub overscan_info: u32,
    pub video_signal_type_present_flag: u32,
    pub video_format: u32,
    pub video_full_range_flag: u32,
    pub colour_description_present_flag: u32,
    pub colour_primaries: u32,
    pub transfer_characteristics: u32,
    pub colour_matrix: u32,
    pub chroma_sample_location_flag: u32,
    pub chroma_sample_location_top: u32,
    pub chroma_sample_location_bot: u32,
    pub bitstream_restriction_flag: u32,
    pub timing_info_present_flag: u32,
    pub num_unit_in_ticks: u32,
    pub time_scale: u32,
    pub reserved: [u32; 12],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncConfigH264 {
    pub bit_fields: u32,
    pub level: u32,
    pub idr_period: u32,
    pub separate_colour_plane_flag: u32,
    pub disable_deblocking_filter_idc: u32,
    pub num_temporal_layers: u32,
    pub sps_id: u32,
    pub pps_id: u32,
    pub adaptive_transform_mode: u32,
    pub fmo_mode: u32,
    pub bdirect_mode: u32,
    pub entropy_coding_mode: u32,
    pub stereo_mode: u32,
    pub intra_refresh_period: u32,
    pub intra_refresh_cnt: u32,
    pub max_num_ref_frames: u32,
    pub slice_mode: u32,
    pub slice_mode_data: u32,
    pub h264_vui_parameters: NvEncConfigVuiParameters,
    pub ltr_num_frames: u32,
    pub ltr_trust_mode: u32,
    pub chroma_format_idc: u32,
    pub max_temporal_layers: u32,
    pub use_bframes_as_ref: u32,
    pub num_ref_l0: u32,
    pub num_ref_l1: u32,
    pub reserved1: [u32; 267],
    pub reserved2: [*mut c_void; 64],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncConfigHevc {
    pub level: u32,
    pub tier: u32,
    pub min_cu_size: u32,
    pub max_cu_size: u32,
    pub bit_fields: u32,
    pub idr_period: u32,
    pub intra_refresh_period: u32,
    pub intra_refresh_cnt: u32,
    pub max_num_ref_frames_in_dpb: u32,
    pub ltr_num_frames: u32,
    pub vps_id: u32,
    pub sps_id: u32,
    pub pps_id: u32,
    pub slice_mode: u32,
    pub slice_mode_data: u32,
    pub max_temporal_layers_minus1: u32,
    pub hevc_vui_parameters: NvEncConfigVuiParameters,
    pub ltr_trust_mode: u32,
    pub use_bframes_as_ref: u32,
    pub num_ref_l0: u32,
    pub num_ref_l1: u32,
    pub reserved1: [u32; 214],
    pub reserved2: [*mut c_void; 64],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub union NvEncCodecConfig {
    pub h264_config: NvEncConfigH264,
    pub hevc_config: NvEncConfigHevc,
    pub reserved: [u32; 320],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncConfig {
    pub version: u32,
    pub profile_guid: GUID,
    pub gop_length: u32,
    pub frame_interval_p: i32,
    pub mono_chrome_encoding: u32,
    pub frame_field_mode: u32,
    pub mv_precision: u32,
    pub rc_params: NvEncRcParams,
    pub encode_codec_config: NvEncCodecConfig,
    pub reserved: [u32; 278],
    pub reserved2: [*mut c_void; 64],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncExternalMeHintCountsPerBlockType {
    pub bit_fields: u32,
    pub reserved1: [u32; 3],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncInitializeParams {
    pub version: u32,
    pub encode_guid: GUID,
    pub preset_guid: GUID,
    pub encode_width: u32,
    pub encode_height: u32,
    pub dar_width: u32,
    pub dar_height: u32,
    pub frame_rate_num: u32,
    pub frame_rate_den: u32,
    pub enable_encode_async: u32,
    pub enable_ptd: u32,
    pub bit_fields: u32,
    pub priv_data_size: u32,
    pub priv_data: *mut c_void,
    pub encode_config: *mut NvEncConfig,
    pub max_encode_width: u32,
    pub max_encode_height: u32,
    pub max_me_hint_counts_per_block: [NvEncExternalMeHintCountsPerBlockType; 2],
    pub tuning_info: u32,
    pub buffer_format: u32,
    pub num_state_buffers: u32,
    pub output_stats_level: u32,
    pub reserved: [u32; 285],
    pub reserved2: [*mut c_void; 64],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncReconfigureParams {
    pub version: u32,
    pub re_init_encode_params: NvEncInitializeParams,
    pub bit_fields: u32,
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncPresetConfig {
    pub version: u32,
    pub preset_cfg: NvEncConfig,
    pub reserved1: [u32; 255],
    pub reserved2: [*mut c_void; 64],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub union NvEncCodecPicParams {
    pub reserved: [u32; 256],
    pub _av1_compat_pad: [u64; 194], // sizeof(NV_ENC_PIC_PARAMS_AV1) == 1552 bytes on Win64
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncPicParams {
    pub version: u32,
    pub input_width: u32,
    pub input_height: u32,
    pub input_pitch: u32,
    pub encode_pic_flags: u32,
    pub frame_idx: u32,
    pub input_time_stamp: u64,
    pub input_duration: u64,
    pub input_buffer: *mut c_void,
    pub output_bitstream: *mut c_void,
    pub completion_event: *mut c_void,
    pub buffer_fmt: u32,
    pub picture_struct: u32,
    pub picture_type: u32,
    pub codec_pic_params: NvEncCodecPicParams,
    pub me_hint_counts_per_block: [NvEncExternalMeHintCountsPerBlockType; 2],
    pub me_external_hints: *mut c_void,
    pub reserved1: [u32; 6],
    pub reserved2: [*mut c_void; 2],
    pub qp_delta_map: *mut i8,
    pub qp_delta_map_size: u32,
    pub reserved_bit_fields: u32,
    pub me_hint_ref_pic_dist: [u16; 2],
    pub alpha_buffer: *mut c_void,
    pub me_external_sb_hints: *mut c_void,
    pub me_sb_hints_count: u32,
    pub state_buffer_idx: u32,
    pub output_recon_buffer: *mut c_void,
    pub reserved3: [u32; 284],
    pub reserved4: [*mut c_void; 57],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncLockBitstream {
    pub version: u32,
    pub bit_fields: u32,
    pub output_bitstream: *mut c_void,
    pub slice_offsets: *mut u32,
    pub frame_idx: u32,
    pub hw_encode_status: u32,
    pub num_slices: u32,
    pub bitstream_size_in_bytes: u32,
    pub output_time_stamp: u64,
    pub output_duration: u64,
    pub bitstream_buffer_ptr: *mut c_void,
    pub picture_type: u32,
    pub picture_struct: u32,
    pub frame_avg_qp: u32,
    pub frame_satd: u32,
    pub ltr_frame_idx: u32,
    pub ltr_frame_bitmap: u32,
    pub temporal_id: u32,
    pub intra_mb_count: u32,
    pub inter_mb_count: u32,
    pub average_mvx: i32,
    pub average_mvy: i32,
    pub alpha_layer_size_in_bytes: u32,
    pub output_stats_ptr_size: u32,
    pub output_stats_ptr: *mut c_void,
    pub frame_idx_display: u32,
    pub reserved1: [u32; 220],
    pub reserved2: [*mut c_void; 63],
    pub reserved_internal: [u32; 8],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncRegisterResource {
    pub version: u32,
    pub resource_type: u32,
    pub width: u32,
    pub height: u32,
    pub pitch: u32,
    pub sub_resource_index: u32,
    pub resource_to_register: *mut c_void,
    pub registered_resource: *mut c_void,
    pub buffer_format: u32,
    pub buffer_usage: u32,
    pub input_fence_point: *mut c_void,
    pub chroma_offset: [u32; 2],
    pub reserved1: [u32; 245],
    pub reserved2: [*mut c_void; 61],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncMapInputResource {
    pub version: u32,
    pub sub_resource_index: u32,
    pub input_resource: *mut c_void,
    pub registered_resource: *mut c_void,
    pub mapped_resource: *mut c_void,
    pub mapped_buffer_fmt: u32,
    pub reserved1: [u32; 251],
    pub reserved2: [*mut c_void; 63],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncCreateBitstreamBuffer {
    pub version: u32,
    pub size: u32,
    pub memory_heap: u32,
    pub reserved: u32,
    pub bitstream_buffer: *mut c_void,
    pub bitstream_buffer_ptr: *mut c_void,
    pub reserved1: [u32; 58],
    pub reserved2: [*mut c_void; 64],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncCapsParam {
    pub version: u32,
    pub caps_to_query: u32,
    pub reserved: [u32; 62],
}

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncOpenEncodeSessionExParams {
    pub version: u32,
    pub device_type: u32,
    pub device: *mut c_void,
    pub reserved: *mut c_void,
    pub api_version: u32,
    pub reserved1: [u32; 253],
    pub reserved2: [*mut c_void; 64],
}

type PfnGetMaxSupportedVersion = unsafe extern "system" fn(*mut u32) -> u32;
type PfnCreateInstance = unsafe extern "system" fn(*mut NvEncodeApiFunctionList) -> u32;
type PfnGetEncodeCaps =
    unsafe extern "system" fn(*mut c_void, GUID, *mut NvEncCapsParam, *mut i32) -> u32;
type PfnGetPresetConfig =
    unsafe extern "system" fn(*mut c_void, GUID, GUID, *mut NvEncPresetConfig) -> u32;
type PfnGetPresetConfigEx =
    unsafe extern "system" fn(*mut c_void, GUID, GUID, u32, *mut NvEncPresetConfig) -> u32;
type PfnInitEncoder = unsafe extern "system" fn(*mut c_void, *mut NvEncInitializeParams) -> u32;
type PfnCreateBitstream =
    unsafe extern "system" fn(*mut c_void, *mut NvEncCreateBitstreamBuffer) -> u32;
type PfnDestroyBitstream = unsafe extern "system" fn(*mut c_void, *mut c_void) -> u32;
type PfnEncodePicture = unsafe extern "system" fn(*mut c_void, *mut NvEncPicParams) -> u32;
type PfnLockBitstream = unsafe extern "system" fn(*mut c_void, *mut NvEncLockBitstream) -> u32;
type PfnUnlockBitstream = unsafe extern "system" fn(*mut c_void, *mut c_void) -> u32;
type PfnMapInputResource = unsafe extern "system" fn(*mut c_void, *mut NvEncMapInputResource) -> u32;
type PfnUnmapInputResource = unsafe extern "system" fn(*mut c_void, *mut c_void) -> u32;
type PfnDestroyEncoder = unsafe extern "system" fn(*mut c_void) -> u32;
type PfnOpenSessionEx =
    unsafe extern "system" fn(*mut NvEncOpenEncodeSessionExParams, *mut *mut c_void) -> u32;
type PfnRegisterResource = unsafe extern "system" fn(*mut c_void, *mut NvEncRegisterResource) -> u32;
type PfnUnregisterResource = unsafe extern "system" fn(*mut c_void, *mut c_void) -> u32;
type PfnReconfigureEncoder =
    unsafe extern "system" fn(*mut c_void, *mut NvEncReconfigureParams) -> u32;

#[repr(C)]
#[derive(Clone, Copy)]
pub struct NvEncodeApiFunctionList {
    pub version: u32,
    pub reserved: u32,
    pub nv_enc_open_encode_session: *mut c_void,
    pub nv_enc_get_encode_guid_count: *mut c_void,
    pub nv_enc_get_encode_profile_guid_count: *mut c_void,
    pub nv_enc_get_encode_profile_guids: *mut c_void,
    pub nv_enc_get_encode_guids: *mut c_void,
    pub nv_enc_get_input_format_count: *mut c_void,
    pub nv_enc_get_input_formats: *mut c_void,
    pub nv_enc_get_encode_caps: Option<PfnGetEncodeCaps>,
    pub nv_enc_get_encode_preset_count: *mut c_void,
    pub nv_enc_get_encode_preset_guids: *mut c_void,
    pub nv_enc_get_encode_preset_config: Option<PfnGetPresetConfig>,
    pub nv_enc_initialize_encoder: Option<PfnInitEncoder>,
    pub nv_enc_create_input_buffer: *mut c_void,
    pub nv_enc_destroy_input_buffer: *mut c_void,
    pub nv_enc_create_bitstream_buffer: Option<PfnCreateBitstream>,
    pub nv_enc_destroy_bitstream_buffer: Option<PfnDestroyBitstream>,
    pub nv_enc_encode_picture: Option<PfnEncodePicture>,
    pub nv_enc_lock_bitstream: Option<PfnLockBitstream>,
    pub nv_enc_unlock_bitstream: Option<PfnUnlockBitstream>,
    pub nv_enc_lock_input_buffer: *mut c_void,
    pub nv_enc_unlock_input_buffer: *mut c_void,
    pub nv_enc_get_encode_stats: *mut c_void,
    pub nv_enc_get_sequence_params: *mut c_void,
    pub nv_enc_register_async_event: *mut c_void,
    pub nv_enc_unregister_async_event: *mut c_void,
    pub nv_enc_map_input_resource: Option<PfnMapInputResource>,
    pub nv_enc_unmap_input_resource: Option<PfnUnmapInputResource>,
    pub nv_enc_destroy_encoder: Option<PfnDestroyEncoder>,
    pub nv_enc_invalidate_ref_frames: *mut c_void,
    pub nv_enc_open_encode_session_ex: Option<PfnOpenSessionEx>,
    pub nv_enc_register_resource: Option<PfnRegisterResource>,
    pub nv_enc_unregister_resource: Option<PfnUnregisterResource>,
    pub nv_enc_reconfigure_encoder: Option<PfnReconfigureEncoder>,
    pub reserved1: *mut c_void,
    pub nv_enc_create_mv_buffer: *mut c_void,
    pub nv_enc_destroy_mv_buffer: *mut c_void,
    pub nv_enc_run_motion_estimation_only: *mut c_void,
    pub nv_enc_get_last_error_string: *mut c_void,
    pub nv_enc_set_io_cuda_streams: *mut c_void,
    pub nv_enc_get_encode_preset_config_ex: Option<PfnGetPresetConfigEx>,
    pub nv_enc_get_sequence_param_ex: *mut c_void,
    pub nv_enc_restore_encoder_state: *mut c_void,
    pub nv_enc_lookahead_picture: *mut c_void,
    pub reserved2: [*mut c_void; 275],
}

#[derive(Clone, Copy)]
struct NvencLibrary {
    _module: HMODULE,
    api_version: u32,
    create: PfnCreateInstance,
    fns: NvEncodeApiFunctionList,
}

unsafe impl Send for NvencLibrary {}
unsafe impl Sync for NvencLibrary {}

static NVENC_LIB: OnceLock<Option<NvencLibrary>> = OnceLock::new();

fn load_nvenc_library() -> Option<&'static NvencLibrary> {
    NVENC_LIB
        .get_or_init(|| unsafe {
            let Ok(module) = LoadLibraryW(w!("nvEncodeAPI64.dll")) else {
                return None;
            };
            let Some(get_max) = GetProcAddress(module, PCSTR(b"NvEncodeAPIGetMaxSupportedVersion\0".as_ptr())) else {
                return None;
            };
            let Some(create_inst) = GetProcAddress(module, PCSTR(b"NvEncodeAPICreateInstance\0".as_ptr())) else {
                return None;
            };
            let get_max: PfnGetMaxSupportedVersion = std::mem::transmute(get_max);
            let create: PfnCreateInstance = std::mem::transmute(create_inst);

            let mut max_ver = 0u32;
            if get_max(&mut max_ver) != NV_ENC_SUCCESS {
                return None;
            }
            let max_major = max_ver >> 4;
            let max_minor = max_ver & 0x0f;
            if max_major < NVENCAPI_MAJOR_VERSION {
                return None;
            }
            let api_version = if max_major > NVENCAPI_MAJOR_VERSION || max_minor >= NVENCAPI_MINOR_VERSION {
                nvenc_api_version(NVENCAPI_MAJOR_VERSION, NVENCAPI_MINOR_VERSION)
            } else {
                nvenc_api_version(NVENCAPI_MAJOR_VERSION, 0)
            };

            let fns = nvenc_functions(create, api_version).ok()?;
            Some(NvencLibrary {
                _module: module,
                api_version,
                create,
                fns,
            })
        })
        .as_ref()
}

/// Asks the driver for its functions, which also tells it the version that this
/// program means. It keeps one version for the whole process, the last one told.
fn nvenc_functions(create: PfnCreateInstance, api_version: u32) -> Result<NvEncodeApiFunctionList, Error> {
    let mut fns: NvEncodeApiFunctionList = unsafe { std::mem::zeroed() };
    fns.version = nvenc_struct_version(api_version, 2);
    match unsafe { create(&mut fns) } {
        NV_ENC_SUCCESS => Ok(fns),
        st => Err(Error::other(format!("NvEncodeAPICreateInstance failed: {st}"))),
    }
}

/// Reports whether this computer has a driver that could make pictures.
pub fn has_nvenc() -> bool {
    load_nvenc_library().is_some()
}

/// Returns what a single picture may take at most: the time of two pictures, so
/// that none holds up those behind it, and never less than a coarse one needs.
pub fn largest_picture_bits(bps: u32, fps: u32) -> u32 {
    (bps / fps.max(1)).saturating_mul(2).max(120_000)
}

pub fn vpp_to_nvenc_format(fmt: VppOutputFormat) -> u32 {
    match fmt {
        VppOutputFormat::Nv12 => NV_ENC_BUFFER_FORMAT_NV12,
        VppOutputFormat::Bgra => NV_ENC_BUFFER_FORMAT_ARGB,
        VppOutputFormat::Ayuv => NV_ENC_BUFFER_FORMAT_AYUV,
        VppOutputFormat::P010 => NV_ENC_BUFFER_FORMAT_YUV420_10BIT,
    }
}

pub struct NvencEncoder {
    lib: &'static NvencLibrary,
    encoder: *mut c_void,
    bitstream_buf: *mut c_void,
    /// The texture it reads and what NVENC calls it. Kept, so that no other
    /// texture gets the same address meanwhile.
    registered: Option<(ID3D11Texture2D, *mut c_void, u32, u32, u32)>,
    codec: Codec,
    width: u32,
    height: u32,
    fps: u32,
    bitrate_bps: u32,
    config: NvEncConfig,
    init_params: NvEncInitializeParams,
    converter: AnnexBConverter,
    frame_idx: u32,
    last_qp: Option<u32>,
}

unsafe impl Send for NvencEncoder {}

impl Drop for NvencEncoder {
    fn drop(&mut self) {
        unsafe {
            if let Some((_, reg_ptr, _, _, _)) = self.registered.take() {
                if let Some(unreg) = self.lib.fns.nv_enc_unregister_resource {
                    let _ = unreg(self.encoder, reg_ptr);
                }
            }
            if !self.bitstream_buf.is_null() {
                if let Some(destroy_bs) = self.lib.fns.nv_enc_destroy_bitstream_buffer {
                    let _ = destroy_bs(self.encoder, self.bitstream_buf);
                }
                self.bitstream_buf = std::ptr::null_mut();
            }
            if !self.encoder.is_null() {
                if let Some(destroy_enc) = self.lib.fns.nv_enc_destroy_encoder {
                    let _ = destroy_enc(self.encoder);
                }
                self.encoder = std::ptr::null_mut();
            }
        }
    }
}

impl NvencEncoder {
    pub fn try_open(
        device: &ID3D11Device,
        codec: Codec,
        width: u32,
        height: u32,
        fps: u32,
        bitrate_bps: u32,
        chroma444: bool,
        hdr: bool,
    ) -> Result<Self, Error> {
        let lib = load_nvenc_library().ok_or_else(|| Error::other("nvEncodeAPI64.dll unavailable"))?;
        let codec_guid = match codec {
            Codec::CodecHEVC => NV_ENC_CODEC_HEVC_GUID,
            Codec::CodecH264 => NV_ENC_CODEC_H264_GUID,
            _ => return Err(Error::other("NVENC supports H.264 and HEVC only")),
        };
        let open_ex = lib
            .fns
            .nv_enc_open_encode_session_ex
            .ok_or_else(|| Error::other("nvEncOpenEncodeSessionEx missing"))?;
        let mut open_params: NvEncOpenEncodeSessionExParams = unsafe { std::mem::zeroed() };
        open_params.version = nvenc_struct_version(lib.api_version, 1);
        open_params.device_type = NV_ENC_DEVICE_TYPE_DIRECTX;
        open_params.device = device.as_raw();
        open_params.api_version = lib.api_version;

        let mut encoder: *mut c_void = std::ptr::null_mut();
        let mut st = NV_ENC_ERR_INVALID_VERSION;
        for _ in 0..3 {
            // Windows' own encoder, which makes light videos in this process,
            // tells the driver another version, and may do so in between.
            nvenc_functions(lib.create, lib.api_version)?;
            st = unsafe { open_ex(&mut open_params, &mut encoder) };
            if st != NV_ENC_ERR_INVALID_VERSION {
                break;
            }
        }
        if st != NV_ENC_SUCCESS || encoder.is_null() {
            return Err(Error::other(format!("nvEncOpenEncodeSessionEx failed: {st}")));
        }

        let mut guard = NvencGuard {
            lib,
            encoder,
            bitstream_buf: std::ptr::null_mut(),
        };

        if chroma444 && !guard.query_cap(codec_guid, NV_ENC_CAPS_SUPPORT_YUV444_ENCODE) {
            return Err(Error::other("NVENC GPU lacks YUV 4:4:4 support"));
        }
        if hdr && matches!(codec, Codec::CodecHEVC) && !guard.query_cap(codec_guid, NV_ENC_CAPS_SUPPORT_10BIT_ENCODE) {
            return Err(Error::other("NVENC GPU lacks 10-bit HEVC HDR support"));
        }

        let mut config = guard.load_preset_config(codec_guid)?;
        let clamped_bps = bitrate_bps.clamp(600_000, 60_000_000);
        let vbv = largest_picture_bits(clamped_bps, fps);

        config.version = nvenc_struct_version(lib.api_version, 8) | (1u32 << 31);
        // Nothing on the way to a viewer is lost for good, so only the first
        // picture and one a viewer asks for are full ones.
        config.gop_length = NVENC_INFINITE_GOPLENGTH;
        config.frame_interval_p = 1; // IPP zero-B-frame structure
        config.frame_field_mode = NV_ENC_PARAMS_FRAME_FIELD_MODE_FRAME;
        config.rc_params.version = nvenc_struct_version(lib.api_version, 1);
        config.rc_params.rate_control_mode = NV_ENC_PARAMS_RC_CBR;
        config.rc_params.average_bit_rate = clamped_bps;
        config.rc_params.max_bit_rate = clamped_bps;
        config.rc_params.vbv_buffer_size = vbv;
        config.rc_params.vbv_initial_delay = vbv;
        config.rc_params.low_delay_key_frame_scale = 1;
        config.rc_params.bit_fields |= 1 << 9; // zeroReorderDelay = 1

        let vui = build_vui_parameters(hdr);
        if matches!(codec, Codec::CodecHEVC) {
            config.profile_guid = if chroma444 {
                NV_ENC_HEVC_PROFILE_FREXT_GUID
            } else if hdr {
                NV_ENC_HEVC_PROFILE_MAIN10_GUID
            } else {
                NV_ENC_HEVC_PROFILE_MAIN_GUID
            };
            unsafe {
                let hevc = &mut config.encode_codec_config.hevc_config;
                let chroma_idc = if chroma444 { 3u32 } else { 1u32 };
                let bit_depth_m8 = if hdr && !chroma444 { 2u32 } else { 0u32 };
                hevc.bit_fields = (hevc.bit_fields & !((1 << 6) | (0x3 << 9) | (0x7 << 11)))
                    | (1 << 7) // repeatSPSPPS
                    | (chroma_idc << 9)
                    | (bit_depth_m8 << 11);
                hevc.idr_period = NVENC_INFINITE_GOPLENGTH;
                hevc.hevc_vui_parameters = vui;
            }
        } else {
            config.profile_guid = if chroma444 {
                NV_ENC_H264_PROFILE_HIGH_444_GUID
            } else {
                NV_ENC_H264_PROFILE_HIGH_GUID
            };
            unsafe {
                let h264 = &mut config.encode_codec_config.h264_config;
                h264.bit_fields = (h264.bit_fields & !(1 << 7)) | (1 << 12); // repeatSPSPPS
                h264.idr_period = NVENC_INFINITE_GOPLENGTH;
                h264.chroma_format_idc = if chroma444 { 3 } else { 1 };
                h264.h264_vui_parameters = vui;
            }
        }

        let mut init_params: NvEncInitializeParams = unsafe { std::mem::zeroed() };
        init_params.version = nvenc_struct_version(lib.api_version, 6) | (1u32 << 31);
        init_params.encode_guid = codec_guid;
        init_params.preset_guid = NV_ENC_PRESET_P4_GUID;
        init_params.encode_width = width;
        init_params.encode_height = height;
        init_params.dar_width = width;
        init_params.dar_height = height;
        init_params.frame_rate_num = fps.clamp(1, 144);
        init_params.frame_rate_den = 1;
        init_params.enable_encode_async = 0;
        // `NV_ENC_PIC_FLAG_FORCEIDR` in NVENC requires `enablePTD = 1`; with
        // `frameIntervalP = 1` and `zeroReorderDelay = 1` every frame encodes immediately
        // with zero B-frames and zero reordering delay.
        init_params.enable_ptd = 1;
        init_params.max_encode_width = width;
        init_params.max_encode_height = height;
        init_params.tuning_info = NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY;
        init_params.encode_config = &mut config;

        let init_fn = lib
            .fns
            .nv_enc_initialize_encoder
            .ok_or_else(|| Error::other("nvEncInitializeEncoder missing"))?;
        let st = unsafe { init_fn(encoder, &mut init_params) };
        if st != NV_ENC_SUCCESS {
            return Err(Error::other(format!("nvEncInitializeEncoder failed: {st}")));
        }

        let create_bs = lib
            .fns
            .nv_enc_create_bitstream_buffer
            .ok_or_else(|| Error::other("nvEncCreateBitstreamBuffer missing"))?;
        let mut bs_req: NvEncCreateBitstreamBuffer = unsafe { std::mem::zeroed() };
        bs_req.version = nvenc_struct_version(lib.api_version, 1);
        let st = unsafe { create_bs(encoder, &mut bs_req) };
        if st != NV_ENC_SUCCESS || bs_req.bitstream_buffer.is_null() {
            return Err(Error::other(format!("nvEncCreateBitstreamBuffer failed: {st}")));
        }
        guard.bitstream_buf = bs_req.bitstream_buffer;

        init_params.encode_config = std::ptr::null_mut();
        let enc = NvencEncoder {
            lib,
            encoder: guard.encoder,
            bitstream_buf: guard.bitstream_buf,
            registered: None,
            codec,
            width,
            height,
            fps: fps.clamp(1, 144),
            bitrate_bps: clamped_bps,
            config,
            init_params,
            converter: AnnexBConverter::default(),
            frame_idx: 0,
            last_qp: None,
        };
        std::mem::forget(guard);
        Ok(enc)
    }

    /// Returns the average quantizer of the last picture.
    pub fn last_qp(&self) -> Option<u32> {
        self.last_qp
    }

    pub fn reconfigure_bitrate(&mut self, new_bps: u32) -> Result<(), Error> {
        let clamped = new_bps.clamp(600_000, 60_000_000);
        if clamped == self.bitrate_bps {
            return Ok(());
        }
        let Some(reconf_fn) = self.lib.fns.nv_enc_reconfigure_encoder else {
            return Err(Error::other("nvEncReconfigureEncoder missing"));
        };
        let vbv = largest_picture_bits(clamped, self.fps);
        self.config.rc_params.average_bit_rate = clamped;
        self.config.rc_params.max_bit_rate = clamped;
        self.config.rc_params.vbv_buffer_size = vbv;
        self.config.rc_params.vbv_initial_delay = vbv;

        let mut cfg_copy = self.config;
        let mut init_copy = self.init_params;
        init_copy.encode_config = &mut cfg_copy;

        let mut reconf: NvEncReconfigureParams = unsafe { std::mem::zeroed() };
        reconf.version = nvenc_struct_version(self.lib.api_version, 1) | (1u32 << 31);
        reconf.re_init_encode_params = init_copy;
        let st = unsafe { reconf_fn(self.encoder, &mut reconf) };
        if st != NV_ENC_SUCCESS {
            return Err(Error::other(format!("nvEncReconfigureEncoder failed: {st}")));
        }
        self.bitrate_bps = clamped;
        Ok(())
    }

    fn ensure_registered_texture(
        &mut self,
        tex: &ID3D11Texture2D,
        nv_fmt: u32,
    ) -> Result<*mut c_void, Error> {
        let raw_tex = tex.as_raw();
        if let Some((cached, reg_ptr, w, h, fmt)) = &self.registered {
            if cached.as_raw() == raw_tex && *w == self.width && *h == self.height && *fmt == nv_fmt {
                return Ok(*reg_ptr);
            }
            if let Some(unreg) = self.lib.fns.nv_enc_unregister_resource {
                unsafe {
                    let _ = unreg(self.encoder, *reg_ptr);
                }
            }
            self.registered = None;
        }

        let reg_fn = self
            .lib
            .fns
            .nv_enc_register_resource
            .ok_or_else(|| Error::other("nvEncRegisterResource missing"))?;
        let mut reg: NvEncRegisterResource = unsafe { std::mem::zeroed() };
        reg.version = nvenc_struct_version(self.lib.api_version, 4);
        reg.resource_type = NV_ENC_INPUT_RESOURCE_TYPE_DIRECTX;
        reg.width = self.width;
        reg.height = self.height;
        reg.pitch = 0;
        reg.sub_resource_index = 0;
        reg.resource_to_register = raw_tex;
        reg.buffer_format = nv_fmt;
        reg.buffer_usage = NV_ENC_INPUT_IMAGE;

        let st = unsafe { reg_fn(self.encoder, &mut reg) };
        if st != NV_ENC_SUCCESS || reg.registered_resource.is_null() {
            return Err(Error::other(format!("nvEncRegisterResource failed: {st}")));
        }
        self.registered = Some((tex.clone(), reg.registered_resource, self.width, self.height, nv_fmt));
        Ok(reg.registered_resource)
    }

    pub fn encode_texture(
        &mut self,
        tex: &ID3D11Texture2D,
        nv_fmt: u32,
        pts_micros: i64,
        force_idr: bool,
    ) -> Result<Option<Frame>, Error> {
        let reg_ptr = self.ensure_registered_texture(tex, nv_fmt)?;
        let map_fn = self
            .lib
            .fns
            .nv_enc_map_input_resource
            .ok_or_else(|| Error::other("nvEncMapInputResource missing"))?;
        let unmap_fn = self
            .lib
            .fns
            .nv_enc_unmap_input_resource
            .ok_or_else(|| Error::other("nvEncUnmapInputResource missing"))?;
        let encode_fn = self
            .lib
            .fns
            .nv_enc_encode_picture
            .ok_or_else(|| Error::other("nvEncEncodePicture missing"))?;
        let lock_fn = self
            .lib
            .fns
            .nv_enc_lock_bitstream
            .ok_or_else(|| Error::other("nvEncLockBitstream missing"))?;
        let unlock_fn = self
            .lib
            .fns
            .nv_enc_unlock_bitstream
            .ok_or_else(|| Error::other("nvEncUnlockBitstream missing"))?;

        let mut map: NvEncMapInputResource = unsafe { std::mem::zeroed() };
        map.version = nvenc_struct_version(self.lib.api_version, 4);
        map.registered_resource = reg_ptr;
        let st = unsafe { map_fn(self.encoder, &mut map) };
        if st != NV_ENC_SUCCESS || map.mapped_resource.is_null() {
            return Err(Error::other(format!("nvEncMapInputResource failed: {st}")));
        }

        let encode_res = (|| {
            let mut pic: NvEncPicParams = unsafe { std::mem::zeroed() };
            pic.version = nvenc_struct_version(self.lib.api_version, 6) | (1u32 << 31);
            pic.input_width = self.width;
            pic.input_height = self.height;
            pic.input_pitch = self.width;
            pic.frame_idx = self.frame_idx;
            self.frame_idx = self.frame_idx.wrapping_add(1);
            pic.input_time_stamp = pts_micros.max(0) as u64;
            pic.input_duration = (1_000_000 / self.fps.max(1) as u64).max(1);
            pic.input_buffer = map.mapped_resource;
            pic.output_bitstream = self.bitstream_buf;
            pic.buffer_fmt = if map.mapped_buffer_fmt != 0 {
                map.mapped_buffer_fmt
            } else {
                nv_fmt
            };
            pic.picture_struct = NV_ENC_PIC_STRUCT_FRAME;
            if force_idr {
                pic.encode_pic_flags = NV_ENC_PIC_FLAG_FORCEIDR | NV_ENC_PIC_FLAG_OUTPUT_SPSPPS;
            }

            let st = unsafe { encode_fn(self.encoder, &mut pic) };
            if st != NV_ENC_SUCCESS {
                return Err(Error::other(format!("nvEncEncodePicture failed: {st}")));
            }

            let mut lock: NvEncLockBitstream = unsafe { std::mem::zeroed() };
            lock.version = nvenc_struct_version(self.lib.api_version, 1) | (1u32 << 31);
            lock.output_bitstream = self.bitstream_buf;
            let st = unsafe { lock_fn(self.encoder, &mut lock) };
            if st != NV_ENC_SUCCESS {
                return Err(Error::other(format!("nvEncLockBitstream failed: {st}")));
            }
            let bytes = if !lock.bitstream_buffer_ptr.is_null() && lock.bitstream_size_in_bytes > 0 {
                unsafe {
                    std::slice::from_raw_parts(
                        lock.bitstream_buffer_ptr as *const u8,
                        lock.bitstream_size_in_bytes as usize,
                    )
                }
                .to_vec()
            } else {
                Vec::new()
            };
            let is_idr = lock.picture_type == NV_ENC_PIC_TYPE_IDR;
            self.last_qp = Some(lock.frame_avg_qp);
            unsafe {
                let _ = unlock_fn(self.encoder, self.bitstream_buf);
            }
            if bytes.is_empty() {
                return Ok(None);
            }
            let au = self.converter.convert(&self.codec, &bytes, is_idr);
            if au.data.is_empty() {
                return Ok(None);
            }
            Ok(Some(Frame {
                data: au.data,
                codec: self.codec,
                keyframe: au.keyframe,
                width: self.width as i64,
                height: self.height as i64,
                pts_micros,
                avcc: au.config,
                capture_delay_us: 0,
                encode_delay_us: 0,
            }))
        })();

        unsafe {
            let _ = unmap_fn(self.encoder, map.mapped_resource);
        }
        encode_res
    }
}

struct NvencGuard {
    lib: &'static NvencLibrary,
    encoder: *mut c_void,
    bitstream_buf: *mut c_void,
}

impl Drop for NvencGuard {
    fn drop(&mut self) {
        unsafe {
            if !self.bitstream_buf.is_null() {
                if let Some(f) = self.lib.fns.nv_enc_destroy_bitstream_buffer {
                    let _ = f(self.encoder, self.bitstream_buf);
                }
            }
            if !self.encoder.is_null() {
                if let Some(f) = self.lib.fns.nv_enc_destroy_encoder {
                    let _ = f(self.encoder);
                }
            }
        }
    }
}

impl NvencGuard {
    fn query_cap(&self, codec_guid: GUID, cap: u32) -> bool {
        let Some(f) = self.lib.fns.nv_enc_get_encode_caps else {
            return false;
        };
        let mut param: NvEncCapsParam = unsafe { std::mem::zeroed() };
        param.version = nvenc_struct_version(self.lib.api_version, 1);
        param.caps_to_query = cap;
        let mut val = 0i32;
        unsafe { f(self.encoder, codec_guid, &mut param, &mut val) == NV_ENC_SUCCESS && val > 0 }
    }

    fn load_preset_config(&self, codec_guid: GUID) -> Result<NvEncConfig, Error> {
        let mut preset: NvEncPresetConfig = unsafe { std::mem::zeroed() };
        preset.version = nvenc_struct_version(self.lib.api_version, 4) | (1u32 << 31);
        // Without the version inside, the driver refuses every request.
        preset.preset_cfg.version = nvenc_struct_version(self.lib.api_version, 8) | (1u32 << 31);
        if let Some(ex) = self.lib.fns.nv_enc_get_encode_preset_config_ex {
            let st = unsafe {
                ex(
                    self.encoder,
                    codec_guid,
                    NV_ENC_PRESET_P4_GUID,
                    NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY,
                    &mut preset,
                )
            };
            if st == NV_ENC_SUCCESS {
                return Ok(preset.preset_cfg);
            }
        }
        if let Some(legacy) = self.lib.fns.nv_enc_get_encode_preset_config {
            let st = unsafe { legacy(self.encoder, codec_guid, NV_ENC_PRESET_P4_GUID, &mut preset) };
            if st == NV_ENC_SUCCESS {
                return Ok(preset.preset_cfg);
            }
        }
        Err(Error::other("nvEncGetEncodePresetConfigEx failed"))
    }
}

fn build_vui_parameters(hdr: bool) -> NvEncConfigVuiParameters {
    let mut vui: NvEncConfigVuiParameters = unsafe { std::mem::zeroed() };
    vui.video_signal_type_present_flag = 1;
    vui.video_format = 5; // Unspecified
    vui.colour_description_present_flag = 1;
    if hdr {
        vui.video_full_range_flag = 0; // Studio range for P010 HDR10
        vui.colour_primaries = 9; // BT.2020
        vui.transfer_characteristics = 16; // SMPTE ST 2084 (PQ)
        vui.colour_matrix = 9; // BT.2020 non-constant luminance
    } else {
        vui.video_full_range_flag = 1;
        vui.colour_primaries = 1; // BT.709
        vui.transfer_characteristics = 1; // BT.709
        vui.colour_matrix = 1; // BT.709
    }
    vui
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::mem::{offset_of, size_of};

    #[test]
    fn nvenc_struct_sizes_match_sdk_12_1_win64_abi() {
        assert_eq!(size_of::<NvEncRcParams>(), 128);
        assert_eq!(size_of::<NvEncConfigVuiParameters>(), 112);
        assert_eq!(size_of::<NvEncConfigH264>(), 1792);
        assert_eq!(size_of::<NvEncConfigHevc>(), 1560);
        assert_eq!(size_of::<NvEncCodecConfig>(), 1792);
        assert_eq!(size_of::<NvEncConfig>(), 3584);
        assert_eq!(size_of::<NvEncInitializeParams>(), 1808);
        assert_eq!(size_of::<NvEncReconfigureParams>(), 1824);
        assert_eq!(size_of::<NvEncPresetConfig>(), 5128);
        assert_eq!(size_of::<NvEncCodecPicParams>(), 1552);
        assert_eq!(size_of::<NvEncPicParams>(), 3360);
        assert_eq!(size_of::<NvEncLockBitstream>(), 1552);
        assert_eq!(size_of::<NvEncRegisterResource>(), 1536);
        assert_eq!(size_of::<NvEncMapInputResource>(), 1544);
        assert_eq!(size_of::<NvEncCreateBitstreamBuffer>(), 776);
        assert_eq!(size_of::<NvEncOpenEncodeSessionExParams>(), 1552);
        assert_eq!(size_of::<NvEncodeApiFunctionList>(), 2552);
    }

    #[test]
    fn nvenc_field_offsets_match_sdk_12_1_win64_abi() {
        assert_eq!(offset_of!(NvEncConfig, encode_codec_config), 168);
        assert_eq!(offset_of!(NvEncInitializeParams, encode_config), 88);
        assert_eq!(offset_of!(NvEncInitializeParams, tuning_info), 136);
        assert_eq!(offset_of!(NvEncReconfigureParams, re_init_encode_params), 8);
        assert_eq!(offset_of!(NvEncPresetConfig, preset_cfg), 8);
        assert_eq!(offset_of!(NvEncPicParams, input_buffer), 40);
        assert_eq!(offset_of!(NvEncPicParams, output_bitstream), 48);
        assert_eq!(offset_of!(NvEncPicParams, codec_pic_params), 80);
        assert_eq!(offset_of!(NvEncLockBitstream, bitstream_size_in_bytes), 36);
        assert_eq!(offset_of!(NvEncLockBitstream, output_time_stamp), 40);
        assert_eq!(offset_of!(NvEncLockBitstream, bitstream_buffer_ptr), 56);
        assert_eq!(offset_of!(NvEncLockBitstream, picture_type), 64);
        assert_eq!(offset_of!(NvEncRegisterResource, resource_to_register), 24);
        assert_eq!(offset_of!(NvEncRegisterResource, registered_resource), 32);
        assert_eq!(offset_of!(NvEncOpenEncodeSessionExParams, device), 8);
        assert_eq!(offset_of!(NvEncOpenEncodeSessionExParams, api_version), 24);
        assert_eq!(offset_of!(NvEncodeApiFunctionList, nv_enc_open_encode_session_ex), 240);
        assert_eq!(offset_of!(NvEncodeApiFunctionList, nv_enc_reconfigure_encoder), 264);
        assert_eq!(offset_of!(NvEncodeApiFunctionList, nv_enc_get_encode_preset_config_ex), 320);
        assert_eq!(offset_of!(NvEncodeApiFunctionList, nv_enc_lookahead_picture), 344);
    }

    #[test]
    fn a_picture_takes_the_time_of_two_at_most() {
        assert_eq!(largest_picture_bits(12_000_000, 60), 400_000);
        assert_eq!(largest_picture_bits(1_500_000, 60), 120_000);
        assert_eq!(largest_picture_bits(12_000_000, 0), 24_000_000);
    }

    #[test]
    fn nvenc_version_macros_and_buffer_formats() {
        assert_eq!(NVENCAPI_VERSION, 0x0100_000C);
        assert_eq!(
            nvenc_struct_version(NVENCAPI_VERSION, 8) | (1u32 << 31),
            0xF108_000C
        );
        assert_eq!(vpp_to_nvenc_format(VppOutputFormat::Nv12), NV_ENC_BUFFER_FORMAT_NV12);
        assert_eq!(vpp_to_nvenc_format(VppOutputFormat::Bgra), NV_ENC_BUFFER_FORMAT_ARGB);
        assert_eq!(vpp_to_nvenc_format(VppOutputFormat::Ayuv), NV_ENC_BUFFER_FORMAT_AYUV);
        assert_eq!(
            vpp_to_nvenc_format(VppOutputFormat::P010),
            NV_ENC_BUFFER_FORMAT_YUV420_10BIT
        );
    }
}
