use crate::annexb::AnnexBConverter;
use crate::mygo::{Codec, Error, Frame};
use crate::win_wic::ensure_com;
use std::collections::HashMap;
use std::ffi::c_void;
use std::mem::ManuallyDrop;
use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::sync::{Arc, Mutex, OnceLock};

use windows::core::{Interface, GUID};
use windows::Win32::Media::MediaFoundation::{
    CODECAPI_AVEncCommonMeanBitRate, CODECAPI_AVEncMPVDefaultBPictureCount,
    CODECAPI_AVEncMPVGOPSize, CODECAPI_AVEncVideoForceKeyFrame, CODECAPI_AVLowLatencyMode,
    ICodecAPI, IMFActivate, IMFMediaEventGenerator, IMFSample, IMFTransform, MFCreateMediaType,
    MFCreateMemoryBuffer, MFCreateSample, MFMediaType_Video, MFNominalRange_0_255, MFStartup,
    MFTEnumEx, MFVideoFormat_H264, MFVideoFormat_HEVC, MFVideoFormat_NV12,
    MFVideoInterlace_Progressive, MFVideoTransferMatrix_BT709, MFT_CATEGORY_VIDEO_ENCODER,
    MFT_ENUM_FLAG_ASYNCMFT, MFT_ENUM_FLAG_HARDWARE, MFT_ENUM_FLAG_LOCALMFT,
    MFT_ENUM_FLAG_SORTANDFILTER, MFT_ENUM_FLAG_SYNCMFT, MFT_MESSAGE_COMMAND_DRAIN,
    MFT_MESSAGE_COMMAND_FLUSH, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,
    MFT_MESSAGE_NOTIFY_END_OF_STREAM, MFT_MESSAGE_NOTIFY_START_OF_STREAM, MFT_OUTPUT_DATA_BUFFER,
    MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES, MFT_OUTPUT_STREAM_PROVIDES_SAMPLES,
    MFT_REGISTER_TYPE_INFO, METransformHaveOutput, METransformNeedInput, MFSTARTUP_NOSOCKET,
    MF_E_NOTACCEPTING, MF_E_TRANSFORM_NEED_MORE_INPUT, MF_E_TRANSFORM_STREAM_CHANGE,
    MF_MT_AVG_BITRATE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_INTERLACE_MODE,
    MF_MT_MAJOR_TYPE, MF_MT_PIXEL_ASPECT_RATIO, MF_MT_SUBTYPE, MF_MT_VIDEO_NOMINAL_RANGE,
    MF_MT_YUV_MATRIX, MF_TRANSFORM_ASYNC, MF_TRANSFORM_ASYNC_UNLOCK, MF_VERSION,
    MEDIA_EVENT_GENERATOR_GET_EVENT_FLAGS,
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

#[derive(Default)]
pub struct EncoderControl {
    force_keyframe: AtomicBool,
    pending_bitrate: AtomicI64,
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
        self.pending_bitrate.store(bps, Ordering::Release);
    }

    pub fn take_bitrate(&self) -> Option<i64> {
        let v = self.pending_bitrate.swap(0, Ordering::AcqRel);
        if v > 0 {
            Some(v)
        } else {
            None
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
}

pub struct VideoEncoder {
    pub codec: Codec,
    mft: IMFTransform,
    event_gen: Option<IMFMediaEventGenerator>,
    codec_api: Option<ICodecAPI>,
    provides_samples: bool,
    output_buf_size: u32,
    width: u32,
    height: u32,
    fps: u32,
    converter: AnnexBConverter,
    nv12_scratch: Vec<u8>,
}

unsafe impl Send for VideoEncoder {}

impl Drop for VideoEncoder {
    fn drop(&mut self) {
        unsafe {
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN, 0);
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        }
    }
}

impl VideoEncoder {
    pub fn new(
        requested: Codec,
        width: u32,
        height: u32,
        fps: u32,
        preset: &str,
        control: &EncoderControl,
    ) -> Result<Self, Error> {
        ensure_mf()?;
        let w = (width.max(16) + 1) & !1;
        let h = (height.max(16) + 1) & !1;
        let fps = fps.clamp(1, 144);
        let base_bps: u32 = if preset == "high" { 12_000_000 } else { 6_000_000 };
        let init_bps: u32 = if fps > 60 {
            (base_bps * 3) / 2
        } else {
            base_bps
        };
        let target_bps = control
            .take_bitrate()
            .map(|b| b.clamp(600_000, 60_000_000) as u32)
            .unwrap_or(init_bps);

        let attempts: Vec<(Codec, bool)> = if matches!(requested, Codec::CodecHEVC) {
            vec![
                (Codec::CodecHEVC, true),
                (Codec::CodecHEVC, false),
                (Codec::CodecH264, true),
                (Codec::CodecH264, false),
            ]
        } else {
            vec![(Codec::CodecH264, true), (Codec::CodecH264, false)]
        };

        let mut last_err = None;
        for (codec, hardware) in attempts {
            match unsafe { Self::try_open(codec, hardware, w, h, fps, target_bps) } {
                Ok(enc) => return Ok(enc),
                Err(e) => last_err = Some(e),
            }
        }
        Err(last_err.unwrap_or_else(|| Error::other("no Media Foundation video encoder available")))
    }

    unsafe fn try_open(
        codec: Codec,
        hardware: bool,
        width: u32,
        height: u32,
        fps: u32,
        bitrate: u32,
    ) -> Result<Self, Error> {
        let out_subtype: GUID = if matches!(codec, Codec::CodecHEVC) {
            MFVideoFormat_HEVC
        } else {
            MFVideoFormat_H264
        };
        let in_info = MFT_REGISTER_TYPE_INFO {
            guidMajorType: MFMediaType_Video,
            guidSubtype: MFVideoFormat_NV12,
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
            if let Ok(attrs) = mft.GetAttributes() {
                if attrs.GetUINT32(&MF_TRANSFORM_ASYNC).unwrap_or(0) != 0 {
                    is_async = true;
                    let _ = attrs.SetUINT32(&MF_TRANSFORM_ASYNC_UNLOCK, 1);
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
            if mft.SetOutputType(0, &out_mt, 0).is_err() {
                continue;
            }

            let in_mt = MFCreateMediaType().map_err(|e| Error::other(format!("{e}")))?;
            let _ = in_mt.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video);
            let _ = in_mt.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_NV12);
            let _ = in_mt.SetUINT64(&MF_MT_FRAME_SIZE, pack_u32_pair(width, height));
            let _ = in_mt.SetUINT64(&MF_MT_FRAME_RATE, pack_u32_pair(fps, 1));
            let _ = in_mt.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pack_u32_pair(1, 1));
            let _ = in_mt.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32);
            let _ = in_mt.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709.0 as u32);
            let _ = in_mt.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_0_255.0 as u32);
            if mft.SetInputType(0, &in_mt, 0).is_err() {
                continue;
            }

            let codec_api = mft.cast::<ICodecAPI>().ok();
            if let Some(ref api) = codec_api {
                let v_true = VARIANT::from(true);
                let _ = api.SetValue(&CODECAPI_AVLowLatencyMode, &v_true);
                let v_b = VARIANT::from(0u32);
                let _ = api.SetValue(&CODECAPI_AVEncMPVDefaultBPictureCount, &v_b);
                let v_gop = VARIANT::from(fps * 2);
                let _ = api.SetValue(&CODECAPI_AVEncMPVGOPSize, &v_gop);
                let v_rate = VARIANT::from(bitrate);
                let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &v_rate);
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
                provides_samples,
                output_buf_size,
                width,
                height,
                fps,
                converter: AnnexBConverter::default(),
                nv12_scratch: vec![0u8; nv12_size],
            });
        }
        Err(Error::other("no matching MFT encoder activated"))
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
        if let Some(new_bps) = control.take_bitrate() {
            let clamped = new_bps.clamp(600_000, 60_000_000) as u32;
            if let Some(ref api) = self.codec_api {
                let v_rate = VARIANT::from(clamped);
                unsafe {
                    let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &v_rate);
                }
            }
        }
        if control.take_keyframe() {
            if let Some(ref api) = self.codec_api {
                let v_kf = VARIANT::from(1u32);
                unsafe {
                    let _ = api.SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &v_kf);
                }
            }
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

            if let Some(ev_gen) = self.event_gen.clone() {
                // Async MFT (NVENC / QSV / AMF): drain pending events until NeedInput.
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
                    .ProcessInput(0, &sample, 0)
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
                // Sync MFT fallback.
                match self.mft.ProcessInput(0, &sample, 0) {
                    Ok(()) => {}
                    Err(e) if e.code() == MF_E_NOTACCEPTING => {
                        let _ = self.drain_output_sample();
                        self.mft
                            .ProcessInput(0, &sample, 0)
                            .map_err(|err| Error::other(format!("ProcessInput: {err}")))?;
                    }
                    Err(e) => return Err(Error::other(format!("ProcessInput: {e}"))),
                }
                self.drain_output_to_frame(pts_micros)
            }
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
                Err(e) if e.code() == MF_E_TRANSFORM_STREAM_CHANGE => {
                    continue;
                }
                Err(e) if e.code() == MF_E_TRANSFORM_NEED_MORE_INPUT => {
                    return Ok(None);
                }
                Err(e) => return Err(Error::other(format!("ProcessOutput: {e}"))),
            }
        }
    }

    unsafe fn drain_output_to_frame(&mut self, fallback_pts: i64) -> Result<Option<Frame>, Error> {
        let Some((sample, clean_point)) = self.drain_output_sample()? else {
            return Ok(None);
        };
        let pts_micros = sample
            .GetSampleTime()
            .map(|t| t / 10)
            .unwrap_or(fallback_pts);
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

    // BT.709 full-range integer fixed-point coefficients (scaled by 256):
    // Y  = (  54*R + 183*G +  19*B + 128) >> 8
    // U  = ((-29*R -  99*G + 128*B + 128) >> 8) + 128
    // V  = ((128*R - 116*G -  12*B + 128) >> 8) + 128
    for dy in (0..dh).step_by(2) {
        let sy0 = if same_size { dy } else { (dy * sh) / dh }.min(sh - 1);
        let sy1 = if same_size {
            (dy + 1).min(sh - 1)
        } else {
            (((dy + 1) * sh) / dh).min(sh - 1)
        };
        let srow0 = &bgra[sy0 * stride..];
        let srow1 = &bgra[sy1 * stride..];
        let (yrow0, yrow1) = y_plane[dy * dw..(dy + 2) * dw].split_at_mut(dw);
        let uvrow = &mut uv_plane[(dy / 2) * dw..(dy / 2 + 1) * dw];

        for dx in (0..dw).step_by(2) {
            let sx0 = if same_size { dx } else { (dx * sw) / dw }.min(sw - 1);
            let sx1 = if same_size {
                (dx + 1).min(sw - 1)
            } else {
                (((dx + 1) * sw) / dw).min(sw - 1)
            };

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
            let u = (((-29 * r_avg - 99 * g_avg + 128 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
            let v = (((128 * r_avg - 116 * g_avg - 12 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
            uvrow[dx] = u;
            uvrow[dx + 1] = v;
        }
    }
}
