use crate::mygo::{Buffer, Decoder, Error, FrameInfo, MfdecError, PosterFrame};
use std::collections::HashMap;
use std::ffi::c_void;
use std::mem::ManuallyDrop;
use std::ptr;
use std::sync::{Arc, Mutex, OnceLock};

use windows::core::{Interface, GUID, HRESULT};
use windows::Win32::Foundation::{RPC_E_CHANGED_MODE, S_FALSE, S_OK};
use windows::Win32::Graphics::Direct3D::{
    D3D_DRIVER_TYPE_HARDWARE, D3D_FEATURE_LEVEL_10_0, D3D_FEATURE_LEVEL_10_1,
    D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_11_1,
};
use windows::Win32::Graphics::Direct3D10::ID3D10Multithread;
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Resource, ID3D11Texture2D,
    D3D11_CPU_ACCESS_READ, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
    D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ, D3D11_SDK_VERSION, D3D11_TEXTURE2D_DESC,
    D3D11_USAGE_STAGING,
};
use windows::Win32::Graphics::Dxgi::Common::{DXGI_FORMAT, DXGI_SAMPLE_DESC};
use windows::Win32::Graphics::Dxgi::IDXGIAdapter;
use windows::Win32::Media::MediaFoundation::{
    CMSH264DecoderMFT, CODECAPI_AVLowLatencyMode, ICodecAPI, IMF2DBuffer, IMFActivate,
    IMFDXGIBuffer, IMFDXGIDeviceManager, IMFMediaType, IMFSample, IMFTransform,
    MFCreateDXGIDeviceManager, MFCreateMediaType, MFCreateMemoryBuffer,
    MFCreateSample, MFMediaType_Video, MFNominalRange_0_255, MFStartup, MFTEnumEx, MFVideoArea,
    MFVideoFormat_H264, MFVideoFormat_HEVC, MFVideoFormat_NV12, MFVideoInterlace_Progressive,
    MFVideoTransferMatrix_BT2020_10, MFVideoTransferMatrix_BT2020_12,
    MFVideoTransferMatrix_BT601, MFVideoTransferMatrix_BT709, MFT_CATEGORY_VIDEO_DECODER,
    MFT_ENUM_FLAG_LOCALMFT, MFT_ENUM_FLAG_SORTANDFILTER, MFT_ENUM_FLAG_SYNCMFT,
    MFT_MESSAGE_COMMAND_FLUSH, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,
    MFT_MESSAGE_NOTIFY_START_OF_STREAM, MFT_MESSAGE_SET_D3D_MANAGER, MFT_OUTPUT_DATA_BUFFER,
    MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES, MFT_OUTPUT_STREAM_PROVIDES_SAMPLES,
    MFT_REGISTER_TYPE_INFO, MFSTARTUP_FULL, MF_E_NOTACCEPTING,
    MF_E_TRANSFORM_NEED_MORE_INPUT, MF_E_TRANSFORM_STREAM_CHANGE, MF_MT_DEFAULT_STRIDE,
    MF_MT_FRAME_SIZE, MF_MT_GEOMETRIC_APERTURE, MF_MT_INTERLACE_MODE, MF_MT_MAJOR_TYPE,
    MF_MT_MINIMUM_DISPLAY_APERTURE, MF_MT_SUBTYPE, MF_MT_VIDEO_NOMINAL_RANGE, MF_MT_YUV_MATRIX,
    MF_SA_D3D11_AWARE, MF_VERSION,
};
use windows::Win32::System::Com::{
    CoCreateInstance, CoInitializeEx, CoTaskMemFree, CLSCTX_INPROC_SERVER,
    COINIT_MULTITHREADED,
};
use windows::Win32::System::Variant::VARIANT;

static MF_INIT: OnceLock<Result<(), String>> = OnceLock::new();

pub(crate) fn ensure_mf() -> Result<(), Error> {
    let res = MF_INIT.get_or_init(|| unsafe {
        ensure_com();
        MFStartup(MF_VERSION, MFSTARTUP_FULL).map_err(|e| format!("MFStartup: {e}"))
    });
    match res {
        Ok(()) => Ok(()),
        Err(msg) => Err(Error::other(msg.clone())),
    }
}

pub(crate) unsafe fn ensure_com() {
    let hr: HRESULT = CoInitializeEx(None, COINIT_MULTITHREADED);
    if hr != S_OK && hr != S_FALSE && hr != RPC_E_CHANGED_MODE {
        let _ = hr;
    }
}

fn codec_subtype(codec: &str) -> Result<GUID, Error> {
    match codec.trim().to_ascii_lowercase().as_str() {
        "h264" | "avc" => Ok(MFVideoFormat_H264),
        "hevc" | "h265" => Ok(MFVideoFormat_HEVC),
        _ => Err(MfdecError::InvalidConfig.into()),
    }
}

fn pack_u32_pair(hi: u32, lo: u32) -> u64 {
    ((hi as u64) << 32) | (lo as u64)
}

fn unpack_u32_pair(v: u64) -> (u32, u32) {
    ((v >> 32) as u32, (v & 0xFFFF_FFFF) as u32)
}

#[derive(Default)]
struct FormatMetadata {
    coded_w: u32,
    coded_h: u32,
    visible_x: u32,
    visible_y: u32,
    visible_w: u32,
    visible_h: u32,
    stride: i32,
    full_range: bool,
    matrix: i64,
}

unsafe fn query_format_metadata(mt: &IMFMediaType, fallback_w: u32, fallback_h: u32) -> FormatMetadata {
    let mut meta = FormatMetadata::default();
    if let Ok(packed) = mt.GetUINT64(&MF_MT_FRAME_SIZE) {
        let (w, h) = unpack_u32_pair(packed);
        meta.coded_w = w;
        meta.coded_h = h;
    }
    if meta.coded_w == 0 || meta.coded_h == 0 {
        meta.coded_w = fallback_w.max(2);
        meta.coded_h = fallback_h.max(2);
    }
    meta.visible_w = meta.coded_w;
    meta.visible_h = meta.coded_h;

    for aperture_key in [MF_MT_MINIMUM_DISPLAY_APERTURE, MF_MT_GEOMETRIC_APERTURE] {
        let mut raw = [0u8; std::mem::size_of::<MFVideoArea>()];
        let mut blob_size = 0u32;
        if mt.GetBlob(&aperture_key, &mut raw, Some(&mut blob_size)).is_ok()
            && blob_size as usize == std::mem::size_of::<MFVideoArea>()
        {
            let area = ptr::read_unaligned(raw.as_ptr() as *const MFVideoArea);
            if area.Area.cx > 0 && area.Area.cy > 0 {
                let x = area.OffsetX.value.max(0) as u32;
                let y = area.OffsetY.value.max(0) as u32;
                let w = area.Area.cx as u32;
                let h = area.Area.cy as u32;
                if x + w <= meta.coded_w && y + h <= meta.coded_h {
                    meta.visible_x = x;
                    meta.visible_y = y;
                    meta.visible_w = w;
                    meta.visible_h = h;
                    break;
                }
            }
        }
    }

    if let Ok(stride_u) = mt.GetUINT32(&MF_MT_DEFAULT_STRIDE) {
        meta.stride = stride_u as i32;
    }
    if let Ok(nom) = mt.GetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE) {
        meta.full_range = nom == MFNominalRange_0_255.0 as u32;
    }
    if let Ok(yuv_m) = mt.GetUINT32(&MF_MT_YUV_MATRIX) {
        meta.matrix = if yuv_m == MFVideoTransferMatrix_BT709.0 as u32 {
            1
        } else if yuv_m == MFVideoTransferMatrix_BT2020_10.0 as u32
            || yuv_m == MFVideoTransferMatrix_BT2020_12.0 as u32
        {
            2
        } else if yuv_m == MFVideoTransferMatrix_BT601.0 as u32 {
            0
        } else if meta.visible_h >= 720 {
            1
        } else {
            0
        };
    } else if meta.visible_h >= 720 {
        meta.matrix = 1;
    }
    meta
}

unsafe fn enum_activates(subtype: GUID) -> Vec<IMFActivate> {
    let in_info = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Video,
        guidSubtype: subtype,
    };
    let out_info = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Video,
        guidSubtype: MFVideoFormat_NV12,
    };
    let mut ptrs: *mut Option<IMFActivate> = ptr::null_mut();
    let mut count = 0u32;
    let flags = MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER;
    if MFTEnumEx(
        MFT_CATEGORY_VIDEO_DECODER,
        flags,
        Some(&in_info),
        Some(&out_info),
        &mut ptrs,
        &mut count,
    )
    .is_err()
    {
        return Vec::new();
    }
    let mut out = Vec::new();
    if !ptrs.is_null() && count > 0 {
        let slice = std::slice::from_raw_parts_mut(ptrs, count as usize);
        for slot in slice.iter_mut() {
            if let Some(act) = slot.take() {
                out.push(act);
            }
        }
        CoTaskMemFree(Some(ptrs as *const c_void));
    }
    out
}

unsafe fn create_d3d11_device() -> Option<(ID3D11Device, ID3D11DeviceContext, IMFDXGIDeviceManager)> {
    let levels = [
        D3D_FEATURE_LEVEL_11_1,
        D3D_FEATURE_LEVEL_11_0,
        D3D_FEATURE_LEVEL_10_1,
        D3D_FEATURE_LEVEL_10_0,
    ];
    let mut dev: Option<ID3D11Device> = None;
    let mut ctx: Option<ID3D11DeviceContext> = None;
    let hr = D3D11CreateDevice(
        None::<&IDXGIAdapter>,
        D3D_DRIVER_TYPE_HARDWARE,
        Default::default(),
        D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT,
        Some(&levels),
        D3D11_SDK_VERSION,
        Some(&mut dev),
        None,
        Some(&mut ctx),
    );
    if hr.is_err() {
        return None;
    }
    let dev = dev?;
    let ctx = ctx?;
    if let Ok(mt) = dev.cast::<ID3D10Multithread>() {
        let _ = mt.SetMultithreadProtected(true);
    }
    let mut token = 0u32;
    let mut mgr: Option<IMFDXGIDeviceManager> = None;
    if MFCreateDXGIDeviceManager(&mut token, &mut mgr).is_err() {
        return None;
    }
    let mgr = mgr?;
    let dev_unk: windows::core::IUnknown = dev.cast().ok()?;
    if mgr.ResetDevice(&dev_unk, token).is_err() {
        return None;
    }
    Some((dev, ctx, mgr))
}

struct MftState {
    mft: IMFTransform,
    d3d_dev: Option<ID3D11Device>,
    d3d_ctx: Option<ID3D11DeviceContext>,
    _dxgi_mgr: Option<IMFDXGIDeviceManager>,
    staging: Option<(ID3D11Texture2D, u32, u32, DXGI_FORMAT)>,
    provides_samples: bool,
    output_buf_size: u32,
    need_keyframe: bool,
    pending_sample: Option<IMFSample>,
    meta: FormatMetadata,
    req_w: u32,
    req_h: u32,
}

unsafe impl Send for MftState {}

impl MftState {
    unsafe fn select_nv12_output_type(&mut self) -> Result<(), Error> {
        for idx in 0..64 {
            let candidate = match self.mft.GetOutputAvailableType(0, idx) {
                Ok(t) => t,
                Err(_) => break,
            };
            if let Ok(sub) = candidate.GetGUID(&MF_MT_SUBTYPE) {
                if sub == MFVideoFormat_NV12 {
                    self.mft
                        .SetOutputType(0, &candidate, 0)
                        .map_err(|e| Error::other(format!("SetOutputType(NV12): {e}")))?;
                    let cur = self.mft.GetOutputCurrentType(0).unwrap_or(candidate);
                    self.meta = query_format_metadata(&cur, self.req_w, self.req_h);
                    if let Ok(info) = self.mft.GetOutputStreamInfo(0) {
                        let prov_mask = (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES.0
                            | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES.0)
                            as u32;
                        self.provides_samples = (info.dwFlags & prov_mask) != 0;
                        self.output_buf_size = info.cbSize;
                    }
                    return Ok(());
                }
            }
        }
        Err(MfdecError::InvalidConfig.into())
    }

    unsafe fn ensure_staging_texture(
        &mut self,
        src_desc: &D3D11_TEXTURE2D_DESC,
    ) -> Result<(ID3D11DeviceContext, ID3D11Texture2D), Error> {
        let dev = self
            .d3d_dev
            .as_ref()
            .ok_or_else(|| Error::other("D3D11 device missing"))?;
        let ctx = self
            .d3d_ctx
            .as_ref()
            .ok_or_else(|| Error::other("D3D11 context missing"))?;

        let need_new = match &self.staging {
            Some((_, w, h, fmt)) => {
                *w != src_desc.Width || *h != src_desc.Height || *fmt != src_desc.Format
            }
            None => true,
        };
        if need_new {
            let desc = D3D11_TEXTURE2D_DESC {
                Width: src_desc.Width,
                Height: src_desc.Height,
                MipLevels: 1,
                ArraySize: 1,
                Format: src_desc.Format,
                SampleDesc: DXGI_SAMPLE_DESC {
                    Count: 1,
                    Quality: 0,
                },
                Usage: D3D11_USAGE_STAGING,
                BindFlags: 0,
                CPUAccessFlags: D3D11_CPU_ACCESS_READ.0 as u32,
                MiscFlags: 0,
            };
            let mut tex: Option<ID3D11Texture2D> = None;
            dev.CreateTexture2D(&desc, None, Some(&mut tex))
                .map_err(|e| Error::other(format!("CreateTexture2D(staging): {e}")))?;
            let tex = tex.ok_or_else(|| Error::other("CreateTexture2D returned null"))?;
            self.staging = Some((tex, src_desc.Width, src_desc.Height, src_desc.Format));
        }
        let tex = self.staging.as_ref().unwrap().0.clone();
        Ok((ctx.clone(), tex))
    }

    unsafe fn write_nv12_sample(
        &mut self,
        sample: &IMFSample,
        out_buf: &mut Buffer,
    ) -> Result<FrameInfo, Error> {
        let vis_w = self.meta.visible_w.max(2) as usize;
        let vis_h = self.meta.visible_h.max(2) as usize;
        let off_x = self.meta.visible_x as usize;
        let off_y = self.meta.visible_y as usize;
        let coded_h = (self.meta.coded_h as usize).max(vis_h + off_y);
        let uv_off_x = off_x & !1;
        let uv_off_y = off_y / 2;

        let out_stride = (vis_w + 1) & !1;
        let uv_h = (vis_h + 1) / 2;
        let uv_offset = out_stride * vis_h;
        let total_size = uv_offset + out_stride * uv_h;
        let dst = out_buf.bytes_mut();
        if dst.len() < total_size {
            return Err(MfdecError::BufferTooSmall.into());
        }

        let media_buf = sample
            .GetBufferByIndex(0)
            .map_err(|e| Error::other(format!("GetBufferByIndex: {e}")))?;

        // 1. DXVA / D3D11 GPU surface fast readback path.
        if let Ok(dxgi_buf) = media_buf.cast::<IMFDXGIBuffer>() {
            let mut tex_ptr: *mut c_void = ptr::null_mut();
            dxgi_buf
                .GetResource(&ID3D11Texture2D::IID, &mut tex_ptr)
                .map_err(|e| Error::other(format!("IMFDXGIBuffer::GetResource: {e}")))?;
            let src_tex = ID3D11Texture2D::from_raw(tex_ptr);
            let subresource = dxgi_buf.GetSubresourceIndex().unwrap_or(0);
            let mut src_desc = D3D11_TEXTURE2D_DESC::default();
            src_tex.GetDesc(&mut src_desc);

            let (d3d_ctx, staging) = self.ensure_staging_texture(&src_desc)?;
            let src_res: ID3D11Resource = src_tex
                .cast()
                .map_err(|e| Error::other(format!("src cast ID3D11Resource: {e}")))?;
            let dst_res: ID3D11Resource = staging
                .cast()
                .map_err(|e| Error::other(format!("dst cast ID3D11Resource: {e}")))?;
            d3d_ctx.CopySubresourceRegion(&dst_res, 0, 0, 0, 0, &src_res, subresource, None);

            let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
            d3d_ctx
                .Map(&dst_res, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                .map_err(|e| Error::other(format!("ID3D11DeviceContext::Map: {e}")))?;

            let copy_res = copy_nv12_planes(
                dst,
                out_stride,
                vis_w,
                vis_h,
                uv_offset,
                mapped.pData as *const u8,
                mapped.RowPitch as usize,
                src_desc.Height as usize,
                off_x,
                off_y,
                uv_off_x,
                uv_off_y,
            );
            d3d_ctx.Unmap(&dst_res, 0);
            copy_res?;
        } else if let Ok(buf2d) = media_buf.cast::<IMF2DBuffer>() {
            // 2. 2D strided CPU buffer path.
            let mut scan0: *mut u8 = ptr::null_mut();
            let mut pitch: i32 = 0;
            buf2d
                .Lock2D(&mut scan0, &mut pitch)
                .map_err(|e| Error::other(format!("IMF2DBuffer::Lock2D: {e}")))?;
            let copy_res = if pitch >= 0 {
                copy_nv12_planes(
                    dst,
                    out_stride,
                    vis_w,
                    vis_h,
                    uv_offset,
                    scan0 as *const u8,
                    pitch as usize,
                    coded_h,
                    off_x,
                    off_y,
                    uv_off_x,
                    uv_off_y,
                )
            } else {
                Err(Error::other("unsupported negative NV12 stride"))
            };
            let _ = buf2d.Unlock2D();
            copy_res?;
        } else {
            // 3. Flat linear IMFMediaBuffer fallback path.
            let mut ptr_raw: *mut u8 = ptr::null_mut();
            let mut cur_len: u32 = 0;
            media_buf
                .Lock(&mut ptr_raw, None, Some(&mut cur_len))
                .map_err(|e| Error::other(format!("IMFMediaBuffer::Lock: {e}")))?;
            let default_stride = if self.meta.stride > 0 {
                self.meta.stride as usize
            } else {
                (self.meta.coded_w as usize).max(vis_w + off_x)
            };
            let need_bytes = default_stride * (coded_h + (coded_h + 1) / 2);
            let copy_res = if (cur_len as usize) < need_bytes {
                Err(Error::other("linear NV12 buffer smaller than expected planes"))
            } else {
                copy_nv12_planes(
                    dst,
                    out_stride,
                    vis_w,
                    vis_h,
                    uv_offset,
                    ptr_raw as *const u8,
                    default_stride,
                    coded_h,
                    off_x,
                    off_y,
                    uv_off_x,
                    uv_off_y,
                )
            };
            let _ = media_buf.Unlock();
            copy_res?;
        }

        Ok(FrameInfo {
            width: vis_w as i64,
            height: vis_h as i64,
            stride: out_stride as i64,
            uv_offset: uv_offset as i64,
            total_size: total_size as i64,
            full_range: self.meta.full_range,
            matrix: self.meta.matrix,
        })
    }

    unsafe fn drain_output(&mut self, out_buf: &mut Buffer) -> Result<Option<FrameInfo>, Error> {
        self.drain_output_with_present(Some(out_buf))
    }

    #[allow(dead_code)]
    unsafe fn drain_output_skip_present(&mut self) -> Result<Option<FrameInfo>, Error> {
        self.drain_output_with_present(None)
    }

    unsafe fn drain_output_with_present(&mut self, mut out_buf: Option<&mut Buffer>) -> Result<Option<FrameInfo>, Error> {
        if let Some(sample) = self.pending_sample.take() {
            if let Some(buf) = out_buf.as_deref_mut() {
                match self.write_nv12_sample(&sample, buf) {
                    Ok(info) => return Ok(Some(info)),
                    Err(err) => {
                        if let Error::Module(MfdecError::BufferTooSmall) = err {
                            self.pending_sample = Some(sample);
                        }
                        return Err(err);
                    }
                }
            }
            return Ok(Some(FrameInfo {
                width: self.meta.visible_w as i64,
                height: self.meta.visible_h as i64,
                stride: 0,
                uv_offset: 0,
                total_size: 0,
                full_range: self.meta.full_range,
                matrix: self.meta.matrix,
            }));
        }

        loop {
            let mut caller_sample: Option<IMFSample> = None;
            if !self.provides_samples {
                let sz = self
                    .output_buf_size
                    .max((self.meta.coded_w.max(16) * self.meta.coded_h.max(16) * 3) / 2)
                    .max(4096);
                let s = MFCreateSample()
                    .map_err(|e| Error::other(format!("MFCreateSample(out): {e}")))?;
                let b = MFCreateMemoryBuffer(sz)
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
            let _events_out = ManuallyDrop::take(&mut out_data[0].pEvents);

            match res {
                Ok(()) => {
                    let Some(sample) = sample_out.or(caller_sample) else {
                        return Ok(None);
                    };
                    let Some(buf) = out_buf.as_deref_mut() else {
                        self.need_keyframe = false;
                        return Ok(Some(FrameInfo {
                            width: self.meta.visible_w as i64,
                            height: self.meta.visible_h as i64,
                            stride: 0,
                            uv_offset: 0,
                            total_size: 0,
                            full_range: self.meta.full_range,
                            matrix: self.meta.matrix,
                        }));
                    };
                    match self.write_nv12_sample(&sample, buf) {
                        Ok(info) => {
                            self.need_keyframe = false;
                            return Ok(Some(info));
                        }
                        Err(err) => {
                            if let Error::Module(MfdecError::BufferTooSmall) = err {
                                self.pending_sample = Some(sample);
                                self.need_keyframe = false;
                            }
                            return Err(err);
                        }
                    }
                }
                Err(err) if err.code() == MF_E_TRANSFORM_STREAM_CHANGE => {
                    self.select_nv12_output_type()?;
                    continue;
                }
                Err(err) if err.code() == MF_E_TRANSFORM_NEED_MORE_INPUT => {
                    return Ok(None);
                }
                Err(_) => {
                    self.recover_need_keyframe();
                    return Err(MfdecError::KeyframeRequired.into());
                }
            }
        }
    }

    unsafe fn recover_need_keyframe(&mut self) {
        self.need_keyframe = true;
        self.pending_sample = None;
        let _ = self.mft.ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
    }
}

unsafe fn copy_nv12_planes(
    dst: &mut [u8],
    dst_stride: usize,
    vis_w: usize,
    vis_h: usize,
    uv_offset: usize,
    src_base: *const u8,
    src_stride: usize,
    src_coded_h: usize,
    off_x: usize,
    off_y: usize,
    uv_off_x: usize,
    uv_off_y: usize,
) -> Result<(), Error> {
    if src_base.is_null() || src_stride < off_x + vis_w || src_coded_h < off_y + vis_h {
        return Err(Error::other("NV12 source surface dimensions invalid"));
    }
    for row in 0..vis_h {
        let src_row = src_base.add((off_y + row) * src_stride + off_x);
        let dst_row = &mut dst[row * dst_stride..row * dst_stride + vis_w];
        ptr::copy_nonoverlapping(src_row, dst_row.as_mut_ptr(), vis_w);
    }
    let uv_rows = (vis_h + 1) / 2;
    let uv_bytes = ((vis_w + 1) / 2) * 2;
    let src_uv_base = src_base.add(src_coded_h * src_stride);
    for row in 0..uv_rows {
        let src_row = src_uv_base.add((uv_off_y + row) * src_stride + uv_off_x);
        let dst_start = uv_offset + row * dst_stride;
        let dst_row = &mut dst[dst_start..dst_start + uv_bytes];
        ptr::copy_nonoverlapping(src_row, dst_row.as_mut_ptr(), uv_bytes);
    }
    Ok(())
}

struct WindowsMfDecoder {
    inner: Mutex<Option<MftState>>,
    support_cache: Mutex<HashMap<String, bool>>,
}

impl WindowsMfDecoder {
    fn new() -> Self {
        Self {
            inner: Mutex::new(None),
            support_cache: Mutex::new(HashMap::new()),
        }
    }

    fn build_mft_state(codec: &str, width: u32, height: u32) -> Result<MftState, Error> {
        ensure_mf()?;
        unsafe {
            ensure_com();
            let subtype = codec_subtype(codec)?;
            let mut candidates: Vec<IMFTransform> = Vec::new();
            for act in enum_activates(subtype) {
                if let Ok(mft) = act.ActivateObject::<IMFTransform>() {
                    candidates.push(mft);
                }
            }
            if candidates.is_empty() && subtype == MFVideoFormat_H264 {
                if let Ok(mft) =
                    CoCreateInstance::<_, IMFTransform>(&CMSH264DecoderMFT, None, CLSCTX_INPROC_SERVER)
                {
                    candidates.push(mft);
                }
            }
            if candidates.is_empty() {
                return Err(Error::Unsupported);
            }

            let d3d_bundle = create_d3d11_device();
            let mut last_err: Option<Error> = None;

            for mft in candidates {
                let mut d3d_dev = None;
                let mut d3d_ctx = None;
                let mut dxgi_mgr = None;

                if let Some((ref dev, ref ctx, ref mgr)) = d3d_bundle {
                    let aware = mft
                        .GetAttributes()
                        .and_then(|a| a.GetUINT32(&MF_SA_D3D11_AWARE))
                        .unwrap_or(0);
                    if aware != 0 {
                        let mgr_ptr = mgr.as_raw() as usize;
                        if mft.ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, mgr_ptr).is_ok() {
                            d3d_dev = Some(dev.clone());
                            d3d_ctx = Some(ctx.clone());
                            dxgi_mgr = Some(mgr.clone());
                        }
                    }
                }

                if let Ok(codec_api) = mft.cast::<ICodecAPI>() {
                    let v = VARIANT::from(1u32);
                    let _ = codec_api.SetValue(&CODECAPI_AVLowLatencyMode, &v);
                }

                let in_type = match MFCreateMediaType() {
                    Ok(mt) => mt,
                    Err(e) => {
                        last_err = Some(Error::other(format!("MFCreateMediaType: {e}")));
                        continue;
                    }
                };
                if let Err(e) = in_type
                    .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
                    .and_then(|_| in_type.SetGUID(&MF_MT_SUBTYPE, &subtype))
                    .and_then(|_| in_type.SetUINT64(&MF_MT_FRAME_SIZE, pack_u32_pair(width, height)))
                    .and_then(|_| {
                        in_type.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)
                    })
                {
                    last_err = Some(Error::other(format!("in_type attrs: {e}")));
                    continue;
                }
                if let Err(e) = mft.SetInputType(0, &in_type, 0) {
                    last_err = Some(Error::other(format!("SetInputType: {e}")));
                    continue;
                }

                let mut state = MftState {
                    mft,
                    d3d_dev,
                    d3d_ctx,
                    _dxgi_mgr: dxgi_mgr,
                    staging: None,
                    provides_samples: false,
                    output_buf_size: 0,
                    need_keyframe: true,
                    pending_sample: None,
                    meta: FormatMetadata::default(),
                    req_w: width,
                    req_h: height,
                };
                if let Err(e) = state.select_nv12_output_type() {
                    last_err = Some(e);
                    continue;
                }
                let _ = state.mft.ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
                let _ = state.mft.ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
                return Ok(state);
            }

            Err(last_err.unwrap_or(Error::Unsupported))
        }
    }
}

impl Decoder for WindowsMfDecoder {
    fn supports_codec(&self, codec: String) -> bool {
        let key = codec.trim().to_ascii_lowercase();
        if let Ok(cache) = self.support_cache.lock() {
            if let Some(&v) = cache.get(&key) {
                return v;
            }
        }
        let ok = (|| -> bool {
            if ensure_mf().is_err() {
                return false;
            }
            unsafe {
                ensure_com();
                let Ok(subtype) = codec_subtype(&key) else {
                    return false;
                };
                if !enum_activates(subtype).is_empty() {
                    return true;
                }
                subtype == MFVideoFormat_H264
            }
        })();
        if let Ok(mut cache) = self.support_cache.lock() {
            cache.insert(key, ok);
        }
        ok
    }

    fn configure(&self, codec: String, width: i64, height: i64) -> Result<(), Error> {
        if width <= 0 || height <= 0 {
            return Err(MfdecError::InvalidConfig.into());
        }
        let state = Self::build_mft_state(&codec, width as u32, height as u32)?;
        let mut guard = self
            .inner
            .lock()
            .map_err(|_| Error::other("mfdec mutex poisoned"))?;
        *guard = Some(state);
        Ok(())
    }

    fn decode(
        &self,
        annex_b: Vec<u8>,
        keyframe: bool,
        pts_micros: i64,
        mut out_buf: Buffer,
    ) -> Result<FrameInfo, Error> {
        let mut guard = self
            .inner
            .lock()
            .map_err(|_| Error::other("mfdec mutex poisoned"))?;
        let state = guard
            .as_mut()
            .ok_or_else(|| Error::from(MfdecError::KeyframeRequired))?;

        unsafe {
            ensure_com();
            if state.pending_sample.is_some() {
                return match state.drain_output(&mut out_buf)? {
                    Some(info) => Ok(info),
                    None => Err(MfdecError::NeedMoreInput.into()),
                };
            }
            if state.need_keyframe && !keyframe {
                return Err(MfdecError::KeyframeRequired.into());
            }
            if annex_b.is_empty() {
                return Err(MfdecError::NeedMoreInput.into());
            }

            let in_sample = MFCreateSample()
                .map_err(|e| Error::other(format!("MFCreateSample(in): {e}")))?;
            let in_mbuf = MFCreateMemoryBuffer(annex_b.len() as u32)
                .map_err(|e| Error::other(format!("MFCreateMemoryBuffer(in): {e}")))?;
            let mut dst_ptr: *mut u8 = ptr::null_mut();
            in_mbuf
                .Lock(&mut dst_ptr, None, None)
                .map_err(|e| Error::other(format!("Lock(in): {e}")))?;
            ptr::copy_nonoverlapping(annex_b.as_ptr(), dst_ptr, annex_b.len());
            let _ = in_mbuf.Unlock();
            in_mbuf
                .SetCurrentLength(annex_b.len() as u32)
                .map_err(|e| Error::other(format!("SetCurrentLength(in): {e}")))?;
            in_sample
                .AddBuffer(&in_mbuf)
                .map_err(|e| Error::other(format!("AddBuffer(in): {e}")))?;
            if pts_micros >= 0 {
                let _ = in_sample.SetSampleTime(pts_micros.saturating_mul(10));
            }

            if let Err(err) = state.mft.ProcessInput(0, &in_sample, 0) {
                if err.code() == MF_E_NOTACCEPTING {
                    let drained = state.drain_output(&mut out_buf)?;
                    if state.mft.ProcessInput(0, &in_sample, 0).is_err() {
                        state.recover_need_keyframe();
                        return Err(MfdecError::KeyframeRequired.into());
                    }
                    if let Some(info) = drained {
                        return Ok(info);
                    }
                } else {
                    state.recover_need_keyframe();
                    return Err(MfdecError::KeyframeRequired.into());
                }
            }

            match state.drain_output(&mut out_buf)? {
                Some(info) => Ok(info),
                None => Err(MfdecError::NeedMoreInput.into()),
            }
        }
    }

    fn extract_poster(&self, source: String, max_width: i64, max_height: i64) -> Result<PosterFrame, Error> {
        crate::mf_poster::extract_poster(&source, max_width, max_height)
    }

    fn reset(&self) -> Result<(), Error> {
        let mut guard = self
            .inner
            .lock()
            .map_err(|_| Error::other("mfdec mutex poisoned"))?;
        if let Some(state) = guard.as_mut() {
            unsafe {
                state.recover_need_keyframe();
            }
        }
        Ok(())
    }

    fn close(&self) -> Result<(), Error> {
        let mut guard = self
            .inner
            .lock()
            .map_err(|_| Error::other("mfdec mutex poisoned"))?;
        *guard = None;
        Ok(())
    }
}

pub fn make_windows_decoder() -> Result<Arc<dyn Decoder>, Error> {
    ensure_mf()?;
    Ok(Arc::new(WindowsMfDecoder::new()))
}
