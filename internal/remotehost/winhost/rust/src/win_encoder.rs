use crate::annexb::AnnexBConverter;
use crate::mygo::{Codec, Error, Frame};
use crate::win_d3d_vpp::{
    create_dxgi_device_manager, create_video_d3d11_device, select_vpp_output_format,
    D3dVideoProcessor, VppOutputFormat,
};
use crate::win_nvenc::{vpp_to_nvenc_format, NvencEncoder};
use crate::win_wic::ensure_com;
use std::collections::HashMap;
use std::ffi::c_void;
use std::mem::ManuallyDrop;
use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::sync::{Arc, Mutex, OnceLock};

use windows::core::{Interface, GUID};
use windows::Win32::Graphics::Direct3D11::{
    ID3D11Device, ID3D11DeviceContext, ID3D11Resource, ID3D11Texture2D,
    D3D11_CPU_ACCESS_READ, D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ, D3D11_TEXTURE2D_DESC,
    D3D11_USAGE_STAGING,
};
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_COLOR_SPACE_TYPE, DXGI_FORMAT, DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_SAMPLE_DESC,
};
use windows::Win32::Media::MediaFoundation::{
    eAVEncH264VProfile_444, eAVEncH264VProfile_High, eAVEncH265VProfile_Main_420_10,
    eAVEncH265VProfile_Main_420_8, eAVEncH265VProfile_Main_444_8, CODECAPI_AVEncCommonMeanBitRate,
    CODECAPI_AVEncMPVDefaultBPictureCount, CODECAPI_AVEncMPVGOPSize,
    CODECAPI_AVEncVideoForceKeyFrame, CODECAPI_AVLowLatencyMode, ICodecAPI, IMFActivate,
    IMFDXGIDeviceManager, IMFMediaEventGenerator, IMFSample, IMFTransform,
    MFCreateDXGISurfaceBuffer, MFCreateMediaType, MFCreateMemoryBuffer, MFCreateSample,
    MFMediaType_Video, MFNominalRange_0_255, MFNominalRange_16_235, MFStartup, MFTEnumEx,
    MFVideoFormat_AYUV, MFVideoFormat_H264, MFVideoFormat_HEVC, MFVideoFormat_NV12,
    MFVideoFormat_P010, MFVideoInterlace_Progressive, MFVideoPrimaries_BT2020,
    MFVideoTransFunc_2084, MFVideoTransferMatrix_BT2020_10, MFVideoTransferMatrix_BT709,
    MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_ASYNCMFT, MFT_ENUM_FLAG_HARDWARE,
    MFT_ENUM_FLAG_LOCALMFT, MFT_ENUM_FLAG_SORTANDFILTER, MFT_ENUM_FLAG_SYNCMFT,
    MFT_MESSAGE_COMMAND_DRAIN, MFT_MESSAGE_COMMAND_FLUSH, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,
    MFT_MESSAGE_NOTIFY_END_OF_STREAM, MFT_MESSAGE_NOTIFY_START_OF_STREAM,
    MFT_MESSAGE_SET_D3D_MANAGER, MFT_OUTPUT_DATA_BUFFER, MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES,
    MFT_OUTPUT_STREAM_PROVIDES_SAMPLES, MFT_REGISTER_TYPE_INFO, METransformHaveOutput,
    METransformNeedInput, MFSTARTUP_NOSOCKET, MF_E_NOTACCEPTING, MF_E_TRANSFORM_NEED_MORE_INPUT,
    MF_E_TRANSFORM_STREAM_CHANGE, MF_MT_AVG_BITRATE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE,
    MF_MT_INTERLACE_MODE, MF_MT_MAJOR_TYPE, MF_MT_MPEG2_PROFILE, MF_MT_PIXEL_ASPECT_RATIO,
    MF_MT_SUBTYPE, MF_MT_TRANSFER_FUNCTION, MF_MT_VIDEO_NOMINAL_RANGE, MF_MT_VIDEO_PRIMARIES,
    MF_MT_YUV_MATRIX, MF_SA_D3D11_AWARE, MF_TRANSFORM_ASYNC, MF_TRANSFORM_ASYNC_UNLOCK,
    MF_VERSION, MEDIA_EVENT_GENERATOR_GET_EVENT_FLAGS,
};
use windows::Win32::System::Com::CoTaskMemFree;
use windows::Win32::System::Variant::VARIANT;

static MF_INIT: OnceLock<Result<(), String>> = OnceLock::new();

pub fn ensure_mf() -> Result<(), Error> {
    let res = MF_INIT.get_or_init(|| unsafe {
        ensure_com();
        MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET).map_err(|e| format!("MFStartup: {e}"))
    });
    match res {
        Ok(()) => Ok(()),
        Err(msg) => Err(Error::other(msg.clone())),
    }
}

fn pack_u32_pair(hi: u32, lo: u32) -> u64 {
    ((hi as u64) << 32) | (lo as u64)
}

pub fn initial_bitrate_bps(preset: &str, fps: u32, pending_bps: Option<i64>) -> u32 {
    let base_bps: u32 = if preset == "high" { 12_000_000 } else { 6_000_000 };
    let init_bps: u32 = if fps > 60 { (base_bps * 3) / 2 } else { base_bps };
    pending_bps
        .map(|b| b.clamp(600_000, 60_000_000) as u32)
        .unwrap_or(init_bps)
}

#[derive(Default)]
pub struct EncoderControl {
    force_keyframe: AtomicBool,
    pending_bitrate: AtomicI64,
    target_max_fps: AtomicI64,
    target_scale_milli: AtomicI64,
    stopped: AtomicBool,
}

impl EncoderControl {
    pub fn request_keyframe(&self) {
        self.force_keyframe.store(true, Ordering::Release);
    }

    pub fn take_keyframe(&self) -> bool {
        self.force_keyframe.swap(false, Ordering::AcqRel)
    }

    pub fn set_bitrate(&self, bps: i64) {
        if bps > 0 {
            self.pending_bitrate.store(bps, Ordering::Release);
        }
    }

    pub fn take_bitrate(&self) -> Option<i64> {
        let v = self.pending_bitrate.swap(0, Ordering::AcqRel);
        if v > 0 { Some(v) } else { None }
    }

    pub fn set_stream_limits(&self, bps: i64, max_fps: i64, scale: f64) {
        if bps > 0 {
            self.pending_bitrate.store(bps, Ordering::Release);
        }
        if max_fps > 0 {
            self.target_max_fps.store(max_fps.clamp(1, 144), Ordering::Release);
        }
        if scale > 0.0 && scale.is_finite() {
            let milli = (scale.clamp(0.25, 1.0) * 1000.0).round() as i64;
            self.target_scale_milli.store(milli, Ordering::Release);
        }
    }

    pub fn effective_fps(&self, base_fps: i64) -> u64 {
        let base = if base_fps > 0 { base_fps.clamp(1, 144) } else { 60 };
        let limit = self.target_max_fps.load(Ordering::Acquire);
        if limit > 0 {
            base.min(limit).clamp(1, 144) as u64
        } else {
            base as u64
        }
    }

    pub fn effective_scale(&self) -> f64 {
        let milli = self.target_scale_milli.load(Ordering::Acquire);
        if milli > 0 {
            (milli as f64 / 1000.0).clamp(0.25, 1.0)
        } else {
            1.0
        }
    }

    pub fn stop(&self) {
        self.stopped.store(true, Ordering::Release);
    }
}

#[derive(Default)]
pub struct EncoderRegistry {
    by_id: Mutex<HashMap<String, Arc<EncoderControl>>>,
}

impl EncoderRegistry {
    pub fn register(&self, id: String) -> Arc<EncoderControl> {
        let ctrl = Arc::new(EncoderControl::default());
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

    pub fn set_bitrate(&self, id: &str, bps: i64) {
        if let Some(c) = self.by_id.lock().unwrap().get(id) {
            c.set_bitrate(bps);
        }
    }

    pub fn set_stream_limits(&self, id: &str, bps: i64, max_fps: i64, scale: f64) {
        if let Some(c) = self.by_id.lock().unwrap().get(id) {
            c.set_stream_limits(bps, max_fps, scale);
        }
    }
}

#[derive(Clone)]
pub struct EncoderParams {
    pub requested: Codec,
    pub src_width: u32,
    pub src_height: u32,
    pub width: u32,
    pub height: u32,
    pub fps: u32,
    pub preset: String,
    pub chroma444: bool,
    pub hdr: bool,
    pub source_is_hdr: bool,
}

struct MftEncoder {
    codec: Codec,
    mft: IMFTransform,
    event_gen: Option<IMFMediaEventGenerator>,
    codec_api: Option<ICodecAPI>,
    _dxgi_mgr: Option<IMFDXGIDeviceManager>,
    d3d11_aware: bool,
    input_fmt: VppOutputFormat,
    provides_samples: bool,
    output_buf_size: u32,
    width: u32,
    height: u32,
    fps: u32,
    converter: AnnexBConverter,
    nv12_scratch: Vec<u8>,
    readback_staging: Option<(ID3D11Texture2D, u32, u32)>,
}

unsafe impl Send for MftEncoder {}

impl Drop for MftEncoder {
    fn drop(&mut self) {
        unsafe {
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN, 0);
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        }
    }
}

enum EncoderBackend {
    Nvenc(NvencEncoder),
    Mft(MftEncoder),
}

pub struct VideoEncoder {
    width: u32,
    height: u32,
    vpp: Option<D3dVideoProcessor>,
    backend: EncoderBackend,
}

unsafe impl Send for VideoEncoder {}

impl VideoEncoder {
    pub fn new_with_device(
        params: EncoderParams,
        control: &EncoderControl,
        shared_d3d: Option<(ID3D11Device, ID3D11DeviceContext)>,
    ) -> Result<Self, Error> {
        ensure_mf()?;
        let w = (params.width.max(16) + 1) & !1;
        let h = (params.height.max(16) + 1) & !1;
        let fps = params.fps.clamp(1, 144);
        let target_bps = initial_bitrate_bps(&params.preset, fps, control.take_bitrate());

        let owned_d3d = shared_d3d.or_else(|| create_video_d3d11_device().ok());
        let codecs_to_try: Vec<Codec> = if matches!(params.requested, Codec::CodecHEVC) {
            vec![Codec::CodecHEVC, Codec::CodecH264]
        } else {
            vec![Codec::CodecH264]
        };

        // 1. NVIDIA NVENC direct D3D11 zero-copy path (load nvEncodeAPI64.dll at runtime).
        if let Some((ref dev, ref ctx)) = owned_d3d {
            for &codec in &codecs_to_try {
                let want_hdr = params.hdr && params.source_is_hdr && matches!(codec, Codec::CodecHEVC);
                let out_fmt = select_vpp_output_format(params.chroma444, want_hdr, params.source_is_hdr, true);
                if let Ok(vpp) = D3dVideoProcessor::new(
                    dev.clone(),
                    ctx.clone(),
                    params.src_width.max(16),
                    params.src_height.max(16),
                    w,
                    h,
                    fps,
                    DXGI_FORMAT_B8G8R8A8_UNORM,
                    out_fmt,
                ) {
                    if let Ok(nv) = NvencEncoder::try_open(
                        dev,
                        codec,
                        w,
                        h,
                        fps,
                        target_bps,
                        params.chroma444,
                        want_hdr,
                    ) {
                        return Ok(Self {
                            width: w,
                            height: h,
                            vpp: Some(vpp),
                            backend: EncoderBackend::Nvenc(nv),
                        });
                    }
                }
            }
        }

        // 2. D3D11 VideoProcessor + MF_SA_D3D11_AWARE Hardware MFT, then CPU MFT fallback.
        let mut attempts: Vec<(Codec, bool, VppOutputFormat)> = Vec::new();
        for &codec in &codecs_to_try {
            let want_hdr = params.hdr && params.source_is_hdr && matches!(codec, Codec::CodecHEVC);
            if want_hdr {
                attempts.push((codec, true, VppOutputFormat::P010));
            }
            if params.chroma444 {
                attempts.push((codec, true, VppOutputFormat::Ayuv));
            }
            attempts.push((codec, true, VppOutputFormat::Nv12));
            attempts.push((codec, false, VppOutputFormat::Nv12));
        }

        let mut last_err = None;
        for (codec, hardware, fmt) in attempts {
            let d3d_dev = if hardware {
                owned_d3d.as_ref().map(|(d, _)| d.clone())
            } else {
                None
            };
            match unsafe {
                MftEncoder::try_open(
                    codec,
                    hardware,
                    fmt,
                    w,
                    h,
                    fps,
                    target_bps,
                    d3d_dev.as_ref(),
                )
            } {
                Ok(mft) => {
                    let vpp = if mft.d3d11_aware {
                        owned_d3d.as_ref().and_then(|(d, c)| {
                            D3dVideoProcessor::new(
                                d.clone(),
                                c.clone(),
                                params.src_width.max(16),
                                params.src_height.max(16),
                                w,
                                h,
                                fps,
                                DXGI_FORMAT_B8G8R8A8_UNORM,
                                fmt,
                            )
                            .ok()
                        })
                    } else {
                        None
                    };
                    return Ok(Self {
                        width: w,
                        height: h,
                        vpp,
                        backend: EncoderBackend::Mft(mft),
                    });
                }
                Err(e) => last_err = Some(e),
            }
        }
        Err(last_err.unwrap_or_else(|| Error::other("no Media Foundation video encoder available")))
    }

    pub fn width(&self) -> u32 {
        self.width
    }

    pub fn height(&self) -> u32 {
        self.height
    }

    pub fn encode_texture(
        &mut self,
        src_tex: &ID3D11Texture2D,
        src_w: u32,
        src_h: u32,
        src_fmt: DXGI_FORMAT,
        src_cs: DXGI_COLOR_SPACE_TYPE,
        pts_micros: i64,
        control: &EncoderControl,
    ) -> Result<Option<Frame>, Error> {
        let new_bps = control.take_bitrate();
        let force_idr = control.take_keyframe();

        match &mut self.backend {
            EncoderBackend::Nvenc(nv) => {
                if let Some(bps) = new_bps {
                    let _ = nv.reconfigure_bitrate(bps.clamp(600_000, 60_000_000) as u32);
                }
                let vpp = self
                    .vpp
                    .as_mut()
                    .ok_or_else(|| Error::other("VPP missing for NVENC"))?;
                let out_fmt = vpp.output_format();
                // Zero-copy pass-through when already matching BGRA target geometry for 4:4:4.
                let enc_tex = if out_fmt == VppOutputFormat::Bgra
                    && src_fmt == DXGI_FORMAT_B8G8R8A8_UNORM
                    && src_w == self.width
                    && src_h == self.height
                {
                    src_tex.clone()
                } else {
                    vpp.process_texture(src_tex, src_w, src_h, src_fmt, src_cs)?
                };
                let nv_fmt = vpp_to_nvenc_format(out_fmt);
                nv.encode_texture(&enc_tex, nv_fmt, pts_micros, force_idr)
            }
            EncoderBackend::Mft(mft) => {
                mft.apply_dynamic_controls(new_bps, force_idr);
                if mft.d3d11_aware {
                    if let Some(ref mut vpp) = self.vpp {
                        let out_tex = vpp.process_texture(src_tex, src_w, src_h, src_fmt, src_cs)?;
                        return mft.encode_d3d11_texture(&out_tex, pts_micros);
                    }
                }
                // Software / non-D3D11 MFT fallback: read back GPU texture into CPU BGRA.
                let Some((bgra, rw, rh)) = mft.readback_bgra_from_texture(src_tex, src_w, src_h, src_fmt) else {
                    return Ok(None);
                };
                mft.encode_bgra_cpu(&bgra, rw, rh, rw * 4, pts_micros)
            }
        }
    }

    pub fn encode_bgra(
        &mut self,
        bgra: &[u8],
        src_w: u32,
        src_h: u32,
        src_stride: u32,
        pts_micros: i64,
        control: &EncoderControl,
    ) -> Result<Option<Frame>, Error> {
        let new_bps = control.take_bitrate();
        let force_idr = control.take_keyframe();

        match &mut self.backend {
            EncoderBackend::Nvenc(nv) => {
                if let Some(bps) = new_bps {
                    let _ = nv.reconfigure_bitrate(bps.clamp(600_000, 60_000_000) as u32);
                }
                let vpp = self
                    .vpp
                    .as_mut()
                    .ok_or_else(|| Error::other("VPP missing for NVENC BGRA upload"))?;
                let uploaded = vpp.upload_bgra_texture(bgra, src_w, src_h, src_stride)?;
                let out_fmt = vpp.output_format();
                let enc_tex = if out_fmt == VppOutputFormat::Bgra
                    && src_w == self.width
                    && src_h == self.height
                {
                    uploaded
                } else {
                    vpp.process_texture(
                        &uploaded,
                        src_w,
                        src_h,
                        DXGI_FORMAT_B8G8R8A8_UNORM,
                        windows::Win32::Graphics::Dxgi::Common::DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709,
                    )?
                };
                nv.encode_texture(&enc_tex, vpp_to_nvenc_format(out_fmt), pts_micros, force_idr)
            }
            EncoderBackend::Mft(mft) => {
                mft.apply_dynamic_controls(new_bps, force_idr);
                mft.encode_bgra_cpu(bgra, src_w, src_h, src_stride, pts_micros)
            }
        }
    }
}

fn mf_input_subtype(fmt: VppOutputFormat) -> GUID {
    match fmt {
        VppOutputFormat::P010 => MFVideoFormat_P010,
        VppOutputFormat::Ayuv => MFVideoFormat_AYUV,
        VppOutputFormat::Nv12 | VppOutputFormat::Bgra => MFVideoFormat_NV12,
    }
}

impl MftEncoder {
    unsafe fn try_open(
        codec: Codec,
        hardware: bool,
        input_fmt: VppOutputFormat,
        width: u32,
        height: u32,
        fps: u32,
        bitrate: u32,
        d3d_device: Option<&ID3D11Device>,
    ) -> Result<Self, Error> {
        let out_subtype: GUID = if matches!(codec, Codec::CodecHEVC) {
            MFVideoFormat_HEVC
        } else {
            MFVideoFormat_H264
        };
        let in_subtype = mf_input_subtype(input_fmt);
        let in_info = MFT_REGISTER_TYPE_INFO {
            guidMajorType: MFMediaType_Video,
            guidSubtype: in_subtype,
        };
        let out_info = MFT_REGISTER_TYPE_INFO {
            guidMajorType: MFMediaType_Video,
            guidSubtype: out_subtype,
        };
        let flags = if hardware {
            MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER
        } else {
            MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER
        };

        let mut ptrs: *mut Option<IMFActivate> = std::ptr::null_mut();
        let mut count = 0u32;
        MFTEnumEx(
            MFT_CATEGORY_VIDEO_ENCODER,
            flags,
            Some(&in_info),
            Some(&out_info),
            &mut ptrs,
            &mut count,
        )
        .map_err(|e| Error::other(format!("MFTEnumEx(encoder): {e}")))?;

        let mut activates = Vec::new();
        if !ptrs.is_null() && count > 0 {
            let slice = std::slice::from_raw_parts_mut(ptrs, count as usize);
            for slot in slice.iter_mut() {
                if let Some(a) = slot.take() {
                    activates.push(a);
                }
            }
            CoTaskMemFree(Some(ptrs as *const c_void));
        }

        for act in activates {
            let Ok(mft) = act.ActivateObject::<IMFTransform>() else {
                continue;
            };
            let mut is_async = false;
            let mut d3d11_aware = false;
            let mut dxgi_mgr: Option<IMFDXGIDeviceManager> = None;

            if let Ok(attrs) = mft.GetAttributes() {
                if attrs.GetUINT32(&MF_TRANSFORM_ASYNC).unwrap_or(0) != 0 {
                    is_async = true;
                    let _ = attrs.SetUINT32(&MF_TRANSFORM_ASYNC_UNLOCK, 1);
                }
                if hardware && attrs.GetUINT32(&MF_SA_D3D11_AWARE).unwrap_or(0) != 0 {
                    if let Some(dev) = d3d_device {
                        if let Ok((mgr, _token)) = create_dxgi_device_manager(dev) {
                            if mft
                                .ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, mgr.as_raw() as usize)
                                .is_ok()
                            {
                                d3d11_aware = true;
                                dxgi_mgr = Some(mgr);
                            }
                        }
                    }
                }
            }
            let event_gen = if is_async {
                mft.cast::<IMFMediaEventGenerator>().ok()
            } else {
                None
            };

            let out_mt = MFCreateMediaType().map_err(|e| Error::other(format!("{e}")))?;
            let _ = out_mt.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video);
            let _ = out_mt.SetGUID(&MF_MT_SUBTYPE, &out_subtype);
            let _ = out_mt.SetUINT64(&MF_MT_FRAME_SIZE, pack_u32_pair(width, height));
            let _ = out_mt.SetUINT64(&MF_MT_FRAME_RATE, pack_u32_pair(fps, 1));
            let _ = out_mt.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pack_u32_pair(1, 1));
            let _ = out_mt.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32);
            let _ = out_mt.SetUINT32(&MF_MT_AVG_BITRATE, bitrate);
            if matches!(codec, Codec::CodecHEVC) {
                let profile = match input_fmt {
                    VppOutputFormat::P010 => eAVEncH265VProfile_Main_420_10.0 as u32,
                    VppOutputFormat::Ayuv => eAVEncH265VProfile_Main_444_8.0 as u32,
                    _ => eAVEncH265VProfile_Main_420_8.0 as u32,
                };
                let _ = out_mt.SetUINT32(&MF_MT_MPEG2_PROFILE, profile);
            } else {
                let profile = if input_fmt == VppOutputFormat::Ayuv {
                    eAVEncH264VProfile_444.0 as u32
                } else {
                    eAVEncH264VProfile_High.0 as u32
                };
                let _ = out_mt.SetUINT32(&MF_MT_MPEG2_PROFILE, profile);
            }
            if mft.SetOutputType(0, &out_mt, 0).is_err() {
                continue;
            }

            let in_mt = MFCreateMediaType().map_err(|e| Error::other(format!("{e}")))?;
            let _ = in_mt.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video);
            let _ = in_mt.SetGUID(&MF_MT_SUBTYPE, &in_subtype);
            let _ = in_mt.SetUINT64(&MF_MT_FRAME_SIZE, pack_u32_pair(width, height));
            let _ = in_mt.SetUINT64(&MF_MT_FRAME_RATE, pack_u32_pair(fps, 1));
            let _ = in_mt.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pack_u32_pair(1, 1));
            let _ = in_mt.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32);
            if input_fmt == VppOutputFormat::P010 {
                let _ = in_mt.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT2020_10.0 as u32);
                let _ = in_mt.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235.0 as u32);
                let _ = in_mt.SetUINT32(&MF_MT_VIDEO_PRIMARIES, MFVideoPrimaries_BT2020.0 as u32);
                let _ = in_mt.SetUINT32(&MF_MT_TRANSFER_FUNCTION, MFVideoTransFunc_2084.0 as u32);
            } else {
                let _ = in_mt.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709.0 as u32);
                let _ = in_mt.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_0_255.0 as u32);
            }
            if mft.SetInputType(0, &in_mt, 0).is_err() {
                continue;
            }

            let codec_api = mft.cast::<ICodecAPI>().ok();
            if let Some(ref api) = codec_api {
                let _ = api.SetValue(&CODECAPI_AVLowLatencyMode, &VARIANT::from(true));
                let _ = api.SetValue(&CODECAPI_AVEncMPVDefaultBPictureCount, &VARIANT::from(0u32));
                let _ = api.SetValue(&CODECAPI_AVEncMPVGOPSize, &VARIANT::from(fps * 2));
                let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &VARIANT::from(bitrate));
            }

            let _ = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
            let _ = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);

            let out_stream_info = mft.GetOutputStreamInfo(0).ok();
            let prov_mask = (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES.0
                | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES.0) as u32;
            let provides_samples = out_stream_info
                .as_ref()
                .map(|i| (i.dwFlags & prov_mask) != 0)
                .unwrap_or(false);
            let output_buf_size = out_stream_info
                .as_ref()
                .map(|i| i.cbSize)
                .unwrap_or(0)
                .max(width * height);

            let y_size = (width as usize) * (height as usize);
            let nv12_size = y_size + y_size / 2;
            return Ok(Self {
                codec,
                mft,
                event_gen,
                codec_api,
                _dxgi_mgr: dxgi_mgr,
                d3d11_aware,
                input_fmt,
                provides_samples,
                output_buf_size,
                width,
                height,
                fps,
                converter: AnnexBConverter::default(),
                nv12_scratch: vec![0u8; nv12_size],
                readback_staging: None,
            });
        }
        Err(Error::other("no matching MFT encoder activated"))
    }

    fn apply_dynamic_controls(&self, new_bps: Option<i64>, force_idr: bool) {
        if let Some(bps) = new_bps {
            let clamped = bps.clamp(600_000, 60_000_000) as u32;
            if let Some(ref api) = self.codec_api {
                unsafe {
                    let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &VARIANT::from(clamped));
                }
            }
        }
        if force_idr {
            if let Some(ref api) = self.codec_api {
                unsafe {
                    let _ = api.SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &VARIANT::from(1u32));
                }
            }
        }
    }

    fn encode_d3d11_texture(
        &mut self,
        tex: &ID3D11Texture2D,
        pts_micros: i64,
    ) -> Result<Option<Frame>, Error> {
        unsafe {
            let sample = MFCreateSample().map_err(|e| Error::other(format!("MFCreateSample: {e}")))?;
            let buf = MFCreateDXGISurfaceBuffer(&ID3D11Texture2D::IID, tex, 0, false)
                .map_err(|e| Error::other(format!("MFCreateDXGISurfaceBuffer: {e}")))?;
            sample
                .AddBuffer(&buf)
                .map_err(|e| Error::other(format!("AddBuffer(dxgi): {e}")))?;
            let _ = sample.SetSampleTime(pts_micros * 10);
            let _ = sample.SetSampleDuration((10_000_000 / self.fps as i64).max(1));
            self.submit_sample(&sample, pts_micros)
        }
    }

    fn encode_bgra_cpu(
        &mut self,
        bgra: &[u8],
        src_w: u32,
        src_h: u32,
        src_stride: u32,
        pts_micros: i64,
    ) -> Result<Option<Frame>, Error> {
        if self.input_fmt != VppOutputFormat::Nv12 {
            return Err(Error::other("CPU fallback requires NV12 MFT"));
        }
        bgra_to_nv12_bt709(
            bgra,
            src_w,
            src_h,
            src_stride,
            &mut self.nv12_scratch,
            self.width,
            self.height,
        );
        unsafe {
            let sample = MFCreateSample().map_err(|e| Error::other(format!("MFCreateSample: {e}")))?;
            let buf = MFCreateMemoryBuffer(self.nv12_scratch.len() as u32)
                .map_err(|e| Error::other(format!("MFCreateMemoryBuffer: {e}")))?;
            let mut ptr: *mut u8 = std::ptr::null_mut();
            buf.Lock(&mut ptr, None, None)
                .map_err(|e| Error::other(format!("Lock: {e}")))?;
            std::ptr::copy_nonoverlapping(self.nv12_scratch.as_ptr(), ptr, self.nv12_scratch.len());
            let _ = buf.Unlock();
            buf.SetCurrentLength(self.nv12_scratch.len() as u32)
                .map_err(|e| Error::other(format!("SetCurrentLength: {e}")))?;
            sample
                .AddBuffer(&buf)
                .map_err(|e| Error::other(format!("AddBuffer: {e}")))?;
            let _ = sample.SetSampleTime(pts_micros * 10);
            let _ = sample.SetSampleDuration((10_000_000 / self.fps as i64).max(1));
            self.submit_sample(&sample, pts_micros)
        }
    }

    unsafe fn submit_sample(
        &mut self,
        sample: &IMFSample,
        pts_micros: i64,
    ) -> Result<Option<Frame>, Error> {
        if let Some(ev_gen) = self.event_gen.clone() {
            for _ in 0..8 {
                let ev = ev_gen
                    .GetEvent(MEDIA_EVENT_GENERATOR_GET_EVENT_FLAGS(0))
                    .map_err(|e| Error::other(format!("GetEvent(NeedInput): {e}")))?;
                let ev_type = ev.GetType().unwrap_or(0);
                if ev_type == METransformNeedInput.0 as u32 {
                    break;
                }
                if ev_type == METransformHaveOutput.0 as u32 {
                    let _ = self.drain_output_sample();
                }
            }
            self.mft
                .ProcessInput(0, sample, 0)
                .map_err(|e| Error::other(format!("ProcessInput(async): {e}")))?;
            for _ in 0..8 {
                let ev = ev_gen
                    .GetEvent(MEDIA_EVENT_GENERATOR_GET_EVENT_FLAGS(0))
                    .map_err(|e| Error::other(format!("GetEvent(HaveOutput): {e}")))?;
                let ev_type = ev.GetType().unwrap_or(0);
                if ev_type == METransformHaveOutput.0 as u32 {
                    return self.drain_output_to_frame(pts_micros);
                }
                if ev_type == METransformNeedInput.0 as u32 {
                    return Ok(None);
                }
            }
            Ok(None)
        } else {
            match self.mft.ProcessInput(0, sample, 0) {
                Ok(()) => {}
                Err(e) if e.code() == MF_E_NOTACCEPTING => {
                    let _ = self.drain_output_sample();
                    self.mft
                        .ProcessInput(0, sample, 0)
                        .map_err(|err| Error::other(format!("ProcessInput: {err}")))?;
                }
                Err(e) => return Err(Error::other(format!("ProcessInput: {e}"))),
            }
            self.drain_output_to_frame(pts_micros)
        }
    }

    fn readback_bgra_from_texture(
        &mut self,
        tex: &ID3D11Texture2D,
        w: u32,
        h: u32,
        fmt: DXGI_FORMAT,
    ) -> Option<(Vec<u8>, u32, u32)> {
        if fmt != DXGI_FORMAT_B8G8R8A8_UNORM || w == 0 || h == 0 {
            return None;
        }
        unsafe {
            let dev = tex.GetDevice().ok()?;
            let ctx = dev.GetImmediateContext().ok()?;

            let need_new = match &self.readback_staging {
                Some((_, sw, sh)) => *sw != w || *sh != h,
                None => true,
            };
            if need_new {
                let sdesc = D3D11_TEXTURE2D_DESC {
                    Width: w,
                    Height: h,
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
                dev.CreateTexture2D(&sdesc, None, Some(&mut stex)).ok()?;
                self.readback_staging = Some((stex?, w, h));
            }
            let staging = self.readback_staging.as_ref()?.0.clone();
            let dst_res: ID3D11Resource = staging.cast().ok()?;
            let src_res: ID3D11Resource = tex.cast().ok()?;
            ctx.CopyResource(&dst_res, &src_res);

            let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
            ctx.Map(&dst_res, 0, D3D11_MAP_READ, 0, Some(&mut mapped)).ok()?;
            let row_bytes = (w as usize) * 4;
            let mut bgra = vec![0u8; row_bytes * (h as usize)];
            let base = mapped.pData as *const u8;
            let pitch = mapped.RowPitch as usize;
            if !base.is_null() && pitch >= row_bytes {
                for y in 0..(h as usize) {
                    std::ptr::copy_nonoverlapping(
                        base.add(y * pitch),
                        bgra.as_mut_ptr().add(y * row_bytes),
                        row_bytes,
                    );
                }
            }
            ctx.Unmap(&dst_res, 0);
            Some((bgra, w, h))
        }
    }

    unsafe fn drain_output_sample(&mut self) -> Result<Option<(IMFSample, bool)>, Error> {
        loop {
            let mut caller_sample: Option<IMFSample> = None;
            if !self.provides_samples {
                let s = MFCreateSample()
                    .map_err(|e| Error::other(format!("MFCreateSample(out): {e}")))?;
                let b = MFCreateMemoryBuffer(self.output_buf_size.max(65536))
                    .map_err(|e| Error::other(format!("MFCreateMemoryBuffer(out): {e}")))?;
                s.AddBuffer(&b)
                    .map_err(|e| Error::other(format!("AddBuffer(out): {e}")))?;
                caller_sample = Some(s);
            }
            let mut out_data = [MFT_OUTPUT_DATA_BUFFER {
                dwStreamID: 0,
                pSample: ManuallyDrop::new(caller_sample.clone()),
                dwStatus: 0,
                pEvents: ManuallyDrop::new(None),
            }];
            let mut status = 0u32;
            let res = self.mft.ProcessOutput(0, &mut out_data, &mut status);
            let sample_out = ManuallyDrop::take(&mut out_data[0].pSample);
            if let Some(ev) = ManuallyDrop::take(&mut out_data[0].pEvents) {
                drop(ev);
            }
            match res {
                Ok(()) => {
                    let Some(s) = sample_out.or(caller_sample) else {
                        return Ok(None);
                    };
                    let clean = s
                        .GetUINT32(&windows::Win32::Media::MediaFoundation::MFSampleExtension_CleanPoint)
                        .unwrap_or(0)
                        != 0;
                    return Ok(Some((s, clean)));
                }
                Err(e) if e.code() == MF_E_TRANSFORM_STREAM_CHANGE => continue,
                Err(e) if e.code() == MF_E_TRANSFORM_NEED_MORE_INPUT => return Ok(None),
                Err(e) => return Err(Error::other(format!("ProcessOutput: {e}"))),
            }
        }
    }

    unsafe fn drain_output_to_frame(&mut self, fallback_pts: i64) -> Result<Option<Frame>, Error> {
        let Some((sample, clean_point)) = self.drain_output_sample()? else {
            return Ok(None);
        };
        let pts_micros = sample.GetSampleTime().map(|t| t / 10).unwrap_or(fallback_pts);
        let buf = sample
            .ConvertToContiguousBuffer()
            .map_err(|e| Error::other(format!("ConvertToContiguousBuffer: {e}")))?;
        let mut ptr: *mut u8 = std::ptr::null_mut();
        let mut len = 0u32;
        buf.Lock(&mut ptr, None, Some(&mut len))
            .map_err(|e| Error::other(format!("Lock(out): {e}")))?;
        let annexb = if !ptr.is_null() && len > 0 {
            std::slice::from_raw_parts(ptr, len as usize).to_vec()
        } else {
            Vec::new()
        };
        let _ = buf.Unlock();
        if annexb.is_empty() {
            return Ok(None);
        }
        let au = self.converter.convert(&self.codec, &annexb, clean_point);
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
    }
}

/// Converts BGRA top-down image (with optional resize) into full-range BT.709 NV12.
pub fn bgra_to_nv12_bt709(
    bgra: &[u8],
    src_w: u32,
    src_h: u32,
    src_stride: u32,
    nv12: &mut [u8],
    dst_w: u32,
    dst_h: u32,
) {
    let dw = dst_w as usize;
    let dh = dst_h as usize;
    let y_plane_len = dw * dh;
    if nv12.len() < y_plane_len + y_plane_len / 2 || src_w == 0 || src_h == 0 {
        return;
    }
    let sw = src_w as usize;
    let sh = src_h as usize;
    let stride = src_stride as usize;
    let same_size = sw == dw && sh == dh;
    let (y_plane, uv_plane) = nv12.split_at_mut(y_plane_len);

    for dy in (0..dh).step_by(2) {
        let sy0 = if same_size { dy } else { (dy * sh) / dh }.min(sh - 1);
        let sy1 = if same_size { (dy + 1).min(sh - 1) } else { (((dy + 1) * sh) / dh).min(sh - 1) };
        let srow0 = &bgra[sy0 * stride..];
        let srow1 = &bgra[sy1 * stride..];
        let (yrow0, yrow1) = y_plane[dy * dw..(dy + 2) * dw].split_at_mut(dw);
        let uvrow = &mut uv_plane[(dy / 2) * dw..(dy / 2 + 1) * dw];

        for dx in (0..dw).step_by(2) {
            let sx0 = if same_size { dx } else { (dx * sw) / dw }.min(sw - 1);
            let sx1 = if same_size { (dx + 1).min(sw - 1) } else { (((dx + 1) * sw) / dw).min(sw - 1) };
            let o00 = sx0 * 4;
            let o01 = sx1 * 4;
            let (b00, g00, r00) = (srow0[o00] as i32, srow0[o00 + 1] as i32, srow0[o00 + 2] as i32);
            let (b01, g01, r01) = (srow0[o01] as i32, srow0[o01 + 1] as i32, srow0[o01 + 2] as i32);
            let (b10, g10, r10) = (srow1[o00] as i32, srow1[o00 + 1] as i32, srow1[o00 + 2] as i32);
            let (b11, g11, r11) = (srow1[o01] as i32, srow1[o01 + 1] as i32, srow1[o01 + 2] as i32);

            yrow0[dx] = ((54 * r00 + 183 * g00 + 19 * b00 + 128) >> 8).clamp(0, 255) as u8;
            yrow0[dx + 1] = ((54 * r01 + 183 * g01 + 19 * b01 + 128) >> 8).clamp(0, 255) as u8;
            yrow1[dx] = ((54 * r10 + 183 * g10 + 19 * b10 + 128) >> 8).clamp(0, 255) as u8;
            yrow1[dx + 1] = ((54 * r11 + 183 * g11 + 19 * b11 + 128) >> 8).clamp(0, 255) as u8;

            let r_avg = (r00 + r01 + r10 + r11 + 2) >> 2;
            let g_avg = (g00 + g01 + g10 + g11 + 2) >> 2;
            let b_avg = (b00 + b01 + b10 + b11 + 2) >> 2;
            uvrow[dx] = (((-29 * r_avg - 99 * g_avg + 128 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
            uvrow[dx + 1] = (((128 * r_avg - 116 * g_avg - 12 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn encoder_control_stream_limits_and_clamping() {
        let ctrl = EncoderControl::default();
        assert_eq!(ctrl.effective_fps(60), 60);
        assert_eq!(ctrl.effective_scale(), 1.0);

        ctrl.set_stream_limits(2_400_000, 20, 0.75);
        assert_eq!(ctrl.take_bitrate(), Some(2_400_000));
        assert_eq!(ctrl.take_bitrate(), None);
        assert_eq!(ctrl.effective_fps(60), 20);
        assert_eq!(ctrl.effective_scale(), 0.75);

        // Adaptive limit never raises FPS above base capture option.
        ctrl.set_stream_limits(0, 120, 0.1);
        assert_eq!(ctrl.effective_fps(30), 30);
        assert_eq!(ctrl.effective_scale(), 0.25);
    }

    #[test]
    fn initial_bitrate_scales_with_preset_and_high_fps() {
        assert_eq!(initial_bitrate_bps("balanced", 60, None), 6_000_000);
        assert_eq!(initial_bitrate_bps("high", 60, None), 12_000_000);
        assert_eq!(initial_bitrate_bps("high", 120, None), 18_000_000);
        assert_eq!(initial_bitrate_bps("high", 60, Some(100_000)), 600_000);
    }
}
